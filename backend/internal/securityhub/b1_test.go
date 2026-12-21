package securityhub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestSecurityHubB1StandardsFilterEC28InlineIAMAndFindingFilters(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ist := iam.NewStore(d)
	eval := iam.NewEvaluator(ist)
	ec2s := ec2cp.NewStore(d)
	svc := NewService(d, ist, eval)

	sid, acct, reg := "sess-sh-b1", "111111111111", "us-east-1"
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct, PrincipalARN: "arn:aws:iam::" + acct + ":root", IsRoot: true}
	call := func(method, path, body string) (int, []byte) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, nil)
		pr := &gateway.ParsedRequest{Service: "securityhub", Region: reg, RawBody: []byte(body)}
		svc.HandleAWS(rec, req, pr, caller)
		return rec.Code, rec.Body.Bytes()
	}

	// Seed instance with empty HttpTokens (not terminated) + terminated instance + role with inline *:*
	_ = ec2s.Put(ctx, sid, acct, reg, "instance", "i-empty", ec2cp.Instance{ID: "i-empty", AccountID: acct, Region: reg, State: "running", HttpTokens: ""})
	_ = ec2s.Put(ctx, sid, acct, reg, "instance", "i-term", ec2cp.Instance{ID: "i-term", AccountID: acct, Region: reg, State: "terminated", HttpTokens: "optional"})
	roleARN, _ := ist.CreateRole(ctx, sid, acct, "InlineAdmin", iam.PolicyDoc{})
	_ = ist.PutInlinePolicy(ctx, sid, roleARN, "All", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})

	// Enable Security Hub with NO default standards -> zero live findings should be emitted.
	code, _ := call(http.MethodPost, "/accounts", `{"EnableDefaultStandards":false}`)
	if code != 200 {
		t.Fatalf("EnableSecurityHub failed: %d", code)
	}
	_, raw := call(http.MethodPost, "/findings", `{}`)
	var fResp struct {
		Findings []Finding `json:"Findings"`
	}
	_ = json.Unmarshal(raw, &fResp)
	if len(fResp.Findings) != 0 {
		t.Fatalf("expected 0 live findings when no standards enabled, got %d", len(fResp.Findings))
	}

	// Enable FSBP -> EC2.8 flags i-empty (skips i-term) and IAM.1 flags InlineAdmin.
	call(http.MethodPost, "/standards/register", `{"StandardsSubscriptionRequests":[{"StandardsArn":"`+FSBPStandardARN+`"}]}`)
	_, raw = call(http.MethodPost, "/findings", `{"Filters":{"GeneratorId":[{"Value":"EC2.8","Comparison":"EQUALS"}]}}`)
	_ = json.Unmarshal(raw, &fResp)
	if len(fResp.Findings) != 1 || fResp.Findings[0].Resources[0].ID != "i-empty" || fResp.Findings[0].Compliance.Status != "FAILED" {
		t.Fatalf("expected exactly i-empty FAILED for EC2.8, got %+v", fResp.Findings)
	}

	_, raw = call(http.MethodPost, "/findings", `{"Filters":{"GeneratorId":[{"Value":"IAM.1","Comparison":"EQUALS"}]}}`)
	_ = json.Unmarshal(raw, &fResp)
	if len(fResp.Findings) != 1 || fResp.Findings[0].Resources[0].ID != roleARN {
		t.Fatalf("expected IAM.1 finding for inline *:* role, got %+v", fResp.Findings)
	}
}
