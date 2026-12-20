package resgroups

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func seedResGroupsFixture(t *testing.T, st *db.Store, sid, acct, reg string) {
	t.Helper()
	ctx := context.Background()
	now := "2026-12-10T00:00:00Z"

	vpcJSON, _ := json.Marshal(map[string]any{
		"VpcId":     "vpc-rg1",
		"CidrBlock": "10.0.0.0/16",
		"Tags":      map[string]string{"env": "prod", "team": "core"},
	})
	_, err := st.WriteDB().ExecContext(ctx,
		`INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'vpc', 'vpc-rg1', ?, ?)`,
		sid, acct, reg, string(vpcJSON), now)
	if err != nil {
		t.Fatalf("seed vpc: %v", err)
	}

	roleJSON, _ := json.Marshal(map[string]any{
		"AccountID": acct,
		"ARN":       "arn:aws:iam::" + acct + ":role/AppRole",
		"Kind":      "role",
		"Name":      "AppRole",
		"Tags":      []map[string]string{{"Key": "env", "Value": "prod"}},
	})
	_, err = st.WriteDB().ExecContext(ctx,
		`INSERT INTO iam_principals (session_id, account_id, arn, kind, name, data_json, created_at) VALUES (?, ?, ?, 'role', 'AppRole', ?, ?)`,
		sid, acct, "arn:aws:iam::"+acct+":role/AppRole", string(roleJSON), now)
	if err != nil {
		t.Fatalf("seed iam role: %v", err)
	}

	lamARN := "arn:aws:lambda:" + reg + ":" + acct + ":function:rg-fn"
	lamJSON, _ := json.Marshal(map[string]any{"FunctionName": "rg-fn", "FunctionArn": lamARN})
	_, err = st.WriteDB().ExecContext(ctx,
		`INSERT INTO lambda_functions (session_id, account_id, region, name, data_json, updated_at) VALUES (?, ?, ?, 'rg-fn', ?, ?)`,
		sid, acct, reg, string(lamJSON), now)
	if err != nil {
		t.Fatalf("seed lambda: %v", err)
	}
	_, _ = st.WriteDB().ExecContext(ctx,
		`INSERT INTO lambda_tags (session_id, resource_arn, key, value) VALUES (?, ?, 'env', 'staging')`,
		sid, lamARN)

	ecsARN := "arn:aws:ecs:" + reg + ":" + acct + ":cluster/rg-cluster"
	ecsJSON, _ := json.Marshal(map[string]any{
		"ClusterName": "rg-cluster",
		"ClusterArn":  ecsARN,
		"Tags":        []map[string]string{{"Key": "env", "Value": "prod"}},
	})
	_, err = st.WriteDB().ExecContext(ctx,
		`INSERT INTO ecs_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'cluster', 'rg-cluster', ?, ?)`,
		sid, acct, reg, string(ecsJSON), now)
	if err != nil {
		t.Fatalf("seed ecs cluster: %v", err)
	}
}

