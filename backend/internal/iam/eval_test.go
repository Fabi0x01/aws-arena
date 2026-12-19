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
