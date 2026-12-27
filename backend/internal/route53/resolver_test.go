package route53

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestRoute53ResolverCRUDAndForwardRecords(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "r53res.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	store := ec2cp.NewStore(d)
	svc := NewService(store)
	h := svc.ResolverHandler()
	ctx := context.Background()
	sid, acct := "s1", "111111111111"
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct}

	_ = store.Put(ctx, sid, acct, "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.0.0/16"})
	_ = store.Put(ctx, sid, acct, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1", DNSIP: "10.0.1.2"})

	call := func(op, body string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		rr := httptest.NewRecorder()
		h.HandleAWS(rr, req, &gateway.ParsedRequest{Service: "route53resolver", Operation: op, Region: "us-east-1", RawBody: []byte(body)}, caller)
		return rr.Code, rr.Body.String()
	}

	code, epBody := call("CreateResolverEndpoint", `{"Name":"out-ep","Direction":"OUTBOUND","IpAddresses":[{"SubnetId":"sub-1"}]}`)
	if code != 200 {
		t.Fatalf("CreateResolverEndpoint failed: %d %s", code, epBody)
	}
	var epRes struct {
		ResolverEndpoint ResolverEndpoint `json:"ResolverEndpoint"`
	}
	_ = json.Unmarshal([]byte(epBody), &epRes)
	if epRes.ResolverEndpoint.Id == "" || epRes.ResolverEndpoint.HostVPCId != "vpc-1" {
		t.Fatalf("unexpected endpoint: %+v", epRes.ResolverEndpoint)
	}

	code, ruleBody := call("CreateResolverRule", `{"Name":"corp-fwd","DomainName":"corp.example.com.","RuleType":"FORWARD","ResolverEndpointId":"`+epRes.ResolverEndpoint.Id+`","TargetIps":[{"Ip":"192.168.10.53"}]}`)
	if code != 200 {
		t.Fatalf("CreateResolverRule failed: %d %s", code, ruleBody)
	}
	var ruleRes struct {
		ResolverRule ResolverRule `json:"ResolverRule"`
	}
	_ = json.Unmarshal([]byte(ruleBody), &ruleRes)

	code, _ = call("AssociateResolverRule", `{"ResolverRuleId":"`+ruleRes.ResolverRule.Id+`","VPCId":"vpc-1","Name":"assoc-1"}`)
	if code != 200 {
		t.Fatalf("AssociateResolverRule failed: %d", code)
	}

	fwd := svc.ForwardRecordsForVPC(ctx, sid, acct, "vpc-1")
	if len(fwd) != 1 || fwd[0].Type != "FORWARD" || fwd[0].Name != "corp.example.com." || fwd[0].Values[0] != "192.168.10.53" {
		t.Fatalf("unexpected ForwardRecordsForVPC: %+v", fwd)
	}

	// Verify ALB alias record resolves to VPC router IP.
	_ = store.Put(ctx, sid, acct, "global", zoneKind, "Z1", HostedZone{
		ID: "Z1", AccountID: acct, Name: "internal.test.", PrivateZone: true,
		VPCs: []VPCAssociation{{VPCId: "vpc-1", VPCRegion: "us-east-1"}},
		Records: []RecordSet{{
			Name: "app.internal.test.", Type: "A",
			AliasTarget: &AliasTarget{HostedZoneId: "ZALB", DNSName: "my-alb.alb.ingress.localhost"},
		}},
	})
	recs := svc.RecordsForVPC(ctx, sid, acct, "vpc-1")
	foundAlias := false
	for _, rr := range recs {
		if rr.Name == "app.internal.test." && rr.Type == "A" && len(rr.Values) == 1 && rr.Values[0] == "10.0.1.1" {
			foundAlias = true
		}
	}
	if !foundAlias {
		t.Fatalf("expected ALB alias resolved to 10.0.1.1, got %+v", recs)
	}

	call("DisassociateResolverRule", `{"ResolverRuleId":"`+ruleRes.ResolverRule.Id+`","VPCId":"vpc-1"}`)
	if got := svc.ForwardRecordsForVPC(ctx, sid, acct, "vpc-1"); len(got) != 0 {
		t.Fatalf("expected 0 forward rules after disassociate, got %+v", got)
	}
	call("DeleteResolverRule", `{"ResolverRuleId":"`+ruleRes.ResolverRule.Id+`"}`)
	call("DeleteResolverEndpoint", `{"ResolverEndpointId":"`+epRes.ResolverEndpoint.Id+`"}`)

	// DNS Firewall BLOCK / ALLOW + Weighted RRSet selection
	_, dlBody := call("CreateFirewallDomainList", `{"Name":"bad-domains"}`)
	var dlRes struct {
		FirewallDomainList FirewallDomainList `json:"FirewallDomainList"`
	}
	_ = json.Unmarshal([]byte(dlBody), &dlRes)
	call("UpdateFirewallDomains", `{"FirewallDomainListId":"`+dlRes.FirewallDomainList.Id+`","Operation":"ADD","Domains":["*.malware.test"]}`)
	_, rgBody := call("CreateFirewallRuleGroup", `{"Name":"fg-1"}`)
	var rgRes struct {
		FirewallRuleGroup FirewallRuleGroup `json:"FirewallRuleGroup"`
	}
	_ = json.Unmarshal([]byte(rgBody), &rgRes)
	call("CreateFirewallRule", `{"FirewallRuleGroupId":"`+rgRes.FirewallRuleGroup.Id+`","FirewallDomainListId":"`+dlRes.FirewallDomainList.Id+`","Name":"block-bad","Priority":10,"Action":"BLOCK"}`)
	call("AssociateFirewallRuleGroup", `{"FirewallRuleGroupId":"`+rgRes.FirewallRuleGroup.Id+`","VpcId":"vpc-1","Name":"assoc-fg","Priority":10}`)

	if blocked, action := svc.IsDomainBlockedForVPC(ctx, sid, acct, "vpc-1", "c2.malware.test."); !blocked || action != "BLOCK" {
		t.Fatalf("expected c2.malware.test BLOCKED, got blocked=%v action=%q", blocked, action)
	}
	if blocked, _ := svc.IsDomainBlockedForVPC(ctx, sid, acct, "vpc-1", "safe.example.com"); blocked {
		t.Fatal("expected safe.example.com allowed")
	}

	w0, w100 := int64(0), int64(100)
	picked, ok := SelectWeightedRecord([]RecordSet{
		{Name: "api.test.", Type: "A", Weight: &w0, Values: []string{"1.1.1.1"}},
		{Name: "api.test.", Type: "A", Weight: &w100, Values: []string{"2.2.2.2"}},
	}, nil)
	if !ok || picked.Values[0] != "2.2.2.2" {
		t.Fatalf("expected weight-100 record selected, got ok=%v picked=%+v", ok, picked)
	}
}
