package cicd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestBatchDockerLifecycleAndLogs(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "batch.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	st := NewStore(d)
	fake := dockerctl.NewFakeClient()
	var ranSpec *dockerctl.ContainerSpec
	var specMu sync.Mutex
	fake.WaitFn = func(_ context.Context, idOrName string) (int, error) {
		specMu.Lock()
		if sp, ok := fake.Containers[idOrName]; ok {
			cp := sp
			ranSpec = &cp
		}
		specMu.Unlock()
		return 0, nil
	}
	bt := NewBatchService(st, fake)
	var mu sync.Mutex
	var logs []string
	bt.SetLogSink(func(_ context.Context, _, _, _, group, stream, msg string) {
		mu.Lock()
		logs = append(logs, group+"|"+stream+"|"+msg)
		mu.Unlock()
	})
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	invoke := func(op string, body map[string]any) (int, map[string]any) {
		raw, _ := json.Marshal(body)
		p := &gateway.ParsedRequest{Service: "batch", Operation: op, Region: "us-east-1", RawBody: raw}
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		rr := httptest.NewRecorder()
		if !bt.HandleAWS(rr, req, p, caller) {
			t.Fatalf("batch.%s not handled", op)
		}
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}

	// Missing queue validation
	code, _ := invoke("SubmitJob", map[string]any{"jobName": "bad", "jobQueue": "missing", "jobDefinition": "jd1"})
	if code != 400 {
		t.Fatalf("expected 400 for missing queue, got %d", code)
	}

	invoke("CreateComputeEnvironment", map[string]any{
		"computeEnvironmentName": "ce-docker",
		"type":                   "MANAGED",
		"computeResources":       map[string]any{"type": "FARGATE", "maxvCpus": 4},
	})
	invoke("CreateJobQueue", map[string]any{
		"jobQueueName":            "q-docker",
		"priority":                1,
		"computeEnvironmentOrder": []map[string]any{{"order": 1, "computeEnvironment": "ce-docker"}},
	})
	invoke("RegisterJobDefinition", map[string]any{
		"jobDefinitionName": "jd-echo",
		"type":              "container",
		"containerProperties": map[string]any{
			"image":   "alpine:3.19",
			"command": []string{"echo", "hello batch"},
			"vcpus":   1,
			"memory":  256,
		},
	})

	code, sub := invoke("SubmitJob", map[string]any{"jobName": "j-ok", "jobQueue": "q-docker", "jobDefinition": "jd-echo"})
	if code != 200 {
		t.Fatalf("SubmitJob failed: %d %+v", code, sub)
	}
	jid := sub["jobId"].(string)

	// Poll until SUCCEEDED
	var status string
	for i := 0; i < 40; i++ {
		_, desc := invoke("DescribeJobs", map[string]any{"jobs": []string{jid}})
		jobs := desc["jobs"].([]any)
		if len(jobs) > 0 {
			status = jobs[0].(map[string]any)["status"].(string)
			if status == "SUCCEEDED" || status == "FAILED" {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if status != "SUCCEEDED" {
		t.Fatalf("expected job SUCCEEDED, got %s", status)
	}

	// Verify real container was executed via fake docker
	specMu.Lock()
	sp := ranSpec
	specMu.Unlock()
	if sp == nil || sp.Image != "alpine:3.19" {
		t.Fatalf("expected Docker RunContainer with alpine:3.19, got %+v", sp)
	}
	if len(sp.CapDrop) != 1 || sp.CapDrop[0] != "ALL" || len(sp.SecurityOpt) == 0 || sp.PidsLimit <= 0 {
		t.Fatalf("expected hardened Batch container spec, got CapDrop=%v SecurityOpt=%v PidsLimit=%d", sp.CapDrop, sp.SecurityOpt, sp.PidsLimit)
	}
	if !strings.Contains(strings.Join(sp.Env, ","), "AWS_BATCH_JOB_ID="+jid) {
		t.Fatalf("expected AWS_BATCH_JOB_ID in container env, got %+v", sp.Env)
	}

	// Verify dependent job fails when parent is terminated/failed
	_ = st.Put(t.Context(), "s1", "111111111111", "us-east-1", kindBatchJob, "dep-fail", BatchJob{JobId: "dep-fail", Status: "FAILED"})
	_, jDep := invoke("SubmitJob", map[string]any{
		"jobName":       "j-dep",
		"jobQueue":      "q-docker",
		"jobDefinition": "jd-echo",
		"dependsOn":     []map[string]string{{"jobId": "dep-fail"}},
	})
	depID := jDep["jobId"].(string)
	for i := 0; i < 40; i++ {
		_, desc := invoke("DescribeJobs", map[string]any{"jobs": []string{depID}})
		status = desc["jobs"].([]any)[0].(map[string]any)["status"].(string)
		if status == "FAILED" || status == "SUCCEEDED" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if status != "FAILED" {
		t.Fatalf("expected dependent job FAILED, got %s", status)
	}
}
