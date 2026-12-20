package route53

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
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
	prober.SetAllowLoopbackForTest(true)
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

func TestRoute53HealthCheckProberSSRFRejected(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "r53-ssrf.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ec2Store := ec2cp.NewStore(st)
	sid := "s-r53-ssrf"
	acct := "111111111111"

	svc := NewService(ec2Store)
	prober := NewHealthCheckProber(svc, time.Hour)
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

	apiCases := []struct {
		name string
		cfg  string
		hc   HealthCheck
	}{
		{
			name: "imds_ipv4",
			cfg:  `<IPAddress>169.254.169.254</IPAddress><Port>80</Port><Type>HTTP</Type>`,
			hc:   HealthCheck{IPAddress: "169.254.169.254", Port: 80, Type: "HTTP"},
		},
		{
			name: "loopback_default",
			cfg:  `<IPAddress>127.0.0.1</IPAddress><Port>80</Port><Type>HTTP</Type>`,
			hc:   HealthCheck{IPAddress: "127.0.0.1", Port: 80, Type: "HTTP"},
		},
		{
			name: "internal_hostname",
			cfg:  `<FullyQualifiedDomainName>aws-arena-core</FullyQualifiedDomainName><Port>80</Port><Type>HTTP</Type>`,
			hc:   HealthCheck{FullyQualifiedDomainName: "aws-arena-core", Port: 80, Type: "HTTP"},
		},
		{
			name: "userinfo_in_host",
			cfg:  `<FullyQualifiedDomainName>foo@127.0.0.1</FullyQualifiedDomainName><Port>80</Port><Type>HTTP</Type>`,
			hc:   HealthCheck{FullyQualifiedDomainName: "foo@127.0.0.1", Port: 80, Type: "HTTP"},
		},
		{
			name: "control_port_4566",
			cfg:  `<IPAddress>10.0.1.10</IPAddress><Port>4566</Port><Type>HTTP</Type>`,
			hc:   HealthCheck{IPAddress: "10.0.1.10", Port: 4566, Type: "HTTP"},
		},
		{
			name: "crlf_resource_path",
			cfg:  `<IPAddress>10.0.1.10</IPAddress><Port>80</Port><Type>HTTP</Type><ResourcePath>/ok&#x0d;&#x0a;X-Evil: 1</ResourcePath>`,
			hc:   HealthCheck{IPAddress: "10.0.1.10", Port: 80, Type: "HTTP", ResourcePath: "/ok\r\nX-Evil: 1"},
		},
		{
			name: "imds_ipv6",
			cfg:  `<IPAddress>fd00:ec2::254</IPAddress><Port>80</Port><Type>HTTP</Type>`,
			hc:   HealthCheck{IPAddress: "fd00:ec2::254", Port: 80, Type: "HTTP"},
		},
		{
			name: "link_local_ipv6",
			cfg:  `<IPAddress>fe80::1</IPAddress><Port>80</Port><Type>HTTP</Type>`,
			hc:   HealthCheck{IPAddress: "fe80::1", Port: 80, Type: "HTTP"},
		},
		{
			name: "localhost_subdomain",
			cfg:  `<FullyQualifiedDomainName>api.localhost</FullyQualifiedDomainName><Port>80</Port><Type>HTTP</Type>`,
			hc:   HealthCheck{FullyQualifiedDomainName: "api.localhost", Port: 80, Type: "HTTP"},
		},
	}

	for _, tc := range apiCases {
		body := `<CreateHealthCheckRequest><CallerReference>ref-` + tc.name + `</CallerReference><HealthCheckConfig>` + tc.cfg + `</HealthCheckConfig></CreateHealthCheckRequest>`
		rec := call(http.MethodPost, "/2013-04-01/healthcheck", "CreateHealthCheck", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: expected 400 from CreateHealthCheck, got %d (%s)", tc.name, rec.Code, rec.Body.String())
		}
		if ok, msg := prober.probeOne(ctx, tc.hc); ok {
			t.Fatalf("%s: expected probeOne to reject target, got ok=true (%s)", tc.name, msg)
		}
	}

	// Port 8080 must also be blocked unconditionally in probeOne.
	if ok, msg := prober.probeOne(ctx, HealthCheck{IPAddress: "10.0.1.10", Port: 8080, Type: "HTTP"}); ok {
		t.Fatalf("expected probeOne to block port 8080, got ok=true (%s)", msg)
	}

	// Valid VPC health check succeeds CreateHealthCheck, and UpdateHealthCheck rejects SSRF mutations.
	validRec := call(http.MethodPost, "/2013-04-01/healthcheck", "CreateHealthCheck",
		`<CreateHealthCheckRequest><CallerReference>ref-ok</CallerReference><HealthCheckConfig><IPAddress>10.0.1.10</IPAddress><Port>80</Port><Type>HTTP</Type><ResourcePath>/health</ResourcePath></HealthCheckConfig></CreateHealthCheckRequest>`)
	if validRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for valid VPC HC, got %d (%s)", validRec.Code, validRec.Body.String())
	}
	hcID := strings.TrimPrefix(validRec.Header().Get("Location"), "/2013-04-01/healthcheck/")
	updBad := call(http.MethodPatch, "/2013-04-01/healthcheck/"+hcID, "UpdateHealthCheck",
		`<UpdateHealthCheckRequest><ResourcePath>/ok&#x0d;&#x0a;Injected: true</ResourcePath></UpdateHealthCheckRequest>`)
	if updBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for UpdateHealthCheck CRLF path, got %d (%s)", updBad.Code, updBad.Body.String())
	}
	updBadIP := call(http.MethodPatch, "/2013-04-01/healthcheck/"+hcID, "UpdateHealthCheck",
		`<UpdateHealthCheckRequest><IPAddress>169.254.169.254</IPAddress></UpdateHealthCheckRequest>`)
	if updBadIP.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for UpdateHealthCheck IMDS IP, got %d (%s)", updBadIP.Code, updBadIP.Body.String())
	}
}

