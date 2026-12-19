package orgs

import (
	"bytes"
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

func callOrgsM8(t *testing.T, svc *Service, caller *sts.CallerIdentity, op string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw))
	req.Header.Set("X-Amz-Target", "AWSOrganizationsV20161128."+op)
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	rec := httptest.NewRecorder()
	p := &gateway.ParsedRequest{Service: "organizations", Operation: op, Action: "organizations:" + op, RawBody: raw}
	if !svc.HandleAWS(rec, req, p, caller) {
		t.Fatalf("HandleAWS returned false for %s", op)
	}
	return rec
}

func TestM8OrgsParityOps(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "orgs-m8.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	ist := iam.NewStore(d)
	ev := iam.NewEvaluator(ist)
	st := NewStore(d)
	svc := NewService(st, ev)
	caller := &sts.CallerIdentity{SessionID: "s-o8", AccountID: "111111111111", PrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin"}

	_ = callOrgsM8(t, svc, caller, "CreateOrganization", map[string]any{})
	roots, _ := st.ListRoots(context.Background(), "s-o8")
	ouRec := callOrgsM8(t, svc, caller, "CreateOrganizationalUnit", map[string]any{"ParentId": roots[0].ID, "Name": "OldName"})
	var ouResp struct{ OrganizationalUnit OrganizationalUnit }
	_ = json.Unmarshal(ouRec.Body.Bytes(), &ouResp)
	ouID := ouResp.OrganizationalUnit.ID

	// UpdateOrganizationalUnit.
	upd := callOrgsM8(t, svc, caller, "UpdateOrganizationalUnit", map[string]any{"OrganizationalUnitId": ouID, "Name": "Platform"})
	if upd.Code != 200 || !strings.Contains(upd.Body.String(), "Platform") {
		t.Fatalf("UpdateOrganizationalUnit failed: %d %s", upd.Code, upd.Body.String())
	}

	// TagResource / ListTagsForResource / UntagResource.
	_ = callOrgsM8(t, svc, caller, "TagResource", map[string]any{"ResourceId": ouID, "Tags": []map[string]string{{"Key": "Env", "Value": "Prod"}}})
	if r := callOrgsM8(t, svc, caller, "ListTagsForResource", map[string]any{"ResourceId": ouID}); !strings.Contains(r.Body.String(), "Prod") {
		t.Fatalf("expected Prod tag: %s", r.Body.String())
	}
	_ = callOrgsM8(t, svc, caller, "UntagResource", map[string]any{"ResourceId": ouID, "TagKeys": []string{"Env"}})
	if r := callOrgsM8(t, svc, caller, "ListTagsForResource", map[string]any{"ResourceId": ouID}); strings.Contains(r.Body.String(), "Prod") {
		t.Fatalf("expected Prod tag removed: %s", r.Body.String())
	}

	// Member account -> Delegated admin -> CloseAccount.
	acctRec := callOrgsM8(t, svc, caller, "CreateAccount", map[string]any{"AccountName": "SecAcct", "Email": "sec@arena.local"})
	var aResp struct{ CreateAccountStatus CreateAccountStatus }
	_ = json.Unmarshal(acctRec.Body.Bytes(), &aResp)
	memID := aResp.CreateAccountStatus.AccountID
	_ = callOrgsM8(t, svc, caller, "RegisterDelegatedAdministrator", map[string]any{"AccountId": memID, "ServicePrincipal": "guardduty.amazonaws.com"})
	if r := callOrgsM8(t, svc, caller, "ListDelegatedAdministrators", map[string]any{}); !strings.Contains(r.Body.String(), memID) {
		t.Fatalf("expected %s in ListDelegatedAdministrators: %s", memID, r.Body.String())
	}
	_ = callOrgsM8(t, svc, caller, "DeregisterDelegatedAdministrator", map[string]any{"AccountId": memID, "ServicePrincipal": "guardduty.amazonaws.com"})

	if r := callOrgsM8(t, svc, caller, "CloseAccount", map[string]any{"AccountId": "111111111111"}); r.Code != 400 {
		t.Fatalf("expected 400 closing management account, got %d", r.Code)
	}
	if r := callOrgsM8(t, svc, caller, "CloseAccount", map[string]any{"AccountId": memID}); r.Code != 200 {
		t.Fatalf("CloseAccount failed: %d %s", r.Code, r.Body.String())
	}
	if a, _ := st.GetAccount(context.Background(), "s-o8", memID); a.Status != "SUSPENDED" {
		t.Fatalf("expected SUSPENDED account, got %+v", a)
	}
	// Registering a SUSPENDED account as delegated admin must fail.
	if r := callOrgsM8(t, svc, caller, "RegisterDelegatedAdministrator", map[string]any{"AccountId": memID, "ServicePrincipal": "guardduty.amazonaws.com"}); r.Code != 400 {
		t.Fatalf("expected 400 registering suspended delegated admin, got %d %s", r.Code, r.Body.String())
	}
	// DisablePolicyType / EnablePolicyType round-trip.
	if r := callOrgsM8(t, svc, caller, "DisablePolicyType", map[string]any{"RootId": roots[0].ID, "PolicyType": "SERVICE_CONTROL_POLICY"}); r.Code != 200 {
		t.Fatalf("DisablePolicyType failed: %d %s", r.Code, r.Body.String())
	}
	if _, lvls, _ := st.ResolveSCPChain(context.Background(), "s-o8", memID); lvls != nil {
		t.Fatalf("expected nil SCP chain when SERVICE_CONTROL_POLICY is disabled, got %+v", lvls)
	}
	if r := callOrgsM8(t, svc, caller, "EnablePolicyType", map[string]any{"RootId": roots[0].ID, "PolicyType": "SERVICE_CONTROL_POLICY"}); r.Code != 200 || !strings.Contains(r.Body.String(), "SERVICE_CONTROL_POLICY") {
		t.Fatalf("EnablePolicyType failed: %d %s", r.Code, r.Body.String())
	}
}
