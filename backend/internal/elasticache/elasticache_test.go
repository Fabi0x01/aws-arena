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
	svc := NewService(st, dockerctl.NewFakeClient(), ec2Store, nil)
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

	code, descXML := call("DescribeReplicationGroups", url.Values{})
	if code != 200 || !strings.Contains(descXML, "<ReplicationGroupsList>") || !strings.Contains(descXML, "<PrimaryEndpoint>") {
		t.Fatalf("DescribeReplicationGroups XML incompatible with bff/m10.go: %s", descXML)
	}

	code, foXML := call("TestFailover", url.Values{"ReplicationGroupId": {"rg1"}})
	if code != 200 || !strings.Contains(foXML, "<ClusterId>rg1-002</ClusterId><ClusterId>rg1-001</ClusterId>") {
		t.Fatalf("expected failover to swap members, got %s", foXML)
	}

	if len(svc.ActiveSGMembers(ctx, "s1", "111111111111")["sg-ec"]) != 1 {
		t.Fatalf("expected 1 SG member in sg-ec")
	}
	if len(svc.DNSRecordsForVPC(ctx, "s1", "111111111111", "vpc-1")) < 3 {
		t.Fatalf("expected >=3 DNS records")
	}
}
