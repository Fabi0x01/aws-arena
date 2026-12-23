package arena

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
)

func buildTestTar(t *testing.T, name, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	hdr := &tar.Header{
		Name: name,
		Mode: 0o644,
		Size: int64(len(content)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestB11UnifiedFlociTarballSnapshot(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "snap-b11.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	dk := dockerctl.NewFakeClient()
	emu := emulator.NewManager(dk, "floci/floci:2.7.0")
	emu.SetHealthCheck(func(context.Context, string) error { return nil })

	sid := "s-b11emu"
	inst, err := emu.Start(ctx, sid, "111111111111", "us-east-1")
	if err != nil {
		t.Fatalf("emu.Start: %v", err)
	}

	// Stage a valid /app/data tarball in FakeClient.
	rawTar := buildTestTar(t, "data/s3-state.json", `{"buckets":["demo"]}`)
	dk.Files[inst.ContainerID+":/app/data"] = rawTar

	// Export + Import round-trip.
	tarGZ, err := emu.ExportDataTarball(ctx, sid)
	if err != nil || len(tarGZ) == 0 {
		t.Fatalf("ExportDataTarball failed: len=%d err=%v", len(tarGZ), err)
	}
	if err := emu.ImportDataTarball(ctx, sid, tarGZ); err != nil {
		t.Fatalf("ImportDataTarball failed: %v", err)
	}
	if !bytes.Equal(dk.Files[inst.ContainerID+":/app"], rawTar) {
		t.Fatalf("expected restored tar bytes at /app")
	}

	// Reject path traversal in tarball.
	evilTar := buildTestTar(t, "../evil", "pwned")
	var evilGZ bytes.Buffer
	gw := gzip.NewWriter(&evilGZ)
	_, _ = gw.Write(evilTar)
	_ = gw.Close()
	if err := emu.ImportDataTarball(ctx, sid, evilGZ.Bytes()); err == nil || !strings.Contains(err.Error(), "unsafe tar entry") {
		t.Fatalf("expected unsafe tar entry rejection, got %v", err)
	}

	// Unified CreateSnapshot + RestoreSnapshot carries FlociDataTarGZ.
	sm := NewSessionManager(st, dk, emu, nil)
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = st.WriteDB().ExecContext(ctx,
		`INSERT INTO sessions (id, account_id, regions_json, status, persistent, console_url, gateway_url, starting_principal_arn, started_at, paused_at) VALUES (?, '111111111111', '["us-east-1"]', 'paused', 1, 'http://localhost', 'http://localhost:4566', 'arn:aws:iam::111111111111:role/ArenaAdmin', ?, ?)`,
		sid, now, now)

	delete(dk.Files, inst.ContainerID+":/app")
	meta, err := sm.CreateSnapshot(ctx, sid, "unified-snap", "with floci")
	if err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}
	if meta.Scope != "unified-sqlite-and-floci" {
		t.Fatalf("expected unified scope, got %q", meta.Scope)
	}
	res, err := sm.RestoreSnapshot(ctx, sid, meta.ID)
	if err != nil {
		t.Fatalf("RestoreSnapshot: %v", err)
	}
	if res.Snapshot.Scope != "unified-sqlite-and-floci" {
		t.Fatalf("expected restored unified scope, got %q", res.Snapshot.Scope)
	}
	if !bytes.Equal(dk.Files[inst.ContainerID+":/app"], rawTar) {
		t.Fatalf("expected RestoreSnapshot to restore /app/data tarball into Floci container")
	}
}
