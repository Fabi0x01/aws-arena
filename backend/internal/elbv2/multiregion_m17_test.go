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

func TestELBv2MultiRegionAndAccountIsolation(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "elb-mr.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	fake := dockerctl.NewFakeClient()
	ec2Store := ec2cp.NewStore(d)
	rec := reconciler.New(fake, ec2Store, reconciler.Config{RouterImage: "router:local"})
	svc := NewService(NewStore(d), ec2Store, rec, fake)

	ctx := context.Background()
	sid := "s-elb-mr"
	acct1, acct2 := "111111111111", "222222222222"
	c1 := &sts.CallerIdentity{SessionID: sid, AccountID: acct1}
	c2 := &sts.CallerIdentity{SessionID: sid, AccountID: acct2}

	// VPCs/subnets in 2 regions and 2 accounts.
	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "vpc", "vpc-a1-e", ec2cp.VPC{ID: "vpc-a1-e", AccountID: acct1, Region: "us-east-1", CidrBlock: "10.1.0.0/16"})
	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "subnet", "sub-a1-e", ec2cp.Subnet{ID: "sub-a1-e", VpcID: "vpc-a1-e", AccountID: acct1, Region: "us-east-1", CidrBlock: "10.1.1.0/24"})
	_ = ec2Store.Put(ctx, sid, acct1, "eu-west-1", "vpc", "vpc-a1-w", ec2cp.VPC{ID: "vpc-a1-w", AccountID: acct1, Region: "eu-west-1", CidrBlock: "10.2.0.0/16"})
	_ = ec2Store.Put(ctx, sid, acct1, "eu-west-1", "subnet", "sub-a1-w", ec2cp.Subnet{ID: "sub-a1-w", VpcID: "vpc-a1-w", AccountID: acct1, Region: "eu-west-1", CidrBlock: "10.2.1.0/24"})
	_ = ec2Store.Put(ctx, sid, acct2, "us-east-1", "vpc", "vpc-a2-e", ec2cp.VPC{ID: "vpc-a2-e", AccountID: acct2, Region: "us-east-1", CidrBlock: "10.3.0.0/16"})
	_ = ec2Store.Put(ctx, sid, acct2, "us-east-1", "subnet", "sub-a2-e", ec2cp.Subnet{ID: "sub-a2-e", VpcID: "vpc-a2-e", AccountID: acct2, Region: "us-east-1", CidrBlock: "10.3.1.0/24"})

	call := func(c *sts.CallerIdentity, reg string, vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rr := httptest.NewRecorder()
		svc.HandleAWS(rr, req, &gateway.ParsedRequest{Service: "elasticloadbalancing", Operation: vals.Get("Action"), Region: reg, Protocol: "query"}, c)
		return rr
	}

	// Same LB name "web" succeeds across regions in the same account, while cross-account
	// DNS collision in the same region is rejected to prevent Account B hijacking Account A's LB DNS name.
	lbEast := extractTag(call(c1, "us-east-1", url.Values{"Action": {"CreateLoadBalancer"}, "Name": {"web"}, "Subnets.member.1": {"sub-a1-e"}}).Body.String(), "LoadBalancerArn")
	lbWest := extractTag(call(c1, "eu-west-1", url.Values{"Action": {"CreateLoadBalancer"}, "Name": {"web"}, "Subnets.member.1": {"sub-a1-w"}}).Body.String(), "LoadBalancerArn")
	if dupCross := call(c2, "us-east-1", url.Values{"Action": {"CreateLoadBalancer"}, "Name": {"web"}, "Subnets.member.1": {"sub-a2-e"}}); dupCross.Code != 400 || !strings.Contains(dupCross.Body.String(), "DuplicateLoadBalancerName") {
		t.Fatalf("expected cross-account DNS collision rejected with 400 DuplicateLoadBalancerName, got %d: %s", dupCross.Code, dupCross.Body.String())
	}
	lbAcct2 := extractTag(call(c2, "us-east-1", url.Values{"Action": {"CreateLoadBalancer"}, "Name": {"web-a2"}, "Subnets.member.1": {"sub-a2-e"}}).Body.String(), "LoadBalancerArn")
	if lbEast == "" || lbWest == "" || lbAcct2 == "" {
		t.Fatalf("expected LB creation to succeed: east=%q west=%q acct2=%q", lbEast, lbWest, lbAcct2)
	}

	// Duplicate in same (acct, region) still fails.
	if dup := call(c1, "us-east-1", url.Values{"Action": {"CreateLoadBalancer"}, "Name": {"web"}, "Subnets.member.1": {"sub-a1-e"}}); dup.Code != 400 || !strings.Contains(dup.Body.String(), "DuplicateLoadBalancerName") {
		t.Fatalf("expected duplicate LB in same account+region rejected, got %d: %s", dup.Code, dup.Body.String())
	}

	// DescribeLoadBalancers is region-scoped.
	if body := call(c1, "eu-west-1", url.Values{"Action": {"DescribeLoadBalancers"}}).Body.String(); strings.Contains(body, lbEast) || !strings.Contains(body, lbWest) {
		t.Fatalf("DescribeLoadBalancers eu-west-1 leaked us-east-1 LB: %s", body)
	}

	// Target group & Listener & Rule read/write isolation.
	tgEast := extractTag(call(c1, "us-east-1", url.Values{"Action": {"CreateTargetGroup"}, "Name": {"tg"}, "VpcId": {"vpc-a1-e"}, "Port": {"80"}}).Body.String(), "TargetGroupArn")
	if r := call(c1, "eu-west-1", url.Values{"Action": {"CreateTargetGroup"}, "Name": {"bad"}, "VpcId": {"vpc-a1-e"}, "Port": {"80"}}); r.Code != 400 {
		t.Fatalf("expected cross-region CreateTargetGroup rejected, got %d", r.Code)
	}
	if r := call(c1, "eu-west-1", url.Values{"Action": {"CreateLoadBalancer"}, "Name": {"bad"}, "Subnets.member.1": {"sub-a1-e"}}); r.Code != 400 {
		t.Fatalf("expected cross-region CreateLoadBalancer subnet rejected, got %d", r.Code)
	}
	lsEast := extractTag(call(c1, "us-east-1", url.Values{"Action": {"CreateListener"}, "LoadBalancerArn": {lbEast}, "Port": {"80"}, "Protocol": {"HTTP"}, "DefaultActions.member.1.Type": {"forward"}, "DefaultActions.member.1.TargetGroupArn": {tgEast}}).Body.String(), "ListenerArn")
	if lsEast == "" {
		t.Fatalf("expected CreateListener in us-east-1 to succeed")
	}
	rlEast := extractTag(call(c1, "us-east-1", url.Values{"Action": {"CreateRule"}, "ListenerArn": {lsEast}, "Priority": {"1"}, "Actions.member.1.Type": {"forward"}, "Actions.member.1.TargetGroupArn": {tgEast}}).Body.String(), "RuleArn")
	if rlEast == "" {
		t.Fatalf("expected CreateRule in us-east-1 to succeed")
	}
	if body := call(c1, "eu-west-1", url.Values{"Action": {"DescribeTargetGroups"}}).Body.String(); strings.Contains(body, tgEast) {
		t.Fatalf("DescribeTargetGroups eu-west-1 leaked us-east-1 TG: %s", body)
	}
	if body := call(c1, "eu-west-1", url.Values{"Action": {"DescribeListeners"}}).Body.String(); strings.Contains(body, lsEast) {
		t.Fatalf("DescribeListeners eu-west-1 leaked us-east-1 listener: %s", body)
	}
	if body := call(c1, "eu-west-1", url.Values{"Action": {"DescribeRules"}}).Body.String(); strings.Contains(body, rlEast) {
		t.Fatalf("DescribeRules eu-west-1 leaked us-east-1 rule: %s", body)
	}
	if r := call(c1, "eu-west-1", url.Values{"Action": {"CreateListener"}, "LoadBalancerArn": {lbEast}, "Port": {"8080"}, "Protocol": {"HTTP"}}); r.Code != 400 {
		t.Fatalf("expected cross-region CreateListener rejected, got %d", r.Code)
	}
	if r := call(c1, "eu-west-1", url.Values{"Action": {"CreateRule"}, "ListenerArn": {lsEast}, "Priority": {"2"}}); r.Code != 400 {
		t.Fatalf("expected cross-region CreateRule rejected, got %d", r.Code)
	}

	// Store upsert must reject cross-account/cross-region overwrite of existing ID.
	if err := svc.Store().Put(ctx, sid, acct2, "us-east-1", "lb", lbEast, LoadBalancer{ARN: lbEast}); err == nil {
		t.Fatalf("expected cross-account elbv2 Store.Put overwrite denied")
	}
	if err := svc.Store().Put(ctx, sid, acct1, "eu-west-1", "lb", lbEast, LoadBalancer{ARN: lbEast}); err == nil {
		t.Fatalf("expected cross-region elbv2 Store.Put overwrite denied")
	}
}
