package iam

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

func TestEvalResolvesPathQualifiedSSORole(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "iam-path.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	store := NewStore(st)
	eval := NewEvaluator(store)
	sid := "s-sso-path"
	acct := "222222222222"

	trust := PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": "arn:aws:iam::111111111111:root"},
			Action:    StringOrSlice{"sts:AssumeRole"},
		}},
	}
	roleARN, err := store.CreateRoleWithPath(ctx, sid, acct, "/aws-reserved/sso.amazonaws.com/", "AWSReservedSSO_RO_12345678", trust)
	if err != nil {
		t.Fatalf("CreateRoleWithPath: %v", err)
	}
	if err := store.AttachManagedPolicy(ctx, sid, roleARN, "arn:aws:iam::aws:policy/ReadOnlyAccess"); err != nil {
		t.Fatalf("AttachManagedPolicy: %v", err)
	}
	eval.Invalidate(sid)

	callerARN := "arn:aws:sts::222222222222:assumed-role/AWSReservedSSO_RO_12345678/alice"
	allowDec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID:    acct,
		PrincipalARN: callerARN,
		Action:       "s3:ListAllMyBuckets",
		Resource:     "*",
	})
	if !allowDec.Allowed {
		t.Fatalf("expected s3:ListAllMyBuckets allowed for path-qualified SSO role, got denied: %+v", allowDec)
	}
	denyDec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID:    acct,
		PrincipalARN: callerARN,
		Action:       "s3:PutObject",
		Resource:     "arn:aws:s3:::bucket/key",
	})
	if denyDec.Allowed {
		t.Fatalf("expected s3:PutObject denied for ReadOnlyAccess SSO role, got allowed")
	}
}
