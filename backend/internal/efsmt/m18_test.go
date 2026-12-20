package efsmt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestM18EFSDockerVolumeLifecycleAndIsolation(t *testing.T) {
	svc, _ := setupEFSMT(t)
	fake := dockerctl.NewFakeClient()
	svc.SetDocker(fake)

	ctx := context.Background()
	sid := "s1"
	acct := "111111111111"
	otherAcct := "222222222222"
	reg := "us-east-1"
	fsID := "fs-1234abcd"
	volName := EFSVolumeName(sid, fsID)

	// CreateFileSystem response transform creates session-labeled EFS Docker volume.
	TransformEFSResponse(ctx, svc, &gateway.ParsedRequest{
		Service:   "elasticfilesystem",
		Operation: "CreateFileSystem",
		Region:    reg,
	}, sid, acct, http.StatusCreated, []byte(`{"FileSystemId":"`+fsID+`"}`))

	labels, ok := fake.Volumes[volName]
	if !ok {
		t.Fatalf("expected volume %s created on CreateFileSystem", volName)
	}
	if labels["aws-arena.session"] != sid || labels["aws-arena.role"] != "efs" || labels["aws-arena.efs"] != fsID {
		t.Fatalf("unexpected volume labels: %+v", labels)
	}

	// Create mount target for acct/reg.
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct}
	rMT := callEFS(svc, caller, "CreateMountTarget", http.MethodPost, "/2015-02-01/mount-targets", `{"FileSystemId":"`+fsID+`","SubnetId":"subnet-a"}`)
	if rMT.Code != http.StatusOK {
		t.Fatalf("CreateMountTarget failed: %d %s", rMT.Code, rMT.Body.String())
	}

	// DeleteFileSystem rejected while mount target exists in (sid, acct, reg).
	rDelBlocked := callEFS(svc, caller, "DeleteFileSystem", http.MethodDelete, "/2015-02-01/file-systems/"+fsID, "")
	if rDelBlocked.Code != http.StatusConflict {
		t.Fatalf("expected 409 FileSystemInUse, got %d %s", rDelBlocked.Code, rDelBlocked.Body.String())
	}

	// Cross-account / cross-region DeleteFileSystem does not see acct's mount target and must NOT remove volume if still present in acct.
	TransformEFSResponse(ctx, svc, &gateway.ParsedRequest{
		Service:      "elasticfilesystem",
		Operation:    "DeleteFileSystem",
		Region:       "us-west-2",
		ResourceARNs: []string{"arn:aws:elasticfilesystem:us-west-2:" + otherAcct + ":file-system/" + fsID},
	}, sid, otherAcct, http.StatusNotFound, nil)
	if _, still := fake.Volumes[volName]; !still {
		t.Fatalf("expected volume %s kept on failed cross-account/region delete", volName)
	}

	// DescribeMountTargets in wrong region returns empty.
	reqReg := httptest.NewRequest(http.MethodGet, "/2015-02-01/mount-targets?FileSystemId="+fsID, nil)
	recReg := httptest.NewRecorder()
	svc.HandleAWS(recReg, reqReg, &gateway.ParsedRequest{Service: "elasticfilesystem", Operation: "DescribeMountTargets", Region: "us-west-2"}, caller)
	if recReg.Code != http.StatusOK || recReg.Body.String() != "{\"MountTargets\":[]}\n" {
		t.Fatalf("expected empty mount targets in us-west-2, got %d %q", recReg.Code, recReg.Body.String())
	}

	// Remove mount target, then DeleteFileSystem response transform removes Docker volume.
	var mt MountTarget
	rDesc := callEFS(svc, caller, "DescribeMountTargets", http.MethodGet, "/2015-02-01/mount-targets?FileSystemId="+fsID, "")
	if rDesc.Code != http.StatusOK {
		t.Fatalf("DescribeMountTargets failed: %d", rDesc.Code)
	}
	mtIDStart := len(`{"MountTargets":[{"OwnerId":"111111111111","MountTargetId":"`)
	_ = mtIDStart
	_ = mt
	// Delete via HandleAWS after extracting id cleanly.
	rDel := callEFS(svc, caller, "DeleteMountTarget", http.MethodDelete, "/2015-02-01/mount-targets/"+extractMTID(rMT.Body.String()), "")
	if rDel.Code != http.StatusNoContent {
		t.Fatalf("DeleteMountTarget failed: %d %s", rDel.Code, rDel.Body.String())
	}
	TransformEFSResponse(ctx, svc, &gateway.ParsedRequest{
		Service:      "elasticfilesystem",
		Operation:    "DeleteFileSystem",
		Region:       reg,
		ResourceARNs: []string{"arn:aws:elasticfilesystem:" + reg + ":" + acct + ":file-system/" + fsID},
	}, sid, acct, http.StatusNoContent, nil)
	if _, exists := fake.Volumes[volName]; exists {
		t.Fatalf("expected volume %s removed after DeleteFileSystem", volName)
	}
}

func extractMTID(body string) string {
	const key = `"MountTargetId":"`
	i := len(key)
	for idx := 0; idx+i < len(body); idx++ {
		if body[idx:idx+i] == key {
			rest := body[idx+i:]
			for j := 0; j < len(rest); j++ {
				if rest[j] == '"' {
					return rest[:j]
				}
			}
		}
	}
	return ""
}
