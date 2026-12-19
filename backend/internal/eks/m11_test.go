package eks

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

func TestM11EKSUpdatesAddonsTagsOIDCAndPodLogs(t *testing.T) {
	svc, _, _, admin, _ := setupEKS(t)
	call := func(method, path string, body map[string]any) *httptest.ResponseRecorder {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIA1234/20261219/us-east-1/eks/aws4_request, SignedHeaders=host, Signature=deadbeef")
		p, err := gateway.ClassifyRequest(req, raw)
		if err != nil {
			t.Fatalf("ClassifyRequest(%s %s): %v", method, path, err)
		}
		rec := httptest.NewRecorder()
		if !svc.HandleAWS(rec, req, p, admin) {
			t.Fatalf("EKS did not handle %s %s (op=%s)", method, path, p.Operation)
		}
		return rec
	}

	// Create cluster and verify OIDC issuer URL.
	cr := call(http.MethodPost, "/clusters", map[string]any{
		"name":               "m11-eks",
		"version":            "1.31",
		"roleArn":            "arn:aws:iam::111111111111:role/EksRole",
		"resourcesVpcConfig": map[string]any{"subnetIds": []string{"sub-1"}, "securityGroupIds": []string{"sg-1"}},
	})
	if cr.Code != 200 {
		t.Fatalf("CreateCluster: %d %s", cr.Code, cr.Body.String())
	}
	var crOut struct {
		Cluster Cluster `json:"cluster"`
	}
	_ = json.Unmarshal(cr.Body.Bytes(), &crOut)
	if !strings.HasPrefix(crOut.Cluster.Identity.OIDC.Issuer, "https://oidc.eks.us-east-1.amazonaws.com/id/") {
		t.Fatalf("missing OIDC issuer: %+v", crOut.Cluster.Identity)
	}

	// UpdateClusterVersion & UpdateClusterConfig.
	if rec := call(http.MethodPost, "/clusters/m11-eks/updates", map[string]any{"version": "1.32"}); rec.Code != 200 || !strings.Contains(rec.Body.String(), "VersionUpdate") {
		t.Fatalf("UpdateClusterVersion: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodPost, "/clusters/m11-eks/update-config", map[string]any{
		"resourcesVpcConfig": map[string]any{"endpointPrivateAccess": true, "endpointPublicAccess": false},
	}); rec.Code != 200 {
		t.Fatalf("UpdateClusterConfig: %d %s", rec.Code, rec.Body.String())
	}

	// Nodegroup create + update-config validation + update-version.
	if rec := call(http.MethodPost, "/clusters/m11-eks/node-groups", map[string]any{
		"nodegroupName": "ng1",
		"nodeRole":      "arn:aws:iam::111111111111:role/NodeRole",
		"subnets":       []string{"sub-1"},
		"scalingConfig": map[string]int{"minSize": 1, "maxSize": 3, "desiredSize": 1},
	}); rec.Code != 200 {
		t.Fatalf("CreateNodegroup: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodPost, "/clusters/m11-eks/node-groups/ng1/update-config", map[string]any{
		"scalingConfig": map[string]int{"minSize": 3, "maxSize": 2, "desiredSize": 2},
	}); rec.Code != 400 {
		t.Fatalf("expected 400 for invalid scalingConfig, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodPost, "/clusters/m11-eks/node-groups/ng1/update-config", map[string]any{
		"scalingConfig": map[string]int{"minSize": 1, "maxSize": 4, "desiredSize": 2},
	}); rec.Code != 200 {
		t.Fatalf("UpdateNodegroupConfig: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodPost, "/clusters/m11-eks/node-groups/ng1/update-version", map[string]any{"version": "1.32"}); rec.Code != 200 {
		t.Fatalf("UpdateNodegroupVersion: %d %s", rec.Code, rec.Body.String())
	}

	// Managed Add-ons CRUD.
	if rec := call(http.MethodPost, "/clusters/m11-eks/addons", map[string]any{"addonName": "coredns"}); rec.Code != 200 || !strings.Contains(rec.Body.String(), "ACTIVE") {
		t.Fatalf("CreateAddon: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodGet, "/clusters/m11-eks/addons", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "coredns") {
		t.Fatalf("ListAddons: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodPost, "/clusters/m11-eks/addons/coredns/update", map[string]any{"addonVersion": "v1.11.4-eksbuild.1"}); rec.Code != 200 {
		t.Fatalf("UpdateAddon: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodGet, "/clusters/m11-eks/addons/coredns", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "v1.11.4-eksbuild.1") {
		t.Fatalf("DescribeAddon: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodDelete, "/clusters/m11-eks/addons/coredns", nil); rec.Code != 200 {
		t.Fatalf("DeleteAddon: %d %s", rec.Code, rec.Body.String())
	}

	// Tags CRUD.
	escArn := url.PathEscape(crOut.Cluster.Arn)
	if rec := call(http.MethodPost, "/tags/"+escArn, map[string]any{"tags": map[string]string{"env": "m11"}}); rec.Code != 200 {
		t.Fatalf("TagResource: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodGet, "/tags/"+escArn, nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"m11"`) {
		t.Fatalf("ListTagsForResource: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodDelete, "/tags/"+escArn+"?tagKeys=env", nil); rec.Code != 200 {
		t.Fatalf("UntagResource: %d %s", rec.Code, rec.Body.String())
	}

	// Pod logs + injection rejection.
	ctx := context.Background()
	logs, err := svc.GetPodLogs(ctx, admin.SessionID, admin.AccountID, "m11-eks", "kube-system", "coredns-1", 50)
	if err != nil || !strings.Contains(logs, "fake-logs kube-system/coredns-1") {
		t.Fatalf("GetPodLogs failed: %v %q", err, logs)
	}
	if _, err := svc.GetPodLogs(ctx, admin.SessionID, admin.AccountID, "m11-eks", "kube-system;id", "coredns-1", 50); err == nil {
		t.Fatalf("expected injection namespace rejected")
	}

	// Remediation: cross-region GetPodLogsInRegion rejected.
	if _, err := svc.GetPodLogsInRegion(ctx, admin.SessionID, admin.AccountID, "us-west-2", "m11-eks", "kube-system", "coredns-1", 50); err == nil {
		t.Fatalf("expected cross-region pod logs rejected")
	}

	// Remediation: partial UpdateNodegroupConfig preserves min/max bounds.
	if rec := call(http.MethodPost, "/clusters/m11-eks/node-groups/ng1/update-config", map[string]any{
		"scalingConfig": map[string]int{"desiredSize": 2},
	}); rec.Code != 200 {
		t.Fatalf("expected partial UpdateNodegroupConfig to succeed, got %d %s", rec.Code, rec.Body.String())
	}

	// Remediation: invalid addonName rejected, duplicate addon returns 409, PassRole enforces cross-account & SCP & PassedToService.
	if rec := call(http.MethodPost, "/clusters/m11-eks/addons", map[string]any{"addonName": "bad/name"}); rec.Code != 400 {
		t.Fatalf("expected 400 for addonName containing '/', got %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodPost, "/clusters/m11-eks/addons", map[string]any{"addonName": "vpc-cni"}); rec.Code != 200 {
		t.Fatalf("CreateAddon vpc-cni: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodPost, "/clusters/m11-eks/addons", map[string]any{"addonName": "vpc-cni"}); rec.Code != 409 {
		t.Fatalf("expected 409 duplicate addon, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodPost, "/clusters/m11-eks/addons", map[string]any{
		"addonName":             "kube-proxy",
		"serviceAccountRoleArn": "arn:aws:iam::999999999999:role/CrossAcct",
	}); rec.Code != 400 {
		t.Fatalf("expected 400 for cross-account serviceAccountRoleArn, got %d %s", rec.Code, rec.Body.String())
	}
	// SCP deny on iam:PassRole must block addon role passing.
	svc.SetSCPLookup(func(_ context.Context, _, _ string) (string, [][]iam.PolicyDoc, error) {
		return "999999999999", [][]iam.PolicyDoc{{{
			Version:   "2012-10-17",
			Statement: []iam.Statement{{Effect: "Deny", Action: iam.StringOrSlice{"iam:PassRole"}, Resource: iam.StringOrSlice{"*"}}},
		}}}, nil
	})
	// Ensure evaluator is set so SCP check runs.
	if svc.eval == nil {
		t.Fatalf("expected evaluator configured")
	}
	if rec := call(http.MethodPost, "/clusters/m11-eks/addons", map[string]any{
		"addonName":             "kube-proxy",
		"serviceAccountRoleArn": "arn:aws:iam::111111111111:role/AddonRole",
	}); rec.Code != 403 {
		t.Fatalf("expected 403 when SCP denies iam:PassRole, got %d %s", rec.Code, rec.Body.String())
	}
	// Reset SCP lookup and verify DeleteCluster cascades addons.
	svc.SetSCPLookup(nil)
	if rec := call(http.MethodDelete, "/clusters/m11-eks", nil); rec.Code != 200 {
		t.Fatalf("DeleteCluster: %d %s", rec.Code, rec.Body.String())
	}
	addonsLeft, _ := ListTyped[Addon](ctx, svc.Store(), admin.SessionID, admin.AccountID, "addon")
	if len(addonsLeft) != 0 {
		t.Fatalf("expected addons cascade-deleted, got %+v", addonsLeft)
	}
}