func TestRoute53HealthCheckProberClearSessionMidFlightNoResurrect(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "r53-race.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ec2Store := ec2cp.NewStore(st)
	sid := "s-r53-race"
	acct := "111111111111"

	inFlight := make(chan struct{})
	release := make(chan struct{})
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(inFlight)
		<-release
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer probeSrv.Close()

	u, _ := url.Parse(probeSrv.URL)
	host := u.Hostname()
	port, _ := strconv.Atoi(u.Port())

	svc := NewService(ec2Store)
	var notified atomic.Bool
	svc.SetOnChange(func(string) {
		notified.Store(true)
	})
	prober := NewHealthCheckProber(svc, time.Hour)
	prober.SetAllowLoopbackForTest(true)
	defer prober.StopAll()
	svc.SetProber(prober)

	hcID := "hc-inflight"
	if err := ec2Store.Put(ctx, sid, acct, globalReg, hcKind, hcID, HealthCheck{
		ID:               hcID,
		AccountID:        acct,
		CallerReference:  "ref-race",
		Type:             "HTTP",
		IPAddress:        host,
		Port:             port,
		ResourcePath:     "/slow",
		FailureThreshold: 1,
	}); err != nil {
		t.Fatalf("put health check: %v", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		prober.ProbeNow(ctx, sid)
	}()

	<-inFlight
	svc.ClearSession(sid)
	close(release)
	<-done

	if st, ok := prober.Status(sid, hcID); ok {
		t.Fatalf("expected no resurrected status after ClearSession mid-flight, got %+v", st)
	}
	if notified.Load() {
		t.Fatalf("expected no stale notifyChange after ClearSession mid-flight")
	}
}

func TestRoute53ProberZonedIPv6PortsUnsupportedAndUpdatePortValidation(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "r53-fixes.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ec2Store := ec2cp.NewStore(st)
	sid := "s-r53-fixes"
	acct := "111111111111"

	svc := NewService(ec2Store)
	prober := NewHealthCheckProber(svc, time.Hour)
	defer prober.StopAll()
	svc.SetProber(prober)
	c := &sts.CallerIdentity{SessionID: sid, AccountID: acct}

	// Zoned IPv6 link-local / IMDS must be blocked.
	for _, raw := range []string{"fe80::1%eth0", "fd00:ec2::254%eth0"} {
		addr, err := netip.ParseAddr(raw)
		if err != nil {
			t.Fatalf("ParseAddr(%q): %v", raw, err)
		}
		if !isBlockedIP(addr, false) {
			t.Fatalf("expected zoned IPv6 %q blocked", raw)
		}
	}

	// Ports 8443 and 15001 must be blocked.
	for _, port := range []int{8443, 15001} {
		if err := validateHealthCheckConfig(HealthCheck{IPAddress: "10.0.1.10", Port: port, Type: "HTTP"}, false, true); err == nil {
			t.Fatalf("expected port %d rejected", port)
		}
	}

	// Unsupported probe types must NOT silently report healthy.
	if ok, msg := prober.probeOne(ctx, HealthCheck{IPAddress: "10.0.1.10", Type: "CALCULATED"}); ok {
		t.Fatalf("expected CALCULATED probe type not marked healthy, got ok=true (%s)", msg)
	}

	// updateHealthCheck must reject Port <= 0 with 400 InvalidInput.
	createBody := `<CreateHealthCheckRequest><CallerReference>ref-upd</CallerReference><HealthCheckConfig><IPAddress>10.0.1.10</IPAddress><Port>8081</Port><Type>HTTP</Type></HealthCheckConfig></CreateHealthCheckRequest>`
	cRec := httptest.NewRecorder()
	svc.HandleAWS(cRec, httptest.NewRequest(http.MethodPost, "/2013-04-01/healthcheck", strings.NewReader(createBody)), &gateway.ParsedRequest{Service: "route53", Operation: "CreateHealthCheck", RawBody: []byte(createBody)}, c)
	if cRec.Code != http.StatusCreated {
		t.Fatalf("CreateHealthCheck: %d %s", cRec.Code, cRec.Body.String())
	}
	hcID := strings.TrimPrefix(cRec.Header().Get("Location"), "/2013-04-01/healthcheck/")
	for _, badPort := range []string{"0", "-1"} {
		updBody := `<UpdateHealthCheckRequest><Port>` + badPort + `</Port></UpdateHealthCheckRequest>`
		uRec := httptest.NewRecorder()
		svc.HandleAWS(uRec, httptest.NewRequest(http.MethodPost, "/2013-04-01/healthcheck/"+hcID, strings.NewReader(updBody)), &gateway.ParsedRequest{Service: "route53", Operation: "UpdateHealthCheck", RawBody: []byte(updBody)}, c)
		if uRec.Code != http.StatusBadRequest || !strings.Contains(uRec.Body.String(), "InvalidInput") {
			t.Fatalf("expected 400 InvalidInput for Port=%s, got %d %s", badPort, uRec.Code, uRec.Body.String())
		}
	}
}
