package arena

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// EmulatorSnapshotBundle captures emulator-backed service state alongside SQLite control-plane snapshots.
type EmulatorSnapshotBundle struct {
	Version    int                        `json:"version"`
	SessionID  string                     `json:"sessionId"`
	CapturedAt string                     `json:"capturedAt"`
	Services   map[string]json.RawMessage `json:"services"`
}

// DefaultEmulatorSnapshotServices lists the emulator-native services covered by unified snapshots.
var DefaultEmulatorSnapshotServices = []string{
	"s3", "dynamodb", "sqs", "sns", "kms", "secretsmanager", "ssm", "cognito-idp", "logs",
}

// MarshalEmulatorSnapshot compresses an EmulatorSnapshotBundle as gzipped JSON.
func MarshalEmulatorSnapshot(sessionID string, services map[string]json.RawMessage) ([]byte, error) {
	if services == nil {
		services = map[string]json.RawMessage{}
	}
	bundle := EmulatorSnapshotBundle{
		Version:    1,
		SessionID:  sessionID,
		CapturedAt: time.Now().UTC().Format(time.RFC3339),
		Services:   services,
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(raw); err != nil {
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// UnmarshalEmulatorSnapshot decompresses and validates an EmulatorSnapshotBundle.
func UnmarshalEmulatorSnapshot(data []byte) (*EmulatorSnapshotBundle, error) {
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer gr.Close()
	limited := io.LimitReader(gr, maxSnapshotUncompressedBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if len(raw) > maxSnapshotUncompressedBytes {
		return nil, fmt.Errorf("%w: emulator snapshot exceeds max size", ErrInvalidSnapshot)
	}
	var bundle EmulatorSnapshotBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return nil, err
	}
	if bundle.Version != 1 {
		return nil, fmt.Errorf("%w: unsupported emulator snapshot version %d", ErrInvalidSnapshot, bundle.Version)
	}
	return &bundle, nil
}
