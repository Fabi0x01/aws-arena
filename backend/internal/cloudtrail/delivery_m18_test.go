package cloudtrail

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
	_ "modernc.org/sqlite"
)

type funcHandler func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool

func (f funcHandler) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	return f(w, r, p, caller)
}

type ctTestEnv struct {
	store    *db.Store
	iamStore *iam.Store
	eval     *iam.Evaluator
	stsSvc   *sts.Service
	sm       *arena.SessionManager
	gw       *gateway.Gateway
	ctSvc    *Service
	caller   *sts.CallerIdentity
	sid      string
	acct     string
	regions  []string
}

func newCTTestEnv(t *testing.T, acct string, regions []string, s3Handler, ctMockHandler funcHandler) *ctTestEnv {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "ct_m18.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	iamStore := iam.NewStore(store)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(store, iamStore, eval)
	fake := dockerctl.NewFakeClient()
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		line := strings.Join(cmd, " ")
		if strings.Contains(line, "ca.pem") {
			return "FAKECA", "", 0, nil
		}
		if strings.Contains(line, "emulator_credentials") {
			return "[default]\naws_access_key_id = emuak\naws_secret_access_key = emusk\n", "", 0, nil
		}
		return "", "", 0, nil
	}
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(store, fake, emu, nil)

	ctx := context.Background()
	sess, err := sm.StartSession(ctx, arena.StartSessionRequest{
		AccountID:            acct,
		Regions:              regions,
		StartingPrincipalARN: "arn:aws:iam::" + acct + ":role/Admin",
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	sid := sess.ID
	roleARN, _ := iamStore.CreateRole(ctx, sid, acct, "Admin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "*"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	_ = iamStore.PutInlinePolicy(ctx, sid, roleARN, "AllowAll", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sid)
	caller, err := stsSvc.SeedPrincipal(ctx, sid, acct, roleARN, false)
	if err != nil {
		t.Fatalf("SeedPrincipal: %v", err)
	}

	ctSvc := NewService(store)
	extra := map[string]gateway.ServiceHandler{
		"cloudtrail": funcHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
			if ctSvc.HandleAWS(w, r, p, c) {
				return true
			}
			if ctMockHandler != nil {
				return ctMockHandler(w, r, p, c)
			}
			return false
		}),
	}
	if s3Handler != nil {
		extra["s3"] = s3Handler
	}
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, store, extra)
	return &ctTestEnv{
		store:    store,
		iamStore: iamStore,
		eval:     eval,
		stsSvc:   stsSvc,
		sm:       sm,
		gw:       gw,
		ctSvc:    ctSvc,
		caller:   caller,
		sid:      sid,
		acct:     acct,
		regions:  regions,
	}
}

func makeS3PolicyEval(iamStore *iam.Store, eval *iam.Evaluator) S3PutPolicyEvaluator {
	return func(pctx context.Context, sid, trailAcct, bucket, key, trailARN string) (bool, string, string) {
		all, err := iamStore.ListResourcePolicies(pctx, sid)
		if err != nil {
			return false, "", "failed listing bucket policies"
		}
		ownerAcct := ""
		suffix := ":" + bucket
		for arn := range all {
			if !strings.HasPrefix(arn, "arn:aws:s3::") || strings.HasPrefix(arn, "arn:aws:s3:::") || !strings.HasSuffix(arn, suffix) {
				continue
			}
			rest := strings.TrimPrefix(arn, "arn:aws:s3::")
			acct, b, ok := strings.Cut(rest, ":")
			if !ok || b != bucket || acct == "" {
				continue
			}
			if ownerAcct != "" && ownerAcct != acct {
				return false, "", "ambiguous bucket policy owner"
			}
			ownerAcct = acct
		}
		if ownerAcct == "" {
			if doc, _ := iamStore.GetResourcePolicy(pctx, sid, "arn:aws:s3:::"+bucket); doc != nil {
				ownerAcct = trailAcct
			}
		}
		if ownerAcct == "" {
			return false, "", "no bucket policy granting cloudtrail.amazonaws.com s3:PutObject"
		}
		dec := eval.Evaluate(pctx, sid, iam.EvalRequest{
			AccountID:    ownerAcct,
			PrincipalARN: "cloudtrail.amazonaws.com",
			Action:       "s3:PutObject",
			Resource:     "arn:aws:s3:::" + bucket + "/" + strings.TrimPrefix(key, "/"),
			Context: map[string]string{
				"aws:SourceArn":     trailARN,
				"aws:SourceAccount": trailAcct,
				"s3:x-amz-acl":      "bucket-owner-full-control",
			},
		})
		if !dec.Allowed || dec.MatchedSource != "resource_policy" {
			return false, ownerAcct, dec.Reason
		}
		return true, ownerAcct, dec.Reason
	}
}

