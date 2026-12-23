package cloudtrail

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

// AuditEventRecord represents a single persisted API audit entry from the Go Gateway.
type AuditEventRecord struct {
	ID            int64    `json:"id"`
	SessionID     string   `json:"session_id"`
	AccountID     string   `json:"account_id"`
	Region        string   `json:"region"`
	Service       string   `json:"service"`
	Action        string   `json:"action"`
	PrincipalARN  string   `json:"principal_arn"`
	SourceIP      string   `json:"source_ip"`
	SourceVpce    string   `json:"source_vpce"`
	Allowed       bool     `json:"allowed"`
	ErrorCode     string   `json:"error_code"`
	DenyReason    string   `json:"deny_reason,omitempty"`
	MatchedSource string   `json:"matched_source,omitempty"`
	ResourceARNs  []string `json:"resource_arns"`
	Timestamp     string   `json:"timestamp"`
}

// EventResource is a CloudTrail LookupEvents Resources entry.
type EventResource struct {
	ResourceType string `json:"ResourceType"`
	ResourceName string `json:"ResourceName"`
}

// Service implements Go-authoritative CloudTrail LookupEvents backed by SQLite audit_events.
// All other CloudTrail control-plane operations return false so the Gateway proxies them to Floci.
type eventDataStore struct {
	EventDataStoreArn string `json:"EventDataStoreArn"`
	Name              string `json:"Name"`
	Status            string `json:"Status"`
	RetentionPeriod   int    `json:"RetentionPeriod"`
	MultiRegion       bool   `json:"MultiRegionEnabled"`
	CreatedTimestamp  int64  `json:"CreatedTimestamp"`
	SessionID         string `json:"-"`
	AccountID         string `json:"-"`
}

type lakeQuery struct {
	QueryId         string                `json:"QueryId"`
	QueryStatus     string                `json:"QueryStatus"`
	QueryString     string                `json:"QueryString"`
	QueryResultRows [][]map[string]string `json:"QueryResultRows"`
	SessionID       string                `json:"-"`
	AccountID       string                `json:"-"`
}

type Service struct {
	db             *db.Store
	mu             sync.RWMutex
	beforeReadHook func(context.Context) error
	eds            map[string]*eventDataStore
	lakeQueries    map[string]*lakeQuery
}

func NewService(database *db.Store) *Service {
	return &Service{
		db:          database,
		eds:         make(map[string]*eventDataStore),
		lakeQueries: make(map[string]*lakeQuery),
	}
}

// SetBeforeReadHook registers a callback (e.g., AuditWriter.Flush) invoked before reading audit_events.
func (s *Service) SetBeforeReadHook(fn func(context.Context) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.beforeReadHook = fn
}

func (s *Service) runBeforeReadHook(ctx context.Context) {
	s.mu.RLock()
	fn := s.beforeReadHook
	s.mu.RUnlock()
	if fn != nil {
		if err := fn(ctx); err != nil {
			log.Printf("cloudtrail: before-read hook failed: %v", err)
		}
	}
}

// AuditQueryFilter defines optional server-side filters for CloudTrail audit event queries.
type AuditQueryFilter struct {
	Service      string
	Action       string
	Username     string
	Region       string
	Status       string // "allowed" | "denied"
	ResourceName string
	ResourceType string
	StartTime    string // normalized RFC3339 UTC lower bound (inclusive)
	EndTime      string // normalized RFC3339 UTC upper bound (inclusive)
	BeforeID     int64  // cursor for deterministic pagination (id < BeforeID)
	Limit        int
}

func (s *Service) QueryAuditEvents(ctx context.Context, sid, acct, serviceFilter, actionFilter, usernameFilter string, limit int) ([]AuditEventRecord, error) {
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	return s.QueryAuditEventsFiltered(ctx, sid, acct, AuditQueryFilter{
		Service:  serviceFilter,
		Action:   actionFilter,
		Username: usernameFilter,
		Limit:    limit,
	})
}

func (s *Service) QueryAuditEventsFiltered(ctx context.Context, sid, acct string, f AuditQueryFilter) ([]AuditEventRecord, error) {
	events, _, err := s.QueryAuditEventsFilteredWithCursor(ctx, sid, acct, f)
	return events, err
}

