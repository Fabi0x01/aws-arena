package imds

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type tokenEntry struct {
	sessionID  string
	instanceID string
	expiresAt  time.Time
}

// Server implements IMDSv2 (169.254.169.254) strictly resolving callers by source IP.
type Server struct {
	ec2Store        *ec2cp.Store
	iamStore        *iam.Store
	stsSvc          *sts.Service
	activeSessionID func() string

	mu            sync.RWMutex
	tunnelTokenFn func(sessionID string) string
	tokens        map[string]tokenEntry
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

// SetTunnelTokenFunc registers a per-session token lookup used to authenticate
// X-Arena-Real-Source-IP and X-Arena-Vpc-Id forwarded by vpc-agent over X-Arena-Tunnel-Token.
func (s *Server) SetTunnelTokenFunc(fn func(sessionID string) string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tunnelTokenFn = fn
}

// ClearSession removes all IMDSv2 tokens issued for sid (and any expired tokens).
func (s *Server) ClearSession(sid string) {
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	for tok, ent := range s.tokens {
		if ent.sessionID == sid || now.After(ent.expiresAt) {
			delete(s.tokens, tok)
		}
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
	vpcID := ""
	s.mu.RLock()
	tokFn := s.tunnelTokenFn
	s.mu.RUnlock()
	if tokFn != nil {
		expected := tokFn(sid)
		got := r.Header.Get("X-Arena-Tunnel-Token")
		if expected != "" && got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1 {
			if realRaw := strings.TrimSpace(r.Header.Get("X-Arena-Real-Source-IP")); realRaw != "" {
				if addr, parseErr := netip.ParseAddr(realRaw); parseErr == nil {
					ip = addr.Unmap().String()
				}
			}
			vpcID = strings.TrimSpace(r.Header.Get("X-Arena-Vpc-Id"))
		}
	}
	insts, _ := ec2cp.ListTyped[ec2cp.Instance](r.Context(), s.ec2Store, sid, "instance")
	for _, i := range insts {
		if i.PrivateIP == ip && i.State == "running" && (vpcID == "" || i.VpcID == vpcID) {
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
		s.tokens[tok] = tokenEntry{sessionID: sid, instanceID: inst.ID, expiresAt: time.Now().UTC().Add(time.Duration(ttl) * time.Second)}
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

	mac := instanceMAC(inst.ID)
	region := instanceRegion(inst)
	hostname := instanceHostname(inst.PrivateIP, region)

	switch r.URL.Path {
	case "/latest/meta-data/", "/latest/meta-data":
		keys := []string{
			"ami-id",
			"hostname",
			"iam/",
			"instance-id",
			"instance-type",
			"local-hostname",
			"local-ipv4",
			"mac",
			"network/",
			"placement/",
			"public-ipv4",
			"security-groups",
		}
		_, _ = w.Write([]byte(strings.Join(keys, "\n")))
	case "/latest/meta-data/ami-id":
		_, _ = w.Write([]byte(inst.ImageID))
	case "/latest/meta-data/instance-id":
		_, _ = w.Write([]byte(inst.ID))
	case "/latest/meta-data/instance-type":
		_, _ = w.Write([]byte(inst.InstanceType))
	case "/latest/meta-data/hostname", "/latest/meta-data/local-hostname":
		_, _ = w.Write([]byte(hostname))
	case "/latest/meta-data/local-ipv4":
		_, _ = w.Write([]byte(inst.PrivateIP))
	case "/latest/meta-data/public-ipv4":
		if inst.PublicIP == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(inst.PublicIP))
	case "/latest/meta-data/mac":
		_, _ = w.Write([]byte(mac))
	case "/latest/meta-data/network/", "/latest/meta-data/network":
		_, _ = w.Write([]byte("interfaces/"))
	case "/latest/meta-data/network/interfaces/", "/latest/meta-data/network/interfaces":
		_, _ = w.Write([]byte("macs/"))
	case "/latest/meta-data/network/interfaces/macs/", "/latest/meta-data/network/interfaces/macs":
		_, _ = w.Write([]byte(mac + "/"))
	case "/latest/meta-data/placement/", "/latest/meta-data/placement":
		_, _ = w.Write([]byte("availability-zone\nregion"))
	case "/latest/meta-data/placement/availability-zone":
		_, _ = w.Write([]byte(inst.AvailabilityZone))
	case "/latest/meta-data/placement/region":
		_, _ = w.Write([]byte(region))
	case "/latest/meta-data/security-groups":
		_, _ = w.Write([]byte(strings.Join(s.securityGroupNames(r, sid, inst), "\n")))
	case "/latest/meta-data/iam/", "/latest/meta-data/iam":
		_, _ = w.Write([]byte("info\nsecurity-credentials/"))
	case "/latest/meta-data/iam/info":
		if inst.IamInstanceProfileARN == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"Code":               "Success",
			"LastUpdated":        time.Now().UTC().Format(time.RFC3339),
			"InstanceProfileArn": inst.IamInstanceProfileARN,
			"InstanceProfileId":  profileIDFromARN(inst.IamInstanceProfileARN),
		})
	case "/latest/meta-data/iam/security-credentials/":
		roleName, _ := s.instanceRole(r, sid, inst)
		if roleName == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(roleName))
	case "/latest/dynamic/instance-identity/document":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accountId":        inst.AccountID,
			"availabilityZone": inst.AvailabilityZone,
			"imageId":          inst.ImageID,
			"instanceId":       inst.ID,
			"instanceType":     inst.InstanceType,
			"privateIp":        inst.PrivateIP,
			"region":           region,
			"pendingTime":      time.Now().UTC().Format(time.RFC3339),
			"architecture":     "x86_64",
			"version":          "2017-09-30",
		})
	case "/latest/user-data":
		if inst.UserData == "" {
			http.NotFound(w, r)
			return
		}
		decoded, err := base64.StdEncoding.DecodeString(inst.UserData)
		if err != nil {
			http.Error(w, "invalid base64 user-data", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(decoded)
	default:
		if strings.HasPrefix(r.URL.Path, "/latest/meta-data/network/interfaces/macs/") {
			s.serveInterfaceMAC(w, r, inst, mac)
			return
		}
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

func (s *Server) serveInterfaceMAC(w http.ResponseWriter, r *http.Request, inst *ec2cp.Instance, mac string) {
	rest := strings.TrimPrefix(r.URL.Path, "/latest/meta-data/network/interfaces/macs/")
	reqMAC, sub, _ := strings.Cut(rest, "/")
	if reqMAC != mac {
		http.NotFound(w, r)
		return
	}
	switch sub {
	case "":
		_, _ = w.Write([]byte("local-ipv4s\nmac\npublic-ipv4s\nsecurity-group-ids\nsubnet-id\nvpc-id"))
	case "local-ipv4s":
		_, _ = w.Write([]byte(inst.PrivateIP))
	case "public-ipv4s":
		if inst.PublicIP == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(inst.PublicIP))
	case "subnet-id":
		_, _ = w.Write([]byte(inst.SubnetID))
	case "vpc-id":
		_, _ = w.Write([]byte(inst.VpcID))
	case "mac":
		_, _ = w.Write([]byte(mac))
	case "security-group-ids":
		_, _ = w.Write([]byte(strings.Join(inst.SecurityGroupIDs, "\n")))
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) securityGroupNames(r *http.Request, sid string, inst *ec2cp.Instance) []string {
	if len(inst.SecurityGroupIDs) == 0 {
		return nil
	}
	out := make([]string, 0, len(inst.SecurityGroupIDs))
	for _, sgID := range inst.SecurityGroupIDs {
		name := sgID
		if s.ec2Store != nil {
			var sg ec2cp.SecurityGroup
			if ok, err := s.ec2Store.Get(r.Context(), sid, "sg", sgID, &sg); err == nil && ok && sg.Name != "" {
				name = sg.Name
			}
		}
		out = append(out, name)
	}
	return out
}

func instanceMAC(instanceID string) string {
	sum := sha256.Sum256([]byte(instanceID))
	return fmt.Sprintf("02:%02x:%02x:%02x:%02x:%02x", sum[0], sum[1], sum[2], sum[3], sum[4])
}

func instanceRegion(inst *ec2cp.Instance) string {
	if inst.Region != "" {
		return inst.Region
	}
	az := inst.AvailabilityZone
	if len(az) > 1 && az[len(az)-1] >= 'a' && az[len(az)-1] <= 'z' {
		return az[:len(az)-1]
	}
	return ""
}

func instanceHostname(privateIP, region string) string {
	dashed := strings.ReplaceAll(privateIP, ".", "-")
	if region == "" || region == "us-east-1" {
		return "ip-" + dashed + ".ec2.internal"
	}
	return "ip-" + dashed + "." + region + ".compute.internal"
}

func profileIDFromARN(arn string) string {
	sum := sha256.Sum256([]byte(arn))
	return "AIPA" + strings.ToUpper(hex.EncodeToString(sum[:8]))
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
