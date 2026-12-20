package bff

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
)

func TestM14RoutesNilSessionReturn410(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-m14.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	sm := arena.NewSessionManager(d, fake, emulator.NewManager(fake, "img"), nil)
	h := New(Deps{Sessions: sm})

	routes := []string{
		"/api/console/glue/overview",
		"/api/console/athena/overview",
		"/api/console/athena/results?id=q1",
		"/api/console/opensearch/overview",
		"/api/console/codecommit/overview",
		"/api/console/codecommit/repo?name=r1",
		"/api/console/codecommit/file?name=r1&path=README.md",
		"/api/console/codebuild/overview",
		"/api/console/codepipeline/overview",
		"/api/console/backup/overview",
		"/api/console/efs/overview",
		"/api/console/cloudformation/overview",
		"/api/console/cloudformation/stack?name=s1",
	}
	for _, rt := range routes {
		req := httptest.NewRequest(http.MethodGet, rt, bytes.NewReader(nil))
		req.Host = "s-expired.console.localhost:8080"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusGone {
			t.Fatalf("GET %s: expected 410 on nil session, got %d %s", rt, rec.Code, rec.Body.String())
		}
	}
}

func TestMapSigV4ServiceM14(t *testing.T) {
	if got := mapSigV4Service("opensearch"); got != "es" {
		t.Fatalf("opensearch -> %q, want es", got)
	}
	if got := mapSigV4Service("efs"); got != "elasticfilesystem" {
		t.Fatalf("efs -> %q, want elasticfilesystem", got)
	}
	if got := mapSigV4Service("glue"); got != "glue" {
		t.Fatalf("glue -> %q, want glue", got)
	}
}

func TestDecodeCodeCommitFileContent(t *testing.T) {
	txt, bin := decodeCodeCommitFileContent(base64.StdEncoding.EncodeToString([]byte("# Hello\n")))
	if bin || txt != "# Hello\n" {
		t.Fatalf("got txt=%q bin=%v", txt, bin)
	}
	_, bin2 := decodeCodeCommitFileContent(base64.StdEncoding.EncodeToString([]byte{0x00, 0xff, 0xfe}))
	if !bin2 {
		t.Fatalf("expected binary=true for nul/invalid utf8 bytes")
	}
	// Oversized base64 string rejected before full decode.
	huge := make([]byte, (512*1024*4)/3+100)
	for i := range huge {
		huge[i] = 'A'
	}
	if _, bin3 := decodeCodeCommitFileContent(string(huge)); !bin3 {
		t.Fatalf("expected oversized base64 to return isBinary=true")
	}
}

func TestCFNXMLParsers(t *testing.T) {
	stacksXML := `<DescribeStacksResponse><DescribeStacksResult><Stacks><member>
		<StackId>arn:aws:cloudformation:us-east-1:111111111111:stack/demo/1</StackId>
		<StackName>demo</StackName><StackStatus>CREATE_COMPLETE</StackStatus><Description>d</Description>
		<Parameters><member><ParameterKey>Env</ParameterKey><ParameterValue>dev</ParameterValue></member></Parameters>
		<Outputs><member><OutputKey>Bucket</OutputKey><OutputValue>bkt-1</OutputValue></member></Outputs>
	</member></Stacks></DescribeStacksResult></DescribeStacksResponse>`
	stacks, err := parseCFNDescribeStacksXML(stacksXML)
	if err != nil || len(stacks) != 1 || stacks[0]["StackName"] != "demo" || stacks[0]["StackStatus"] != "CREATE_COMPLETE" {
		t.Fatalf("unexpected stacks: %+v err=%v", stacks, err)
	}
	if _, err := parseCFNDescribeStacksXML("<broken"); err == nil {
		t.Fatalf("expected error on malformed stacks XML")
	}

	evXML := `<DescribeStackEventsResponse><DescribeStackEventsResult><StackEvents><member>
		<EventId>e1</EventId><LogicalResourceId>B1</LogicalResourceId><ResourceType>AWS::S3::Bucket</ResourceType><ResourceStatus>CREATE_COMPLETE</ResourceStatus>
	</member></StackEvents></DescribeStackEventsResult></DescribeStackEventsResponse>`
	evs, err := parseCFNStackEventsXML(evXML)
	if err != nil || len(evs) != 1 || evs[0]["LogicalResourceId"] != "B1" {
		t.Fatalf("unexpected events: %+v err=%v", evs, err)
	}

	resXML := `<DescribeStackResourcesResponse><DescribeStackResourcesResult><StackResources><member>
		<LogicalResourceId>B1</LogicalResourceId><PhysicalResourceId>my-bkt</PhysicalResourceId><ResourceType>AWS::S3::Bucket</ResourceType><ResourceStatus>CREATE_COMPLETE</ResourceStatus>
	</member></StackResources></DescribeStackResourcesResult></DescribeStackResourcesResponse>`
	ress, err := parseCFNStackResourcesXML(resXML)
	if err != nil || len(ress) != 1 || ress[0]["PhysicalResourceId"] != "my-bkt" {
		t.Fatalf("unexpected resources: %+v err=%v", ress, err)
	}

	csXML := `<DescribeChangeSetResponse><DescribeChangeSetResult>
		<ChangeSetId>cs-id</ChangeSetId><ChangeSetName>cs-1</ChangeSetName><Status>CREATE_COMPLETE</Status>
		<Changes><member><Type>Resource</Type><ResourceChange><Action>Add</Action><LogicalResourceId>B2</LogicalResourceId><ResourceType>AWS::S3::Bucket</ResourceType><Replacement>False</Replacement></ResourceChange></member></Changes>
	</DescribeChangeSetResult></DescribeChangeSetResponse>`
	cs, err := parseCFNDescribeChangeSetXML(csXML)
	changes, _ := cs["Changes"].([]map[string]any)
	if err != nil || cs["ChangeSetName"] != "cs-1" || len(changes) != 1 || changes[0]["Action"] != "Add" || changes[0]["LogicalResourceId"] != "B2" {
		t.Fatalf("unexpected changeset: %+v err=%v", cs, err)
	}

	tplXML := `<GetTemplateResponse><GetTemplateResult><TemplateBody>AWSTemplateFormatVersion: '2010-09-09'</TemplateBody></GetTemplateResult></GetTemplateResponse>`
	if got, err := parseCFNGetTemplateXML(tplXML); err != nil || got != "AWSTemplateFormatVersion: '2010-09-09'" {
		t.Fatalf("unexpected template: %q err=%v", got, err)
	}
}