func insertAuditRow(t *testing.T, d *db.Store, sid, acct, reg, svc, act, prin, srcIP, vpce string, allowed int, errCode string, arns []string, ts time.Time) {
	t.Helper()
	rawARNs, _ := json.Marshal(arns)
	if len(arns) == 0 {
		rawARNs = []byte("[]")
	}
	_, err := d.DB().Exec(
		`INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, source_ip, source_vpce, allowed, error_code, resource_arns, timestamp)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sid, acct, reg, svc, act, prin, srcIP, vpce, allowed, errCode, string(rawARNs), ts.UTC().Format(time.RFC3339),
	)
	if err != nil {
		t.Fatalf("insertAuditRow: %v", err)
	}
}

func gunzipJSON(t *testing.T, gz []byte) map[string]any {
	t.Helper()
	gr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer gr.Close()
	raw, err := io.ReadAll(gr)
	if err != nil {
		t.Fatalf("read gzip payload: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal gunzipped JSON: %v (raw=%s)", err, string(raw))
	}
	return out
}

func TestAuditEventsMigrationResourceARNsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pre_m18.db")
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	_, err = raw.Exec(`
		CREATE TABLE audit_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			account_id TEXT NOT NULL,
			region TEXT NOT NULL,
			service TEXT NOT NULL,
			action TEXT NOT NULL,
			principal_arn TEXT NOT NULL,
			source_ip TEXT NOT NULL DEFAULT '',
			source_vpce TEXT NOT NULL DEFAULT '',
			allowed INTEGER NOT NULL,
			error_code TEXT NOT NULL DEFAULT '',
			timestamp TEXT NOT NULL
		);
		INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, source_ip, source_vpce, allowed, error_code, timestamp)
		VALUES ('s-old', '111111111111', 'us-east-1', 's3', 's3:ListBuckets', 'arn:aws:iam::111111111111:role/Admin', '10.0.0.1', '', 1, '', '2026-01-01T00:00:00Z');
	`)
	if err != nil {
		t.Fatalf("seed legacy audit_events: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	st, err := db.Open(path)
	if err != nil {
		t.Fatalf("db.Open migrate: %v", err)
	}
	var arns string
	if err := st.DB().QueryRow(`SELECT resource_arns FROM audit_events WHERE session_id='s-old'`).Scan(&arns); err != nil {
		t.Fatalf("query resource_arns: %v", err)
	}
	if arns != "[]" {
		t.Fatalf("expected default '[]', got %q", arns)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	// Re-open must be idempotent and keep data intact.
	st2, err := db.Open(path)
	if err != nil {
		t.Fatalf("db.Open reopen: %v", err)
	}
	defer st2.Close()
	var count int
	if err := st2.DB().QueryRow(`SELECT COUNT(*) FROM audit_events WHERE session_id='s-old'`).Scan(&count); err != nil {
		t.Fatalf("count audit_events: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 preserved row, got %d", count)
	}
}

func TestLookupEventsResourcesFiltersTimeAndPagination(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "lookup_m18.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	base := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	sid := "s-m18"
	acct := "111111111111"

	// Insert 3 older matching events before 60 newer non-matching events.
	insertAuditRow(t, d, sid, acct, "us-east-1", "s3", "s3:PutObject", "arn:aws:iam::111111111111:role/Admin", "10.0.0.1", "", 1, "",
		[]string{"arn:aws:s3:::my-logs/app/a.log", "arn:aws:iam::111111111111:role/Worker"}, base.Add(1*time.Minute))
	insertAuditRow(t, d, sid, acct, "us-east-1", "lambda", "lambda:InvokeFunction", "arn:aws:iam::111111111111:role/Admin", "10.0.0.1", "", 1, "",
		[]string{"arn:aws:lambda:us-east-1:111111111111:function:processor:1"}, base.Add(2*time.Minute))
	insertAuditRow(t, d, sid, acct, "us-east-1", "s3", "s3:CreateBucket", "arn:aws:iam::111111111111:user/Alice", "10.0.0.2", "", 1, "",
		[]string{"arn:aws:s3:::my-logs"}, base.Add(3*time.Minute))

	// Corrupt JSON row must be tolerated cleanly as [].
	_, err = d.DB().Exec(
		`INSERT INTO audit_events (session_id, account_id, region, service, action, principal_arn, source_ip, source_vpce, allowed, error_code, resource_arns, timestamp)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sid, acct, "us-east-1", "ec2", "ec2:DescribeInstances", "arn:aws:iam::111111111111:role/Admin", "10.0.0.3", "", 1, "", "{bad-json", base.Add(4*time.Minute).Format(time.RFC3339),
	)
	if err != nil {
		t.Fatalf("insert bad json row: %v", err)
	}

	// 60 newer events that would have crowded out LIMIT 50 without SQL time filtering.
	for i := 0; i < 60; i++ {
		insertAuditRow(t, d, sid, acct, "us-east-1", "dynamodb", "dynamodb:PutItem", "arn:aws:iam::111111111111:role/Batch", "10.0.1.1", "", 1, "",
			[]string{"arn:aws:dynamodb:us-east-1:111111111111:table/orders"}, base.Add(time.Duration(10+i)*time.Minute))
	}

	svc := NewService(d)
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct}

	callLookup := func(payload map[string]any) (int, map[string]any) {
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw))
		rr := httptest.NewRecorder()
		if !svc.HandleAWS(rr, req, &gateway.ParsedRequest{Service: "cloudtrail", Operation: "LookupEvents", RawBody: raw}, caller) {
			t.Fatalf("expected LookupEvents handled")
		}
		var out map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal response: %v (%s)", err, rr.Body.String())
		}
		return rr.Code, out
	}

	// 1. SQL StartTime/EndTime pushes filter before LIMIT so older events are NOT hidden.
	code, resp := callLookup(map[string]any{
		"StartTime":  float64(base.Add(30 * time.Second).Unix()),
		"EndTime":    float64(base.Add(3*time.Minute + 30*time.Second).Unix()),
		"MaxResults": 50,
	})
	if code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %+v", code, resp)
	}
	evs := resp["Events"].([]any)
	if len(evs) != 3 {
		t.Fatalf("expected 3 older events within time range, got %d", len(evs))
	}
	// Verify inferred Resources on s3:CreateBucket (newest of the 3) and lambda:InvokeFunction.
	ev0 := evs[0].(map[string]any)
	res0 := ev0["Resources"].([]any)
	if len(res0) != 1 || res0[0].(map[string]any)["ResourceType"] != "AWS::S3::Bucket" || res0[0].(map[string]any)["ResourceName"] != "my-logs" {
		t.Fatalf("unexpected bucket resource inference: %+v", res0)
	}
	ev1 := evs[1].(map[string]any)
	res1 := ev1["Resources"].([]any)
	if len(res1) != 1 || res1[0].(map[string]any)["ResourceType"] != "AWS::Lambda::Function" || res1[0].(map[string]any)["ResourceName"] != "processor" {
		t.Fatalf("unexpected lambda resource inference: %+v", res1)
	}
	ev2 := evs[2].(map[string]any)
	res2 := ev2["Resources"].([]any)
	if len(res2) != 2 || res2[0].(map[string]any)["ResourceType"] != "AWS::S3::Object" || res2[1].(map[string]any)["ResourceType"] != "AWS::IAM::Role" {
		t.Fatalf("unexpected object/role resource inference: %+v", res2)
	}

	// 2. ResourceName + ResourceType filters.
	code, resp = callLookup(map[string]any{
		"LookupAttributes": []map[string]string{
			{"AttributeKey": "ResourceName", "AttributeValue": "processor"},
			{"AttributeKey": "ResourceType", "AttributeValue": "AWS::Lambda::Function"},
		},
	})
	if code != http.StatusOK || len(resp["Events"].([]any)) != 1 {
		t.Fatalf("expected 1 lambda processor event, got code=%d resp=%+v", code, resp)
	}
	// Mismatched type+name pair must return 0 events.
	code, resp = callLookup(map[string]any{
		"LookupAttributes": []map[string]string{
			{"AttributeKey": "ResourceName", "AttributeValue": "my-logs"},
			{"AttributeKey": "ResourceType", "AttributeValue": "AWS::IAM::Role"},
		},
	})
	if code != http.StatusOK || len(resp["Events"].([]any)) != 0 {
		t.Fatalf("expected 0 mismatched type+name events, got code=%d resp=%+v", code, resp)
	}

	// 3. InferResource covers remaining required resource types + fallback.
	typeCases := []struct {
		arn, wantType, wantName string
	}{
		{"arn:aws:iam::111111111111:user/bob", "AWS::IAM::User", "bob"},
		{"arn:aws:ec2:us-east-1:111111111111:instance/i-12345", "AWS::EC2::Instance", "i-12345"},
		{"arn:aws:dynamodb:us-east-1:111111111111:table/orders", "AWS::DynamoDB::Table", "orders"},
		{"arn:aws:sqs:us-east-1:111111111111:jobs", "AWS::SQS::Queue", "jobs"},
		{"arn:aws:sns:us-east-1:111111111111:alerts", "AWS::SNS::Topic", "alerts"},
		{"arn:aws:kms:us-east-1:111111111111:key/abcd-1234", "AWS::KMS::Key", "abcd-1234"},
		{"arn:aws:kms:us-east-1:111111111111:alias/my-key", "AWS::KMS::Alias", "my-key"},
		{"arn:aws:s3:::trailing-slash-bucket/", "AWS::S3::Bucket", "trailing-slash-bucket"},
		{"arn:aws:logs:us-east-1:111111111111:log-group:/aws/lambda/foo:*", "AWS::Logs::LogGroup", "/aws/lambda/foo"},
		{"arn:aws:customsvc:us-east-1:111111111111:widget/w1", "AWS::Service::Resource", "arn:aws:customsvc:us-east-1:111111111111:widget/w1"},
	}
	for _, tc := range typeCases {
		got, ok := InferResource(tc.arn)
		if !ok || got.ResourceType != tc.wantType || got.ResourceName != tc.wantName {
			t.Fatalf("InferResource(%q) = (%+v, %v), want (%s, %s)", tc.arn, got, ok, tc.wantType, tc.wantName)
		}
	}

	// 4. Deterministic NextToken pagination across all 64 events with zero duplicates/skips.
	seen := make(map[string]bool)
	nextToken := ""
	pages := 0
	for {
		payload := map[string]any{"MaxResults": 20}
		if nextToken != "" {
			payload["NextToken"] = nextToken
		}
		code, resp = callLookup(payload)
		if code != http.StatusOK {
			t.Fatalf("page %d failed: %d %+v", pages, code, resp)
		}
		pages++
		for _, item := range resp["Events"].([]any) {
			id := item.(map[string]any)["EventId"].(string)
			if seen[id] {
				t.Fatalf("duplicate EventId %s across pagination", id)
			}
			seen[id] = true
		}
		nt, hasNT := resp["NextToken"].(string)
		if !hasNT || nt == "" {
			break
		}
		nextToken = nt
	}
	if len(seen) != 64 || pages != 4 {
		t.Fatalf("expected 64 unique events across 4 pages, got %d across %d pages", len(seen), pages)
	}

	// 5. Invalid NextToken returns 400 InvalidNextTokenException.
	code, resp = callLookup(map[string]any{"NextToken": "!!!not-valid!!!"})
	if code != http.StatusBadRequest || resp["__type"] != "InvalidNextTokenException" {
		t.Fatalf("expected 400 InvalidNextTokenException, got %d %+v", code, resp)
	}
}

