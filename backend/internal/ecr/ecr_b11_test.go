package ecr

import (
	"net/http"
	"strings"
	"testing"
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
