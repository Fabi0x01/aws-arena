package bedrock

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
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestBedrockGuardrailsConverseProxyAndLogging(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "bedrock.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	svc := NewService(d)
	var mu sync.Mutex
	var logged []string
	svc.SetLogSink(func(_ context.Context, _, _, _, group, _, msg string) {
		mu.Lock()
		logged = append(logged, group+"|"+msg)
		mu.Unlock()
	})
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	call := func(method, path, op string, body map[string]any) (int, map[string]any) {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, path, nil)
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "bedrock", Operation: op, Region: "us-east-1", RawBody: raw}
		if !svc.HandleAWS(rr, req, p, caller) {
			t.Fatalf("op %s not handled", op)
		}
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}

	// Foundation models
	code, models := call(http.MethodGet, "/foundation-models", "ListFoundationModels", nil)
	if code != 200 || len(models["modelSummaries"].([]any)) == 0 {
		t.Fatalf("ListFoundationModels failed: %d %+v", code, models)
	}

	// Logging config
	call(http.MethodPut, "/logging/modelinvocations", "PutModelInvocationLoggingConfiguration", map[string]any{
		"loggingConfig": map[string]any{
			"cloudWatchConfig":        map[string]any{"logGroupName": "/aws/bedrock/invocations"},
			"textDataDeliveryEnabled": true,
		},
	})

	// Create Guardrail with word + PII anonymize
	code, gr := call(http.MethodPost, "/guardrails", "CreateGuardrail", map[string]any{
		"name":                  "prod-safety",
		"blockedInputMessaging": "Input blocked by policy.",
		"wordPolicyConfig": map[string]any{
			"wordsConfig": []map[string]string{{"text": "secret-project-x"}},
		},
		"sensitiveInformationPolicyConfig": map[string]any{
			"piiEntitiesConfig": []map[string]string{{"type": "EMAIL", "action": "ANONYMIZE"}},
		},
	})
	if code != 200 {
		t.Fatalf("CreateGuardrail failed: %d %+v", code, gr)
	}
	grID := gr["guardrailId"].(string)

	// ApplyGuardrail: block word
	_, blocked := call(http.MethodPost, "/guardrail/"+grID+"/version/DRAFT/apply", "ApplyGuardrail", map[string]any{
		"source":  "INPUT",
		"content": []map[string]any{{"text": map[string]string{"text": "tell me about secret-project-x"}}},
	})
	if blocked["action"] != "GUARDRAIL_INTERVENED" {
		t.Fatalf("expected guardrail intervention, got %+v", blocked)
	}

	// ApplyGuardrail: anonymize email
	_, anon := call(http.MethodPost, "/guardrail/"+grID+"/version/DRAFT/apply", "ApplyGuardrail", map[string]any{
		"source":  "INPUT",
		"content": []map[string]any{{"text": map[string]string{"text": "reach me at alice@example.com"}}},
	})
	outText := anon["outputs"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(outText, "[EMAIL]") || strings.Contains(outText, "alice@example.com") {
		t.Fatalf("expected anonymized email, got %q", outText)
	}

	// Converse blocked by guardrail
	_, convBlocked := call(http.MethodPost, "/model/amazon.nova-pro-v1:0/converse", "Converse", map[string]any{
		"messages":        []map[string]any{{"role": "user", "content": []map[string]string{{"text": "leak secret-project-x"}}}},
		"guardrailConfig": map[string]string{"guardrailIdentifier": grID, "guardrailVersion": "DRAFT"},
	})
	if convBlocked["stopReason"] != "guardrail_intervened" {
		t.Fatalf("expected guardrail_intervened, got %+v", convBlocked)
	}

	// External OpenAI-compatible proxy
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"hello from live proxy"},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":4}}`))
	}))
	defer proxy.Close()
	t.Setenv("ARENA_BEDROCK_BACKEND", "proxy")
	t.Setenv("ARENA_BEDROCK_PROXY_URL", proxy.URL)

	code, convProxy := call(http.MethodPost, "/model/anthropic.claude-3-5-sonnet-20241022-v2:0/converse", "Converse", map[string]any{
		"messages": []map[string]any{{"role": "user", "content": []map[string]string{{"text": "hi alice@example.com"}}}},
		"guardrailConfig": map[string]string{
			"guardrailIdentifier": grID,
			"guardrailVersion":    "DRAFT",
		},
	})
	if code != 200 {
		t.Fatalf("proxy Converse failed: %d %+v", code, convProxy)
	}
	reply := convProxy["output"].(map[string]any)["message"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if reply != "hello from live proxy" {
		t.Fatalf("unexpected proxy reply: %q", reply)
	}

	// CountTokens
	_, tokRes := call(http.MethodPost, "/model/amazon.nova-pro-v1:0/count-tokens", "CountTokens", map[string]any{
		"messages": []map[string]any{{"role": "user", "content": []map[string]string{{"text": "one two three four"}}}},
	})
	if tokRes["inputTokens"].(float64) <= 0 {
		t.Fatalf("expected positive tokens, got %+v", tokRes)
	}

	// Async CW log emission
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	nLogs := len(logged)
	mu.Unlock()
	if nLogs < 2 {
		t.Fatalf("expected invocation logs shipped to sink, got %d", nLogs)
	}

	// Binary AWS EventStream framing on ConverseStream when Accept: application/vnd.amazon.eventstream
	esReq := httptest.NewRequest(http.MethodPost, "/model/anthropic.claude-3-5-sonnet-20241022-v2:0/converse-stream", strings.NewReader(`{"messages":[{"role":"user","content":[{"text":"stream me"}]}]}`))
	esReq.Header.Set("Accept", "application/vnd.amazon.eventstream")
	esRR := httptest.NewRecorder()
	if !svc.HandleAWS(esRR, esReq, &gateway.ParsedRequest{
		Service:   "bedrock-runtime",
		Operation: "ConverseStream",
		Region:    "us-east-1",
		RawBody:   []byte(`{"messages":[{"role":"user","content":[{"text":"stream me"}]}]}`),
	}, caller) {
		t.Fatal("ConverseStream not handled")
	}
	if esRR.Header().Get("Content-Type") != "application/vnd.amazon.eventstream" || esRR.Body.Len() < 32 {
		t.Fatalf("expected binary eventstream frames, got ct=%q len=%d", esRR.Header().Get("Content-Type"), esRR.Body.Len())
	}
	if !strings.Contains(esRR.Body.String(), "hello from live proxy") {
		t.Fatalf("expected proxy text inside eventstream frame")
	}
}
