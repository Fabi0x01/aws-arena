package transfer

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindServer = "tf_server"
	kindUser   = "tf_user"
)

type Server struct {
	ServerId           string   `json:"ServerId"`
	Arn                string   `json:"Arn"`
	State              string   `json:"State"` // ONLINE, OFFLINE
	EndpointType       string   `json:"EndpointType"`
	Protocols          []string `json:"Protocols"`
	Endpoint           string   `json:"_endpoint,omitempty"`
	Port               int      `json:"_port,omitempty"`
	HostKeyFingerprint string   `json:"_hostKeyFingerprint,omitempty"`
	AccountID          string   `json:"_accountId,omitempty"`
	Region             string   `json:"_region,omitempty"`
}

type SSHPublicKey struct {
	SshPublicKeyId   string  `json:"SshPublicKeyId"`
	SshPublicKeyBody string  `json:"SshPublicKeyBody"`
	DateImported     float64 `json:"DateImported"`
}

type User struct {
	ServerId      string         `json:"_serverId"`
	UserName      string         `json:"UserName"`
	Arn           string         `json:"Arn"`
	HomeDirectory string         `json:"HomeDirectory,omitempty"`
	Role          string         `json:"Role,omitempty"`
	SshPublicKeys []SSHPublicKey `json:"SshPublicKeys,omitempty"`
}

type CallerFunc func(sid string) *sts.CallerIdentity

type liveListener struct {
	ln     net.Listener
	cancel context.CancelFunc
}

type Service struct {
	db         *db.Store
	mu         sync.Mutex
	gw         http.Handler
	seedCaller CallerFunc
	listeners  map[string]*liveListener // sid|serverId -> live SSH/SFTP listener
}

func NewService(d *db.Store) *Service {
	return &Service{
		db:        d,
		listeners: make(map[string]*liveListener),
	}
}

func (s *Service) SetGateway(gw http.Handler, sc CallerFunc) {
	s.mu.Lock()
	s.gw = gw
	s.seedCaller = sc
	s.mu.Unlock()
}

func (s *Service) StopSession(_ context.Context, sid string) error {
	s.mu.Lock()
	prefix := sid + "|"
	var toClose []*liveListener
	for k, ll := range s.listeners {
		if strings.HasPrefix(k, prefix) {
			toClose = append(toClose, ll)
			delete(s.listeners, k)
		}
	}
	s.mu.Unlock()
	for _, ll := range toClose {
		ll.cancel()
		_ = ll.ln.Close()
	}
	return nil
}

