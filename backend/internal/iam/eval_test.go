package iam

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

func newTestIAM(t *testing.T) (*Store, *Evaluator) {
	t.Helper()
	s, err := db.Open(filepath.Join(t.TempDir(), "iam.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	store := NewStore(s)
	return store, NewEvaluator(store)
}

func TestIAMEvalExplicitDenyOverridesAllow(t *testing.T) {
	store, eval := newTestIAM(t)
	ctx := context.Background()
	sid := "s-1"
	roleARN := "arn:aws:iam::111111111111:role/AppRole"

	_, _ = store.CreateRole(ctx, sid, "111111111111", "AppRole", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Principal: map[string]any{"Service": "ec2.amazonaws.com"}, Action: StringOrSlice{"sts:AssumeRole"}}},
	})
	_ = store.PutInlinePolicy(ctx, sid, roleARN, "AllowAll", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"*"}, Resource: StringOrSlice{"*"}}},
	})
	_ = store.SetResourcePolicy(ctx, sid, "arn:aws:s3:::prod-bucket", PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect:    "Deny",
			Principal: "*",
			Action:    StringOrSlice{"s3:DeleteObject"},
			Resource:  StringOrSlice{"arn:aws:s3:::prod-bucket/*"},
		}},
	})
	eval.Invalidate(sid)

	dec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID:    "111111111111",
		PrincipalARN: roleARN,
		Action:       "s3:DeleteObject",
		Resource:     "arn:aws:s3:::prod-bucket/secret.txt",
	})
	if dec.Allowed || dec.MatchedSource != "explicit_deny" {
		t.Fatalf("expected explicit_deny, got %+v", dec)
	}
}

func TestIAMEvalSCPEnforcement(t *testing.T) {
	store, eval := newTestIAM(t)
	ctx := context.Background()
	sid := "s-scp"
	roleARN := "arn:aws:iam::222222222222:role/Admin"
	_, _ = store.CreateRole(ctx, sid, "222222222222", "Admin", PolicyDoc{})
	_ = store.PutInlinePolicy(ctx, sid, roleARN, "AdminAll", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"*"}, Resource: StringOrSlice{"*"}}},
	})

	scp := PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Deny", Action: StringOrSlice{"ec2:TerminateInstances"}, Resource: StringOrSlice{"*"}}},
	}

	// Member account blocked by SCP.
	dec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID:    "222222222222",
		PrincipalARN: roleARN,
		Action:       "ec2:TerminateInstances",
		Resource:     "*",
		SCPs:         []PolicyDoc{scp},
	})
	if dec.Allowed {
		t.Fatalf("expected member account SCP deny, got %+v", dec)
	}

	// Management account bypasses SCP.
	mgmtARN := "arn:aws:iam::111111111111:role/Admin"
	_, _ = store.CreateRole(ctx, sid, "111111111111", "Admin", PolicyDoc{})
	_ = store.PutInlinePolicy(ctx, sid, mgmtARN, "AdminAll", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"*"}, Resource: StringOrSlice{"*"}}},
	})
	eval.SetManagementAccountID("111111111111")
	eval.Invalidate(sid)

	decMgmt := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID:    "111111111111",
		PrincipalARN: mgmtARN,
		Action:       "ec2:TerminateInstances",
		Resource:     "*",
		SCPs:         []PolicyDoc{scp},
	})
	if !decMgmt.Allowed {
		t.Fatalf("expected management account to bypass SCP, got %+v", decMgmt)
	}
}

