package datasync

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindLocation  = "ds_location"
	kindTask      = "ds_task"
	kindExecution = "ds_execution"
	kindAgent     = "ds_agent"
)

type Location struct {
	LocationArn  string         `json:"LocationArn"`
	LocationUri  string         `json:"LocationUri"`
	Type         string         `json:"_type"` // S3 or EFS
	Bucket       string         `json:"_bucket,omitempty"`
	FileSystemID string         `json:"_fsId,omitempty"`
	Subdirectory string         `json:"_subdir,omitempty"`
	Config       map[string]any `json:"_config,omitempty"`
}

type Task struct {
	TaskArn                string         `json:"TaskArn"`
	Name                   string         `json:"Name"`
	SourceLocationArn      string         `json:"SourceLocationArn"`
	DestinationLocationArn string         `json:"DestinationLocationArn"`
	CloudWatchLogGroupArn  string         `json:"CloudWatchLogGroupArn,omitempty"`
	Options                map[string]any `json:"Options,omitempty"`
	Status                 string         `json:"Status"`
}

type TaskExecution struct {
	TaskExecutionArn string  `json:"TaskExecutionArn"`
	TaskArn          string  `json:"TaskArn"`
	Status           string  `json:"Status"` // SUCCESS, ERROR, CANCELLED
	FilesTransferred int64   `json:"FilesTransferred"`
	BytesTransferred int64   `json:"BytesTransferred"`
	BytesWritten     int64   `json:"BytesWritten"`
	ErrorDetail      string  `json:"ErrorDetail,omitempty"`
	StartTime        float64 `json:"StartTime"`
}

type Agent struct {
	AgentArn string `json:"AgentArn"`
	Name     string `json:"Name"`
	Status   string `json:"Status"`
}

type CallerFunc func(sid string) *sts.CallerIdentity
type LogSinkFunc func(ctx context.Context, sid, acct, reg, group, stream, msg string)

type Service struct {
	db         *db.Store
	mu         sync.RWMutex
	gw         http.Handler
	seedCaller CallerFunc
	logSink    LogSinkFunc
	fsRoot     string
}

func NewService(d *db.Store) *Service { return &Service{db: d} }

// SetFSRoot sets the local root directory used to back EFS<->S3 and EFS<->EFS transfers.
func (s *Service) SetFSRoot(dir string) {
	s.mu.Lock()
	s.fsRoot = dir
	s.mu.Unlock()
}

func (s *Service) efsLocationDir(sid string, loc Location) string {
	s.mu.RLock()
	root := s.fsRoot
	s.mu.RUnlock()
	if root == "" {
		root = filepath.Join(os.TempDir(), "aws-arena-datasync-efs")
	}
	cleanSub := filepath.Clean(strings.TrimPrefix(loc.Subdirectory, "/"))
	if cleanSub == "." || cleanSub == string(filepath.Separator) {
		cleanSub = ""
	}
	return filepath.Join(root, sid, loc.FileSystemID, cleanSub)
}

func (s *Service) SetGateway(gw http.Handler, sc CallerFunc) {
	s.mu.Lock()
	s.gw = gw
	s.seedCaller = sc
	s.mu.Unlock()
}

