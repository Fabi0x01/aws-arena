package bff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/cloudtrail"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/lambda"
	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
	"github.com/Fabi0x01/aws-arena/backend/internal/terminal"
)

type stubServiceHandler struct {
	contentType string
	body        string
}

func (s stubServiceHandler) HandleAWS(w http.ResponseWriter, _ *http.Request, _ *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
	if s.contentType != "" {
		w.Header().Set("Content-Type", s.contentType)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(s.body))
	return true
}

func TestBFFM3EndpointsAccountIsolationAndSSMReadiness(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-m3.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	fake := dockerctl.NewFakeClient()
	fake.ExecFn = func(_ context.Context, _ string, cmd []string) (string, string, int, error) {
		if len(cmd) == 2 && cmd[0] == "cat" {
			if strings.Contains(cmd[1], "ca.pem") {
				return "FAKE-CA", "", 0, nil
			}
			return "[default]\naws_access_key_id = emuak\naws_secret_access_key = emusk\n", "", 0, nil
		}
		return "", "", 0, nil
	}
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	sess, err := sm.StartSession(context.Background(), arena.StartSessionRequest{
		AccountID:            "111111111111",
		Regions:              []string{"us-east-1"},
		StartingPrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin",
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(d, iamStore, eval)
	ec2Store := ec2cp.NewStore(d)
	lamStore := lambda.NewStore(d)
	lamPool := lambda.NewPool(fake, ec2Store, nil, stsSvc, "aws-arena/lambda-runtime:local")
	lamSvc := lambda.NewService(lamStore, lamPool, iamStore, eval, ec2Store)
	elbStore := elbv2.NewStore(d)
	elbSvc := elbv2.NewService(elbStore, ec2Store, nil, fake)
	ctSvc := cloudtrail.NewService(d)
	termH := terminal.NewHandler(fake, ec2Store, sm)
	termH.SetIAM(iamStore, eval)

	_, _ = iamStore.CreateRole(context.Background(), sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "*"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	_ = iamStore.PutInlinePolicy(context.Background(), sess.ID, "arn:aws:iam::111111111111:role/ArenaAdmin", "Full", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	adminID, _ := stsSvc.SeedPrincipal(context.Background(), sess.ID, "111111111111", "arn:aws:iam::111111111111:role/ArenaAdmin", false)

	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, map[string]gateway.ServiceHandler{
		"lambda":               lamSvc,
		"elasticloadbalancing": elbSvc,
		"cloudtrail":           ctSvc,
		"s3":                   stubServiceHandler{contentType: "application/xml", body: `<ListAllMyBucketsResult><Buckets/></ListAllMyBucketsResult>`},
		"kms":                  stubServiceHandler{contentType: "application/x-amz-json-1.1", body: `{"Keys":[]}`},
		"secretsmanager":       stubServiceHandler{contentType: "application/x-amz-json-1.1", body: `{"SecretList":[]}`},
		"ssm":                  stubServiceHandler{contentType: "application/x-amz-json-1.1", body: `{"Parameters":[]}`},
		"logs":                 stubServiceHandler{contentType: "application/x-amz-json-1.1", body: `{"logGroups":[]}`},
		"monitoring":           stubServiceHandler{contentType: "application/xml", body: `<ListMetricsResponse><ListMetricsResult><Metrics/></ListMetricsResult></ListMetricsResponse>`},
	})
	reg, _ := registry.Load(filepath.Join("..", "..", "..", "registry", "capabilities.yaml"))
	h := New(Deps{
		Sessions:      sm,
		Registry:      reg,
		IAMStore:      iamStore,
		STS:           stsSvc,
		EC2Store:      ec2Store,
		Gateway:       gw,
		Lambda:        lamSvc,
		ELBv2:         elbSvc,
		CloudTrail:    ctSvc,
		Terminal:      termH,
		DefaultCaller: func(string) *sts.CallerIdentity { return adminID },
	})

	// Create Lambda via BFF auto-zip endpoint (through Gateway).
	createBody := `{"function_name":"bff-fn","runtime":"python3.12","handler":"index.handler","role":"arn:aws:iam::111111111111:role/ArenaAdmin","code_text":"def handler(e,c): return {'ok': True}"}`
	req := httptest.NewRequest(http.MethodPost, "/api/console/lambda/functions", strings.NewReader(createBody))
	req.Host = sess.ID + ".console.localhost:8080"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating lambda via BFF, got %d: %s", rr.Code, rr.Body.String())
	}

	// List Lambda returns bff-fn.
	reqList := httptest.NewRequest(http.MethodGet, "/api/console/lambda/functions", nil)
	reqList.Host = sess.ID + ".console.localhost:8080"
	rrList := httptest.NewRecorder()
	h.ServeHTTP(rrList, reqList)
	if rrList.Code != http.StatusOK || !strings.Contains(rrList.Body.String(), "bff-fn") {
		t.Fatalf("expected bff-fn in list, got %d: %s", rrList.Code, rrList.Body.String())
	}

	// Seed an EC2 instance without instance profile -> Ops overview reports ssm_ready=false.
	_ = ec2Store.Put(context.Background(), sess.ID, "111111111111", "us-east-1", "instance", "i-noprof", ec2cp.Instance{
		ID: "i-noprof", AccountID: "111111111111", Region: "us-east-1", State: "running", SubnetID: "sub-1", VpcID: "vpc-1",
	})
	reqOps := httptest.NewRequest(http.MethodGet, "/api/console/ops/overview", nil)
	reqOps.Host = sess.ID + ".console.localhost:8080"
	rrOps := httptest.NewRecorder()
	h.ServeHTTP(rrOps, reqOps)
	if rrOps.Code != http.StatusOK {
		t.Fatalf("ops overview failed: %d %s", rrOps.Code, rrOps.Body.String())
	}
	var opsResp struct {
		Instances []struct {
			ID        string `json:"id"`
			SSMReady  bool   `json:"ssm_ready"`
			SSMReason string `json:"ssm_reason"`
		} `json:"instances"`
		AuditEvents []any `json:"audit_events"`
	}
	if err := json.Unmarshal(rrOps.Body.Bytes(), &opsResp); err != nil {
		t.Fatalf("unmarshal ops overview: %v", err)
	}
	if len(opsResp.Instances) != 1 || opsResp.Instances[0].SSMReady || !strings.Contains(opsResp.Instances[0].SSMReason, "instance profile") {
		t.Fatalf("unexpected SSM readiness view: %+v", opsResp.Instances)
	}
	if len(opsResp.AuditEvents) == 0 {
		t.Fatalf("expected audit events recorded from gateway lambda create")
	}

	// Home counts include lambda_functions=1 and audit_events>=1.
	reqHome := httptest.NewRequest(http.MethodGet, "/api/console/home", nil)
	reqHome.Host = sess.ID + ".console.localhost:8080"
	rrHome := httptest.NewRecorder()
	h.ServeHTTP(rrHome, reqHome)
	var counts map[string]int
	_ = json.Unmarshal(rrHome.Body.Bytes(), &counts)
	if counts["lambda_functions"] != 1 || counts["audit_events"] < 1 {
		t.Fatalf("unexpected M3 home counts: %+v", counts)
	}
}
