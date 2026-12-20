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
}
