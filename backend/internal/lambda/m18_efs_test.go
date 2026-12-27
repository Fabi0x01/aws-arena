package lambda

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestM18LambdaFileSystemConfigsValidationAndMount(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "lambda_efs.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	sid := "s-lefs"
	acct := "111111111111"
	reg := "us-east-1"
	fsID := "fs-aabb1122"
	fsARN := "arn:aws:elasticfilesystem:" + reg + ":" + acct + ":file-system/" + fsID

	ec2Store := ec2cp.NewStore(st)
	_ = ec2Store.Put(ctx, sid, acct, reg, "efs_mount_target", acct+"|"+reg+"|fsmt-1", map[string]any{
		"OwnerId":       acct,
		"MountTargetId": "fsmt-1",
		"FileSystemId":  fsID,
		"VpcId":         "vpc-1",
		"_region":       reg,
	})

	fake := dockerctl.NewFakeClient()
	pool := NewPool(fake, ec2Store, nil, nil, "aws-arena/lambda-runtime:local")
	store := NewStore(st)
	svc := NewService(store, pool, nil, nil, ec2Store)
	zipB64 := base64.StdEncoding.EncodeToString(makeZip(t, map[string]string{"handler.py": "def handler(e, c): return e"}))
	roleARN := "arn:aws:iam::" + acct + ":role/fn"

	// Invalid LocalMountPath rejected.
	for _, badPath := range []string{"/tmp/data", "/mnt/../etc", "/mnt/a:b", "/mnt/a\\b", "/mnt/"} {
		_, err := svc.CreateFunction(ctx, sid, acct, reg, map[string]any{
			"FunctionName": "bad-" + badPath,
			"Role":         roleARN,
			"Runtime":      "python3.12",
			"Handler":      "handler.handler",
			"Code":         map[string]any{"ZipFile": zipB64},
			"FileSystemConfigs": []any{
				map[string]any{"Arn": fsARN, "LocalMountPath": badPath},
			},
		})
		if err == nil {
			t.Fatalf("expected invalid LocalMountPath %q rejected", badPath)
		}
	}

	// Cross-account / missing mount target rejected.
	if _, err := svc.CreateFunction(ctx, sid, acct, reg, map[string]any{
		"FunctionName": "bad-acct",
		"Role":         roleARN,
		"Runtime":      "python3.12",
		"Handler":      "handler.handler",
		"Code":         map[string]any{"ZipFile": zipB64},
		"FileSystemConfigs": []any{
			map[string]any{"Arn": "arn:aws:elasticfilesystem:" + reg + ":222222222222:file-system/" + fsID, "LocalMountPath": "/mnt/efs"},
		},
	}); err == nil {
		t.Fatalf("expected cross-account EFS ARN rejected")
	}
	if _, err := svc.CreateFunction(ctx, sid, acct, reg, map[string]any{
		"FunctionName": "bad-missing",
		"Role":         roleARN,
		"Runtime":      "python3.12",
		"Handler":      "handler.handler",
		"Code":         map[string]any{"ZipFile": zipB64},
		"FileSystemConfigs": []any{
			map[string]any{"Arn": "arn:aws:elasticfilesystem:" + reg + ":" + acct + ":file-system/fs-deadbeef", "LocalMountPath": "/mnt/efs"},
		},
	}); err == nil {
		t.Fatalf("expected missing EFS mount target rejected")
	}

	// Invalid partition and duplicate LocalMountPath rejected.
	if _, err := svc.CreateFunction(ctx, sid, acct, reg, map[string]any{
		"FunctionName": "bad-partition",
		"Role":         roleARN,
		"Runtime":      "python3.12",
		"Handler":      "handler.handler",
		"Code":         map[string]any{"ZipFile": zipB64},
		"FileSystemConfigs": []any{
			map[string]any{"Arn": "arn:aws-evil:elasticfilesystem:" + reg + ":" + acct + ":file-system/" + fsID, "LocalMountPath": "/mnt/efs"},
		},
	}); err == nil {
		t.Fatalf("expected invalid ARN partition rejected")
	}
	if _, err := svc.CreateFunction(ctx, sid, acct, reg, map[string]any{
		"FunctionName": "bad-dup-mount",
		"Role":         roleARN,
		"Runtime":      "python3.12",
		"Handler":      "handler.handler",
		"Code":         map[string]any{"ZipFile": zipB64},
		"FileSystemConfigs": []any{
			map[string]any{"Arn": fsARN, "LocalMountPath": "/mnt/dup"},
			map[string]any{"Arn": fsARN, "LocalMountPath": "/mnt/dup/"},
		},
	}); err == nil {
		t.Fatalf("expected duplicate LocalMountPath rejected")
	}

	// Valid CreateFunction persists FileSystemConfigs and binds canonical EFS volume in Pool.
	fn, err := svc.CreateFunction(ctx, sid, acct, reg, map[string]any{
		"FunctionName": "ok-efs",
		"Role":         roleARN,
		"Runtime":      "python3.12",
		"Handler":      "handler.handler",
		"Code":         map[string]any{"ZipFile": zipB64},
		"FileSystemConfigs": []any{
			map[string]any{"Arn": fsARN, "LocalMountPath": "/mnt/shared"},
		},
	})
	if err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}
	if len(fn.FileSystemConfigs) != 1 || fn.FileSystemConfigs[0].LocalMountPath != "/mnt/shared" {
		t.Fatalf("unexpected FileSystemConfigs: %+v", fn.FileSystemConfigs)
	}

	_, zipBytes, _ := store.GetFunction(ctx, sid, acct, reg, "ok-efs")
	entry, err := pool.ensure(ctx, sid, *fn, zipBytes)
	if err != nil {
		t.Fatalf("pool.ensure: %v", err)
	}
	wantBind := "aws-arena-efs-" + sid + "-" + fsID + ":/mnt/shared"
	if !slices.Contains(fake.Containers[entry.containerID].Binds, wantBind) {
		t.Fatalf("expected Lambda bind %s, got %v", wantBind, fake.Containers[entry.containerID].Binds)
	}

	// UpdateFunctionConfiguration clears FileSystemConfigs cleanly via HandleAWS.
	body, _ := json.Marshal(map[string]any{"FileSystemConfigs": []any{}})
	req := httptest.NewRequest(http.MethodPut, "/2015-03-31/functions/ok-efs/configuration", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handled := svc.HandleAWS(rec, req, &gateway.ParsedRequest{
		Service:   "lambda",
		Operation: "UpdateFunctionConfiguration",
		Region:    reg,
		RawBody:   body,
	}, &sts.CallerIdentity{SessionID: sid, AccountID: acct})
	if !handled || rec.Code != http.StatusOK {
		t.Fatalf("UpdateFunctionConfiguration failed: handled=%v code=%d body=%s", handled, rec.Code, rec.Body.String())
	}
	updated, _, _ := store.GetFunction(ctx, sid, acct, reg, "ok-efs")
	if len(updated.FileSystemConfigs) != 0 {
		t.Fatalf("expected FileSystemConfigs cleared, got %+v", updated.FileSystemConfigs)
	}
}
