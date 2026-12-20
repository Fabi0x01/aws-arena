package bff

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
)

func newPrefsTestEnv(t *testing.T) (*db.Store, *arena.SessionManager, *arena.Session, *Handler) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "bff-prefs.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("CA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AK\naws_secret_access_key = SK\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	sess, err := sm.StartSession(context.Background(), arena.StartSessionRequest{
		AccountID: "111111111111",
		Regions:   []string{"us-east-1", "us-west-2"},
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	h := New(Deps{Sessions: sm, Store: d})
	return d, sm, sess, h
}

func TestPreferencesRoundTripAcrossInstances(t *testing.T) {
	d, sm, sess, h1 := newPrefsTestEnv(t)

	// Verify defaults on fresh DB.
	getDefReq := httptest.NewRequest(http.MethodGet, "/api/console/preferences", nil)
	getDefReq.Host = sess.ID + ".console.localhost:8080"
	getDefRec := httptest.NewRecorder()
	h1.ServeHTTP(getDefRec, getDefReq)
	if getDefRec.Code != http.StatusOK {
		t.Fatalf("GET defaults: expected 200, got %d: %s", getDefRec.Code, getDefRec.Body.String())
	}
	var defaults map[string]any
	if err := json.Unmarshal(getDefRec.Body.Bytes(), &defaults); err != nil {
		t.Fatalf("unmarshal defaults: %v", err)
	}
	if defaults["theme_mode"] != "light" || defaults["density_mode"] != "comfortable" {
		t.Fatalf("unexpected defaults: %+v", defaults)
	}

	// PUT partial update.
	putBody := `{
		"theme_mode": "system",
		"favorites": ["s3", "ec2"],
		"account_colors": {"111111111111": "red"},
		"home_layout": [{"id": "recently-visited", "columnSpan": 2, "rowSpan": 4}, {"id": "health", "columnSpan": 1, "rowSpan": 2}]
	}`
	putReq := httptest.NewRequest(http.MethodPut, "/api/console/preferences", strings.NewReader(putBody))
	putReq.Host = sess.ID + ".console.localhost:8080"
	putReq.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()
	h1.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT preferences: expected 200, got %d: %s", putRec.Code, putRec.Body.String())
	}
	var saved map[string]any
	if err := json.Unmarshal(putRec.Body.Bytes(), &saved); err != nil {
		t.Fatalf("unmarshal saved: %v", err)
	}

	// Construct a fresh bff.New pointing at the same SQLite *db.Store.
	h2 := New(Deps{Sessions: sm, Store: d})
	getReq := httptest.NewRequest(http.MethodGet, "/api/console/preferences", nil)
	getReq.Host = sess.ID + ".console.localhost:8080"
	getRec := httptest.NewRecorder()
	h2.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET from fresh handler: expected 200, got %d: %s", getRec.Code, getRec.Body.String())
	}
	var loaded map[string]any
	if err := json.Unmarshal(getRec.Body.Bytes(), &loaded); err != nil {
		t.Fatalf("unmarshal loaded: %v", err)
	}

	if !reflect.DeepEqual(saved, loaded) {
		t.Fatalf("loaded preferences differ from saved:\nsaved:  %+v\nloaded: %+v", saved, loaded)
	}
	if loaded["theme_mode"] != "system" {
		t.Fatalf("expected theme_mode=system, got %v", loaded["theme_mode"])
	}
	if !reflect.DeepEqual(loaded["favorites"], []any{"s3", "ec2"}) {
		t.Fatalf("expected favorites=[s3 ec2], got %v", loaded["favorites"])
	}
	acctColors, _ := loaded["account_colors"].(map[string]any)
	if acctColors["111111111111"] != "red" {
		t.Fatalf("expected account_colors[111111111111]=red, got %v", acctColors)
	}
	layout, _ := loaded["home_layout"].([]any)
	if len(layout) != 2 {
		t.Fatalf("expected 2 home_layout items, got %v", loaded["home_layout"])
	}
	// Verify omitted keys were preserved via merge-patch.
	if loaded["density_mode"] != "comfortable" || loaded["favorites_display"] != "icon-and-text" || loaded["favorites_size"] != "small" {
		t.Fatalf("expected omitted keys preserved, got %+v", loaded)
	}

	// Second partial update preserves previous theme_mode & favorites while updating favorites_display.
	patchReq := httptest.NewRequest(http.MethodPut, "/api/console/preferences", strings.NewReader(`{"favorites_display":"icon-only"}`))
	patchReq.Host = sess.ID + ".console.localhost:8080"
	patchRec := httptest.NewRecorder()
	h2.ServeHTTP(patchRec, patchReq)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PUT patch: expected 200, got %d: %s", patchRec.Code, patchRec.Body.String())
	}
	var patched map[string]any
	if err := json.Unmarshal(patchRec.Body.Bytes(), &patched); err != nil {
		t.Fatalf("unmarshal patched: %v", err)
	}
	if patched["theme_mode"] != "system" || patched["favorites_display"] != "icon-only" {
		t.Fatalf("expected merge-patch to keep theme_mode=system and set favorites_display=icon-only, got %+v", patched)
	}
}

func TestPreferencesRejectsOversizePayload(t *testing.T) {
	_, _, sess, h := newPrefsTestEnv(t)

	oversize := `{"default_region":"` + strings.Repeat("a", 65537) + `"}`
	req := httptest.NewRequest(http.MethodPut, "/api/console/preferences", bytes.NewBufferString(oversize))
	req.Host = sess.ID + ".console.localhost:8080"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversize payload, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestPreferencesRejectsInvalidEnums(t *testing.T) {
	_, _, sess, h := newPrefsTestEnv(t)

	cases := []struct {
		name string
		body string
	}{
		{"invalid theme_mode", `{"theme_mode":"neon"}`},
		{"invalid density_mode", `{"density_mode":"ultra"}`},
		{"invalid favorites_display", `{"favorites_display":"badges"}`},
		{"invalid favorites_size", `{"favorites_size":"huge"}`},
		{"invalid account_colors value", `{"account_colors":{"111111111111":"chartreuse"}}`},
		{"malformed json", `{not-json`},
		{"non-object json", `["a","b"]`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPut, "/api/console/preferences", strings.NewReader(tc.body))
			req.Host = sess.ID + ".console.localhost:8080"
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s: expected 400, got %d: %s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestPreferencesNilStoreHandledCleanly(t *testing.T) {
	_, sm, sess, _ := newPrefsTestEnv(t)
	h := New(Deps{Sessions: sm})

	getReq := httptest.NewRequest(http.MethodGet, "/api/console/preferences", nil)
	getReq.Host = sess.ID + ".console.localhost:8080"
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET with nil store: expected 200 defaults, got %d: %s", getRec.Code, getRec.Body.String())
	}

	putReq := httptest.NewRequest(http.MethodPut, "/api/console/preferences", strings.NewReader(`{"theme_mode":"dark"}`))
	putReq.Host = sess.ID + ".console.localhost:8080"
	putRec := httptest.NewRecorder()
	h.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("PUT with nil store: expected 503, got %d: %s", putRec.Code, putRec.Body.String())
	}
}