func (s *Service) put(ctx context.Context, sid, acct, reg, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx, `
		INSERT INTO dataplane_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sid, acct, reg, kind, id, string(raw), time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Service) get(ctx context.Context, sid, acct, reg, kind, id string, out any) bool {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `SELECT data_json FROM dataplane_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`, sid, acct, reg, kind, id).Scan(&raw)
	if err != nil || errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return json.Unmarshal([]byte(raw), out) == nil
}

func (s *Service) del(ctx context.Context, sid, acct, reg, kind, id string) {
	_, _ = s.db.DB().ExecContext(ctx, `DELETE FROM dataplane_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`, sid, acct, reg, kind, id)
}

func list[T any](ctx context.Context, s *Service, sid, acct, reg, kind string) []T {
	rows, err := s.db.ReadDB().QueryContext(ctx, `SELECT data_json FROM dataplane_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? ORDER BY id`, sid, acct, reg, kind)
	if err != nil {
		return []T{}
	}
	defer rows.Close()
	out := make([]T, 0)
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var v T
			if json.Unmarshal([]byte(raw), &v) == nil {
				out = append(out, v)
			}
		}
	}
	return out
}

func (s *Service) startSFTPListener(sid, acct, reg, serverID string) (string, int, string, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", 0, "", err
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return "", 0, "", err
	}
	fp := ssh.FingerprintSHA256(signer.PublicKey())

	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			var u User
			if !s.get(context.Background(), sid, acct, reg, kindUser, serverID+"|"+conn.User(), &u) {
				return nil, fmt.Errorf("unknown user %s", conn.User())
			}
			for _, pk := range u.SshPublicKeys {
				parsed, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pk.SshPublicKeyBody))
				if err == nil && bytes.Equal(parsed.Marshal(), key.Marshal()) {
					return &ssh.Permissions{Extensions: map[string]string{"user": u.UserName, "home": u.HomeDirectory}}, nil
				}
			}
			return nil, fmt.Errorf("unauthorized public key for user %s", conn.User())
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", 0, "", err
	}
	lCtx, cancel := context.WithCancel(context.Background())
	key := sid + "|" + serverID
	s.mu.Lock()
	if old, ok := s.listeners[key]; ok {
		old.cancel()
		_ = old.ln.Close()
	}
	s.listeners[key] = &liveListener{ln: ln, cancel: cancel}
	s.mu.Unlock()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				if lCtx.Err() != nil {
					return
				}
				return
			}
			go s.handleSSHConn(lCtx, sid, reg, conn, cfg)
		}
	}()

	addr := ln.Addr().(*net.TCPAddr)
	return fmt.Sprintf("127.0.0.1:%d", addr.Port), addr.Port, fp, nil
}

func (s *Service) stopSFTPListener(sid, serverID string) {
	key := sid + "|" + serverID
	s.mu.Lock()
	ll := s.listeners[key]
	delete(s.listeners, key)
	s.mu.Unlock()
	if ll != nil {
		ll.cancel()
		_ = ll.ln.Close()
	}
}

func (s *Service) handleSSHConn(ctx context.Context, sid, reg string, nc net.Conn, cfg *ssh.ServerConfig) {
	defer nc.Close()
	sshConn, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		return
	}
	defer sshConn.Close()
	go ssh.DiscardRequests(reqs)
	home := sshConn.Permissions.Extensions["home"]
	for newChan := range chans {
		if newChan.ChannelType() != "session" {
			_ = newChan.Reject(ssh.UnknownChannelType, "unsupported channel type")
			continue
		}
		ch, requests, err := newChan.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer ch.Close()
			for req := range requests {
				if req.Type == "subsystem" && len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
					_ = req.Reply(true, nil)
					fs := &s3SFTPFS{svc: s, ctx: ctx, sid: sid, reg: reg, home: home}
					srv := sftp.NewRequestServer(ch, sftp.Handlers{
						FileGet:  fs,
						FilePut:  fs,
						FileCmd:  fs,
						FileList: fs,
					})
					_ = srv.Serve()
					return
				}
				_ = req.Reply(false, nil)
			}
		}()
	}
}

type s3SFTPFS struct {
	svc  *Service
	ctx  context.Context
	sid  string
	reg  string
	home string
}

func (f *s3SFTPFS) resolve(reqPath string) (bucket, key string) {
	base := strings.Trim(f.home, "/")
	combined := path.Clean("/" + strings.TrimPrefix(reqPath, "/"))
	combined = strings.TrimPrefix(combined, "/")
	if base != "" {
		b, pfx, _ := strings.Cut(base, "/")
		bucket = b
		if pfx != "" && !strings.HasPrefix(combined, pfx) {
			key = path.Join(pfx, combined)
		} else {
			key = combined
		}
		return bucket, strings.TrimPrefix(key, "/")
	}
	b, k, _ := strings.Cut(combined, "/")
	return b, k
}

func (f *s3SFTPFS) callS3(method, pth string, body []byte) (int, []byte, error) {
	f.svc.mu.Lock()
	gw, sc := f.svc.gw, f.svc.seedCaller
	f.svc.mu.Unlock()
	if gw == nil || sc == nil {
		return 0, nil, fmt.Errorf("gateway unavailable")
	}
	caller := sc(f.sid)
	if caller == nil {
		return 0, nil, fmt.Errorf("no caller")
	}
	req, err := http.NewRequestWithContext(f.ctx, method, pth, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, f.reg, "s3", time.Now().UTC())
	rr := httptest.NewRecorder()
	gw.ServeHTTP(rr, req)
	return rr.Code, rr.Body.Bytes(), nil
}

func (f *s3SFTPFS) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	b, k := f.resolve(r.Filepath)
	if b == "" || k == "" {
		return nil, os.ErrNotExist
	}
	code, data, err := f.callS3(http.MethodGet, "/"+url.PathEscape(b)+"/"+escapeKey(k), nil)
	if err != nil || code >= 400 {
		return nil, os.ErrNotExist
	}
	return bytes.NewReader(data), nil
}

type s3WriterAt struct {
	fs     *s3SFTPFS
	bucket string
	key    string
	mu     sync.Mutex
	buf    bytes.Buffer
}

func (w *s3WriterAt) WriteAt(p []byte, off int64) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	end := int(off) + len(p)
	if end > w.buf.Len() {
		w.buf.Write(make([]byte, end-w.buf.Len()))
	}
	copy(w.buf.Bytes()[off:], p)
	return len(p), nil
}

// Close flushes the buffered object to S3 in a single PutObject call (including 0-byte files).
func (w *s3WriterAt) Close() error {
	w.mu.Lock()
	data := make([]byte, w.buf.Len())
	copy(data, w.buf.Bytes())
	w.mu.Unlock()
	code, _, err := w.fs.callS3(http.MethodPut, "/"+url.PathEscape(w.bucket)+"/"+escapeKey(w.key), data)
	if err != nil || code >= 400 {
		return fmt.Errorf("s3 put failed: %d %v", code, err)
	}
	return nil
}

func (f *s3SFTPFS) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	b, k := f.resolve(r.Filepath)
	if b == "" || k == "" {
		return nil, os.ErrInvalid
	}
	return &s3WriterAt{fs: f, bucket: b, key: k}, nil
}

func (f *s3SFTPFS) Filecmd(r *sftp.Request) error {
	b, k := f.resolve(r.Filepath)
	if r.Method == "Remove" && b != "" && k != "" {
		_, _, err := f.callS3(http.MethodDelete, "/"+url.PathEscape(b)+"/"+escapeKey(k), nil)
		return err
	}
	return nil
}

type s3FileInfo struct {
	name string
	size int64
	dir  bool
}

func (fi s3FileInfo) Name() string { return fi.name }
func (fi s3FileInfo) Size() int64  { return fi.size }
func (fi s3FileInfo) Mode() os.FileMode {
	if fi.dir {
		return os.ModeDir | 0o755
	}
	return 0o644
}
func (fi s3FileInfo) ModTime() time.Time { return time.Now() }
func (fi s3FileInfo) IsDir() bool        { return fi.dir }
func (fi s3FileInfo) Sys() any           { return nil }

type listerAt []os.FileInfo

func (l listerAt) ListAt(ls []os.FileInfo, off int64) (int, error) {
	if off >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(ls, l[off:])
	if n < len(ls) {
		return n, io.EOF
	}
	return n, nil
}

func (f *s3SFTPFS) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	b, pfx := f.resolve(r.Filepath)
	if b == "" {
		return listerAt{}, nil
	}
	q := "list-type=2"
	if pfx != "" {
		q += "&prefix=" + url.QueryEscape(pfx)
	}
	code, body, err := f.callS3(http.MethodGet, "/"+url.PathEscape(b)+"?"+q, nil)
	if err != nil || code >= 400 {
		return listerAt{}, os.ErrNotExist
	}
	var lr struct {
		Contents []struct {
			Key  string `xml:"Key"`
			Size int64  `xml:"Size"`
		} `xml:"Contents"`
	}
	_ = xml.Unmarshal(body, &lr)
	var out []os.FileInfo
	for _, c := range lr.Contents {
		out = append(out, s3FileInfo{name: path.Base(c.Key), size: c.Size})
	}
	if r.Method == "Stat" {
		return listerAt{s3FileInfo{name: path.Base(r.Filepath), dir: pfx == "" || len(out) > 1}}, nil
	}
	return listerAt(out), nil
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.db == nil {
		return false
	}
	ctx, sid, acct, reg := r.Context(), caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	switch p.Operation {
	case "CreateServer":
		var req struct {
			EndpointType string   `json:"EndpointType"`
			Protocols    []string `json:"Protocols"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.EndpointType == "" {
			req.EndpointType = "PUBLIC"
		}
		if len(req.Protocols) == 0 {
			req.Protocols = []string{"SFTP"}
		}
		id := "s-" + randID(8)
		ep, port, fp, err := s.startSFTPListener(sid, acct, reg, id)
		if err != nil {
			writeErr(w, 500, "InternalServiceError", "start SFTP listener failed: "+err.Error())
			return true
		}
		srv := Server{
			ServerId:           id,
			Arn:                fmt.Sprintf("arn:aws:transfer:%s:%s:server/%s", reg, acct, id),
			State:              "ONLINE",
			EndpointType:       req.EndpointType,
			Protocols:          req.Protocols,
			Endpoint:           ep,
			Port:               port,
			HostKeyFingerprint: fp,
			AccountID:          acct,
			Region:             reg,
		}
		_ = s.put(ctx, sid, acct, reg, kindServer, id, srv)
		writeJSON(w, 200, map[string]any{"ServerId": id})
		return true

	case "ListServers":
		writeJSON(w, 200, map[string]any{"Servers": list[Server](ctx, s, sid, acct, reg, kindServer)})
		return true

	case "DescribeServer":
		var req struct {
			ServerId string `json:"ServerId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var srv Server
		if !s.get(ctx, sid, acct, reg, kindServer, req.ServerId, &srv) {
			writeErr(w, 404, "ResourceNotFoundException", "Server not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"Server": srv})
		return true

	case "StartServer":
		var req struct {
			ServerId string `json:"ServerId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var srv Server
		if s.get(ctx, sid, acct, reg, kindServer, req.ServerId, &srv) {
			ep, port, fp, err := s.startSFTPListener(sid, acct, reg, srv.ServerId)
			if err == nil {
				srv.State, srv.Endpoint, srv.Port, srv.HostKeyFingerprint = "ONLINE", ep, port, fp
				_ = s.put(ctx, sid, acct, reg, kindServer, srv.ServerId, srv)
			}
		}
		writeJSON(w, 200, map[string]any{})
		return true

	case "StopServer":
		var req struct {
			ServerId string `json:"ServerId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.stopSFTPListener(sid, req.ServerId)
		var srv Server
		if s.get(ctx, sid, acct, reg, kindServer, req.ServerId, &srv) {
			srv.State = "OFFLINE"
			_ = s.put(ctx, sid, acct, reg, kindServer, srv.ServerId, srv)
		}
		writeJSON(w, 200, map[string]any{})
		return true

	case "DeleteServer":
		var req struct {
			ServerId string `json:"ServerId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.stopSFTPListener(sid, req.ServerId)
		s.del(ctx, sid, acct, reg, kindServer, req.ServerId)
		writeJSON(w, 200, map[string]any{})
		return true

	case "CreateUser":
		var req struct {
			ServerId         string `json:"ServerId"`
			UserName         string `json:"UserName"`
			HomeDirectory    string `json:"HomeDirectory"`
			Role             string `json:"Role"`
			SshPublicKeyBody string `json:"SshPublicKeyBody"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		u := User{
			ServerId:      req.ServerId,
			UserName:      req.UserName,
			Arn:           fmt.Sprintf("arn:aws:transfer:%s:%s:user/%s/%s", reg, acct, req.ServerId, req.UserName),
			HomeDirectory: req.HomeDirectory,
			Role:          req.Role,
		}
		if strings.TrimSpace(req.SshPublicKeyBody) != "" {
			if _, _, _, _, err := ssh.ParseAuthorizedKey([]byte(req.SshPublicKeyBody)); err == nil {
				u.SshPublicKeys = append(u.SshPublicKeys, SSHPublicKey{
					SshPublicKeyId: "key-" + randID(6), SshPublicKeyBody: strings.TrimSpace(req.SshPublicKeyBody), DateImported: float64(time.Now().UTC().Unix()),
				})
			}
		}
		_ = s.put(ctx, sid, acct, reg, kindUser, req.ServerId+"|"+req.UserName, u)
		writeJSON(w, 200, map[string]any{"ServerId": req.ServerId, "UserName": req.UserName})
		return true

	case "UpdateUser":
		var req struct {
			ServerId      string `json:"ServerId"`
			UserName      string `json:"UserName"`
			HomeDirectory string `json:"HomeDirectory"`
			Role          string `json:"Role"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var u User
		if s.get(ctx, sid, acct, reg, kindUser, req.ServerId+"|"+req.UserName, &u) {
			if req.HomeDirectory != "" {
				u.HomeDirectory = req.HomeDirectory
			}
			if req.Role != "" {
				u.Role = req.Role
			}
			_ = s.put(ctx, sid, acct, reg, kindUser, req.ServerId+"|"+req.UserName, u)
		}
		writeJSON(w, 200, map[string]any{"ServerId": req.ServerId, "UserName": req.UserName})
		return true

	case "DescribeUser":
		var req struct{ ServerId, UserName string }
		_ = json.Unmarshal(p.RawBody, &req)
		var u User
		if !s.get(ctx, sid, acct, reg, kindUser, req.ServerId+"|"+req.UserName, &u) {
			writeErr(w, 404, "ResourceNotFoundException", "User not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"ServerId": req.ServerId, "User": u})
		return true

	case "ListUsers":
		var req struct {
			ServerId string `json:"ServerId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all := list[User](ctx, s, sid, acct, reg, kindUser)
		out := make([]User, 0)
		for _, u := range all {
			if req.ServerId == "" || u.ServerId == req.ServerId {
				out = append(out, u)
			}
		}
		writeJSON(w, 200, map[string]any{"ServerId": req.ServerId, "Users": out})
		return true

	case "DeleteUser":
		var req struct{ ServerId, UserName string }
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, reg, kindUser, req.ServerId+"|"+req.UserName)
		writeJSON(w, 200, map[string]any{})
		return true

	case "ImportSshPublicKey":
		var req struct{ ServerId, UserName, SshPublicKeyBody string }
		_ = json.Unmarshal(p.RawBody, &req)
		if _, _, _, _, err := ssh.ParseAuthorizedKey([]byte(req.SshPublicKeyBody)); err != nil {
			writeErr(w, 400, "InvalidRequestException", "invalid SSH public key: "+err.Error())
			return true
		}
		var u User
		if !s.get(ctx, sid, acct, reg, kindUser, req.ServerId+"|"+req.UserName, &u) {
			writeErr(w, 404, "ResourceNotFoundException", "User not found")
			return true
		}
		kid := "key-" + randID(6)
		u.SshPublicKeys = append(u.SshPublicKeys, SSHPublicKey{
			SshPublicKeyId: kid, SshPublicKeyBody: strings.TrimSpace(req.SshPublicKeyBody), DateImported: float64(time.Now().UTC().Unix()),
		})
		_ = s.put(ctx, sid, acct, reg, kindUser, req.ServerId+"|"+req.UserName, u)
		writeJSON(w, 200, map[string]any{"ServerId": req.ServerId, "SshPublicKeyId": kid, "UserName": req.UserName})
		return true

	case "DeleteSshPublicKey":
		var req struct{ ServerId, UserName, SshPublicKeyId string }
		_ = json.Unmarshal(p.RawBody, &req)
		var u User
		if s.get(ctx, sid, acct, reg, kindUser, req.ServerId+"|"+req.UserName, &u) {
			filtered := make([]SSHPublicKey, 0, len(u.SshPublicKeys))
			for _, k := range u.SshPublicKeys {
				if k.SshPublicKeyId != req.SshPublicKeyId {
					filtered = append(filtered, k)
				}
			}
			u.SshPublicKeys = filtered
			_ = s.put(ctx, sid, acct, reg, kindUser, req.ServerId+"|"+req.UserName, u)
		}
		writeJSON(w, 200, map[string]any{})
		return true
	}
	return false
}

func escapeKey(key string) string {
	parts := strings.Split(strings.TrimPrefix(key, "/"), "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

func randID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"__type": code, "message": msg})
}