func TestIAMEvalVPCEPolicyRestriction(t *testing.T) {
	store, eval := newTestIAM(t)
	ctx := context.Background()
	sid := "s-vpce"
	roleARN := "arn:aws:iam::111111111111:role/Worker"
	_, _ = store.CreateRole(ctx, sid, "111111111111", "Worker", PolicyDoc{})
	_ = store.PutInlinePolicy(ctx, sid, roleARN, "S3All", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"s3:*"}, Resource: StringOrSlice{"*"}}},
	})
	_ = store.SetResourcePolicy(ctx, sid, "arn:aws:ec2:us-east-1:111111111111:vpc-endpoint/vpce-123", PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect:    "Allow",
			Principal: "*",
			Action:    StringOrSlice{"s3:GetObject"},
			Resource:  StringOrSlice{"arn:aws:s3:::allowed/*"},
		}},
	})
	eval.Invalidate(sid)

	allowed := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: "111111111111", PrincipalARN: roleARN, Action: "s3:GetObject",
		Resource: "arn:aws:s3:::allowed/file.txt", ViaVPCE: true, SourceVpce: "vpce-123",
	})
	if !allowed.Allowed {
		t.Fatalf("expected allowed bucket via VPCE, got %+v", allowed)
	}
	denied := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: "111111111111", PrincipalARN: roleARN, Action: "s3:GetObject",
		Resource: "arn:aws:s3:::other/key", ViaVPCE: true, SourceVpce: "vpce-123",
	})
	if denied.Allowed {
		t.Fatalf("expected VPCE policy deny for other bucket, got %+v", denied)
	}
}

func TestIAMEvalPermissionsBoundaryAndSessionPolicy(t *testing.T) {
	store, eval := newTestIAM(t)
	ctx := context.Background()
	sid := "s-bound"
	roleARN := "arn:aws:iam::111111111111:role/Dev"
	_, _ = store.CreateRole(ctx, sid, "111111111111", "Dev", PolicyDoc{})
	_ = store.PutInlinePolicy(ctx, sid, roleARN, "All", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"*"}, Resource: StringOrSlice{"*"}}},
	})
	boundARN, _ := store.CreatePolicy(ctx, sid, "111111111111", "S3ReadOnly", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"s3:GetObject"}, Resource: StringOrSlice{"*"}}},
	})
	_ = store.SetPermissionsBoundary(ctx, sid, roleARN, boundARN)
	eval.Invalidate(sid)

	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: roleARN, Action: "ec2:RunInstances", Resource: "*"}); dec.Allowed {
		t.Fatalf("expected permissions boundary to deny ec2:RunInstances, got %+v", dec)
	}
	sessionPol := &PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"s3:ListBucket"}, Resource: StringOrSlice{"*"}}},
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: roleARN, Action: "s3:GetObject", Resource: "arn:aws:s3:::b/k", SessionPolicy: sessionPol}); dec.Allowed {
		t.Fatalf("expected session policy to cap s3:GetObject, got %+v", dec)
	}
}

func TestIAMEvalResourcePolicyCrossAccountAndSameAccount(t *testing.T) {
	store, eval := newTestIAM(t)
	ctx := context.Background()
	sid := "s-res"
	userARN := "arn:aws:iam::111111111111:user/alice"
	_, _ = store.CreateUser(ctx, sid, "111111111111", "alice")
	keyARN := "arn:aws:kms:us-east-1:111111111111:key/key-abc"
	_ = store.SetResourcePolicy(ctx, sid, keyARN, PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": userARN},
			Action:    StringOrSlice{"kms:Decrypt"},
			Resource:  StringOrSlice{keyARN},
		}},
	})
	eval.Invalidate(sid)

	dec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID:    "111111111111",
		PrincipalARN: userARN,
		Action:       "kms:Decrypt",
		Resource:     keyARN,
	})
	if !dec.Allowed {
		t.Fatalf("expected resource policy to allow kms:Decrypt, got %+v", dec)
	}
}