// QueryAuditEventsFilteredWithCursor returns matching audit events ordered by id DESC
// and a non-zero nextBeforeID when additional matching rows remain.
func (s *Service) QueryAuditEventsFilteredWithCursor(ctx context.Context, sid, acct string, f AuditQueryFilter) ([]AuditEventRecord, int64, error) {
	if s.db == nil {
		return []AuditEventRecord{}, 0, nil
	}
	s.runBeforeReadHook(ctx)
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	wantResName := strings.TrimSpace(f.ResourceName)
	wantResType := strings.TrimSpace(f.ResourceType)
	hasResFilter := wantResName != "" || wantResType != ""

	const scanBatchSize = 200
	batchLimit := limit + 1
	if hasResFilter {
		batchLimit = scanBatchSize
	}

	cursor := f.BeforeID
	matched := make([]AuditEventRecord, 0, min(limit, 50))
	for {
		batch, err := s.queryAuditBatch(ctx, sid, acct, f, cursor, batchLimit)
		if err != nil {
			return nil, 0, err
		}
		if len(batch) == 0 {
			break
		}
		for _, rec := range batch {
			if hasResFilter && !matchesResourceFilter(rec.ResourceARNs, wantResName, wantResType) {
				continue
			}
			matched = append(matched, rec)
			if len(matched) > limit {
				page := matched[:limit]
				return page, page[len(page)-1].ID, nil
			}
		}
		if !hasResFilter || len(batch) < batchLimit {
			break
		}
		cursor = batch[len(batch)-1].ID
	}
	return matched, 0, nil
}

func (s *Service) queryAuditBatch(ctx context.Context, sid, acct string, f AuditQueryFilter, beforeID int64, limit int) ([]AuditEventRecord, error) {
	query := `SELECT id, session_id, account_id, region, service, action, principal_arn, source_ip, source_vpce, allowed, error_code, deny_reason, matched_source, resource_arns, timestamp
		FROM audit_events
		WHERE session_id = ? AND account_id = ?`
	args := []any{sid, acct}

	if beforeID > 0 {
		query += " AND id < ?"
		args = append(args, beforeID)
	}
	if f.Service != "" {
		svc := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(f.Service)), ".amazonaws.com")
		query += " AND LOWER(service) = ?"
		args = append(args, svc)
	}
	if f.Action != "" {
		act := strings.TrimSpace(f.Action)
		if _, after, ok := strings.Cut(act, ":"); ok {
			act = after
		}
		query += ` AND (LOWER(action) = LOWER(?) OR LOWER(action) LIKE LOWER(?) ESCAPE '\')`
		args = append(args, act, "%:"+escapeLikePattern(act))
	}
	if f.Username != "" {
		query += ` AND LOWER(principal_arn) LIKE LOWER(?) ESCAPE '\'`
		args = append(args, "%"+escapeLikePattern(strings.TrimSpace(f.Username))+"%")
	}
	if f.Region != "" {
		query += " AND LOWER(region) = LOWER(?)"
		args = append(args, strings.TrimSpace(f.Region))
	}
	switch strings.ToLower(strings.TrimSpace(f.Status)) {
	case "allowed":
		query += " AND allowed != 0"
	case "denied":
		query += " AND allowed = 0"
	}
	if f.StartTime != "" {
		query += " AND timestamp >= ?"
		args = append(args, f.StartTime)
	}
	if f.EndTime != "" {
		query += " AND timestamp <= ?"
		args = append(args, f.EndTime)
	}
	query += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.ReadDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]AuditEventRecord, 0)
	for rows.Next() {
		var r AuditEventRecord
		var allowed int
		var rawARNs string
		if err := rows.Scan(
			&r.ID, &r.SessionID, &r.AccountID, &r.Region, &r.Service,
			&r.Action, &r.PrincipalARN, &r.SourceIP, &r.SourceVpce,
			&allowed, &r.ErrorCode, &r.DenyReason, &r.MatchedSource, &rawARNs, &r.Timestamp,
		); err != nil {
			return nil, err
		}
		r.Allowed = allowed != 0
		r.ResourceARNs = parseResourceARNs(rawARNs)
		out = append(out, r)
	}
	return out, rows.Err()
}

