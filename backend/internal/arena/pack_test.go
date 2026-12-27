package arena

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
)

func loadPackTestRegistry(t *testing.T) *registry.Registry {
	t.Helper()
	reg, err := registry.Load(filepath.Join("..", "..", "..", "registry", "capabilities.yaml"))
	if err != nil {
		t.Fatalf("load registry: %v", err)
	}
	return reg
}

const sampleValidYAML = `id: custom-pack-s3-demo
title: Custom Pack S3 Lab
domain: Storage
difficulty: easy
cert_tracks: [SAA-C03]
summary: Demo imported scenario
briefing: Ensure bucket custom-pack-demo exists.
hints:
  - Create the bucket.
setup_steps:
  - id: b1
    type: aws.call
    service: s3
    action: CreateBucket
    params: { Bucket: custom-pack-demo }
solution_steps:
  - id: b2
    type: aws.call
    service: s3
    action: PutBucketVersioning
    params: { Bucket: custom-pack-demo, Status: Enabled }
checks:
  - id: c1
    label: Bucket exists
    type: aws_resource_assert
    params: { kind: s3_bucket, name: custom-pack-demo }
`

func TestScenarioPackExportImportRoundTripAndGuards(t *testing.T) {
	reg := loadPackTestRegistry(t)
	st, err := db.Open(filepath.Join(t.TempDir(), "pack.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	customStore := NewCustomScenarioStore(st)
	curated, err := LoadScenarios(filepath.Join("..", "..", "..", "scenarios", "m1"), reg)
	if err != nil {
		t.Fatal(err)
	}
	h := NewAPIHandlerWithOptions(nil, curated, nil, APIOptions{
		Registry:    reg,
		CustomStore: customStore,
	})

	// 1. Export curated pack as YAML.
	expReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/arena/packs/export?scope=curated&format=yaml&track=ANS-C01", nil)
	expRec := httptest.NewRecorder()
	h.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusOK || expRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("export YAML status=%d headers=%v", expRec.Code, expRec.Header())
	}
	if !strings.Contains(expRec.Body.String(), ScenarioPackSchemaV1) {
		t.Fatalf("expected schema_version in exported YAML")
	}

	// 2. Curated overwrite must be rejected.
	curatedPack, err := ParseScenarioPack(expRec.Body.Bytes(), "yaml")
	if err != nil {
		t.Fatal(err)
	}
	curatedByID := map[string]ScenarioEnvelope{}
	for _, c := range curated {
		curatedByID[c.ID] = c
	}
	ovRes, err := ImportScenarioPack(context.Background(), curatedPack, PackImportOptions{
		Registry:    reg,
		CuratedByID: curatedByID,
		CustomStore: customStore,
		Overwrite:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ovRes.Imported) != 0 || len(ovRes.Errors) == 0 {
		t.Fatalf("expected curated overwrite rejection, got %+v", ovRes)
	}

	// 3. Dry-run import of standalone YAML must NOT persist.
	dryBody, _ := json.Marshal(map[string]any{"format": "yaml", "content": sampleValidYAML, "dry_run": true})
	dryReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/arena/packs/import", bytes.NewReader(dryBody))
	dryReq.Header.Set("Content-Type", "application/json")
	dryRec := httptest.NewRecorder()
	h.ServeHTTP(dryRec, dryReq)
	if dryRec.Code != http.StatusOK {
		t.Fatalf("dry-run status=%d body=%s", dryRec.Code, dryRec.Body.String())
	}
	if rec, _ := customStore.Get(context.Background(), "custom-pack-s3-demo"); rec != nil {
		t.Fatalf("dry-run must not save scenario")
	}

	// 4. Real import saves with source=imported and proveout_status=unverified.
	impBody, _ := json.Marshal(map[string]any{"format": "yaml", "content": sampleValidYAML, "dry_run": false})
	impReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/arena/packs/import", bytes.NewReader(impBody))
	impReq.Header.Set("Content-Type", "application/json")
	impRec := httptest.NewRecorder()
	h.ServeHTTP(impRec, impReq)
	if impRec.Code != http.StatusCreated {
		t.Fatalf("import status=%d body=%s", impRec.Code, impRec.Body.String())
	}
	saved, _ := customStore.Get(context.Background(), "custom-pack-s3-demo")
	if saved == nil || saved.Source != "imported" || saved.ProveOutStatus != "unverified" {
		t.Fatalf("unexpected saved record: %+v", saved)
	}

	// 5. Re-importing without overwrite returns 409 skipped.
	dupReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/arena/packs/import", bytes.NewReader(impBody))
	dupReq.Header.Set("Content-Type", "application/json")
	dupRec := httptest.NewRecorder()
	h.ServeHTTP(dupRec, dupReq)
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 conflict without overwrite, got %d body=%s", dupRec.Code, dupRec.Body.String())
	}

	// 6. Export custom pack as JSON and re-import with overwrite=true.
	expJSON := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/arena/packs/export?scope=custom&format=json", nil)
	expJSONRec := httptest.NewRecorder()
	h.ServeHTTP(expJSONRec, expJSON)
	if expJSONRec.Code != http.StatusOK || !strings.Contains(expJSONRec.Body.String(), "custom-pack-s3-demo") {
		t.Fatalf("export JSON failed: %d %s", expJSONRec.Code, expJSONRec.Body.String())
	}
	owBody, _ := json.Marshal(map[string]any{"format": "json", "content": expJSONRec.Body.String(), "overwrite": true})
	owReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/arena/packs/import", bytes.NewReader(owBody))
	owReq.Header.Set("Content-Type", "application/json")
	owRec := httptest.NewRecorder()
	h.ServeHTTP(owRec, owReq)
	if owRec.Code != http.StatusCreated {
		t.Fatalf("overwrite import failed: %d %s", owRec.Code, owRec.Body.String())
	}

	// 7. Reject pack > MaxPackScenarios (100).
	big := ScenarioPack{SchemaVersion: ScenarioPackSchemaV1, Name: "big"}
	for i := 0; i <= MaxPackScenarios; i++ {
		big.Scenarios = append(big.Scenarios, ScenarioPackItem{ID: fmt.Sprintf("s-%d", i), YAMLText: sampleValidYAML})
	}
	if _, err := ImportScenarioPack(context.Background(), big, PackImportOptions{Registry: reg}); err == nil {
		t.Fatalf("expected >%d pack rejection", MaxPackScenarios)
	}

	// 8. Reject duplicate IDs and unsupported operations.
	dupPack := ScenarioPack{
		SchemaVersion: ScenarioPackSchemaV1,
		Scenarios: []ScenarioPackItem{
			{ID: "custom-pack-s3-demo", YAMLText: sampleValidYAML},
			{ID: "custom-pack-s3-demo", YAMLText: sampleValidYAML},
		},
	}
	dupRes, err := ImportScenarioPack(context.Background(), dupPack, PackImportOptions{Registry: reg, Overwrite: true})
	if err != nil || len(dupRes.Errors) != 1 || len(dupRes.Imported) != 1 {
		t.Fatalf("expected 1 imported + 1 duplicate error, got %+v err=%v", dupRes, err)
	}

	badOp := strings.Replace(sampleValidYAML, "CreateBucket", "MagicNonexistentOp", 1)
	badOpPack, _ := ParseScenarioPack([]byte(badOp), "yaml")
	badRes, err := ImportScenarioPack(context.Background(), badOpPack, PackImportOptions{Registry: reg})
	if err != nil || len(badRes.Errors) == 0 {
		t.Fatalf("expected unsupported op rejection, got %+v err=%v", badRes, err)
	}

	// 9. Missing schema_version on multi-item pack must be rejected.
	if _, err := ParseScenarioPack([]byte(`{"scenarios":[{"id":"x","yaml_text":"id: x"}]}`), "json"); err == nil {
		t.Fatalf("expected error for missing schema_version")
	}

	// 10. Empty envelope content returns 400 with clear message.
	emptyEnv := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/arena/packs/import", bytes.NewBufferString(`{"format":"yaml","content":"","dry_run":true}`))
	emptyEnv.Header.Set("Content-Type", "application/json")
	emptyRec := httptest.NewRecorder()
	h.ServeHTTP(emptyRec, emptyEnv)
	if emptyRec.Code != http.StatusBadRequest || !strings.Contains(emptyRec.Body.String(), "empty") {
		t.Fatalf("expected 400 empty content, got %d %s", emptyRec.Code, emptyRec.Body.String())
	}

	// 11. Partial failure pack returns 207 Multi-Status.
	partialJSON, _ := json.Marshal(ScenarioPack{
		SchemaVersion: ScenarioPackSchemaV1,
		Name:          "partial",
		Scenarios: []ScenarioPackItem{
			{ID: "custom-pack-s3-demo", YAMLText: sampleValidYAML},
			{ID: "bad-id", YAMLText: badOp},
		},
	})
	partBody, _ := json.Marshal(map[string]any{"format": "json", "content": string(partialJSON), "overwrite": true})
	partReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/arena/packs/import", bytes.NewReader(partBody))
	partReq.Header.Set("Content-Type", "application/json")
	partRec := httptest.NewRecorder()
	h.ServeHTTP(partRec, partReq)
	if partRec.Code != http.StatusMultiStatus {
		t.Fatalf("expected 207 Multi-Status on partial failure, got %d %s", partRec.Code, partRec.Body.String())
	}

	// 12. >4 MiB payload returns 413.
	huge := bytes.Repeat([]byte("a"), (4<<20)+10)
	hugeReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/arena/packs/import", bytes.NewReader(huge))
	hugeReq.Header.Set("Content-Type", "application/json")
	hugeRec := httptest.NewRecorder()
	h.ServeHTTP(hugeRec, hugeReq)
	if hugeRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for >4 MiB payload, got %d", hugeRec.Code)
	}
}
