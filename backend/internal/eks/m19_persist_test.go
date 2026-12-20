package eks

import (
	"context"
	"testing"
)

func TestM19SweepOrphansProtectedSkipsProtectedSessions(t *testing.T) {
	ctx := context.Background()
	svc, driver, _, _, _ := setupEKS(t)

	driver.Clusters["arena-prot1234-prod"] = CreateKindClusterReq{KindName: "arena-prot1234-prod"}
	driver.Clusters["arena-actv5678-dev"] = CreateKindClusterReq{KindName: "arena-actv5678-dev"}
	driver.Clusters["arena-orph9999-old"] = CreateKindClusterReq{KindName: "arena-orph9999-old"}

	err := svc.SweepOrphansProtected(ctx, map[string]bool{
		"prot1234-extra": true,
		"actv5678":       true,
	})
	if err != nil {
		t.Fatalf("SweepOrphansProtected: %v", err)
	}
	if _, ok := driver.Clusters["arena-prot1234-prod"]; !ok {
		t.Fatalf("expected protected cluster arena-prot1234-prod to be preserved")
	}
	if _, ok := driver.Clusters["arena-actv5678-dev"]; !ok {
		t.Fatalf("expected protected cluster arena-actv5678-dev to be preserved")
	}
	if _, ok := driver.Clusters["arena-orph9999-old"]; ok {
		t.Fatalf("expected orphan cluster arena-orph9999-old to be deleted")
	}
}
