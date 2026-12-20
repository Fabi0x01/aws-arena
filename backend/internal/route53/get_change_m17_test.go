package route53

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type xmlChangeInfo struct {
	ID          string `xml:"Id"`
	Status      string `xml:"Status"`
	SubmittedAt string `xml:"SubmittedAt"`
}

func extractChangeID(t *testing.T, body []byte) string {
	t.Helper()
	var resp struct {
		ChangeInfo xmlChangeInfo `xml:"ChangeInfo"`
	}
	if err := xml.Unmarshal(body, &resp); err != nil {
		t.Fatalf("unmarshal ChangeInfo from %s: %v", string(body), err)
	}
	if !strings.HasPrefix(resp.ChangeInfo.ID, "/change/C") {
		t.Fatalf("expected /change/C... ID, got %q", resp.ChangeInfo.ID)
	}
	return resp.ChangeInfo.ID
}

func TestRoute53GetChangeLifecycleAndIsolation(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "r53-change.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ec2Store := ec2cp.NewStore(st)
	sid := "s-r53-chg"
	acct1 := "111111111111"
	acct2 := "222222222222"

	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct1, Region: "us-east-1", CidrBlock: "10.0.0.0/16", State: "available"})
	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "vpc", "vpc-2", ec2cp.VPC{ID: "vpc-2", AccountID: acct1, Region: "us-east-1", CidrBlock: "10.1.0.0/16", State: "available"})

	svc := NewService(ec2Store)
	c1 := &sts.CallerIdentity{SessionID: sid, AccountID: acct1}
	c2 := &sts.CallerIdentity{SessionID: sid, AccountID: acct2}

	call := func(c *sts.CallerIdentity, method, path, op, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		ok := svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "route53", Operation: op, RawBody: []byte(body)}, c)
		if !ok {
			t.Fatalf("HandleAWS returned false for %s %s", method, op)
		}
		return rec
	}

	assertGetChange := func(label, changePath string) {
		t.Helper()
		bareID := strings.TrimPrefix(changePath, "/change/")
		rec := call(c1, http.MethodGet, "/2013-04-01/change/"+bareID, "GetChange", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: GetChange(%s) got %d: %s", label, bareID, rec.Code, rec.Body.String())
		}
		var parsed struct {
			XMLName    xml.Name      `xml:"GetChangeResponse"`
			ChangeInfo xmlChangeInfo `xml:"ChangeInfo"`
		}
		if err := xml.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
			t.Fatalf("%s: unmarshal GetChangeResponse: %v (body=%s)", label, err, rec.Body.String())
		}
		if parsed.XMLName.Space != xmlNS {
			t.Fatalf("%s: expected xmlns %q, got %q", label, xmlNS, parsed.XMLName.Space)
		}
		if parsed.ChangeInfo.ID != changePath {
			t.Fatalf("%s: expected Id %q, got %q", label, changePath, parsed.ChangeInfo.ID)
		}
		if parsed.ChangeInfo.Status != "INSYNC" {
			t.Fatalf("%s: expected Status INSYNC, got %q", label, parsed.ChangeInfo.Status)
		}
		if _, err := time.Parse(time.RFC3339, parsed.ChangeInfo.SubmittedAt); err != nil {
			t.Fatalf("%s: expected RFC3339 SubmittedAt, got %q: %v", label, parsed.ChangeInfo.SubmittedAt, err)
		}

		// Cross-account GetChange must return 404 NoSuchChange.
		cross := call(c2, http.MethodGet, "/2013-04-01/change/"+bareID, "GetChange", "")
		if cross.Code != http.StatusNotFound || !strings.Contains(cross.Body.String(), "NoSuchChange") {
			t.Fatalf("%s: expected cross-account 404 NoSuchChange, got %d %s", label, cross.Code, cross.Body.String())
		}
	}

	// 1. CreateHostedZone
	createRec := call(c1, http.MethodPost, "/2013-04-01/hostedzone", "CreateHostedZone",
		`<CreateHostedZoneRequest><Name>m17.internal</Name><CallerReference>cr1</CallerReference><VPC><VPCRegion>us-east-1</VPCRegion><VPCId>vpc-1</VPCId></VPC><HostedZoneConfig><PrivateZone>true</PrivateZone></HostedZoneConfig></CreateHostedZoneRequest>`)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("CreateHostedZone failed: %d %s", createRec.Code, createRec.Body.String())
	}
	zoneID := strings.TrimPrefix(createRec.Header().Get("Location"), "/2013-04-01/hostedzone/")
	createChangeID := extractChangeID(t, createRec.Body.Bytes())
	assertGetChange("CreateHostedZone", createChangeID)

	// 2. ChangeResourceRecordSets (UPSERT then DELETE so zone becomes empty)
	upsertBody := `<ChangeResourceRecordSetsRequest><ChangeBatch><Changes><Change><Action>UPSERT</Action><ResourceRecordSet><Name>app.m17.internal</Name><Type>A</Type><TTL>60</TTL><ResourceRecords><ResourceRecord><Value>10.0.1.5</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></Change></Changes></ChangeBatch></ChangeResourceRecordSetsRequest>`
	rrRec := call(c1, http.MethodPost, "/2013-04-01/hostedzone/"+zoneID+"/rrset", "ChangeResourceRecordSets", upsertBody)
	if rrRec.Code != http.StatusOK {
		t.Fatalf("ChangeResourceRecordSets UPSERT failed: %d %s", rrRec.Code, rrRec.Body.String())
	}
	assertGetChange("ChangeResourceRecordSets UPSERT", extractChangeID(t, rrRec.Body.Bytes()))

	// 3. AssociateVPCWithHostedZone & DisassociateVPCFromHostedZone
	assocRec := call(c1, http.MethodPost, "/2013-04-01/hostedzone/"+zoneID+"/associatevpc", "AssociateVPCWithHostedZone",
		`<AssociateVPCWithHostedZoneRequest><VPC><VPCRegion>us-east-1</VPCRegion><VPCId>vpc-2</VPCId></VPC></AssociateVPCWithHostedZoneRequest>`)
	if assocRec.Code != http.StatusOK {
		t.Fatalf("AssociateVPC failed: %d %s", assocRec.Code, assocRec.Body.String())
	}
	assertGetChange("AssociateVPCWithHostedZone", extractChangeID(t, assocRec.Body.Bytes()))

	disRec := call(c1, http.MethodPost, "/2013-04-01/hostedzone/"+zoneID+"/disassociatevpc", "DisassociateVPCFromHostedZone",
		`<DisassociateVPCFromHostedZoneRequest><VPC><VPCRegion>us-east-1</VPCRegion><VPCId>vpc-2</VPCId></VPC></DisassociateVPCFromHostedZoneRequest>`)
	if disRec.Code != http.StatusOK {
		t.Fatalf("DisassociateVPC failed: %d %s", disRec.Code, disRec.Body.String())
	}
	assertGetChange("DisassociateVPCFromHostedZone", extractChangeID(t, disRec.Body.Bytes()))

	// 4. Delete the custom record and DeleteHostedZone
	delRRBody := `<ChangeResourceRecordSetsRequest><ChangeBatch><Changes><Change><Action>DELETE</Action><ResourceRecordSet><Name>app.m17.internal</Name><Type>A</Type><TTL>60</TTL><ResourceRecords><ResourceRecord><Value>10.0.1.5</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></Change></Changes></ChangeBatch></ChangeResourceRecordSetsRequest>`
	if r := call(c1, http.MethodPost, "/2013-04-01/hostedzone/"+zoneID+"/rrset", "ChangeResourceRecordSets", delRRBody); r.Code != http.StatusOK {
		t.Fatalf("ChangeResourceRecordSets DELETE failed: %d %s", r.Code, r.Body.String())
	}
	delRec := call(c1, http.MethodDelete, "/2013-04-01/hostedzone/"+zoneID, "DeleteHostedZone", "")
	if delRec.Code != http.StatusOK {
		t.Fatalf("DeleteHostedZone failed: %d %s", delRec.Code, delRec.Body.String())
	}
	assertGetChange("DeleteHostedZone", extractChangeID(t, delRec.Body.Bytes()))

	// 5. Unknown change ID returns 404 NoSuchChange.
	missing := call(c1, http.MethodGet, "/2013-04-01/change/C000000000000", "GetChange", "")
	if missing.Code != http.StatusNotFound || !strings.Contains(missing.Body.String(), "NoSuchChange") {
		t.Fatalf("expected 404 NoSuchChange for unknown ID, got %d %s", missing.Code, missing.Body.String())
	}
}

