package bridge

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
)

var secretRotationSteps = []string{"createSecret", "setSecret", "testSecret", "finishSecret"}

func (m *Manager) handleSecretsPostResponse(ev gateway.PostResponseEvent) {
	if ev.Status >= 400 || ev.Operation != "RotateSecret" {
		return
	}
	var req struct {
		SecretId           string `json:"SecretId"`
		RotationLambdaARN  string `json:"RotationLambdaARN"`
		ClientRequestToken string `json:"ClientRequestToken"`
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

	sid, acct, reg := ev.SessionID, ev.AccountID, ev.Region
	lambdaARN := strings.TrimSpace(req.RotationLambdaARN)
	secretID := strings.TrimSpace(req.SecretId)

	m.spawnAsync(sid, func(ctx context.Context) {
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
	})
}
