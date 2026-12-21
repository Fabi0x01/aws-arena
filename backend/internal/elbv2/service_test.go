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

func extractTag(xmlBody, tag string) string {
	o := "<" + tag + ">"
	c := "</" + tag + ">"
	i := strings.Index(xmlBody, o)
	if i < 0 {
		return ""
	}
	i += len(o)
	j := strings.Index(xmlBody[i:], c)
	if j < 0 {
		return ""
	}
	return xmlBody[i : i+j]
}

func TestELBv2HealthCheckRoutingIsolationAndTCPProxy(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "elb.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	ec2Store := ec2cp.NewStore(d)
	rec := reconciler.New(fake, ec2Store, reconciler.Config{RouterImage: "aws-arena/vpc-router:local"})
	svc := NewService(NewStore(d), ec2Store, rec, fake)

	ctx := context.Background()
	sid := "s-elb"
	acct1 := "111111111111"
	acct2 := "222222222222"
	c1 := &sts.CallerIdentity{SessionID: sid, AccountID: acct1}
	c2 := &sts.CallerIdentity{SessionID: sid, AccountID: acct2}

	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct1, Region: "us-east-1", CidrBlock: "10.0.0.0/16"})
	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", AccountID: acct1, Region: "us-east-1", CidrBlock: "10.0.1.0/24"})
	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "sg", "sg-web", ec2cp.SecurityGroup{ID: "sg-web", VpcID: "vpc-1", AccountID: acct1, Region: "us-east-1"})
	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "instance", "i-web", ec2cp.Instance{
		ID: "i-web", AccountID: acct1, Region: "us-east-1", VpcID: "vpc-1", SubnetID: "sub-1",
		PrivateIP: "10.0.1.10", State: "running", SecurityGroupIDs: []string{"sg-web"},
	})

	call := func(c *sts.CallerIdentity, vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "elasticloadbalancing", Operation: vals.Get("Action"), Region: "us-east-1", Protocol: "query"}
		svc.HandleAWS(rr, req, p, c)
		return rr
	}

	lbRec := call(c1, url.Values{"Action": {"CreateLoadBalancer"}, "Name": {"web"}, "Subnets.member.1": {"sub-1"}, "SecurityGroups.member.1": {"sg-web"}})
	lbARN := extractTag(lbRec.Body.String(), "LoadBalancerArn")
	if lbRec.Code != http.StatusOK || lbARN == "" {
		t.Fatalf("CreateLoadBalancer failed: %d %s", lbRec.Code, lbRec.Body.String())
	}

	// Account 2 cannot delete Account 1 LB.
	if r := call(c2, url.Values{"Action": {"DeleteLoadBalancer"}, "LoadBalancerArn": {lbARN}}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected cross-account DeleteLoadBalancer rejected, got %d", r.Code)
	}

	tgRec := call(c1, url.Values{"Action": {"CreateTargetGroup"}, "Name": {"web-tg"}, "VpcId": {"vpc-1"}, "Port": {"80"}})
	tgARN := extractTag(tgRec.Body.String(), "TargetGroupArn")
	call(c1, url.Values{"Action": {"RegisterTargets"}, "TargetGroupArn": {tgARN}, "Targets.member.1.Id": {"i-web"}, "Targets.member.1.Port": {"80"}})
	call(c1, url.Values{"Action": {"CreateListener"}, "LoadBalancerArn": {lbARN}, "Port": {"80"}, "DefaultActions.member.1.Type": {"forward"}, "DefaultActions.member.1.TargetGroupArn": {tgARN}})

	// Without SG ingress tcp/80, target health is unhealthy & RouteHTTP returns 503.
	th1 := call(c1, url.Values{"Action": {"DescribeTargetHealth"}, "TargetGroupArn": {tgARN}})
	if !strings.Contains(th1.Body.String(), "<State>unhealthy</State>") {
		t.Fatalf("expected unhealthy target without SG tcp/80, got %s", th1.Body.String())
	}
	_, _, _, code, _, ok := svc.RouteHTTP(ctx, sid, "web.alb.ingress.localhost:8080", "/")
	if !ok || code != 503 {
		t.Fatalf("expected RouteHTTP 503 with no healthy targets, got ok=%v code=%d", ok, code)
	}

	// Open SG ingress tcp/80 -> healthy & RouteHTTP returns target IP.
	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "sg", "sg-web", ec2cp.SecurityGroup{
		ID: "sg-web", VpcID: "vpc-1", AccountID: acct1, Region: "us-east-1",
		Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 80, ToPort: 80, CidrIP: "0.0.0.0/0"}},
	})
	th2 := call(c1, url.Values{"Action": {"DescribeTargetHealth"}, "TargetGroupArn": {tgARN}})
	if !strings.Contains(th2.Body.String(), "<State>healthy</State>") {
		t.Fatalf("expected healthy target after opening SG tcp/80, got %s", th2.Body.String())
	}
	_, tip, tport, code2, _, ok2 := svc.RouteHTTP(ctx, sid, "web.alb.ingress.localhost", "/")
	if !ok2 || code2 != 0 || tip != "10.0.1.10" || tport != 80 {
		t.Fatalf("expected RouteHTTP -> 10.0.1.10:80, got ok=%v code=%d ip=%s port=%d", ok2, code2, tip, tport)
	}

	// RDS VPC TCP Proxy attach + mgmt bridge + host port toggle + StopSession cleanup.
	_, _ = fake.EnsureNetwork(ctx, "aws-arena-mgmt", "", false, nil)
	proxy, err := svc.TCPProxies().Attach(ctx, sid, acct1, "us-east-1", "rds", "db1", "sub-1", []string{"sg-web"}, 5432, "172.20.0.5:40103", 15432)
	if err != nil {
		t.Fatalf("TCPProxy Attach: %v", err)
	}
	// Cross-account TCPProxy Attach must NOT remove Account 1's proxy container.
	if _, err := svc.TCPProxies().Attach(ctx, sid, acct2, "us-east-1", "rds", "db1", "sub-1", nil, 5432, "172.20.0.5:40103", 0); err == nil {
		t.Fatalf("expected cross-account TCPProxy Attach rejected")
	}
	// SSRF HealthCheckPath and socat comma injection must be rejected.
	if badTG := call(c1, url.Values{"Action": {"CreateTargetGroup"}, "Name": {"bad-tg"}, "VpcId": {"vpc-1"}, "HealthCheckPath": {"@aws-arena-core:4566/"}}); badTG.Code != http.StatusBadRequest {
		t.Fatalf("expected invalid HealthCheckPath rejected, got %d", badTG.Code)
	}
	if _, err := svc.TCPProxies().Attach(ctx, sid, acct1, "us-east-1", "rds", "db2", "sub-1", nil, 5432, "172.20.0.5:5432,fork", 0); err == nil {
		t.Fatalf("expected comma-injected upstreamAddr rejected")
	}
	if _, err := svc.TCPProxies().Attach(ctx, sid, acct1, "us-east-1", "rds", "db3", "sub-1", nil, 5432, "127.0.0.1:4566", 0); err == nil {
		t.Fatalf("expected control-plane upstream port rejected")
	}
	// Cross-account CreateListener pointing to Account 1 TargetGroup must be rejected.
	_ = ec2Store.Put(ctx, sid, acct2, "us-east-1", "vpc", "vpc-2", ec2cp.VPC{ID: "vpc-2", AccountID: acct2, Region: "us-east-1", CidrBlock: "10.2.0.0/16"})
	_ = ec2Store.Put(ctx, sid, acct2, "us-east-1", "subnet", "sub-2", ec2cp.Subnet{ID: "sub-2", VpcID: "vpc-2", AccountID: acct2, Region: "us-east-1", CidrBlock: "10.2.1.0/24"})
	if dupLB := call(c1, url.Values{"Action": {"CreateLoadBalancer"}, "Name": {"web"}, "Subnets.member.1": {"sub-1"}}); dupLB.Code != http.StatusBadRequest {
		t.Fatalf("expected same-account same-region duplicate DNSName rejected, got %d", dupLB.Code)
	}
	lb2Rec := call(c2, url.Values{"Action": {"CreateLoadBalancer"}, "Name": {"evil"}, "Subnets.member.1": {"sub-2"}})
	lb2ARN := extractTag(lb2Rec.Body.String(), "LoadBalancerArn")
	if evilLs := call(c2, url.Values{"Action": {"CreateListener"}, "LoadBalancerArn": {lb2ARN}, "Port": {"80"}, "DefaultActions.member.1.Type": {"forward"}, "DefaultActions.member.1.TargetGroupArn": {tgARN}}); evilLs.Code != http.StatusBadRequest {
		t.Fatalf("expected cross-account TargetGroupArn rejected in CreateListener, got %d", evilLs.Code)
	}
	if fake.Containers[proxy.ContainerID].Network != "aws-arena-"+sid+"-sub-1" {
		t.Fatalf("expected TCP proxy attached to aws-arena-%s-sub-1, got %q", sid, fake.Containers[proxy.ContainerID].Network)
	}
	if fake.Containers[proxy.ContainerID].PortBindings["5432/tcp"] != "127.0.0.1:15432" {
		t.Fatalf("expected 127.0.0.1:15432 port binding, got %+v", fake.Containers[proxy.ContainerID].PortBindings)
	}
	if _, mgmtConnected := fake.Networks["aws-arena-mgmt"].Containers[proxy.ContainerID]; !mgmtConnected {
		t.Fatalf("expected TCP proxy connected to aws-arena-mgmt to reach emulator upstream, network=%+v", fake.Networks["aws-arena-mgmt"])
	}
	if err := svc.TCPProxies().StopSession(ctx, sid); err != nil {
		t.Fatalf("TCPProxy StopSession: %v", err)
	}
	if len(fake.Containers) != 0 {
		t.Fatalf("expected 0 leaked proxy containers, got %d", len(fake.Containers))
	}
}

