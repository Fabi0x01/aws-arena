package efsmt

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func setupEFSMT(t *testing.T) (*Service, *ec2cp.Store) {
	t.Helper()
	st, err := db.Open(filepath.Join(t.TempDir(), "efsmt.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ec2Store := ec2cp.NewStore(st)
	ctx := context.Background()
	_ = ec2Store.Put(ctx, "s1", "111111111111", "us-east-1", "subnet", "subnet-a", ec2cp.Subnet{
		ID: "subnet-a", VpcID: "vpc-1", AccountID: "111111111111", Region: "us-east-1",
		CidrBlock: "10.0.1.0/24", AvailabilityZone: "us-east-1a", RouterIP: "10.0.1.1", DNSIP: "10.0.1.2",
	})
	_ = ec2Store.Put(ctx, "s1", "111111111111", "us-east-1", "subnet", "subnet-a2", ec2cp.Subnet{
		ID: "subnet-a2", VpcID: "vpc-1", AccountID: "111111111111", Region: "us-east-1",
		CidrBlock: "10.0.2.0/24", AvailabilityZone: "us-east-1a", RouterIP: "10.0.2.1", DNSIP: "10.0.2.2",
	})
	_ = ec2Store.Put(ctx, "s1", "111111111111", "us-east-1", "sg", "sg-def", ec2cp.SecurityGroup{
		ID: "sg-def", VpcID: "vpc-1", AccountID: "111111111111", Region: "us-east-1", Name: "default",
	})
	_ = ec2Store.Put(ctx, "s1", "111111111111", "us-east-1", "sg", "sg-nfs", ec2cp.SecurityGroup{
		ID: "sg-nfs", VpcID: "vpc-1", AccountID: "111111111111", Region: "us-east-1", Name: "nfs-sg",
	})
	_ = ec2Store.Put(ctx, "s1", "222222222222", "us-east-1", "subnet", "subnet-other", ec2cp.Subnet{
		ID: "subnet-other", VpcID: "vpc-2", AccountID: "222222222222", Region: "us-east-1",
		CidrBlock: "10.1.1.0/24", AvailabilityZone: "us-east-1a", RouterIP: "10.1.1.1", DNSIP: "10.1.1.2",
	})
	return NewService(ec2Store), ec2Store
}

func callEFS(svc *Service, caller *sts.CallerIdentity, op, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	p := &gateway.ParsedRequest{
		Service: "elasticfilesystem", Operation: op, Region: "us-east-1", RawBody: []byte(body),
	}
	svc.HandleAWS(rec, req, p, caller)
	return rec
}

func TestEFSMountTargetLifecycleAndGuards(t *testing.T) {
	svc, _ := setupEFSMT(t)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}
	otherCaller := &sts.CallerIdentity{SessionID: "s1", AccountID: "222222222222"}

	// Create fails for missing or cross-account subnet.
	rBad := callEFS(svc, caller, "CreateMountTarget", http.MethodPost, "/2015-02-01/mount-targets", `{"FileSystemId":"fs-abc123","SubnetId":"subnet-other"}`)
	if rBad.Code != http.StatusBadRequest || !strings.Contains(rBad.Body.String(), "SubnetNotFound") {
		t.Fatalf("expected SubnetNotFound for cross-account subnet, got %d %s", rBad.Code, rBad.Body.String())
	}

	// Create succeeds with default SG.
	rCreate := callEFS(svc, caller, "CreateMountTarget", http.MethodPost, "/2015-02-01/mount-targets", `{"FileSystemId":"fs-abc123","SubnetId":"subnet-a"}`)
	if rCreate.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d %s", rCreate.Code, rCreate.Body.String())
	}
	var mt MountTarget
	if err := json.Unmarshal(rCreate.Body.Bytes(), &mt); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !strings.HasPrefix(mt.MountTargetId, "fsmt-") || mt.LifeCycleState != "available" || !strings.HasPrefix(mt.IpAddress, "10.0.1.") {
		t.Fatalf("unexpected mount target: %+v", mt)
	}

	// Duplicate AZ conflict.
	rDup := callEFS(svc, caller, "CreateMountTarget", http.MethodPost, "/2015-02-01/mount-targets", `{"FileSystemId":"fs-abc123","SubnetId":"subnet-a2"}`)
	if rDup.Code != http.StatusConflict {
		t.Fatalf("expected 409 MountTargetConflict, got %d %s", rDup.Code, rDup.Body.String())
	}

	// IP collision on different FS in same subnet.
	rIP := callEFS(svc, caller, "CreateMountTarget", http.MethodPost, "/2015-02-01/mount-targets", `{"FileSystemId":"fs-def456","SubnetId":"subnet-a","IpAddress":"`+mt.IpAddress+`"}`)
	if rIP.Code != http.StatusBadRequest || !strings.Contains(rIP.Body.String(), "IpAddressInUse") {
		t.Fatalf("expected IpAddressInUse, got %d %s", rIP.Code, rIP.Body.String())
	}

	// Cross-account describe returns empty.
	rOther := callEFS(svc, otherCaller, "DescribeMountTargets", http.MethodGet, "/2015-02-01/mount-targets?FileSystemId=fs-abc123", "")
	if rOther.Code != http.StatusOK || strings.Contains(rOther.Body.String(), mt.MountTargetId) {
		t.Fatalf("expected cross-account isolation, got %d %s", rOther.Code, rOther.Body.String())
	}

	// Modify and describe security groups.
	rMod := callEFS(svc, caller, "ModifyMountTargetSecurityGroups", http.MethodPut, "/2015-02-01/mount-targets/"+mt.MountTargetId+"/security-groups", `{"SecurityGroups":["sg-nfs"]}`)
	if rMod.Code != http.StatusNoContent {
		t.Fatalf("expected 204 modify SG, got %d %s", rMod.Code, rMod.Body.String())
	}
	rSGs := callEFS(svc, caller, "DescribeMountTargetSecurityGroups", http.MethodGet, "/2015-02-01/mount-targets/"+mt.MountTargetId+"/security-groups", "")
	if rSGs.Code != http.StatusOK || !strings.Contains(rSGs.Body.String(), "sg-nfs") {
		t.Fatalf("expected sg-nfs, got %d %s", rSGs.Code, rSGs.Body.String())
	}

	// DeleteFileSystem blocked while mount target exists.
	rDelFS := callEFS(svc, caller, "DeleteFileSystem", http.MethodDelete, "/2015-02-01/file-systems/fs-abc123", "")
	if rDelFS.Code != http.StatusConflict || !strings.Contains(rDelFS.Body.String(), "FileSystemInUse") {
		t.Fatalf("expected FileSystemInUse, got %d %s", rDelFS.Code, rDelFS.Body.String())
	}

	// TransformEFSResponse injects accurate NumberOfMountTargets.
	rawFS := []byte(`{"FileSystems":[{"FileSystemId":"fs-abc123","NumberOfMountTargets":0},{"FileSystemId":"fs-none","NumberOfMountTargets":0}]}`)
	out := TransformEFSResponse(context.Background(), svc, &gateway.ParsedRequest{Service: "elasticfilesystem", Operation: "DescribeFileSystems", Region: "us-east-1"}, "s1", "111111111111", http.StatusOK, rawFS)
	var doc struct {
		FileSystems []struct {
			ID    string `json:"FileSystemId"`
			Count int    `json:"NumberOfMountTargets"`
		} `json:"FileSystems"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("unmarshal transformed: %v", err)
	}
	if doc.FileSystems[0].Count != 1 || doc.FileSystems[1].Count != 0 {
		t.Fatalf("unexpected counts: %+v", doc.FileSystems)
	}

	// Delete mount target -> DeleteFileSystem now passes through (returns false).
	rDelMT := callEFS(svc, caller, "DeleteMountTarget", http.MethodDelete, "/2015-02-01/mount-targets/"+mt.MountTargetId, "")
	if rDelMT.Code != http.StatusNoContent {
		t.Fatalf("expected 204 delete MT, got %d %s", rDelMT.Code, rDelMT.Body.String())
	}
	req := httptest.NewRequest(http.MethodDelete, "/2015-02-01/file-systems/fs-abc123", nil)
	rec := httptest.NewRecorder()
	handled := svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "elasticfilesystem", Operation: "DeleteFileSystem", Region: "us-east-1"}, caller)
	if handled {
		t.Fatalf("expected DeleteFileSystem to fall through after last MT removed")
	}
}

func TestEFSMountTargetRemediationCases(t *testing.T) {
	svc, ec2Store := setupEFSMT(t)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	// Create on 2019-07-01 version prefix
	rCreate := callEFS(svc, caller, "CreateMountTarget", http.MethodPost, "/2019-07-01/mount-targets", `{"FileSystemId":"fs-2019aa","SubnetId":"subnet-a"}`)
	if rCreate.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d %s", rCreate.Code, rCreate.Body.String())
	}
	var mt MountTarget
	_ = json.Unmarshal(rCreate.Body.Bytes(), &mt)

	// ec2Store.UsedSubnetIPs must include the EFS mount target IP (cross-feature collision fix).
	used := ec2Store.UsedSubnetIPs(context.Background(), "s1", "subnet-a")
	if !used[mt.IpAddress] {
		t.Fatalf("expected ec2Store.UsedSubnetIPs to include EFS MT IP %s, got %v", mt.IpAddress, used)
	}

	// Empty SecurityGroups rejected on ModifyMountTargetSecurityGroups.
	rEmpty := callEFS(svc, caller, "ModifyMountTargetSecurityGroups", http.MethodPut, "/2019-07-01/mount-targets/"+mt.MountTargetId+"/security-groups", `{}`)
	if rEmpty.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty SecurityGroups, got %d %s", rEmpty.Code, rEmpty.Body.String())
	}

	// /2019-07-01/ parity for DescribeSG, ModifySG, DeleteFS, DeleteMT.
	rSG := callEFS(svc, caller, "DescribeMountTargetSecurityGroups", http.MethodGet, "/2019-07-01/mount-targets/"+mt.MountTargetId+"/security-groups", "")
	if rSG.Code != http.StatusOK {
		t.Fatalf("expected 200 on 2019-07-01 DescribeSG, got %d %s", rSG.Code, rSG.Body.String())
	}
	rMod := callEFS(svc, caller, "ModifyMountTargetSecurityGroups", http.MethodPut, "/2019-07-01/mount-targets/"+mt.MountTargetId+"/security-groups", `{"SecurityGroups":["sg-nfs"]}`)
	if rMod.Code != http.StatusNoContent {
		t.Fatalf("expected 204 on 2019-07-01 ModifySG, got %d %s", rMod.Code, rMod.Body.String())
	}
	rInUse := callEFS(svc, caller, "DeleteFileSystem", http.MethodDelete, "/2019-07-01/file-systems/fs-2019aa", "")
	if rInUse.Code != http.StatusConflict {
		t.Fatalf("expected 409 on 2019-07-01 DeleteFS, got %d %s", rInUse.Code, rInUse.Body.String())
	}
	rDel := callEFS(svc, caller, "DeleteMountTarget", http.MethodDelete, "/2019-07-01/mount-targets/"+mt.MountTargetId, "")
	if rDel.Code != http.StatusNoContent {
		t.Fatalf("expected 204 on 2019-07-01 DeleteMT, got %d %s", rDel.Code, rDel.Body.String())
	}

	// Region-aware azIDFromName.
	if got := azIDFromName("us-west-2", "us-west-2b"); got != "usw2-az2" {
		t.Fatalf("azIDFromName(us-west-2, us-west-2b) = %q, want usw2-az2", got)
	}

	// IPv4-mapped IPv6 and reserved IP rejected.
	rMapped := callEFS(svc, caller, "CreateMountTarget", http.MethodPost, "/2015-02-01/mount-targets", `{"FileSystemId":"fs-2019aa","SubnetId":"subnet-a","IpAddress":"::ffff:10.0.1.20"}`)
	if rMapped.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for IPv4-mapped IPv6, got %d", rMapped.Code)
	}
	rResv := callEFS(svc, caller, "CreateMountTarget", http.MethodPost, "/2015-02-01/mount-targets", `{"FileSystemId":"fs-2019aa","SubnetId":"subnet-a","IpAddress":"10.0.1.1"}`)
	if rResv.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for reserved router IP, got %d", rResv.Code)
	}
}

func TestEFSAccessPointsCRUDAndResolve(t *testing.T) {
	svc, _ := setupEFSMT(t)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	cr := callEFS(svc, caller, "CreateAccessPoint", http.MethodPost, "/2015-02-01/access-points",
		`{"FileSystemId":"fs-abc123","PosixUser":{"Uid":1000,"Gid":1000},"RootDirectory":{"Path":"/app"},"Tags":[{"Key":"Name","Value":"app-ap"}]}`)
	if cr.Code != http.StatusOK {
		t.Fatalf("CreateAccessPoint failed: %d %s", cr.Code, cr.Body.String())
	}
	var ap AccessPoint
	_ = json.Unmarshal(cr.Body.Bytes(), &ap)
	if !strings.HasPrefix(ap.AccessPointId, "fsap-") || ap.RootDirectory == nil || ap.RootDirectory.Path != "/app" {
		t.Fatalf("unexpected AP: %+v", ap)
	}
	dr := callEFS(svc, caller, "DescribeAccessPoints", http.MethodGet, "/2015-02-01/access-points?FileSystemId=fs-abc123", "")
	if dr.Code != http.StatusOK || !strings.Contains(dr.Body.String(), ap.AccessPointId) {
		t.Fatalf("DescribeAccessPoints failed: %d %s", dr.Code, dr.Body.String())
	}
	resolved, ok := svc.ResolveAccessPoint(context.Background(), "s1", "111111111111", "us-east-1", ap.AccessPointId)
	if !ok || resolved.Name != "app-ap" {
		t.Fatalf("ResolveAccessPoint failed: ok=%v ap=%+v", ok, resolved)
	}
	del := callEFS(svc, caller, "DeleteAccessPoint", http.MethodDelete, "/2015-02-01/access-points/"+ap.AccessPointId, "")
	if del.Code != http.StatusNoContent {
		t.Fatalf("DeleteAccessPoint failed: %d", del.Code)
	}
	if _, ok := svc.ResolveAccessPoint(context.Background(), "s1", "111111111111", "us-east-1", ap.AccessPointId); ok {
		t.Fatalf("expected AP deleted")
	}
}
