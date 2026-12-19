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

	// Parameter Store op MUST return false so gateway falls through to aws-emulator.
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
