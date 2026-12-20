package route53

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestRoute53AliasPublicOverrideAndCycleGuard(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "r53-m18.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ec2Store := ec2cp.NewStore(st)
	sid := "s-r53-m18"
	acct := "111111111111"
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.0.0/16", State: "available"})

	svc := NewService(ec2Store)
	c := &sts.CallerIdentity{SessionID: sid, AccountID: acct}

	call := func(method, path, op, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		if !svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "route53", Operation: op, RawBody: []byte(body)}, c) {
			t.Fatalf("HandleAWS returned false for %s %s", method, op)
		}
		return rec
	}

	// Create private zone and public zone for the same domain.
	privRec := call(http.MethodPost, "/2013-04-01/hostedzone", "CreateHostedZone",
		`<CreateHostedZoneRequest><Name>corp.example</Name><CallerReference>priv-1</CallerReference><VPC><VPCRegion>us-east-1</VPCRegion><VPCId>vpc-1</VPCId></VPC><HostedZoneConfig><PrivateZone>true</PrivateZone></HostedZoneConfig></CreateHostedZoneRequest>`)
	privZoneID := strings.TrimPrefix(privRec.Header().Get("Location"), "/2013-04-01/hostedzone/")
	pubRec := call(http.MethodPost, "/2013-04-01/hostedzone", "CreateHostedZone",
		`<CreateHostedZoneRequest><Name>corp.example</Name><CallerReference>pub-1</CallerReference></CreateHostedZoneRequest>`)
	pubZoneID := strings.TrimPrefix(pubRec.Header().Get("Location"), "/2013-04-01/hostedzone/")

	// Public zone defines api.corp.example (overridden by private) and pubonly.corp.example (visible inside VPC).
	pubRR := `<ChangeResourceRecordSetsRequest><ChangeBatch><Changes>` +
		`<Change><Action>UPSERT</Action><ResourceRecordSet><Name>api.corp.example</Name><Type>A</Type><TTL>60</TTL><ResourceRecords><ResourceRecord><Value>198.51.100.1</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></Change>` +
		`<Change><Action>UPSERT</Action><ResourceRecordSet><Name>pubonly.corp.example</Name><Type>A</Type><TTL>60</TTL><ResourceRecords><ResourceRecord><Value>198.51.100.2</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></Change>` +
		`</Changes></ChangeBatch></ChangeResourceRecordSetsRequest>`
	if r := call(http.MethodPost, "/2013-04-01/hostedzone/"+pubZoneID+"/rrset", "ChangeResourceRecordSets", pubRR); r.Code != http.StatusOK {
		t.Fatalf("pub rrset failed: %d %s", r.Code, r.Body.String())
	}

	// Private zone defines:
	// - api.corp.example -> 10.0.1.50 (overrides public)
	// - chain.corp.example -> Alias to api.corp.example (resolves A chain!)
	// - edge.corp.example -> Alias to my-alb.alb.ingress.localhost. (emits CNAME!)
	// - loop1.corp.example <-> loop2.corp.example (cycle guard must terminate cleanly!)
	privRR := `<ChangeResourceRecordSetsRequest><ChangeBatch><Changes>` +
		`<Change><Action>UPSERT</Action><ResourceRecordSet><Name>api.corp.example</Name><Type>A</Type><TTL>60</TTL><ResourceRecords><ResourceRecord><Value>10.0.1.50</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></Change>` +
		`<Change><Action>UPSERT</Action><ResourceRecordSet><Name>chain.corp.example</Name><Type>A</Type><AliasTarget><HostedZoneId>` + privZoneID + `</HostedZoneId><DNSName>api.corp.example.</DNSName><EvaluateTargetHealth>false</EvaluateTargetHealth></AliasTarget></ResourceRecordSet></Change>` +
		`<Change><Action>UPSERT</Action><ResourceRecordSet><Name>edge.corp.example</Name><Type>A</Type><AliasTarget><HostedZoneId>ZALB</HostedZoneId><DNSName>my-alb.alb.ingress.localhost.</DNSName><EvaluateTargetHealth>false</EvaluateTargetHealth></AliasTarget></ResourceRecordSet></Change>` +
		`<Change><Action>UPSERT</Action><ResourceRecordSet><Name>loop1.corp.example</Name><Type>A</Type><AliasTarget><HostedZoneId>` + privZoneID + `</HostedZoneId><DNSName>loop2.corp.example.</DNSName><EvaluateTargetHealth>false</EvaluateTargetHealth></AliasTarget></ResourceRecordSet></Change>` +
		`<Change><Action>UPSERT</Action><ResourceRecordSet><Name>loop2.corp.example</Name><Type>A</Type><AliasTarget><HostedZoneId>` + privZoneID + `</HostedZoneId><DNSName>loop1.corp.example.</DNSName><EvaluateTargetHealth>false</EvaluateTargetHealth></AliasTarget></ResourceRecordSet></Change>` +
		`</Changes></ChangeBatch></ChangeResourceRecordSetsRequest>`
	if r := call(http.MethodPost, "/2013-04-01/hostedzone/"+privZoneID+"/rrset", "ChangeResourceRecordSets", privRR); r.Code != http.StatusOK {
		t.Fatalf("priv rrset failed: %d %s", r.Code, r.Body.String())
	}

	recs := svc.RecordsForVPC(ctx, sid, acct, "vpc-1")
	byKey := map[string]VPCPrivateRecord{}
	for _, rr := range recs {
		byKey[rr.Name+"|"+rr.Type] = rr
	}

	// Private overrides public for api.corp.example.
	if got := byKey["api.corp.example.|A"]; len(got.Values) != 1 || got.Values[0] != "10.0.1.50" {
		t.Fatalf("expected private override 10.0.1.50 for api.corp.example, got %+v (all=%+v)", got, recs)
	}
	// Public-only record resolves inside VPC.
	if got := byKey["pubonly.corp.example.|A"]; len(got.Values) != 1 || got.Values[0] != "198.51.100.2" {
		t.Fatalf("expected public record 198.51.100.2 for pubonly.corp.example, got %+v", got)
	}
	// Same-zone Alias chain resolves to A 10.0.1.50.
	if got := byKey["chain.corp.example.|A"]; len(got.Values) != 1 || got.Values[0] != "10.0.1.50" {
		t.Fatalf("expected alias chain A 10.0.1.50 for chain.corp.example, got %+v", got)
	}
	// External/edge Alias emits CNAME with trailing dot stripped.
	if got := byKey["edge.corp.example.|CNAME"]; len(got.Values) != 1 || got.Values[0] != "my-alb.alb.ingress.localhost" {
		t.Fatalf("expected edge alias CNAME my-alb.alb.ingress.localhost, got %+v (all=%+v)", got, recs)
	}
	// Cycle records must not cause panic or infinite loop (omitted or non-empty loop-safe).
	if _, hasLoop := byKey["loop1.corp.example.|A"]; hasLoop {
		t.Fatalf("expected cyclic alias loop1.corp.example omitted, got %+v", byKey["loop1.corp.example.|A"])
	}
}