func TestDeliveryManagerGzipFormatPolicyFailClosedAndScope(t *testing.T) {
	var mu sync.Mutex
	objects := make(map[string][]byte)
	var putACLs []string
	var putRegions []string

	acct := "111111111111"
	trailARN := "arn:aws:cloudtrail:us-east-1:" + acct + ":trail/main-trail"
	isMultiRegion := false
	includeGlobal := false
	isLogging := true
	prefix := "/logs//prod/"

	s3Mock := funcHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
		switch p.Operation {
		case "GetBucketLocation":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/"/>`))
			return true
		case "PutObject":
			mu.Lock()
			objects[strings.TrimPrefix(r.URL.Path, "/")] = append([]byte(nil), p.RawBody...)
			putACLs = append(putACLs, r.Header.Get("x-amz-acl"))
			putRegions = append(putRegions, p.Region)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			return true
		}
		return false
	})
	ctMock := funcHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		switch p.Operation {
		case "DescribeTrails":
			if p.Region != "us-east-1" {
				_ = json.NewEncoder(w).Encode(map[string]any{"trailList": []any{}})
				return true
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"trailList": []map[string]any{{
					"Name":                       "main-trail",
					"TrailARN":                   trailARN,
					"HomeRegion":                 "us-east-1",
					"S3BucketName":               "audit-bucket",
					"S3KeyPrefix":                prefix,
					"IsMultiRegionTrail":         isMultiRegion,
					"IncludeGlobalServiceEvents": includeGlobal,
				}},
			})
			return true
		case "GetTrailStatus":
			_ = json.NewEncoder(w).Encode(map[string]any{"IsLogging": isLogging})
			return true
		}
		return false
	})

	env := newCTTestEnv(t, acct, []string{"us-east-1", "eu-west-1"}, s3Mock, ctMock)
	fixedNow := time.Date(2026, 12, 20, 14, 35, 0, 0, time.UTC)

	mgr := NewDeliveryManager(DeliveryConfig{
		Store:           env.store,
		Gateway:         env.gw,
		CallerProvider:  func(string) *sts.CallerIdentity { return env.caller },
		AccountRegions:  func(string) []string { return env.regions },
		S3PutPolicyEval: makeS3PolicyEval(env.iamStore, env.eval),
		Interval:        20 * time.Millisecond,
		Now:             func() time.Time { return fixedNow },
	})

	// Seed events: 1 us-east-1 regional, 1 eu-west-1 regional, 1 global iam, 1 global wafv2 (us-east-1), 1 regional wafv2 (eu-west-1).
	insertAuditRow(t, env.store, env.sid, acct, "us-east-1", "s3", "s3:PutObject", "arn:aws:iam::"+acct+":role/Admin", "10.0.0.1", "vpce-123", 0, "AccessDenied",
		[]string{"arn:aws:s3:::app-data/secret.txt"}, fixedNow)
	insertAuditRow(t, env.store, env.sid, acct, "eu-west-1", "ec2", "ec2:RunInstances", "arn:aws:iam::"+acct+":role/Admin", "10.0.0.2", "", 1, "",
		[]string{"arn:aws:ec2:eu-west-1:" + acct + ":instance/i-eu1"}, fixedNow)
	insertAuditRow(t, env.store, env.sid, acct, "us-east-1", "iam", "iam:CreateUser", "arn:aws:iam::"+acct+":root", "10.0.0.3", "", 1, "",
		[]string{"arn:aws:iam::" + acct + ":user/dev"}, fixedNow)
	insertAuditRow(t, env.store, env.sid, acct, "us-east-1", "wafv2", "wafv2:CreateWebACL", "arn:aws:iam::"+acct+":role/Admin", "10.0.0.4", "", 1, "", nil, fixedNow)
	insertAuditRow(t, env.store, env.sid, acct, "eu-west-1", "wafv2", "wafv2:CreateWebACL", "arn:aws:iam::"+acct+":role/Admin", "10.0.0.5", "", 1, "", nil, fixedNow)

	ctx := context.Background()

	// 1. Missing bucket policy MUST fail closed and NOT advance watermark.
	if err := mgr.FlushNow(ctx, env.sid); err == nil {
		t.Fatalf("expected FlushNow to fail closed when bucket policy is missing")
	}
	mu.Lock()
	if len(objects) != 0 {
		t.Fatalf("expected 0 S3 objects without bucket policy, got %d", len(objects))
	}
	mu.Unlock()

	// 2. Explicit Deny policy MUST also fail closed.
	_ = env.iamStore.SetResourcePolicy(ctx, env.sid, "arn:aws:s3::"+acct+":audit-bucket", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{
			{Effect: "Allow", Principal: map[string]any{"Service": "cloudtrail.amazonaws.com"}, Action: iam.StringOrSlice{"s3:PutObject"}, Resource: iam.StringOrSlice{"arn:aws:s3:::audit-bucket/*"}},
			{Effect: "Deny", Principal: map[string]any{"Service": "cloudtrail.amazonaws.com"}, Action: iam.StringOrSlice{"s3:PutObject"}, Resource: iam.StringOrSlice{"arn:aws:s3:::audit-bucket/*"}},
		},
	})
	env.eval.Invalidate(env.sid)
	if err := mgr.FlushNow(ctx, env.sid); err == nil {
		t.Fatalf("expected FlushNow to fail closed on explicit Deny")
	}

	// 3. Valid CloudTrail bucket policy with aws:SourceArn + aws:SourceAccount allows delivery.
	_ = env.iamStore.SetResourcePolicy(ctx, env.sid, "arn:aws:s3::"+acct+":audit-bucket", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Service": "cloudtrail.amazonaws.com"},
			Action:    iam.StringOrSlice{"s3:PutObject"},
			Resource:  iam.StringOrSlice{"arn:aws:s3:::audit-bucket/logs/prod/AWSLogs/" + acct + "/*"},
			Condition: map[string]map[string]any{
				"StringEquals": {
					"aws:SourceArn":     trailARN,
					"aws:SourceAccount": acct,
					"s3:x-amz-acl":      "bucket-owner-full-control",
				},
			},
		}},
	})
	env.eval.Invalidate(env.sid)

	// Single-region + IncludeGlobalServiceEvents=false: only us-east-1 s3:PutObject delivered.
	if err := mgr.FlushNow(ctx, env.sid); err != nil {
		t.Fatalf("expected FlushNow success with valid policy, got: %v", err)
	}
	mu.Lock()
	if len(objects) != 1 {
		t.Fatalf("expected 1 object for single-region non-global trail, got %d: %v", len(objects), keysOf(objects))
	}
	var firstKey string
	var firstData []byte
	for k, v := range objects {
		firstKey = k
		firstData = v
	}
	mu.Unlock()

	wantPrefix := "audit-bucket/logs/prod/AWSLogs/" + acct + "/CloudTrail/us-east-1/2026/12/20/" + acct + "_CloudTrail_us-east-1_20261220T1435Z_"
	if !strings.HasPrefix(firstKey, wantPrefix) || !strings.HasSuffix(firstKey, ".json.gz") || strings.Contains(firstKey, "//") {
		t.Fatalf("unexpected S3 key format: %q (want prefix %q)", firstKey, wantPrefix)
	}
	if putACLs[0] != "bucket-owner-full-control" {
		t.Fatalf("expected x-amz-acl bucket-owner-full-control, got %q", putACLs[0])
	}

	payload := gunzipJSON(t, firstData)
	recs := payload["Records"].([]any)
	if len(recs) != 1 {
		t.Fatalf("expected 1 record in gzipped payload, got %d: %+v", len(recs), recs)
	}
	rec := recs[0].(map[string]any)
	if rec["eventVersion"] != "1.09" || rec["eventType"] != "AwsApiCall" || rec["eventSource"] != "s3.amazonaws.com" ||
		rec["eventName"] != "PutObject" || rec["awsRegion"] != "us-east-1" || rec["errorCode"] != "AccessDenied" ||
		rec["vpcEndpointId"] != "vpce-123" || rec["recipientAccountId"] != acct || rec["sourceIPAddress"] != "10.0.0.1" {
		t.Fatalf("unexpected CloudTrail record fields: %+v", rec)
	}
	if len(rec["resources"].([]any)) != 1 {
		t.Fatalf("expected 1 resource entry in CloudTrail log record: %+v", rec["resources"])
	}

	// Repeated FlushNow must NOT duplicate objects (watermark advanced).
	if err := mgr.FlushNow(ctx, env.sid); err != nil {
		t.Fatalf("second FlushNow: %v", err)
	}
	mu.Lock()
	if len(objects) != 1 {
		t.Fatalf("expected still 1 object after duplicate flush, got %d", len(objects))
	}
	mu.Unlock()

	// 4. Multi-region + IncludeGlobalServiceEvents=true captures eu-west-1 regional, eu-west-1 wafv2, us-east-1 iam, us-east-1 wafv2.
	isMultiRegion = true
	includeGlobal = true
	insertAuditRow(t, env.store, env.sid, acct, "eu-west-1", "ec2", "ec2:StopInstances", "arn:aws:iam::"+acct+":role/Admin", "10.0.0.2", "", 1, "", nil, fixedNow)
	insertAuditRow(t, env.store, env.sid, acct, "eu-west-1", "wafv2", "wafv2:UpdateWebACL", "arn:aws:iam::"+acct+":role/Admin", "10.0.0.5", "", 1, "", nil, fixedNow)
	insertAuditRow(t, env.store, env.sid, acct, "us-east-1", "sts", "sts:AssumeRole", "arn:aws:iam::"+acct+":role/Admin", "10.0.0.6", "", 1, "", nil, fixedNow)
	insertAuditRow(t, env.store, env.sid, acct, "us-east-1", "wafv2", "wafv2:ListWebACLs", "arn:aws:iam::"+acct+":role/Admin", "10.0.0.7", "", 1, "", nil, fixedNow)

	if err := mgr.FlushNow(ctx, env.sid); err != nil {
		t.Fatalf("multi-region FlushNow: %v", err)
	}
	mu.Lock()
	// Should now have 3 objects total: initial us-east-1 + new us-east-1 (sts+wafv2) + new eu-west-1 (ec2+wafv2).
	if len(objects) != 3 {
		t.Fatalf("expected 3 total objects after multi-region flush, got %d: %v", len(objects), keysOf(objects))
	}
	mu.Unlock()

	// 5. Internal calls must NOT be recorded in audit_events (no feedback loop).
	var auditCount int
	if err := env.store.DB().QueryRow(`SELECT COUNT(*) FROM audit_events WHERE session_id = ?`, env.sid).Scan(&auditCount); err != nil {
		t.Fatalf("count audit_events: %v", err)
	}
	if auditCount != 9 {
		t.Fatalf("expected exactly 9 seeded audit_events (internal delivery calls excluded), got %d", auditCount)
	}

	// 6. StartSession + concurrent double StopSession must drain cleanly with zero goroutine leaks.
	before := runtime.NumGoroutine()
	mgr.StartSession(env.sid)
	mgr.StartSession(env.sid) // idempotent
	time.Sleep(50 * time.Millisecond)
	var stopWG sync.WaitGroup
	stopWG.Add(2)
	go func() { defer stopWG.Done(); mgr.StopSession(env.sid) }()
	go func() { defer stopWG.Done(); mgr.StopSession(env.sid) }()
	stopWG.Wait()
	time.Sleep(30 * time.Millisecond)
	after := runtime.NumGoroutine()
	if after > before+1 {
		t.Fatalf("possible goroutine leak after StopSession: before=%d after=%d", before, after)
	}
}

