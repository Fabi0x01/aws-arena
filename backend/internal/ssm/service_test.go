package ssm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestSSMRunCommandAndFallthrough(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "ssm.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	fake.ExecFn = func(context.Context, string, []string) (string, string, int, error) {
		return "hello-ssm\n", "", 0, nil
	}
	ec2st := ec2cp.NewStore(d)
	ctx := context.Background()
	sid, acct := "s-ssm", "111111111111"
	_ = ec2st.Put(ctx, sid, acct, "us-east-1", "instance", "i-ssm1", ec2cp.Instance{
		ID: "i-ssm1", AccountID: acct, Region: "us-east-1", State: "running", ContainerID: "ctr-1",
	})

	svc := NewService(d, fake, ec2st, func(context.Context, string, string, string) (int, string) {
		return http.StatusOK, ""
	})
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct}

	// Parameter Store op MUST return false so gateway falls through to Floci.
	pReq := &gateway.ParsedRequest{Service: "ssm", Operation: "PutParameter", Region: "us-east-1"}
	if svc.HandleAWS(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), pReq, caller) {
		t.Fatalf("expected PutParameter to fall through (return false)")
	}

	// SendCommand executes and persists invocation.
	raw, _ := json.Marshal(map[string]any{
		"DocumentName": "AWS-RunShellScript",
		"InstanceIds":  []string{"i-ssm1"},
		"Parameters":   map[string]any{"commands": []string{"echo hello-ssm"}},
	})
	sRec := httptest.NewRecorder()
	sReq := &gateway.ParsedRequest{Service: "ssm", Operation: "SendCommand", Region: "us-east-1", RawBody: raw}
	if !svc.HandleAWS(sRec, httptest.NewRequest(http.MethodPost, "/", nil), sReq, caller) {
		t.Fatalf("expected SendCommand handled")
	}
	var out struct {
		Command Command `json:"Command"`
	}
	if err := json.Unmarshal(sRec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Command.Status != "Success" || !strings.Contains(out.Command.CommandInvocations[0].StandardOutputContent, "hello-ssm") {
		t.Fatalf("unexpected SendCommand output: %+v", out.Command)
	}

	// GetCommandInvocation succeeds in us-east-1, fails in us-west-2.
	invRaw, _ := json.Marshal(map[string]string{"CommandId": out.Command.CommandID, "InstanceId": "i-ssm1"})
	invRec := httptest.NewRecorder()
	svc.HandleAWS(invRec, httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{Service: "ssm", Operation: "GetCommandInvocation", Region: "us-east-1", RawBody: invRaw}, caller)
	if invRec.Code != 200 || !strings.Contains(invRec.Body.String(), "hello-ssm") {
		t.Fatalf("unexpected GetCommandInvocation: %d %s", invRec.Code, invRec.Body.String())
	}
	westRec := httptest.NewRecorder()
	svc.HandleAWS(westRec, httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{Service: "ssm", Operation: "GetCommandInvocation", Region: "us-west-2", RawBody: invRaw}, caller)
	if westRec.Code != 400 {
		t.Fatalf("expected 400 cross-region GetCommandInvocation, got %d", westRec.Code)
	}

	// Duplicate InstanceIds must be deduplicated into a single invocation.
	dupRaw, _ := json.Marshal(map[string]any{
		"DocumentName": "AWS-RunShellScript",
		"InstanceIds":  []string{"i-ssm1", "i-ssm1"},
		"Parameters":   map[string]any{"commands": []string{"echo once"}},
	})
	dupRec := httptest.NewRecorder()
	svc.HandleAWS(dupRec, httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{Service: "ssm", Operation: "SendCommand", Region: "us-east-1", RawBody: dupRaw}, caller)
	var dupOut struct {
		Command Command `json:"Command"`
	}
	_ = json.Unmarshal(dupRec.Body.Bytes(), &dupOut)
	if len(dupOut.Command.CommandInvocations) != 1 {
		t.Fatalf("expected 1 deduplicated invocation, got %d", len(dupOut.Command.CommandInvocations))
	}
}

