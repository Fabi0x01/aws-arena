package pipes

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
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestPipesCRUDAndTags(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "pipes.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	svc := NewService(st, nil, nil, nil, nil)
	caller := &sts.CallerIdentity{
		SessionID:    "s1",
		AccountID:    "111111111111",
		PrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin",
	}

	call := func(method, path, op string, body string) (int, string) {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		rr := httptest.NewRecorder()
		ok := svc.HandleAWS(rr, req, &gateway.ParsedRequest{
			Service:   "pipes",
			Operation: op,
			Region:    "us-east-1",
			RawBody:   []byte(body),
		}, caller)
		if !ok {
			t.Fatalf("expected HandleAWS=true for %s %s", method, path)
		}
		return rr.Code, rr.Body.String()
	}

	// Create
	code, resp := call(http.MethodPost, "/v1/pipes/orders-pipe", "CreatePipe", `{
		"Source":"arn:aws:sqs:us-east-1:111111111111:orders",
		"Target":"arn:aws:lambda:us-east-1:111111111111:function:proc",
		"DesiredState":"STOPPED",
		"Tags":{"env":"dev"}
	}`)
	if code != 200 || !strings.Contains(resp, `"orders-pipe"`) {
		t.Fatalf("CreatePipe failed: code=%d resp=%s", code, resp)
	}
	var created map[string]any
	_ = json.Unmarshal([]byte(resp), &created)
	arn := created["Arn"].(string)

	// Start
	code, resp = call(http.MethodPost, "/v1/pipes/orders-pipe/start", "StartPipe", "")
	if code != 200 || !strings.Contains(resp, `"RUNNING"`) {
		t.Fatalf("StartPipe failed: code=%d resp=%s", code, resp)
	}

	// List
	code, resp = call(http.MethodGet, "/v1/pipes?CurrentState=RUNNING", "ListPipes", "")
	if code != 200 || !strings.Contains(resp, `"orders-pipe"`) {
		t.Fatalf("ListPipes failed: code=%d resp=%s", code, resp)
	}

	// Stop
	code, resp = call(http.MethodPost, "/v1/pipes/orders-pipe/stop", "StopPipe", "")
	if code != 200 || !strings.Contains(resp, `"STOPPED"`) {
		t.Fatalf("StopPipe failed: code=%d resp=%s", code, resp)
	}

	// Tag / ListTags / Untag
	call(http.MethodPost, "/tags/"+arn, "TagResource", `{"tags":{"team":"core"}}`)
	code, resp = call(http.MethodGet, "/tags/"+arn, "ListTagsForResource", "")
	if code != 200 || !strings.Contains(resp, `"core"`) {
		t.Fatalf("ListTagsForResource failed: code=%d resp=%s", code, resp)
	}
	call(http.MethodDelete, "/tags/"+arn+"?tagKeys=team", "UntagResource", "")
	code, resp = call(http.MethodGet, "/tags/"+arn, "ListTagsForResource", "")
	if strings.Contains(resp, `"core"`) {
		t.Fatalf("expected tag team removed, got %s", resp)
	}

	// Delete
	code, _ = call(http.MethodDelete, "/v1/pipes/orders-pipe", "DeletePipe", "")
	if code != 200 {
		t.Fatalf("DeletePipe failed: %d", code)
	}
	code, _ = call(http.MethodGet, "/v1/pipes/orders-pipe", "DescribePipe", "")
	if code != 404 {
		t.Fatalf("expected 404 after delete, got %d", code)
	}
}

func TestPipesFilterAndLambdaEnrich(t *testing.T) {
	rec := map[string]any{"eventSource": "aws:sqs", "body": `{"type":"ORDER","total":150}`}
	params := map[string]any{
		"FilterCriteria": map[string]any{
			"Filters": []any{
				map[string]any{"Pattern": `{"body":{"type":["ORDER"],"total":[{"numeric":[">",100]}]}}`},
			},
		},
	}
	if !matchesPipeFilters(params, rec, `{"type":"ORDER","total":150}`) {
		t.Fatalf("expected filter to match")
	}
	if matchesPipeFilters(params, rec, `{"type":"CANCEL","total":10}`) {
		t.Fatalf("expected filter NOT to match")
	}

	svc := NewService(nil, nil, nil, nil, nil)
	svc.SetLambdaInvokerSync(func(_ context.Context, _, _, _, fn string, payload []byte) ([]byte, error) {
		return []byte(`{"enriched":true,"fn":"` + fn + `"}`), nil
	})
	out, err := svc.enrich(context.Background(), nil, &Pipe{
		SessionID:  "s1",
		Enrichment: "arn:aws:lambda:us-east-1:111111111111:function:enricher",
	}, []byte(`[{"a":1}]`))
	if err != nil || !strings.Contains(string(out), `"enricher"`) {
		t.Fatalf("unexpected enrich output: out=%s err=%v", string(out), err)
	}
}
