package lambda

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestM17LambdaAddPermissionSourceArnAndSourceAccount(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "lambda_m17.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	fake := dockerctl.NewFakeClient()
	ec2Store := ec2cp.NewStore(d)
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	stsSvc := sts.NewService(d, iamStore, eval)
	rec := reconciler.New(fake, ec2Store, reconciler.Config{RouterImage: "aws-arena/vpc-router:local"})
	pool := NewPool(fake, ec2Store, rec, stsSvc, "aws-arena/lambda-runtime:local")
	store := NewStore(d)
	svc := NewService(store, pool, iamStore, eval, ec2Store)

	ctx := context.Background()
	sid := "s-lam-m17"
	acct := "111111111111"
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct, PrincipalARN: "arn:aws:iam::" + acct + ":role/Admin"}

	roleARN, _ := iamStore.CreateRole(ctx, sid, acct, "ExecRole", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"Service": "lambda.amazonaws.com"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	zipB64 := base64.StdEncoding.EncodeToString(makeZip(t, map[string]string{"index.py": "def handler(e,c): return {'ok': True}"}))
	fn, err := svc.CreateFunction(ctx, sid, acct, "us-east-1", map[string]any{
		"FunctionName": "src-fn",
		"Runtime":      "python3.12",
		"Handler":      "index.handler",
		"Role":         roleARN,
		"Code":         map[string]any{"ZipFile": zipB64},
	})
	if err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	raw, _ := json.Marshal(map[string]string{
		"StatementId":   "s3-trigger",
		"Action":        "lambda:InvokeFunction",
		"Principal":     "s3.amazonaws.com",
		"SourceArn":     "arn:aws:s3:::allowed-bucket",
		"SourceAccount": acct,
	})
	req := httptest.NewRequest(http.MethodPost, "/2015-03-31/functions/src-fn/policy", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	p := &gateway.ParsedRequest{Service: "lambda", Operation: "AddPermission", Region: "us-east-1", Protocol: "rest-json", RawBody: raw}
	if !svc.HandleAWS(rr, req, p, caller) || rr.Code != http.StatusCreated {
		t.Fatalf("AddPermission failed: %d %s", rr.Code, rr.Body.String())
	}

	// Matching SourceArn + SourceAccount -> allowed.
	okDec := eval.Evaluate(ctx, sid, iam.EvalRequest{
		AccountID:    acct,
		PrincipalARN: "s3.amazonaws.com",
		Action:       "lambda:InvokeFunction",
		Resource:     fn.FunctionArn,
		Context: map[string]string{
			"AWS:SourceArn":     "arn:aws:s3:::allowed-bucket",
			"AWS:SourceAccount": acct,
		},
	})
	if !okDec.Allowed {
		t.Fatalf("expected matching SourceArn+SourceAccount allowed, got %+v", okDec)
	}

	// Mismatched SourceArn -> denied.
	badArnDec := eval.Evaluate(ctx, sid, iam.EvalRequest{
		AccountID:    acct,
		PrincipalARN: "s3.amazonaws.com",
		Action:       "lambda:InvokeFunction",
		Resource:     fn.FunctionArn,
		Context: map[string]string{
			"AWS:SourceArn":     "arn:aws:s3:::evil-bucket",
			"AWS:SourceAccount": acct,
		},
	})
	if badArnDec.Allowed {
		t.Fatalf("expected mismatched SourceArn denied, got %+v", badArnDec)
	}

	// Mismatched SourceAccount -> denied.
	badAcctDec := eval.Evaluate(ctx, sid, iam.EvalRequest{
		AccountID:    acct,
		PrincipalARN: "s3.amazonaws.com",
		Action:       "lambda:InvokeFunction",
		Resource:     fn.FunctionArn,
		Context: map[string]string{
			"AWS:SourceArn":     "arn:aws:s3:::allowed-bucket",
			"AWS:SourceAccount": "999999999999",
		},
	})
	if badAcctDec.Allowed {
		t.Fatalf("expected mismatched SourceAccount denied, got %+v", badAcctDec)
	}
}
