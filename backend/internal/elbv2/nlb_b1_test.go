package elbv2

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestNLBListenerLiveWiring(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ec2Store := ec2cp.NewStore(st)
	elbStore := NewStore(st)
	svc := NewService(elbStore, ec2Store, nil, nil)
	defer svc.ClearSession("sess-nlb")

	sid, acct, reg := "sess-nlb", "111111111111", "us-east-1"
	_ = ec2Store.Put(ctx, sid, acct, reg, "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: reg, CidrBlock: "10.0.0.0/16"})
	_ = ec2Store.Put(ctx, sid, acct, reg, "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", AccountID: acct, Region: reg, CidrBlock: "10.0.1.0/24"})

	call := func(params url.Values) (int, string) {
		body := params.Encode()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Arena-Session", sid)
		rec := httptest.NewRecorder()
		parsed := &gateway.ParsedRequest{Service: "elasticloadbalancing", Operation: params.Get("Action"), Region: reg, RawBody: []byte(body)}
		svc.HandleAWS(rec, req, parsed, &sts.CallerIdentity{SessionID: sid, AccountID: acct})
		return rec.Code, rec.Body.String()
	}

	code, body := call(url.Values{"Action": {"CreateLoadBalancer"}, "Name": {"my-nlb"}, "Type": {"network"}, "Subnets.member.1": {"sub-1"}})
	if code != 200 {
		t.Fatalf("CreateLoadBalancer failed: %d %s", code, body)
	}
	lbARN := extractTag(body, "LoadBalancerArn")

	code, body = call(url.Values{"Action": {"CreateTargetGroup"}, "Name": {"tg-tcp"}, "Protocol": {"TCP"}, "Port": {"9000"}, "VpcId": {"vpc-1"}, "TargetType": {"ip"}})
	if code != 200 {
		t.Fatalf("CreateTargetGroup failed: %d %s", code, body)
	}
	tgARN := extractTag(body, "TargetGroupArn")

	code, body = call(url.Values{"Action": {"CreateListener"}, "LoadBalancerArn": {lbARN}, "Protocol": {"TCP"}, "Port": {"9000"}, "DefaultActions.member.1.Type": {"forward"}, "DefaultActions.member.1.TargetGroupArn": {tgARN}})
	if code != 200 {
		t.Fatalf("CreateListener failed: %d %s", code, body)
	}
	lsARN := extractTag(body, "ListenerArn")

	if addr := svc.NLBListeners().Addr(sid, lsARN); addr == "" {
		t.Fatalf("expected live TCP listener to bind on CreateListener for NLB")
	}

	// Simulate pause/stop and rehydrate.
	svc.NLBListeners().StopSession(sid)
	if addr := svc.NLBListeners().Addr(sid, lsARN); addr != "" {
		t.Fatalf("expected listener stopped after StopSession, got %s", addr)
	}
	svc.RehydrateNLBListeners(ctx, sid)
	if addr := svc.NLBListeners().Addr(sid, lsARN); addr == "" {
		t.Fatalf("expected RehydrateNLBListeners to reopen TCP listener")
	}

	// ModifyListener keeps listener open on new port.
	code, body = call(url.Values{"Action": {"ModifyListener"}, "ListenerArn": {lsARN}, "Port": {"9001"}})
	if code != 200 {
		t.Fatalf("ModifyListener failed: %d %s", code, body)
	}
	if addr := svc.NLBListeners().Addr(sid, lsARN); addr == "" {
		t.Fatalf("expected listener still open after ModifyListener")
	}

	// DeleteListener closes it.
	code, body = call(url.Values{"Action": {"DeleteListener"}, "ListenerArn": {lsARN}})
	if code != 200 {
		t.Fatalf("DeleteListener failed: %d %s", code, body)
	}
	if addr := svc.NLBListeners().Addr(sid, lsARN); addr != "" {
		t.Fatalf("expected listener closed after DeleteListener, got %s", addr)
	}
}
