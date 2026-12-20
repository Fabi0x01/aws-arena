package route53

import (
	"context"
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

func TestRoute53FullLifecycleAndIsolation(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "r53.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ec2Store := ec2cp.NewStore(st)
	sid := "s-r53"
	acct1 := "111111111111"
	acct2 := "222222222222"

	// Seed two VPCs in acct1 and one in acct2.
	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "vpc", "vpc-a1", ec2cp.VPC{ID: "vpc-a1", AccountID: acct1, Region: "us-east-1", CidrBlock: "10.0.0.0/16", State: "available"})
	_ = ec2Store.Put(ctx, sid, acct1, "us-east-1", "vpc", "vpc-a2", ec2cp.VPC{ID: "vpc-a2", AccountID: acct1, Region: "us-east-1", CidrBlock: "10.1.0.0/16", State: "available"})
	_ = ec2Store.Put(ctx, sid, acct2, "us-east-1", "vpc", "vpc-b1", ec2cp.VPC{ID: "vpc-b1", AccountID: acct2, Region: "us-east-1", CidrBlock: "10.2.0.0/16", State: "available"})

	changes := 0
	svc := NewService(ec2Store)
	svc.SetOnChange(func(sessionID string) {
		if sessionID == sid {
			changes++
		}
	})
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

	// 1. Private zone referencing foreign VPC must fail.
	rec := call(c1, http.MethodPost, "/2013-04-01/hostedzone", "CreateHostedZone",
		`<CreateHostedZoneRequest><Name>internal.local</Name><CallerReference>r1</CallerReference><VPC><VPCRegion>us-east-1</VPCRegion><VPCId>vpc-b1</VPCId></VPC><HostedZoneConfig><PrivateZone>true</PrivateZone></HostedZoneConfig></CreateHostedZoneRequest>`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "InvalidVPCId") {
		t.Fatalf("expected 400 InvalidVPCId for foreign VPC, got %d %s", rec.Code, rec.Body.String())
	}

	// 2. Create private zone for vpc-a1.
	rec = call(c1, http.MethodPost, "/2013-04-01/hostedzone", "CreateHostedZone",
		`<CreateHostedZoneRequest><Name>arena.internal</Name><CallerReference>r2</CallerReference><VPC><VPCRegion>us-east-1</VPCRegion><VPCId>vpc-a1</VPCId></VPC><HostedZoneConfig><Comment>priv</Comment><PrivateZone>true</PrivateZone></HostedZoneConfig></CreateHostedZoneRequest>`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("CreateHostedZone private failed: %d %s", rec.Code, rec.Body.String())
	}
	loc := rec.Header().Get("Location")
	zoneID := strings.TrimPrefix(loc, "/2013-04-01/hostedzone/")
	if zoneID == "" {
		t.Fatalf("missing zone ID in Location %q", loc)
	}

	// Cross-account GetHostedZone must return 404.
	if r2 := call(c2, http.MethodGet, "/2013-04-01/hostedzone/"+zoneID, "GetHostedZone", ""); r2.Code != http.StatusNotFound {
		t.Fatalf("expected 404 cross-account GetHostedZone, got %d", r2.Code)
	}

	// 3. Upsert A + CNAME records.
	rrBody := `<ChangeResourceRecordSetsRequest><ChangeBatch><Changes>` +
		`<Change><Action>UPSERT</Action><ResourceRecordSet><Name>api.arena.internal</Name><Type>A</Type><TTL>60</TTL><ResourceRecords><ResourceRecord><Value>10.0.1.10</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></Change>` +
		`<Change><Action>UPSERT</Action><ResourceRecordSet><Name>_abc.app.arena.internal</Name><Type>CNAME</Type><TTL>60</TTL><ResourceRecords><ResourceRecord><Value>_xyz.acm-validations.aws</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></Change>` +
		`</Changes></ChangeBatch></ChangeResourceRecordSetsRequest>`
	if r := call(c1, http.MethodPost, "/2013-04-01/hostedzone/"+zoneID+"/rrset", "ChangeResourceRecordSets", rrBody); r.Code != http.StatusOK {
		t.Fatalf("ChangeResourceRecordSets failed: %d %s", r.Code, r.Body.String())
	}

	// Verify RecordsForVPC + HasValidationCNAME.
	vpcRecs := svc.RecordsForVPC(ctx, sid, acct1, "vpc-a1")
	if len(vpcRecs) != 2 {
		t.Fatalf("expected 2 VPC private records, got %+v", vpcRecs)
	}
	if !svc.HasValidationCNAME(ctx, sid, acct1, "_abc.app.arena.internal.", "_xyz.acm-validations.aws.") {
		t.Fatalf("expected HasValidationCNAME=true")
	}
	if svc.HasValidationCNAME(ctx, sid, acct2, "_abc.app.arena.internal.", "_xyz.acm-validations.aws.") {
		t.Fatalf("expected cross-account HasValidationCNAME=false")
	}

	// 4. DeleteHostedZone must fail while non-NS/SOA records exist.
	if r := call(c1, http.MethodDelete, "/2013-04-01/hostedzone/"+zoneID, "DeleteHostedZone", ""); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "HostedZoneNotEmpty") {
		t.Fatalf("expected HostedZoneNotEmpty, got %d %s", r.Code, r.Body.String())
	}

	// 5. Disassociate last VPC must fail; associate vpc-a2 then disassociate vpc-a1 succeeds.
	disBody := `<DisassociateVPCFromHostedZoneRequest><VPC><VPCRegion>us-east-1</VPCRegion><VPCId>vpc-a1</VPCId></VPC></DisassociateVPCFromHostedZoneRequest>`
	if r := call(c1, http.MethodPost, "/2013-04-01/hostedzone/"+zoneID+"/disassociatevpc", "DisassociateVPCFromHostedZone", disBody); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "LastVPCAssociation") {
		t.Fatalf("expected LastVPCAssociation, got %d %s", r.Code, r.Body.String())
	}
	assocBody := `<AssociateVPCWithHostedZoneRequest><VPC><VPCRegion>us-east-1</VPCRegion><VPCId>vpc-a2</VPCId></VPC></AssociateVPCWithHostedZoneRequest>`
	if r := call(c1, http.MethodPost, "/2013-04-01/hostedzone/"+zoneID+"/associatevpc", "AssociateVPCWithHostedZone", assocBody); r.Code != http.StatusOK {
		t.Fatalf("AssociateVPC failed: %d %s", r.Code, r.Body.String())
	}
	if r := call(c1, http.MethodPost, "/2013-04-01/hostedzone/"+zoneID+"/disassociatevpc", "DisassociateVPCFromHostedZone", disBody); r.Code != http.StatusOK {
		t.Fatalf("DisassociateVPC failed: %d %s", r.Code, r.Body.String())
	}
	if len(svc.RecordsForVPC(ctx, sid, acct1, "vpc-a1")) != 0 || len(svc.RecordsForVPC(ctx, sid, acct1, "vpc-a2")) != 2 {
		t.Fatalf("expected records moved from vpc-a1 to vpc-a2")
	}

	// 6. Health check CRUD (allows private RFC1918 IP).
	hcRec := call(c1, http.MethodPost, "/2013-04-01/healthcheck", "CreateHealthCheck",
		`<CreateHealthCheckRequest><CallerReference>hc-1</CallerReference><HealthCheckConfig><IPAddress>10.0.1.10</IPAddress><Port>8080</Port><Type>HTTP</Type><ResourcePath>/health</ResourcePath></HealthCheckConfig></CreateHealthCheckRequest>`)
	if hcRec.Code != http.StatusCreated {
		t.Fatalf("CreateHealthCheck failed: %d %s", hcRec.Code, hcRec.Body.String())
	}
	hcID := strings.TrimPrefix(hcRec.Header().Get("Location"), "/2013-04-01/healthcheck/")
	if r := call(c1, http.MethodGet, "/2013-04-01/healthcheck/"+hcID, "GetHealthCheck", ""); r.Code != http.StatusOK {
		t.Fatalf("GetHealthCheck failed: %d %s", r.Code, r.Body.String())
	}
	if r := call(c1, http.MethodDelete, "/2013-04-01/healthcheck/"+hcID, "DeleteHealthCheck", ""); r.Code != http.StatusOK {
		t.Fatalf("DeleteHealthCheck failed: %d %s", r.Code, r.Body.String())
	}
	if changes < 4 {
		t.Fatalf("expected >=4 onChange notifications, got %d", changes)
	}

	// 7. ACM response overlay: upgrades PENDING_VALIDATION -> ISSUED when CNAME exists.
	pending := []byte(`{"Certificate":{"CertificateArn":"arn:aws:acm:us-east-1:111111111111:certificate/c1","Status":"PENDING_VALIDATION","DomainValidationOptions":[{"DomainName":"app.arena.internal","ValidationStatus":"PENDING_VALIDATION","ResourceRecord":{"Name":"_abc.app.arena.internal.","Type":"CNAME","Value":"_xyz.acm-validations.aws."}}]}}`)
	out := TransformACMResponse(ctx, svc, &gateway.ParsedRequest{Service: "acm", Operation: "DescribeCertificate"}, sid, acct1, 200, pending)
	if !strings.Contains(string(out), `"ISSUED"`) || !strings.Contains(string(out), `"SUCCESS"`) {
		t.Fatalf("expected ACM cert upgraded to ISSUED/SUCCESS, got %s", string(out))
	}
	// ListCertificates should also reflect ISSUED after DescribeCertificate recorded expectations.
	listIn := []byte(`{"CertificateSummaryList":[{"CertificateArn":"arn:aws:acm:us-east-1:111111111111:certificate/c1","Status":"PENDING_VALIDATION"}]}`)
	listOut := TransformACMResponse(ctx, svc, &gateway.ParsedRequest{Service: "acm", Operation: "ListCertificates"}, sid, acct1, 200, listIn)
	if !strings.Contains(string(listOut), `"ISSUED"`) {
		t.Fatalf("expected ListCertificates upgraded to ISSUED, got %s", string(listOut))
	}

	// Emulator background DNS-timeout marks certs FAILED/ADDITIONAL_VERIFICATION_REQUIRED.
	timedOutValidated := []byte(`{"Certificate":{"CertificateArn":"arn:aws:acm:us-east-1:111111111111:certificate/c1","Status":"FAILED","FailureReason":"ADDITIONAL_VERIFICATION_REQUIRED","DomainValidationOptions":[{"DomainName":"app.arena.internal","ValidationStatus":"FAILED","ResourceRecord":{"Name":"_abc.app.arena.internal.","Type":"CNAME","Value":"_xyz.acm-validations.aws."}}]}}`)
	out2 := TransformACMResponse(ctx, svc, &gateway.ParsedRequest{Service: "acm", Operation: "DescribeCertificate"}, sid, acct1, 200, timedOutValidated)
	if !strings.Contains(string(out2), `"ISSUED"`) || strings.Contains(string(out2), "FailureReason") {
		t.Fatalf("expected validated timed-out cert upgraded to ISSUED, got %s", string(out2))
	}
	timedOutPending := []byte(`{"Certificate":{"CertificateArn":"arn:aws:acm:us-east-1:111111111111:certificate/c2","Status":"FAILED","FailureReason":"ADDITIONAL_VERIFICATION_REQUIRED","DomainValidationOptions":[{"DomainName":"missing.arena.internal","ValidationStatus":"FAILED","ResourceRecord":{"Name":"_missing.arena.internal.","Type":"CNAME","Value":"_missing.acm-validations.aws."}}]}}`)
	out3 := TransformACMResponse(ctx, svc, &gateway.ParsedRequest{Service: "acm", Operation: "DescribeCertificate"}, sid, acct1, 200, timedOutPending)
	if !strings.Contains(string(out3), `"PENDING_VALIDATION"`) || strings.Contains(string(out3), "FailureReason") {
		t.Fatalf("expected unvalidated timed-out cert masked to PENDING_VALIDATION, got %s", string(out3))
	}
	listTimedOut := []byte(`{"CertificateSummaryList":[{"CertificateArn":"arn:aws:acm:us-east-1:111111111111:certificate/c1","Status":"FAILED"},{"CertificateArn":"arn:aws:acm:us-east-1:111111111111:certificate/c2","Status":"FAILED"}]}`)
	listOut2 := TransformACMResponse(ctx, svc, &gateway.ParsedRequest{Service: "acm", Operation: "ListCertificates"}, sid, acct1, 200, listTimedOut)
	if !strings.Contains(string(listOut2), `certificate/c1","Status":"ISSUED"`) || !strings.Contains(string(listOut2), `certificate/c2","Status":"PENDING_VALIDATION"`) {
		t.Fatalf("expected ListCertificates c1=ISSUED and c2=PENDING_VALIDATION, got %s", string(listOut2))
	}

	// Encoded slash rejected by handler & ClearSession drops certExpected entries.
	badReq := httptest.NewRequest(http.MethodDelete, "/2013-04-01/hostedzone/"+zoneID+"%2Fbypass", nil)
	badRec := httptest.NewRecorder()
	svc.HandleAWS(badRec, badReq, &gateway.ParsedRequest{Service: "route53", Operation: "DeleteHostedZone"}, c1)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on encoded slash, got %d", badRec.Code)
	}
	svc.ClearSession(sid)
	if svc.isCertValidated(ctx, sid, acct1, "arn:aws:acm:us-east-1:111111111111:certificate/c1") {
		t.Fatalf("expected certExpected cleared after ClearSession")
	}
}
