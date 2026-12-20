package sts

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

func TestM19STSPersistStatusParentAndExtendExpiry(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "sts_m19.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	svc1 := NewService(d, iamStore, eval)

	sid := "s-sts-m19"
	acct := "111111111111"
	parentARN := "arn:aws:iam::111111111111:user/alice"

	if err := svc1.RegisterAccessKey(ctx, sid, acct, parentARN, "AKIATEST1234", "SECRET1234"); err != nil {
		t.Fatalf("RegisterAccessKey: %v", err)
	}
	svc1.SetAccessKeyStatus(ctx, sid, "AKIATEST1234", false)

	fedID := &CallerIdentity{
		SessionID:          sid,
		AccountID:          acct,
		PrincipalARN:       "arn:aws:sts::111111111111:federated-user/temp-alice",
		ParentPrincipalARN: parentARN,
		AccessKeyID:        "ASIATEST5678",
		SecretAccessKey:    "SECRET5678",
		SessionToken:       "TOK5678",
		ExpiresAt:          time.Now().UTC().Add(-10 * time.Minute),
	}
	if err := svc1.storeIdentity(ctx, fedID); err != nil {
		t.Fatalf("storeIdentity: %v", err)
	}

	// Simulate restart with fresh Service instance.
	svc2 := NewService(d, iamStore, eval)
	if err := svc2.LoadSession(ctx, sid); err != nil {
		t.Fatalf("LoadSession: %v", err)
	}

	// Inactive key must remain inactive after reload.
	if _, ok := svc2.ResolveAccessKey("AKIATEST1234"); ok {
		t.Fatalf("expected inactive access key AKIATES1234 to remain denied after reload")
	}
	svc2.SetAccessKeyStatus(ctx, sid, "AKIATEST1234", true)
	if id, ok := svc2.ResolveAccessKey("AKIATEST1234"); !ok || id.PrincipalARN != parentARN {
		t.Fatalf("expected re-activated access key to resolve, got ok=%v id=%+v", ok, id)
	}

	// Expired federated key should fail until ExtendExpiry.
	if _, ok := svc2.ResolveAccessKey("ASIATEST5678"); ok {
		t.Fatalf("expected expired federated key to fail resolution before ExtendExpiry")
	}
	newExp := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second)
	if err := svc2.ExtendExpiry(ctx, sid, "ASIATEST5678", newExp); err != nil {
		t.Fatalf("ExtendExpiry: %v", err)
	}
	got, ok := svc2.ResolveAccessKey("ASIATEST5678")
	if !ok {
		t.Fatalf("expected federated key to resolve after ExtendExpiry")
	}
	if got.ParentPrincipalARN != parentARN {
		t.Fatalf("expected parent principal %q, got %q", parentARN, got.ParentPrincipalARN)
	}

	// Verify ExtendExpiry persisted to SQLite.
	svc3 := NewService(d, iamStore, eval)
	if err := svc3.LoadSession(ctx, sid); err != nil {
		t.Fatalf("LoadSession svc3: %v", err)
	}
	got3, ok := svc3.ResolveAccessKey("ASIATEST5678")
	if !ok || !got3.ExpiresAt.Equal(newExp) || got3.ParentPrincipalARN != parentARN {
		t.Fatalf("expected persisted expiry %v & parent %q, got ok=%v id=%+v", newExp, parentARN, ok, got3)
	}

	// ExtendExpiry must reject missing key and wrong sessionID.
	if err := svc3.ExtendExpiry(ctx, sid, "MISSINGKEY", newExp); err == nil {
		t.Fatalf("expected ExtendExpiry to fail for missing key")
	}
	if err := svc3.ExtendExpiry(ctx, "wrong-session", "ASIATEST5678", newExp.Add(time.Hour)); err == nil {
		t.Fatalf("expected ExtendExpiry to fail for wrong sessionID")
	}
}

func TestM19STSLoadSessionFailClosedAndNoOverwriteLiveVault(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "sts_failclosed.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	svc := NewService(d, iamStore, eval)

	sid := "s-sts-fc"
	acct := "111111111111"
	if err := svc.RegisterAccessKey(ctx, sid, acct, "arn:aws:iam::111111111111:user/bob", "AKIABOB1", "SECRETBOB"); err != nil {
		t.Fatalf("RegisterAccessKey: %v", err)
	}

	// Live vault mutation must NOT be overwritten by stale DB row in LoadSession.
	svc.mu.Lock()
	svc.vault["AKIABOB1"].Inactive = true
	svc.mu.Unlock()
	if err := svc.LoadSession(ctx, sid); err != nil {
		t.Fatalf("LoadSession live vault: %v", err)
	}
	if _, ok := svc.ResolveAccessKey("AKIABOB1"); ok {
		t.Fatalf("expected LoadSession not to overwrite live vault inactive flag")
	}

	// Malformed session_policy_json must fail closed.
	_, err = d.DB().ExecContext(ctx,
		`INSERT INTO sts_sessions (access_key_id, session_id, account_id, principal_arn, secret_access_key, session_token, session_policy_json, is_root, expires_at, inactive, parent_principal_arn)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, 0, '')`,
		"ASIABADPOL", sid, acct, "arn:aws:sts::111111111111:assumed-role/R/s", "sec", "tok", "{not-json", time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
	)
	if err != nil {
		t.Fatalf("insert malformed policy row: %v", err)
	}
	svc2 := NewService(d, iamStore, eval)
	if err := svc2.LoadSession(ctx, sid); err == nil {
		t.Fatalf("expected LoadSession to fail closed on malformed session_policy_json")
	}
}
