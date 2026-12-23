package cfn

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func newTestCFN(t *testing.T) (*Service, *sts.CallerIdentity, *[]string) {
	t.Helper()
	st, err := db.Open(filepath.Join(t.TempDir(), "cfn.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := NewService(st, nil, nil, nil, nil)
	var log []string
	svc.customProvisioner = func(_ context.Context, _ *sts.CallerIdentity, reg, stackName, logicalID, resType string, props map[string]any) (string, map[string]any, error) {
		if resType == "AWS::Fail::Boom" {
			return "", nil, fmt.Errorf("intentional failure")
		}
		log = append(log, "CREATE:"+logicalID+":"+resType)
		phys := stackName + "-" + logicalID
		if n := strProp(props, "BucketName"); n != "" {
			phys = n
		}
		return phys, map[string]any{
			"Arn": "arn:aws:fake:" + reg + ":111111111111:" + phys,
		}, nil
	}
	svc.deleteHook = func(_ context.Context, _ *sts.CallerIdentity, _ string, res *StackResource) {
		log = append(log, "DELETE:"+res.LogicalResourceId)
	}
	caller := &sts.CallerIdentity{
		SessionID:    "s1",
		AccountID:    "111111111111",
		PrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin",
	}
	return svc, caller, &log
}

func callCFN(t *testing.T, svc *Service, caller *sts.CallerIdentity, op string, params url.Values) (int, string) {
	t.Helper()
	params.Set("Action", op)
	body := params.Encode()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	ok := svc.HandleAWS(rr, req, &gateway.ParsedRequest{
		Service:   "cloudformation",
		Operation: op,
		Region:    "us-east-1",
		RawBody:   []byte(body),
	}, caller)
	if !ok {
		t.Fatalf("HandleAWS=false for %s", op)
	}
	return rr.Code, rr.Body.String()
}

func TestCFNYAMLIntrinsicsSAMAndCrossStackImport(t *testing.T) {
	svc, caller, _ := newTestCFN(t)

	tpl1 := `
AWSTemplateFormatVersion: '2010-09-09'
Transform: AWS::Serverless-2016-10-31
Description: SAM stack
Parameters:
  Env:
    Type: String
    Default: dev
Mappings:
  Prefix:
    dev:
      Name: d
Conditions:
  IsDev: !Equals [!Ref Env, dev]
Resources:
  DataBucket:
    Type: AWS::S3::Bucket
    Condition: IsDev
    Properties:
      BucketName: !Join ['-', [!FindInMap [Prefix, !Ref Env, Name], !Ref 'AWS::AccountId', bucket]]
  Items:
    Type: AWS::Serverless::SimpleTable
    Properties:
      PrimaryKey:
        Name: pk
        Type: S
  Handler:
    Type: AWS::Serverless::Function
    Properties:
      Runtime: python3.12
      Handler: index.handler
      InlineCode: "def handler(e,c): return 'ok'"
Outputs:
  BucketArn:
    Value: !GetAtt DataBucket.Arn
    Export:
      Name: SharedBucketArn
  Summary:
    Value: !Sub '${DataBucket}|${AWS::Region}'
`
	code, resp := callCFN(t, svc, caller, "CreateStack", url.Values{
		"StackName":    {"base"},
		"TemplateBody": {tpl1},
	})
	if code != 200 || !strings.Contains(resp, "<StackId>") {
		t.Fatalf("CreateStack failed: %d %s", code, resp)
	}

	// Verify DescribeStacks XML matches bff/m14.go expectations
	code, desc := callCFN(t, svc, caller, "DescribeStacks", url.Values{"StackName": {"base"}})
	if code != 200 {
		t.Fatalf("DescribeStacks failed: %d %s", code, desc)
	}
	var parsed struct {
		Stacks []struct {
			StackStatus string `xml:"StackStatus"`
			Outputs     []struct {
				OutputKey   string `xml:"OutputKey"`
				OutputValue string `xml:"OutputValue"`
				ExportName  string `xml:"ExportName"`
			} `xml:"Outputs>member"`
		} `xml:"DescribeStacksResult>Stacks>member"`
	}
	if err := xml.Unmarshal([]byte(desc), &parsed); err != nil || len(parsed.Stacks) != 1 {
		t.Fatalf("invalid DescribeStacks XML: err=%v body=%s", err, desc)
	}
	if parsed.Stacks[0].StackStatus != "CREATE_COMPLETE" {
		t.Fatalf("expected CREATE_COMPLETE, got %s", parsed.Stacks[0].StackStatus)
	}
	if !strings.Contains(desc, "d-111111111111-bucket|us-east-1") {
		t.Fatalf("expected resolved Fn::Join/FindInMap/Sub output, got %s", desc)
	}

	// Cross-stack ImportValue
	tpl2 := `
Resources:
  Consumer:
    Type: AWS::SQS::Queue
Outputs:
  ImportedArn:
    Value: !ImportValue SharedBucketArn
`
	code, _ = callCFN(t, svc, caller, "CreateStack", url.Values{"StackName": {"app"}, "TemplateBody": {tpl2}})
	if code != 200 {
		t.Fatalf("CreateStack app failed: %d", code)
	}
	_, desc2 := callCFN(t, svc, caller, "DescribeStacks", url.Values{"StackName": {"app"}})
	if !strings.Contains(desc2, "arn:aws:fake:us-east-1:111111111111:d-111111111111-bucket") {
		t.Fatalf("expected imported ARN in stack outputs, got %s", desc2)
	}

	// ChangeSet Add/Remove
	tpl3 := `
Resources:
  NewTopic:
    Type: AWS::SNS::Topic
`
	code, csResp := callCFN(t, svc, caller, "CreateChangeSet", url.Values{
		"StackName":     {"app"},
		"ChangeSetName": {"cs1"},
		"TemplateBody":  {tpl3},
	})
	if code != 200 || !strings.Contains(csResp, "<Id>") {
		t.Fatalf("CreateChangeSet failed: %d %s", code, csResp)
	}
	_, csDesc := callCFN(t, svc, caller, "DescribeChangeSet", url.Values{"StackName": {"app"}, "ChangeSetName": {"cs1"}})
	if !strings.Contains(csDesc, "<Action>Add</Action>") || !strings.Contains(csDesc, "<Action>Remove</Action>") {
		t.Fatalf("expected Add and Remove changes, got %s", csDesc)
	}
	code, _ = callCFN(t, svc, caller, "ExecuteChangeSet", url.Values{"StackName": {"app"}, "ChangeSetName": {"cs1"}})
	if code != 200 {
		t.Fatalf("ExecuteChangeSet failed: %d", code)
	}
	_, resXML := callCFN(t, svc, caller, "DescribeStackResources", url.Values{"StackName": {"app"}})
	if !strings.Contains(resXML, "NewTopic") || strings.Contains(resXML, "Consumer") {
		t.Fatalf("expected NewTopic and not Consumer after ExecuteChangeSet, got %s", resXML)
	}
}

func TestCFNRollbackOnFailure(t *testing.T) {
	svc, caller, log := newTestCFN(t)
	tpl := `
Resources:
  First:
    Type: AWS::S3::Bucket
  Second:
    Type: AWS::Fail::Boom
    DependsOn: First
`
	code, _ := callCFN(t, svc, caller, "CreateStack", url.Values{"StackName": {"rb"}, "TemplateBody": {tpl}})
	if code != 200 {
		t.Fatalf("CreateStack returned %d", code)
	}
	_, desc := callCFN(t, svc, caller, "DescribeStacks", url.Values{"StackName": {"rb"}})
	if !strings.Contains(desc, "<StackStatus>ROLLBACK_COMPLETE</StackStatus>") {
		t.Fatalf("expected ROLLBACK_COMPLETE, got %s", desc)
	}
	joined := strings.Join(*log, ",")
	if !strings.Contains(joined, "CREATE:First") || !strings.Contains(joined, "DELETE:First") {
		t.Fatalf("expected First created then rolled back, got %s", joined)
	}
}

func TestCFNTerminationProtectionDriftAndPolicy(t *testing.T) {
	svc, caller, _ := newTestCFN(t)
	tpl := `
Resources:
  Bucket:
    Type: AWS::S3::Bucket
`
	if code, _ := callCFN(t, svc, caller, "CreateStack", url.Values{"StackName": {"prot"}, "TemplateBody": {tpl}}); code != 200 {
		t.Fatalf("CreateStack: %d", code)
	}
	// Enable termination protection -> DeleteStack must fail.
	if code, _ := callCFN(t, svc, caller, "UpdateTerminationProtection", url.Values{"StackName": {"prot"}, "EnableTerminationProtection": {"true"}}); code != 200 {
		t.Fatalf("UpdateTerminationProtection true: %d", code)
	}
	if _, desc := callCFN(t, svc, caller, "DescribeStacks", url.Values{"StackName": {"prot"}}); !strings.Contains(desc, "<EnableTerminationProtection>true</EnableTerminationProtection>") {
		t.Fatalf("expected EnableTerminationProtection=true in DescribeStacks, got %s", desc)
	}
	if code, body := callCFN(t, svc, caller, "DeleteStack", url.Values{"StackName": {"prot"}}); code != 400 || !strings.Contains(body, "TerminationProtection") {
		t.Fatalf("expected DeleteStack blocked by TerminationProtection, got %d %s", code, body)
	}

	// Stack policy set/get.
	pol := `{"Statement":[{"Effect":"Deny","Action":"Update:*","Principal":"*","Resource":"*"}]}`
	if code, _ := callCFN(t, svc, caller, "SetStackPolicy", url.Values{"StackName": {"prot"}, "StackPolicyBody": {pol}}); code != 200 {
		t.Fatalf("SetStackPolicy: %d", code)
	}
	if code, body := callCFN(t, svc, caller, "GetStackPolicy", url.Values{"StackName": {"prot"}}); code != 200 || !strings.Contains(body, "Update:*") {
		t.Fatalf("GetStackPolicy unexpected: %d %s", code, body)
	}

	// Drift detection reports IN_SYNC.
	code, driftXML := callCFN(t, svc, caller, "DetectStackDrift", url.Values{"StackName": {"prot"}})
	if code != 200 || !strings.Contains(driftXML, "<StackDriftDetectionId>") {
		t.Fatalf("DetectStackDrift: %d %s", code, driftXML)
	}
	_, startIdx, _ := strings.Cut(driftXML, "<StackDriftDetectionId>")
	detID, _, _ := strings.Cut(startIdx, "</StackDriftDetectionId>")
	if c2, statusXML := callCFN(t, svc, caller, "DescribeStackDriftDetectionStatus", url.Values{"StackDriftDetectionId": {detID}}); c2 != 200 || !strings.Contains(statusXML, "<StackDriftStatus>IN_SYNC</StackDriftStatus>") {
		t.Fatalf("DescribeStackDriftDetectionStatus: %d %s", c2, statusXML)
	}
	if c3, resDrift := callCFN(t, svc, caller, "DescribeStackResourceDrifts", url.Values{"StackName": {"prot"}}); c3 != 200 || !strings.Contains(resDrift, "<StackResourceDriftStatus>IN_SYNC</StackResourceDriftStatus>") {
		t.Fatalf("DescribeStackResourceDrifts: %d %s", c3, resDrift)
	}

	// Disable protection -> DeleteStack succeeds.
	_, _ = callCFN(t, svc, caller, "UpdateTerminationProtection", url.Values{"StackName": {"prot"}, "EnableTerminationProtection": {"false"}})
	if code, body := callCFN(t, svc, caller, "DeleteStack", url.Values{"StackName": {"prot"}}); code != 200 {
		t.Fatalf("expected DeleteStack ok after disabling protection, got %d %s", code, body)
	}
}

func TestCFNUpdateDiffReverseTopoDeleteAndSAMDefinitionJSON(t *testing.T) {
	svc, caller, logPtr := newTestCFN(t)

	tpl1 := `
AWSTemplateFormatVersion: '2010-09-09'
Transform: AWS::Serverless-2016-10-31
Resources:
  Parent:
    Type: AWS::S3::Bucket
    Properties:
      BucketName: b-v1
  Child:
    Type: AWS::S3::Bucket
    DependsOn: Parent
    Properties:
      BucketName: c-v1
  SM:
    Type: AWS::Serverless::StateMachine
    Properties:
      Definition:
        StartAt: Done
        States:
          Done:
            Type: Pass
            End: true
`
	if code, body := callCFN(t, svc, caller, "CreateStack", url.Values{"StackName": {"u1"}, "TemplateBody": {tpl1}}); code != 200 {
		t.Fatalf("CreateStack: %d %s", code, body)
	}
	st, err := svc.store.GetStack(context.Background(), "s1", "111111111111", "us-east-1", "u1")
	if err != nil {
		t.Fatalf("GetStack: %v", err)
	}
	smRes, _ := svc.store.ListResources(context.Background(), "s1", st.StackId)
	foundJSON := false
	for _, r := range smRes {
		if r.LogicalResourceId == "SM" {
			ds := strProp(r.Props, "DefinitionString")
			if strings.Contains(ds, `"StartAt":"Done"`) {
				foundJSON = true
			}
		}
	}
	if !foundJSON {
		t.Fatalf("expected SAM StateMachine DefinitionString to be JSON, resources=%+v", smRes)
	}

	// UpdateStack modifying Parent property must trigger update (not silently skip).
	tpl2 := strings.Replace(tpl1, "BucketName: b-v1", "BucketName: b-v2", 1)
	*logPtr = nil
	if code, body := callCFN(t, svc, caller, "UpdateStack", url.Values{"StackName": {"u1"}, "TemplateBody": {tpl2}}); code != 200 {
		t.Fatalf("UpdateStack: %d %s", code, body)
	}
	if len(*logPtr) == 0 || !strings.Contains(strings.Join(*logPtr, ","), "CREATE:Parent:") {
		t.Fatalf("expected UpdateStack to invoke update on Parent, log=%v", *logPtr)
	}

	// DeleteStack must delete Child BEFORE Parent (reverse topological order).
	*logPtr = nil
	if code, body := callCFN(t, svc, caller, "DeleteStack", url.Values{"StackName": {"u1"}}); code != 200 {
		t.Fatalf("DeleteStack: %d %s", code, body)
	}
	childIdx, parentIdx := -1, -1
	for i, e := range *logPtr {
		if e == "DELETE:Child" {
			childIdx = i
		}
		if e == "DELETE:Parent" {
			parentIdx = i
		}
	}
	if childIdx < 0 || parentIdx < 0 || childIdx >= parentIdx {
		t.Fatalf("expected Child deleted before Parent, got log=%v", *logPtr)
	}
}
