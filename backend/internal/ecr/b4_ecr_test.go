package ecr

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

func TestB4EvaluateLifecyclePolicyAndGC(t *testing.T) {
	now := time.Now().UTC()
	imgs := []ImageRecord{
		{ImageDigest: "sha256:111", ImageTags: []string{"v3"}, ImagePushedAt: float64(now.Add(-1 * 24 * time.Hour).Unix())},
		{ImageDigest: "sha256:222", ImageTags: []string{"v2"}, ImagePushedAt: float64(now.Add(-5 * 24 * time.Hour).Unix())},
		{ImageDigest: "sha256:333", ImageTags: []string{"v1"}, ImagePushedAt: float64(now.Add(-40 * 24 * time.Hour).Unix())},
		{ImageDigest: "sha256:444", ImageTags: nil, ImagePushedAt: float64(now.Add(-10 * 24 * time.Hour).Unix())},
	}
	policy := `{
		"rules": [
			{"rulePriority": 1, "selection": {"tagStatus": "untagged", "countType": "sinceImagePushed", "countUnit": "days", "countNumber": 7}, "action": {"type": "expire"}},
			{"rulePriority": 2, "selection": {"tagStatus": "tagged", "tagPrefixList": ["v"], "countType": "imageCountMoreThan", "countNumber": 2}, "action": {"type": "expire"}}
		]
	}`
	res, err := EvaluateLifecyclePolicy(policy, imgs, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 {
		t.Fatalf("expected 2 expired images, got %+v", res)
	}
	got := map[string]bool{}
	for _, r := range res {
		got[r.ImageDigest] = true
	}
	if !got["sha256:444"] || !got["sha256:333"] {
		t.Fatalf("unexpected expired set: %+v", res)
	}

	// GC test
	d, err := db.Open(filepath.Join(t.TempDir(), "ecr.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	svc := NewService(NewStore(d), nil, nil, t.TempDir(), "127.0.0.1:5000", nil)
	ctx := context.Background()
	repo := Repository{RepositoryName: "app", AccountID: "123456789012", Region: "us-east-1", RepositoryArn: "arn:aws:ecr:us-east-1:123456789012:repository/app"}
	_ = svc.store.PutRepo(ctx, "s1", repo)
	keepHash := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	keepBlob := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	orphanBlob := "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	_ = svc.store.PutImage(ctx, "s1", "123456789012", "us-east-1", "app", "sha256:"+keepHash, "latest", "application/vnd.docker.distribution.manifest.v2+json", 10, float64(now.Unix()))
	mBytes, _ := json.Marshal(map[string]any{"layers": []map[string]string{{"digest": "sha256:" + keepBlob}}})
	_ = svc.writeManifestFile("s1", "123456789012", "sha256:"+keepHash, "application/vnd.docker.distribution.manifest.v2+json", mBytes)
	_ = os.MkdirAll(filepath.Join(svc.dataDir, "s1", "123456789012", "blobs"), 0o755)
	_ = os.WriteFile(svc.blobPath("s1", "123456789012", "sha256:"+keepBlob), []byte("keep"), 0o644)
	_ = os.WriteFile(svc.blobPath("s1", "123456789012", "sha256:"+orphanBlob), []byte("orphan"), 0o644)

	deleted, err := svc.GCUnreferencedBlobs(ctx, "s1", "123456789012")
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 1 {
		t.Fatalf("expected 1 deleted orphan blob, got %d", deleted)
	}
	if _, err := os.Stat(svc.blobPath("s1", "123456789012", "sha256:"+keepBlob)); err != nil {
		t.Fatalf("referenced blob was deleted: %v", err)
	}
}