func TestSSMDocumentsAndInstanceInformation(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "ssm_b10.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	var ranScript string
	fake := dockerctl.NewFakeClient()
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		ranScript = strings.Join(cmd, " ")
		return "custom-doc-ok\n", "", 0, nil
	}
	ec2st := ec2cp.NewStore(d)
	ctx := context.Background()
	sid, acct := "s-ssm-b10", "111111111111"
	_ = ec2st.Put(ctx, sid, acct, "us-east-1", "instance", "i-online", ec2cp.Instance{
		ID: "i-online", AccountID: acct, Region: "us-east-1", State: "running", ContainerID: "ctr-1", PrivateIP: "10.0.1.10",
	})
	_ = ec2st.Put(ctx, sid, acct, "us-east-1", "instance", "i-stopped", ec2cp.Instance{
		ID: "i-stopped", AccountID: acct, Region: "us-east-1", State: "stopped", PrivateIP: "10.0.1.11",
	})
	svc := NewService(d, fake, ec2st, func(_ context.Context, _, _, id string) (int, string) {
		if id == "i-online" {
			return http.StatusOK, ""
		}
		return http.StatusServiceUnavailable, "offline"
	})
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct}

	call := func(op string, payload any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(payload)
		rec := httptest.NewRecorder()
		if !svc.HandleAWS(rec, httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{
			Service: "ssm", Operation: op, Region: "us-east-1", RawBody: raw,
		}, caller) {
			t.Fatalf("HandleAWS returned false for %s", op)
		}
		return rec
	}

	// Custom document CRUD.
	docJSON := `{"schemaVersion":"2.2","mainSteps":[{"action":"aws:runShellScript","name":"run","inputs":{"runCommand":["echo custom-doc-ok"]}}]}`
	if r := call("CreateDocument", map[string]any{"Name": "MyAppDeploy", "Content": docJSON, "DocumentType": "Command"}); r.Code != 200 {
		t.Fatalf("CreateDocument: %d %s", r.Code, r.Body.String())
	}
	if r := call("ListDocuments", map[string]any{}); !strings.Contains(r.Body.String(), "MyAppDeploy") || !strings.Contains(r.Body.String(), "AWS-RunShellScript") {
		t.Fatalf("ListDocuments unexpected: %s", r.Body.String())
	}
	if r := call("GetDocument", map[string]any{"Name": "MyAppDeploy"}); r.Code != 200 || !strings.Contains(r.Body.String(), "custom-doc-ok") {
		t.Fatalf("GetDocument: %d %s", r.Code, r.Body.String())
	}
	if r := call("UpdateDocument", map[string]any{"Name": "MyAppDeploy", "Content": docJSON}); r.Code != 200 || !strings.Contains(r.Body.String(), `"DocumentVersion":"2"`) {
		t.Fatalf("UpdateDocument: %d %s", r.Code, r.Body.String())
	}

	// Execute custom document via SendCommand.
	sr := call("SendCommand", map[string]any{"DocumentName": "MyAppDeploy", "InstanceIds": []string{"i-online"}})
	if sr.Code != 200 || !strings.Contains(ranScript, "custom-doc-ok") || !strings.Contains(sr.Body.String(), `"Status":"Success"`) {
		t.Fatalf("SendCommand custom doc failed: %d script=%q body=%s", sr.Code, ranScript, sr.Body.String())
	}

	// DescribeInstanceInformation reports real online/offline status.
	info := call("DescribeInstanceInformation", map[string]any{})
	if info.Code != 200 || !strings.Contains(info.Body.String(), `"InstanceId":"i-online"`) || !strings.Contains(info.Body.String(), `"PingStatus":"Online"`) || !strings.Contains(info.Body.String(), `"PingStatus":"ConnectionLost"`) {
		t.Fatalf("DescribeInstanceInformation unexpected: %d %s", info.Code, info.Body.String())
	}

	// Delete custom document.
	if r := call("DeleteDocument", map[string]any{"Name": "MyAppDeploy"}); r.Code != 200 {
		t.Fatalf("DeleteDocument: %d %s", r.Code, r.Body.String())
	}
	if r := call("ListDocuments", map[string]any{}); strings.Contains(r.Body.String(), "MyAppDeploy") {
		t.Fatalf("expected MyAppDeploy deleted: %s", r.Body.String())
	}
}