func TestELBv2IPTargetGroupHealthAndRouting(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "elb-ip.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	ec2Store := ec2cp.NewStore(d)
	rec := reconciler.New(fake, ec2Store, reconciler.Config{RouterImage: "aws-arena/vpc-router:local"})
	svc := NewService(NewStore(d), ec2Store, rec, fake)

	ctx := context.Background()
	sid := "s-elb-ip"
	acct := "111111111111"
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct}

	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.0.0/16"})
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.1.0/24"})
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "sg", "sg-task", ec2cp.SecurityGroup{ID: "sg-task", VpcID: "vpc-1", AccountID: acct, Region: "us-east-1"})

	call := func(vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "elasticloadbalancing", Operation: vals.Get("Action"), Region: "us-east-1", Protocol: "query"}
		svc.HandleAWS(rr, req, p, caller)
		return rr
	}

	lbRec := call(url.Values{"Action": {"CreateLoadBalancer"}, "Name": {"ecs-alb"}, "Subnets.member.1": {"sub-1"}})
	lbARN := extractTag(lbRec.Body.String(), "LoadBalancerArn")
	tgRec := call(url.Values{"Action": {"CreateTargetGroup"}, "Name": {"ecs-tg"}, "VpcId": {"vpc-1"}, "Port": {"8080"}, "TargetType": {"ip"}})
	tgARN := extractTag(tgRec.Body.String(), "TargetGroupArn")
	if !strings.Contains(tgRec.Body.String(), "<TargetType>ip</TargetType>") {
		t.Fatalf("expected TargetType ip in XML, got %s", tgRec.Body.String())
	}
	if bad := call(url.Values{"Action": {"RegisterTargets"}, "TargetGroupArn": {tgARN}, "Targets.member.1.Id": {"not-an-ip"}}); bad.Code != http.StatusBadRequest {
		t.Fatalf("expected non-IP rejected for ip target group, got %d", bad.Code)
	}
	if err := svc.RegisterIPTarget(ctx, sid, acct, "us-east-1", tgARN, "10.0.1.42", 8080); err != nil {
		t.Fatalf("RegisterIPTarget: %v", err)
	}
	call(url.Values{"Action": {"CreateListener"}, "LoadBalancerArn": {lbARN}, "Port": {"80"}, "DefaultActions.member.1.Type": {"forward"}, "DefaultActions.member.1.TargetGroupArn": {tgARN}})

	svc.SetIPTargetResolver(func(_ context.Context, _, _, _, ip string) (bool, []string, bool) {
		if ip == "10.0.1.42" {
			return true, []string{"sg-task"}, true
		}
		return false, nil, false
	})

	// SG blocks TCP/8080 -> unhealthy.
	th1 := call(url.Values{"Action": {"DescribeTargetHealth"}, "TargetGroupArn": {tgARN}})
	if !strings.Contains(th1.Body.String(), "<State>unhealthy</State>") {
		t.Fatalf("expected unhealthy when task SG blocks 8080, got %s", th1.Body.String())
	}

	// Open TCP/8080 on sg-task -> healthy & RouteHTTP returns IP.
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "sg", "sg-task", ec2cp.SecurityGroup{
		ID: "sg-task", VpcID: "vpc-1", AccountID: acct, Region: "us-east-1",
		Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 8080, ToPort: 8080, CidrIP: "0.0.0.0/0"}},
	})
	th2 := call(url.Values{"Action": {"DescribeTargetHealth"}, "TargetGroupArn": {tgARN}})
	if !strings.Contains(th2.Body.String(), "<State>healthy</State>") {
		t.Fatalf("expected healthy after SG opens 8080, got %s", th2.Body.String())
	}
	_, tip, tport, code, _, ok := svc.RouteHTTP(ctx, sid, "ecs-alb.alb.ingress.localhost", "/")
	if !ok || code != 0 || tip != "10.0.1.42" || tport != 8080 {
		t.Fatalf("expected RouteHTTP -> 10.0.1.42:8080, got ok=%v code=%d ip=%s port=%d", ok, code, tip, tport)
	}
	if err := svc.DeregisterIPTarget(ctx, sid, acct, "us-east-1", tgARN, "10.0.1.42"); err != nil {
		t.Fatalf("DeregisterIPTarget: %v", err)
	}
	_, _, _, code2, _, _ := svc.RouteHTTP(ctx, sid, "ecs-alb.alb.ingress.localhost", "/")
	if code2 != 503 {
		t.Fatalf("expected 503 after DeregisterIPTarget, got %d", code2)
	}

	// Out-of-VPC IP targets (SSRF) must be rejected by both RegisterTargets and RegisterIPTarget.
	for _, badIP := range []string{"169.254.169.254", "127.0.0.1"} {
		if r := call(url.Values{"Action": {"RegisterTargets"}, "TargetGroupArn": {tgARN}, "Targets.member.1.Id": {badIP}}); r.Code != http.StatusBadRequest {
			t.Fatalf("expected out-of-VPC IP %s rejected by RegisterTargets, got %d %s", badIP, r.Code, r.Body.String())
		}
		if err := svc.RegisterIPTarget(ctx, sid, acct, "us-east-1", tgARN, badIP, 8080); err == nil {
			t.Fatalf("expected out-of-VPC IP %s rejected by RegisterIPTarget", badIP)
		}
	}

	// RegisterIPTarget rejects instance-type target groups.
	instTGRec := call(url.Values{"Action": {"CreateTargetGroup"}, "Name": {"inst-tg"}, "VpcId": {"vpc-1"}, "Port": {"80"}})
	instTGARN := extractTag(instTGRec.Body.String(), "TargetGroupArn")
	if err := svc.RegisterIPTarget(ctx, sid, acct, "us-east-1", instTGARN, "10.0.1.42", 80); err == nil {
		t.Fatalf("expected RegisterIPTarget rejected on instance-type target group")
	}

	// Cross-account CreateLoadBalancer with colliding DNS name must return 400 DuplicateLoadBalancerName.
	acctB := "222222222222"
	callerB := &sts.CallerIdentity{SessionID: sid, AccountID: acctB}
	_ = ec2Store.Put(ctx, sid, acctB, "us-east-1", "vpc", "vpc-b", ec2cp.VPC{ID: "vpc-b", AccountID: acctB, Region: "us-east-1", CidrBlock: "10.2.0.0/16"})
	_ = ec2Store.Put(ctx, sid, acctB, "us-east-1", "subnet", "sub-b", ec2cp.Subnet{ID: "sub-b", VpcID: "vpc-b", AccountID: acctB, Region: "us-east-1", CidrBlock: "10.2.1.0/24"})
	reqB := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{"Action": {"CreateLoadBalancer"}, "Name": {"ecs-alb"}, "Subnets.member.1": {"sub-b"}}.Encode()))
	reqB.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rrB := httptest.NewRecorder()
	svc.HandleAWS(rrB, reqB, &gateway.ParsedRequest{Service: "elasticloadbalancing", Operation: "CreateLoadBalancer", Region: "us-east-1", Protocol: "query"}, callerB)
	if rrB.Code != http.StatusBadRequest || !strings.Contains(rrB.Body.String(), "DuplicateLoadBalancerName") {
		t.Fatalf("expected 400 DuplicateLoadBalancerName across accounts, got %d: %s", rrB.Code, rrB.Body.String())
	}
}

