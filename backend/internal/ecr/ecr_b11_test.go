package ecr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestECRPullThroughCacheAndRegistryScanning(t *testing.T) {
	svc, _, _, caller, _ := setupECR(t)

	// Default registry scanning config is BASIC.
	getDef := callECR(svc, caller, "GetRegistryScanningConfiguration", map[string]any{})
	if getDef.Code != http.StatusOK || !strings.Contains(getDef.Body.String(), `"scanType":"BASIC"`) {
		t.Fatalf("expected default BASIC scanning, got %d %s", getDef.Code, getDef.Body.String())
	}

	// Update to ENHANCED with rule.
	putScan := callECR(svc, caller, "PutRegistryScanningConfiguration", map[string]any{
		"scanType": "ENHANCED",
		"rules": []map[string]any{{
			"scanFrequency":     "CONTINUOUS_SCAN",
			"repositoryFilters": []map[string]any{{"filter": "prod/*", "filterType": "WILDCARD"}},
		}},
	})
	if putScan.Code != http.StatusOK || !strings.Contains(putScan.Body.String(), `"scanType":"ENHANCED"`) {
		t.Fatalf("PutRegistryScanningConfiguration failed: %d %s", putScan.Code, putScan.Body.String())
	}
	getScan := callECR(svc, caller, "GetRegistryScanningConfiguration", map[string]any{})
	if !strings.Contains(getScan.Body.String(), `"CONTINUOUS_SCAN"`) || !strings.Contains(getScan.Body.String(), `"prod/*"`) {
		t.Fatalf("GetRegistryScanningConfiguration mismatch: %s", getScan.Body.String())
	}

	// Pull-through cache rule CRUD.
	cr := callECR(svc, caller, "CreatePullThroughCacheRule", map[string]any{
		"ecrRepositoryPrefix": "ecr-public",
		"upstreamRegistryUrl": "public.ecr.aws",
		"upstreamRegistry":    "ecr-public",
	})
	if cr.Code != http.StatusOK {
		t.Fatalf("CreatePullThroughCacheRule failed: %d %s", cr.Code, cr.Body.String())
	}
	if dup := callECR(svc, caller, "CreatePullThroughCacheRule", map[string]any{
		"ecrRepositoryPrefix": "ecr-public",
		"upstreamRegistryUrl": "public.ecr.aws",
	}); dup.Code != http.StatusBadRequest {
		t.Fatalf("expected duplicate error, got %d %s", dup.Code, dup.Body.String())
	}
	desc := callECR(svc, caller, "DescribePullThroughCacheRules", map[string]any{})
	if desc.Code != http.StatusOK || !strings.Contains(desc.Body.String(), "public.ecr.aws") {
		t.Fatalf("DescribePullThroughCacheRules failed: %d %s", desc.Code, desc.Body.String())
	}
	del := callECR(svc, caller, "DeletePullThroughCacheRule", map[string]any{"ecrRepositoryPrefix": "ecr-public"})
	if del.Code != http.StatusOK {
		t.Fatalf("DeletePullThroughCacheRule failed: %d %s", del.Code, del.Body.String())
	}
	if miss := callECR(svc, caller, "DescribePullThroughCacheRules", map[string]any{"ecrRepositoryPrefixes": []string{"ecr-public"}}); miss.Code != http.StatusBadRequest {
		t.Fatalf("expected not found after delete, got %d %s", miss.Code, miss.Body.String())
	}
}

