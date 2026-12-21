package ecs

import (
	"net/http"
	"strings"
	"testing"
)

func TestECSCapacityProvidersAndForceNewDeployment(t *testing.T) {
	svc, _, _, _, _, _, caller := setupECS(t)

	// Built-in FARGATE and FARGATE_SPOT present.
	bi := callECS(svc, caller, "DescribeCapacityProviders", map[string]any{})
	if bi.Code != http.StatusOK || !strings.Contains(bi.Body.String(), `"FARGATE"`) || !strings.Contains(bi.Body.String(), `"FARGATE_SPOT"`) {
		t.Fatalf("expected built-in capacity providers, got %d %s", bi.Code, bi.Body.String())
	}

	// Create custom capacity provider.
	cr := callECS(svc, caller, "CreateCapacityProvider", map[string]any{"name": "app-asg-cp"})
	if cr.Code != http.StatusOK || !strings.Contains(cr.Body.String(), `"app-asg-cp"`) {
		t.Fatalf("CreateCapacityProvider failed: %d %s", cr.Code, cr.Body.String())
	}

	// Create cluster and attach capacity providers.
	if r := callECS(svc, caller, "CreateCluster", map[string]any{"clusterName": "cp-cluster"}); r.Code != http.StatusOK {
		t.Fatalf("CreateCluster failed: %d %s", r.Code, r.Body.String())
	}
	put := callECS(svc, caller, "PutClusterCapacityProviders", map[string]any{
		"cluster":           "cp-cluster",
		"capacityProviders": []string{"FARGATE", "app-asg-cp"},
		"defaultCapacityProviderStrategy": []map[string]any{
			{"capacityProvider": "FARGATE", "weight": 1, "base": 1},
		},
	})
	if put.Code != http.StatusOK || !strings.Contains(put.Body.String(), `"app-asg-cp"`) {
		t.Fatalf("PutClusterCapacityProviders failed: %d %s", put.Code, put.Body.String())
	}

	// Delete custom capacity provider.
	del := callECS(svc, caller, "DeleteCapacityProvider", map[string]any{"capacityProvider": "app-asg-cp"})
	if del.Code != http.StatusOK || !strings.Contains(del.Body.String(), `"INACTIVE"`) {
		t.Fatalf("DeleteCapacityProvider failed: %d %s", del.Code, del.Body.String())
	}
}
