package orgs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestOrganizationsHierarchySCPChainAndMgmtGuard(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "orgs.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	store := NewStore(d)
	svc := NewService(store, eval)

	var hooked []string
	svc.SetAccountCreatedHook(func(_ context.Context, _, _, newAcct, roleName string) error {
		hooked = append(hooked, newAcct+":"+roleName)
		return nil
	})

	mgmt := &sts.CallerIdentity{SessionID: "s-org", AccountID: "111111111111", PrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin"}
	call := func(caller *sts.CallerIdentity, op string, payload map[string]any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(b)))
		req.Header.Set("X-Amz-Target", "AWSOrganizationsV20161128."+op)
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		rec := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "organizations", Operation: op, RawBody: b, Protocol: "json-1.1"}
		if !svc.HandleAWS(rec, req, p, caller) {
			t.Fatalf("HandleAWS returned false for %s", op)
		}
		return rec
	}

	// CreateOrganization + ListRoots.
	orgRec := call(mgmt, "CreateOrganization", map[string]any{"FeatureSet": "ALL"})
	if orgRec.Code != http.StatusOK || !strings.Contains(orgRec.Body.String(), `"MasterAccountId":"111111111111"`) {
		t.Fatalf("CreateOrganization failed: %d %s", orgRec.Code, orgRec.Body.String())
	}
	var rootsOut struct {
		Roots []Root `json:"Roots"`
	}
	_ = json.Unmarshal(call(mgmt, "ListRoots", map[string]any{}).Body.Bytes(), &rootsOut)
	if len(rootsOut.Roots) != 1 {
		t.Fatalf("expected 1 root, got %+v", rootsOut)
	}
	rootID := rootsOut.Roots[0].ID

	// CreateOU + CreateAccount + MoveAccount.
	var ouOut struct {
		OU OrganizationalUnit `json:"OrganizationalUnit"`
	}
	_ = json.Unmarshal(call(mgmt, "CreateOrganizationalUnit", map[string]any{"ParentId": rootID, "Name": "Production"}).Body.Bytes(), &ouOut)
	if !strings.HasPrefix(ouOut.OU.ID, "ou-") {
		t.Fatalf("expected ou- id, got %+v", ouOut.OU)
	}

	var acctOut struct {
		Status CreateAccountStatus `json:"CreateAccountStatus"`
	}
	_ = json.Unmarshal(call(mgmt, "CreateAccount", map[string]any{"AccountName": "Workload", "Email": "workload@arena.local"}).Body.Bytes(), &acctOut)
	memberID := acctOut.Status.AccountID
	if memberID != "222222222222" || len(hooked) != 1 {
		t.Fatalf("expected member 222222222222 and hook called, got id=%q hooked=%v", memberID, hooked)
	}
	if rec := call(mgmt, "MoveAccount", map[string]any{"AccountId": memberID, "SourceParentId": rootID, "DestinationParentId": ouOut.OU.ID}); rec.Code != http.StatusOK {
		t.Fatalf("MoveAccount failed: %d %s", rec.Code, rec.Body.String())
	}

	// Member account calling CreateAccount must be forbidden.
	member := &sts.CallerIdentity{SessionID: "s-org", AccountID: memberID, PrincipalARN: "arn:aws:iam::" + memberID + ":role/OrganizationAccountAccessRole"}
	if rec := call(member, "CreateAccount", map[string]any{"AccountName": "Sneaky", "Email": "s@arena.local"}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member CreateAccount, got %d: %s", rec.Code, rec.Body.String())
	}

	// Attach S3-only / Deny ec2 SCP to Production OU and verify ResolveSCPChain + IAM eval.
	var polOut struct {
		Policy Policy `json:"Policy"`
	}
	scpDoc := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`
	_ = json.Unmarshal(call(mgmt, "CreatePolicy", map[string]any{"Name": "S3Only", "Type": "SERVICE_CONTROL_POLICY", "Content": scpDoc}).Body.Bytes(), &polOut)
	// Attach S3Only before detaching FullAWSAccess so Production OU always keeps >=1 SCP.
	call(mgmt, "AttachPolicy", map[string]any{"PolicyId": polOut.Policy.PolicySummary.ID, "TargetId": ouOut.OU.ID})
	call(mgmt, "DetachPolicy", map[string]any{"PolicyId": FullAWSAccessPolicyID, "TargetId": ouOut.OU.ID})

	mgmtID, levels, err := store.ResolveSCPChain(context.Background(), "s-org", memberID)
	if err != nil || mgmtID != "111111111111" || len(levels) != 3 {
		t.Fatalf("expected 3 SCP levels (Root, OU, Account), got mgmt=%s len=%d err=%v", mgmtID, len(levels), err)
	}
	_, _ = iamStore.CreateRole(context.Background(), "s-org", memberID, "Admin", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(context.Background(), "s-org", member.PrincipalARN, "All", iam.PolicyDoc{
		Version: "2012-10-17", Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate("s-org")
	if dec := eval.Evaluate(context.Background(), "s-org", iam.EvalRequest{
		AccountID: memberID, PrincipalARN: member.PrincipalARN, Action: "ec2:RunInstances", Resource: "*", SCPLevels: levels,
	}); dec.Allowed {
		t.Fatalf("expected member denied ec2:RunInstances by OU SCP, got %+v", dec)
	}
	if _, mgmtLevels, _ := store.ResolveSCPChain(context.Background(), "s-org", "111111111111"); len(mgmtLevels) != 0 {
		t.Fatalf("expected Management Account to have 0 SCP levels, got %d", len(mgmtLevels))
	}

	// Verify ListAccountsUnderTarget finds member under Root and OU.
	under, _ := store.ListAccountsUnderTarget(context.Background(), "s-org", ouOut.OU.ID)
	if len(under) != 1 || under[0].ID != memberID {
		t.Fatalf("expected member under OU, got %+v", under)
	}

	// Detaching the last SCP on a target must fail with ConstraintViolationException.
	if rec := call(mgmt, "DetachPolicy", map[string]any{"PolicyId": polOut.Policy.PolicySummary.ID, "TargetId": ouOut.OU.ID}); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "ConstraintViolationException") {
		t.Fatalf("expected 400 ConstraintViolationException when detaching last SCP, got %d: %s", rec.Code, rec.Body.String())
	}

	// Deleting an attached policy must fail with PolicyInUseException.
	if rec := call(mgmt, "DeletePolicy", map[string]any{"PolicyId": polOut.Policy.PolicySummary.ID}); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "PolicyInUseException") {
		t.Fatalf("expected 400 PolicyInUseException when deleting attached SCP, got %d: %s", rec.Code, rec.Body.String())
	}
}
