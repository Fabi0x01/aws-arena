package bridge

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type sqsMoveTask struct {
	TaskHandle                       string `json:"TaskHandle"`
	SourceArn                        string `json:"SourceArn"`
	DestinationArn                   string `json:"DestinationArn"`
	Status                           string `json:"Status"`
	ApproximateNumberOfMessagesMoved int64  `json:"ApproximateNumberOfMessagesMoved"`
	StartedTimestamp                 int64  `json:"StartedTimestamp"`
	SessionID                        string `json:"-"`
	AccountID                        string `json:"-"`
	Region                           string `json:"-"`
}

type sqsRedriveHandler struct {
	m     *Manager
	mu    sync.Mutex
	tasks map[string]*sqsMoveTask
}

// SQSRedriveHandler returns a partial Go gateway.ServiceHandler implementing
// StartMessageMoveTask, ListMessageMoveTasks, and CancelMessageMoveTask while
// falling through to the emulator for all standard SQS operations.
func (m *Manager) SQSRedriveHandler() gateway.ServiceHandler {
	return &sqsRedriveHandler{m: m, tasks: make(map[string]*sqsMoveTask)}
}

func sqsQueueNameFromARN(arn string) string {
	parts := strings.Split(arn, ":")
	if len(parts) < 6 {
		return arn
	}
	return parts[5]
}

func (h *sqsRedriveHandler) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || p == nil {
		return false
	}
	switch p.Operation {
	case "StartMessageMoveTask":
		var req struct {
			SourceArn      string `json:"SourceArn"`
			DestinationArn string `json:"DestinationArn"`
		}
		if json.Unmarshal(p.RawBody, &req) != nil {
			_ = r.ParseForm()
			req.SourceArn = r.FormValue("SourceArn")
			req.DestinationArn = r.FormValue("DestinationArn")
		}
		if strings.TrimSpace(req.SourceArn) == "" {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidParameterValue", "message": "SourceArn is required"})
			return true
		}
		task := &sqsMoveTask{
			TaskHandle:       "move-" + newEventID(),
			SourceArn:        req.SourceArn,
			DestinationArn:   req.DestinationArn,
			Status:           "RUNNING",
			StartedTimestamp: time.Now().UTC().UnixMilli(),
			SessionID:        caller.SessionID,
			AccountID:        caller.AccountID,
			Region:           p.Region,
		}
		h.mu.Lock()
		h.tasks[task.TaskHandle] = task
		h.mu.Unlock()
		moved := h.runMove(r.Context(), task)
		h.mu.Lock()
		task.ApproximateNumberOfMessagesMoved = moved
		if task.Status == "RUNNING" {
			task.Status = "COMPLETED"
		}
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{"TaskHandle": task.TaskHandle})
		return true

	case "ListMessageMoveTasks":
		var req struct {
			SourceArn string `json:"SourceArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		h.mu.Lock()
		var out []sqsMoveTask
		for _, t := range h.tasks {
			if t.SessionID == caller.SessionID && t.AccountID == caller.AccountID && (req.SourceArn == "" || t.SourceArn == req.SourceArn) {
				out = append(out, *t)
			}
		}
		h.mu.Unlock()
		if out == nil {
			out = []sqsMoveTask{}
		}
		writeBridgeJSON(w, http.StatusOK, map[string]any{"Results": out})
		return true

	case "CancelMessageMoveTask":
		var req struct {
			TaskHandle string `json:"TaskHandle"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		h.mu.Lock()
		t, ok := h.tasks[req.TaskHandle]
		if ok {
			t.Status = "CANCELLED"
		}
		h.mu.Unlock()
		if !ok {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "ResourceNotFoundException", "message": "Task not found"})
			return true
		}
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ApproximateNumberOfMessagesMoved": t.ApproximateNumberOfMessagesMoved})
		return true
	}
	return false
}

func (h *sqsRedriveHandler) runMove(ctx context.Context, task *sqsMoveTask) int64 {
	if h.m == nil || h.m.gw == nil || task.DestinationArn == "" {
		return 0
	}
	srcName := sqsQueueNameFromARN(task.SourceArn)
	dstName := sqsQueueNameFromARN(task.DestinationArn)
	srcURL := fmt.Sprintf("http://localhost:4566/%s/%s", task.AccountID, srcName)
	dstURL := fmt.Sprintf("http://localhost:4566/%s/%s", task.AccountID, dstName)
	var moved int64
	for i := 0; i < 50; i++ {
		h.mu.Lock()
		cancelled := task.Status == "CANCELLED"
		h.mu.Unlock()
		if cancelled {
			break
		}
		form := url.Values{
			"Action":              {"ReceiveMessage"},
			"QueueUrl":            {srcURL},
			"MaxNumberOfMessages": {"10"},
			"WaitTimeSeconds":     {"0"},
		}
		code, body, err := h.m.callGateway(ctx, task.SessionID, task.AccountID, task.Region, "sqs", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
		}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			break
		}
		var recv struct {
			Messages []struct {
				Body          string `xml:"Body"`
				ReceiptHandle string `xml:"ReceiptHandle"`
			} `xml:"ReceiveMessageResult>Message"`
		}
		if xml.Unmarshal(body, &recv) != nil || len(recv.Messages) == 0 {
			break
		}
		for _, msg := range recv.Messages {
			sendForm := url.Values{
				"Action":      {"SendMessage"},
				"QueueUrl":    {dstURL},
				"MessageBody": {msg.Body},
			}
			sc, _, serr := h.m.callGateway(ctx, task.SessionID, task.AccountID, task.Region, "sqs", http.MethodPost, "/", map[string]string{
				"Content-Type": "application/x-www-form-urlencoded",
			}, []byte(sendForm.Encode()))
			if serr != nil || sc >= 400 {
				continue
			}
			delForm := url.Values{
				"Action":        {"DeleteMessage"},
				"QueueUrl":      {srcURL},
				"ReceiptHandle": {msg.ReceiptHandle},
			}
			_, _, _ = h.m.callGateway(ctx, task.SessionID, task.AccountID, task.Region, "sqs", http.MethodPost, "/", map[string]string{
				"Content-Type": "application/x-www-form-urlencoded",
			}, []byte(delForm.Encode()))
			moved++
		}
	}
	return moved
}

func writeBridgeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
