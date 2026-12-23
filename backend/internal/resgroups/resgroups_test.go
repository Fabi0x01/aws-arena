package resgroups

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

func TestResGroupsCrossAccountIsolationAndCanonicalCasing(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "rg3.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sid, acctA, acctB, reg := "s-rg3", "111111111111", "222222222222", "us-east-1"
	now := "2026-12-10T00:00:00Z"
	callerA := &sts.CallerIdentity{SessionID: sid, AccountID: acctA, PrincipalARN: "arn:aws:iam::" + acctA + ":role/ArenaAdmin", IsRoot: true}
	callerB := &sts.CallerIdentity{SessionID: sid, AccountID: acctB, PrincipalARN: "arn:aws:iam::" + acctB + ":role/OrganizationAccountAccessRole", IsRoot: true}
	svc := NewService(st, nil)

	// Seed real-schema resources in acctA (including sibling substring ARN for ECS)
	lbARN := "arn:aws:elasticloadbalancing:" + reg + ":" + acctA + ":loadbalancer/app/web/123"
	lbRaw, _ := json.Marshal(map[string]any{"arn": lbARN, "name": "web", "tags": map[string]string{"env": "prod"}})
	_, _ = st.WriteDB().ExecContext(ctx,
		`INSERT INTO elbv2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'lb', 'web', ?, ?)`,
		sid, acctA, reg, string(lbRaw), now)

	ecsARN := "arn:aws:ecs:" + reg + ":" + acctA + ":cluster/app"
	ecsSiblingARN := "arn:aws:ecs:" + reg + ":" + acctA + ":cluster/app-2"
	ecsRaw, _ := json.Marshal(map[string]any{"clusterArn": ecsARN, "clusterName": "app", "tags": []map[string]string{{"key": "env", "value": "prod"}}})
	ecsSibRaw, _ := json.Marshal(map[string]any{"clusterArn": ecsSiblingARN, "clusterName": "app-2", "tags": []map[string]string{{"key": "env", "value": "dev"}}})
	_, _ = st.WriteDB().ExecContext(ctx,
		`INSERT INTO ecs_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'cluster', 'app-2', ?, ?)`,
		sid, acctA, reg, string(ecsSibRaw), now)
	_, _ = st.WriteDB().ExecContext(ctx,
		`INSERT INTO ecs_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'cluster', 'app', ?, ?)`,
		sid, acctA, reg, string(ecsRaw), now)

	eksARN := "arn:aws:eks:" + reg + ":" + acctA + ":cluster/k8s"
	eksRaw, _ := json.Marshal(map[string]any{"arn": eksARN, "name": "k8s", "tags": map[string]string{"env": "prod"}})
	_, _ = st.WriteDB().ExecContext(ctx,
		`INSERT INTO eks_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'cluster', 'k8s', ?, ?)`,
		sid, acctA, reg, string(eksRaw), now)

	ltARN := "arn:aws:ec2:" + reg + ":" + acctA + ":launch-template/lt-1"
	ltRaw, _ := json.Marshal(map[string]any{"id": "lt-1", "name": "web-lt", "tags": map[string]string{"env": "prod"}})
	_, _ = st.WriteDB().ExecContext(ctx,
		`INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, ?, 'launch_template', 'lt-1', ?, ?)`,
		sid, acctA, reg, string(ltRaw), now)

	// Overlay + org tags belonging to acctA
	_, _ = st.WriteDB().ExecContext(ctx,
		`INSERT INTO resource_tags_overlay (session_id, resource_arn, key, value, updated_at) VALUES (?, ?, 'env', 'prod', ?)`,
		sid, "arn:aws:secretsmanager:"+reg+":"+acctA+":secret:s1", now)
	orgEntRaw, _ := json.Marshal(map[string]any{"Arn": "arn:aws:organizations::" + acctA + ":account/o-1/" + acctA})
	_, _ = st.WriteDB().ExecContext(ctx,
		`INSERT INTO org_entities (session_id, kind, id, parent_id, data_json) VALUES (?, 'account', ?, 'r-1', ?)`,
		sid, acctA, string(orgEntRaw))
	_, _ = st.WriteDB().ExecContext(ctx,
		`INSERT INTO org_tags (session_id, resource_id, key, value) VALUES (?, ?, 'env', 'prod')`,
		sid, acctA)

	// Account A creates a group; account B must NOT be able to get or delete it.
	code, _ := callRG(t, svc, http.MethodPost, "/groups", map[string]any{
		"Name":          "acct-a-group",
		"ResourceQuery": map[string]string{"Type": "TAG_FILTERS_1_0", "Query": `{"ResourceTypeFilters":["AWS::AllSupported"],"TagFilters":[{"Key":"env","Values":["prod"]}]}`},
	}, callerA)
	if code != 200 {
		t.Fatalf("acctA CreateGroup failed: %d", code)
	}
	if c, _ := callRG(t, svc, http.MethodPost, "/get-group", map[string]any{"Group": "acct-a-group"}, callerB); c != http.StatusNotFound {
		t.Fatalf("expected acctB GetGroup 404, got %d", c)
	}
	_, _ = callRG(t, svc, http.MethodPost, "/delete-group", map[string]any{"Group": "acct-a-group"}, callerB)
	if c, _ := callRG(t, svc, http.MethodPost, "/get-group", map[string]any{"Group": "acct-a-group"}, callerA); c != 200 {
		t.Fatalf("acctB DeleteGroup must not delete acctA group, got %d", c)
	}

	// Account B must NOT see acctA's resources, overlay tags, or org tags.
	_, bRes := callTagging(t, svc, "GetResources", map[string]any{}, callerB)
	if got := len(bRes["ResourceTagMappingList"].([]any)); got != 0 {
		t.Fatalf("expected acctB to see 0 resources, got %d: %+v", got, bRes)
	}

	// Account B attempting to tag/untag acctA's ARN gets AccessDeniedException (403) in FailedResourcesMap.
	_, tFail := callTagging(t, svc, "TagResources", map[string]any{
		"ResourceARNList": []string{lbARN},
		"Tags":            map[string]string{"pwned": "yes"},
	}, callerB)
	fm := tFail["FailedResourcesMap"].(map[string]any)
	if fm[lbARN] == nil || fm[lbARN].(map[string]any)["ErrorCode"] != "AccessDeniedException" {
		t.Fatalf("expected AccessDeniedException for cross-account TagResources, got %+v", tFail)
	}
	_, uFail := callTagging(t, svc, "UntagResources", map[string]any{
		"ResourceARNList": []string{lbARN},
		"TagKeys":         []string{"env"},
	}, callerB)
	ufm := uFail["FailedResourcesMap"].(map[string]any)
	if ufm[lbARN] == nil || ufm[lbARN].(map[string]any)["ErrorCode"] != "AccessDeniedException" {
		t.Fatalf("expected AccessDeniedException for cross-account UntagResources, got %+v", uFail)
	}

	// Account A TagResources writes through with exact JSON casing and does NOT mutate substring sibling app-2.
	code, _ = callTagging(t, svc, "TagResources", map[string]any{
		"ResourceARNList": []string{lbARN, ecsARN, eksARN, ltARN},
		"Tags":            map[string]string{"team": "infra"},
	}, callerA)
	if code != 200 {
		t.Fatalf("acctA TagResources failed: %d", code)
	}

	var lbOut, ecsOut, ecsSibOut, eksOut, ltOut string
	_ = st.ReadDB().QueryRowContext(ctx, `SELECT data_json FROM elbv2_resources WHERE session_id=? AND id='web'`, sid).Scan(&lbOut)
	_ = st.ReadDB().QueryRowContext(ctx, `SELECT data_json FROM ecs_resources WHERE session_id=? AND id='app'`, sid).Scan(&ecsOut)
	_ = st.ReadDB().QueryRowContext(ctx, `SELECT data_json FROM ecs_resources WHERE session_id=? AND id='app-2'`, sid).Scan(&ecsSibOut)
	_ = st.ReadDB().QueryRowContext(ctx, `SELECT data_json FROM eks_resources WHERE session_id=? AND id='k8s'`, sid).Scan(&eksOut)
	_ = st.ReadDB().QueryRowContext(ctx, `SELECT data_json FROM ec2_resources WHERE session_id=? AND id='lt-1'`, sid).Scan(&ltOut)

	var lbMap, eksMap, ltMap map[string]any
	_ = json.Unmarshal([]byte(lbOut), &lbMap)
	_ = json.Unmarshal([]byte(eksOut), &eksMap)
	_ = json.Unmarshal([]byte(ltOut), &ltMap)
	for name, m := range map[string]map[string]any{"elbv2": lbMap, "eks": eksMap, "launch_template": ltMap} {
		tags, ok := m["tags"].(map[string]any)
		if !ok || tags["team"] != "infra" {
			t.Fatalf("%s expected lowercase map tags[team]=infra, got %+v", name, m)
		}
		if _, hasCap := m["Tags"]; hasCap {
			t.Fatalf("%s must not write capitalized Tags key: %+v", name, m)
		}
	}

	var ecsMap, ecsSibMap map[string]any
	_ = json.Unmarshal([]byte(ecsOut), &ecsMap)
	_ = json.Unmarshal([]byte(ecsSibOut), &ecsSibMap)
	if !bytes.Contains([]byte(ecsOut), []byte(`"key":"team"`)) || !bytes.Contains([]byte(ecsOut), []byte(`"value":"infra"`)) {
		t.Fatalf("ecs expected lowercase {key,value} tag array, got %s", ecsOut)
	}
	if bytes.Contains([]byte(ecsSibOut), []byte("infra")) {
		t.Fatalf("substring sibling ecs cluster app-2 MUST NOT be mutated, got %s", ecsSibOut)
	}
}

