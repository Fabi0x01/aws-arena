package cloudtrail

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

// AuditEventRecord represents a single persisted API audit entry from the Go Gateway.
type AuditEventRecord struct {
	ID           int64  `json:"id"`
	SessionID    string `json:"session_id"`
	AccountID    string `json:"account_id"`
	Region       string `json:"region"`
	Service      string `json:"service"`
	Action       string `json:"action"`
	PrincipalARN string `json:"principal_arn"`
	SourceIP     string `json:"source_ip"`
	SourceVpce   string `json:"source_vpce"`
	Allowed      bool   `json:"allowed"`
	ErrorCode    string `json:"error_code"`
	Timestamp    string `json:"timestamp"`
}

// Service implements Go-authoritative CloudTrail LookupEvents backed by SQLite audit_events.
// All other CloudTrail control-plane operations return false so the Gateway proxies them to aws-emulator.
type Service struct {
	db *db.Store
}

func NewService(database *db.Store) *Service {
	return &Service{db: database}
}

// AuditQueryFilter defines optional server-side filters for CloudTrail audit event queries.
type AuditQueryFilter struct {
	Service  string
	Action   string
	Username string
	Region   string
	Status   string // "allowed" | "denied"
	Limit    int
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
	if s.db == nil {
		return []AuditEventRecord{}, nil
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	query := `SELECT id, session_id, account_id, region, service, action, principal_arn, source_ip, source_vpce, allowed, error_code, timestamp
		FROM audit_events
		WHERE session_id = ? AND account_id = ?`
	args := []any{sid, acct}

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
		query += " AND (LOWER(action) = LOWER(?) OR LOWER(action) LIKE LOWER(?))"
		args = append(args, act, "%:"+act)
	}
	if f.Username != "" {
		query += " AND LOWER(principal_arn) LIKE LOWER(?)"
		args = append(args, "%"+strings.TrimSpace(f.Username)+"%")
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
	query += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.DB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]AuditEventRecord, 0)
	for rows.Next() {
		var r AuditEventRecord
		var allowed int
		if err := rows.Scan(
			&r.ID, &r.SessionID, &r.AccountID, &r.Region, &r.Service,
			&r.Action, &r.PrincipalARN, &r.SourceIP, &r.SourceVpce,
			&allowed, &r.ErrorCode, &r.Timestamp,
		); err != nil {
			return nil, err
		}
		r.Allowed = allowed != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) CountAuditEvents(ctx context.Context, sid, acct string) int {
	if s.db == nil {
		return 0
	}
	var n int
	_ = s.db.DB().QueryRowContext(ctx,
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
	}
	if len(p.RawBody) > 0 {
		_ = json.Unmarshal(p.RawBody, &req)
	}

	var svcFilter, actFilter, userFilter string
	for _, attr := range req.LookupAttributes {
		switch attr.AttributeKey {
		case "EventSource":
			svcFilter = attr.AttributeValue
		case "EventName":
			actFilter = attr.AttributeValue
		case "Username":
			userFilter = attr.AttributeValue
		}
	}

	limit := req.MaxResults
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	events, err := s.QueryAuditEvents(r.Context(), caller.SessionID, caller.AccountID, svcFilter, actFilter, userFilter, limit)
	if err != nil {
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"__type": "InternalError", "message": err.Error()})
		return true
	}

	type ctEvent struct {
		EventId         string `json:"EventId"`
		EventName       string `json:"EventName"`
		EventSource     string `json:"EventSource"`
		EventTime       int64  `json:"EventTime"`
		Username        string `json:"Username"`
		CloudTrailEvent string `json:"CloudTrailEvent"`
		Resources       []any  `json:"Resources"`
	}
	out := make([]ctEvent, 0, len(events))
	for _, ev := range events {
		ts, err := time.Parse(time.RFC3339, ev.Timestamp)
		if err != nil {
			ts = time.Now().UTC()
		}
		unix := float64(ts.Unix())
		if req.StartTime > 0 && unix < req.StartTime {
			continue
		}
		if req.EndTime > 0 && unix > req.EndTime {
			continue
		}
		eventName := ev.Action
		if _, after, ok := strings.Cut(ev.Action, ":"); ok {
			eventName = after
		}
		username := ev.PrincipalARN
		if idx := strings.LastIndex(username, "/"); idx >= 0 && idx+1 < len(username) {
			username = username[idx+1:]
		}
		detail := map[string]any{
			"eventVersion":    "1.09",
			"eventSource":     ev.Service + ".amazonaws.com",
			"eventName":       eventName,
			"awsRegion":       ev.Region,
			"eventTime":       ts.Format(time.RFC3339),
			"sourceIPAddress": ev.SourceIP,
			"userIdentity": map[string]any{
				"arn":       ev.PrincipalARN,
				"accountId": ev.AccountID,
			},
			"recipientAccountId": ev.AccountID,
			"responseElements": map[string]any{
				"allowed": ev.Allowed,
			},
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
			Resources:       []any{},
		})
	}
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{"Events": out})
	return true
}
