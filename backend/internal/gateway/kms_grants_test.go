package gateway

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

func TestKMSGrantsAliasAndSecretsARNNormalization(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "kmsg.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	iamStore := iam.NewStore(st)
	eval := iam.NewEvaluator(iamStore)
	gw := New(Config{}, nil, nil, nil, iamStore, eval, nil, st, nil)

	sid, acct, reg := "s1", "111111111111", "us-east-1"
	keyID := "12345678-1111-2222-3333-444444444444"
	keyARN := "arn:aws:kms:us-east-1:111111111111:key/" + keyID

	// CreateAlias -> resolveKMSAlias.
	gw.applyKMSPostResponse(ctx, sid, acct, &ParsedRequest{
		Service: "kms", Operation: "CreateAlias", Region: reg,
		RawBody: []byte(`{"AliasName":"alias/app-key","TargetKeyId":"` + keyID + `"}`),
	}, nil)
	if got := gw.normalizeKMSKeyARN(sid, acct, reg, "alias/app-key"); got != keyARN {
		t.Fatalf("expected alias/app-key -> %s, got %s", keyARN, got)
	}

	// CreateGrant merges an Allow statement into key resource policy.
	gw.applyKMSPostResponse(ctx, sid, acct, &ParsedRequest{
		Service: "kms", Operation: "CreateGrant", Region: reg,
		RawBody: []byte(`{"KeyId":"alias/app-key","GranteePrincipal":"arn:aws:iam::111111111111:role/worker","Operations":["Decrypt"]}`),
	}, []byte(`{"GrantId":"g-123"}`))
	doc, _ := iamStore.GetResourcePolicy(ctx, sid, keyARN)
	if doc == nil {
		t.Fatalf("expected resource policy persisted after CreateGrant")
	}
	foundGrant := false
	for _, s := range doc.Statement {
		if s.Sid == "arena-kms-grant-g-123" && s.Effect == "Allow" {
			foundGrant = true
		}
	}
	if !foundGrant {
		t.Fatalf("expected grant statement in key policy, got %+v", doc.Statement)
	}

	// RevokeGrant removes the grant statement.
	gw.applyKMSPostResponse(ctx, sid, acct, &ParsedRequest{
		Service: "kms", Operation: "RevokeGrant", Region: reg,
		RawBody: []byte(`{"KeyId":"alias/app-key","GrantId":"g-123"}`),
	}, nil)
	doc2, _ := iamStore.GetResourcePolicy(ctx, sid, keyARN)
	for _, s := range doc2.Statement {
		if s.Sid == "arena-kms-grant-g-123" {
			t.Fatalf("expected grant statement removed after RevokeGrant")
		}
	}

	// DeleteAlias clears alias mapping.
	gw.applyKMSPostResponse(ctx, sid, acct, &ParsedRequest{
		Service: "kms", Operation: "DeleteAlias", Region: reg,
		RawBody: []byte(`{"AliasName":"alias/app-key"}`),
	}, nil)
	if got := gw.resolveKMSAlias(sid, acct, reg, "alias/app-key"); got != "" {
		t.Fatalf("expected alias cleared after DeleteAlias, got %s", got)
	}

	// Secrets Manager -XXXXXX suffix normalization.
	if got := normalizeSecretsManagerARN("arn:aws:secretsmanager:us-east-1:111111111111:secret:db-pass-AbCd12"); got != "arn:aws:secretsmanager:us-east-1:111111111111:secret:db-pass" {
		t.Fatalf("unexpected normalized secret ARN: %s", got)
	}
	if got := normalizeSecretsManagerARN("arn:aws:secretsmanager:us-east-1:111111111111:secret:db-pass"); got != "arn:aws:secretsmanager:us-east-1:111111111111:secret:db-pass" {
		t.Fatalf("expected plain secret ARN unchanged, got %s", got)
	}
}
