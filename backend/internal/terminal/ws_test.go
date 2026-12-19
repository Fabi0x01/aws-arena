package terminal

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
)

func TestTerminalWSRejectsStaleSessionAndMissingOrigin(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	sess, _ := sm.StartSession(context.Background(), arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1"}})

	h := NewHandler(fake, ec2cp.NewStore(d), sm)

	// Stale session host -> 410 Gone.
	reqStale := httptest.NewRequest(http.MethodGet, "/ws/terminal/cloudshell", nil)
	reqStale.Host = "old-session.console.localhost:8080"
	reqStale.Header.Set("Origin", "http://old-session.console.localhost:8080")
	recStale := httptest.NewRecorder()
	h.ServeCloudShell(recStale, reqStale)
	if recStale.Code != http.StatusGone {
		t.Fatalf("expected 410 for stale session, got %d", recStale.Code)
	}

	// Mismatched Origin -> 403 Forbidden.
	reqBadOrigin := httptest.NewRequest(http.MethodGet, "/ws/terminal/cloudshell", nil)
	reqBadOrigin.Host = sess.ID + ".console.localhost:8080"
	reqBadOrigin.Header.Set("Origin", "http://evil.example.com")
	recBadOrigin := httptest.NewRecorder()
	h.ServeCloudShell(recBadOrigin, reqBadOrigin)
	if recBadOrigin.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad Origin, got %d", recBadOrigin.Code)
	}
}