func TestDeliveryManagerCrossAccountFailClosedAndOwnerCaller(t *testing.T) {
	seedAcct := "111111111111"
	memberAcct := "222222222222"
	archiveAcct := "333333333333"
	reg := "us-east-1"

	var mu sync.Mutex
	var putCallers []string
	var ctCallers []string

	s3Mock := funcHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
		switch p.Operation {
		case "GetBucketLocation":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/"/>`))
			return true
		case "PutObject":
			mu.Lock()
			putCallers = append(putCallers, caller.AccountID)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			return true
		}
		return false
	})
	ctMock := funcHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
		mu.Lock()
		ctCallers = append(ctCallers, caller.AccountID)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		switch p.Operation {
		case "DescribeTrails":
			if caller.AccountID == memberAcct {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"trailList": []map[string]any{{
						"Name":                       "member-trail",
						"TrailARN":                   "arn:aws:cloudtrail:" + reg + ":" + memberAcct + ":trail/member-trail",
						"HomeRegion":                 reg,
						"S3BucketName":               "central-archive",
						"S3KeyPrefix":                "org",
						"IsMultiRegionTrail":         true,
						"IncludeGlobalServiceEvents": true,
					}},
				})
				return true
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"trailList": []any{}})
			return true
		case "GetTrailStatus":
			_ = json.NewEncoder(w).Encode(map[string]any{"IsLogging": true})
			return true
		}
		return false
	})

	env := newCTTestEnv(t, seedAcct, []string{reg}, s3Mock, ctMock)
	ctx := context.Background()

	// Create member and archive account roles so STS can issue real session callers for them.
	setupAcctCaller := func(acct string) *sts.CallerIdentity {
		roleARN, _ := env.iamStore.CreateRole(ctx, env.sid, acct, "OrganizationAccountAccessRole", iam.PolicyDoc{
			Version:   "2012-10-17",
			Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "arn:aws:iam::" + seedAcct + ":root"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
		})
		_ = env.iamStore.PutInlinePolicy(ctx, env.sid, roleARN, "Admin", iam.PolicyDoc{
			Version:   "2012-10-17",
			Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
		})
		env.eval.Invalidate(env.sid)
		id, err := env.stsSvc.AssumeRoleInternal(ctx, env.caller, roleARN, "ct-test", "", "", 900)
		if err != nil {
			t.Fatalf("AssumeRoleInternal(%s): %v", acct, err)
		}
		return id
	}
	memberCaller := setupAcctCaller(memberAcct)
	archiveCaller := setupAcctCaller(archiveAcct)

	// Allow cloudtrail.amazonaws.com from memberAcct into archiveAcct's central-archive bucket.
	_ = env.iamStore.SetResourcePolicy(ctx, env.sid, "arn:aws:s3::"+archiveAcct+":central-archive", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Service": "cloudtrail.amazonaws.com"},
			Action:    iam.StringOrSlice{"s3:PutObject"},
			Resource:  iam.StringOrSlice{"arn:aws:s3:::central-archive/org/AWSLogs/" + memberAcct + "/*"},
			Condition: map[string]map[string]any{
				"StringEquals": {"aws:SourceAccount": memberAcct},
			},
		}},
	})
	env.eval.Invalidate(env.sid)

	insertAuditRow(t, env.store, env.sid, memberAcct, reg, "s3", "s3:ListBuckets", "arn:aws:iam::"+memberAcct+":role/Dev", "10.0.0.9", "", 1, "", nil, time.Now().UTC())

	// 1. Without AssumeAccountCaller, member account MUST fail closed (never fall back to seedAcct).
	noAssumeMgr := NewDeliveryManager(DeliveryConfig{
		Store:           env.store,
		Gateway:         env.gw,
		CallerProvider:  func(string) *sts.CallerIdentity { return env.caller },
		AccountRegions:  func(string) []string { return env.regions },
		S3PutPolicyEval: makeS3PolicyEval(env.iamStore, env.eval),
	})
	if err := noAssumeMgr.FlushNow(ctx, env.sid); err == nil {
		t.Fatalf("expected FlushNow to fail closed for member account without AssumeAccountCaller")
	}
	mu.Lock()
	for _, c := range ctCallers {
		if c == memberAcct {
			t.Fatalf("unexpected member call without AssumeAccountCaller")
		}
	}
	if len(putCallers) != 0 {
		t.Fatalf("expected 0 S3 puts without AssumeAccountCaller, got %v", putCallers)
	}
	mu.Unlock()

	// 2. With AssumeAccountCaller, member trail discovery uses memberCaller and S3 PUT uses archiveCaller (bucket owner).
	assumeMgr := NewDeliveryManager(DeliveryConfig{
		Store:          env.store,
		Gateway:        env.gw,
		CallerProvider: func(string) *sts.CallerIdentity { return env.caller },
		AssumeAccountCaller: func(_ context.Context, _ string, acct string) (*sts.CallerIdentity, error) {
			switch acct {
			case memberAcct:
				return memberCaller, nil
			case archiveAcct:
				return archiveCaller, nil
			default:
				return nil, fmt.Errorf("unexpected account %s", acct)
			}
		},
		AccountRegions:  func(string) []string { return env.regions },
		S3PutPolicyEval: makeS3PolicyEval(env.iamStore, env.eval),
	})
	if err := assumeMgr.FlushNow(ctx, env.sid); err != nil {
		t.Fatalf("expected cross-account FlushNow success, got: %v", err)
	}
	mu.Lock()
	if len(putCallers) != 1 || putCallers[0] != archiveAcct {
		t.Fatalf("expected S3 PutObject executed as bucket owner %s, got %v", archiveAcct, putCallers)
	}
	mu.Unlock()
}