func escapeLikePattern(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func parseResourceARNs(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "null" || s == "[]" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return []string{}
	}
	if out == nil {
		return []string{}
	}
	return out
}

// InferResource infers a CloudTrail ResourceType and ResourceName from an AWS ARN.
func InferResource(rawARN string) (EventResource, bool) {
	a := strings.TrimSpace(rawARN)
	if a == "" || a == "*" {
		return EventResource{}, false
	}
	parts := strings.SplitN(a, ":", 6)
	if len(parts) < 6 || parts[0] != "arn" {
		return EventResource{ResourceType: "AWS::Service::Resource", ResourceName: a}, true
	}
	svc := strings.ToLower(parts[2])
	res := parts[5]
	switch svc {
	case "s3":
		if bucket, key, ok := strings.Cut(res, "/"); ok {
			if key != "" {
				return EventResource{ResourceType: "AWS::S3::Object", ResourceName: bucket + "/" + key}, true
			}
			return EventResource{ResourceType: "AWS::S3::Bucket", ResourceName: bucket}, true
		}
		return EventResource{ResourceType: "AWS::S3::Bucket", ResourceName: res}, true
	case "lambda":
		if strings.HasPrefix(res, "function:") {
			name := strings.TrimPrefix(res, "function:")
			if n, _, ok := strings.Cut(name, ":"); ok && n != "" {
				name = n
			}
			return EventResource{ResourceType: "AWS::Lambda::Function", ResourceName: name}, true
		}
	case "iam":
		switch {
		case strings.HasPrefix(res, "role/"):
			return EventResource{ResourceType: "AWS::IAM::Role", ResourceName: strings.TrimPrefix(res, "role/")}, true
		case strings.HasPrefix(res, "user/"):
			return EventResource{ResourceType: "AWS::IAM::User", ResourceName: strings.TrimPrefix(res, "user/")}, true
		case strings.HasPrefix(res, "policy/"):
			return EventResource{ResourceType: "AWS::IAM::Policy", ResourceName: strings.TrimPrefix(res, "policy/")}, true
		case strings.HasPrefix(res, "group/"):
			return EventResource{ResourceType: "AWS::IAM::Group", ResourceName: strings.TrimPrefix(res, "group/")}, true
		}
	case "ec2":
		switch {
		case strings.HasPrefix(res, "instance/"):
			return EventResource{ResourceType: "AWS::EC2::Instance", ResourceName: strings.TrimPrefix(res, "instance/")}, true
		case strings.HasPrefix(res, "vpc/"):
			return EventResource{ResourceType: "AWS::EC2::VPC", ResourceName: strings.TrimPrefix(res, "vpc/")}, true
		case strings.HasPrefix(res, "subnet/"):
			return EventResource{ResourceType: "AWS::EC2::Subnet", ResourceName: strings.TrimPrefix(res, "subnet/")}, true
		case strings.HasPrefix(res, "security-group/"):
			return EventResource{ResourceType: "AWS::EC2::SecurityGroup", ResourceName: strings.TrimPrefix(res, "security-group/")}, true
		}
	case "dynamodb":
		if strings.HasPrefix(res, "table/") {
			return EventResource{ResourceType: "AWS::DynamoDB::Table", ResourceName: strings.TrimPrefix(res, "table/")}, true
		}
	case "sqs":
		return EventResource{ResourceType: "AWS::SQS::Queue", ResourceName: res}, true
	case "sns":
		return EventResource{ResourceType: "AWS::SNS::Topic", ResourceName: res}, true
	case "kms":
		if strings.HasPrefix(res, "key/") {
			return EventResource{ResourceType: "AWS::KMS::Key", ResourceName: strings.TrimPrefix(res, "key/")}, true
		}
		if strings.HasPrefix(res, "alias/") {
			return EventResource{ResourceType: "AWS::KMS::Alias", ResourceName: strings.TrimPrefix(res, "alias/")}, true
		}
	case "secretsmanager":
		if strings.HasPrefix(res, "secret:") {
			return EventResource{ResourceType: "AWS::SecretsManager::Secret", ResourceName: strings.TrimPrefix(res, "secret:")}, true
		}
	case "logs":
		if strings.HasPrefix(res, "log-group:") {
			name := strings.TrimSuffix(strings.TrimPrefix(res, "log-group:"), ":*")
			return EventResource{ResourceType: "AWS::Logs::LogGroup", ResourceName: name}, true
		}
	case "cloudtrail":
		if strings.HasPrefix(res, "trail/") {
			return EventResource{ResourceType: "AWS::CloudTrail::Trail", ResourceName: strings.TrimPrefix(res, "trail/")}, true
		}
	}
	return EventResource{ResourceType: "AWS::Service::Resource", ResourceName: a}, true
}

