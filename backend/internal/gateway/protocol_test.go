package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClassifyS3PathStyleAndKMSJSON11(t *testing.T) {
	s3Req := httptest.NewRequest(http.MethodPut, "/my-bucket/hello.txt", strings.NewReader("hi"))
	s3Req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIA1/20261219/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=abc")
	parsed, err := ClassifyRequest(s3Req, []byte("hi"))
	if err != nil {
		t.Fatalf("ClassifyRequest s3 error: %v", err)
	}
	if parsed.Service != "s3" || parsed.Action != "s3:PutObject" || len(parsed.ResourceARNs) != 1 || parsed.ResourceARNs[0] != "arn:aws:s3:::my-bucket/hello.txt" {
		t.Fatalf("unexpected S3 classify: %+v", parsed)
	}

	kmsBody := []byte(`{"KeyId":"arn:aws:kms:us-east-1:111111111111:key/k-1","CiphertextBlob":"AAAA"}`)
	kmsReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(kmsBody)))
	kmsReq.Header.Set("X-Amz-Target", "TrentService.Decrypt")
	kmsReq.Header.Set("Content-Type", "application/x-amz-json-1.1")
	kmsReq.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIA1/20261219/us-east-1/kms/aws4_request, SignedHeaders=host, Signature=abc")
	kp, err := ClassifyRequest(kmsReq, kmsBody)
	if err != nil {
		t.Fatalf("ClassifyRequest kms error: %v", err)
	}
	if kp.Service != "kms" || kp.Action != "kms:Decrypt" || len(kp.ResourceARNs) != 1 || kp.ResourceARNs[0] != "arn:aws:kms:us-east-1:111111111111:key/k-1" {
		t.Fatalf("unexpected KMS classify: %+v", kp)
	}
}

func TestNormalizeAccountIDURLEncoded(t *testing.T) {
	in := []byte("Action=GetTopicAttributes&TopicArn=arn%3Aaws%3Asns%3Aus-east-1%3A111111111111%3Amy-topic")
	got := string(NormalizeAccountID(in, "application/x-www-form-urlencoded", "111111111111", "000000000000"))
	want := "Action=GetTopicAttributes&TopicArn=arn%3Aaws%3Asns%3Aus-east-1%3A000000000000%3Amy-topic"
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}
