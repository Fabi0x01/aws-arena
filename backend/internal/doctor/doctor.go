package doctor

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
)

type statusError struct {
	code int
	msg  string
}

func (e statusError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.code, e.msg)
}

func errStatus(code int, msg string) error {
	return statusError{code: code, msg: msg}
}

type Check struct {
	Name string
	Fn   func(ctx context.Context) error
}

type Result struct {
	Name   string `json:"name"`
	Status string `json:"status"` // PASS | FAIL
	Error  string `json:"error,omitempty"`
}

type Report struct {
	AllPassed bool     `json:"all_passed"`
	Results   []Result `json:"results"`
}

func RunChecks(ctx context.Context, checks []Check) *Report {
	rep := &Report{AllPassed: true, Results: make([]Result, 0, len(checks))}
	for _, c := range checks {
		err := c.Fn(ctx)
		if err != nil {
			rep.AllPassed = false
			rep.Results = append(rep.Results, Result{Name: c.Name, Status: "FAIL", Error: err.Error()})
		} else {
			rep.Results = append(rep.Results, Result{Name: c.Name, Status: "PASS"})
		}
	}
	return rep
}

// VerifyEmulator boots a temporary hardened Floci container, executes live smoke assertions
// across core and Floci-delegated services plus multi-account isolation, and tears it down.
func VerifyEmulator(ctx context.Context, emu *emulator.Manager, _ *registry.Registry) (*Report, error) {
	sid := fmt.Sprintf("doctor-%d", time.Now().Unix())
	region := "us-east-1"
	inst, err := emu.Start(ctx, sid, "111111111111", region)
	if err != nil {
		return nil, err
	}
	defer func() { _ = emu.StopSession(context.Background(), sid) }()

	client := &http.Client{Timeout: 15 * time.Second}

	doAs := func(accountID, service, method, path string, headers map[string]string, body []byte) (int, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(inst.BaseURL, "/")+path, bytes.NewReader(body))
		if err != nil {
			return 0, nil, err
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		gateway.SignRequestV4(req, body, accountID, emulator.DefaultFlociSecret, region, service, time.Now().UTC())
		resp, err := client.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		return resp.StatusCode, b, err
	}
	do := func(service, method, path string, headers map[string]string, body []byte) (int, []byte, error) {
		return doAs("111111111111", service, method, path, headers, body)
	}

	bucket := "/arena-doctor-smoke"
	var keyID, cipherB64, queueURL, receiptHandle string
	jsonHdr := func(target string, ver string) map[string]string {
		return map[string]string{
			"X-Amz-Target": target,
			"Content-Type": "application/x-amz-json-" + ver,
		}
	}
	kmsHdr := func(op string) map[string]string { return jsonHdr("TrentService."+op, "1.1") }
	ddbHdr := func(op string) map[string]string { return jsonHdr("DynamoDB_20120810."+op, "1.0") }
	sqsHdr := func(op string) map[string]string { return jsonHdr("AmazonSQS."+op, "1.0") }
	smHdr := func(op string) map[string]string { return jsonHdr("secretsmanager."+op, "1.1") }
	cfgHdr := func(op string) map[string]string { return jsonHdr("StarlingDoveService."+op, "1.1") }
	nfwHdr := func(op string) map[string]string { return jsonHdr("NetworkFirewall_20201112."+op, "1.0") }
	dmsHdr := func(op string) map[string]string { return jsonHdr("AmazonDMSv20160101."+op, "1.1") }

	checks := []Check{
		{Name: "floci:Health", Fn: func(context.Context) error {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(inst.BaseURL, "/")+"/_floci/health", nil)
			if err != nil {
				return err
			}
			resp, err := client.Do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `"UP"`) {
				return errStatus(resp.StatusCode, string(b))
			}
			return nil
		}},
		{Name: "s3:CreateBucket", Fn: func(context.Context) error {
			code, b, err := do("s3", http.MethodPut, bucket, nil, nil)
			if err != nil || code >= 300 {
				return errStatus(code, string(b)+fmt.Sprint(err))
			}
			return nil
		}},
		{Name: "s3:PutObject", Fn: func(context.Context) error {
			code, b, err := do("s3", http.MethodPut, bucket+"/hello.txt", nil, []byte("aws-arena-ok"))
			if err != nil || code >= 300 {
				return errStatus(code, string(b)+fmt.Sprint(err))
			}
			return nil
		}},
		{Name: "s3:GetObject", Fn: func(context.Context) error {
			code, b, err := do("s3", http.MethodGet, bucket+"/hello.txt", nil, nil)
			if err != nil || code >= 300 || string(b) != "aws-arena-ok" {
				return errStatus(code, string(b))
			}
			return nil
		}},
		{Name: "s3:DeleteBucket", Fn: func(context.Context) error {
			_, _, _ = do("s3", http.MethodDelete, bucket+"/hello.txt", nil, nil)
			code, b, err := do("s3", http.MethodDelete, bucket, nil, nil)
			if err != nil || code >= 300 {
				return errStatus(code, string(b))
			}
			return nil
		}},
		{Name: "kms:CreateKey", Fn: func(context.Context) error {
			code, b, err := do("kms", http.MethodPost, "/", kmsHdr("CreateKey"), []byte(`{}`))
			if err != nil || code >= 300 {
				return errStatus(code, string(b))
			}
			var out struct {
				KeyMetadata struct {
					KeyId string `json:"KeyId"`
				} `json:"KeyMetadata"`
			}
			if err := json.Unmarshal(b, &out); err != nil || out.KeyMetadata.KeyId == "" {
				return errStatus(code, "missing KeyId: "+string(b))
			}
			keyID = out.KeyMetadata.KeyId
			return nil
		}},
		{Name: "kms:Encrypt", Fn: func(context.Context) error {
			pt := base64.StdEncoding.EncodeToString([]byte("secret-payload"))
			payload, _ := json.Marshal(map[string]string{"KeyId": keyID, "Plaintext": pt})
			code, b, err := do("kms", http.MethodPost, "/", kmsHdr("Encrypt"), payload)
			if err != nil || code >= 300 {
				return errStatus(code, string(b))
			}
			var out struct {
				CiphertextBlob string `json:"CiphertextBlob"`
			}
			if err := json.Unmarshal(b, &out); err != nil || out.CiphertextBlob == "" {
				return errStatus(code, "missing CiphertextBlob: "+string(b))
			}
			cipherB64 = out.CiphertextBlob
			return nil
		}},
		{Name: "kms:Decrypt", Fn: func(context.Context) error {
			payload, _ := json.Marshal(map[string]string{"CiphertextBlob": cipherB64})
			code, b, err := do("kms", http.MethodPost, "/", kmsHdr("Decrypt"), payload)
			if err != nil || code >= 300 {
				return errStatus(code, string(b))
			}
			var out struct {
				Plaintext string `json:"Plaintext"`
			}
			if err := json.Unmarshal(b, &out); err != nil {
				return err
			}
			raw, _ := base64.StdEncoding.DecodeString(out.Plaintext)
			if string(raw) != "secret-payload" {
				return errStatus(code, "decrypted mismatch: "+string(raw))
			}
			return nil
		}},
		{Name: "dynamodb:CreateTable", Fn: func(context.Context) error {
			payload := []byte(`{"TableName":"arena-doctor-ddb","KeySchema":[{"AttributeName":"pk","KeyType":"HASH"}],"AttributeDefinitions":[{"AttributeName":"pk","AttributeType":"S"}],"BillingMode":"PAY_PER_REQUEST"}`)
			code, b, err := do("dynamodb", http.MethodPost, "/", ddbHdr("CreateTable"), payload)
			if err != nil || code >= 300 {
				return errStatus(code, string(b)+fmt.Sprint(err))
			}
			return nil
		}},
		{Name: "dynamodb:PutItem", Fn: func(context.Context) error {
			payload := []byte(`{"TableName":"arena-doctor-ddb","Item":{"pk":{"S":"k1"},"v":{"S":"ok"}}}`)
			code, b, err := do("dynamodb", http.MethodPost, "/", ddbHdr("PutItem"), payload)
			if err != nil || code >= 300 {
				return errStatus(code, string(b)+fmt.Sprint(err))
			}
			return nil
		}},
		{Name: "dynamodb:GetItem", Fn: func(context.Context) error {
			payload := []byte(`{"TableName":"arena-doctor-ddb","Key":{"pk":{"S":"k1"}}}`)
			code, b, err := do("dynamodb", http.MethodPost, "/", ddbHdr("GetItem"), payload)
			if err != nil || code >= 300 || !strings.Contains(string(b), `"ok"`) {
				return errStatus(code, string(b)+fmt.Sprint(err))
			}
			return nil
		}},
		{Name: "dynamodb:DeleteTable", Fn: func(context.Context) error {
			code, b, err := do("dynamodb", http.MethodPost, "/", ddbHdr("DeleteTable"), []byte(`{"TableName":"arena-doctor-ddb"}`))
			if err != nil || code >= 300 {
				return errStatus(code, string(b)+fmt.Sprint(err))
			}
			return nil
		}},
		{Name: "sqs:CreateQueue", Fn: func(context.Context) error {
			code, b, err := do("sqs", http.MethodPost, "/", sqsHdr("CreateQueue"), []byte(`{"QueueName":"arena-doctor-q"}`))
			if err != nil || code >= 300 {
				return errStatus(code, string(b)+fmt.Sprint(err))
			}
			var out struct {
				QueueUrl string `json:"QueueUrl"`
			}
			if err := json.Unmarshal(b, &out); err != nil || out.QueueUrl == "" {
				return errStatus(code, "missing QueueUrl: "+string(b))
			}
			queueURL = out.QueueUrl
			return nil
		}},
		{Name: "sqs:SendMessage", Fn: func(context.Context) error {
			payload, _ := json.Marshal(map[string]string{"QueueUrl": queueURL, "MessageBody": "doctor-msg"})
			code, b, err := do("sqs", http.MethodPost, "/", sqsHdr("SendMessage"), payload)
			if err != nil || code >= 300 {
				return errStatus(code, string(b)+fmt.Sprint(err))
			}
			return nil
		}},
		{Name: "sqs:ReceiveMessage", Fn: func(context.Context) error {
			payload, _ := json.Marshal(map[string]any{"QueueUrl": queueURL, "MaxNumberOfMessages": 1})
			code, b, err := do("sqs", http.MethodPost, "/", sqsHdr("ReceiveMessage"), payload)
			if err != nil || code >= 300 || !strings.Contains(string(b), "doctor-msg") {
				return errStatus(code, string(b)+fmt.Sprint(err))
			}
			var out struct {
				Messages []struct {
					ReceiptHandle string `json:"ReceiptHandle"`
				} `json:"Messages"`
			}
			if json.Unmarshal(b, &out) == nil && len(out.Messages) > 0 {
				receiptHandle = out.Messages[0].ReceiptHandle
			}
			return nil
		}},
		{Name: "sqs:DeleteQueue", Fn: func(context.Context) error {
			if receiptHandle != "" {
				delMsg, _ := json.Marshal(map[string]string{"QueueUrl": queueURL, "ReceiptHandle": receiptHandle})
				_, _, _ = do("sqs", http.MethodPost, "/", sqsHdr("DeleteMessage"), delMsg)
			}
			payload, _ := json.Marshal(map[string]string{"QueueUrl": queueURL})
			code, b, err := do("sqs", http.MethodPost, "/", sqsHdr("DeleteQueue"), payload)
			if err != nil || code >= 300 {
				return errStatus(code, string(b)+fmt.Sprint(err))
			}
			return nil
		}},
		{Name: "secretsmanager:CreateSecret", Fn: func(context.Context) error {
			code, b, err := do("secretsmanager", http.MethodPost, "/", smHdr("CreateSecret"), []byte(`{"Name":"arena-doctor-secret","SecretString":"s3cr3t"}`))
			if err != nil || code >= 300 {
				return errStatus(code, string(b)+fmt.Sprint(err))
			}
			return nil
		}},
		{Name: "secretsmanager:GetSecretValue", Fn: func(context.Context) error {
			code, b, err := do("secretsmanager", http.MethodPost, "/", smHdr("GetSecretValue"), []byte(`{"SecretId":"arena-doctor-secret"}`))
			if err != nil || code >= 300 || !strings.Contains(string(b), "s3cr3t") {
				return errStatus(code, string(b)+fmt.Sprint(err))
			}
			return nil
		}},
		{Name: "secretsmanager:DeleteSecret", Fn: func(context.Context) error {
			code, b, err := do("secretsmanager", http.MethodPost, "/", smHdr("DeleteSecret"), []byte(`{"SecretId":"arena-doctor-secret","ForceDeleteWithoutRecovery":true}`))
			if err != nil || code >= 300 {
				return errStatus(code, string(b)+fmt.Sprint(err))
			}
			return nil
		}},
		{Name: "config:DescribeConfigurationRecorders", Fn: func(context.Context) error {
			code, b, err := do("config", http.MethodPost, "/", cfgHdr("DescribeConfigurationRecorders"), []byte(`{}`))
			if err != nil || code >= 300 || !strings.Contains(string(b), "ConfigurationRecorders") {
				return errStatus(code, string(b)+fmt.Sprint(err))
			}
			return nil
		}},
		{Name: "backup:ListBackupVaults", Fn: func(context.Context) error {
			code, b, err := do("backup", http.MethodGet, "/backup-vaults", nil, nil)
			if err != nil || code >= 300 || !strings.Contains(string(b), "BackupVaultList") {
				return errStatus(code, string(b)+fmt.Sprint(err))
			}
			return nil
		}},
		{Name: "network-firewall:ListFirewalls", Fn: func(context.Context) error {
			code, b, err := do("network-firewall", http.MethodPost, "/", nfwHdr("ListFirewalls"), []byte(`{}`))
			if err != nil || code >= 300 || !strings.Contains(string(b), "Firewalls") {
				return errStatus(code, string(b)+fmt.Sprint(err))
			}
			return nil
		}},
		{Name: "dms:DescribeReplicationInstances", Fn: func(context.Context) error {
			code, b, err := do("dms", http.MethodPost, "/", dmsHdr("DescribeReplicationInstances"), []byte(`{}`))
			if err != nil || code >= 300 || !strings.Contains(string(b), "ReplicationInstances") {
				return errStatus(code, string(b)+fmt.Sprint(err))
			}
			return nil
		}},
		{Name: "floci:MultiAccountIsolation", Fn: func(context.Context) error {
			code, b, err := doAs("111111111111", "sqs", http.MethodPost, "/", sqsHdr("CreateQueue"), []byte(`{"QueueName":"arena-iso-q"}`))
			if err != nil || code >= 300 {
				return errStatus(code, "create acct1 queue: "+string(b)+fmt.Sprint(err))
			}
			var qOut struct {
				QueueUrl string `json:"QueueUrl"`
			}
			_ = json.Unmarshal(b, &qOut)
			defer func() {
				if qOut.QueueUrl != "" {
					delBody, _ := json.Marshal(map[string]string{"QueueUrl": qOut.QueueUrl})
					_, _, _ = doAs("111111111111", "sqs", http.MethodPost, "/", sqsHdr("DeleteQueue"), delBody)
				}
			}()
			code, b, err = doAs("222222222222", "sqs", http.MethodPost, "/", sqsHdr("ListQueues"), []byte(`{}`))
			if err != nil || code >= 300 {
				return errStatus(code, "list acct2 queues: "+string(b)+fmt.Sprint(err))
			}
			if strings.Contains(string(b), "arena-iso-q") {
				return fmt.Errorf("account isolation breach: acct2 saw acct1 queue: %s", string(b))
			}
			return nil
		}},
	}
	return RunChecks(ctx, checks), nil
}
