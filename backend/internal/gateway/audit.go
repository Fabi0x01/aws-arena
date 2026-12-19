package gateway

import (
	"context"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

// AuditEvent captures a CloudTrail-compatible management event recorded by the Gateway.
type AuditEvent struct {
	SessionID    string    `json:"session_id"`
	AccountID    string    `json:"account_id"`
	Region       string    `json:"region"`
	Service      string    `json:"service"`
	Action       string    `json:"action"`
	PrincipalARN string    `json:"principal_arn"`
	SourceIP     string    `json:"source_ip"`
	SourceVpce   string    `json:"source_vpce"`
	ErrorCode    string    `json:"error_code"`
	Allowed      bool      `json:"allowed"`
	Timestamp    time.Time `json:"timestamp"`
}

func recordAudit(ctx context.Context, store *db.Store, ev AuditEvent) {
	if store == nil {
		return
	}
	allowed := 0
	if ev.Allowed {
		allowed = 1
	}
	ts := ev.Timestamp
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	_, _ = store.DB().ExecContext(ctx,
		`INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, source_ip, source_vpce, allowed, error_code, timestamp)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.SessionID, ev.AccountID, ev.Region, ev.Service, ev.Action, ev.PrincipalARN,
		ev.SourceIP, ev.SourceVpce, allowed, ev.ErrorCode, ts.UTC().Format(time.RFC3339),
	)
}
