package ram

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func callRAM(t *testing.T, svc *Service, method, path string, body map[string]any, caller *sts.CallerIdentity) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "ram", Operation: path, RawBody: raw, Region: "us-east-1"}, caller)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestRAMShareAccountOUAndOrgResolution(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "ram.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	iamStore := iam.NewStore(st)
	eval := iam.NewEvaluator(iamStore)
	orgsStore := orgs.NewStore(st)
	orgsSvc := orgs.NewService(orgsStore, eval)
	sid := "s-ram"
	mgmt := "111111111111"

	org, err := orgsSvc.CreateOrganization(ctx, sid, mgmt, "ALL")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	root, _ := orgsStore.GetRoot(ctx, sid)
	ou, err := orgsSvc.CreateOrganizationalUnit(ctx, sid, mgmt, root.ID, "Workloads")
	if err != nil {
		t.Fatalf("CreateOrganizationalUnit: %v", err)
	}
	_, acctA, err := orgsSvc.CreateAccount(ctx, sid, mgmt, "AppA", "appa@arena.local", "OrganizationAccountAccessRole")
	if err != nil {
		t.Fatalf("CreateAccount A: %v", err)
	}
	_, acctB, err := orgsSvc.CreateAccount(ctx, sid, mgmt, "AppB", "appb@arena.local", "OrganizationAccountAccessRole")
	if err != nil {
		t.Fatalf("CreateAccount B: %v", err)
	}
	if err := orgsSvc.MoveAccount(ctx, sid, mgmt, acctA.ID, ou.ID); err != nil {
		t.Fatalf("MoveAccount: %v", err)
	}

	svc := NewService(st, orgsStore)
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: mgmt, PrincipalARN: "arn:aws:iam::" + mgmt + ":role/ArenaAdmin", IsRoot: true}
	res := svc.Resolver()

	subARN := "arn:aws:ec2:us-east-1:" + mgmt + ":subnet/subnet-123"
	tgwARN := "arn:aws:ec2:us-east-1:" + mgmt + ":transit-gateway/tgw-123"

	// 1. Direct account share
	code, resp := callRAM(t, svc, http.MethodPost, "/createresourceshare", map[string]any{
		"name":                    "sub-share",
		"resourceArns":            []string{subARN},
		"principals":              []string{acctA.ID},
		"allowExternalPrincipals": false,
	}, caller)
	if code != 200 {
		t.Fatalf("CreateResourceShare(direct): %d %+v", code, resp)
	}
	shareARN := resp["resourceShare"].(map[string]any)["resourceShareArn"].(string)
	if !res.IsSharedWith(ctx, sid, subARN, acctA.ID) || res.IsSharedWith(ctx, sid, subARN, acctB.ID) {
		t.Fatalf("expected subARN shared only with acctA")
	}

	// 2. Disassociate direct principal -> revoked
	code, _ = callRAM(t, svc, http.MethodPost, "/disassociateresourceshare", map[string]any{
		"resourceShareArn": shareARN,
		"principals":       []string{acctA.ID},
	}, caller)
	if code != 200 || res.IsSharedWith(ctx, sid, subARN, acctA.ID) {
		t.Fatalf("expected disassociate to revoke acctA access")
	}

	// 3. Share with OU ARN -> resolves acctA (in OU) but not acctB
	_, _ = callRAM(t, svc, http.MethodPost, "/associateresourceshare", map[string]any{
		"resourceShareArn": shareARN,
		"principals":       []string{ou.Arn},
	}, caller)
	if !res.IsSharedWith(ctx, sid, subARN, acctA.ID) || res.IsSharedWith(ctx, sid, subARN, acctB.ID) {
		t.Fatalf("expected OU share to resolve only acctA")
	}

	// 4. Share TGW with Org ARN -> resolves both acctA and acctB
	code, _ = callRAM(t, svc, http.MethodPost, "/enablesharingwithawsorganization", map[string]any{}, caller)
	if code != 200 {
		t.Fatalf("EnableSharingWithAwsOrganization failed: %d", code)
	}
	code, orgShare := callRAM(t, svc, http.MethodPost, "/createresourceshare", map[string]any{
		"name":         "tgw-org-share",
		"resourceArns": []string{tgwARN},
		"principals":   []string{org.Arn},
	}, caller)
	if code != 200 {
		t.Fatalf("CreateResourceShare(org): %d %+v", code, orgShare)
	}
	if !res.IsSharedWith(ctx, sid, tgwARN, acctA.ID) || !res.IsSharedWith(ctx, sid, tgwARN, acctB.ID) {
		t.Fatalf("expected Org share to resolve both acctA and acctB")
	}

	// 4b. OTHER-ACCOUNTS visibility & non-owner delete isolation
	memberA := &sts.CallerIdentity{SessionID: sid, AccountID: acctA.ID, PrincipalARN: "arn:aws:iam::" + acctA.ID + ":role/OrganizationAccountAccessRole", IsRoot: true}
	code, otherShares := callRAM(t, svc, http.MethodPost, "/getresourceshares", map[string]any{"resourceOwner": "OTHER-ACCOUNTS"}, memberA)
	if code != 200 || len(otherShares["resourceShares"].([]any)) != 2 {
		t.Fatalf("expected memberA to see 2 OTHER-ACCOUNTS shares, got %d %+v", code, otherShares)
	}
	tgwShareARN := orgShare["resourceShare"].(map[string]any)["resourceShareArn"].(string)
	code, _ = callRAM(t, svc, http.MethodDelete, "/deleteresourceshare?resourceShareArn="+tgwShareARN, nil, memberA)
	if code < 400 {
		t.Fatalf("expected non-owner delete to be rejected, got %d", code)
	}

	// 5. DeleteResourceShare by owner revokes access
	_, _ = callRAM(t, svc, http.MethodDelete, "/deleteresourceshare?resourceShareArn="+tgwShareARN, nil, caller)
	if res.IsSharedWith(ctx, sid, tgwARN, acctA.ID) {
		t.Fatalf("expected deleted share to revoke access")
	}

	// 6. Non-owner cannot share or associate another account's resource ARN.
	otherSubARN := "arn:aws:ec2:us-east-1:" + mgmt + ":subnet/subnet-private"
	code, errResp := callRAM(t, svc, http.MethodPost, "/createresourceshare", map[string]any{
		"name":         "stolen-share",
		"resourceArns": []string{otherSubARN},
		"principals":   []string{acctA.ID},
	}, memberA)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 when memberA shares mgmt resource via CreateResourceShare, got %d %+v", code, errResp)
	}
	code, ownShare := callRAM(t, svc, http.MethodPost, "/createresourceshare", map[string]any{
		"name":       "member-own-share",
		"principals": []string{acctB.ID},
	}, memberA)
	if code != 200 {
		t.Fatalf("memberA CreateResourceShare empty: %d %+v", code, ownShare)
	}
	ownShareARN := ownShare["resourceShare"].(map[string]any)["resourceShareArn"].(string)
	code, errResp = callRAM(t, svc, http.MethodPost, "/associateresourceshare", map[string]any{
		"resourceShareArn": ownShareARN,
		"resourceArns":     []string{otherSubARN},
	}, memberA)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 when memberA associates mgmt resource, got %d %+v", code, errResp)
	}

	// 7. T54: UpdateResourceShare, ListPrincipals, ListResources, GetResourcePolicies & external principal guard.
	newName := "sub-share-renamed"
	allowFalse := false
	code, upd := callRAM(t, svc, http.MethodPost, "/updateresourceshare", map[string]any{
		"resourceShareArn":        shareARN,
		"name":                    newName,
		"allowExternalPrincipals": allowFalse,
	}, caller)
	if code != 200 || upd["resourceShare"].(map[string]any)["name"] != newName {
		t.Fatalf("UpdateResourceShare failed: %d %+v", code, upd)
	}
	code, extErr := callRAM(t, svc, http.MethodPost, "/associateresourceshare", map[string]any{
		"resourceShareArn": shareARN,
		"principals":       []string{"999999999999"},
	}, caller)
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting external principal when allowExternalPrincipals=false, got %d %+v", code, extErr)
	}
	if lpCode, lp := callRAM(t, svc, http.MethodPost, "/listprincipals", map[string]any{}, caller); lpCode != 200 || len(lp["principals"].([]any)) == 0 {
		t.Fatalf("ListPrincipals failed: %d %+v", lpCode, lp)
	}
	if lrCode, lr := callRAM(t, svc, http.MethodPost, "/listresources", map[string]any{}, caller); lrCode != 200 || len(lr["resources"].([]any)) == 0 {
		t.Fatalf("ListResources failed: %d %+v", lrCode, lr)
	}
	if gpCode, gp := callRAM(t, svc, http.MethodPost, "/getresourcepolicies", map[string]any{"resourceArns": []string{subARN}}, caller); gpCode != 200 || len(gp["policies"].([]any)) != 1 {
		t.Fatalf("GetResourcePolicies failed: %d %+v", gpCode, gp)
	}

	// 8. External invitation workflow: PENDING -> Accept -> ASSOCIATED; Reject -> FAILED.
	extAcct := "999999999999"
	extCaller := &sts.CallerIdentity{SessionID: sid, AccountID: extAcct, PrincipalARN: "arn:aws:iam::" + extAcct + ":root", IsRoot: true}
	extResARN := "arn:aws:ec2:us-east-1:" + mgmt + ":prefix-list/pl-shared"
	code, extShare := callRAM(t, svc, http.MethodPost, "/createresourceshare", map[string]any{
		"name":                    "ext-pl-share",
		"resourceArns":            []string{extResARN},
		"principals":              []string{extAcct},
		"allowExternalPrincipals": true,
	}, caller)
	if code != 200 {
		t.Fatalf("CreateResourceShare external failed: %d %+v", code, extShare)
	}
	if res.IsSharedWith(ctx, sid, extResARN, extAcct) {
		t.Fatalf("external share must NOT be active before invitation acceptance")
	}
	code, invs := callRAM(t, svc, http.MethodPost, "/getresourceshareinvitations", map[string]any{}, extCaller)
	invList := invs["resourceShareInvitations"].([]any)
	if code != 200 || len(invList) != 1 {
		t.Fatalf("expected 1 pending invitation for %s, got %d %+v", extAcct, code, invs)
	}
	invARN := invList[0].(map[string]any)["resourceShareInvitationArn"].(string)
	if invList[0].(map[string]any)["status"] != "PENDING" {
		t.Fatalf("expected PENDING status, got %+v", invList[0])
	}
	code, acc := callRAM(t, svc, http.MethodPost, "/acceptresourceshareinvitation", map[string]any{"resourceShareInvitationArn": invARN}, extCaller)
	if code != 200 || acc["resourceShareInvitation"].(map[string]any)["status"] != "ACCEPTED" {
		t.Fatalf("AcceptResourceShareInvitation failed: %d %+v", code, acc)
	}
	if !res.IsSharedWith(ctx, sid, extResARN, extAcct) {
		t.Fatalf("expected external share active after accepting invitation")
	}

	// Reject workflow on second external account
	rejAcct := "888888888888"
	rejCaller := &sts.CallerIdentity{SessionID: sid, AccountID: rejAcct, PrincipalARN: "arn:aws:iam::" + rejAcct + ":root", IsRoot: true}
	rejResARN := "arn:aws:route53resolver:us-east-1:" + mgmt + ":resolver-rule/rslvr-rr-1"
	_, _ = callRAM(t, svc, http.MethodPost, "/createresourceshare", map[string]any{
		"name":                    "ext-rej-share",
		"resourceArns":            []string{rejResARN},
		"principals":              []string{rejAcct},
		"allowExternalPrincipals": true,
	}, caller)
	_, rejInvs := callRAM(t, svc, http.MethodPost, "/getresourceshareinvitations", map[string]any{}, rejCaller)
	rejInvARN := rejInvs["resourceShareInvitations"].([]any)[0].(map[string]any)["resourceShareInvitationArn"].(string)
	code, rej := callRAM(t, svc, http.MethodPost, "/rejectresourceshareinvitation", map[string]any{"resourceShareInvitationArn": rejInvARN}, rejCaller)
	if code != 200 || rej["resourceShareInvitation"].(map[string]any)["status"] != "REJECTED" {
		t.Fatalf("RejectResourceShareInvitation failed: %d %+v", code, rej)
	}
	if res.IsSharedWith(ctx, sid, rejResARN, rejAcct) {
		t.Fatalf("rejected external share must NOT be active")
	}
}
