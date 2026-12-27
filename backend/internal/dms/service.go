package dms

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
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindInstance   = "dms_instance"
	kindEndpoint   = "dms_endpoint"
	kindConnection = "dms_connection"
	kindTask       = "dms_task"
	kindStats      = "dms_stats"
)

type ReplicationInstance struct {
	ReplicationInstanceIdentifier string `json:"ReplicationInstanceIdentifier"`
	ReplicationInstanceArn        string `json:"ReplicationInstanceArn"`
	ReplicationInstanceClass      string `json:"ReplicationInstanceClass"`
	EngineVersion                 string `json:"EngineVersion"`
	AllocatedStorage              int    `json:"AllocatedStorage"`
	PubliclyAccessible            bool   `json:"PubliclyAccessible"`
	ReplicationInstanceStatus     string `json:"ReplicationInstanceStatus"`
}

type Endpoint struct {
	EndpointIdentifier string         `json:"EndpointIdentifier"`
	EndpointArn        string         `json:"EndpointArn"`
	EndpointType       string         `json:"EndpointType"` // SOURCE or TARGET
	EngineName         string         `json:"EngineName"`
	ServerName         string         `json:"ServerName,omitempty"`
	Port               int            `json:"Port,omitempty"`
	Username           string         `json:"Username,omitempty"`
	DatabaseName       string         `json:"DatabaseName,omitempty"`
	S3Settings         map[string]any `json:"S3Settings,omitempty"`
	Status             string         `json:"Status"`
}

type Connection struct {
	ReplicationInstanceArn        string `json:"ReplicationInstanceArn"`
	EndpointArn                   string `json:"EndpointArn"`
	Status                        string `json:"Status"` // successful or failed
	LastFailureMessage            string `json:"LastFailureMessage,omitempty"`
	EndpointIdentifier            string `json:"EndpointIdentifier"`
	ReplicationInstanceIdentifier string `json:"ReplicationInstanceIdentifier"`
}

type TableStat struct {
	SchemaName     string  `json:"SchemaName"`
	TableName      string  `json:"TableName"`
	Inserts        int64   `json:"Inserts"`
	FullLoadRows   int64   `json:"FullLoadRows"`
	TableState     string  `json:"TableState"`
	LastUpdateTime float64 `json:"LastUpdateTime"`
}

type ReplicationTask struct {
	ReplicationTaskIdentifier string         `json:"ReplicationTaskIdentifier"`
	ReplicationTaskArn        string         `json:"ReplicationTaskArn"`
	SourceEndpointArn         string         `json:"SourceEndpointArn"`
	TargetEndpointArn         string         `json:"TargetEndpointArn"`
	ReplicationInstanceArn    string         `json:"ReplicationInstanceArn"`
	MigrationType             string         `json:"MigrationType"` // full-load, cdc, full-load-and-cdc
	TableMappings             string         `json:"TableMappings,omitempty"`
	Status                    string         `json:"Status"`
	ReplicationTaskStats      map[string]any `json:"ReplicationTaskStats,omitempty"`
}

type CallerFunc func(sid string) *sts.CallerIdentity

type Service struct {
	db         *db.Store
	mu         sync.RWMutex
	gw         http.Handler
	seedCaller CallerFunc
}

func NewService(d *db.Store) *Service { return &Service{db: d} }

func (s *Service) SetGateway(gw http.Handler, sc CallerFunc) {
	s.mu.Lock()
	s.gw = gw
	s.seedCaller = sc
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
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT data_json FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id).Scan(&raw)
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

