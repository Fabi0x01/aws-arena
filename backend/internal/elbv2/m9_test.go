package elbv2

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestELBv2M9ModifyAttributesSubnetsSGsAndTags(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "elb_m9.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	ec2Store := ec2cp.NewStore(d)
	rec := reconciler.New(fake, ec2Store, reconciler.Config{RouterImage: "aws-arena/vpc-router:local"})
	svc := NewService(NewStore(d), ec2Store, rec, fake)

	ctx := context.Background()
	sid := "s-elb-m9"
	acct1 := "111111111111"
	acct2 := "222222222222"
	c1 := &sts.CallerIdentity{SessionID: sid, AccountID: acct1}
	c2 := &sts.CallerIdentity{SessionID: sid, AccountID: acct2}

	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct1, Region: "us-east-1", CidrBlock: "10.0.0.0/16"})
	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "vpc", "vpc-2", ec2cp.VPC{ID: "vpc-2", AccountID: acct1, Region: "us-east-1", CidrBlock: "10.1.0.0/16"})
	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", AccountID: acct1, Region: "us-east-1", CidrBlock: "10.0.1.0/24", AvailabilityZone: "us-east-1a"})
	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "subnet", "sub-2", ec2cp.Subnet{ID: "sub-2", VpcID: "vpc-1", AccountID: acct1, Region: "us-east-1", CidrBlock: "10.0.2.0/24", AvailabilityZone: "us-east-1b"})
	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "subnet", "sub-other", ec2cp.Subnet{ID: "sub-other", VpcID: "vpc-2", AccountID: acct1, Region: "us-east-1", CidrBlock: "10.1.1.0/24", AvailabilityZone: "us-east-1a"})
	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "sg", "sg-1", ec2cp.SecurityGroup{ID: "sg-1", VpcID: "vpc-1", AccountID: acct1, Region: "us-east-1"})
	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "sg", "sg-2", ec2cp.SecurityGroup{ID: "sg-2", VpcID: "vpc-1", AccountID: acct1, Region: "us-east-1"})
	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "sg", "sg-other", ec2cp.SecurityGroup{ID: "sg-other", VpcID: "vpc-2", AccountID: acct1, Region: "us-east-1"})

	call := func(c *sts.CallerIdentity, vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "elasticloadbalancing", Operation: vals.Get("Action"), Region: "us-east-1", Protocol: "query"}
		svc.HandleAWS(rr, req, p, c)
		return rr
	}

	lbARN := extractTag(call(c1, url.Values{"Action": {"CreateLoadBalancer"}, "Name": {"app"}, "Subnets.member.1": {"sub-1"}, "SecurityGroups.member.1": {"sg-1"}}).Body.String(), "LoadBalancerArn")
	tgARN := extractTag(call(c1, url.Values{"Action": {"CreateTargetGroup"}, "Name": {"tg-app"}, "VpcId": {"vpc-1"}, "Port": {"8080"}}).Body.String(), "TargetGroupArn")
	lsARN := extractTag(call(c1, url.Values{"Action": {"CreateListener"}, "LoadBalancerArn": {lbARN}, "Port": {"80"}, "Protocol": {"HTTP"}, "DefaultActions.member.1.Type": {"fixed-response"}, "DefaultActions.member.1.FixedResponseConfig.StatusCode": {"200"}, "DefaultActions.member.1.FixedResponseConfig.MessageBody": {"ok"}}).Body.String(), "ListenerArn")
	rlARN := extractTag(call(c1, url.Values{"Action": {"CreateRule"}, "ListenerArn": {lsARN}, "Priority": {"10"}, "Conditions.member.1.Field": {"path-pattern"}, "Conditions.member.1.Values.member.1": {"/v1/*"}, "Actions.member.1.Type": {"fixed-response"}, "Actions.member.1.FixedResponseConfig.StatusCode": {"200"}, "Actions.member.1.FixedResponseConfig.MessageBody": {"v1"}}).Body.String(), "RuleArn")

	// LB Attributes
	if r := call(c1, url.Values{"Action": {"ModifyLoadBalancerAttributes"}, "LoadBalancerArn": {lbARN}, "Attributes.member.1.Key": {"idle_timeout.timeout_seconds"}, "Attributes.member.1.Value": {"120"}}); r.Code != 200 || !strings.Contains(r.Body.String(), "120") {
		t.Fatalf("ModifyLoadBalancerAttributes failed: %d %s", r.Code, r.Body.String())
	}
	if r := call(c1, url.Values{"Action": {"DescribeLoadBalancerAttributes"}, "LoadBalancerArn": {lbARN}}); r.Code != 200 || !strings.Contains(r.Body.String(), "idle_timeout.timeout_seconds") {
		t.Fatalf("DescribeLoadBalancerAttributes failed: %d %s", r.Code, r.Body.String())
	}

	// TG Modify & Attributes
	if r := call(c1, url.Values{"Action": {"ModifyTargetGroup"}, "TargetGroupArn": {tgARN}, "HealthCheckPath": {"/healthz"}, "HealthCheckIntervalSeconds": {"15"}, "HealthyThresholdCount": {"2"}, "Matcher.HttpCode": {"200-299"}}); r.Code != 200 || !strings.Contains(r.Body.String(), "/healthz") || !strings.Contains(r.Body.String(), "<HttpCode>200-299</HttpCode>") {
		t.Fatalf("ModifyTargetGroup failed: %d %s", r.Code, r.Body.String())
	}
	if r := call(c1, url.Values{"Action": {"ModifyTargetGroup"}, "TargetGroupArn": {tgARN}, "HealthCheckPath": {"/bad path"}}); r.Code != 400 {
		t.Fatalf("expected 400 for invalid HealthCheckPath, got %d", r.Code)
	}
	if r := call(c1, url.Values{"Action": {"ModifyTargetGroupAttributes"}, "TargetGroupArn": {tgARN}, "Attributes.member.1.Key": {"deregistration_delay.timeout_seconds"}, "Attributes.member.1.Value": {"30"}}); r.Code != 200 || !strings.Contains(r.Body.String(), "30") {
		t.Fatalf("ModifyTargetGroupAttributes failed: %d %s", r.Code, r.Body.String())
	}

	// ModifyListener & ModifyRule
	if r := call(c1, url.Values{"Action": {"ModifyListener"}, "ListenerArn": {lsARN}, "Port": {"8081"}}); r.Code != 200 || !strings.Contains(r.Body.String(), "8081") || !strings.Contains(r.Body.String(), "<DefaultActions>") {
		t.Fatalf("ModifyListener failed: %d %s", r.Code, r.Body.String())
	}
	if r := call(c1, url.Values{"Action": {"ModifyRule"}, "RuleArn": {rlARN}, "Conditions.member.1.Field": {"path-pattern"}, "Conditions.member.1.Values.member.1": {"/v2/*"}}); r.Code != 200 || !strings.Contains(r.Body.String(), "<Conditions>") || !strings.Contains(r.Body.String(), "<Actions>") {
		t.Fatalf("ModifyRule failed: %d %s", r.Code, r.Body.String())
	}

	// SetSecurityGroups & SetSubnets same-VPC enforcement
	if r := call(c1, url.Values{"Action": {"SetSecurityGroups"}, "LoadBalancerArn": {lbARN}, "SecurityGroups.member.1": {"sg-2"}}); r.Code != 200 || !strings.Contains(r.Body.String(), "sg-2") {
		t.Fatalf("SetSecurityGroups failed: %d %s", r.Code, r.Body.String())
	}
	if r := call(c1, url.Values{"Action": {"SetSecurityGroups"}, "LoadBalancerArn": {lbARN}, "SecurityGroups.member.1": {"sg-other"}}); r.Code != 400 {
		t.Fatalf("expected cross-VPC SetSecurityGroups rejected, got %d", r.Code)
	}
	if r := call(c1, url.Values{"Action": {"SetSubnets"}, "LoadBalancerArn": {lbARN}, "Subnets.member.1": {"sub-2"}}); r.Code != 200 || !strings.Contains(r.Body.String(), "us-east-1b") {
		t.Fatalf("SetSubnets failed: %d %s", r.Code, r.Body.String())
	}
	if r := call(c1, url.Values{"Action": {"SetSubnets"}, "LoadBalancerArn": {lbARN}, "Subnets.member.1": {"sub-other"}}); r.Code != 400 {
		t.Fatalf("expected cross-VPC SetSubnets rejected, got %d", r.Code)
	}
	if r := call(c1, url.Values{"Action": {"SetSecurityGroups"}, "LoadBalancerArn": {lbARN}}); r.Code != 400 {
		t.Fatalf("expected empty SetSecurityGroups rejected, got %d", r.Code)
	}
	if r := call(c1, url.Values{"Action": {"SetSubnets"}, "LoadBalancerArn": {lbARN}}); r.Code != 400 {
		t.Fatalf("expected empty SetSubnets rejected, got %d", r.Code)
	}

	// Tags for LB, TG, listener, rule + cross-account isolation
	for _, arn := range []string{lbARN, tgARN, lsARN, rlARN} {
		if r := call(c1, url.Values{"Action": {"AddTags"}, "ResourceArns.member.1": {arn}, "Tags.member.1.Key": {"env"}, "Tags.member.1.Value": {"stage"}}); r.Code != 200 {
			t.Fatalf("AddTags(%s) failed: %d %s", arn, r.Code, r.Body.String())
		}
		if r := call(c1, url.Values{"Action": {"DescribeTags"}, "ResourceArns.member.1": {arn}}); r.Code != 200 || !strings.Contains(r.Body.String(), "stage") {
			t.Fatalf("DescribeTags(%s) failed: %d %s", arn, r.Code, r.Body.String())
		}
		if r := call(c2, url.Values{"Action": {"DescribeTags"}, "ResourceArns.member.1": {arn}}); r.Code != 400 {
			t.Fatalf("expected cross-account DescribeTags rejected for %s, got %d", arn, r.Code)
		}
		if r := call(c1, url.Values{"Action": {"RemoveTags"}, "ResourceArns.member.1": {arn}, "TagKeys.member.1": {"env"}}); r.Code != 200 {
			t.Fatalf("RemoveTags(%s) failed: %d %s", arn, r.Code, r.Body.String())
		}
	}
}
