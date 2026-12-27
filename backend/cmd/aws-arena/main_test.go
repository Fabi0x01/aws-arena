package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
)

func TestNewSPAHandlerBlocksPathTraversal(t *testing.T) {
	root := t.TempDir()
	webDir := filepath.Join(root, "web")
	if err := os.MkdirAll(webDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<html>spa</html>"), 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.db"), []byte("SUPERSECRET"), 0o644); err != nil {
		t.Fatalf("write secret: %v", err)
	}

	h := newSPAHandler(webDir)
	for _, p := range []string{"/../secret.db", "/../../etc/passwd", "/%2e%2e/secret.db"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if strings.Contains(rec.Body.String(), "SUPERSECRET") || strings.Contains(rec.Body.String(), "root:") {
			t.Fatalf("path traversal leaked file for %q: code=%d body=%q", p, rec.Code, rec.Body.String())
		}
		if rec.Code == http.StatusOK && !strings.Contains(rec.Body.String(), "spa") {
			t.Fatalf("unexpected 200 body for traversal %q: %q", p, rec.Body.String())
		}
	}

	// Normal SPA route falls back to index.html.
	okReq := httptest.NewRequest(http.MethodGet, "/services/vpc", nil)
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK || !strings.Contains(okRec.Body.String(), "spa") {
		t.Fatalf("expected SPA fallback for /services/vpc, got %d: %q", okRec.Code, okRec.Body.String())
	}
}

func TestParseInvalidationPathsAndExtractLambdaName(t *testing.T) {
	xmlBody := []byte(`<?xml version="1.0" encoding="UTF-8"?><InvalidationBatch xmlns="http://cloudfront.amazonaws.com/doc/2020-05-31/"><Paths><Quantity>2</Quantity><Items><Path>/*</Path><Path>/assets/*</Path></Items></Paths><CallerReference>ref-1</CallerReference></InvalidationBatch>`)
	got := parseInvalidationPaths(xmlBody)
	if len(got) != 2 || got[0] != "/" || got[1] != "/assets/" {
		t.Fatalf("parseInvalidationPaths() = %#v; want []string{\"/\", \"/assets/\"}", got)
	}
	uri := "arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/arn:aws:lambda:us-east-1:111111111111:function:hello-fn/invocations"
	if fn := extractLambdaNameFromURI(uri); fn != "hello-fn" {
		t.Fatalf("extractLambdaNameFromURI() = %q; want hello-fn", fn)
	}
}

func TestNewCloudTrailS3PutPolicyEvalFailsClosedOnAmbiguity(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "s3_eval.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	iamStore := iam.NewStore(store)
	eval := iam.NewEvaluator(iamStore)
	orgsStore := orgs.NewStore(store)
	fn := newCloudTrailS3PutPolicyEval(iamStore, eval, orgsStore)

	ctx := context.Background()
	sid := "s-ct"
	trailAcct := "111111111111"
	otherAcct := "222222222222"
	bucket := "shared-logs"
	key := "AWSLogs/" + trailAcct + "/CloudTrail/us-east-1/2026/12/20/log.json.gz"
	trailARN := "arn:aws:cloudtrail:us-east-1:" + trailAcct + ":trail/main"

	allowDoc := iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Service": "cloudtrail.amazonaws.com"},
			Action:    iam.StringOrSlice{"s3:PutObject"},
			Resource:  iam.StringOrSlice{"arn:aws:s3:::" + bucket + "/*"},
		}},
	}

	// Competing scoped policies MUST fail closed even when one belongs to trailAcct.
	if err := iamStore.SetResourcePolicy(ctx, sid, "arn:aws:s3::"+trailAcct+":"+bucket, allowDoc); err != nil {
		t.Fatalf("set trailAcct policy: %v", err)
	}
	if err := iamStore.SetResourcePolicy(ctx, sid, "arn:aws:s3::"+otherAcct+":"+bucket, allowDoc); err != nil {
		t.Fatalf("set otherAcct policy: %v", err)
	}
	eval.Invalidate(sid)

	allowed, owner, reason := fn(ctx, sid, trailAcct, bucket, key, trailARN)
	if allowed || owner != "" {
		t.Fatalf("expected fail-closed on competing cross-account bucket policies, got allowed=%v owner=%q reason=%q", allowed, owner, reason)
	}

	// Unscoped legacy policy allowed in single-account session, denied in multi-account session.
	legacyBucket := "legacy-logs"
	legacyDoc := iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Service": "cloudtrail.amazonaws.com"},
			Action:    iam.StringOrSlice{"s3:PutObject"},
			Resource:  iam.StringOrSlice{"arn:aws:s3:::" + legacyBucket + "/*"},
		}},
	}
	if err := iamStore.SetResourcePolicy(ctx, sid, "arn:aws:s3:::"+legacyBucket, legacyDoc); err != nil {
		t.Fatalf("set legacy policy: %v", err)
	}
	eval.Invalidate(sid)

	allowed, owner, reason = fn(ctx, sid, trailAcct, legacyBucket, key, trailARN)
	if !allowed || owner != trailAcct {
		t.Fatalf("expected unscoped bucket policy allowed in single-account session, got allowed=%v owner=%q reason=%q", allowed, owner, reason)
	}

	// Seed 2 accounts into org_entities to simulate a multi-account session.
	for _, acct := range []string{trailAcct, otherAcct} {
		if _, err := store.DB().ExecContext(ctx,
			`INSERT INTO org_entities (session_id, kind, id, parent_id, data_json, created_at) VALUES (?, 'account', ?, '', ?, '2026-12-20T00:00:00Z')`,
			sid, acct, `{"Id":"`+acct+`","Status":"ACTIVE"}`,
		); err != nil {
			t.Fatalf("insert org account %s: %v", acct, err)
		}
	}
	allowed, owner, reason = fn(ctx, sid, trailAcct, legacyBucket, key, trailARN)
	if allowed || owner != "" {
		t.Fatalf("expected unscoped bucket policy denied in multi-account session, got allowed=%v owner=%q reason=%q", allowed, owner, reason)
	}
}

func TestResolveBindAddr(t *testing.T) {
	cases := []struct {
		bindHost   string
		addrOrPort string
		want       string
	}{
		{"127.0.0.1", ":8080", "127.0.0.1:8080"},
		{"", ":4566", "127.0.0.1:4566"},
		{"0.0.0.0", ":4566", "0.0.0.0:4566"},
		{"127.0.0.1", ":1025", "127.0.0.1:1025"},
		{"0.0.0.0", ":1025", "0.0.0.0:1025"},
		{"127.0.0.1", ":1883", "127.0.0.1:1883"},
		{"0.0.0.0", ":1883", "0.0.0.0:1883"},
		{"::1", ":8080", "[::1]:8080"},
		{"127.0.0.1", "10.0.0.5:8443", "10.0.0.5:8443"},
	}
	for _, tc := range cases {
		if got := resolveBindAddr(tc.bindHost, tc.addrOrPort); got != tc.want {
			t.Errorf("resolveBindAddr(%q, %q) = %q, want %q", tc.bindHost, tc.addrOrPort, got, tc.want)
		}
	}
}
