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
	qIn := []byte("QueueUrl=https%3A%2F%2Fsqs.us-east-1.amazonaws.com%2F111111111111%2Fmyq")
	qGot := string(NormalizeAccountID(qIn, "application/x-www-form-urlencoded", "111111111111", "000000000000"))
	qWant := "QueueUrl=https%3A%2F%2Fsqs.us-east-1.amazonaws.com%2F000000000000%2Fmyq"
	if qGot != qWant {
		t.Fatalf("expected %q, got %q", qWant, qGot)
	}
	adjIn := []byte(`{"ids":["111111111111","111111111111"],"csv":"111111111111,111111111111"}`)
	adjGot := string(NormalizeAccountID(adjIn, "application/json", "111111111111", "000000000000"))
	if strings.Contains(adjGot, "111111111111") {
		t.Fatalf("expected all adjacent account IDs rewritten, got %q", adjGot)
	}
	binIn := []byte("bin111111111111data")
	if gotBin := string(NormalizeAccountID(binIn, "", "111111111111", "000000000000")); gotBin != string(binIn) {
		t.Fatalf("expected empty contentType untouched, got %q", gotBin)
	}
}

func TestClassifyS3SubresourcesAndKMSAlias(t *testing.T) {
	cases := []struct {
		method, path, wantOp, wantAct string
	}{
		{http.MethodPut, "/b?versioning", "PutBucketVersioning", "s3:PutBucketVersioning"},
		{http.MethodGet, "/b?versioning", "GetBucketVersioning", "s3:GetBucketVersioning"},
		{http.MethodGet, "/b?versions", "ListObjectVersions", "s3:ListBucketVersions"},
		{http.MethodPut, "/b?encryption", "PutBucketEncryption", "s3:PutEncryptionConfiguration"},
		{http.MethodGet, "/b?encryption", "GetBucketEncryption", "s3:GetEncryptionConfiguration"},
		{http.MethodDelete, "/b?encryption", "DeleteBucketEncryption", "s3:PutEncryptionConfiguration"},
		{http.MethodPut, "/b?publicAccessBlock", "PutPublicAccessBlock", "s3:PutBucketPublicAccessBlock"},
		{http.MethodGet, "/b?publicAccessBlock", "GetPublicAccessBlock", "s3:GetBucketPublicAccessBlock"},
		{http.MethodDelete, "/b?publicAccessBlock", "DeletePublicAccessBlock", "s3:PutBucketPublicAccessBlock"},
		{http.MethodPut, "/b?cors", "PutBucketCors", "s3:PutBucketCORS"},
		{http.MethodGet, "/b?cors", "GetBucketCors", "s3:GetBucketCORS"},
		{http.MethodDelete, "/b?cors", "DeleteBucketCors", "s3:PutBucketCORS"},
		{http.MethodPut, "/b?lifecycle", "PutBucketLifecycleConfiguration", "s3:PutLifecycleConfiguration"},
		{http.MethodGet, "/b?lifecycle", "GetBucketLifecycleConfiguration", "s3:GetLifecycleConfiguration"},
		{http.MethodDelete, "/b?lifecycle", "DeleteBucketLifecycle", "s3:PutLifecycleConfiguration"},
		{http.MethodPut, "/b?tagging", "PutBucketTagging", "s3:PutBucketTagging"},
		{http.MethodGet, "/b?tagging", "GetBucketTagging", "s3:GetBucketTagging"},
		{http.MethodDelete, "/b?tagging", "DeleteBucketTagging", "s3:PutBucketTagging"},
		{http.MethodPut, "/b/obj.txt?tagging", "PutObjectTagging", "s3:PutObjectTagging"},
		{http.MethodGet, "/b/obj.txt?tagging", "GetObjectTagging", "s3:GetObjectTagging"},
		{http.MethodDelete, "/b/obj.txt?tagging", "DeleteObjectTagging", "s3:DeleteObjectTagging"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIA1/20261219/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=abc")
		got, err := ClassifyRequest(req, nil)
		if err != nil || got.Operation != tc.wantOp || got.Action != tc.wantAct {
			t.Fatalf("%s %s => got (%q,%q,err=%v), want (%q,%q)", tc.method, tc.path, got.Operation, got.Action, err, tc.wantOp, tc.wantAct)
		}
	}

	aliasBody := []byte(`{"AliasName":"alias/demo","TargetKeyId":"arn:aws:kms:us-east-1:111111111111:key/k-9"}`)
	aliasReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(aliasBody)))
	aliasReq.Header.Set("X-Amz-Target", "TrentService.CreateAlias")
	aliasReq.Header.Set("Content-Type", "application/x-amz-json-1.1")
	aliasReq.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIA1/20261219/us-east-1/kms/aws4_request, SignedHeaders=host, Signature=abc")
	ap, err := ClassifyRequest(aliasReq, aliasBody)
	if err != nil || len(ap.ResourceARNs) != 1 || ap.ResourceARNs[0] != "arn:aws:kms:us-east-1:111111111111:key/k-9" {
		t.Fatalf("expected TargetKeyId ARN extracted, got %+v err=%v", ap, err)
	}
}
