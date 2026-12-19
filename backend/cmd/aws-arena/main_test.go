package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewSPAHandlerBlocksPathTraversal(t *testing.T) {
	root := t.TempDir()
	webDir := filepath.Join(root, "web")
	if err := os.MkdirAll(webDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<html>spa</html>"), 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.db"), []byte("SUPERSECRET"), 0o644); err != nil {
		t.Fatalf("write secret: %v", err)
	}

	h := newSPAHandler(webDir)
	for _, p := range []string{"/../secret.db", "/../../etc/passwd", "/%2e%2e/secret.db"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if strings.Contains(rec.Body.String(), "SUPERSECRET") || strings.Contains(rec.Body.String(), "root:") {
			t.Fatalf("path traversal leaked file for %q: code=%d body=%q", p, rec.Code, rec.Body.String())
		}
		if rec.Code == http.StatusOK && !strings.Contains(rec.Body.String(), "spa") {
			t.Fatalf("unexpected 200 body for traversal %q: %q", p, rec.Body.String())
		}
	}

	// Normal SPA route falls back to index.html.
	okReq := httptest.NewRequest(http.MethodGet, "/services/vpc", nil)
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK || !strings.Contains(okRec.Body.String(), "spa") {
		t.Fatalf("expected SPA fallback for /services/vpc, got %d: %q", okRec.Code, okRec.Body.String())
	}
}

func TestParseInvalidationPathsAndExtractLambdaName(t *testing.T) {
	xmlBody := []byte(`<?xml version="1.0" encoding="UTF-8"?><InvalidationBatch xmlns="http://cloudfront.amazonaws.com/doc/2020-05-31/"><Paths><Quantity>2</Quantity><Items><Path>/*</Path><Path>/assets/*</Path></Items></Paths><CallerReference>ref-1</CallerReference></InvalidationBatch>`)
	got := parseInvalidationPaths(xmlBody)
	if len(got) != 2 || got[0] != "/" || got[1] != "/assets/" {
		t.Fatalf("parseInvalidationPaths() = %#v; want []string{\"/\", \"/assets/\"}", got)
	}
	uri := "arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/arn:aws:lambda:us-east-1:111111111111:function:hello-fn/invocations"
	if fn := extractLambdaNameFromURI(uri); fn != "hello-fn" {
		t.Fatalf("extractLambdaNameFromURI() = %q; want hello-fn", fn)
	}
}
