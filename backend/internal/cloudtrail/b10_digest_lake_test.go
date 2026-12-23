package cloudtrail

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestCloudTrailDigestChainingAndLakeQuery(t *testing.T) {
	var uploadedKeys []string
	env := newCTTestEnv(t, "111111111111", []string{"us-east-1"}, func(w http.ResponseWriter, r *http.Request, _ *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		uploadedKeys = append(uploadedKeys, r.URL.Path)
		w.WriteHeader(http.StatusOK)
		return true
	}, nil)

	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = env.store.DB().ExecContext(context.Background(),
		`INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, source_ip, allowed, error_code, resource_arns, timestamp)
		 VALUES (?, ?, 'us-east-1', 's3', 's3:PutObject', 'arn:aws:iam::111111111111:role/Admin', '10.0.0.1', 1, '', '[]', ?)`,
		env.sid, env.acct, now)
	_, _ = env.store.DB().ExecContext(context.Background(),
		`INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, source_ip, allowed, error_code, resource_arns, timestamp)
		 VALUES (?, ?, 'us-east-1', 'kms', 'kms:Decrypt', 'arn:aws:iam::111111111111:role/Admin', '10.0.0.1', 0, 'AccessDenied', '[]', ?)`,
		env.sid, env.acct, now)

	// Verify CloudTrail Lake EDS + SQL Query.
	call := func(op string, payload any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(payload)
		rr := httptest.NewRecorder()
		if !env.ctSvc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw)), &gateway.ParsedRequest{
			Service: "cloudtrail", Operation: op, Region: "us-east-1", RawBody: raw,
		}, env.caller) {
			t.Fatalf("HandleAWS returned false for %s", op)
		}
		return rr
	}
	eds := call("CreateEventDataStore", map[string]any{"Name": "security-lake", "RetentionPeriod": 30})
	if eds.Code != 200 || !strings.Contains(eds.Body.String(), "security-lake") {
		t.Fatalf("CreateEventDataStore failed: %d %s", eds.Code, eds.Body.String())
	}
	if list := call("ListEventDataStores", map[string]any{}); !strings.Contains(list.Body.String(), "security-lake") {
		t.Fatalf("ListEventDataStores unexpected: %s", list.Body.String())
	}
	sq := call("StartQuery", map[string]any{"QueryStatement": "SELECT * FROM security-lake WHERE service = 'kms' LIMIT 5"})
	if sq.Code != 200 {
		t.Fatalf("StartQuery failed: %d %s", sq.Code, sq.Body.String())
	}
	var sqResp struct {
		QueryId string `json:"QueryId"`
	}
	_ = json.Unmarshal(sq.Body.Bytes(), &sqResp)
	qr := call("GetQueryResults", map[string]any{"QueryId": sqResp.QueryId})
	if qr.Code != 200 || !strings.Contains(qr.Body.String(), "kms.amazonaws.com") || strings.Contains(qr.Body.String(), "s3.amazonaws.com") {
		t.Fatalf("GetQueryResults unexpected: %d %s", qr.Code, qr.Body.String())
	}

	// Verify LogFileValidationEnabled triggers CloudTrail-Digest S3 upload.
	dm := NewDeliveryManager(DeliveryConfig{
		Store:          env.store,
		Gateway:        env.gw,
		CallerProvider: func(string) *sts.CallerIdentity { return env.caller },
		S3PutPolicyEval: func(context.Context, string, string, string, string, string) (bool, string, string) {
			return true, env.acct, ""
		},
	})
	tr := trailInfo{
		AccountID:                env.acct,
		HomeRegion:               "us-east-1",
		Name:                     "val-trail",
		TrailARN:                 "arn:aws:cloudtrail:us-east-1:" + env.acct + ":trail/val-trail",
		S3BucketName:             "audit-bkt",
		IsMultiRegionTrail:       true,
		LogFileValidationEnabled: true,
	}
	if err := dm.deliverTrail(context.Background(), nil, nil, env.sid, tr); err != nil {
		t.Fatalf("deliverTrail: %v", err)
	}
	hasLog, hasDigest := false, false
	for _, k := range uploadedKeys {
		if strings.Contains(k, "/CloudTrail/") {
			hasLog = true
		}
		if strings.Contains(k, "/CloudTrail-Digest/") {
			hasDigest = true
		}
	}
	if !hasLog || !hasDigest {
		t.Fatalf("expected both log and digest uploaded, got keys=%v", uploadedKeys)
	}

	// Verify real SQLite GROUP BY / COUNT(*) on CloudTrail Lake query.
	sqAgg := call("StartQuery", map[string]any{"QueryStatement": "SELECT service, COUNT(*) AS cnt FROM security-lake GROUP BY service ORDER BY service"})
	var sqAggResp struct {
		QueryId string `json:"QueryId"`
	}
	_ = json.Unmarshal(sqAgg.Body.Bytes(), &sqAggResp)
	qrAgg := call("GetQueryResults", map[string]any{"QueryId": sqAggResp.QueryId})
	if qrAgg.Code != 200 || !strings.Contains(qrAgg.Body.String(), `"cnt":"1"`) || !strings.Contains(qrAgg.Body.String(), `"service":"kms"`) || !strings.Contains(qrAgg.Body.String(), `"service":"s3"`) {
		t.Fatalf("expected GROUP BY SQLite results, got %d %s", qrAgg.Code, qrAgg.Body.String())
	}
}
