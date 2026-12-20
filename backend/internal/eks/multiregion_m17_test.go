package eks

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func callEKSRegion(svc *Service, caller *sts.CallerIdentity, region, method, path string, body any) *httptest.ResponseRecorder {
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	gateway.SignRequestV4(req, raw, caller.AccessKeyID, caller.SecretAccessKey, region, "eks", time.Now().UTC())
	p, err := gateway.ClassifyRequest(req, raw)
	if err != nil {
		panic(err)
	}
	rr := httptest.NewRecorder()
	svc.HandleAWS(rr, req, p, caller)
	return rr
}

func TestEKSSameClusterNameAcrossRegionsAndAccounts(t *testing.T) {
	svc, _, stsSvc, admin1, _ := setupEKS(t)
	ctx := httptest.NewRequest(http.MethodGet, "/", nil).Context()

	admin2, err := stsSvc.SeedPrincipal(ctx, admin1.SessionID, "222222222222", "arn:aws:iam::222222222222:role/Admin", false)
	if err != nil {
		t.Fatalf("SeedPrincipal acct2: %v", err)
	}

	makeBody := func(acct string) map[string]any {
		return map[string]any{
			"name":               "prod",
			"roleArn":            "arn:aws:iam::" + acct + ":role/EksRole",
			"resourcesVpcConfig": map[string]any{},
		}
	}

	// Same cluster name "prod" in (acct1, us-east-1), (acct1, eu-west-1), and (acct2, us-east-1).
	r1 := callEKSRegion(svc, admin1, "us-east-1", http.MethodPost, "/clusters", makeBody(admin1.AccountID))
	r2 := callEKSRegion(svc, admin1, "eu-west-1", http.MethodPost, "/clusters", makeBody(admin1.AccountID))
	r3 := callEKSRegion(svc, admin2, "us-east-1", http.MethodPost, "/clusters", makeBody(admin2.AccountID))
	if r1.Code != 200 || r2.Code != 200 || r3.Code != 200 {
		t.Fatalf("expected all 3 same-named clusters created, got codes %d/%d/%d: %s | %s | %s",
			r1.Code, r2.Code, r3.Code, r1.Body.String(), r2.Body.String(), r3.Body.String())
	}

	// Verify distinct ARNs and region isolation on DescribeCluster.
	dEast := callEKSRegion(svc, admin1, "us-east-1", http.MethodGet, "/clusters/prod", nil).Body.String()
	dWest := callEKSRegion(svc, admin1, "eu-west-1", http.MethodGet, "/clusters/prod", nil).Body.String()
	dAcct2 := callEKSRegion(svc, admin2, "us-east-1", http.MethodGet, "/clusters/prod", nil).Body.String()
	if !strings.Contains(dEast, "arn:aws:eks:us-east-1:111111111111:cluster/prod") {
		t.Fatalf("unexpected east DescribeCluster: %s", dEast)
	}
	if !strings.Contains(dWest, "arn:aws:eks:eu-west-1:111111111111:cluster/prod") {
		t.Fatalf("unexpected west DescribeCluster: %s", dWest)
	}
	if !strings.Contains(dAcct2, "arn:aws:eks:us-east-1:222222222222:cluster/prod") {
		t.Fatalf("unexpected acct2 DescribeCluster: %s", dAcct2)
	}

	// Nodegroups with identical names on same-named clusters in 2 regions must not collide.
	ngBody := func(acct string) map[string]any {
		return map[string]any{"nodegroupName": "ng-1", "nodeRole": "arn:aws:iam::" + acct + ":role/NodeRole"}
	}
	if r := callEKSRegion(svc, admin1, "us-east-1", http.MethodPost, "/clusters/prod/nodegroups", ngBody(admin1.AccountID)); r.Code != 200 {
		t.Fatalf("CreateNodegroup east: %d %s", r.Code, r.Body.String())
	}
	if r := callEKSRegion(svc, admin1, "eu-west-1", http.MethodPost, "/clusters/prod/nodegroups", ngBody(admin1.AccountID)); r.Code != 200 {
		t.Fatalf("CreateNodegroup west: %d %s", r.Code, r.Body.String())
	}

	// Deleting "prod" in eu-west-1 MUST leave (acct1, us-east-1) and (acct2, us-east-1) intact.
	if del := callEKSRegion(svc, admin1, "eu-west-1", http.MethodDelete, "/clusters/prod", nil); del.Code != 200 {
		t.Fatalf("DeleteCluster eu-west-1: %d %s", del.Code, del.Body.String())
	}
	if r := callEKSRegion(svc, admin1, "eu-west-1", http.MethodGet, "/clusters/prod", nil); r.Code != 404 {
		t.Fatalf("expected eu-west-1 prod deleted, got %d", r.Code)
	}
	if r := callEKSRegion(svc, admin1, "us-east-1", http.MethodGet, "/clusters/prod", nil); r.Code != 200 {
		t.Fatalf("expected acct1 us-east-1 prod intact, got %d", r.Code)
	}
	if r := callEKSRegion(svc, admin2, "us-east-1", http.MethodGet, "/clusters/prod", nil); r.Code != 200 {
		t.Fatalf("expected acct2 us-east-1 prod intact, got %d", r.Code)
	}
	if r := callEKSRegion(svc, admin1, "us-east-1", http.MethodGet, "/clusters/prod/nodegroups/ng-1", nil); r.Code != 200 {
		t.Fatalf("expected acct1 us-east-1 ng-1 intact, got %d", r.Code)
	}
	if list := callEKSRegion(svc, admin1, "eu-west-1", http.MethodGet, "/clusters", nil).Body.String(); strings.Contains(list, "prod") {
		t.Fatalf("expected eu-west-1 ListClusters empty, got %s", list)
	}
	if list := callEKSRegion(svc, admin1, "us-east-1", http.MethodGet, "/clusters", nil).Body.String(); !strings.Contains(list, "prod") {
		t.Fatalf("expected us-east-1 ListClusters contains prod, got %s", list)
	}
}