func TestB11ECRLifecycleGCPullThroughAndTrivyParser(t *testing.T) {
	ctx := context.Background()
	svc, _, _, caller, _ := setupECR(t)

	// 1. ApplyLifecyclePolicies removes expired images & unreferenced blobs on disk.
	callECR(svc, caller, "CreateRepository", map[string]any{"repositoryName": "gc-repo"})
	oldBlob := []byte("old-layer-bytes")
	newBlob := []byte("new-layer-bytes")
	oldSum := sha256.Sum256(oldBlob)
	newSum := sha256.Sum256(newBlob)
	oldDigest := "sha256:" + hex.EncodeToString(oldSum[:])
	newDigest := "sha256:" + hex.EncodeToString(newSum[:])
	oldManifest := []byte(`{"schemaVersion":2,"config":{"digest":"` + oldDigest + `"},"layers":[]}`)
	newManifest := []byte(`{"schemaVersion":2,"config":{"digest":"` + newDigest + `"},"layers":[]}`)
	oldMSum := sha256.Sum256(oldManifest)
	newMSum := sha256.Sum256(newManifest)
	oldMDigest := "sha256:" + hex.EncodeToString(oldMSum[:])
	newMDigest := "sha256:" + hex.EncodeToString(newMSum[:])

	for _, pair := range []struct {
		d string
		b []byte
	}{{oldDigest, oldBlob}, {newDigest, newBlob}} {
		p := svc.blobPath(caller.SessionID, caller.AccountID, pair.d)
		_ = os.MkdirAll(p[:strings.LastIndex(p, "/")], 0o755)
		_ = os.WriteFile(p, pair.b, 0o644)
	}
	_ = svc.writeManifestFile(caller.SessionID, caller.AccountID, oldMDigest, "application/vnd.oci.image.manifest.v1+json", oldManifest)
	_ = svc.writeManifestFile(caller.SessionID, caller.AccountID, newMDigest, "application/vnd.oci.image.manifest.v1+json", newManifest)
	now := float64(time.Now().UTC().Unix())
	_ = svc.store.PutImage(ctx, caller.SessionID, caller.AccountID, "us-east-1", "gc-repo", oldMDigest, "v1", "application/vnd.oci.image.manifest.v1+json", int64(len(oldManifest)), now-100)
	_ = svc.store.PutImage(ctx, caller.SessionID, caller.AccountID, "us-east-1", "gc-repo", newMDigest, "v2", "application/vnd.oci.image.manifest.v1+json", int64(len(newManifest)), now)

	pol := `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`
	if r := callECR(svc, caller, "PutLifecyclePolicy", map[string]any{"repositoryName": "gc-repo", "lifecyclePolicyText": pol}); r.Code != 200 {
		t.Fatalf("PutLifecyclePolicy failed: %d %s", r.Code, r.Body.String())
	}
	expired, gcFiles, err := svc.ApplyLifecyclePolicies(ctx, caller.SessionID, caller.AccountID, "us-east-1")
	if err != nil || expired != 1 || gcFiles < 2 {
		t.Fatalf("ApplyLifecyclePolicies unexpected: expired=%d gcFiles=%d err=%v", expired, gcFiles, err)
	}
	if _, err := os.Stat(svc.blobPath(caller.SessionID, caller.AccountID, oldDigest)); !os.IsNotExist(err) {
		t.Fatalf("expected unreferenced old blob deleted")
	}

	// 2. Pull-through cache proxies manifest + blob from upstream OCI server.
	cfgBytes := []byte(`{"architecture":"amd64"}`)
	cfgSum := sha256.Sum256(cfgBytes)
	cfgDigest := "sha256:" + hex.EncodeToString(cfgSum[:])
	upManifest := []byte(`{"schemaVersion":2,"config":{"digest":"` + cfgDigest + `","size":24},"layers":[]}`)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/library/alpine/manifests/latest":
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			_, _ = w.Write(upManifest)
		case "/v2/library/alpine/blobs/" + cfgDigest:
			_, _ = w.Write(cfgBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	svc.SetHTTPClient(upstream.Client())
	callECR(svc, caller, "CreatePullThroughCacheRule", map[string]any{
		"ecrRepositoryPrefix": "ptc",
		"upstreamRegistryUrl": upstream.URL,
	})
	rawM, mt, dig, ok := svc.tryPullThroughCache(ctx, caller.SessionID, caller.AccountID, "us-east-1", "ptc/library/alpine", "latest")
	if !ok || string(rawM) != string(upManifest) || dig == "" || mt == "" {
		t.Fatalf("tryPullThroughCache failed: ok=%v dig=%s mt=%s", ok, dig, mt)
	}
	if gotBlob, err := os.ReadFile(svc.blobPath(caller.SessionID, caller.AccountID, cfgDigest)); err != nil || string(gotBlob) != string(cfgBytes) {
		t.Fatalf("expected cached upstream blob, got %q err=%v", string(gotBlob), err)
	}

	// 3. parseTrivyReportJSON parses real Trivy JSON output.
	trivyJSON := []byte(`{"Results":[{"Vulnerabilities":[{"VulnerabilityID":"CVE-2025-1234","Severity":"high","Title":"OpenSSL issue","PrimaryURL":"https://nvd.nist.gov/vuln/detail/CVE-2025-1234"}]}]}`)
	findings, counts := parseTrivyReportJSON(trivyJSON)
	if len(findings) != 1 || findings[0].Name != "CVE-2025-1234" || findings[0].Severity != "HIGH" || counts["HIGH"] != 1 {
		t.Fatalf("parseTrivyReportJSON unexpected: %+v %+v", findings, counts)
	}
}
