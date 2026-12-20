package gateway

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestM13Route53ACMWAFAndASGClassification(t *testing.T) {
	sigAuth := func(svc, region string) string {
		return "AWS4-HMAC-SHA256 Credential=AKIA1234/20261219/" + region + "/" + svc + "/aws4_request, SignedHeaders=host, Signature=deadbeef"
	}

	r53Cases := []struct {
		method, path, wantOp, wantARN string
	}{
		{http.MethodPost, "/2013-04-01/hostedzone", "CreateHostedZone", "*"},
		{http.MethodGet, "/2013-04-01/hostedzone", "ListHostedZones", "*"},
		{http.MethodGet, "/2013-04-01/hostedzone/Z123", "GetHostedZone", "arn:aws:route53:::hostedzone/Z123"},
		{http.MethodDelete, "/2013-04-01/hostedzone/Z123", "DeleteHostedZone", "arn:aws:route53:::hostedzone/Z123"},
		{http.MethodPost, "/2013-04-01/hostedzone/Z123/rrset", "ChangeResourceRecordSets", "arn:aws:route53:::hostedzone/Z123"},
		{http.MethodGet, "/2013-04-01/hostedzone/Z123/rrset", "ListResourceRecordSets", "arn:aws:route53:::hostedzone/Z123"},
		{http.MethodPost, "/2013-04-01/hostedzone/Z123/associatevpc", "AssociateVPCWithHostedZone", "arn:aws:route53:::hostedzone/Z123"},
		{http.MethodPost, "/2013-04-01/hostedzone/Z123/disassociatevpc", "DisassociateVPCFromHostedZone", "arn:aws:route53:::hostedzone/Z123"},
		{http.MethodPost, "/2013-04-01/healthcheck", "CreateHealthCheck", "*"},
		{http.MethodGet, "/2013-04-01/healthcheck", "ListHealthChecks", "*"},
		{http.MethodGet, "/2013-04-01/healthcheck/hc-1", "GetHealthCheck", "arn:aws:route53:::healthcheck/hc-1"},
		{http.MethodPatch, "/2013-04-01/healthcheck/hc-1", "UpdateHealthCheck", "arn:aws:route53:::healthcheck/hc-1"},
		{http.MethodPost, "/2013-04-01/healthcheck/hc-1", "UpdateHealthCheck", "arn:aws:route53:::healthcheck/hc-1"},
		{http.MethodGet, "/2013-04-01/healthcheck/hc-1/status", "GetHealthCheckStatus", "arn:aws:route53:::healthcheck/hc-1"},
		{http.MethodDelete, "/2013-04-01/healthcheck/hc-1", "DeleteHealthCheck", "arn:aws:route53:::healthcheck/hc-1"},
	}
	for _, tc := range r53Cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Authorization", sigAuth("route53", "us-east-1"))
		p, err := ClassifyRequest(req, nil)
		if err != nil {
			t.Fatalf("route53 %s %s: %v", tc.method, tc.path, err)
		}
		if p.Operation != tc.wantOp || p.Action != "route53:"+tc.wantOp || p.ResourceARNs[0] != tc.wantARN {
			t.Fatalf("route53 %s %s: got op=%s action=%s arns=%v, want %s/%s", tc.method, tc.path, p.Operation, p.Action, p.ResourceARNs, tc.wantOp, tc.wantARN)
		}
	}

	// ACM + WAFv2 JSON 1.1 ARNs.
	acmReq := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(`{"CertificateArn":"arn:aws:acm:us-east-1:111111111111:certificate/c1"}`)))
	acmReq.Header.Set("Authorization", sigAuth("acm", "us-east-1"))
	acmReq.Header.Set("X-Amz-Target", "CertificateManager.DescribeCertificate")
	ap, err := ClassifyRequest(acmReq, []byte(`{"CertificateArn":"arn:aws:acm:us-east-1:111111111111:certificate/c1"}`))
	if err != nil || ap.Action != "acm:DescribeCertificate" || ap.ResourceARNs[0] != "arn:aws:acm:us-east-1:111111111111:certificate/c1" {
		t.Fatalf("acm classify: err=%v p=%+v", err, ap)
	}

	wafReq := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(`{"WebACLArn":"arn:aws:wafv2:us-east-1:111111111111:regional/webacl/a/1","ResourceArn":"arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/lb/1"}`)))
	wafReq.Header.Set("Authorization", sigAuth("wafv2", "us-east-1"))
	wafReq.Header.Set("X-Amz-Target", "AWSWAF_20190729.AssociateWebACL")
	wp, err := ClassifyRequest(wafReq, []byte(`{"WebACLArn":"arn:aws:wafv2:us-east-1:111111111111:regional/webacl/a/1","ResourceArn":"arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/lb/1"}`))
	if err != nil || wp.Action != "wafv2:AssociateWebACL" || len(wp.ResourceARNs) != 2 {
		t.Fatalf("wafv2 classify: err=%v p=%+v", err, wp)
	}

	// Encoded %2F bypass attempt must classify to the same zone ID the handler cuts at.
	bypassReq := httptest.NewRequest(http.MethodDelete, "/2013-04-01/hostedzone/Z123%2Fbypass", nil)
	bypassReq.Header.Set("Authorization", sigAuth("route53", "us-east-1"))
	bp, err := ClassifyRequest(bypassReq, nil)
	if err != nil || bp.ResourceARNs[0] != "arn:aws:route53:::hostedzone/Z123" {
		t.Fatalf("expected %%2F normalized to Z123, got err=%v arns=%v", err, bp.ResourceARNs)
	}

	// Auto Scaling Query XML ARN.
	asgBody := []byte("Action=SetDesiredCapacity&AutoScalingGroupName=web-asg&DesiredCapacity=2")
	asgReq := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(asgBody))
	asgReq.Header.Set("Authorization", sigAuth("autoscaling", "us-east-1"))
	asgReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	asgp, err := ClassifyRequest(asgReq, asgBody)
	if err != nil || asgp.Action != "autoscaling:SetDesiredCapacity" || asgp.ResourceARNs[0] != "arn:aws:autoscaling:us-east-1:*:autoScalingGroup:*:autoScalingGroupName/web-asg" {
		t.Fatalf("autoscaling classify: err=%v p=%+v", err, asgp)
	}
}