func TestResourceGroupsCFNQueryAndExplicitMembers(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "rg_b10.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	sid, acct, reg := "s-rg-b10", "111111111111", "us-east-1"
	now := "2026-12-10T00:00:00Z"
	_, _ = st.WriteDB().ExecContext(ctx,
		`INSERT INTO cfn_stacks (session_id, account_id, region, stack_id, stack_name, status, data_json, template_body, created_at, updated_at)
		 VALUES (?, ?, ?, 'arn:aws:cloudformation:us-east-1:111111111111:stack/app/1', 'app', 'CREATE_COMPLETE', '{}', '{}', ?, ?)`,
		sid, acct, reg, now, now)
	_, _ = st.WriteDB().ExecContext(ctx,
		`INSERT INTO cfn_stack_resources (session_id, stack_id, logical_id, physical_id, resource_type, status, data_json, updated_at)
		 VALUES (?, 'arn:aws:cloudformation:us-east-1:111111111111:stack/app/1', 'MyBucket', 'app-bucket-123', 'AWS::S3::Bucket', 'CREATE_COMPLETE', '{}', ?)`,
		sid, now)

	svc := NewService(st, nil)
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct, IsRoot: true}
	qJSON, _ := json.Marshal(map[string]any{"StackIdentifier": "app"})
	if code, _ := callRG(t, svc, http.MethodPost, "/groups", map[string]any{
		"Name":          "cfn-grp",
		"ResourceQuery": map[string]string{"Type": "CLOUDFORMATION_STACK_1_0", "Query": string(qJSON)},
	}, caller); code != 200 {
		t.Fatalf("CreateGroup CFN failed: %d", code)
	}
	if code, _ := callRG(t, svc, http.MethodPost, "/group-resources", map[string]any{
		"Group":        "cfn-grp",
		"ResourceArns": []string{"arn:aws:s3:::extra-bucket"},
	}, caller); code != 200 {
		t.Fatalf("GroupResources failed: %d", code)
	}
	_, listed := callRG(t, svc, http.MethodPost, "/list-group-resources", map[string]any{"Group": "cfn-grp"}, caller)
	resList := listed["Resources"].([]any)
	if len(resList) != 2 {
		t.Fatalf("expected 2 resources (CFN + explicit), got %+v", resList)
	}
	if code, _ := callRG(t, svc, http.MethodPost, "/ungroup-resources", map[string]any{
		"Group":        "cfn-grp",
		"ResourceArns": []string{"arn:aws:s3:::extra-bucket"},
	}, caller); code != 200 {
		t.Fatalf("UngroupResources failed: %d", code)
	}
	_, listed2 := callRG(t, svc, http.MethodPost, "/list-group-resources", map[string]any{"Group": "cfn-grp"}, caller)
	if len(listed2["Resources"].([]any)) != 1 {
		t.Fatalf("expected 1 resource after ungroup, got %+v", listed2)
	}
	if code, _ := callRG(t, svc, http.MethodPost, "/put-group-configuration", map[string]any{
		"Group":         "cfn-grp",
		"Configuration": []map[string]any{{"Type": "AWS::ResourceGroups::Generic"}},
	}, caller); code != 200 {
		t.Fatalf("put-group-configuration failed: %d", code)
	}
	if code, cfg := callRG(t, svc, http.MethodPost, "/get-group-configuration", map[string]any{"Group": "cfn-grp"}, caller); code != 200 || cfg["GroupConfiguration"] == nil {
		t.Fatalf("get-group-configuration unexpected: %d %+v", code, cfg)
	}
}

