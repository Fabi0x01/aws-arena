package imds

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestIMDSv2TokenEnforcementAndCreds(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "imds.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	stsSvc := sts.NewService(d, iamStore, eval)
	ec2Store := ec2cp.NewStore(d)
	ctx := context.Background()
	sid := "s-imds"

	roleARN, _ := iamStore.CreateRole(ctx, sid, "111111111111", "WebRole", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Service": "ec2.amazonaws.com"},
			Action:    iam.StringOrSlice{"sts:AssumeRole"},
		}},
	})
	profARN, _ := iamStore.CreateInstanceProfile(ctx, sid, "111111111111", "WebProfile")
	_ = iamStore.AddRoleToInstanceProfile(ctx, sid, profARN, roleARN)
	_ = ec2Store.Put(ctx, sid, "111111111111", "us-east-1", "instance", "i-web", ec2cp.Instance{
		ID:                    "i-web",
		AccountID:             "111111111111",
		Region:                "us-east-1",
		AvailabilityZone:      "us-east-1a",
		PrivateIP:             "10.0.1.10",
		IamInstanceProfileARN: profARN,
		HttpTokens:            "required",
		State:                 "running",
	})

	srv := NewServer(ec2Store, iamStore, stsSvc, func() string { return sid })

	// Without token -> 401 Unauthorized.
	reqNoTok := httptest.NewRequest(http.MethodGet, "/latest/meta-data/iam/security-credentials/", nil)
	reqNoTok.RemoteAddr = "10.0.1.10:54321"
	recNoTok := httptest.NewRecorder()
	srv.ServeHTTP(recNoTok, reqNoTok)
	if recNoTok.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without IMDSv2 token, got %d", recNoTok.Code)
	}

	// Obtain IMDSv2 token.
	reqTok := httptest.NewRequest(http.MethodPut, "/latest/api/token", nil)
	reqTok.RemoteAddr = "10.0.1.10:54322"
	reqTok.Header.Set("X-aws-ec2-metadata-token-ttl-seconds", "21600")
	recTok := httptest.NewRecorder()
	srv.ServeHTTP(recTok, reqTok)
	token := strings.TrimSpace(recTok.Body.String())
	if recTok.Code != http.StatusOK || token == "" {
		t.Fatalf("expected 200 token, got %d: %s", recTok.Code, token)
	}

	// Role name listing with token.
	reqRole := httptest.NewRequest(http.MethodGet, "/latest/meta-data/iam/security-credentials/", nil)
	reqRole.RemoteAddr = "10.0.1.10:54323"
	reqRole.Header.Set("X-aws-ec2-metadata-token", token)
	recRole := httptest.NewRecorder()
	srv.ServeHTTP(recRole, reqRole)
	if recRole.Code != http.StatusOK || strings.TrimSpace(recRole.Body.String()) != "WebRole" {
		t.Fatalf("expected WebRole, got %d: %q", recRole.Code, recRole.Body.String())
	}

	// Live temporary STS credentials.
	reqCreds := httptest.NewRequest(http.MethodGet, "/latest/meta-data/iam/security-credentials/WebRole", nil)
	reqCreds.RemoteAddr = "10.0.1.10:54324"
	reqCreds.Header.Set("X-aws-ec2-metadata-token", token)
	recCreds := httptest.NewRecorder()
	srv.ServeHTTP(recCreds, reqCreds)
	if recCreds.Code != http.StatusOK {
		t.Fatalf("expected 200 creds, got %d: %s", recCreds.Code, recCreds.Body.String())
	}
	var payload map[string]string
	if err := json.Unmarshal(recCreds.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal creds: %v", err)
	}
	for _, k := range []string{"AccessKeyId", "SecretAccessKey", "Token", "Expiration"} {
		if payload[k] == "" {
			t.Errorf("expected non-empty %s in IMDS creds: %+v", k, payload)
		}
	}
}
