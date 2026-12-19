package imds

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type tokenEntry struct {
	instanceID string
	expiresAt  time.Time
}

// Server implements IMDSv2 (169.254.169.254) strictly resolving callers by source IP.
type Server struct {
	ec2Store        *ec2cp.Store
	iamStore        *iam.Store
	stsSvc          *sts.Service
	activeSessionID func() string

	mu     sync.RWMutex
	tokens map[string]tokenEntry
}

func NewServer(ec2Store *ec2cp.Store, iamStore *iam.Store, stsSvc *sts.Service, activeSessionID func() string) *Server {
	return &Server{
		ec2Store:        ec2Store,
		iamStore:        iamStore,
		stsSvc:          stsSvc,
		activeSessionID: activeSessionID,
		tokens:          make(map[string]tokenEntry),
	}
}

func (s *Server) lookupCallerInstance(r *http.Request) (string, *ec2cp.Instance) {
	sid := ""
	if s.activeSessionID != nil {
		sid = s.activeSessionID()
	}
	if sid == "" {
		return "", nil
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	insts, _ := ec2cp.ListTyped[ec2cp.Instance](r.Context(), s.ec2Store, sid, "instance")
	for _, i := range insts {
		if i.PrivateIP == ip && i.State == "running" {
			cp := i
			return sid, &cp
		}
	}
	return sid, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sid, inst := s.lookupCallerInstance(r)
	if inst == nil {
		http.Error(w, "unknown instance source IP", http.StatusForbidden)
		return
	}

	if r.Method == http.MethodPut && r.URL.Path == "/latest/api/token" {
		ttl, err := strconv.Atoi(r.Header.Get("X-aws-ec2-metadata-token-ttl-seconds"))
		if err != nil || ttl <= 0 || ttl > 21600 {
			http.Error(w, "invalid TTL", http.StatusBadRequest)
			return
		}
		var b [16]byte
		_, _ = rand.Read(b[:])
		tok := hex.EncodeToString(b[:])
		s.mu.Lock()
		s.tokens[tok] = tokenEntry{instanceID: inst.ID, expiresAt: time.Now().UTC().Add(time.Duration(ttl) * time.Second)}
		s.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(tok))
		return
	}

	if inst.HttpTokens == "required" {
		tok := r.Header.Get("X-aws-ec2-metadata-token")
		s.mu.RLock()
		entry, ok := s.tokens[tok]
		s.mu.RUnlock()
		if !ok || entry.instanceID != inst.ID || time.Now().UTC().After(entry.expiresAt) {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
	}

	switch r.URL.Path {
	case "/latest/meta-data/instance-id":
		_, _ = w.Write([]byte(inst.ID))
	case "/latest/meta-data/local-ipv4":
		_, _ = w.Write([]byte(inst.PrivateIP))
	case "/latest/meta-data/placement/availability-zone":
		_, _ = w.Write([]byte(inst.AvailabilityZone))
	case "/latest/meta-data/iam/security-credentials/":
		roleName, _ := s.instanceRole(r, sid, inst)
		if roleName == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(roleName))
	default:
		if strings.HasPrefix(r.URL.Path, "/latest/meta-data/iam/security-credentials/") {
			reqRole := strings.TrimPrefix(r.URL.Path, "/latest/meta-data/iam/security-credentials/")
			roleName, roleARN := s.instanceRole(r, sid, inst)
			if roleName == "" || roleName != reqRole {
				http.NotFound(w, r)
				return
			}
			caller := &sts.CallerIdentity{
				SessionID:    sid,
				AccountID:    inst.AccountID,
				PrincipalARN: "ec2.amazonaws.com",
			}
			creds, err := s.stsSvc.AssumeRoleInternal(r.Context(), caller, roleARN, inst.ID, "", "", 3600)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"Code":            "Success",
				"Type":            "AWS-HMAC",
				"AccessKeyId":     creds.AccessKeyID,
				"SecretAccessKey": creds.SecretAccessKey,
				"Token":           creds.SessionToken,
				"Expiration":      creds.ExpiresAt.Format(time.RFC3339),
			})
			return
		}
		http.NotFound(w, r)
	}
}

func (s *Server) instanceRole(r *http.Request, sid string, inst *ec2cp.Instance) (name, arn string) {
	if inst.IamInstanceProfileARN == "" || s.iamStore == nil {
		return "", ""
	}
	prof, err := s.iamStore.GetPrincipal(r.Context(), sid, inst.IamInstanceProfileARN)
	if err != nil || prof == nil || len(prof.Roles) == 0 {
		return "", ""
	}
	roleARN := prof.Roles[0]
	if idx := strings.LastIndex(roleARN, ":role/"); idx >= 0 {
		return roleARN[idx+len(":role/"):], roleARN
	}
	return roleARN, roleARN
}
