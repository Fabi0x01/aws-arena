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
