package accessanalyzer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestAccessAnalyzerScansAndValidates(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "aa.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	iamStore := iam.NewStore(d)
	ctx := context.Background()
	_, _ = iamStore.CreateRole(ctx, "s1", "111111111111", "ExternalRole", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": "arn:aws:iam::999999999999:root"},
			Action:    iam.StringOrSlice{"sts:AssumeRole"},
		}},
	})
	_ = iamStore.SetResourcePolicy(ctx, "s1", "arn:aws:s3:::public-bucket", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: "*",
			Action:    iam.StringOrSlice{"s3:GetObject"},
			Resource:  iam.StringOrSlice{"arn:aws:s3:::public-bucket/*"},
		}},
	})

	svc := NewService(d, iamStore, nil)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	call := func(method, path, op string, body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "accessanalyzer", Operation: op, Region: "us-east-1", RawBody: raw}
		if !svc.HandleAWS(rr, httptest.NewRequest(method, path, nil), p, caller) {
			t.Fatalf("%s not handled", op)
		}
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}

	created := call(http.MethodPut, "/analyzer", "CreateAnalyzer", map[string]any{"analyzerName": "acct-aa", "type": "ACCOUNT"})
	arn := created["arn"].(string)

	res := call(http.MethodPost, "/finding", "ListFindings", map[string]any{"analyzerArn": arn})
	findings := res["findings"].([]any)
	if len(findings) != 2 {
		t.Fatalf("expected 2 external/public findings, got %+v", findings)
	}
	fid := findings[0].(map[string]any)["id"].(string)
	call(http.MethodPut, "/finding", "UpdateFindings", map[string]any{"analyzerArn": arn, "ids": []string{fid}, "status": "ARCHIVED"})

	res2 := call(http.MethodPost, "/finding", "ListFindings", map[string]any{"analyzerArn": arn})
	archivedCount := 0
	for _, f := range res2["findings"].([]any) {
		if f.(map[string]any)["status"] == "ARCHIVED" {
			archivedCount++
		}
	}
	if archivedCount != 1 {
		t.Fatalf("expected ARCHIVED status preserved across rescan, got %+v", res2)
	}

	vp := call(http.MethodPost, "/policy/validation", "ValidatePolicy", map[string]any{
		"policyDocument": `{"Statement":[{"Effect":"Allow","Action":"*","Resource":"*"}]}`,
	})
	if len(vp["findings"].([]any)) < 2 {
		t.Fatalf("expected validation warnings for wildcard admin + missing version, got %+v", vp)
	}
}