func TestRoute53HealthCheckProberUpdateStatusAndFailover(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "r53-hc.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ec2Store := ec2cp.NewStore(st)
	sid := "s-r53-hc"
	acct := "111111111111"
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.0.0/16", State: "available"})

	var okFlag atomic.Bool
	okFlag.Store(true)
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" && okFlag.Load() {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer probeSrv.Close()

	u, _ := url.Parse(probeSrv.URL)
	host := u.Hostname()
	port, _ := strconv.Atoi(u.Port())

	svc := NewService(ec2Store)
	prober := NewHealthCheckProber(svc, 50*time.Millisecond)
	defer prober.StopAll()
	svc.SetProber(prober)

	c := &sts.CallerIdentity{SessionID: sid, AccountID: acct}
	call := func(method, path, op, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		if !svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "route53", Operation: op, RawBody: []byte(body)}, c) {
			t.Fatalf("HandleAWS returned false for %s %s", method, op)
		}
		return rec
	}

	// Create health check pointing at probeSrv.
	hcBody := `<CreateHealthCheckRequest><CallerReference>hc-prim</CallerReference><HealthCheckConfig>` +
		`<IPAddress>` + host + `</IPAddress><Port>` + strconv.Itoa(port) + `</Port><Type>HTTP</Type><ResourcePath>/health</ResourcePath><FailureThreshold>1</FailureThreshold>` +
		`</HealthCheckConfig></CreateHealthCheckRequest>`
	hcRec := call(http.MethodPost, "/2013-04-01/healthcheck", "CreateHealthCheck", hcBody)
	if hcRec.Code != http.StatusCreated {
		t.Fatalf("CreateHealthCheck failed: %d %s", hcRec.Code, hcRec.Body.String())
	}
	hcID := strings.TrimPrefix(hcRec.Header().Get("Location"), "/2013-04-01/healthcheck/")

	// Create private zone with PRIMARY (with HealthCheckId) and SECONDARY failover records.
	privRec := call(http.MethodPost, "/2013-04-01/hostedzone", "CreateHostedZone",
		`<CreateHostedZoneRequest><Name>ha.internal</Name><CallerReference>ha-1</CallerReference><VPC><VPCRegion>us-east-1</VPCRegion><VPCId>vpc-1</VPCId></VPC><HostedZoneConfig><PrivateZone>true</PrivateZone></HostedZoneConfig></CreateHostedZoneRequest>`)
	zID := strings.TrimPrefix(privRec.Header().Get("Location"), "/2013-04-01/hostedzone/")

	rrBody := `<ChangeResourceRecordSetsRequest><ChangeBatch><Changes>` +
		`<Change><Action>UPSERT</Action><ResourceRecordSet><Name>app.ha.internal</Name><Type>A</Type><SetIdentifier>primary</SetIdentifier><Failover>PRIMARY</Failover><HealthCheckId>` + hcID + `</HealthCheckId><TTL>30</TTL><ResourceRecords><ResourceRecord><Value>10.0.1.10</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></Change>` +
		`<Change><Action>UPSERT</Action><ResourceRecordSet><Name>app.ha.internal</Name><Type>A</Type><SetIdentifier>secondary</SetIdentifier><Failover>SECONDARY</Failover><TTL>30</TTL><ResourceRecords><ResourceRecord><Value>10.0.2.20</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></Change>` +
		`</Changes></ChangeBatch></ChangeResourceRecordSetsRequest>`
	if r := call(http.MethodPost, "/2013-04-01/hostedzone/"+zID+"/rrset", "ChangeResourceRecordSets", rrBody); r.Code != http.StatusOK {
		t.Fatalf("failover rrset failed: %d %s", r.Code, r.Body.String())
	}

	// Probe healthy -> PRIMARY returned.
	prober.ProbeNow(ctx, sid)
	stRec := call(http.MethodGet, "/2013-04-01/healthcheck/"+hcID+"/status", "GetHealthCheckStatus", "")
	if stRec.Code != http.StatusOK || !strings.Contains(stRec.Body.String(), "Success") {
		t.Fatalf("expected healthy status, got %d %s", stRec.Code, stRec.Body.String())
	}
	recs := svc.RecordsForVPC(ctx, sid, acct, "vpc-1")
	if len(recs) != 1 || recs[0].Values[0] != "10.0.1.10" {
		t.Fatalf("expected PRIMARY 10.0.1.10 when healthy, got %+v", recs)
	}

	// Flip server unhealthy -> probe -> GetHealthCheckStatus reports Failure & SECONDARY returned.
	okFlag.Store(false)
	prober.ProbeNow(ctx, sid)
	stRec2 := call(http.MethodGet, "/2013-04-01/healthcheck/"+hcID+"/status", "GetHealthCheckStatus", "")
	if stRec2.Code != http.StatusOK || !strings.Contains(stRec2.Body.String(), "Failure") {
		t.Fatalf("expected unhealthy status, got %d %s", stRec2.Code, stRec2.Body.String())
	}
	recs2 := svc.RecordsForVPC(ctx, sid, acct, "vpc-1")
	if len(recs2) != 1 || recs2[0].Values[0] != "10.0.2.20" {
		t.Fatalf("expected SECONDARY 10.0.2.20 when PRIMARY unhealthy, got %+v", recs2)
	}

	// UpdateHealthCheck via PATCH updates ResourcePath and bumps version.
	updRec := call(http.MethodPatch, "/2013-04-01/healthcheck/"+hcID, "UpdateHealthCheck",
		`<UpdateHealthCheckRequest><ResourcePath>/ready</ResourcePath><Inverted>true</Inverted></UpdateHealthCheckRequest>`)
	if updRec.Code != http.StatusOK || !strings.Contains(updRec.Body.String(), "<ResourcePath>/ready</ResourcePath>") || !strings.Contains(updRec.Body.String(), "<Inverted>true</Inverted>") {
		t.Fatalf("UpdateHealthCheck failed: %d %s", updRec.Code, updRec.Body.String())
	}
	// With Inverted=true and 503 response, probe flips back to healthy -> PRIMARY returned!
	prober.ProbeNow(ctx, sid)
	recs3 := svc.RecordsForVPC(ctx, sid, acct, "vpc-1")
	if len(recs3) != 1 || recs3[0].Values[0] != "10.0.1.10" {
		t.Fatalf("expected PRIMARY 10.0.1.10 after Inverted=true update, got %+v", recs3)
	}

	// ClearSession drops health check state (no leak across sessions).
	svc.ClearSession(sid)
	if _, known := prober.IsHealthy(sid, hcID); known {
		t.Fatalf("expected health check status cleared after ClearSession")
	}
}
