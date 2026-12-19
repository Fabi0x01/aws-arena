package doctor

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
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

// VerifyEmulator boots a temporary hardened aws-emulator container, executes live S3 and KMS
// smoke assertions, and tears the container down.
func VerifyEmulator(ctx context.Context, emu *emulator.Manager, _ *registry.Registry) (*Report, error) {
	sid := fmt.Sprintf("doctor-%d", time.Now().Unix())
	region := "us-east-1"
	inst, err := emu.Start(ctx, sid, "111111111111", region)
	if err != nil {
		return nil, err
	}
	defer func() { _ = emu.StopSession(context.Background(), sid) }()

	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(inst.CAPEM)
	client := &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    pool,
				ServerName: "localhost",
				MinVersion: tls.VersionTLS12,
			},
		},
	}

	do := func(service, method, path string, headers map[string]string, body []byte) (int, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(inst.BaseURL, "/")+path, bytes.NewReader(body))
		if err != nil {
			return 0, nil, err
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		gateway.SignRequestV4(req, body, inst.AccessKeyID, inst.SecretAccessKey, region, service, time.Now().UTC())
		resp, err := client.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		return resp.StatusCode, b, err
	}

	bucket := "/arena-doctor-smoke"
	var keyID, cipherB64 string
	kmsHdr := func(op string) map[string]string {
		return map[string]string{
			"X-Amz-Target": "TrentService." + op,
			"Content-Type": "application/x-amz-json-1.1",
		}
	}

	checks := []Check{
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
	}
	return RunChecks(ctx, checks), nil
}