func TestELBv2DeletionProtectionInternalSchemeDNSAndCerts(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "elb-t46.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	ec2Store := ec2cp.NewStore(d)
	rec := reconciler.New(fake, ec2Store, reconciler.Config{RouterImage: "aws-arena/vpc-router:local"})
	svc := NewService(NewStore(d), ec2Store, rec, fake)
	ctx := context.Background()
	sid := "s-elb-t46"
	acct := "111111111111"
	c := &sts.CallerIdentity{SessionID: sid, AccountID: acct}

	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.0.0/16"})
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1"})
	call := func(vals url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rr := httptest.NewRecorder()
		svc.HandleAWS(rr, req, &gateway.ParsedRequest{Service: "elasticloadbalancing", Operation: vals.Get("Action"), Region: "us-east-1", Protocol: "query"}, c)
		return rr
	}

	lbRec := call(url.Values{"Action": {"CreateLoadBalancer"}, "Name": {"priv-alb"}, "Scheme": {"internal"}, "Subnets.member.1": {"sub-1"}})
	lbARN := extractTag(lbRec.Body.String(), "LoadBalancerArn")
	if lbARN == "" {
		t.Fatalf("CreateLoadBalancer failed: %d %s", lbRec.Code, lbRec.Body.String())
	}

	// Internal LB blocks External requests with 403, allows internal.
	extRes := svc.RouteRequest(ctx, sid, RouteReq{Host: "priv-alb.alb.ingress.localhost", Port: 80, Protocol: "HTTP", External: true})
	if !extRes.Matched || !extRes.InternalBlocked || extRes.FixedStatus != http.StatusForbidden {
		t.Fatalf("expected InternalBlocked 403 for external request, got %+v", extRes)
	}
	intRes := svc.RouteRequest(ctx, sid, RouteReq{Host: "priv-alb.alb.ingress.localhost", Port: 80, Protocol: "HTTP", External: false})
	if intRes.InternalBlocked {
		t.Fatalf("expected internal request NOT blocked")
	}

	// DNSRecordsForVPC maps LB DNSName to router IP.
	dnsRecs := svc.DNSRecordsForVPC(ctx, sid, acct, "vpc-1")
	if len(dnsRecs) != 1 || dnsRecs[0].Name != "priv-alb.alb.ingress.localhost" || dnsRecs[0].Values[0] != "10.0.1.1" {
		t.Fatalf("unexpected DNSRecordsForVPC: %+v", dnsRecs)
	}

	// Listener certs CRUD.
	lsRec := call(url.Values{"Action": {"CreateListener"}, "LoadBalancerArn": {lbARN}, "Protocol": {"HTTPS"}, "Port": {"443"}, "Certificates.member.1.CertificateArn": {"arn:aws:acm:us-east-1:111111111111:certificate/c1"}})
	lsARN := extractTag(lsRec.Body.String(), "ListenerArn")
	call(url.Values{"Action": {"AddListenerCertificates"}, "ListenerArn": {lsARN}, "Certificates.member.1.CertificateArn": {"arn:aws:acm:us-east-1:111111111111:certificate/c2"}})
	desc := call(url.Values{"Action": {"DescribeListenerCertificates"}, "ListenerArn": {lsARN}}).Body.String()
	if !strings.Contains(desc, "certificate/c1") || !strings.Contains(desc, "certificate/c2") {
		t.Fatalf("expected both listener certs, got %s", desc)
	}
	call(url.Values{"Action": {"RemoveListenerCertificates"}, "ListenerArn": {lsARN}, "Certificates.member.1.CertificateArn": {"arn:aws:acm:us-east-1:111111111111:certificate/c2"}})
	descAfter := call(url.Values{"Action": {"DescribeListenerCertificates"}, "ListenerArn": {lsARN}}).Body.String()
	if strings.Contains(descAfter, "certificate/c2") {
		t.Fatalf("expected c2 removed, got %s", descAfter)
	}

	// Deletion protection blocks DeleteLoadBalancer until disabled.
	call(url.Values{"Action": {"ModifyLoadBalancerAttributes"}, "LoadBalancerArn": {lbARN}, "Attributes.member.1.Key": {"deletion_protection.enabled"}, "Attributes.member.1.Value": {"true"}})
	if del := call(url.Values{"Action": {"DeleteLoadBalancer"}, "LoadBalancerArn": {lbARN}}); del.Code != http.StatusBadRequest || !strings.Contains(del.Body.String(), "OperationNotPermitted") {
		t.Fatalf("expected deletion protection block, got %d %s", del.Code, del.Body.String())
	}
	call(url.Values{"Action": {"ModifyLoadBalancerAttributes"}, "LoadBalancerArn": {lbARN}, "Attributes.member.1.Key": {"deletion_protection.enabled"}, "Attributes.member.1.Value": {"false"}})
	if del := call(url.Values{"Action": {"DeleteLoadBalancer"}, "LoadBalancerArn": {lbARN}}); del.Code != http.StatusOK {
		t.Fatalf("expected delete ok after disabling protection, got %d %s", del.Code, del.Body.String())
	}
}
