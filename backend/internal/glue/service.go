package glue

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindDB      = "glue_db"
	kindTable   = "glue_table"
	kindCrawler = "glue_crawler"
	kindJob     = "glue_job"
	kindJobRun  = "glue_jobrun"
)

type Column struct {
	Name string `json:"Name"`
	Type string `json:"Type"`
}

type Database struct {
	Name        string `json:"Name"`
	Description string `json:"Description,omitempty"`
	LocationUri string `json:"LocationUri,omitempty"`
}

type Table struct {
	Name              string         `json:"Name"`
	DatabaseName      string         `json:"DatabaseName"`
	Description       string         `json:"Description,omitempty"`
	TableType         string         `json:"TableType,omitempty"`
	StorageDescriptor map[string]any `json:"StorageDescriptor,omitempty"`
}

type Crawler struct {
	Name         string         `json:"Name"`
	Role         string         `json:"Role,omitempty"`
	DatabaseName string         `json:"DatabaseName,omitempty"`
	Targets      map[string]any `json:"Targets,omitempty"`
	State        string         `json:"State"`
	LastCrawl    map[string]any `json:"LastCrawl,omitempty"`
}

type Job struct {
	Name        string         `json:"Name"`
	Role        string         `json:"Role,omitempty"`
	Command     map[string]any `json:"Command,omitempty"`
	GlueVersion string         `json:"GlueVersion,omitempty"`
}

type JobRun struct {
	Id            string  `json:"Id"`
	JobName       string  `json:"JobName"`
	JobRunState   string  `json:"JobRunState"`
	StartedOn     float64 `json:"StartedOn"`
	CompletedOn   float64 `json:"CompletedOn,omitempty"`
	ExecutionTime int     `json:"ExecutionTime,omitempty"`
	ErrorMessage  string  `json:"ErrorMessage,omitempty"`
}

type CallerFunc func(sid string) *sts.CallerIdentity

// FlociCatalogMirrorFunc mirrors Glue Data Catalog mutations (Create/Update/Delete Database/Table)
// into Floci's native Glue catalog so Athena (floci-duck) stays synchronized.
type FlociCatalogMirrorFunc func(ctx context.Context, sid, acct, reg, op string, rawBody []byte) ([]byte, int, error)

// AccessCheckFunc evaluates Lake Formation access permissions on Glue catalog operations.
type AccessCheckFunc func(ctx context.Context, sid, acct, reg, principalARN, dbName, tableName, action string) (bool, string)

type Service struct {
	db          *db.Store
	docker      dockerctl.Client
	mu          sync.RWMutex
	gw          http.Handler
	seedCaller  CallerFunc
	flociMirror FlociCatalogMirrorFunc
	accessCheck AccessCheckFunc
}

func NewService(d *db.Store, docker dockerctl.Client) *Service {
	return &Service{db: d, docker: docker}
}

func (s *Service) SetGateway(gw http.Handler, seedCaller CallerFunc) {
	s.mu.Lock()
	s.gw = gw
	s.seedCaller = seedCaller
	s.mu.Unlock()
}

func (s *Service) SetFlociCatalogMirror(fn FlociCatalogMirrorFunc) {
	s.mu.Lock()
	s.flociMirror = fn
	s.mu.Unlock()
}

func (s *Service) SetAccessCheck(fn AccessCheckFunc) {
	s.mu.Lock()
	s.accessCheck = fn
	s.mu.Unlock()
}

