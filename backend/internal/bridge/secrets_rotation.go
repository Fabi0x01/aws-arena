package bridge

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
)

var secretRotationSteps = []string{"createSecret", "setSecret", "testSecret", "finishSecret"}

type rotationSchedule struct {
	SessionID   string
	AccountID   string
	Region      string
	SecretID    string
	LambdaARN   string
	Interval    time.Duration
	NextRun     time.Time
}

var (
	rotSchedMu sync.Mutex
	rotScheds  = make(map[string]rotationSchedule)
)

func rotSchedKey(sid, acct, reg, secretID string) string {
	return sid + "|" + acct + "|" + reg + "|" + secretID
}

// StartSecretsRotationTicker starts a background ticker triggering scheduled secret rotations.
func (m *Manager) StartSecretsRotationTicker(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = time.Minute
	}
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				m.TriggerDueRotations(ctx, now)
			}
		}
	}()
}

// TriggerDueRotations invokes the 4-step rotation Lambda sequence for all due schedules.
func (m *Manager) TriggerDueRotations(ctx context.Context, now time.Time) int {
	var due []rotationSchedule
	rotSchedMu.Lock()
	for k, sc := range rotScheds {
		if !now.Before(sc.NextRun) {
			due = append(due, sc)
			sc.NextRun = now.Add(sc.Interval)
			rotScheds[k] = sc
		}
	}
	rotSchedMu.Unlock()
	for _, sc := range due {
		m.runSecretRotation(ctx, sc.SessionID, sc.AccountID, sc.Region, sc.SecretID, sc.LambdaARN, newEventID())
	}
	return len(due)
}

func (m *Manager) runSecretRotation(ctx context.Context, sid, acct, reg, secretID, lambdaARN, token string) {
	if m.lambdaInvokerSync == nil {
		return
	}
	if lambdaARN == "" {
		descReq, _ := json.Marshal(map[string]string{"SecretId": secretID})
		code, body, err := m.callGateway(ctx, sid, acct, reg, "secretsmanager", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "secretsmanager.DescribeSecret",
		}, descReq)
		if err != nil || code >= 400 {
			log.Printf("bridge secrets rotation: DescribeSecret(%s) failed: code=%d err=%v", secretID, code, err)
			return
		}
		var desc struct {
			RotationLambdaARN string `json:"RotationLambdaARN"`
		}
		if json.Unmarshal(body, &desc) == nil {
			lambdaARN = strings.TrimSpace(desc.RotationLambdaARN)
		}
	}
	if lambdaARN == "" {
		return
	}
	fnReg, fnAcct, fnName, ok := parseLambdaARN(lambdaARN)
	if !ok {
		log.Printf("bridge secrets rotation: invalid RotationLambdaARN %q for %s", lambdaARN, secretID)
		return
	}
	if m.lambdaPolicy == nil || !m.lambdaPolicy(ctx, sid, fnAcct, fnReg, lambdaARN, "secretsmanager.amazonaws.com", secretID, acct) {
		log.Printf("bridge secrets rotation: denied invoking %s for secret %s (missing/invalid resource policy)", lambdaARN, secretID)
		return
	}
	for _, step := range secretRotationSteps {
		payload, _ := json.Marshal(map[string]string{
			"Step":               step,
			"SecretId":           secretID,
			"ClientRequestToken": token,
		})
		if _, err := m.lambdaInvokerSync(ctx, sid, fnAcct, fnReg, fnName, payload); err != nil {
			log.Printf("bridge secrets rotation: step %s failed for %s (%s): %v", step, secretID, lambdaARN, err)
			return
		}
		m.notifyStateChange(sid, fnAcct, fnReg, "lambda", "Invoke")
	}
}

func (m *Manager) handleSecretsPostResponse(ev gateway.PostResponseEvent) {
	if ev.Status >= 400 {
		return
	}
	sid, acct, reg := ev.SessionID, ev.AccountID, ev.Region
	if ev.Operation == "CancelRotateSecret" || ev.Operation == "DeleteSecret" {
		var req struct {
			SecretId string `json:"SecretId"`
		}
		if json.Unmarshal(ev.ReqBody, &req) == nil && strings.TrimSpace(req.SecretId) != "" {
			rotSchedMu.Lock()
			delete(rotScheds, rotSchedKey(sid, acct, reg, strings.TrimSpace(req.SecretId)))
			rotSchedMu.Unlock()
		}
		return
	}
	if ev.Operation != "RotateSecret" {
		return
	}
	var req struct {
		SecretId           string `json:"SecretId"`
		RotationLambdaARN  string `json:"RotationLambdaARN"`
		ClientRequestToken string `json:"ClientRequestToken"`
		RotationRules      *struct {
			AutomaticallyAfterDays int    `json:"AutomaticallyAfterDays"`
			ScheduleExpression     string `json:"ScheduleExpression"`
		} `json:"RotationRules"`
	}
	if json.Unmarshal(ev.ReqBody, &req) != nil || strings.TrimSpace(req.SecretId) == "" {
		return
	}
	token := strings.TrimSpace(req.ClientRequestToken)
	if token == "" && len(ev.RespBody) > 0 {
		var resp struct {
			VersionId string `json:"VersionId"`
		}
		if json.Unmarshal(ev.RespBody, &resp) == nil {
			token = strings.TrimSpace(resp.VersionId)
		}
	}
	if token == "" {
		token = newEventID()
	}

	lambdaARN := strings.TrimSpace(req.RotationLambdaARN)
	secretID := strings.TrimSpace(req.SecretId)

	if req.RotationRules != nil && (req.RotationRules.AutomaticallyAfterDays > 0 || req.RotationRules.ScheduleExpression != "") {
		days := req.RotationRules.AutomaticallyAfterDays
		if days <= 0 {
			days = 30
		}
		interval := time.Duration(days) * 24 * time.Hour
		rotSchedMu.Lock()
		rotScheds[rotSchedKey(sid, acct, reg, secretID)] = rotationSchedule{
			SessionID: sid, AccountID: acct, Region: reg,
			SecretID: secretID, LambdaARN: lambdaARN,
			Interval: interval, NextRun: time.Now().UTC().Add(interval),
		}
		rotSchedMu.Unlock()
	}

	m.spawnAsync(sid, func(ctx context.Context) {
		m.runSecretRotation(ctx, sid, acct, reg, secretID, lambdaARN, token)
	})
}