func TestIAMEvalResourceDenyRespectsPrincipal(t *testing.T) {
	store, eval := newTestIAM(t)
	ctx := context.Background()
	sid := "s-deny-prin"
	evilARN := "arn:aws:iam::111111111111:user/evil"
	goodARN := "arn:aws:iam::111111111111:user/good"
	_, _ = store.CreateUser(ctx, sid, "111111111111", "evil")
	_, _ = store.CreateUser(ctx, sid, "111111111111", "good")
	_ = store.PutInlinePolicy(ctx, sid, evilARN, "All", PolicyDoc{Version: "2012-10-17", Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"s3:*"}, Resource: StringOrSlice{"*"}}}})
	_ = store.PutInlinePolicy(ctx, sid, goodARN, "All", PolicyDoc{Version: "2012-10-17", Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"s3:*"}, Resource: StringOrSlice{"*"}}}})
	_ = store.SetResourcePolicy(ctx, sid, "arn:aws:s3:::shared-bucket", PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect:    "Deny",
			Principal: map[string]any{"AWS": evilARN},
			Action:    StringOrSlice{"s3:GetObject"},
			Resource:  StringOrSlice{"arn:aws:s3:::shared-bucket/*"},
		}},
	})
	eval.Invalidate(sid)

	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: evilARN, Action: "s3:GetObject", Resource: "arn:aws:s3:::shared-bucket/f"}); dec.Allowed {
		t.Fatalf("expected evil user denied, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: goodARN, Action: "s3:GetObject", Resource: "arn:aws:s3:::shared-bucket/f"}); !dec.Allowed {
		t.Fatalf("expected good user allowed, got %+v", dec)
	}
}

func TestIAMEvalSecurityEdgeCases(t *testing.T) {
	store, eval := newTestIAM(t)
	ctx := context.Background()
	sid := "s-sec"

	// 1. Unknown principal from ANOTHER account must NOT be treated as same-account.
	_ = store.SetResourcePolicy(ctx, sid, "arn:aws:s3:::acct-bucket", PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect: "Allow", Principal: "*", Action: StringOrSlice{"s3:GetObject"}, Resource: StringOrSlice{"arn:aws:s3:::acct-bucket/*"},
		}},
	})
	eval.Invalidate(sid)
	if dec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: "111111111111", PrincipalARN: "arn:aws:iam::999999999999:role/Outsider",
		Action: "s3:GetObject", Resource: "arn:aws:s3:::acct-bucket/data",
	}); dec.Allowed {
		t.Fatalf("expected unknown cross-account principal denied without identity allow, got %+v", dec)
	}

	// 2. Principal map with both AWS and Service keys checks Service too.
	trust := &PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect: "Allow", Principal: map[string]any{"AWS": "arn:aws:iam::111111111111:user/bob", "Service": "ec2.amazonaws.com"},
			Action: StringOrSlice{"sts:AssumeRole"},
		}},
	}
	if !EvaluateTrustPolicy(trust, "ec2.amazonaws.com", "sts:AssumeRole", nil) {
		t.Fatalf("expected combined AWS+Service principal map to match Service")
	}

	// 3. StringNotEquals must return false when context key is missing.
	roleARN := "arn:aws:iam::111111111111:role/CondRole"
	_, _ = store.CreateRole(ctx, sid, "111111111111", "CondRole", PolicyDoc{})
	_ = store.PutInlinePolicy(ctx, sid, roleARN, "CondAllow", PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect: "Allow", Action: StringOrSlice{"s3:GetObject"}, Resource: StringOrSlice{"*"},
			Condition: map[string]map[string]any{"StringNotEquals": {"aws:SourceVpce": "vpce-bad"}},
		}},
	})
	eval.Invalidate(sid)
	if dec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: "111111111111", PrincipalARN: roleARN, Action: "s3:GetObject", Resource: "*",
	}); dec.Allowed {
		t.Fatalf("expected StringNotEquals on missing context key to NOT allow, got %+v", dec)
	}

	// 4. Unknown condition operator must fail closed (match) on explicit Deny.
	_ = store.PutInlinePolicy(ctx, sid, roleARN, "UnknownDeny", PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{
			{Effect: "Allow", Action: StringOrSlice{"kms:Decrypt"}, Resource: StringOrSlice{"*"}},
			{Effect: "Deny", Action: StringOrSlice{"kms:Decrypt"}, Resource: StringOrSlice{"*"},
				Condition: map[string]map[string]any{"NumericGreaterThanIfExists": {"aws:EpochTime": "0"}}},
		},
	})
	eval.Invalidate(sid)
	if dec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: "111111111111", PrincipalARN: roleARN, Action: "kms:Decrypt", Resource: "*",
	}); dec.Allowed {
		t.Fatalf("expected unknown condition operator on Deny to fail closed, got %+v", dec)
	}
}

