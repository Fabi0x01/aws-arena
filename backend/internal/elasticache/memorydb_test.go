package elasticache

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func callMDB(svc *Service, op, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	rr := httptest.NewRecorder()
	parsed := &gateway.ParsedRequest{
		Service:   "memorydb",
		Operation: op,
		Region:    "us-east-1",
		RawBody:   []byte(body),
	}
	caller := &sts.CallerIdentity{SessionID: "sess-mdb", AccountID: "111111111111"}
	if !svc.HandleAWS(rr, req, parsed, caller) {
		rr.Code = http.StatusNotImplemented
	}
	return rr
}

func TestMemoryDBLifecycle(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "mdb.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = store.Close() }()
	fake := dockerctl.NewFakeClient()
	svc := NewService(store, fake, nil, nil)

	// Default open-access ACL seeded automatically.
	aclsResp := callMDB(svc, "DescribeACLs", `{}`)
	if aclsResp.Code != http.StatusOK || !strings.Contains(aclsResp.Body.String(), "open-access") {
		t.Fatalf("DescribeACLs missing open-access: %d %s", aclsResp.Code, aclsResp.Body.String())
	}

	uResp := callMDB(svc, "CreateUser", `{"UserName":"app-user","AccessString":"on ~* +@all","AuthenticationMode":{"Type":"password","Passwords":["s3cr3t"]}}`)
	if uResp.Code != http.StatusOK || !strings.Contains(uResp.Body.String(), "app-user") || strings.Contains(uResp.Body.String(), "s3cr3t") {
		t.Fatalf("CreateUser failed or leaked password: %d %s", uResp.Code, uResp.Body.String())
	}
	aResp := callMDB(svc, "CreateACL", `{"ACLName":"app-acl","UserNames":["app-user"]}`)
	if aResp.Code != http.StatusOK || !strings.Contains(aResp.Body.String(), "app-acl") {
		t.Fatalf("CreateACL failed: %d %s", aResp.Code, aResp.Body.String())
	}
	u2Resp := callMDB(svc, "CreateUser", `{"UserName":"ro-user","AccessString":"on ~* +@read"}`)
	if u2Resp.Code != http.StatusOK {
		t.Fatalf("CreateUser ro-user failed: %d %s", u2Resp.Code, u2Resp.Body.String())
	}
	sgResp := callMDB(svc, "CreateSubnetGroup", `{"SubnetGroupName":"mdb-sg","Description":"test"}`)
	if sgResp.Code != http.StatusOK {
		t.Fatalf("CreateSubnetGroup failed: %d %s", sgResp.Code, sgResp.Body.String())
	}

	clResp := callMDB(svc, "CreateCluster", `{"ClusterName":"my-mdb","NodeType":"db.t4g.small","ACLName":"app-acl","NumShards":2}`)
	if clResp.Code != http.StatusOK || !strings.Contains(clResp.Body.String(), "memorydb.us-east-1.amazonaws.com") || !strings.Contains(clResp.Body.String(), `"Shards"`) {
		t.Fatalf("CreateCluster failed: %d %s", clResp.Code, clResp.Body.String())
	}
	if len(fake.Containers) != 2 {
		t.Fatalf("expected 2 valkey containers for 2-shard MemoryDB, got %d", len(fake.Containers))
	}
	for _, c := range fake.Containers {
		joined := strings.Join(c.Cmd, " ")
		if !strings.Contains(joined, "--appendonly yes") || !strings.Contains(joined, "--cluster-enabled yes") {
			t.Fatalf("expected Valkey appendonly + cluster-enabled flags, got %v", c.Cmd)
		}
	}
	uaResp := callMDB(svc, "UpdateACL", `{"ACLName":"app-acl","UserNamesToAdd":["ro-user"]}`)
	if uaResp.Code != http.StatusOK || !strings.Contains(uaResp.Body.String(), "ro-user") {
		t.Fatalf("UpdateACL failed: %d %s", uaResp.Code, uaResp.Body.String())
	}

	upResp := callMDB(svc, "UpdateCluster", `{"ClusterName":"my-mdb","Description":"updated"}`)
	if upResp.Code != http.StatusOK || !strings.Contains(upResp.Body.String(), "updated") {
		t.Fatalf("UpdateCluster failed: %d %s", upResp.Code, upResp.Body.String())
	}

	snResp := callMDB(svc, "CreateSnapshot", `{"ClusterName":"my-mdb","SnapshotName":"mdb-snap-1"}`)
	if snResp.Code != http.StatusOK || !strings.Contains(snResp.Body.String(), "mdb-snap-1") {
		t.Fatalf("CreateSnapshot failed: %d %s", snResp.Code, snResp.Body.String())
	}

	tagResp := callMDB(svc, "TagResource", `{"ResourceArn":"arn:aws:memorydb:us-east-1:111111111111:cluster/my-mdb","Tags":[{"Key":"tier","Value":"hot"}]}`)
	if tagResp.Code != http.StatusOK || !strings.Contains(tagResp.Body.String(), "hot") {
		t.Fatalf("TagResource failed: %d %s", tagResp.Code, tagResp.Body.String())
	}
	ltResp := callMDB(svc, "ListTags", `{"ResourceArn":"arn:aws:memorydb:us-east-1:111111111111:cluster/my-mdb"}`)
	if !strings.Contains(ltResp.Body.String(), "hot") {
		t.Fatalf("ListTags missing tag: %s", ltResp.Body.String())
	}

	if err := svc.StopSession(context.Background(), "sess-mdb"); err != nil {
		t.Fatalf("StopSession failed: %v", err)
	}
	delResp := callMDB(svc, "DeleteCluster", `{"ClusterName":"my-mdb"}`)
	if delResp.Code != http.StatusOK {
		t.Fatalf("DeleteCluster failed: %d %s", delResp.Code, delResp.Body.String())
	}
}
