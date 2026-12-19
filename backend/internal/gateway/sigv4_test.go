package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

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
