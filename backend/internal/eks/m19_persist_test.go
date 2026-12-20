package eks

import (
	"context"
	"testing"
)

func TestM19SweepOrphansProtectedSkipsProtectedSessions(t *testing.T) {
	ctx := context.Background()
	svc, driver, _, _, _ := setupEKS(t)

	_ = svc.store.PutCluster(ctx, "prot1234-extra", Cluster{Name: "prod", AccountID: "111111111111", Region: "us-east-1", KindClusterName: "arena-prot1234-prod"})
	_ = svc.store.PutCluster(ctx, "actv5678", Cluster{Name: "dev", AccountID: "111111111111", Region: "us-east-1", KindClusterName: "arena-actv5678-dev"})
	_ = svc.store.PutCluster(ctx, "prot1234-evil", Cluster{Name: "evil", AccountID: "111111111111", Region: "us-east-1", KindClusterName: "arena-prot1234-evil"})

	driver.Clusters["arena-prot1234-prod"] = CreateKindClusterReq{KindName: "arena-prot1234-prod"}
	driver.Clusters["arena-actv5678-dev"] = CreateKindClusterReq{KindName: "arena-actv5678-dev"}
	driver.Clusters["arena-prot1234-evil"] = CreateKindClusterReq{KindName: "arena-prot1234-evil"}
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
	if _, ok := driver.Clusters["arena-prot1234-evil"]; ok {
		t.Fatalf("expected colliding-prefix unprotected cluster arena-prot1234-evil to be deleted")
	}
	if _, ok := driver.Clusters["arena-orph9999-old"]; ok {
		t.Fatalf("expected orphan cluster arena-orph9999-old to be deleted")
	}
}

func TestM19StopSessionDoesNotDeleteTruncatedPrefixNeighbor(t *testing.T) {
	ctx := context.Background()
	svc, driver, _, _, _ := setupEKS(t)

	_ = svc.store.PutCluster(ctx, "prot1234-extra", Cluster{Name: "prod", AccountID: "111111111111", Region: "us-east-1", KindClusterName: "arena-prot1234-prod"})
	_ = svc.store.PutCluster(ctx, "prot1234-evil", Cluster{Name: "evil", AccountID: "111111111111", Region: "us-east-1", KindClusterName: "arena-prot1234-evil"})
	driver.Clusters["arena-prot1234-prod"] = CreateKindClusterReq{KindName: "arena-prot1234-prod"}
	driver.Clusters["arena-prot1234-evil"] = CreateKindClusterReq{KindName: "arena-prot1234-evil"}

	if err := svc.StopSession(ctx, "prot1234-evil"); err != nil {
		t.Fatalf("StopSession: %v", err)
	}
	if _, ok := driver.Clusters["arena-prot1234-evil"]; ok {
		t.Fatalf("expected arena-prot1234-evil to be deleted")
	}
	if _, ok := driver.Clusters["arena-prot1234-prod"]; !ok {
		t.Fatalf("expected neighbor cluster arena-prot1234-prod to be preserved")
	}
}
