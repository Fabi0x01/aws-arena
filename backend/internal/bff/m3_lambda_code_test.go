package bff

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"io"
	"strings"
	"testing"
)

func buildTestZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestZipMergedFilesOverwriteNearCap(t *testing.T) {
	// Existing ZIP holds a 3 MiB handler.py and a small utils.py.
	// Overwriting handler.py with a 2 MiB version must succeed because the
	// old handler.py bytes are excluded when summing existingTotal.
	bigOld := bytes.Repeat([]byte("a"), 3*1024*1024)
	bigNew := strings.Repeat("b", 2*1024*1024)
	existing := buildTestZip(t, map[string][]byte{
		"handler.py": bigOld,
		"utils.py":   []byte("ok"),
	})

	b64, err := zipMergedFiles(existing, map[string]string{
		"handler.py": bigNew,
	}, nil)
	if err != nil {
		t.Fatalf("expected overwrite near 4 MiB cap to succeed, got error: %v", err)
	}

	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatalf("base64 decode: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}
	got := map[string]int{}
	for _, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			t.Fatalf("open %s: %v", zf.Name, err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read %s: %v", zf.Name, err)
		}
		got[zf.Name] = len(data)
	}
	if got["handler.py"] != len(bigNew) {
		t.Fatalf("expected handler.py len %d, got %d", len(bigNew), got["handler.py"])
	}
	if got["utils.py"] != 2 {
		t.Fatalf("expected utils.py preserved with len 2, got %d", got["utils.py"])
	}
}
