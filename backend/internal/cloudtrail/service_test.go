package cloudtrail

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestLookupEventsAccountIsolationAndFilters(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "ct.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	now := time.Now().UTC().Format(time.RFC3339)
	insert := func(sid, acct, reg, svc, act, prin string, allowed int, errCode string) {
		_, err := d.DB().Exec(
			`INSERT INTO audit_events(session_id, account_id, region, service, action, principal_arn, source_ip, source_vpce, allowed, error_code, timestamp)
			 VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			sid, acct, reg, svc, act, prin, "127.0.0.1", "", allowed, errCode, now,
		)
		if err != nil {
			t.Fatalf("insert audit_event: %v", err)
		}
	}
	insert("s1", "111111111111", "us-east-1", "s3", "s3:PutObject", "arn:aws:iam::111111111111:role/Admin", 1, "")
	insert("s1", "111111111111", "us-east-1", "secretsmanager", "secretsmanager:GetSecretValue", "arn:aws:iam::111111111111:role/AppRole", 0, "AccessDenied")
	insert("s1", "222222222222", "us-east-1", "s3", "s3:DeleteBucket", "arn:aws:iam::222222222222:role/OtherAdmin", 1, "")

	svc := NewService(d)
	c1 := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	// Non-LookupEvents ops must return false so Gateway proxies them to aws-emulator.
	reqCT := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(`{}`)))
	rrCT := httptest.NewRecorder()
	if svc.HandleAWS(rrCT, reqCT, &gateway.ParsedRequest{Service: "cloudtrail", Operation: "CreateTrail"}, c1) {
		t.Fatalf("expected CreateTrail to pass through (return false)")
	}

	// LookupEvents must strictly isolate account 111111111111 from 222222222222.
	reqAll := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(`{}`)))
	rrAll := httptest.NewRecorder()
	if !svc.HandleAWS(rrAll, reqAll, &gateway.ParsedRequest{Service: "cloudtrail", Operation: "LookupEvents"}, c1) {
		t.Fatalf("expected LookupEvents handled")
	}
	if rrAll.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rrAll.Code, rrAll.Body.String())
	}
	if strings.Contains(rrAll.Body.String(), "DeleteBucket") || strings.Contains(rrAll.Body.String(), "222222222222") {
		t.Fatalf("cross-account audit leakage: %s", rrAll.Body.String())
	}

	// LookupAttributes filter by EventName.
	body, _ := json.Marshal(map[string]any{
		"LookupAttributes": []map[string]string{
			{"AttributeKey": "EventName", "AttributeValue": "GetSecretValue"},
			{"AttributeKey": "EventSource", "AttributeValue": "secretsmanager.amazonaws.com"},
		},
	})
	reqF := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	rrF := httptest.NewRecorder()
	svc.HandleAWS(rrF, reqF, &gateway.ParsedRequest{Service: "cloudtrail", Operation: "LookupEvents", RawBody: body}, c1)
	var parsed struct {
		Events []struct {
			EventName       string `json:"EventName"`
			EventSource     string `json:"EventSource"`
			Username        string `json:"Username"`
			CloudTrailEvent string `json:"CloudTrailEvent"`
		} `json:"Events"`
	}
	if err := json.Unmarshal(rrF.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(parsed.Events) != 1 || parsed.Events[0].EventName != "GetSecretValue" || parsed.Events[0].Username != "AppRole" {
		t.Fatalf("unexpected filtered events: %+v", parsed.Events)
	}
	if !strings.Contains(parsed.Events[0].CloudTrailEvent, "AccessDenied") {
		t.Fatalf("expected errorCode AccessDenied inside CloudTrailEvent: %s", parsed.Events[0].CloudTrailEvent)
	}

	if got, _ := svc.QueryAuditEvents(context.Background(), "s1", "111111111111", "s3", "", "", 10); len(got) != 1 {
		t.Fatalf("expected 1 s3 audit event, got %d", len(got))
	}

	// M12: QueryAuditEventsFiltered supports region, status, and username filters with strict isolation.
	insert("s1", "111111111111", "us-west-2", "ec2", "ec2:RunInstances", "arn:aws:iam::111111111111:role/DevRole", 0, "UnauthorizedOperation")
	denied, err := svc.QueryAuditEventsFiltered(context.Background(), "s1", "111111111111", AuditQueryFilter{Status: "denied"})
	if err != nil || len(denied) != 2 {
		t.Fatalf("expected 2 denied events, got %d (err=%v)", len(denied), err)
	}
	west, err := svc.QueryAuditEventsFiltered(context.Background(), "s1", "111111111111", AuditQueryFilter{Region: "us-west-2"})
	if err != nil || len(west) != 1 || west[0].Service != "ec2" {
		t.Fatalf("expected 1 us-west-2 event, got %+v (err=%v)", west, err)
	}
	allowedAdmin, err := svc.QueryAuditEventsFiltered(context.Background(), "s1", "111111111111", AuditQueryFilter{Status: "allowed", Username: "Admin"})
	if err != nil || len(allowedAdmin) != 1 || allowedAdmin[0].Service != "s3" {
		t.Fatalf("expected 1 allowed Admin event, got %+v (err=%v)", allowedAdmin, err)
	}
}