func TestNormalizeKeyPrefixRejectsTraversalAndControlChars(t *testing.T) {
	valid := []struct {
		in, want string
	}{
		{"", ""},
		{"   ", ""},
		{"logs", "logs/"},
		{"/logs//prod/", "logs/prod/"},
		{"///", ""},
	}
	for _, tc := range valid {
		got, err := normalizeKeyPrefix(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("normalizeKeyPrefix(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}
	invalid := []string{
		".",
		"..",
		"logs/../secret",
		"logs/./prod",
		`logs\prod`,
		"logs\nprod",
		"logs\rprod",
		"logs\tprod",
		"logs\x00prod",
		"logs\x7fprod",
	}
	for _, in := range invalid {
		if got, err := normalizeKeyPrefix(in); err == nil {
			t.Fatalf("normalizeKeyPrefix(%q) = (%q, nil), want error", in, got)
		}
	}
}

func TestDeleteTrailClearsWatermarkAndGlobalControlTower(t *testing.T) {
	acct := "111111111111"
	reg := "us-east-1"
	trailARN := "arn:aws:cloudtrail:" + reg + ":" + acct + ":trail/recreate-trail"

	var mu sync.Mutex
	objects := make(map[string][]byte)
	s3Mock := funcHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
		switch p.Operation {
		case "GetBucketLocation":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/"/>`))
			return true
		case "PutObject":
			mu.Lock()
			objects[strings.TrimPrefix(r.URL.Path, "/")] = append([]byte(nil), p.RawBody...)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			return true
		}
		return false
	})
	ctMock := funcHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		switch p.Operation {
		case "DescribeTrails":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"trailList": []map[string]any{{
					"Name":                       "recreate-trail",
					"TrailARN":                   trailARN,
					"HomeRegion":                 reg,
					"S3BucketName":               "recreate-bucket",
					"IsMultiRegionTrail":         false,
					"IncludeGlobalServiceEvents": true,
				}},
			})
			return true
		case "GetTrailStatus":
			_ = json.NewEncoder(w).Encode(map[string]any{"IsLogging": true})
			return true
		}
		return false
	})

	env := newCTTestEnv(t, acct, []string{reg}, s3Mock, ctMock)
	ctx := context.Background()
	_ = env.iamStore.SetResourcePolicy(ctx, env.sid, "arn:aws:s3::"+acct+":recreate-bucket", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Service": "cloudtrail.amazonaws.com"},
			Action:    iam.StringOrSlice{"s3:PutObject"},
			Resource:  iam.StringOrSlice{"arn:aws:s3:::recreate-bucket/*"},
		}},
	})
	env.eval.Invalidate(env.sid)

	mgr := NewDeliveryManager(DeliveryConfig{
		Store:           env.store,
		Gateway:         env.gw,
		CallerProvider:  func(string) *sts.CallerIdentity { return env.caller },
		AccountRegions:  func(string) []string { return env.regions },
		S3PutPolicyEval: makeS3PolicyEval(env.iamStore, env.eval),
	})

	// Insert a controltower global event referencing a cross-account ARN.
	if !isGlobalEvent("controltower", "eu-west-1") {
		t.Fatalf("expected controltower to be treated as a global event")
	}
	otherAcct := "999999999999"
	insertAuditRow(t, env.store, env.sid, acct, reg, "controltower", "controltower:EnableControl", "arn:aws:iam::"+acct+":role/Admin", "10.0.0.1", "", 1, "",
		[]string{"arn:aws:s3::" + otherAcct + ":shared-bucket"}, time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))

	if err := mgr.FlushNow(ctx, env.sid); err != nil {
		t.Fatalf("first FlushNow: %v", err)
	}
	mu.Lock()
	if len(objects) != 1 {
		t.Fatalf("expected 1 delivered object, got %d", len(objects))
	}
	for _, raw := range objects {
		payload := gunzipJSON(t, raw)
		recs := payload["Records"].([]any)
		res := recs[0].(map[string]any)["resources"].([]any)[0].(map[string]any)
		if res["accountId"] != otherAcct {
			t.Fatalf("expected resource accountId %s from ARN, got %v", otherAcct, res["accountId"])
		}
	}
	mu.Unlock()

	// Duplicate flush does not re-deliver while watermark is present.
	if err := mgr.FlushNow(ctx, env.sid); err != nil {
		t.Fatalf("duplicate FlushNow: %v", err)
	}
	// DeleteTrail clears the watermark; deleting objects map lets us verify re-delivery cleanly.
	mu.Lock()
	objects = make(map[string][]byte)
	mu.Unlock()
	delBody, _ := json.Marshal(map[string]string{"Name": "recreate-trail"})
	mgr.HandlePostResponse(env.sid, acct, reg, "cloudtrail", "DeleteTrail", nil, delBody, http.StatusOK)

	if err := mgr.FlushNow(ctx, env.sid); err != nil {
		t.Fatalf("post-delete FlushNow: %v", err)
	}
	mu.Lock()
	if len(objects) != 1 {
		t.Fatalf("expected recreated trail to re-deliver after DeleteTrail cleared watermark, got %d objects", len(objects))
	}
	mu.Unlock()
}

