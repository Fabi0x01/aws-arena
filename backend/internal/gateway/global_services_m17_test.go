package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func setupEUOnlyGateway(t *testing.T) (*Gateway, *sts.CallerIdentity) {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "gw-global.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("FAKECA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AKIAEMU\naws_secret_access_key = SECEMU\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(store, fake, emu, nil)

	iamStore := iam.NewStore(store)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(store, iamStore, eval)

	sess, err := sm.StartSession(context.Background(), arena.StartSessionRequest{
		AccountID: "111111111111",
		Regions:   []string{"eu-west-1"},
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	caller, err := stsSvc.SeedPrincipal(context.Background(), sess.ID, "111111111111", "arn:aws:iam::111111111111:role/Admin", false)
	if err != nil {
		t.Fatalf("SeedPrincipal: %v", err)
	}
	_, _ = iamStore.CreateRole(context.Background(), sess.ID, "111111111111", "Admin", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(context.Background(), sess.ID, caller.PrincipalARN, "AllowAll", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)

	gw := New(Config{TrustInternalVPCE: false}, sm, stsSvc, iamSvc, iamStore, eval, emu, store, nil)
	okHandler := handlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *ParsedRequest, _ *sts.CallerIdentity) bool {
		w.WriteHeader(http.StatusOK)
		return true
	})
	for _, svc := range []string{"iam", "sts", "organizations", "cloudfront", "route53", "controltower", "wafv2", "ec2"} {
		gw.RegisterService(svc, okHandler)
	}
	return gw, caller
}

func TestGlobalServicesExemptFromRegionGuard(t *testing.T) {
	gw, caller := setupEUOnlyGateway(t)
	now := time.Now().UTC()

	allowed := []struct {
		name    string
		service string
		region  string
		method  string
		path    string
		target  string
		ct      string
		body    string
	}{
		{"iam", "iam", "us-east-1", http.MethodPost, "/", "", "application/x-www-form-urlencoded", "Action=ListRoles&Version=2010-05-08"},
		{"sts", "sts", "us-east-1", http.MethodPost, "/", "", "application/x-www-form-urlencoded", "Action=GetCallerIdentity&Version=2011-06-15"},
		{"organizations", "organizations", "us-east-1", http.MethodPost, "/", "AWSOrganizationsV20161128.DescribeOrganization", "application/x-amz-json-1.1", `{}`},
		{"cloudfront", "cloudfront", "us-east-1", http.MethodGet, "/2020-05-31/distribution", "", "", ""},
		{"route53", "route53", "us-east-1", http.MethodGet, "/2013-04-01/hostedzone", "", "", ""},
		{"controltower", "controltower", "us-east-1", http.MethodPost, "/list-enabled-controls", "", "application/json", `{}`},
		{"wafv2-cloudfront-json", "wafv2", "us-east-1", http.MethodPost, "/", "AWSWAF_20190729.ListWebACLs", "application/x-amz-json-1.1", `{"Scope":"CLOUDFRONT"}`},
		{"wafv2-cloudfront-query", "wafv2", "us-east-1", http.MethodGet, "/?Scope=CLOUDFRONT", "", "", ""},
	}
	for _, tc := range allowed {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.target != "" {
				req.Header.Set("X-Amz-Target", tc.target)
			}
			if tc.ct != "" {
				req.Header.Set("Content-Type", tc.ct)
			}
			SignRequestV4(req, []byte(tc.body), caller.AccessKeyID, caller.SecretAccessKey, tc.region, tc.service, now)
			rec := httptest.NewRecorder()
			gw.ServeHTTP(rec, req)
			if rec.Code == http.StatusBadRequest && strings.Contains(rec.Body.String(), "InvalidRegion") {
				t.Fatalf("%s signed in %s should be exempt from region guard, got 400 InvalidRegion: %s", tc.name, tc.region, rec.Body.String())
			}
		})
	}

	rejected := []struct {
		name    string
		service string
		region  string
		target  string
		ct      string
		body    string
	}{
		{"ec2-us-east-1", "ec2", "us-east-1", "", "application/x-www-form-urlencoded", "Action=DescribeVpcs&Version=2016-11-15"},
		{"wafv2-regional", "wafv2", "us-east-1", "AWSWAF_20190729.ListWebACLs", "application/x-amz-json-1.1", `{"Scope":"REGIONAL"}`},
		{"wafv2-spoofed-name-not-scope", "wafv2", "us-east-1", "AWSWAF_20190729.ListWebACLs", "application/x-amz-json-1.1", `{"Scope":"REGIONAL","Name":"CLOUDFRONT"}`},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
			if tc.target != "" {
				req.Header.Set("X-Amz-Target", tc.target)
			}
			if tc.ct != "" {
				req.Header.Set("Content-Type", tc.ct)
			}
			SignRequestV4(req, []byte(tc.body), caller.AccessKeyID, caller.SecretAccessKey, tc.region, tc.service, now)
			rec := httptest.NewRecorder()
			gw.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "InvalidRegion") {
				t.Fatalf("%s expected 400 InvalidRegion, got %d: %s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}

	// Query ?Scope=CLOUDFRONT must NOT override JSON body {"Scope":"REGIONAL"}.
	t.Run("wafv2-query-cannot-override-json-regional", func(t *testing.T) {
		body := `{"Scope":"REGIONAL"}`
		req := httptest.NewRequest(http.MethodPost, "/?Scope=CLOUDFRONT", strings.NewReader(body))
		req.Header.Set("X-Amz-Target", "AWSWAF_20190729.ListWebACLs")
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		SignRequestV4(req, []byte(body), caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "wafv2", now)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "InvalidRegion") {
			t.Fatalf("expected ?Scope=CLOUDFRONT NOT to override JSON REGIONAL, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	// sts:AssumeRole targeting a suspended cross-account member must still be denied with 403.
	t.Run("sts-assumerole-suspended-target-denied", func(t *testing.T) {
		gw.SetAccountValidator(func(_ context.Context, _, acctID string) bool {
			return acctID != "999999999999"
		})
		body := "Action=AssumeRole&Version=2011-06-15&RoleArn=arn%3Aaws%3Aiam%3A%3A999999999999%3Arole%2FAdmin&RoleSessionName=s1"
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		SignRequestV4(req, []byte(body), caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "sts", now)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for AssumeRole targeting suspended account, got %d: %s", rec.Code, rec.Body.String())
		}
	})
}