func callTagging(t *testing.T, svc *Service, op string, payload map[string]any, caller *sts.CallerIdentity) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	req.Header.Set("X-Amz-Target", "ResourceGroupsTaggingAPI_20170126."+op)
	rec := httptest.NewRecorder()
	svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "tagging", Operation: op, RawBody: raw, Region: "us-east-1"}, caller)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func callRG(t *testing.T, svc *Service, method, path string, payload map[string]any, caller *sts.CallerIdentity) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(payload)
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "resource-groups", Operation: path, RawBody: raw, Region: "us-east-1"}, caller)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestTaggingCrossStoreGetAndMutate(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "rg.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sid, acct, reg := "s-rg", "111111111111", "us-east-1"
	seedResGroupsFixture(t, st, sid, acct, reg)
	iamStore := iam.NewStore(st)
	eval := iam.NewEvaluator(iamStore)
	svc := NewService(st, eval)
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct, PrincipalARN: "arn:aws:iam::" + acct + ":role/ArenaAdmin", IsRoot: true}

	// Tag an S3 emulator ARN (overlay) + write-through tag on VPC & Lambda
	s3ARN := "arn:aws:s3:::arena-demo-bucket"
	vpcARN := "arn:aws:ec2:" + reg + ":" + acct + ":vpc/vpc-rg1"
	lamARN := "arn:aws:lambda:" + reg + ":" + acct + ":function:rg-fn"
	code, _ := callTagging(t, svc, "TagResources", map[string]any{
		"ResourceARNList": []string{s3ARN, vpcARN, lamARN},
		"Tags":            map[string]string{"owner": "platform", "env": "prod"},
	}, caller)
	if code != 200 {
		t.Fatalf("TagResources failed: %d", code)
	}

	// Verify write-through to ec2_resources
	var vpcRaw string
	_ = st.ReadDB().QueryRowContext(context.Background(), `SELECT data_json FROM ec2_resources WHERE session_id=? AND kind='vpc' AND id='vpc-rg1'`, sid).Scan(&vpcRaw)
	if vpcRaw == "" || !bytes.Contains([]byte(vpcRaw), []byte("platform")) {
		t.Fatalf("expected write-through owner=platform on ec2_resources, got %s", vpcRaw)
	}
	// Verify write-through to lambda_tags
	var lamVal string
	_ = st.ReadDB().QueryRowContext(context.Background(), `SELECT value FROM lambda_tags WHERE session_id=? AND resource_arn=? AND key='env'`, sid, lamARN).Scan(&lamVal)
	if lamVal != "prod" {
		t.Fatalf("expected lambda_tags env=prod, got %q", lamVal)
	}
	// Verify overlay for S3
	var s3Val string
	_ = st.ReadDB().QueryRowContext(context.Background(), `SELECT value FROM resource_tags_overlay WHERE session_id=? AND resource_arn=? AND key='owner'`, sid, s3ARN).Scan(&s3Val)
	if s3Val != "platform" {
		t.Fatalf("expected S3 overlay owner=platform, got %q", s3Val)
	}

	// GetResources filtered by TagFilters env=prod -> returns all 5 (vpc, iam role, lambda, ecs cluster, s3)
	code, resp := callTagging(t, svc, "GetResources", map[string]any{
		"TagFilters": []map[string]any{{"Key": "env", "Values": []string{"prod"}}},
	}, caller)
	if code != 200 {
		t.Fatalf("GetResources failed: %d %+v", code, resp)
	}
	mappings := resp["ResourceTagMappingList"].([]any)
	if len(mappings) != 5 {
		t.Fatalf("expected 5 matching resources, got %d: %+v", len(mappings), mappings)
	}

	// ResourceTypeFilters lambda:function -> only 1
	code, resp = callTagging(t, svc, "GetResources", map[string]any{
		"ResourceTypeFilters": []string{"lambda:function"},
	}, caller)
	if len(resp["ResourceTagMappingList"].([]any)) != 1 {
		t.Fatalf("expected 1 lambda resource, got %+v", resp)
	}

	// UntagResources removes owner from s3ARN
	code, _ = callTagging(t, svc, "UntagResources", map[string]any{
		"ResourceARNList": []string{s3ARN},
		"TagKeys":         []string{"owner"},
	}, caller)
	if code != 200 {
		t.Fatalf("UntagResources failed: %d", code)
	}
	code, keysResp := callTagging(t, svc, "GetTagKeys", map[string]any{}, caller)
	if code != 200 || len(keysResp["TagKeys"].([]any)) == 0 {
		t.Fatalf("GetTagKeys failed: %+v", keysResp)
	}
	code, valsResp := callTagging(t, svc, "GetTagValues", map[string]any{"Key": "env"}, caller)
	if code != 200 || len(valsResp["TagValues"].([]any)) == 0 {
		t.Fatalf("GetTagValues failed: %+v", valsResp)
	}
}

func TestResourceGroupsQueryFilters(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "rg2.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sid, acct, reg := "s-rg2", "111111111111", "us-east-1"
	seedResGroupsFixture(t, st, sid, acct, reg)
	svc := NewService(st, nil)
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct, PrincipalARN: "arn:aws:iam::" + acct + ":role/ArenaAdmin", IsRoot: true}

	qProd, _ := json.Marshal(map[string]any{
		"ResourceTypeFilters": []string{"AWS::AllSupported"},
		"TagFilters":          []map[string]any{{"Key": "env", "Values": []string{"prod"}}},
	})
	code, created := callRG(t, svc, http.MethodPost, "/groups", map[string]any{
		"Name":          "prod-group",
		"Description":   "All prod resources",
		"ResourceQuery": map[string]string{"Type": "TAG_FILTERS_1_0", "Query": string(qProd)},
		"Tags":          map[string]string{"scope": "prod"},
	}, caller)
	if code != 200 || created["Group"] == nil {
		t.Fatalf("CreateGroup failed: %d %+v", code, created)
	}

	code, listed := callRG(t, svc, http.MethodPost, "/list-group-resources", map[string]any{"Group": "prod-group"}, caller)
	if code != 200 {
		t.Fatalf("ListGroupResources failed: %d %+v", code, listed)
	}
	if len(listed["Resources"].([]any)) != 3 {
		t.Fatalf("expected 3 prod resources (vpc, iam role, ecs), got %+v", listed)
	}

	qStage, _ := json.Marshal(map[string]any{
		"ResourceTypeFilters": []string{"AWS::AllSupported"},
		"TagFilters":          []map[string]any{{"Key": "env", "Values": []string{"staging"}}},
	})
	code, _ = callRG(t, svc, http.MethodPost, "/update-group-query", map[string]any{
		"Group":         "prod-group",
		"ResourceQuery": map[string]string{"Type": "TAG_FILTERS_1_0", "Query": string(qStage)},
	}, caller)
	if code != 200 {
		t.Fatalf("UpdateGroupQuery failed: %d", code)
	}
	_, listed = callRG(t, svc, http.MethodPost, "/list-group-resources", map[string]any{"Group": "prod-group"}, caller)
	if len(listed["Resources"].([]any)) != 1 {
		t.Fatalf("expected 1 staging resource after update, got %+v", listed)
	}

	code, _ = callRG(t, svc, http.MethodPost, "/delete-group", map[string]any{"Group": "prod-group"}, caller)
	if code != 200 {
		t.Fatalf("DeleteGroup failed: %d", code)
	}
}