// InferResources converts a slice of resource ARNs into deduplicated CloudTrail EventResource entries.
func InferResources(arns []string) []EventResource {
	if len(arns) == 0 {
		return []EventResource{}
	}
	seen := make(map[string]struct{}, len(arns))
	out := make([]EventResource, 0, len(arns))
	for _, raw := range arns {
		er, ok := InferResource(raw)
		if !ok {
			continue
		}
		k := er.ResourceType + "\x00" + er.ResourceName
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, er)
	}
	return out
}

func matchesResourceFilter(arns []string, wantName, wantType string) bool {
	for _, raw := range arns {
		er, ok := InferResource(raw)
		if !ok {
			continue
		}
		if wantType != "" && !strings.EqualFold(er.ResourceType, wantType) {
			continue
		}
		if wantName != "" && !strings.EqualFold(er.ResourceName, wantName) && !strings.EqualFold(strings.TrimSpace(raw), wantName) {
			continue
		}
		return true
	}
	return false
}

func encodeNextToken(beforeID int64) string {
	if beforeID <= 0 {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte("id:" + strconv.FormatInt(beforeID, 10)))
}

func decodeNextToken(token string) (int64, error) {
	if token == "" {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0, fmt.Errorf("invalid next token encoding")
	}
	s := string(raw)
	if !strings.HasPrefix(s, "id:") {
		return 0, fmt.Errorf("invalid next token format")
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(s, "id:"), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid next token cursor")
	}
	return id, nil
}