func TestBidirectionalFlociTagSync(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "rg-floci.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sid, acct := "s-rg-sync", "111111111111"
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct, AccessKeyID: "AKIA1234567890123456", SecretAccessKey: "secret", IsRoot: true}
	var calls []string
	mockGW := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := r.Header.Get("X-Amz-Target")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/" && target == "":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<ListAllMyBucketsResult><Buckets><Bucket><Name>app-data</Name></Bucket></Buckets></ListAllMyBucketsResult>`))
		case r.Method == http.MethodGet && r.URL.RawQuery == "tagging":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<Tagging><TagSet><Tag><Key>team</Key><Value>core</Value></Tag></TagSet></Tagging>`))
		case r.Method == http.MethodPut && r.URL.RawQuery == "tagging":
			calls = append(calls, "s3:PutBucketTagging")
			w.WriteHeader(http.StatusNoContent)
		case target == "DynamoDB_20120810.ListTables":
			_, _ = w.Write([]byte(`{"TableNames":["orders"]}`))
		case target == "DynamoDB_20120810.ListTagsOfResource":
			_, _ = w.Write([]byte(`{"Tags":[{"Key":"env","Value":"prod"}]}`))
		case target == "DynamoDB_20120810.TagResource":
			calls = append(calls, "dynamodb:TagResource")
			_, _ = w.Write([]byte(`{}`))
		case target == "AmazonSQS.ListQueues":
			_, _ = w.Write([]byte(`{"QueueUrls":["http://localhost:4566/111111111111/jobs"]}`))
		case target == "AmazonSQS.ListQueueTags":
			_, _ = w.Write([]byte(`{"Tags":{"tier":"async"}}`))
		case target == "AmazonSQS.UntagQueue":
			calls = append(calls, "sqs:UntagQueue")
			_, _ = w.Write([]byte(`{}`))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}
	})

	svc := NewService(st, nil)
	svc.SetGateway(mockGW, func(string) *sts.CallerIdentity { return caller })

	// Discover S3, DynamoDB, SQS tags via GetResources.
	code, resp := callRG(t, svc, http.MethodPost, "/", map[string]any{}, caller)
	_ = code
	// Explicitly call tagging service handler.
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`))
	req.Header.Set("X-Amz-Target", "ResourceGroupsTaggingAPI_20170126.GetResources")
	rec := httptest.NewRecorder()
	svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "tagging", Operation: "GetResources", Region: "us-east-1", RawBody: []byte(`{}`)}, caller)
	if rec.Code != 200 {
		t.Fatalf("GetResources failed: %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"arn:aws:s3:::app-data", "arn:aws:dynamodb:us-east-1:111111111111:table/orders", "arn:aws:sqs:us-east-1:111111111111:jobs"} {
		if !strings.Contains(body, want) {
			t.Fatalf("GetResources missing %s in %s", want, body)
		}
	}
	_ = resp

	// Write-through TagResources (S3 + DynamoDB) and UntagResources (SQS).
	tagBody := `{"ResourceARNList":["arn:aws:s3:::app-data","arn:aws:dynamodb:us-east-1:111111111111:table/orders"],"Tags":{"owner":"platform"}}`
	recT := httptest.NewRecorder()
	svc.HandleAWS(recT, httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{Service: "tagging", Operation: "TagResources", Region: "us-east-1", RawBody: []byte(tagBody)}, caller)
	untagBody := `{"ResourceARNList":["arn:aws:sqs:us-east-1:111111111111:jobs"],"TagKeys":["tier"]}`
	recU := httptest.NewRecorder()
	svc.HandleAWS(recU, httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{Service: "tagging", Operation: "UntagResources", Region: "us-east-1", RawBody: []byte(untagBody)}, caller)

	joined := strings.Join(calls, ",")
	for _, want := range []string{"s3:PutBucketTagging", "dynamodb:TagResource", "sqs:UntagQueue"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected write-through call %s, got [%s]", want, joined)
		}
	}
}