func (s *Service) callGW(ctx context.Context, sid, reg, svc, method, path string, body []byte) (int, []byte, error) {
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
	req, err := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(body))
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
	case "CreateReplicationInstance":
		var req struct {
			ReplicationInstanceIdentifier string `json:"ReplicationInstanceIdentifier"`
			ReplicationInstanceClass      string `json:"ReplicationInstanceClass"`
			EngineVersion                 string `json:"EngineVersion"`
			AllocatedStorage              int    `json:"AllocatedStorage"`
			PubliclyAccessible            bool   `json:"PubliclyAccessible"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.ReplicationInstanceClass == "" {
			req.ReplicationInstanceClass = "dms.t3.micro"
		}
		if req.EngineVersion == "" {
			req.EngineVersion = "3.5.3"
		}
		if req.AllocatedStorage <= 0 {
			req.AllocatedStorage = 50
		}
		inst := ReplicationInstance{
			ReplicationInstanceIdentifier: req.ReplicationInstanceIdentifier,
			ReplicationInstanceArn:        fmt.Sprintf("arn:aws:dms:%s:%s:rep:%s", reg, acct, req.ReplicationInstanceIdentifier),
			ReplicationInstanceClass:      req.ReplicationInstanceClass,
			EngineVersion:                 req.EngineVersion,
			AllocatedStorage:              req.AllocatedStorage,
			PubliclyAccessible:            req.PubliclyAccessible,
			ReplicationInstanceStatus:     "available",
		}
		_ = s.put(ctx, sid, acct, reg, kindInstance, inst.ReplicationInstanceIdentifier, inst)
		writeJSON(w, 200, map[string]any{"ReplicationInstance": inst})
		return true

	case "DescribeReplicationInstances":
		writeJSON(w, 200, map[string]any{"ReplicationInstances": list[ReplicationInstance](ctx, s, sid, acct, reg, kindInstance)})
		return true

	case "DeleteReplicationInstance":
		var req struct {
			ReplicationInstanceArn string `json:"ReplicationInstanceArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		id := lastSeg(req.ReplicationInstanceArn, ":")
		s.del(ctx, sid, acct, reg, kindInstance, id)
		writeJSON(w, 200, map[string]any{"ReplicationInstance": map[string]any{"ReplicationInstanceArn": req.ReplicationInstanceArn, "ReplicationInstanceStatus": "deleting"}})
		return true

	case "CreateEndpoint":
		var req struct {
			EndpointIdentifier string         `json:"EndpointIdentifier"`
			EndpointType       string         `json:"EndpointType"`
			EngineName         string         `json:"EngineName"`
			ServerName         string         `json:"ServerName"`
			Port               int            `json:"Port"`
			Username           string         `json:"Username"`
			DatabaseName       string         `json:"DatabaseName"`
			S3Settings         map[string]any `json:"S3Settings"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.EndpointType == "" {
			req.EndpointType = "SOURCE"
		}
		if req.EngineName == "" {
			req.EngineName = "postgres"
		}
		ep := Endpoint{
			EndpointIdentifier: req.EndpointIdentifier,
			EndpointArn:        fmt.Sprintf("arn:aws:dms:%s:%s:endpoint:%s", reg, acct, req.EndpointIdentifier),
			EndpointType:       strings.ToUpper(req.EndpointType),
			EngineName:         strings.ToLower(req.EngineName),
			ServerName:         req.ServerName,
			Port:               req.Port,
			Username:           req.Username,
			DatabaseName:       req.DatabaseName,
			S3Settings:         req.S3Settings,
			Status:             "active",
		}
		_ = s.put(ctx, sid, acct, reg, kindEndpoint, ep.EndpointIdentifier, ep)
		writeJSON(w, 200, map[string]any{"Endpoint": ep})
		return true

	case "ModifyEndpoint":
		var req struct {
			EndpointArn  string         `json:"EndpointArn"`
			ServerName   string         `json:"ServerName"`
			Port         int            `json:"Port"`
			Username     string         `json:"Username"`
			DatabaseName string         `json:"DatabaseName"`
			S3Settings   map[string]any `json:"S3Settings"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		id := lastSeg(req.EndpointArn, ":")
		var ep Endpoint
		if !s.get(ctx, sid, acct, reg, kindEndpoint, id, &ep) {
			writeErr(w, 404, "ResourceNotFoundFault", "Endpoint not found")
			return true
		}
		if req.ServerName != "" {
			ep.ServerName = req.ServerName
		}
		if req.Port > 0 {
			ep.Port = req.Port
		}
		if req.Username != "" {
			ep.Username = req.Username
		}
		if req.DatabaseName != "" {
			ep.DatabaseName = req.DatabaseName
		}
		if req.S3Settings != nil {
			ep.S3Settings = req.S3Settings
		}
		_ = s.put(ctx, sid, acct, reg, kindEndpoint, id, ep)
		writeJSON(w, 200, map[string]any{"Endpoint": ep})
		return true

	case "DescribeEndpoints":
		writeJSON(w, 200, map[string]any{"Endpoints": list[Endpoint](ctx, s, sid, acct, reg, kindEndpoint)})
		return true

	case "DeleteEndpoint":
		var req struct {
			EndpointArn string `json:"EndpointArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, reg, kindEndpoint, lastSeg(req.EndpointArn, ":"))
		writeJSON(w, 200, map[string]any{"Endpoint": map[string]any{"EndpointArn": req.EndpointArn}})
		return true

	case "TestConnection":
		var req struct {
			ReplicationInstanceArn string `json:"ReplicationInstanceArn"`
			EndpointArn            string `json:"EndpointArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		epID := lastSeg(req.EndpointArn, ":")
		repID := lastSeg(req.ReplicationInstanceArn, ":")
		var ep Endpoint
		if !s.get(ctx, sid, acct, reg, kindEndpoint, epID, &ep) {
			writeErr(w, 404, "ResourceNotFoundFault", "Endpoint not found")
			return true
		}
		conn := Connection{
			ReplicationInstanceArn:        req.ReplicationInstanceArn,
			EndpointArn:                   req.EndpointArn,
			EndpointIdentifier:            ep.EndpointIdentifier,
			ReplicationInstanceIdentifier: repID,
			Status:                        "successful",
		}
		if ep.EngineName == "s3" {
			bucket, _ := ep.S3Settings["BucketName"].(string)
			if bucket != "" {
				code, _, err := s.callGW(ctx, sid, reg, "s3", http.MethodHead, "/"+url.PathEscape(bucket), nil)
				if err == nil && code >= 400 {
					conn.Status = "failed"
					conn.LastFailureMessage = fmt.Sprintf("S3 bucket %q inaccessible (HTTP %d)", bucket, code)
				}
			}
		} else if ep.ServerName != "" && ep.Port > 0 {
			dConn, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", ep.ServerName, ep.Port), 2*time.Second)
			if err != nil {
				conn.Status = "failed"
				conn.LastFailureMessage = err.Error()
			} else {
				_ = dConn.Close()
			}
		}
		_ = s.put(ctx, sid, acct, reg, kindConnection, repID+"|"+epID, conn)
		writeJSON(w, 200, map[string]any{"Connection": conn})
		return true

	case "DescribeConnections":
		writeJSON(w, 200, map[string]any{"Connections": list[Connection](ctx, s, sid, acct, reg, kindConnection)})
		return true

	case "CreateReplicationTask":
		var req struct {
			ReplicationTaskIdentifier string `json:"ReplicationTaskIdentifier"`
			SourceEndpointArn         string `json:"SourceEndpointArn"`
			TargetEndpointArn         string `json:"TargetEndpointArn"`
			ReplicationInstanceArn    string `json:"ReplicationInstanceArn"`
			MigrationType             string `json:"MigrationType"`
			TableMappings             string `json:"TableMappings"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.MigrationType == "" {
			req.MigrationType = "full-load"
		}
		task := ReplicationTask{
			ReplicationTaskIdentifier: req.ReplicationTaskIdentifier,
			ReplicationTaskArn:        fmt.Sprintf("arn:aws:dms:%s:%s:task:%s", reg, acct, req.ReplicationTaskIdentifier),
			SourceEndpointArn:         req.SourceEndpointArn,
			TargetEndpointArn:         req.TargetEndpointArn,
			ReplicationInstanceArn:    req.ReplicationInstanceArn,
			MigrationType:             req.MigrationType,
			TableMappings:             req.TableMappings,
			Status:                    "ready",
			ReplicationTaskStats:      map[string]any{"FullLoadProgressPercent": 0, "TablesLoaded": 0, "ElapsedTimeMillis": 0},
		}
		_ = s.put(ctx, sid, acct, reg, kindTask, task.ReplicationTaskIdentifier, task)
		writeJSON(w, 200, map[string]any{"ReplicationTask": task})
		return true

	case "DescribeReplicationTasks":
		writeJSON(w, 200, map[string]any{"ReplicationTasks": list[ReplicationTask](ctx, s, sid, acct, reg, kindTask)})
		return true

	case "StartReplicationTask":
		var req struct {
			ReplicationTaskArn string `json:"ReplicationTaskArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		id := lastSeg(req.ReplicationTaskArn, ":")
		var task ReplicationTask
		if !s.get(ctx, sid, acct, reg, kindTask, id, &task) {
			writeErr(w, 404, "ResourceNotFoundFault", "Task not found: "+id)
			return true
		}
		start := time.Now()
		var src, dst Endpoint
		s.get(ctx, sid, acct, reg, kindEndpoint, lastSeg(task.SourceEndpointArn, ":"), &src)
		s.get(ctx, sid, acct, reg, kindEndpoint, lastSeg(task.TargetEndpointArn, ":"), &dst)
		var stats []TableStat
		var copied int64
		selectedTables := parseTableMappings(task.TableMappings)
		if src.EngineName == "s3" && dst.EngineName == "s3" {
			srcB, _ := src.S3Settings["BucketName"].(string)
			dstB, _ := dst.S3Settings["BucketName"].(string)
			if srcB != "" && dstB != "" {
				code, body, err := s.callGW(ctx, sid, reg, "s3", http.MethodGet, "/"+url.PathEscape(srcB)+"?list-type=2", nil)
				if err == nil && code < 300 {
					var lr struct {
						Contents []struct {
							Key string `xml:"Key"`
						} `xml:"Contents"`
					}
					_ = xml.Unmarshal(body, &lr)
					perTable := map[string]int64{}
					for _, obj := range lr.Contents {
						if !matchesTableSelection(selectedTables, obj.Key) {
							continue
						}
						gc, gb, gErr := s.callGW(ctx, sid, reg, "s3", http.MethodGet, "/"+url.PathEscape(srcB)+"/"+escapeKey(obj.Key), nil)
						if gErr == nil && gc < 300 {
							pc, _, pErr := s.callGW(ctx, sid, reg, "s3", http.MethodPut, "/"+url.PathEscape(dstB)+"/"+escapeKey(obj.Key), gb)
							if pErr == nil && pc < 300 {
								rows := countObjectRows(gb)
								copied += rows
								perTable[obj.Key] += rows
							}
						}
					}
					if len(selectedTables) > 0 {
						for key, rCount := range perTable {
							stats = append(stats, TableStat{
								SchemaName: srcB, TableName: key, Inserts: rCount, FullLoadRows: rCount, TableState: "Table completed", LastUpdateTime: float64(time.Now().UTC().Unix()),
							})
						}
					} else {
						stats = append(stats, TableStat{
							SchemaName: srcB, TableName: "*", Inserts: copied, FullLoadRows: copied, TableState: "Table completed", LastUpdateTime: float64(time.Now().UTC().Unix()),
						})
					}
				}
			}
		}
		if len(stats) == 0 {
			stats = append(stats, TableStat{
				SchemaName: firstNonEmpty(src.DatabaseName, "public"), TableName: "migrated_data", Inserts: copied, FullLoadRows: copied, TableState: "Table completed", LastUpdateTime: float64(time.Now().UTC().Unix()),
			})
		}
		task.Status = "stopped"
		if strings.Contains(task.MigrationType, "cdc") {
			task.Status = "running"
		}
		task.ReplicationTaskStats = map[string]any{
			"FullLoadProgressPercent": 100,
			"TablesLoaded":            len(stats),
			"TablesErrored":           0,
			"ElapsedTimeMillis":       max(1, time.Since(start).Milliseconds()),
		}
		_ = s.put(ctx, sid, acct, reg, kindTask, id, task)
		_ = s.put(ctx, sid, acct, reg, kindStats, id, stats)
		writeJSON(w, 200, map[string]any{"ReplicationTask": task})
		return true

	case "StopReplicationTask":
		var req struct {
			ReplicationTaskArn string `json:"ReplicationTaskArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		id := lastSeg(req.ReplicationTaskArn, ":")
		var task ReplicationTask
		if s.get(ctx, sid, acct, reg, kindTask, id, &task) {
			task.Status = "stopped"
			_ = s.put(ctx, sid, acct, reg, kindTask, id, task)
		}
		writeJSON(w, 200, map[string]any{"ReplicationTask": task})
		return true

	case "DeleteReplicationTask":
		var req struct {
			ReplicationTaskArn string `json:"ReplicationTaskArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		id := lastSeg(req.ReplicationTaskArn, ":")
		s.del(ctx, sid, acct, reg, kindTask, id)
		s.del(ctx, sid, acct, reg, kindStats, id)
		writeJSON(w, 200, map[string]any{"ReplicationTask": map[string]any{"ReplicationTaskArn": req.ReplicationTaskArn}})
		return true

	case "DescribeTableStatistics":
		var req struct {
			ReplicationTaskArn string `json:"ReplicationTaskArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var stats []TableStat
		s.get(ctx, sid, acct, reg, kindStats, lastSeg(req.ReplicationTaskArn, ":"), &stats)
		if stats == nil {
			stats = []TableStat{}
		}
		writeJSON(w, 200, map[string]any{"ReplicationTaskArn": req.ReplicationTaskArn, "TableStatistics": stats})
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

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func randID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func parseTableMappings(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var doc struct {
		Rules []struct {
			RuleType      string `json:"rule-type"`
			RuleAction    string `json:"rule-action"`
			ObjectLocator struct {
				TableName string `json:"table-name"`
			} `json:"object-locator"`
		} `json:"rules"`
	}
	if json.Unmarshal([]byte(raw), &doc) != nil {
		return nil
	}
	var tables []string
	for _, r := range doc.Rules {
		if strings.EqualFold(r.RuleType, "selection") && strings.EqualFold(r.RuleAction, "include") {
			t := strings.TrimSpace(r.ObjectLocator.TableName)
			if t != "" && t != "%" {
				tables = append(tables, strings.ToLower(t))
			}
		}
	}
	return tables
}

func matchesTableSelection(selected []string, key string) bool {
	if len(selected) == 0 {
		return true
	}
	kl := strings.ToLower(key)
	for _, pat := range selected {
		p := strings.Trim(pat, "%")
		if p == "" || strings.Contains(kl, p) {
			return true
		}
	}
	return false
}

func countObjectRows(data []byte) int64 {
	s := strings.TrimSpace(string(data))
	if s == "" {
		return 0
	}
	lines := strings.Split(s, "\n")
	nonEmpty := 0
	for _, ln := range lines {
		if strings.TrimSpace(ln) != "" {
			nonEmpty++
		}
	}
	if nonEmpty > 1 && strings.Contains(lines[0], ",") {
		return int64(nonEmpty - 1)
	}
	if nonEmpty == 0 {
		return 0
	}
	return int64(nonEmpty)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"__type": code, "message": msg})
}
