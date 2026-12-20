package orgs

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestM17AccountActiveAndResolveSCPChainFailClosed(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "orgs-susp.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	ist := iam.NewStore(d)
	ev := iam.NewEvaluator(ist)
	st := NewStore(d)
	svc := NewService(st, ev)
	ctx := context.Background()
	sid := "s-susp"
	mgmt := "111111111111"
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: mgmt, PrincipalARN: "arn:aws:iam::" + mgmt + ":role/ArenaAdmin"}

	_ = callOrgsM8(t, svc, caller, "CreateOrganization", map[string]any{})
	memResp := callOrgsM8(t, svc, caller, "CreateAccount", map[string]any{"AccountName": "Worker", "Email": "worker@arena.local"})
	if memResp.Code != 200 {
		t.Fatalf("CreateAccount failed: %d %s", memResp.Code, memResp.Body.String())
	}
	accts, _ := st.ListAllAccounts(ctx, sid)
	var memID string
	for _, a := range accts {
		if a.ID != mgmt {
			memID = a.ID
		}
	}
	if memID == "" {
		t.Fatalf("expected member account created")
	}

	// Management and active member return true; unknown returns false.
	if !st.AccountActive(ctx, sid, mgmt) {
		t.Fatalf("expected management account active")
	}
	if !st.AccountActive(ctx, sid, memID) {
		t.Fatalf("expected member account active")
	}
	if st.AccountActive(ctx, sid, "999999999999") {
		t.Fatalf("expected unknown account inactive")
	}

	// Close (suspend) member account -> AccountActive returns false, AccountExists still returns true.
	if r := callOrgsM8(t, svc, caller, "CloseAccount", map[string]any{"AccountId": memID}); r.Code != 200 {
		t.Fatalf("CloseAccount failed: %d %s", r.Code, r.Body.String())
	}
	if st.AccountActive(ctx, sid, memID) {
		t.Fatalf("expected SUSPENDED account to return false from AccountActive")
	}
	if !st.AccountExists(ctx, sid, memID) {
		t.Fatalf("expected SUSPENDED account to still return true from AccountExists")
	}

	// ResolveSCPChain for unknown non-management account MUST fail closed (non-empty levels that deny all).
	mgmtOut, levels, err := st.ResolveSCPChain(ctx, sid, "999999999999")
	if err != nil {
		t.Fatalf("unexpected error from ResolveSCPChain: %v", err)
	}
	if mgmtOut != mgmt {
		t.Fatalf("expected mgmt=%s, got %s", mgmt, mgmtOut)
	}
	if len(levels) == 0 {
		t.Fatalf("expected non-empty fail-closed SCP levels for unknown account, got nil/empty")
	}
	ghostRole := "arn:aws:iam::999999999999:role/Ghost"
	_, _ = ist.CreateRole(ctx, sid, "999999999999", "Ghost", iam.PolicyDoc{})
	_ = ist.PutInlinePolicy(ctx, sid, ghostRole, "All", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	ev.Invalidate(sid)
	dec := ev.Evaluate(ctx, sid, iam.EvalRequest{
		AccountID:           "999999999999",
		ManagementAccountID: mgmtOut,
		PrincipalARN:        ghostRole,
		Action:              "s3:GetObject",
		Resource:            "arn:aws:s3:::any/key",
		SCPLevels:           levels,
	})
	if dec.Allowed || dec.MatchedSource != "scp_deny" {
		t.Fatalf("expected unknown account denied by fail-closed SCP chain, got %+v", dec)
	}

	// Unknown non-management account MUST STILL fail closed even when SCPs are disabled on root.
	root, err := st.GetRoot(ctx, sid)
	if err != nil || root == nil {
		t.Fatalf("GetRoot failed: %v", err)
	}
	root.PolicyTypes = nil
	if err := st.putEntity(ctx, sid, "root", root.ID, "", *root); err != nil {
		t.Fatalf("putEntity root failed: %v", err)
	}
	_, levelsDisabled, err := st.ResolveSCPChain(ctx, sid, "999999999999")
	if err != nil {
		t.Fatalf("unexpected error from ResolveSCPChain with SCP disabled: %v", err)
	}
	if len(levelsDisabled) == 0 {
		t.Fatalf("expected non-empty fail-closed SCP levels for unknown account when SCPs are disabled on root")
	}
}