func TestDeliveryCrossRegionBucketLocationAndTrustedServiceWrite(t *testing.T) {
	acct := "111111111111"
	homeReg := "us-east-1"
	bucketReg := "eu-west-1"
	trailARN := "arn:aws:cloudtrail:" + homeReg + ":" + acct + ":trail/xreg-trail"

	var mu sync.Mutex
	var locCalls int
	var putRegions []string
	var putCount int

	s3Mock := funcHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
		switch p.Operation {
		case "GetBucketLocation":
			mu.Lock()
			locCalls++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">` + bucketReg + `</LocationConstraint>`))
			return true
		case "PutObject":
			mu.Lock()
			putCount++
			putRegions = append(putRegions, p.Region)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			return true
		}
		return false
	})
	ctMock := funcHandler(func(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		switch p.Operation {
		case "DescribeTrails":
			if p.Region != homeReg {
				_ = json.NewEncoder(w).Encode(map[string]any{"trailList": []any{}})
				return true
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"trailList": []map[string]any{{
					"Name":                       "xreg-trail",
					"TrailARN":                   trailARN,
					"HomeRegion":                 homeReg,
					"S3BucketName":               "eu-audit-bucket",
					"IsMultiRegionTrail":         false,
					"IncludeGlobalServiceEvents": false,
				}},
			})
			return true
		case "GetTrailStatus":
			_ = json.NewEncoder(w).Encode(map[string]any{"IsLogging": true})
			return true
		}
		return false
	})

	env := newCTTestEnv(t, acct, []string{homeReg, bucketReg}, s3Mock, ctMock)
	ctx := context.Background()

	// Bucket policy enforces aws:SecureTransport=true AND denies non-cloudtrail principals.
	_ = env.iamStore.SetResourcePolicy(ctx, env.sid, "arn:aws:s3::"+acct+":eu-audit-bucket", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{
			{
				Effect:    "Allow",
				Principal: map[string]any{"Service": "cloudtrail.amazonaws.com"},
				Action:    iam.StringOrSlice{"s3:PutObject"},
				Resource:  iam.StringOrSlice{"arn:aws:s3:::eu-audit-bucket/*"},
			},
			{
				Effect:    "Deny",
				Principal: map[string]any{"AWS": env.caller.PrincipalARN},
				Action:    iam.StringOrSlice{"s3:PutObject"},
				Resource:  iam.StringOrSlice{"arn:aws:s3:::eu-audit-bucket/*"},
			},
		},
	})
	env.eval.Invalidate(env.sid)

	mgr := NewDeliveryManager(DeliveryConfig{
		Store:           env.store,
		Gateway:         env.gw,
		CallerProvider:  func(string) *sts.CallerIdentity { return env.caller },
		AccountRegions:  func(string) []string { return env.regions },
		S3PutPolicyEval: makeS3PolicyEval(env.iamStore, env.eval),
	})

	fixedNow := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	insertAuditRow(t, env.store, env.sid, acct, homeReg, "s3", "s3:ListBuckets", "arn:aws:iam::"+acct+":role/Admin", "10.0.0.1", "", 1, "", nil, fixedNow)
	if err := mgr.FlushNow(ctx, env.sid); err != nil {
		t.Fatalf("first cross-region FlushNow failed: %v", err)
	}
	insertAuditRow(t, env.store, env.sid, acct, homeReg, "s3", "s3:ListBuckets", "arn:aws:iam::"+acct+":role/Admin", "10.0.0.1", "", 1, "", nil, fixedNow.Add(time.Minute))
	if err := mgr.FlushNow(ctx, env.sid); err != nil {
		t.Fatalf("second cross-region FlushNow failed: %v", err)
	}

	mu.Lock()
	gotLocCalls := locCalls
	gotPutCount := putCount
	gotPutRegions := append([]string(nil), putRegions...)
	mu.Unlock()
	if gotLocCalls != 1 {
		t.Fatalf("expected GetBucketLocation cached after 1 call, got %d", gotLocCalls)
	}
	if gotPutCount != 2 || gotPutRegions[0] != bucketReg || gotPutRegions[1] != bucketReg {
		t.Fatalf("expected 2 PutObjects signed in %s, got count=%d regions=%v", bucketReg, gotPutCount, gotPutRegions)
	}

	// External HTTP request without WithTrustedServiceWrite MUST still be denied by the bucket policy.
	extReq := httptest.NewRequest(http.MethodPut, "/eu-audit-bucket/spoofed.json.gz", bytes.NewReader([]byte("x")))
	extReq.Header.Set("X-Arena-Trusted-Service-Write", "true")
	extReq.Header.Set("X-Arena-Internal-Call", "true")
	gateway.SignRequestV4(extReq, []byte("x"), env.caller.AccessKeyID, env.caller.SecretAccessKey, bucketReg, "s3", fixedNow)
	extRR := httptest.NewRecorder()
	env.gw.ServeHTTP(extRR, extReq)
	if extRR.Code != http.StatusForbidden {
		t.Fatalf("expected spoofed external HTTP PutObject rejected with 403, got %d: %s", extRR.Code, extRR.Body.String())
	}
}

