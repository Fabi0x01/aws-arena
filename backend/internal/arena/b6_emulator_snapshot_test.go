package arena

import (
	"encoding/json"
	"testing"
)

func TestB6EmulatorSnapshotRoundTrip(t *testing.T) {
	services := map[string]json.RawMessage{
		"s3":       json.RawMessage(`{"buckets":["demo"]}`),
		"dynamodb": json.RawMessage(`{"tables":["items"]}`),
		"sqs":      json.RawMessage(`{"queues":["jobs"]}`),
	}
	gz, err := MarshalEmulatorSnapshot("s1", services)
	if err != nil {
		t.Fatal(err)
	}
	got, err := UnmarshalEmulatorSnapshot(gz)
	if err != nil {
		t.Fatal(err)
	}
	if got.SessionID != "s1" || len(got.Services) != 3 {
		t.Fatalf("unexpected bundle: %+v", got)
	}
	if string(got.Services["s3"]) != `{"buckets":["demo"]}` {
		t.Fatalf("unexpected s3 payload: %s", got.Services["s3"])
	}
}
