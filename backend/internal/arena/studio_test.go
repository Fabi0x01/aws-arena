package arena

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeLLM struct {
	replies []string
	idx     int
}

func (f *fakeLLM) Generate(_ context.Context, _, _ string) (string, error) {
	if f.idx >= len(f.replies) {
		return f.replies[len(f.replies)-1], nil
	}
	r := f.replies[f.idx]
	f.idx++
	return r, nil
}

func TestStudioBaseURLSSRFValidation(t *testing.T) {
	if err := ValidateLLMBaseURL("https://api.example.com/v1"); err != nil {
		t.Fatalf("expected valid https base URL accepted, got %v", err)
	}
	for _, bad := range []string{
		"file:///etc/passwd",
		"http://169.254.169.254/latest/meta-data",
		"http://127.0.0.1:4566/v1",
		"http://localhost:8080/v1",
		"http://127.0.0.1:4568/",
		"http://2852039166/latest/meta-data",
		"http://0xa9fea9fe/latest/meta-data",
		"http://0251.0376.0251.0376/latest/meta-data",
		"http://metadata.google.internal./computeMetadata/v1",
		"http://[fd00:ec2::254]/latest/meta-data",
		"http://10.0.0.1/v1",
		"https://api.example.com:5000/v2",
		"https://user:pass@api.example.com/v1",
		"https://api.example.com/v1?foo=bar",
		"https://api.example.com/v1#frag",
	} {
		if err := ValidateLLMBaseURL(bad); err == nil {
			t.Fatalf("expected base_url %q rejected", bad)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGeminiHeaderKeyAndSanitizedErrorsAndRedirectBlock(t *testing.T) {
	secret := "AIza-SUPER-SECRET-TEST-KEY"
	var gotKeyHeader string
	var gotRawQuery string
	p := &httpLLMProvider{
		kind:   "gemini",
		apiKey: secret,
		client: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				gotKeyHeader = r.Header.Get("x-goog-api-key")
				gotRawQuery = r.URL.RawQuery
				return nil, &http.ProtocolError{ErrorString: "transport boom " + secret}
			}),
		},
	}
	_, err := p.Generate(context.Background(), "sys", "usr")
	if err == nil {
		t.Fatalf("expected error")
	}
	if gotKeyHeader != secret || gotRawQuery != "" {
		t.Fatalf("expected Gemini key in x-goog-api-key header with empty query, got header=%q query=%q", gotKeyHeader, gotRawQuery)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("sanitized error leaked API key: %v", err)
	}

	// openai-compatible requires explicit base_url.
	if _, err := NewLLMProvider(StudioGenerateRequest{Provider: "openai-compatible"}); err == nil {
		t.Fatalf("expected openai-compatible without base_url rejected")
	}

	// Redirect responses (307) must be rejected instead of followed.
	redirClient := &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusTemporaryRedirect,
				Header:     http.Header{"Location": {"http://169.254.169.254/latest/meta-data"}},
				Body:       http.NoBody,
			}, nil
		}),
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, _ := http.NewRequest(http.MethodPost, "https://api.example.com/v1/chat/completions", nil)
	if _, err := doLLMRequest(redirClient, req, func(b []byte) (string, error) { return string(b), nil }); err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("expected redirect rejected, got %v", err)
	}
}

