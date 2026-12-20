package cloudtrail

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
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
// All other CloudTrail control-plane operations return false so the Gateway proxies them to aws-emulator.
type Service struct {
	db             *db.Store
	mu             sync.RWMutex
	beforeReadHook func(context.Context) error
}

func NewService(database *db.Store) *Service {
	return &Service{db: database}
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
	if p.Operation != "LookupEvents" {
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
