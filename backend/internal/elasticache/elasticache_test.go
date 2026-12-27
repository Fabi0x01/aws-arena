package elasticache

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestElastiCacheClusterRepGroupAndFailover(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "ec.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	ec2Store := ec2cp.NewStore(st)
	_ = ec2Store.Put(ctx, "s1", "111111111111", "us-east-1", "subnet", "sub-1", ec2cp.Subnet{
		ID: "sub-1", VpcID: "vpc-1", AccountID: "111111111111", Region: "us-east-1",
		CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1",
	})
	fake := dockerctl.NewFakeClient()
	var execCmds [][]string
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		execCmds = append(execCmds, cmd)
		return "", "", 0, nil
	}
	svc := NewService(st, fake, ec2Store, nil)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	call := func(op string, params url.Values) (int, string) {
		params.Set("Action", op)
		body := params.Encode()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		rr := httptest.NewRecorder()
		svc.HandleAWS(rr, req, &gateway.ParsedRequest{Service: "elasticache", Operation: op, Region: "us-east-1", RawBody: []byte(body)}, caller)
		return rr.Code, rr.Body.String()
	}

	call("CreateCacheSubnetGroup", url.Values{"CacheSubnetGroupName": {"ec-subs"}, "SubnetIds.member.1": {"sub-1"}})
	code, ccXML := call("CreateCacheCluster", url.Values{
		"CacheClusterId":            {"mem1"},
		"Engine":                    {"memcached"},
		"CacheSubnetGroupName":      {"ec-subs"},
		"SecurityGroupIds.member.1": {"sg-ec"},
	})
	if code != 200 || !strings.Contains(ccXML, "<Port>11211</Port>") {
		t.Fatalf("CreateCacheCluster memcached failed: %d %s", code, ccXML)
	}

	code, rgXML := call("CreateReplicationGroup", url.Values{
		"ReplicationGroupId":          {"rg1"},
		"ReplicationGroupDescription": {"valkey cluster"},
		"Engine":                      {"valkey"},
		"NumCacheClusters":            {"2"},
		"CacheSubnetGroupName":        {"ec-subs"},
	})
	if code != 200 || !strings.Contains(rgXML, "rg1.111111111111.us-east-1.cache.amazonaws.com") {
		t.Fatalf("CreateReplicationGroup failed: %d %s", code, rgXML)
	}
	var sawReplicaOf bool
	for _, ctr := range fake.Containers {
		if strings.Contains(strings.Join(ctr.Cmd, " "), "--replicaof") {
			sawReplicaOf = true
		}
	}
	if !sawReplicaOf {
		t.Fatalf("expected secondary member to start with --replicaof")
	}

	code, descXML := call("DescribeReplicationGroups", url.Values{})
	if code != 200 || !strings.Contains(descXML, "<ReplicationGroupsList>") || !strings.Contains(descXML, "<PrimaryEndpoint>") {
		t.Fatalf("DescribeReplicationGroups XML incompatible with bff/m10.go: %s", descXML)
	}

	code, foXML := call("TestFailover", url.Values{"ReplicationGroupId": {"rg1"}})
	if code != 200 || !strings.Contains(foXML, "<ClusterId>rg1-002</ClusterId><ClusterId>rg1-001</ClusterId>") {
		t.Fatalf("expected failover to swap members, got %s", foXML)
	}
	var sawNoOne bool
	for _, cmd := range execCmds {
		if strings.Contains(strings.Join(cmd, " "), "REPLICAOF NO ONE") {
			sawNoOne = true
		}
	}
	if !sawNoOne {
		t.Fatalf("expected TestFailover to run REPLICAOF NO ONE, got %v", execCmds)
	}

	call("CreateCacheParameterGroup", url.Values{"CacheParameterGroupName": {"pg-custom"}, "CacheParameterGroupFamily": {"valkey7"}, "Description": {"custom"}})
	call("CreateCacheCluster", url.Values{"CacheClusterId": {"vk-pg"}, "Engine": {"valkey"}, "CacheParameterGroupName": {"pg-custom"}, "CacheSubnetGroupName": {"ec-subs"}})
	mpCode, _ := call("ModifyCacheParameterGroup", url.Values{
		"CacheParameterGroupName":                     {"pg-custom"},
		"ParameterNameValues.member.1.ParameterName":  {"maxmemory-policy"},
		"ParameterNameValues.member.1.ParameterValue": {"allkeys-lru"},
	})
	if mpCode != 200 {
		t.Fatalf("ModifyCacheParameterGroup failed: %d", mpCode)
	}
	var sawConfigSet bool
	for _, cmd := range execCmds {
		if strings.Contains(strings.Join(cmd, " "), "CONFIG SET maxmemory-policy allkeys-lru") {
			sawConfigSet = true
		}
	}
	if !sawConfigSet {
		t.Fatalf("expected ModifyCacheParameterGroup to run CONFIG SET, got %v", execCmds)
	}

	if len(svc.ActiveSGMembers(ctx, "s1", "111111111111")["sg-ec"]) != 1 {
		t.Fatalf("expected 1 SG member in sg-ec")
	}
	if len(svc.DNSRecordsForVPC(ctx, "s1", "111111111111", "vpc-1")) < 3 {
		t.Fatalf("expected >=3 DNS records")
	}
}
