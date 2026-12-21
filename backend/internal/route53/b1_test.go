package route53

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func TestRoute53B1AliasResolverAndWeightedOrdering(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ec2Store := ec2cp.NewStore(st)
	svc := NewService(ec2Store)
	svc.SetAliasIPResolver(func(target string) []string {
		if strings.HasSuffix(target, ".alb.ingress.localhost") {
			return []string{"127.0.0.1"}
		}
		return nil
	})

	sid, acct := "sess-r53-b1", "111111111111"
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: "us-east-1"})
	wLow, wHigh := int64(10), int64(90)
	z := HostedZone{
		ID: "Z1", AccountID: acct, Name: "app.local.", PrivateZone: true,
		VPCs: []VPCAssociation{{VPCId: "vpc-1", VPCRegion: "us-east-1"}},
		Records: []RecordSet{
			{Name: "app.local.", Type: "A", AliasTarget: &AliasTarget{DNSName: "demo.alb.ingress.localhost"}},
			{Name: "w.app.local.", Type: "A", SetIdentifier: "low", Weight: &wLow, Values: []string{"10.0.0.1"}},
			{Name: "w.app.local.", Type: "A", SetIdentifier: "high", Weight: &wHigh, Values: []string{"10.0.0.2"}},
			{Name: "mail.app.local.", Type: "MX", Values: []string{"10 mx.app.local."}},
			{Name: "_svc._tcp.app.local.", Type: "SRV", Values: []string{"10 5 8080 svc.app.local."}},
		},
	}
	_ = ec2Store.Put(ctx, sid, acct, globalReg, zoneKind, z.ID, z)

	recs := svc.RecordsForVPC(ctx, sid, acct, "vpc-1")
	byName := map[string][]VPCPrivateRecord{}
	for _, r := range recs {
		k := r.Type + ":" + r.Name
		byName[k] = append(byName[k], r)
	}
	if rs := byName["A:app.local."]; len(rs) != 1 || len(rs[0].Values) != 1 || rs[0].Values[0] != "127.0.0.1" {
		t.Fatalf("expected alias A record 127.0.0.1, got %+v", rs)
	}
	var wVals []string
	for _, r := range byName["A:w.app.local."] {
		wVals = append(wVals, r.Values...)
	}
	if len(wVals) != 2 || wVals[0] != "10.0.0.2" {
		t.Fatalf("expected highest weight record first, got %+v", wVals)
	}
	if len(byName["MX:mail.app.local."]) == 0 {
		t.Fatalf("expected MX record in RecordsForVPC, got %+v", recs)
	}
	if len(byName["SRV:_svc._tcp.app.local."]) == 0 {
		t.Fatalf("expected SRV record in RecordsForVPC, got %+v", recs)
	}
}

func TestRoute53B1HTTPStringMatchAndRequestInterval(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ec2Store := ec2cp.NewStore(st)
	svc := NewService(ec2Store)
	prober := NewHealthCheckProber(svc, 50*time.Millisecond)
	prober.SetAllowLoopbackForTest(true)
	svc.SetProber(prober)

	var hits atomic.Int32
	var bodyText atomic.Value
	bodyText.Store("status:healthy")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(bodyText.Load().(string)))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	sid, acct := "sess-r53-hc", "111111111111"
	hc := HealthCheck{
		ID: "hc-1", AccountID: acct, Type: "HTTP_STR_MATCH",
		IPAddress: "127.0.0.1", Port: port, ResourcePath: "/",
		SearchString: "status:healthy", RequestInterval: 30, FailureThreshold: 1,
	}
	_ = ec2Store.Put(ctx, sid, acct, globalReg, hcKind, hc.ID, hc)

	prober.ProbeNow(ctx, sid)
	if h, known := prober.IsHealthy(sid, "hc-1"); !known || !h {
		t.Fatalf("expected healthy when search string matches")
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 hit, got %d", hits.Load())
	}

	// Non-forced probe within RequestInterval must skip.
	prober.probeIfDue(ctx, sid, false)
	if hits.Load() != 1 {
		t.Fatalf("expected RequestInterval gating to skip probe, got %d hits", hits.Load())
	}

	// Forced probe with missing search string must fail.
	bodyText.Store("status:degraded")
	prober.ProbeNow(ctx, sid)
	if h, known := prober.IsHealthy(sid, "hc-1"); !known || h {
		t.Fatalf("expected unhealthy when search string missing")
	}
}
