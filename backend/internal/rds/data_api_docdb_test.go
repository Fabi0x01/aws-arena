package rds

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func newTestRDSService(t *testing.T) (*Service, *dockerctl.FakeClient) {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	fake := dockerctl.NewFakeClient()
	return NewService(store, fake, nil, nil, t.TempDir()), fake
}

func callRDS(svc *Service, service, op, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	rr := httptest.NewRecorder()
	parsed := &gateway.ParsedRequest{
		Service:   service,
		Operation: op,
		Region:    "us-east-1",
		RawBody:   []byte(body),
	}
	caller := &sts.CallerIdentity{SessionID: "sess-1", AccountID: "111111111111"}
	if !svc.HandleAWS(rr, req, parsed, caller) {
		rr.Code = http.StatusNotImplemented
	}
	return rr
}

func TestRDSDataAPI(t *testing.T) {
	svc, _ := newTestRDSService(t)
	defer func() { _ = svc.StopSession(context.Background(), "sess-1") }()

	// Create an RDS instance first so resourceArn resolves.
	createResp := callRDS(svc, "rds", "CreateDBInstance", "Action=CreateDBInstance&DBInstanceIdentifier=app-pg&Engine=postgres&MasterUsername=pguser")
	if createResp.Code != http.StatusOK {
		t.Fatalf("CreateDBInstance failed: %d %s", createResp.Code, createResp.Body.String())
	}
	resArn := "arn:aws:rds:us-east-1:111111111111:db:app-pg"

	// Begin transaction
	txResp := callRDS(svc, "rds-data", "BeginTransaction", `{"resourceArn":"`+resArn+`","database":"appdb"}`)
	if txResp.Code != http.StatusOK {
		t.Fatalf("BeginTransaction failed: %d %s", txResp.Code, txResp.Body.String())
	}
	var txBody struct {
		TransactionId string `json:"transactionId"`
	}
	_ = json.Unmarshal(txResp.Body.Bytes(), &txBody)
	if txBody.TransactionId == "" {
		t.Fatalf("expected non-empty transactionId")
	}

	// Create table + insert via ExecuteStatement with parameter binding
	r1 := callRDS(svc, "rds-data", "ExecuteStatement", `{"resourceArn":"`+resArn+`","sql":"CREATE TABLE items (id INT, name TEXT)","transactionId":"`+txBody.TransactionId+`"}`)
	if r1.Code != http.StatusOK {
		t.Fatalf("CREATE TABLE failed: %d %s", r1.Code, r1.Body.String())
	}
	r2 := callRDS(svc, "rds-data", "ExecuteStatement", `{"resourceArn":"`+resArn+`","sql":"INSERT INTO items VALUES (:id, :name)","transactionId":"`+txBody.TransactionId+`","parameters":[{"name":"id","value":{"longValue":42}},{"name":"name","value":{"stringValue":"widget"}}]}`)
	if r2.Code != http.StatusOK {
		t.Fatalf("INSERT failed: %d %s", r2.Code, r2.Body.String())
	}

	// BatchExecuteStatement
	rb := callRDS(svc, "rds-data", "BatchExecuteStatement", `{"resourceArn":"`+resArn+`","sql":"INSERT INTO items VALUES (:id, :name)","transactionId":"`+txBody.TransactionId+`","parameterSets":[[{"name":"id","value":{"longValue":43}},{"name":"name","value":{"stringValue":"gadget"}}]]}`)
	if rb.Code != http.StatusOK {
		t.Fatalf("BatchExecuteStatement failed: %d %s", rb.Code, rb.Body.String())
	}

	// SELECT inside open transaction
	rs := callRDS(svc, "rds-data", "ExecuteStatement", `{"resourceArn":"`+resArn+`","sql":"SELECT id, name FROM items ORDER BY id","transactionId":"`+txBody.TransactionId+`"}`)
	if rs.Code != http.StatusOK || !strings.Contains(rs.Body.String(), "widget") || !strings.Contains(rs.Body.String(), "gadget") {
		t.Fatalf("SELECT inside tx unexpected response: %d %s", rs.Code, rs.Body.String())
	}

	// Commit
	rc := callRDS(svc, "rds-data", "CommitTransaction", `{"transactionId":"`+txBody.TransactionId+`"}`)
	if rc.Code != http.StatusOK || !strings.Contains(rc.Body.String(), "Transaction Committed") {
		t.Fatalf("CommitTransaction unexpected response: %d %s", rc.Code, rc.Body.String())
	}

	// SELECT after commit (without transactionId) sees both committed rows
	rsAfter := callRDS(svc, "rds-data", "ExecuteStatement", `{"resourceArn":"`+resArn+`","sql":"SELECT id, name FROM items ORDER BY id"}`)
	if rsAfter.Code != http.StatusOK || !strings.Contains(rsAfter.Body.String(), "widget") || !strings.Contains(rsAfter.Body.String(), "gadget") {
		t.Fatalf("SELECT after commit unexpected response: %d %s", rsAfter.Code, rsAfter.Body.String())
	}

	// Real RollbackTransaction undoes uncommitted writes
	tx2 := callRDS(svc, "rds-data", "BeginTransaction", `{"resourceArn":"`+resArn+`","database":"appdb"}`)
	var tx2Body struct {
		TransactionId string `json:"transactionId"`
	}
	_ = json.Unmarshal(tx2.Body.Bytes(), &tx2Body)
	if r := callRDS(svc, "rds-data", "ExecuteStatement", `{"resourceArn":"`+resArn+`","sql":"INSERT INTO items VALUES (99, 'rolledback')","transactionId":"`+tx2Body.TransactionId+`"}`); r.Code != http.StatusOK {
		t.Fatalf("tx2 insert failed: %d %s", r.Code, r.Body.String())
	}
	if r := callRDS(svc, "rds-data", "RollbackTransaction", `{"transactionId":"`+tx2Body.TransactionId+`"}`); r.Code != http.StatusOK {
		t.Fatalf("RollbackTransaction failed: %d %s", r.Code, r.Body.String())
	}
	afterRb := callRDS(svc, "rds-data", "ExecuteStatement", `{"resourceArn":"`+resArn+`","sql":"SELECT name FROM items WHERE id = 99"}`)
	if strings.Contains(afterRb.Body.String(), "rolledback") {
		t.Fatalf("expected rolledback row to be absent after RollbackTransaction, got %s", afterRb.Body.String())
	}
}

