package rds

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestRDSLifecycleAuroraProxyAndIAMAuth(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "rds.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	ec2Store := ec2cp.NewStore(st)
	_ = ec2Store.Put(ctx, "s1", "111111111111", "us-east-1", "subnet", "sub-1", ec2cp.Subnet{
		ID: "sub-1", VpcID: "vpc-1", AccountID: "111111111111", Region: "us-east-1",
		CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1", AvailabilityZone: "us-east-1a",
	})
	fakeDocker := dockerctl.NewFakeClient()
	svc := NewService(st, fakeDocker, ec2Store, nil, t.TempDir())
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	call := func(op string, params url.Values) (int, string) {
		params.Set("Action", op)
		body := params.Encode()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		rr := httptest.NewRecorder()
		svc.HandleAWS(rr, req, &gateway.ParsedRequest{
			Service: "rds", Operation: op, Region: "us-east-1", RawBody: []byte(body),
		}, caller)
		return rr.Code, rr.Body.String()
	}

	// Subnet Group
	call("CreateDBSubnetGroup", url.Values{
		"DBSubnetGroupName":        {"db-subs"},
		"DBSubnetGroupDescription": {"private"},
		"SubnetIds.member.1":       {"sub-1"},
	})

	// Aurora Cluster + 2 members
	code, clXML := call("CreateDBCluster", url.Values{
		"DBClusterIdentifier": {"aur1"},
		"Engine":              {"aurora-postgresql"},
		"DBSubnetGroupName":   {"db-subs"},
	})
	if code != 200 || !strings.Contains(clXML, "aur1.cluster-111111111111.us-east-1.rds.amazonaws.com") {
		t.Fatalf("CreateDBCluster failed: %d %s", code, clXML)
	}

	// Writer & Reader Instances (real fake containers in VPC subnet)
	code, instXML := call("CreateDBInstance", url.Values{
		"DBInstanceIdentifier":          {"db-w"},
		"DBClusterIdentifier":           {"aur1"},
		"Engine":                        {"aurora-postgresql"},
		"MasterUsername":                {"admin"},
		"MasterUserPassword":            {"secret123"},
		"DBSubnetGroupName":             {"db-subs"},
		"VpcSecurityGroupIds.member.1":  {"sg-db"},
		"StorageEncrypted":              {"true"},
		"BackupRetentionPeriod":         {"7"},
	})
	if code != 200 || !strings.Contains(instXML, "<Port>5432</Port>") {
		t.Fatalf("CreateDBInstance failed: %d %s", code, instXML)
	}
	call("CreateDBInstance", url.Values{
		"DBInstanceIdentifier": {"db-r"},
		"DBClusterIdentifier":  {"aur1"},
		"Engine":               {"aurora-postgresql"},
		"DBSubnetGroupName":    {"db-subs"},
	})

	// SG Members & DNS
	sgs := svc.ActiveSGMembers(ctx, "s1", "111111111111")
	if len(sgs["sg-db"]) != 1 {
		t.Fatalf("expected 1 SG member in sg-db, got %v", sgs)
	}
	dns := svc.DNSRecordsForVPC(ctx, "s1", "111111111111", "vpc-1")
	if len(dns) < 4 {
		t.Fatalf("expected >=4 DNS records (2 instances + cluster writer/reader), got %+v", dns)
	}

	// Failover swaps writer
	code, foXML := call("FailoverDBCluster", url.Values{"DBClusterIdentifier": {"aur1"}})
	if code != 200 || !strings.Contains(foXML, "<DBInstanceIdentifier>db-r</DBInstanceIdentifier><IsClusterWriter>true</IsClusterWriter>") {
		t.Fatalf("expected db-r promoted as writer, got %s", foXML)
	}

	// Proxy
	call("CreateDBProxy", url.Values{"DBProxyName": {"px1"}, "EngineFamily": {"POSTGRESQL"}, "VpcSubnetIds.member.1": {"sub-1"}})
	code, prXML := call("RegisterDBProxyTargets", url.Values{"DBProxyName": {"px1"}, "DBInstanceIdentifiers.member.1": {"db-w"}})
	if code != 200 || !strings.Contains(prXML, "px1.proxy-111111111111.us-east-1.rds.amazonaws.com") {
		t.Fatalf("RegisterDBProxyTargets failed: %d %s", code, prXML)
	}

	// Snapshot & Restore
	code, snapXML := call("CreateDBSnapshot", url.Values{"DBInstanceIdentifier": {"db-w"}, "DBSnapshotIdentifier": {"snap-1"}})
	if code != 200 || !strings.Contains(snapXML, "<Status>available</Status>") {
		t.Fatalf("CreateDBSnapshot failed: %d %s", code, snapXML)
	}
	code, _ = call("RestoreDBInstanceFromDBSnapshot", url.Values{"DBInstanceIdentifier": {"db-restored"}, "DBSnapshotIdentifier": {"snap-1"}})
	if code != 200 {
		t.Fatalf("RestoreDBInstanceFromDBSnapshot failed: %d", code)
	}

	// Read Replica + Promote
	code, repXML := call("CreateDBInstanceReadReplica", url.Values{"DBInstanceIdentifier": {"db-rr"}, "SourceDBInstanceIdentifier": {"db-w"}})
	if code != 200 || !strings.Contains(repXML, "<ReadReplicaSourceDBInstanceIdentifier>db-w</ReadReplicaSourceDBInstanceIdentifier>") {
		t.Fatalf("CreateDBInstanceReadReplica failed: %d %s", code, repXML)
	}
	call("PromoteReadReplica", url.Values{"DBInstanceIdentifier": {"db-rr"}})

	// Stop / Start / Delete
	code, stopXML := call("StopDBInstance", url.Values{"DBInstanceIdentifier": {"db-rr"}})
	if code != 200 || !strings.Contains(stopXML, "<DBInstanceStatus>stopped</DBInstanceStatus>") {
		t.Fatalf("StopDBInstance failed: %d %s", code, stopXML)
	}
	code, _ = call("StartDBInstance", url.Values{"DBInstanceIdentifier": {"db-rr"}})
	if code != 200 {
		t.Fatalf("StartDBInstance failed: %d", code)
	}
	code, _ = call("DeleteDBInstance", url.Values{"DBInstanceIdentifier": {"db-rr"}, "SkipFinalSnapshot": {"true"}})
	if code != 200 {
		t.Fatalf("DeleteDBInstance failed: %d", code)
	}

	// IAM DB Auth Token validation
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	tok := "db-w.111111111111.us-east-1.rds.amazonaws.com:5432/?Action=connect&DBUser=admin&X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=AKIA/20261221/us-east-1/rds-db/aws4_request&X-Amz-Date=20261221T095500Z&X-Amz-Expires=900&X-Amz-Signature=deadbeef"
	if !ValidateIAMAuthToken(tok, "db-w.111111111111.us-east-1.rds.amazonaws.com", "admin", now) {
		t.Fatalf("expected valid IAM auth token")
	}
	if ValidateIAMAuthToken(tok, "db-w.111111111111.us-east-1.rds.amazonaws.com", "admin", now.Add(20*time.Minute)) {
		t.Fatalf("expected expired IAM auth token rejected")
	}

	// DBProxy lifecycle: create -> register instance & cluster -> describe -> delete
	var proxyXML, regXML, proxyClXML, regClXML, descTgt string
	code, proxyXML = call("CreateDBProxy", url.Values{"DBProxyName": {"app-proxy"}, "EngineFamily": {"POSTGRESQL"}, "RoleArn": {"arn:aws:iam::111111111111:role/rds-proxy"}})
	if code != 200 || !strings.Contains(proxyXML, "<DBProxyName>app-proxy</DBProxyName>") {
		t.Fatalf("CreateDBProxy failed: %d %s", code, proxyXML)
	}
	code, regXML = call("RegisterDBProxyTargets", url.Values{"DBProxyName": {"app-proxy"}, "DBInstanceIdentifiers.member.1": {"db-w"}})
	if code != 200 || !strings.Contains(regXML, "<Type>RDS_INSTANCE</Type>") {
		t.Fatalf("RegisterDBProxyTargets (instance) failed: %d %s", code, regXML)
	}
	code, proxyClXML = call("CreateDBCluster", url.Values{"DBClusterIdentifier": {"cl-1"}, "Engine": {"aurora-postgresql"}, "MasterUsername": {"admin"}})
	if code != 200 {
		t.Fatalf("CreateDBCluster failed: %d %s", code, proxyClXML)
	}
	code, regClXML = call("RegisterDBProxyTargets", url.Values{"DBProxyName": {"app-proxy"}, "DBClusterIdentifiers.member.1": {"cl-1"}})
	if code != 200 || !strings.Contains(regClXML, "<Type>TRACKED_CLUSTER</Type>") {
		t.Fatalf("RegisterDBProxyTargets (cluster) failed: %d %s", code, regClXML)
	}
	code, descTgt = call("DescribeDBProxyTargets", url.Values{"DBProxyName": {"app-proxy"}})
	if code != 200 || !strings.Contains(descTgt, "db-w") {
		t.Fatalf("DescribeDBProxyTargets failed: %d %s", code, descTgt)
	}
	code, _ = call("DeleteDBProxy", url.Values{"DBProxyName": {"app-proxy"}})
	if code != 200 {
		t.Fatalf("DeleteDBProxy failed: %d", code)
	}
}