func (s *Service) SetLogSink(fn LogSinkFunc) {
	s.mu.Lock()
	s.logSink = fn
	s.mu.Unlock()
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

func (s *Service) callGW(ctx context.Context, sid, reg, svc, method, pth string, body []byte) (int, []byte, error) {
	s.mu.RLock()
	gw, sc := s.gw, s.seedCaller
	s.mu.RUnlock()
	if gw == nil || sc == nil {
		return 0, nil, fmt.Errorf("gateway not configured")
	}
	caller := sc(sid)
	if caller == nil {
		return 0, nil, fmt.Errorf("no caller")
	}
	req, err := http.NewRequestWithContext(ctx, method, pth, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, reg, svc, time.Now().UTC())
	rr := httptest.NewRecorder()
	gw.ServeHTTP(rr, req)
	return rr.Code, rr.Body.Bytes(), nil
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
	case "CreateLocationS3":
		var req struct {
			S3BucketArn  string         `json:"S3BucketArn"`
			Subdirectory string         `json:"Subdirectory"`
			S3Config     map[string]any `json:"S3Config"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		bucket := strings.TrimPrefix(req.S3BucketArn, "arn:aws:s3:::")
		sub := strings.Trim(req.Subdirectory, "/")
		id := "loc-" + randID(6)
		uri := "s3://" + bucket + "/"
		if sub != "" {
			uri += sub + "/"
		}
		loc := Location{LocationArn: fmt.Sprintf("arn:aws:datasync:%s:%s:location/%s", reg, acct, id), LocationUri: uri, Type: "S3", Bucket: bucket, Subdirectory: sub, Config: req.S3Config}
		_ = s.put(ctx, sid, acct, reg, kindLocation, id, loc)
		writeJSON(w, 200, map[string]any{"LocationArn": loc.LocationArn})
		return true

	case "CreateLocationEfs":
		var req struct {
			EfsFilesystemArn string         `json:"EfsFilesystemArn"`
			Subdirectory     string         `json:"Subdirectory"`
			Ec2Config        map[string]any `json:"Ec2Config"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		fsID := lastSeg(req.EfsFilesystemArn, "/")
		id := "loc-" + randID(6)
		sub := strings.Trim(req.Subdirectory, "/")
		uri := fmt.Sprintf("efs://%s.efs.%s.amazonaws.com/%s", fsID, reg, sub)
		loc := Location{LocationArn: fmt.Sprintf("arn:aws:datasync:%s:%s:location/%s", reg, acct, id), LocationUri: uri, Type: "EFS", FileSystemID: fsID, Subdirectory: sub, Config: req.Ec2Config}
		_ = s.put(ctx, sid, acct, reg, kindLocation, id, loc)
		writeJSON(w, 200, map[string]any{"LocationArn": loc.LocationArn})
		return true

	case "DescribeLocationS3", "DescribeLocationEfs":
		var req struct {
			LocationArn string `json:"LocationArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var loc Location
		if !s.get(ctx, sid, acct, reg, kindLocation, lastSeg(req.LocationArn, "/"), &loc) {
			writeErr(w, 404, "InvalidRequestException", "Location not found")
			return true
		}
		writeJSON(w, 200, loc)
		return true

	case "ListLocations":
		locs := list[Location](ctx, s, sid, acct, reg, kindLocation)
		out := make([]map[string]any, 0, len(locs))
		for _, l := range locs {
			out = append(out, map[string]any{"LocationArn": l.LocationArn, "LocationUri": l.LocationUri})
		}
		writeJSON(w, 200, map[string]any{"Locations": out})
		return true

	case "DeleteLocation":
		var req struct {
			LocationArn string `json:"LocationArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, reg, kindLocation, lastSeg(req.LocationArn, "/"))
		writeJSON(w, 200, map[string]any{})
		return true

	case "CreateTask":
		var req struct {
			Name                   string         `json:"Name"`
			SourceLocationArn      string         `json:"SourceLocationArn"`
			DestinationLocationArn string         `json:"DestinationLocationArn"`
			CloudWatchLogGroupArn  string         `json:"CloudWatchLogGroupArn"`
			Options                map[string]any `json:"Options"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		id := "task-" + randID(6)
		tk := Task{
			TaskArn:                fmt.Sprintf("arn:aws:datasync:%s:%s:task/%s", reg, acct, id),
			Name:                   req.Name,
			SourceLocationArn:      req.SourceLocationArn,
			DestinationLocationArn: req.DestinationLocationArn,
			CloudWatchLogGroupArn:  req.CloudWatchLogGroupArn,
			Options:                req.Options,
			Status:                 "AVAILABLE",
		}
		_ = s.put(ctx, sid, acct, reg, kindTask, id, tk)
		writeJSON(w, 200, map[string]any{"TaskArn": tk.TaskArn})
		return true

	case "DescribeTask":
		var req struct {
			TaskArn string `json:"TaskArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var tk Task
		if !s.get(ctx, sid, acct, reg, kindTask, lastSeg(req.TaskArn, "/"), &tk) {
			writeErr(w, 404, "InvalidRequestException", "Task not found")
			return true
		}
		writeJSON(w, 200, tk)
		return true

	case "ListTasks":
		tasks := list[Task](ctx, s, sid, acct, reg, kindTask)
		writeJSON(w, 200, map[string]any{"Tasks": tasks})
		return true

	case "DeleteTask":
		var req struct {
			TaskArn string `json:"TaskArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, reg, kindTask, lastSeg(req.TaskArn, "/"))
		writeJSON(w, 200, map[string]any{})
		return true

	case "StartTaskExecution":
		var req struct {
			TaskArn string `json:"TaskArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		tkID := lastSeg(req.TaskArn, "/")
		var tk Task
		if !s.get(ctx, sid, acct, reg, kindTask, tkID, &tk) {
			writeErr(w, 404, "InvalidRequestException", "Task not found: "+req.TaskArn)
			return true
		}
		var src, dst Location
		s.get(ctx, sid, acct, reg, kindLocation, lastSeg(tk.SourceLocationArn, "/"), &src)
		s.get(ctx, sid, acct, reg, kindLocation, lastSeg(tk.DestinationLocationArn, "/"), &dst)
		execID := "exec-" + randID(6)
		ex := TaskExecution{
			TaskExecutionArn: fmt.Sprintf("%s/execution/%s", tk.TaskArn, execID),
			TaskArn:          tk.TaskArn,
			Status:           "SUCCESS",
			StartTime:        float64(time.Now().UTC().Unix()),
		}
		case_handled := false
		if src.Type == "S3" && dst.Type == "S3" && src.Bucket != "" && dst.Bucket != "" {
			case_handled = true
			q := "list-type=2"
			if src.Subdirectory != "" {
				q += "&prefix=" + url.QueryEscape(src.Subdirectory+"/")
			}
			code, body, err := s.callGW(ctx, sid, reg, "s3", http.MethodGet, "/"+url.PathEscape(src.Bucket)+"?"+q, nil)
			if err != nil {
				ex.Status = "ERROR"
				ex.ErrorDetail = err.Error()
			} else if code >= 400 {
				ex.Status = "ERROR"
				ex.ErrorDetail = fmt.Sprintf("ListObjectsV2 HTTP %d: %s", code, string(body))
			} else {
				var lr struct {
					Contents []struct {
						Key string `xml:"Key"`
					} `xml:"Contents"`
				}
				_ = xml.Unmarshal(body, &lr)
				for _, obj := range lr.Contents {
					gc, gb, gErr := s.callGW(ctx, sid, reg, "s3", http.MethodGet, "/"+url.PathEscape(src.Bucket)+"/"+escapeKey(obj.Key), nil)
					if gErr != nil || gc >= 300 {
						continue
					}
					rel := strings.TrimPrefix(obj.Key, src.Subdirectory+"/")
					dstKey := rel
					if dst.Subdirectory != "" {
						dstKey = path.Join(dst.Subdirectory, rel)
					}
					pc, _, pErr := s.callGW(ctx, sid, reg, "s3", http.MethodPut, "/"+url.PathEscape(dst.Bucket)+"/"+escapeKey(dstKey), gb)
					if pErr == nil && pc < 300 {
						ex.FilesTransferred++
						ex.BytesTransferred += int64(len(gb))
						ex.BytesWritten += int64(len(gb))
					}
				}
			}
		} else if !case_handled && src.Type == "EFS" && dst.Type == "S3" && src.FileSystemID != "" && dst.Bucket != "" {
			srcDir := s.efsLocationDir(sid, src)
			if err := filepath.WalkDir(srcDir, func(fp string, d fs.DirEntry, walkErr error) error {
				if walkErr != nil || d.IsDir() {
					return walkErr
				}
				data, rErr := os.ReadFile(fp)
				if rErr != nil {
					return nil
				}
				rel, _ := filepath.Rel(srcDir, fp)
				dstKey := filepath.ToSlash(rel)
				if dst.Subdirectory != "" {
					dstKey = path.Join(dst.Subdirectory, dstKey)
				}
				pc, _, pErr := s.callGW(ctx, sid, reg, "s3", http.MethodPut, "/"+url.PathEscape(dst.Bucket)+"/"+escapeKey(dstKey), data)
				if pErr == nil && pc < 300 {
					ex.FilesTransferred++
					ex.BytesTransferred += int64(len(data))
					ex.BytesWritten += int64(len(data))
				}
				return nil
			}); err != nil {
				ex.Status = "ERROR"
				ex.ErrorDetail = err.Error()
			}
		} else if src.Type == "S3" && dst.Type == "EFS" && src.Bucket != "" && dst.FileSystemID != "" {
			dstDir := s.efsLocationDir(sid, dst)
			q := "list-type=2"
			if src.Subdirectory != "" {
				q += "&prefix=" + url.QueryEscape(src.Subdirectory+"/")
			}
			code, body, err := s.callGW(ctx, sid, reg, "s3", http.MethodGet, "/"+url.PathEscape(src.Bucket)+"?"+q, nil)
			if err != nil {
				ex.Status = "ERROR"
				ex.ErrorDetail = err.Error()
			} else if code >= 400 {
				ex.Status = "ERROR"
				ex.ErrorDetail = fmt.Sprintf("ListObjectsV2 HTTP %d: %s", code, string(body))
			} else {
				var lr struct {
					Contents []struct {
						Key string `xml:"Key"`
					} `xml:"Contents"`
				}
				_ = xml.Unmarshal(body, &lr)
				for _, obj := range lr.Contents {
					gc, gb, gErr := s.callGW(ctx, sid, reg, "s3", http.MethodGet, "/"+url.PathEscape(src.Bucket)+"/"+escapeKey(obj.Key), nil)
					if gErr != nil || gc >= 300 {
						continue
					}
					rel := strings.TrimPrefix(obj.Key, src.Subdirectory+"/")
					target := filepath.Join(dstDir, filepath.FromSlash(rel))
					if mkErr := os.MkdirAll(filepath.Dir(target), 0o755); mkErr == nil {
						if wErr := os.WriteFile(target, gb, 0o644); wErr == nil {
							ex.FilesTransferred++
							ex.BytesTransferred += int64(len(gb))
							ex.BytesWritten += int64(len(gb))
						}
					}
				}
			}
		} else if src.Type == "EFS" && dst.Type == "EFS" && src.FileSystemID != "" && dst.FileSystemID != "" {
			srcDir := s.efsLocationDir(sid, src)
			dstDir := s.efsLocationDir(sid, dst)
			if err := filepath.WalkDir(srcDir, func(fp string, d fs.DirEntry, walkErr error) error {
				if walkErr != nil || d.IsDir() {
					return walkErr
				}
				data, rErr := os.ReadFile(fp)
				if rErr != nil {
					return nil
				}
				rel, _ := filepath.Rel(srcDir, fp)
				target := filepath.Join(dstDir, rel)
				if mkErr := os.MkdirAll(filepath.Dir(target), 0o755); mkErr == nil {
					if wErr := os.WriteFile(target, data, 0o644); wErr == nil {
						ex.FilesTransferred++
						ex.BytesTransferred += int64(len(data))
						ex.BytesWritten += int64(len(data))
					}
				}
				return nil
			}); err != nil {
				ex.Status = "ERROR"
				ex.ErrorDetail = err.Error()
			}
		}
		_ = s.put(ctx, sid, acct, reg, kindExecution, execID, ex)
		s.mu.RLock()
		sink := s.logSink
		s.mu.RUnlock()
		if sink != nil && tk.CloudWatchLogGroupArn != "" {
			grp := lastSeg(tk.CloudWatchLogGroupArn, ":log-group:")
			msg := fmt.Sprintf("DataSync execution %s status=%s files=%d bytes=%d", execID, ex.Status, ex.FilesTransferred, ex.BytesTransferred)
			go sink(context.WithoutCancel(ctx), sid, acct, reg, grp, execID, msg)
		}
		writeJSON(w, 200, map[string]any{"TaskExecutionArn": ex.TaskExecutionArn})
		return true

	case "DescribeTaskExecution":
		var req struct {
			TaskExecutionArn string `json:"TaskExecutionArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var ex TaskExecution
		if !s.get(ctx, sid, acct, reg, kindExecution, lastSeg(req.TaskExecutionArn, "/"), &ex) {
			writeErr(w, 404, "InvalidRequestException", "TaskExecution not found")
			return true
		}
		writeJSON(w, 200, ex)
		return true

	case "ListTaskExecutions":
		var req struct {
			TaskArn string `json:"TaskArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all := list[TaskExecution](ctx, s, sid, acct, reg, kindExecution)
		out := make([]map[string]any, 0)
		for _, ex := range all {
			if req.TaskArn != "" && ex.TaskArn != req.TaskArn {
				continue
			}
			out = append(out, map[string]any{"TaskExecutionArn": ex.TaskExecutionArn, "Status": ex.Status})
		}
		writeJSON(w, 200, map[string]any{"TaskExecutions": out})
		return true

	case "CancelTaskExecution":
		var req struct {
			TaskExecutionArn string `json:"TaskExecutionArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		id := lastSeg(req.TaskExecutionArn, "/")
		var ex TaskExecution
		if s.get(ctx, sid, acct, reg, kindExecution, id, &ex) {
			ex.Status = "CANCELLED"
			_ = s.put(ctx, sid, acct, reg, kindExecution, id, ex)
		}
		writeJSON(w, 200, map[string]any{})
		return true

	case "CreateAgent":
		var req struct {
			AgentName string `json:"AgentName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		id := "agent-" + randID(6)
		ag := Agent{AgentArn: fmt.Sprintf("arn:aws:datasync:%s:%s:agent/%s", reg, acct, id), Name: req.AgentName, Status: "ONLINE"}
		_ = s.put(ctx, sid, acct, reg, kindAgent, id, ag)
		writeJSON(w, 200, map[string]any{"AgentArn": ag.AgentArn})
		return true

	case "ListAgents":
		writeJSON(w, 200, map[string]any{"Agents": list[Agent](ctx, s, sid, acct, reg, kindAgent)})
		return true

	case "DeleteAgent":
		var req struct {
			AgentArn string `json:"AgentArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, reg, kindAgent, lastSeg(req.AgentArn, "/"))
		writeJSON(w, 200, map[string]any{})
		return true
	}
	return false
}

func lastSeg(s, sep string) string {
	if idx := strings.LastIndex(s, sep); idx >= 0 {
		return s[idx+len(sep):]
	}
	return s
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
