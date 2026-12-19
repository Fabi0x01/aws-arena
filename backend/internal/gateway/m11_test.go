package gateway

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestM11EKSRoutesAndECRECSResourceARNs(t *testing.T) {
	sign := func(req *http.Request, svc string) *http.Request {
		req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIA1234/20261219/us-east-1/"+svc+"/aws4_request, SignedHeaders=host, Signature=deadbeef")
		return req
	}
	clArn := url.PathEscape("arn:aws:eks:us-east-1:111111111111:cluster/c1")
	eksCases := []struct {
		method string
		path   string
		wantOp string
	}{
		{http.MethodPost, "/clusters/c1/updates", "UpdateClusterVersion"},
		{http.MethodPost, "/clusters/c1/update-config", "UpdateClusterConfig"},
		{http.MethodPost, "/clusters/c1/node-groups/ng1/update-config", "UpdateNodegroupConfig"},
		{http.MethodPost, "/clusters/c1/node-groups/ng1/update-version", "UpdateNodegroupVersion"},
		{http.MethodPost, "/clusters/c1/addons", "CreateAddon"},
		{http.MethodGet, "/clusters/c1/addons", "ListAddons"},
		{http.MethodGet, "/clusters/c1/addons/coredns", "DescribeAddon"},
		{http.MethodPost, "/clusters/c1/addons/coredns/update", "UpdateAddon"},
		{http.MethodDelete, "/clusters/c1/addons/coredns", "DeleteAddon"},
		{http.MethodPost, "/tags/" + clArn, "TagResource"},
		{http.MethodGet, "/tags/" + clArn, "ListTagsForResource"},
		{http.MethodDelete, "/tags/" + clArn, "UntagResource"},
	}
	for _, tc := range eksCases {
		req := sign(httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`)), "eks")
		p, err := ClassifyRequest(req, []byte(`{}`))
		if err != nil || p.Operation != tc.wantOp {
			t.Fatalf("EKS %s %s -> op=%q err=%v; want %q", tc.method, tc.path, p.Operation, err, tc.wantOp)
		}
	}

	// ECR lowercase resourceArn extracted.
	ecrBody := []byte(`{"resourceArn":"arn:aws:ecr:us-east-1:111111111111:repository/app"}`)
	ecrReq := sign(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(ecrBody))), "ecr")
	ecrReq.Header.Set("X-Amz-Target", "AmazonEC2ContainerRegistry_V20150921.TagResource")
	ep, err := ClassifyRequest(ecrReq, ecrBody)
	if err != nil || len(ep.ResourceARNs) != 1 || ep.ResourceARNs[0] != "arn:aws:ecr:us-east-1:111111111111:repository/app" {
		t.Fatalf("expected ECR resourceArn, got %+v err=%v", ep.ResourceARNs, err)
	}

	// ECS task ARN extracted.
	ecsBody := []byte(`{"task":"arn:aws:ecs:us-east-1:111111111111:task/c1/t1","command":"ls"}`)
	ecsReq := sign(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(ecsBody))), "ecs")
	ecsReq.Header.Set("X-Amz-Target", "AmazonEC2ContainerServiceV20141113.ExecuteCommand")
	sp, err := ClassifyRequest(ecsReq, ecsBody)
	if err != nil || len(sp.ResourceARNs) != 1 || sp.ResourceARNs[0] != "arn:aws:ecs:us-east-1:111111111111:task/c1/t1" {
		t.Fatalf("expected ECS task ARN, got %+v err=%v", sp.ResourceARNs, err)
	}
}