func TestStudioAutoRepairAndOfflineTemplateAndStores(t *testing.T) {
	reg := loadTestRegistry(t, `version: 1
services:
  - id: ec2
    display_name: EC2
    protocol: query
    tier: go-authoritative
    operations:
      - { name: CreateVpc, tier: go-authoritative, verified: true, check_types: [aws_resource_assert] }
      - { name: CreateSubnet, tier: go-authoritative, verified: true, check_types: [aws_resource_assert] }
      - { name: CreateRouteTable, tier: go-authoritative, verified: true, check_types: [aws_resource_assert] }
      - { name: CreateSecurityGroup, tier: go-authoritative, verified: true, check_types: [aws_resource_assert] }
      - { name: AuthorizeSecurityGroupIngress, tier: go-authoritative, verified: true, check_types: [aws_resource_assert] }
      - { name: CreateVpcEndpoint, tier: go-authoritative, verified: true, check_types: [aws_resource_assert] }
  - id: iam
    display_name: IAM
    protocol: query
    tier: go-authoritative
    operations:
      - { name: CreateRole, tier: go-authoritative, verified: true, check_types: [aws_resource_assert] }
      - { name: PutRolePolicy, tier: go-authoritative, verified: true, check_types: [aws_resource_assert] }
      - { name: DeleteRolePolicy, tier: go-authoritative, verified: true, check_types: [aws_resource_assert] }
`)

	// Fake LLM returns invalid YAML first, valid YAML second -> auto-repair succeeds on attempt 2.
	validYAML := "```yaml\nid: ai-fixed\ntitle: Fixed Lab\ndomain: Networking\ndifficulty: easy\nbriefing: Fix it\nsetup_steps:\n  - id: s1\n    type: aws.call\n    service: ec2\n    action: CreateVpc\nsolution_steps:\n  - id: f1\n    type: aws.call\n    service: ec2\n    action: AuthorizeSecurityGroupIngress\nchecks:\n  - id: c1\n    label: ok\n    type: aws_resource_assert\n    params: { kind: sg }\n```"
	llm := &fakeLLM{replies: []string{"id: BAD_ID\ntitle: broken", validYAML}}
	res, err := GenerateAndValidateScenario(context.Background(), llm, reg, nil, nil, StudioGenerateRequest{
		Prompt: "Fix VPC SG", Domain: "Networking", Difficulty: "easy",
	})
	if err != nil {
		t.Fatalf("GenerateAndValidateScenario: %v", err)
	}
	if res.Attempts != 2 || len(res.Errors) != 0 || res.Envelope.ID != "ai-fixed" {
		t.Fatalf("expected auto-repair on attempt 2 with 0 errors, got attempts=%d errs=%v id=%q", res.Attempts, res.Errors, res.Envelope.ID)
	}

	// Offline template generates valid YAML for all 3 branches.
	for _, dom := range []string{"Networking", "Security", "Serverless"} {
		raw := generateOfflineTemplate(StudioGenerateRequest{Domain: dom, Prompt: "Lab " + dom})
		env, err := ParseScenarioYAML([]byte(raw), "ai-studio")
		if err != nil {
			t.Fatalf("offline %s parse failed: %v", dom, err)
		}
		if errs := ValidateScenarioEnvelope(env, reg); len(errs) > 0 {
			t.Fatalf("offline %s validation failed: %v", dom, errs)
		}
	}

	// CustomScenarioStore + API CRUD + ProgressStore.
	sm, d := newTestSM(t)
	cs := NewCustomScenarioStore(d)
	ps := NewProgressStore(d)
	h := NewAPIHandlerWithOptions(sm, []ScenarioEnvelope{{
		ID: "curated-1", Title: "Curated", Domain: "Networking", Difficulty: "easy", Briefing: "b",
		SetupSteps:    []ActionStep{{ID: "s", Type: "aws.call", Service: "ec2", Action: "CreateVpc"}},
		SolutionSteps: []ActionStep{{ID: "f", Type: "aws.call", Service: "ec2", Action: "AuthorizeSecurityGroupIngress"}},
		Checks:        []CheckSpec{{ID: "c", Label: "c", Type: "aws_resource_assert"}},
	}}, nil, APIOptions{Registry: reg, CustomStore: cs, Progress: ps})

	// Save custom scenario via API.
	saveBody, _ := json.Marshal(map[string]any{"yaml_text": stripYAMLCodeFences(validYAML), "source": "ai-studio"})
	rrSave := httptest.NewRecorder()
	saveReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/arena/studio/scenarios", bytes.NewReader(saveBody))
	saveReq.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rrSave, saveReq)
	if rrSave.Code != http.StatusCreated {
		t.Fatalf("save custom scenario expected 201, got %d: %s", rrSave.Code, rrSave.Body.String())
	}

	// Cannot overwrite or delete curated scenario.
	curBody, _ := json.Marshal(map[string]any{"yaml_text": strings.ReplaceAll(stripYAMLCodeFences(validYAML), "ai-fixed", "curated-1")})
	rrCur := httptest.NewRecorder()
	curReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/arena/studio/scenarios", bytes.NewReader(curBody))
	curReq.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rrCur, curReq)
	if rrCur.Code != http.StatusConflict {
		t.Fatalf("expected 409 overwriting curated scenario, got %d", rrCur.Code)
	}
	rrDelCur := httptest.NewRecorder()
	h.ServeHTTP(rrDelCur, httptest.NewRequest(http.MethodDelete, "http://127.0.0.1:8080/api/arena/studio/scenarios/curated-1", nil))
	if rrDelCur.Code != http.StatusForbidden {
		t.Fatalf("expected 403 deleting curated scenario, got %d", rrDelCur.Code)
	}

	// Record progress and verify GET /api/arena/scenarios includes custom + solved_ids.
	_ = ps.RecordCheck(context.Background(), "s1", "curated-1", []CheckResult{{ID: "c", Status: "PASS"}}, true)
	rrList := httptest.NewRecorder()
	h.ServeHTTP(rrList, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/arena/scenarios", nil))
	if !strings.Contains(rrList.Body.String(), `"ai-fixed"`) || !strings.Contains(rrList.Body.String(), `"solved_ids":["curated-1"]`) {
		t.Fatalf("unexpected scenarios list: %s", rrList.Body.String())
	}

	// Delete custom scenario succeeds.
	rrDel := httptest.NewRecorder()
	h.ServeHTTP(rrDel, httptest.NewRequest(http.MethodDelete, "http://127.0.0.1:8080/api/arena/studio/scenarios/ai-fixed", nil))
	if rrDel.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting custom scenario, got %d %s", rrDel.Code, rrDel.Body.String())
	}
}