func (s *Service) mirrorCatalog(ctx context.Context, sid, acct, reg, op string, payload any) {
	s.mu.RLock()
	fn := s.flociMirror
	s.mu.RUnlock()
	if fn == nil {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _, _ = fn(ctx, sid, acct, reg, op, raw)
}

func (s *Service) checkAccess(ctx context.Context, sid, acct, reg, principalARN, dbName, tableName, action string) (bool, string) {
	s.mu.RLock()
	fn := s.accessCheck
	s.mu.RUnlock()
	if fn == nil {
		return true, ""
	}
	return fn(ctx, sid, acct, reg, principalARN, dbName, tableName, action)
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
	_, _ = s.db.DB().ExecContext(ctx, `
		DELETE FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id)
}

func listTyped[T any](ctx context.Context, s *Service, sid, acct, reg, kind string) []T {
	rows, err := s.db.ReadDB().QueryContext(ctx, `
		SELECT data_json FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? ORDER BY id`,
		sid, acct, reg, kind)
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

func (s *Service) s3Get(ctx context.Context, sid, reg, bucket, key string) (int, []byte, error) {
	s.mu.RLock()
	gw, sc := s.gw, s.seedCaller
	s.mu.RUnlock()
	if gw == nil || sc == nil {
		return 0, nil, errors.New("gateway unavailable")
	}
	caller := sc(sid)
	if caller == nil {
		return 0, nil, errors.New("caller unavailable")
	}
	p := "/" + url.PathEscape(bucket)
	if key != "" {
		p += "/" + strings.TrimPrefix(key, "/")
	}
	req := httptest.NewRequest(http.MethodGet, p, nil)
	req = req.WithContext(ctx)
	gateway.SignRequestV4(req, nil, caller.AccessKeyID, caller.SecretAccessKey, reg, "s3", time.Now().UTC())
	rr := httptest.NewRecorder()
	gw.ServeHTTP(rr, req)
	return rr.Code, rr.Body.Bytes(), nil
}

func parseS3URI(uri string) (bucket, prefix string, ok bool) {
	if !strings.HasPrefix(uri, "s3://") {
		return "", "", false
	}
	rest := strings.TrimPrefix(uri, "s3://")
	bucket, prefix, _ = strings.Cut(rest, "/")
	return bucket, strings.Trim(prefix, "/"), bucket != ""
}

func inferGlueType(val string) string {
	v := strings.TrimSpace(val)
	if v == "" {
		return "string"
	}
	if strings.EqualFold(v, "true") || strings.EqualFold(v, "false") {
		return "boolean"
	}
	if _, err := strconv.ParseInt(v, 10, 64); err == nil {
		return "bigint"
	}
	if _, err := strconv.ParseFloat(v, 64); err == nil {
		return "double"
	}
	return "string"
}

func inferColumnsFromSample(key string, sample []byte) []Column {
	ext := strings.ToLower(path.Ext(key))
	if ext == ".csv" {
		r := csv.NewReader(bytes.NewReader(sample))
		hdr, err := r.Read()
		if err != nil || len(hdr) == 0 {
			return nil
		}
		row, _ := r.Read()
		cols := make([]Column, 0, len(hdr))
		for i, name := range hdr {
			t := "string"
			if i < len(row) {
				t = inferGlueType(row[i])
			}
			cols = append(cols, Column{Name: strings.TrimSpace(name), Type: t})
		}
		return cols
	}
	// JSON / JSONL
	firstLine := bytes.TrimSpace(sample)
	if nl := bytes.IndexByte(firstLine, '\n'); nl > 0 {
		firstLine = firstLine[:nl]
	}
	var obj map[string]any
	if json.Unmarshal(firstLine, &obj) == nil && len(obj) > 0 {
		cols := make([]Column, 0, len(obj))
		for k, v := range obj {
			t := "string"
			switch x := v.(type) {
			case bool:
				t = "boolean"
			case float64:
				if x == float64(int64(x)) {
					t = "bigint"
				} else {
					t = "double"
				}
			}
			cols = append(cols, Column{Name: k, Type: t})
		}
		return cols
	}
	return nil
}

func (s *Service) runCrawler(ctx context.Context, sid, acct, reg string, c *Crawler) int {
	created := 0
	s3Targets, _ := c.Targets["S3Targets"].([]any)
	for _, rawT := range s3Targets {
		tm, ok := rawT.(map[string]any)
		if !ok {
			continue
		}
		uri, _ := tm["Path"].(string)
		bucket, prefix, ok := parseS3URI(uri)
		if !ok {
			continue
		}
		q := "?list-type=2"
		if prefix != "" {
			q += "&prefix=" + url.QueryEscape(prefix)
		}
		code, body, err := s.s3Get(ctx, sid, reg, bucket, q)
		if err != nil || code >= 400 {
			continue
		}
		var lr struct {
			Contents []struct {
				Key string `xml:"Key"`
			} `xml:"Contents"`
		}
		_ = xml.Unmarshal(body, &lr)
		if len(lr.Contents) == 0 {
			continue
		}
		sampleKey := lr.Contents[0].Key
		sc, sb, sErr := s.s3Get(ctx, sid, reg, bucket, sampleKey)
		if sErr != nil || sc >= 400 {
			continue
		}
		cols := inferColumnsFromSample(sampleKey, sb)
		if len(cols) == 0 {
			continue
		}
		tblName := strings.Trim(prefix, "/")
		if tblName == "" {
			tblName = bucket
		}
		tblName = strings.ReplaceAll(strings.ToLower(tblName), "/", "_")
		tbl := Table{
			Name:         tblName,
			DatabaseName: c.DatabaseName,
			TableType:    "EXTERNAL_TABLE",
			StorageDescriptor: map[string]any{
				"Columns":  cols,
				"Location": uri,
			},
		}
		_ = s.put(ctx, sid, acct, reg, kindTable, c.DatabaseName+"/"+tblName, tbl)
		s.mirrorCatalog(ctx, sid, acct, reg, "CreateTable", map[string]any{
			"DatabaseName": c.DatabaseName,
			"TableInput":   tbl,
		})
		created++
	}
	c.State = "READY"
	c.LastCrawl = map[string]any{
		"Status":        "SUCCEEDED",
		"MessagePrefix": fmt.Sprintf("Crawler inferred %d table(s)", created),
		"StartTime":     float64(time.Now().UTC().Unix()),
	}
	_ = s.put(ctx, sid, acct, reg, kindCrawler, c.Name, *c)
	return created
}

func (s *Service) isFakeDocker() bool {
	_, ok := s.docker.(*dockerctl.FakeClient)
	return ok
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
	case "CreateDatabase":
		var req struct {
			DatabaseInput Database `json:"DatabaseInput"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.DatabaseInput.Name == "" {
			writeErr(w, 400, "InvalidInputException", "Database name is required")
			return true
		}
		_ = s.put(ctx, sid, acct, reg, kindDB, req.DatabaseInput.Name, req.DatabaseInput)
		s.mirrorCatalog(ctx, sid, acct, reg, "CreateDatabase", req)
		writeJSON(w, 200, map[string]any{})
		return true

	case "UpdateDatabase":
		var req struct {
			Name          string   `json:"Name"`
			DatabaseInput Database `json:"DatabaseInput"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.DatabaseInput.Name == "" {
			req.DatabaseInput.Name = req.Name
		}
		if req.DatabaseInput.Name == "" {
			writeErr(w, 400, "InvalidInputException", "Database name is required")
			return true
		}
		_ = s.put(ctx, sid, acct, reg, kindDB, req.DatabaseInput.Name, req.DatabaseInput)
		s.mirrorCatalog(ctx, sid, acct, reg, "UpdateDatabase", req)
		writeJSON(w, 200, map[string]any{})
		return true

	case "GetDatabase":
		var req struct {
			Name string `json:"Name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var d Database
		if !s.get(ctx, sid, acct, reg, kindDB, req.Name, &d) {
			writeErr(w, 404, "EntityNotFoundException", "Database not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"Database": d})
		return true

	case "GetDatabases":
		writeJSON(w, 200, map[string]any{"DatabaseList": listTyped[Database](ctx, s, sid, acct, reg, kindDB)})
		return true

	case "DeleteDatabase":
		var req struct {
			Name string `json:"Name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, reg, kindDB, req.Name)
		s.mirrorCatalog(ctx, sid, acct, reg, "DeleteDatabase", req)
		writeJSON(w, 200, map[string]any{})
		return true

	case "CreateTable":
		var req struct {
			DatabaseName string `json:"DatabaseName"`
			TableInput   Table  `json:"TableInput"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if allowed, reason := s.checkAccess(ctx, sid, acct, reg, caller.PrincipalARN, req.DatabaseName, req.TableInput.Name, "CREATE_TABLE"); !allowed {
			writeErr(w, 403, "AccessDeniedException", "Insufficient Lake Formation permission(s): "+reason)
			return true
		}
		req.TableInput.DatabaseName = req.DatabaseName
		_ = s.put(ctx, sid, acct, reg, kindTable, req.DatabaseName+"/"+req.TableInput.Name, req.TableInput)
		s.mirrorCatalog(ctx, sid, acct, reg, "CreateTable", req)
		writeJSON(w, 200, map[string]any{})
		return true

	case "UpdateTable":
		var req struct {
			DatabaseName string `json:"DatabaseName"`
			TableInput   Table  `json:"TableInput"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if allowed, reason := s.checkAccess(ctx, sid, acct, reg, caller.PrincipalARN, req.DatabaseName, req.TableInput.Name, "ALTER"); !allowed {
			writeErr(w, 403, "AccessDeniedException", "Insufficient Lake Formation permission(s): "+reason)
			return true
		}
		req.TableInput.DatabaseName = req.DatabaseName
		_ = s.put(ctx, sid, acct, reg, kindTable, req.DatabaseName+"/"+req.TableInput.Name, req.TableInput)
		s.mirrorCatalog(ctx, sid, acct, reg, "UpdateTable", req)
		writeJSON(w, 200, map[string]any{})
		return true

	case "GetTable":
		var req struct {
			DatabaseName string `json:"DatabaseName"`
			Name         string `json:"Name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if allowed, reason := s.checkAccess(ctx, sid, acct, reg, caller.PrincipalARN, req.DatabaseName, req.Name, "DESCRIBE"); !allowed {
			writeErr(w, 403, "AccessDeniedException", "Insufficient Lake Formation permission(s): "+reason)
			return true
		}
		var tbl Table
		if !s.get(ctx, sid, acct, reg, kindTable, req.DatabaseName+"/"+req.Name, &tbl) {
			writeErr(w, 404, "EntityNotFoundException", "Table not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"Table": tbl})
		return true

	case "GetTables":
		var req struct {
			DatabaseName string `json:"DatabaseName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.DatabaseName != "" {
			if allowed, reason := s.checkAccess(ctx, sid, acct, reg, caller.PrincipalARN, req.DatabaseName, "", "DESCRIBE"); !allowed {
				writeErr(w, 403, "AccessDeniedException", "Insufficient Lake Formation permission(s): "+reason)
				return true
			}
		}
		all := listTyped[Table](ctx, s, sid, acct, reg, kindTable)
		out := make([]Table, 0)
		for _, t := range all {
			if req.DatabaseName == "" || t.DatabaseName == req.DatabaseName {
				out = append(out, t)
			}
		}
		writeJSON(w, 200, map[string]any{"TableList": out})
		return true

	case "DeleteTable":
		var req struct {
			DatabaseName string `json:"DatabaseName"`
			Name         string `json:"Name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if allowed, reason := s.checkAccess(ctx, sid, acct, reg, caller.PrincipalARN, req.DatabaseName, req.Name, "DROP"); !allowed {
			writeErr(w, 403, "AccessDeniedException", "Insufficient Lake Formation permission(s): "+reason)
			return true
		}
		s.del(ctx, sid, acct, reg, kindTable, req.DatabaseName+"/"+req.Name)
		s.mirrorCatalog(ctx, sid, acct, reg, "DeleteTable", req)
		writeJSON(w, 200, map[string]any{})
		return true

	case "CreateCrawler":
		var req Crawler
		_ = json.Unmarshal(p.RawBody, &req)
		req.State = "READY"
		_ = s.put(ctx, sid, acct, reg, kindCrawler, req.Name, req)
		writeJSON(w, 200, map[string]any{})
		return true

	case "GetCrawler":
		var req struct {
			Name string `json:"Name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var c Crawler
		if !s.get(ctx, sid, acct, reg, kindCrawler, req.Name, &c) {
			writeErr(w, 404, "EntityNotFoundException", "Crawler not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"Crawler": c})
		return true

	case "GetCrawlers":
		writeJSON(w, 200, map[string]any{"Crawlers": listTyped[Crawler](ctx, s, sid, acct, reg, kindCrawler)})
		return true

	case "DeleteCrawler":
		var req struct {
			Name string `json:"Name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, reg, kindCrawler, req.Name)
		writeJSON(w, 200, map[string]any{})
		return true

	case "StartCrawler":
		var req struct {
			Name string `json:"Name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var c Crawler
		if !s.get(ctx, sid, acct, reg, kindCrawler, req.Name, &c) {
			writeErr(w, 404, "EntityNotFoundException", "Crawler not found")
			return true
		}
		s.runCrawler(ctx, sid, acct, reg, &c)
		writeJSON(w, 200, map[string]any{})
		return true

	case "CreateJob":
		var req Job
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.put(ctx, sid, acct, reg, kindJob, req.Name, req)
		writeJSON(w, 200, map[string]any{"Name": req.Name})
		return true

	case "GetJob":
		var req struct {
			JobName string `json:"JobName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var j Job
		if !s.get(ctx, sid, acct, reg, kindJob, req.JobName, &j) {
			writeErr(w, 404, "EntityNotFoundException", "Job not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"Job": j})
		return true

	case "GetJobs":
		writeJSON(w, 200, map[string]any{"Jobs": listTyped[Job](ctx, s, sid, acct, reg, kindJob)})
		return true

	case "DeleteJob":
		var req struct {
			JobName string `json:"JobName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, reg, kindJob, req.JobName)
		writeJSON(w, 200, map[string]any{})
		return true

	case "StartJobRun":
		var req struct {
			JobName string `json:"JobName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var j Job
		if !s.get(ctx, sid, acct, reg, kindJob, req.JobName, &j) {
			writeErr(w, 404, "EntityNotFoundException", "Job not found")
			return true
		}
		start := time.Now().UTC()
		runID := "jr_" + randID(8)
		state := "SUCCEEDED"
		errMsg := ""
		if s.docker != nil {
			scriptLoc, _ := j.Command["ScriptLocation"].(string)
			script := "print('Glue job completed')"
			if bkt, key, ok := parseS3URI(scriptLoc); ok && key != "" {
				if code, sb, err := s.s3Get(ctx, sid, reg, bkt, key); err == nil && code < 300 {
					script = string(sb)
				}
			}
			jobCtx, jobCancel := context.WithTimeout(ctx, 2*time.Minute)
			defer jobCancel()
			img := "python:3.12-alpine"
			if !s.isFakeDocker() && !s.docker.ImageExists(jobCtx, img) {
				_ = s.docker.PullImage(jobCtx, img, "")
			}
			cid, err := s.docker.RunContainer(jobCtx, dockerctl.ContainerSpec{
				Name:        "glue-" + runID,
				Image:       img,
				Cmd:         []string{"python3", "-c", script},
				CapDrop:     []string{"ALL"},
				SecurityOpt: []string{"no-new-privileges:true"},
				PidsLimit:   128,
				MemoryBytes: 512 << 20,
				CPUs:        1.0,
				ReadOnly:    true,
				Tmpfs:       map[string]string{"/tmp": "rw,noexec,nosuid,size=64m"},
				Labels:      map[string]string{"aws-arena.session": sid, "aws-arena.role": "glue"},
			})
			if err != nil {
				state = "FAILED"
				errMsg = err.Error()
			} else {
				exitCode, wErr := s.docker.WaitContainer(jobCtx, cid)
				logs, _ := s.docker.ContainerLogs(context.WithoutCancel(jobCtx), cid, 200)
				_ = s.docker.StopRemoveContainer(context.Background(), cid)
				if wErr != nil || exitCode != 0 {
					state = "FAILED"
					errMsg = fmt.Sprintf("exit %d: %s", exitCode, logs)
				}
			}
		}
		done := time.Now().UTC()
		run := JobRun{
			Id:            runID,
			JobName:       j.Name,
			JobRunState:   state,
			StartedOn:     float64(start.Unix()),
			CompletedOn:   float64(done.Unix()),
			ExecutionTime: int(done.Sub(start).Seconds()),
			ErrorMessage:  errMsg,
		}
		_ = s.put(ctx, sid, acct, reg, kindJobRun, j.Name+"/"+runID, run)
		writeJSON(w, 200, map[string]any{"JobRunId": runID})
		return true

	case "GetJobRun":
		var req struct {
			JobName string `json:"JobName"`
			RunId   string `json:"RunId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var run JobRun
		if !s.get(ctx, sid, acct, reg, kindJobRun, req.JobName+"/"+req.RunId, &run) {
			writeErr(w, 404, "EntityNotFoundException", "JobRun not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"JobRun": run})
		return true

	case "GetJobRuns":
		var req struct {
			JobName string `json:"JobName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all := listTyped[JobRun](ctx, s, sid, acct, reg, kindJobRun)
		out := make([]JobRun, 0)
		for _, r := range all {
			if req.JobName == "" || r.JobName == req.JobName {
				out = append(out, r)
			}
		}
		writeJSON(w, 200, map[string]any{"JobRuns": out})
		return true
	}
	return false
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
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"__type": code, "message": msg})
}