func TestIAMEvalMultiLevelSCPLevelsIntersection(t *testing.T) {
	store, eval := newTestIAM(t)
	ctx := context.Background()
	sid := "s-scplevels"
	eval.SetManagementAccountID("111111111111")

	fullAllow := PolicyDoc{Version: "2012-10-17", Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"*"}, Resource: StringOrSlice{"*"}}}}
	s3Only := PolicyDoc{Version: "2012-10-17", Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"s3:*"}, Resource: StringOrSlice{"*"}}}}

	memberARN := "arn:aws:iam::222222222222:role/Admin"
	_, _ = store.CreateRole(ctx, sid, "222222222222", "Admin", PolicyDoc{})
	_ = store.PutInlinePolicy(ctx, sid, memberARN, "All", fullAllow)
	mgmtARN := "arn:aws:iam::111111111111:role/Admin"
	_, _ = store.CreateRole(ctx, sid, "111111111111", "Admin", PolicyDoc{})
	_ = store.PutInlinePolicy(ctx, sid, mgmtARN, "All", fullAllow)
	eval.Invalidate(sid)

	levels := [][]PolicyDoc{{fullAllow}, {s3Only}, {fullAllow}}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "222222222222", PrincipalARN: memberARN, Action: "s3:GetObject", Resource: "arn:aws:s3:::b/k", SCPLevels: levels}); !dec.Allowed {
		t.Fatalf("expected s3:GetObject allowed by intersection, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "222222222222", PrincipalARN: memberARN, Action: "ec2:RunInstances", Resource: "*", SCPLevels: levels}); dec.Allowed || dec.MatchedSource != "scp_deny" {
		t.Fatalf("expected ec2:RunInstances denied by OU SCP level, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: mgmtARN, Action: "ec2:RunInstances", Resource: "*", SCPLevels: levels}); !dec.Allowed {
		t.Fatalf("expected Management Account to bypass SCPLevels, got %+v", dec)
	}
}

func TestIAMEvalM2RemediationSecurityInvariants(t *testing.T) {
	store, eval := newTestIAM(t)
	ctx := context.Background()

	// 1. AWS-GR_DISALLOW_ROOT_ACCESS SCP denies member :root, allows member role, mgmt :root bypasses.
	disallowRoot := PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect: "Deny", Action: StringOrSlice{"*"}, Resource: StringOrSlice{"*"},
			Condition: map[string]map[string]any{"StringLike": {"aws:PrincipalArn": "arn:aws:iam::*:root"}},
		}},
	}
	allowAll := PolicyDoc{Version: "2012-10-17", Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"*"}, Resource: StringOrSlice{"*"}}}}
	sid := "s-root-gr"
	memberRole := "arn:aws:iam::222222222222:role/Admin"
	_, _ = store.CreateRole(ctx, sid, "222222222222", "Admin", PolicyDoc{})
	_ = store.PutInlinePolicy(ctx, sid, memberRole, "All", allowAll)
	eval.Invalidate(sid)

	levels := [][]PolicyDoc{{allowAll, disallowRoot}}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: "222222222222", ManagementAccountID: "111111111111",
		PrincipalARN: "arn:aws:iam::222222222222:root", Action: "s3:ListAllMyBuckets", Resource: "*", SCPLevels: levels,
	}); dec.Allowed || dec.MatchedSource != "explicit_deny" {
		t.Fatalf("expected member :root denied by AWS-GR_DISALLOW_ROOT_ACCESS, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: "222222222222", ManagementAccountID: "111111111111",
		PrincipalARN: memberRole, Action: "s3:ListAllMyBuckets", Resource: "*", SCPLevels: levels,
	}); !dec.Allowed {
		t.Fatalf("expected member role allowed despite AWS-GR_DISALLOW_ROOT_ACCESS, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: "111111111111", ManagementAccountID: "111111111111",
		PrincipalARN: "arn:aws:iam::111111111111:root", Action: "s3:ListAllMyBuckets", Resource: "*", SCPLevels: levels,
	}); !dec.Allowed {
		t.Fatalf("expected mgmt :root to bypass AWS-GR_DISALLOW_ROOT_ACCESS, got %+v", dec)
	}

	// 2. EvaluateTrustPolicy allows :root trust for same-account role and rejects substring spoofing.
	trustRoot := &PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect: "Allow", Principal: map[string]any{"AWS": "arn:aws:iam::111111111111:root"}, Action: StringOrSlice{"sts:AssumeRole"},
		}},
	}
	if !EvaluateTrustPolicy(trustRoot, "arn:aws:iam::111111111111:role/ArenaAdmin", "sts:AssumeRole", nil) {
		t.Fatalf("expected :root trust policy to allow arn:aws:iam::111111111111:role/ArenaAdmin")
	}
	if EvaluateTrustPolicy(trustRoot, "arn:aws:iam::333333333333:role/foo:111111111111:bar", "sts:AssumeRole", nil) {
		t.Fatalf("expected :root trust policy to reject substring-spoofed account in role name")
	}

	// 3. Empty SCP level fails closed.
	if dec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: "222222222222", ManagementAccountID: "111111111111",
		PrincipalARN: memberRole, Action: "s3:ListAllMyBuckets", Resource: "*", SCPLevels: [][]PolicyDoc{{allowAll}, {}},
	}); dec.Allowed || dec.MatchedSource != "scp_deny" {
		t.Fatalf("expected empty SCP level to fail closed with scp_deny, got %+v", dec)
	}

	// 4. Session-scoped ManagementAccountID does not bleed across sessions.
	sid2 := "s-other"
	role2 := "arn:aws:iam::333333333333:role/Admin"
	_, _ = store.CreateRole(ctx, sid2, "333333333333", "Admin", PolicyDoc{})
	_ = store.PutInlinePolicy(ctx, sid2, role2, "All", allowAll)
	eval.Invalidate(sid2)
	if dec := eval.Evaluate(ctx, sid2, EvalRequest{
		AccountID: "333333333333", ManagementAccountID: "999999999999",
		PrincipalARN: role2, Action: "ec2:TerminateInstances", Resource: "*",
		SCPLevels: [][]PolicyDoc{{PolicyDoc{Version: "2012-10-17", Statement: []Statement{{Effect: "Deny", Action: StringOrSlice{"ec2:TerminateInstances"}, Resource: StringOrSlice{"*"}}}}}},
	}); dec.Allowed {
		t.Fatalf("expected non-mgmt account in sid2 denied, got %+v", dec)
	}

	// 5. Account-scoped S3 resource policy does not apply to another account.
	_ = store.SetResourcePolicy(ctx, sid, "arn:aws:s3::222222222222:shared", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Deny", Principal: "*", Action: StringOrSlice{"s3:GetObject"}, Resource: StringOrSlice{"arn:aws:s3:::shared/*"}}},
	})
	role1 := "arn:aws:iam::111111111111:role/Admin"
	_, _ = store.CreateRole(ctx, sid, "111111111111", "Admin", PolicyDoc{})
	_ = store.PutInlinePolicy(ctx, sid, role1, "All", allowAll)
	eval.Invalidate(sid)
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "222222222222", PrincipalARN: memberRole, Action: "s3:GetObject", Resource: "arn:aws:s3:::shared/k"}); dec.Allowed {
		t.Fatalf("expected account 222222222222 denied by its scoped bucket policy, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: role1, Action: "s3:GetObject", Resource: "arn:aws:s3:::shared/k"}); !dec.Allowed {
		t.Fatalf("expected account 111111111111 unaffected by account 222222222222 bucket policy, got %+v", dec)
	}
}
