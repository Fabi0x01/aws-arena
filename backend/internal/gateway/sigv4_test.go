package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSignRequestV4SignsAllXAmzHeaders(t *testing.T) {
	req := httptest.NewRequest(http.MethodPut, "https://172.18.0.2:9297/bucket/hello.txt", strings.NewReader("hi"))
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("X-Amz-Sdk-Checksum-Algorithm", "CRC32")
	req.Header.Set("X-Amz-Checksum-Crc32", "abcdef==")
	req.Header.Set("X-Amz-Decoded-Content-Length", "2")
	SignRequestV4(req, []byte("hi"), "AKIA", "SECRET", "us-east-1", "s3", time.Unix(1700000000, 0).UTC())
	auth := req.Header.Get("Authorization")
	for _, h := range []string{"x-amz-sdk-checksum-algorithm", "x-amz-checksum-crc32", "x-amz-decoded-content-length", "content-type", "host", "x-amz-content-sha256", "x-amz-date"} {
		if !strings.Contains(auth, h) {
			t.Errorf("expected SignedHeaders to include %q, got Authorization: %s", h, auth)
		}
	}
}

func TestDecodeAWSChunked(t *testing.T) {
	wire := "c;chunk-signature=abc123\r\nhello-arena\n\r\n0;chunk-signature=def456\r\nx-amz-checksum-crc32:AAAA==\r\n\r\n"
	got := string(DecodeAWSChunked([]byte(wire)))
	if got != "hello-arena\n" {
		t.Fatalf("expected %q, got %q", "hello-arena\n", got)
	}

	plain := "c\r\nhello-arena\n\r\n0\r\n\r\n"
	if got2 := string(DecodeAWSChunked([]byte(plain))); got2 != "hello-arena\n" {
		t.Fatalf("expected %q for unsigned chunked, got %q", "hello-arena\n", got2)
	}
}

func TestParseSigV4CLIv2Variants(t *testing.T) {
	t.Run("standard header", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIA1234/20261219/us-east-1/ec2/aws4_request, SignedHeaders=host;x-amz-date, Signature=abcdef")
		req.Header.Set("X-Amz-Content-Sha256", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")
		ak, region, svc, hash, presigned, err := ParseSigV4(req)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ak != "AKIA1234" || region != "us-east-1" || svc != "ec2" || presigned || hash == "" {
			t.Fatalf("unexpected parse: ak=%s region=%s svc=%s presigned=%v hash=%s", ak, region, svc, presigned, hash)
		}
	})

	t.Run("streaming payload", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPut, "/bucket/obj", nil)
		req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIASTREAM/20261219/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=1234")
		req.Header.Set("X-Amz-Content-Sha256", "STREAMING-AWS4-HMAC-SHA256-PAYLOAD")
		ak, _, svc, hash, presigned, err := ParseSigV4(req)
		if err != nil || ak != "AKIASTREAM" || svc != "s3" || hash != "STREAMING-AWS4-HMAC-SHA256-PAYLOAD" || presigned {
			t.Fatalf("unexpected streaming parse: ak=%s svc=%s hash=%s presigned=%v err=%v", ak, svc, hash, presigned, err)
		}
	})

	t.Run("unsigned payload", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPut, "/bucket/obj", nil)
		req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIAUNSIG/20261219/us-west-2/s3/aws4_request, SignedHeaders=host, Signature=9999")
		req.Header.Set("X-Amz-Content-Sha256", "UNSIGNED-PAYLOAD")
		ak, region, svc, hash, _, err := ParseSigV4(req)
		if err != nil || ak != "AKIAUNSIG" || region != "us-west-2" || svc != "s3" || hash != "UNSIGNED-PAYLOAD" {
			t.Fatalf("unexpected unsigned parse: ak=%s region=%s svc=%s hash=%s err=%v", ak, region, svc, hash, err)
		}
	})

	t.Run("presigned query auth", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/bucket/obj?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=AKIAPRE%2F20261219%2Feu-central-1%2Fs3%2Faws4_request&X-Amz-Signature=deadbeef", nil)
		ak, region, svc, _, presigned, err := ParseSigV4(req)
		if err != nil || !presigned || ak != "AKIAPRE" || region != "eu-central-1" || svc != "s3" {
			t.Fatalf("unexpected presigned parse: ak=%s region=%s svc=%s presigned=%v err=%v", ak, region, svc, presigned, err)
		}
	})
}