func TestRDSRestoreSnapshotPipesDump(t *testing.T) {
	svc, fake := newTestRDSService(t)
	var execCmds [][]string
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		execCmds = append(execCmds, cmd)
		return "", "", 0, nil
	}
	dumpPath := filepath.Join(t.TempDir(), "snap.sql")
	if err := os.WriteFile(dumpPath, []byte("CREATE TABLE t (id INT);"), 0o600); err != nil {
		t.Fatal(err)
	}
	inst := &DBInstance{DBInstanceIdentifier: "pg1", Engine: "postgres", MasterUsername: "pguser", DBName: "appdb", ContainerID: "c-1"}
	svc.restoreSnapshotDump(context.Background(), inst, dumpPath)
	if len(execCmds) != 1 || !strings.Contains(strings.Join(execCmds[0], " "), "base64 -d | psql") {
		t.Fatalf("expected base64-piped psql restore command, got %v", execCmds)
	}
}

func TestDocumentDBLifecycle(t *testing.T) {
	svc, fake := newTestRDSService(t)
	ctx := context.Background()

	sgResp := callRDS(svc, "docdb", "CreateDBSubnetGroup", "Action=CreateDBSubnetGroup&DBSubnetGroupName=doc-sg&DBSubnetGroupDescription=test")
	if sgResp.Code != http.StatusOK {
		t.Fatalf("CreateDBSubnetGroup failed: %d %s", sgResp.Code, sgResp.Body.String())
	}
	clResp := callRDS(svc, "docdb", "CreateDBCluster", "Action=CreateDBCluster&DBClusterIdentifier=my-docdb&MasterUsername=admin&MasterUserPassword=secretpw&VpcSecurityGroupIds.member.1=sg-doc1")
	if clResp.Code != http.StatusOK || !strings.Contains(clResp.Body.String(), "my-docdb") {
		t.Fatalf("CreateDBCluster failed: %d %s", clResp.Code, clResp.Body.String())
	}
	if len(fake.Containers) != 1 {
		t.Fatalf("expected 1 docker container for DocumentDB, got %d", len(fake.Containers))
	}

	instResp := callRDS(svc, "docdb", "CreateDBInstance", "Action=CreateDBInstance&DBInstanceIdentifier=doc-node-1&DBClusterIdentifier=my-docdb&DBInstanceClass=db.r6g.large")
	if instResp.Code != http.StatusOK || !strings.Contains(instResp.Body.String(), "doc-node-1") {
		t.Fatalf("CreateDBInstance failed: %d %s", instResp.Code, instResp.Body.String())
	}
	inst2Resp := callRDS(svc, "docdb", "CreateDBInstance", "Action=CreateDBInstance&DBInstanceIdentifier=doc-node-2&DBClusterIdentifier=my-docdb&DBInstanceClass=db.r6g.large")
	if inst2Resp.Code != http.StatusOK {
		t.Fatalf("CreateDBInstance #2 failed: %d %s", inst2Resp.Code, inst2Resp.Body.String())
	}
	foResp := callRDS(svc, "docdb", "FailoverDBCluster", "Action=FailoverDBCluster&DBClusterIdentifier=my-docdb&TargetDBInstanceIdentifier=doc-node-2")
	if foResp.Code != http.StatusOK || !strings.Contains(foResp.Body.String(), "<DBInstanceIdentifier>doc-node-2</DBInstanceIdentifier><IsClusterWriter>true</IsClusterWriter>") {
		t.Fatalf("FailoverDBCluster failed: %d %s", foResp.Code, foResp.Body.String())
	}
	snapResp := callRDS(svc, "docdb", "CreateDBClusterSnapshot", "Action=CreateDBClusterSnapshot&DBClusterSnapshotIdentifier=snap-1&DBClusterIdentifier=my-docdb")
	if snapResp.Code != http.StatusOK || !strings.Contains(snapResp.Body.String(), "snap-1") {
		t.Fatalf("CreateDBClusterSnapshot failed: %d %s", snapResp.Code, snapResp.Body.String())
	}
	restResp := callRDS(svc, "docdb", "RestoreDBClusterFromSnapshot", "Action=RestoreDBClusterFromSnapshot&DBClusterIdentifier=my-docdb-restored&SnapshotIdentifier=snap-1")
	if restResp.Code != http.StatusOK || !strings.Contains(restResp.Body.String(), "my-docdb-restored") {
		t.Fatalf("RestoreDBClusterFromSnapshot failed: %d %s", restResp.Code, restResp.Body.String())
	}
	descResp := callRDS(svc, "docdb", "DescribeDBClusters", "Action=DescribeDBClusters")
	if descResp.Code != http.StatusOK || !strings.Contains(descResp.Body.String(), "docdb.amazonaws.com") {
		t.Fatalf("DescribeDBClusters failed: %d %s", descResp.Code, descResp.Body.String())
	}
	tagResp := callRDS(svc, "docdb", "AddTagsToResource", "Action=AddTagsToResource&ResourceName=arn:aws:rds:us-east-1:111111111111:cluster:my-docdb&Tags.member.1.Key=env&Tags.member.1.Value=lab")
	if tagResp.Code != http.StatusOK {
		t.Fatalf("AddTagsToResource failed: %d", tagResp.Code)
	}
	listTagResp := callRDS(svc, "docdb", "ListTagsForResource", "Action=ListTagsForResource&ResourceName=arn:aws:rds:us-east-1:111111111111:cluster:my-docdb")
	if !strings.Contains(listTagResp.Body.String(), "lab") {
		t.Fatalf("ListTagsForResource missing tag: %s", listTagResp.Body.String())
	}

	if err := svc.StopSession(ctx, "sess-1"); err != nil {
		t.Fatalf("StopSession failed: %v", err)
	}
	delResp := callRDS(svc, "docdb", "DeleteDBCluster", "Action=DeleteDBCluster&DBClusterIdentifier=my-docdb")
	if delResp.Code != http.StatusOK {
		t.Fatalf("DeleteDBCluster failed: %d %s", delResp.Code, delResp.Body.String())
	}
}

func TestDocumentDBSignedAsRDSRoutesToDocDB(t *testing.T) {
	svc, fake := newTestRDSService(t)
	defer func() { _ = svc.StopSession(context.Background(), "sess-1") }()

	// AWS CLI / SDK signs docdb requests as service "rds" with Engine=docdb.
	clResp := callRDS(svc, "rds", "CreateDBCluster", "Action=CreateDBCluster&DBClusterIdentifier=cli-docdb&Engine=docdb&MasterUsername=admin&MasterUserPassword=secretpw")
	if clResp.Code != http.StatusOK || !strings.Contains(clResp.Body.String(), "cli-docdb") {
		t.Fatalf("CreateDBCluster(Engine=docdb, service=rds) failed: %d %s", clResp.Code, clResp.Body.String())
	}
	if len(fake.Containers) != 1 {
		t.Fatalf("expected 1 DocumentDB container when signed as rds, got %d", len(fake.Containers))
	}
}