func TestLookupEventsLikeWildcardEscaping(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "like_escape.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	base := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	insertAuditRow(t, d, "s1", "111111111111", "us-east-1", "iam", "iam:CreateUser", "arn:aws:iam::111111111111:user/alice_admin", "10.0.0.1", "", 1, "", nil, base)
	insertAuditRow(t, d, "s1", "111111111111", "us-east-1", "iam", "iam:CreateUser", "arn:aws:iam::111111111111:user/aliceXadmin", "10.0.0.1", "", 1, "", nil, base.Add(time.Minute))

	svc := NewService(d)
	res, err := svc.QueryAuditEvents(context.Background(), "s1", "111111111111", "", "", "alice_admin", 50)
	if err != nil {
		t.Fatalf("QueryAuditEvents: %v", err)
	}
	if len(res) != 1 || !strings.HasSuffix(res[0].PrincipalARN, "/alice_admin") {
		t.Fatalf("expected only literal alice_admin match, got %+v", res)
	}
	resPct, err := svc.QueryAuditEvents(context.Background(), "s1", "111111111111", "", "%", "", 50)
	if err != nil {
		t.Fatalf("QueryAuditEvents(%%): %v", err)
	}
	if len(resPct) != 0 {
		t.Fatalf("expected 0 matches for literal %% action, got %d", len(resPct))
	}
}

func keysOf(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
