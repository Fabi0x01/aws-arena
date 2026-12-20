package gateway

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

const maxAuditResourceARNs = 50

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
	ResourceARNs []string  `json:"resource_arns,omitempty"`
	Allowed      bool      `json:"allowed"`
	Timestamp    time.Time `json:"timestamp"`
}

func normalizeAuditResourceARNs(arns []string) []string {
	if len(arns) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(arns))
	out := make([]string, 0, min(len(arns), maxAuditResourceARNs))
	for _, raw := range arns {
		a := strings.TrimSpace(raw)
		if a == "" || a == "*" {
			continue
		}
		if _, dup := seen[a]; dup {
			continue
		}
		seen[a] = struct{}{}
		out = append(out, a)
		if len(out) >= maxAuditResourceARNs {
			break
		}
	}
	return out
}

func recordAudit(ctx context.Context, store *db.Store, ev AuditEvent) {
	if store == nil || IsInternalCall(ctx) {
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
	normARNs := normalizeAuditResourceARNs(ev.ResourceARNs)
	arnsJSON := "[]"
	if b, err := json.Marshal(normARNs); err == nil {
		arnsJSON = string(b)
	}
	_, _ = store.DB().ExecContext(ctx,
		`INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, source_ip, source_vpce, allowed, error_code, resource_arns, timestamp)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.SessionID, ev.AccountID, ev.Region, ev.Service, ev.Action, ev.PrincipalARN,
		ev.SourceIP, ev.SourceVpce, allowed, ev.ErrorCode, arnsJSON, ts.UTC().Format(time.RFC3339),
	)
}
