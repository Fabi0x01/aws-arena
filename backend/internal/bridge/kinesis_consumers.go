package bridge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type kinesisConsumer struct {
	ConsumerName              string  `json:"ConsumerName"`
	ConsumerARN               string  `json:"ConsumerARN"`
	ConsumerStatus            string  `json:"ConsumerStatus"`
	ConsumerCreationTimestamp float64 `json:"ConsumerCreationTimestamp"`
	StreamARN                 string  `json:"-"`
	SessionID                 string  `json:"-"`
	AccountID                 string  `json:"-"`
	Region                    string  `json:"-"`
}

type kinesisConsumerHandler struct {
	mu        sync.Mutex
	consumers map[string]*kinesisConsumer
}

// KinesisConsumersHandler returns a partial Go handler for Kinesis Enhanced Fan-Out
// consumer CRUD (Register/List/Describe/DeregisterStreamConsumer), falling through
// to the emulator for all standard stream/record operations.
func (m *Manager) KinesisConsumersHandler() gateway.ServiceHandler {
	return &kinesisConsumerHandler{consumers: make(map[string]*kinesisConsumer)}
}

func (h *kinesisConsumerHandler) HandleAWS(w http.ResponseWriter, _ *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || p == nil {
		return false
	}
	sid, acct, reg := caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	switch p.Operation {
	case "RegisterStreamConsumer":
		var req struct {
			StreamARN    string `json:"StreamARN"`
			ConsumerName string `json:"ConsumerName"`
		}
		if json.Unmarshal(p.RawBody, &req) != nil || strings.TrimSpace(req.StreamARN) == "" || strings.TrimSpace(req.ConsumerName) == "" {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidArgumentException", "message": "StreamARN and ConsumerName are required"})
			return true
		}
		now := float64(time.Now().UTC().Unix())
		c := &kinesisConsumer{
			ConsumerName:              req.ConsumerName,
			ConsumerARN:               fmt.Sprintf("%s/consumer/%s:%d", req.StreamARN, req.ConsumerName, time.Now().UTC().Unix()),
			ConsumerStatus:            "ACTIVE",
			ConsumerCreationTimestamp: now,
			StreamARN:                 req.StreamARN,
			SessionID:                 sid,
			AccountID:                 acct,
			Region:                    reg,
		}
		h.mu.Lock()
		h.consumers[sid+"|"+c.ConsumerARN] = c
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{"Consumer": c})
		return true

	case "ListStreamConsumers":
		var req struct {
			StreamARN string `json:"StreamARN"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		h.mu.Lock()
		out := make([]kinesisConsumer, 0)
		for _, c := range h.consumers {
			if c.SessionID == sid && c.AccountID == acct && (req.StreamARN == "" || c.StreamARN == req.StreamARN) {
				out = append(out, *c)
			}
		}
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{"Consumers": out})
		return true

	case "DescribeStreamConsumer":
		var req struct {
			StreamARN    string `json:"StreamARN"`
			ConsumerName string `json:"ConsumerName"`
			ConsumerARN  string `json:"ConsumerARN"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		h.mu.Lock()
		var found *kinesisConsumer
		for _, c := range h.consumers {
			if c.SessionID == sid && c.AccountID == acct &&
				((req.ConsumerARN != "" && c.ConsumerARN == req.ConsumerARN) ||
					(req.StreamARN == c.StreamARN && req.ConsumerName == c.ConsumerName)) {
				cp := *c
				found = &cp
				break
			}
		}
		h.mu.Unlock()
		if found == nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"__type": "ResourceNotFoundException", "message": "Consumer not found"})
			return true
		}
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ConsumerDescription": found})
		return true

	case "DeregisterStreamConsumer":
		var req struct {
			StreamARN    string `json:"StreamARN"`
			ConsumerName string `json:"ConsumerName"`
			ConsumerARN  string `json:"ConsumerARN"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		h.mu.Lock()
		for k, c := range h.consumers {
			if c.SessionID == sid && c.AccountID == acct &&
				((req.ConsumerARN != "" && c.ConsumerARN == req.ConsumerARN) ||
					(req.StreamARN == c.StreamARN && req.ConsumerName == c.ConsumerName)) {
				delete(h.consumers, k)
				break
			}
		}
		h.mu.Unlock()
		writeBridgeJSON(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}
