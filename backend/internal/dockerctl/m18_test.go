package dockerctl

import (
	"context"
	"slices"
	"testing"
)

func TestSplitRepoTag(t *testing.T) {
	cases := []struct {
		in       string
		wantRepo string
		wantTag  string
	}{
		{"aws-arena/ami-s1-ami-123:latest", "aws-arena/ami-s1-ami-123", "latest"},
		{"localhost:5000/repo/app:v1", "localhost:5000/repo/app", "v1"},
		{"localhost:5000/repo/app", "localhost:5000/repo/app", ""},
		{"myrepo", "myrepo", ""},
		{"", "", ""},
	}
	for _, tc := range cases {
		repo, tag := splitRepoTag(tc.in)
		if repo != tc.wantRepo || tag != tc.wantTag {
			t.Errorf("splitRepoTag(%q) = (%q, %q), want (%q, %q)", tc.in, repo, tag, tc.wantRepo, tc.wantTag)
		}
	}
}

func TestFakeClientM18LifecycleAndVolumeCopy(t *testing.T) {
	ctx := context.Background()
	f := NewFakeClient()

	cid, err := f.RunContainer(ctx, ContainerSpec{
		Name:   "ec2-test",
		Image:  "aws-arena/ec2-al2023:local",
		Labels: map[string]string{"aws-arena.session": "s1"},
	})
	if err != nil {
		t.Fatalf("RunContainer: %v", err)
	}
	running, _, err := f.ContainerRunning(ctx, cid)
	if err != nil || !running {
		t.Fatalf("expected running container, got running=%v err=%v", running, err)
	}

	// Stop preserves container and sets running=false.
	if err := f.StopContainer(ctx, cid); err != nil {
		t.Fatalf("StopContainer: %v", err)
	}
	running, exitCode, _ := f.ContainerRunning(ctx, cid)
	if running || exitCode == -1 {
		t.Fatalf("expected stopped existing container, got running=%v exitCode=%d", running, exitCode)
	}

	// Start resumes container.
	if err := f.StartContainer(ctx, cid); err != nil {
		t.Fatalf("StartContainer: %v", err)
	}
	running, _, _ = f.ContainerRunning(ctx, cid)
	if !running {
		t.Fatalf("expected running container after StartContainer")
	}

	// Restart records call and keeps container running.
	if err := f.RestartContainer(ctx, cid); err != nil {
		t.Fatalf("RestartContainer: %v", err)
	}
	if !slices.Contains(f.Restarted, cid) {
		t.Fatalf("expected %s in Restarted, got %v", cid, f.Restarted)
	}

	// Start/Restart missing container returns 404 error.
	if err := f.StartContainer(ctx, "missing"); err == nil {
		t.Fatalf("expected error starting missing container")
	}
	if err := f.RestartContainer(ctx, "missing"); err == nil {
		t.Fatalf("expected error restarting missing container")
	}

	// Commit + ListImagesByLabel + RemoveImage.
	imgID, err := f.CommitContainer(ctx, cid, "aws-arena/ami-s1-ami-1:latest", map[string]string{
		"aws-arena.session": "s1",
		"aws-arena.role":    "ami",
	})
	if err != nil {
		t.Fatalf("CommitContainer: %v", err)
	}
	if !f.ImageExists(ctx, imgID) {
		t.Fatalf("expected committed image %s to exist", imgID)
	}
	imgs, err := f.ListImagesByLabel(ctx, "aws-arena.session", "s1")
	if err != nil || !slices.Contains(imgs, imgID) {
		t.Fatalf("expected %s in ListImagesByLabel, got %v err=%v", imgID, imgs, err)
	}
	other, _ := f.ListImagesByLabel(ctx, "aws-arena.session", "s2")
	if len(other) != 0 {
		t.Fatalf("expected empty list for s2, got %v", other)
	}
	if err := f.RemoveImage(ctx, imgID, true); err != nil {
		t.Fatalf("RemoveImage: %v", err)
	}
	if f.ImageExists(ctx, imgID) {
		t.Fatalf("expected image %s removed", imgID)
	}

	// CopyVolume defaults helper image to vpc-router and creates session-labeled dst volume.
	if err := f.CopyVolume(ctx, "s1", "vol-src", "vol-dst", ""); err != nil {
		t.Fatalf("CopyVolume: %v", err)
	}
	if f.Volumes["vol-dst"]["aws-arena.session"] != "s1" {
		t.Fatalf("expected dst volume labeled aws-arena.session=s1, got %+v", f.Volumes["vol-dst"])
	}
	if len(f.VolumeCopies) != 1 || f.VolumeCopies[0].HelperImage != DefaultCopyHelperImage {
		t.Fatalf("unexpected VolumeCopies: %+v", f.VolumeCopies)
	}
}