func (s *Service) CountAuditEvents(ctx context.Context, sid, acct string) int {
	if s.db == nil {
		return 0
	}
	s.runBeforeReadHook(ctx)
	var n int
	_ = s.db.ReadDB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_events WHERE session_id = ? AND account_id = ?`,
		sid, acct,
	).Scan(&n)
	return n
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	switch p.Operation {
	case "LookupEvents":
		// handled below
	case "CreateEventDataStore", "GetEventDataStore", "ListEventDataStores", "DeleteEventDataStore",
		"StartQuery", "DescribeQuery", "GetQueryResults":
		return s.handleLake(w, r, p, caller)
	default:
		return false
	}
	var req struct {
		LookupAttributes []struct {
			AttributeKey   string `json:"AttributeKey"`
			AttributeValue string `json:"AttributeValue"`
		} `json:"LookupAttributes"`
		MaxResults int     `json:"MaxResults"`
		StartTime  float64 `json:"StartTime"`
		EndTime    float64 `json:"EndTime"`
		NextToken  string  `json:"NextToken"`
	}
	if len(p.RawBody) > 0 {
		_ = json.Unmarshal(p.RawBody, &req)
	}

	beforeID, err := decodeNextToken(req.NextToken)
	if err != nil {
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"__type":  "InvalidNextTokenException",
			"message": "Invalid NextToken",
		})
		return true
	}

	var f AuditQueryFilter
	for _, attr := range req.LookupAttributes {
		switch attr.AttributeKey {
		case "EventSource":
			f.Service = attr.AttributeValue
		case "EventName":
			f.Action = attr.AttributeValue
		case "Username":
			f.Username = attr.AttributeValue
		case "ResourceName":
			f.ResourceName = attr.AttributeValue
		case "ResourceType":
			f.ResourceType = attr.AttributeValue
		}
	}

	if req.StartTime > 0 {
		f.StartTime = time.Unix(int64(math.Ceil(req.StartTime)), 0).UTC().Format(time.RFC3339)
	}
	if req.EndTime > 0 {
		f.EndTime = time.Unix(int64(math.Floor(req.EndTime)), 0).UTC().Format(time.RFC3339)
	}

	limit := req.MaxResults
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	f.Limit = limit
	f.BeforeID = beforeID

	events, nextID, err := s.QueryAuditEventsFilteredWithCursor(r.Context(), caller.SessionID, caller.AccountID, f)
	if err != nil {
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"__type": "InternalError", "message": err.Error()})
		return true
	}

	type ctEvent struct {
		EventId         string          `json:"EventId"`
		EventName       string          `json:"EventName"`
		EventSource     string          `json:"EventSource"`
		EventTime       int64           `json:"EventTime"`
		Username        string          `json:"Username"`
		CloudTrailEvent string          `json:"CloudTrailEvent"`
		Resources       []EventResource `json:"Resources"`
	}
	out := make([]ctEvent, 0, len(events))
	for _, ev := range events {
		ts, err := time.Parse(time.RFC3339, ev.Timestamp)
		if err != nil {
			ts = time.Now().UTC()
		}
		eventName := ev.Action
		if _, after, ok := strings.Cut(ev.Action, ":"); ok {
			eventName = after
		}
		username := ev.PrincipalARN
		if idx := strings.LastIndex(username, "/"); idx >= 0 && idx+1 < len(username) {
			username = username[idx+1:]
		}
		resources := InferResources(ev.ResourceARNs)
		detail := map[string]any{
			"eventVersion":    "1.09",
			"eventSource":     ev.Service + ".amazonaws.com",
			"eventName":       eventName,
			"awsRegion":       ev.Region,
			"eventTime":       ts.UTC().Format(time.RFC3339),
			"sourceIPAddress": ev.SourceIP,
			"userIdentity": map[string]any{
				"arn":       ev.PrincipalARN,
				"accountId": ev.AccountID,
			},
			"recipientAccountId": ev.AccountID,
			"responseElements": map[string]any{
				"allowed": ev.Allowed,
			},
			"resources": resources,
		}
		if ev.ErrorCode != "" {
			detail["errorCode"] = ev.ErrorCode
		}
		if ev.SourceVpce != "" {
			detail["vpcEndpointId"] = ev.SourceVpce
		}
		detailJSON, _ := json.Marshal(detail)
		out = append(out, ctEvent{
			EventId:         fmt.Sprintf("evt-%d", ev.ID),
			EventName:       eventName,
			EventSource:     ev.Service + ".amazonaws.com",
			EventTime:       ts.Unix(),
			Username:        username,
			CloudTrailEvent: string(detailJSON),
			Resources:       resources,
		})
	}
	resp := map[string]any{"Events": out}
	if nextID > 0 {
		resp["NextToken"] = encodeNextToken(nextID)
	}
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
	return true
}

func (s *Service) handleLake(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	writeJSON := func(code int, v any) {
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	sid, acct, reg := caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	switch p.Operation {
	case "CreateEventDataStore":
		var req struct {
			Name            string `json:"Name"`
			RetentionPeriod int    `json:"RetentionPeriod"`
			MultiRegion     *bool  `json:"MultiRegionEnabled"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if strings.TrimSpace(req.Name) == "" {
			writeJSON(http.StatusBadRequest, map[string]string{"__type": "InvalidParameterException", "message": "Name is required"})
			return true
		}
		ret := req.RetentionPeriod
		if ret <= 0 {
			ret = 90
		}
		mr := true
		if req.MultiRegion != nil {
			mr = *req.MultiRegion
		}
		now := time.Now().UTC().Unix()
		arn := fmt.Sprintf("arn:aws:cloudtrail:%s:%s:eventdatastore/%s-%d", reg, acct, strings.TrimSpace(req.Name), now)
		eds := &eventDataStore{
			EventDataStoreArn: arn,
			Name:              strings.TrimSpace(req.Name),
			Status:            "ENABLED",
			RetentionPeriod:   ret,
			MultiRegion:       mr,
			CreatedTimestamp:  now,
			SessionID:         sid,
			AccountID:         acct,
		}
		s.mu.Lock()
		if s.eds == nil {
			s.eds = make(map[string]*eventDataStore)
		}
		s.eds[sid+"|"+arn] = eds
		s.mu.Unlock()
		writeJSON(http.StatusOK, eds)
		return true

	case "GetEventDataStore":
		var req struct {
			EventDataStore string `json:"EventDataStore"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.mu.RLock()
		var found *eventDataStore
		for _, e := range s.eds {
			if e.SessionID == sid && e.AccountID == acct && (e.EventDataStoreArn == req.EventDataStore || e.Name == req.EventDataStore) {
				cp := *e
				found = &cp
				break
			}
		}
		s.mu.RUnlock()
		if found == nil {
			writeJSON(http.StatusBadRequest, map[string]string{"__type": "EventDataStoreNotFoundException", "message": "Event data store not found"})
			return true
		}
		writeJSON(http.StatusOK, found)
		return true

	case "ListEventDataStores":
		s.mu.RLock()
		out := make([]eventDataStore, 0)
		for _, e := range s.eds {
			if e.SessionID == sid && e.AccountID == acct {
				out = append(out, *e)
			}
		}
		s.mu.RUnlock()
		writeJSON(http.StatusOK, map[string]any{"EventDataStores": out})
		return true

	case "DeleteEventDataStore":
		var req struct {
			EventDataStore string `json:"EventDataStore"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.mu.Lock()
		for k, e := range s.eds {
			if e.SessionID == sid && e.AccountID == acct && (e.EventDataStoreArn == req.EventDataStore || e.Name == req.EventDataStore) {
				delete(s.eds, k)
			}
		}
		s.mu.Unlock()
		writeJSON(http.StatusOK, map[string]any{})
		return true

	case "StartQuery":
		var req struct {
			QueryStatement string `json:"QueryStatement"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		events, _ := s.QueryAuditEventsFiltered(r.Context(), sid, acct, AuditQueryFilter{Limit: 500})
		rows, ok := runCloudTrailLakeSQL(r.Context(), req.QueryStatement, events)
		if !ok {
			sqlLower := strings.ToLower(req.QueryStatement)
			filter := AuditQueryFilter{Limit: 50}
			if idx := strings.Index(sqlLower, "limit "); idx >= 0 {
				rest := strings.TrimSpace(sqlLower[idx+6:])
				if fields := strings.Fields(rest); len(fields) > 0 {
					if n, err := strconv.Atoi(strings.TrimSuffix(fields[0], ";")); err == nil && n > 0 && n <= 200 {
						filter.Limit = n
					}
				}
			}
			extractQuoted := func(marker string) string {
				idx := strings.Index(sqlLower, marker)
				if idx < 0 {
					return ""
				}
				rest := strings.TrimSpace(req.QueryStatement[idx+len(marker):])
				if strings.HasPrefix(rest, "'") || strings.HasPrefix(rest, "\"") {
					q := rest[0]
					if end := strings.IndexByte(rest[1:], q); end >= 0 {
						return rest[1 : 1+end]
					}
				}
				return ""
			}
			if v := extractQuoted("service ="); v != "" {
				filter.Service = v
			}
			if v := extractQuoted("eventsource ="); v != "" {
				filter.Service = strings.TrimSuffix(v, ".amazonaws.com")
			}
			if v := extractQuoted("eventname ="); v != "" {
				filter.Action = v
			}
			if strings.Contains(sqlLower, "errorcode !=") || strings.Contains(sqlLower, "errorcode is not null") || strings.Contains(sqlLower, "allowed = false") {
				filter.Status = "denied"
			}
			filtered, _ := s.QueryAuditEventsFiltered(r.Context(), sid, acct, filter)
			rows = make([][]map[string]string, 0, len(filtered))
			for _, ev := range filtered {
				_, evName, found := strings.Cut(ev.Action, ":")
				if !found {
					evName = ev.Action
				}
				rows = append(rows, []map[string]string{
					{"eventTime": ev.Timestamp},
					{"eventSource": ev.Service + ".amazonaws.com"},
					{"eventName": evName},
					{"awsRegion": ev.Region},
					{"userIdentity": ev.PrincipalARN},
					{"errorCode": ev.ErrorCode},
				})
			}
		}
		qid := fmt.Sprintf("lake-%d", time.Now().UTC().UnixNano())
		q := &lakeQuery{
			QueryId:         qid,
			QueryStatus:     "FINISHED",
			QueryString:     req.QueryStatement,
			QueryResultRows: rows,
			SessionID:       sid,
			AccountID:       acct,
		}
		s.mu.Lock()
		if s.lakeQueries == nil {
			s.lakeQueries = make(map[string]*lakeQuery)
		}
		s.lakeQueries[qid] = q
		s.mu.Unlock()
		writeJSON(http.StatusOK, map[string]any{"QueryId": qid})
		return true

	case "DescribeQuery":
		var req struct {
			QueryId string `json:"QueryId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.mu.RLock()
		q, ok := s.lakeQueries[req.QueryId]
		s.mu.RUnlock()
		if !ok || q.SessionID != sid || q.AccountID != acct {
			writeJSON(http.StatusBadRequest, map[string]string{"__type": "QueryIdNotFoundException", "message": "Query not found"})
			return true
		}
		writeJSON(http.StatusOK, map[string]any{
			"QueryId":     q.QueryId,
			"QueryString": q.QueryString,
			"QueryStatus": q.QueryStatus,
		})
		return true

	case "GetQueryResults":
		var req struct {
			QueryId string `json:"QueryId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.mu.RLock()
		q, ok := s.lakeQueries[req.QueryId]
		s.mu.RUnlock()
		if !ok || q.SessionID != sid || q.AccountID != acct {
			writeJSON(http.StatusBadRequest, map[string]string{"__type": "QueryIdNotFoundException", "message": "Query not found"})
			return true
		}
		writeJSON(http.StatusOK, map[string]any{
			"QueryStatus":     q.QueryStatus,
			"QueryResultRows": q.QueryResultRows,
		})
		return true
	}
	return false
}

var lakeFromRe = regexp.MustCompile(`(?i)\bfrom\s+[a-z0-9_"-]+`)

// runCloudTrailLakeSQL runs read-only SELECT queries against an ephemeral in-memory SQLite table
// populated with the session's audit events. Returns (nil, false) on unsafe or unparseable SQL.
func runCloudTrailLakeSQL(ctx context.Context, rawSQL string, events []AuditEventRecord) ([][]map[string]string, bool) {
	q := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rawSQL), ";"))
	qLower := strings.ToLower(q)
	if !strings.HasPrefix(qLower, "select ") {
		return nil, false
	}
	// Reject any stacked statements or mutating keywords.
	if strings.Contains(q, ";") {
		return nil, false
	}
	rewritten := lakeFromRe.ReplaceAllString(q, "FROM cloudtrail_events")
	memDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, false
	}
	defer memDB.Close()
	_, err = memDB.ExecContext(ctx, `CREATE TABLE cloudtrail_events (
		eventTime TEXT,
		eventSource TEXT,
		eventName TEXT,
		awsRegion TEXT,
		userIdentity TEXT,
		errorCode TEXT,
		service TEXT,
		action TEXT,
		accountId TEXT,
		allowed INTEGER
	)`)
	if err != nil {
		return nil, false
	}
	stmt, err := memDB.PrepareContext(ctx, `INSERT INTO cloudtrail_events (eventTime, eventSource, eventName, awsRegion, userIdentity, errorCode, service, action, accountId, allowed) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return nil, false
	}
	for _, ev := range events {
		_, evName, found := strings.Cut(ev.Action, ":")
		if !found {
			evName = ev.Action
		}
		allowed := 0
		if ev.Allowed {
			allowed = 1
		}
		_, _ = stmt.ExecContext(ctx, ev.Timestamp, ev.Service+".amazonaws.com", evName, ev.Region, ev.PrincipalARN, ev.ErrorCode, ev.Service, ev.Action, ev.AccountID, allowed)
	}
	_ = stmt.Close()

	rows, err := memDB.QueryContext(ctx, rewritten)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil || len(cols) == 0 {
		return nil, false
	}
	out := make([][]map[string]string, 0)
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			continue
		}
		row := make([]map[string]string, 0, len(cols))
		for i, col := range cols {
			sVal := ""
			switch v := vals[i].(type) {
			case nil:
				sVal = ""
			case []byte:
				sVal = string(v)
			default:
				sVal = fmt.Sprint(v)
			}
			row = append(row, map[string]string{col: sVal})
		}
		out = append(out, row)
	}
	return out, true
}
