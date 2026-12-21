package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSQSProxyPreservesRealAccountAndRewritesFallbackResponse(t *testing.T) {
	var seenReqBody string
	var seenAuth string
	emu := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		seenReqBody = string(raw)
		seenAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		switch r.Header.Get("X-Amz-Target") {
		case "AmazonSQS.CreateQueue":
			_, _ = io.WriteString(w, `{"QueueUrl":"http://127.0.0.1:4566/000000000000/m20-queue"}`)
		case "AmazonSQS.GetQueueAttributes":
			if !strings.Contains(seenReqBody, "/111111111111/m20-queue") {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"__type":"AWS.SimpleQueueService.NonExistentQueue"}`)
				return
			}
			_, _ = io.WriteString(w, `{"Attributes":{"QueueArn":"arn:aws:sqs:us-east-1:111111111111:m20-queue"}}`)
		default:
			_, _ = io.WriteString(w, `{"Path":"/000000000000/keep-me"}`)
		}
	}))
	defer emu.Close()

	gw, _, sess, _, _, _ := setupTestGateway(t)
	gw.emu.SetBaseURL(sess.ID, emu.URL)

	// 1. Defensive response rewrite: any fallback /000000000000/ in SQS QueueUrl is mapped to /111111111111/.
	body := []byte(`{"QueueName":"m20-queue"}`)
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/x-amz-json-1.0")
	req.Header.Set("X-Amz-Target", "AmazonSQS.CreateQueue")
	rec := httptest.NewRecorder()
	gw.proxyToEmulator(rec, req, &ParsedRequest{Service: "sqs", Region: "us-east-1", RawBody: body}, sess.ID, "111111111111", body, false)
	if !strings.Contains(rec.Body.String(), "/111111111111/m20-queue") {
		t.Fatalf("expected SQS QueueUrl rewritten to 111111111111, got: %s", rec.Body.String())
	}
	if !strings.Contains(seenAuth, "Credential=111111111111/") {
		t.Fatalf("expected request signed with 12-digit account ID 111111111111, got: %s", seenAuth)
	}

	// 2. Outgoing SQS request QueueUrl MUST preserve real 12-digit account ID for Floci.
	attrBody := []byte(`{"QueueUrl":"http://127.0.0.1:4566/111111111111/m20-queue","AttributeNames":["QueueArn"]}`)
	attrReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(attrBody)))
	attrReq.Header.Set("Content-Type", "application/x-amz-json-1.0")
	attrReq.Header.Set("X-Amz-Target", "AmazonSQS.GetQueueAttributes")
	attrRec := httptest.NewRecorder()
	gw.proxyToEmulator(attrRec, attrReq, &ParsedRequest{Service: "sqs", Region: "us-east-1", RawBody: attrBody}, sess.ID, "111111111111", attrBody, false)
	if attrRec.Code != http.StatusOK || !strings.Contains(attrRec.Body.String(), "arn:aws:sqs:us-east-1:111111111111:m20-queue") {
		t.Fatalf("expected GetQueueAttributes 200 with real QueueArn, got %d: %s (floci saw %s)", attrRec.Code, attrRec.Body.String(), seenReqBody)
	}

	// 3. Non-SQS response slash path /000000000000/ MUST be preserved.
	body2 := []byte(`{}`)
	req2 := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body2)))
	req2.Header.Set("Content-Type", "application/x-amz-json-1.0")
	rec2 := httptest.NewRecorder()
	gw.proxyToEmulator(rec2, req2, &ParsedRequest{Service: "ssm", Region: "us-east-1", RawBody: body2}, sess.ID, "111111111111", body2, false)
	if !strings.Contains(rec2.Body.String(), "/000000000000/keep-me") {
		t.Fatalf("expected non-SQS slash path preserved, got: %s", rec2.Body.String())
	}
}
