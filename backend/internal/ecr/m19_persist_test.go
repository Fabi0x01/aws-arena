package ecr

import (
	"os"
	"path/filepath"
	"testing"
)

func TestM19ECRPauseSessionPreservesBlobs(t *testing.T) {
	dir := t.TempDir()
	svc := NewService(nil, nil, nil, dir, "127.0.0.1:5000", func() string { return "s-ecr-m19" })

	sid := "s-ecr-m19"
	blobDir := filepath.Join(dir, "ecr", sid, "blobs")
	if err := os.MkdirAll(blobDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	blobFile := filepath.Join(blobDir, "sha256-deadbeef")
	if err := os.WriteFile(blobFile, []byte("layer-bytes"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	tok := svc.IssueInternalToken(sid, "111111111111", "us-east-1", "arn:aws:iam::111111111111:role/Exec")
	svc.uploadMu.Lock()
	svc.uploadOwners["up-1"] = sid + "|111111111111|repo"
	svc.uploadMu.Unlock()

	svc.PauseSession(sid)

	if _, ok := svc.lookupToken(tok); ok {
		t.Fatalf("expected in-memory auth token cleared on PauseSession")
	}
	svc.uploadMu.Lock()
	_, hasUpload := svc.uploadOwners["up-1"]
	svc.uploadMu.Unlock()
	if hasUpload {
		t.Fatalf("expected in-memory upload owner cleared on PauseSession")
	}
	if _, err := os.Stat(blobFile); err != nil {
		t.Fatalf("expected ECR blob preserved on disk after PauseSession, got err=%v", err)
	}
}