func TestGatewayClassifyRoute53GetChange(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/2013-04-01/change/C1234567890AB", nil)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIAEXAMPLE/20261220/us-east-1/route53/aws4_request, SignedHeaders=host, Signature=deadbeef")
	p, err := gateway.ClassifyRequest(req, nil)
	if err != nil {
		t.Fatalf("ClassifyRequest: %v", err)
	}
	if p.Service != "route53" || p.Operation != "GetChange" || p.Action != "route53:GetChange" {
		t.Fatalf("got svc=%q op=%q action=%q, want route53/GetChange/route53:GetChange", p.Service, p.Operation, p.Action)
	}
	wantARN := "arn:aws:route53:::change/C1234567890AB"
	if len(p.ResourceARNs) != 1 || p.ResourceARNs[0] != wantARN {
		t.Fatalf("got ResourceARNs=%v, want [%s]", p.ResourceARNs, wantARN)
	}
}

func TestRoute53GetChangeRejectsEncodedSlashAndAllowsSingleChangePrefix(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "r53-change-bypass.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ec2Store := ec2cp.NewStore(st)
	sid := "s-r53-bypass"
	acct := "111111111111"
	_ = ec2Store.Put(ctx, sid, acct, globalReg, changeKind, "C123", ChangeRecord{
		ID:          "C123",
		AccountID:   acct,
		Status:      "INSYNC",
		SubmittedAt: time.Now().UTC().Format(time.RFC3339),
	})

	svc := NewService(ec2Store)
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct}

	badPaths := []string{
		"/2013-04-01/change/%2Fchange%2FC123",
		"/2013-04-01/change/change%2FC123",
		"/2013-04-01/change/change/change/C123",
		"/2013-04-01/change/",
	}
	for _, bp := range badPaths {
		req := httptest.NewRequest(http.MethodGet, bp, nil)
		req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIAEXAMPLE/20261220/us-east-1/route53/aws4_request, SignedHeaders=host, Signature=deadbeef")
		if _, err := gateway.ClassifyRequest(req, nil); err == nil {
			t.Errorf("ClassifyRequest(%q) expected error, got nil", bp)
		}
		// Direct call to getChange (bypassing HandleAWS) must also reject with 400 InvalidInput.
		rec := httptest.NewRecorder()
		svc.getChange(rec, req, &gateway.ParsedRequest{Service: "route53", Operation: "GetChange"}, caller)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "<Code>InvalidInput</Code>") {
			t.Errorf("getChange(%q) got %d %s, want 400 InvalidInput", bp, rec.Code, rec.Body.String())
		}
	}

	// Single literal /change/ prefix classifies cleanly to arn:aws:route53:::change/C123 and serves C123.
	okReq := httptest.NewRequest(http.MethodGet, "/2013-04-01/change/change/C123", nil)
	okReq.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIAEXAMPLE/20261220/us-east-1/route53/aws4_request, SignedHeaders=host, Signature=deadbeef")
	p, err := gateway.ClassifyRequest(okReq, nil)
	if err != nil {
		t.Fatalf("ClassifyRequest(/change/change/C123): %v", err)
	}
	if len(p.ResourceARNs) != 1 || p.ResourceARNs[0] != "arn:aws:route53:::change/C123" {
		t.Fatalf("got ResourceARNs=%v, want [arn:aws:route53:::change/C123]", p.ResourceARNs)
	}
	rec := httptest.NewRecorder()
	if !svc.HandleAWS(rec, okReq, p, caller) {
		t.Fatal("HandleAWS returned false for /change/change/C123")
	}
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<Id>/change/C123</Id>") {
		t.Fatalf("got %d %s, want 200 with /change/C123", rec.Code, rec.Body.String())
	}
}
