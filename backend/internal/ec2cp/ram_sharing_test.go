package ec2cp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type fakeRAMResolver struct {
	shared map[string]map[string]bool // acct -> set of ARNs
}

func (f *fakeRAMResolver) SharedResourceARNs(_ context.Context, _, callerAcct, region, resourceType string) []string {
	var out []string
	for arn := range f.shared[callerAcct] {
		if region != "" && !strings.Contains(arn, ":"+region+":") {
			continue
		}
		if resourceType != "" && !strings.Contains(arn, ":"+resourceType+"/") {
			continue
		}
		out = append(out, arn)
	}
	return out
}

func (f *fakeRAMResolver) IsSharedWith(_ context.Context, _, resourceARN, callerAcct string) bool {
	return f.shared[callerAcct][resourceARN]
}

func xmlExtract(xmlStr, tag string) string {
	start := "<" + tag + ">"
	end := "</" + tag + ">"
	i := strings.Index(xmlStr, start)
	if i < 0 {
		return ""
	}
	rest := xmlStr[i+len(start):]
	j := strings.Index(rest, end)
	if j < 0 {
		return ""
	}
	return rest[:j]
}

func callEC2Form(t *testing.T, svc *Service, op string, form url.Values, caller *sts.CallerIdentity) (int, string) {
	t.Helper()
	form.Set("Action", op)
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "ec2", Operation: op, Region: "us-east-1"}, caller)
	return rec.Code, rec.Body.String()
}

func TestSharedSubnetDescribeAndRunInstances(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "ram-sub.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ec2Store := NewStore(st)
	iamStore := iam.NewStore(st)
	eval := iam.NewEvaluator(iamStore)
	svc := NewService(ec2Store, iamStore, eval, nil)

	res := &fakeRAMResolver{shared: map[string]map[string]bool{}}
	svc.SetRAMShareResolver(res)

	sid := "s-ram-sub"
	owner := &sts.CallerIdentity{SessionID: sid, AccountID: "111111111111", PrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin", IsRoot: true}
	member := &sts.CallerIdentity{SessionID: sid, AccountID: "222222222222", PrincipalARN: "arn:aws:iam::222222222222:role/OrganizationAccountAccessRole", IsRoot: true}

	_, body := callEC2Form(t, svc, "CreateVpc", url.Values{"CidrBlock": {"10.0.0.0/16"}}, owner)
	vpcID := xmlExtract(body, "vpcId")
	_, body = callEC2Form(t, svc, "CreateSubnet", url.Values{"VpcId": {vpcID}, "CidrBlock": {"10.0.1.0/24"}}, owner)
	subID := xmlExtract(body, "subnetId")
	subARN := "arn:aws:ec2:us-east-1:111111111111:subnet/" + subID

	// Not shared yet -> member does NOT see it
	_, desc := callEC2Form(t, svc, "DescribeSubnets", url.Values{}, member)
	if strings.Contains(desc, subID) {
		t.Fatalf("member should not see unshared subnet")
	}

	// Share subnet with member
	res.shared[member.AccountID] = map[string]bool{subARN: true}
	code, desc := callEC2Form(t, svc, "DescribeSubnets", url.Values{}, member)
	if code != 200 || !strings.Contains(desc, subID) || !strings.Contains(desc, "<ownerId>111111111111</ownerId>") {
		t.Fatalf("expected member to see shared subnet with ownerId, got %d %s", code, desc)
	}

	// Member launches instance into shared subnet (uses owner's VPC default SG safely)
	code, runResp := callEC2Form(t, svc, "RunInstances", url.Values{"SubnetId": {subID}, "MinCount": {"1"}, "MaxCount": {"1"}}, member)
	if code != 200 || !strings.Contains(runResp, "<instanceId>i-") {
		t.Fatalf("expected member RunInstances into shared subnet to succeed, got %d %s", code, runResp)
	}

	// Revoke share -> member loses visibility and RunInstances fails
	delete(res.shared[member.AccountID], subARN)
	_, desc = callEC2Form(t, svc, "DescribeSubnets", url.Values{}, member)
	if strings.Contains(desc, subID) {
		t.Fatalf("member should lose subnet visibility after revoke")
	}
	code, _ = callEC2Form(t, svc, "RunInstances", url.Values{"SubnetId": {subID}, "MinCount": {"1"}, "MaxCount": {"1"}}, member)
	if code < 400 {
		t.Fatalf("expected member RunInstances to fail after revoke, got %d", code)
	}
}

func TestSharedTGWCrossAccountAttachAndRoute(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "ram-tgw.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ec2Store := NewStore(st)
	iamStore := iam.NewStore(st)
	eval := iam.NewEvaluator(iamStore)
	svc := NewService(ec2Store, iamStore, eval, nil)

	res := &fakeRAMResolver{shared: map[string]map[string]bool{}}
	svc.SetRAMShareResolver(res)

	sid := "s-ram-tgw"
	owner := &sts.CallerIdentity{SessionID: sid, AccountID: "111111111111", PrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin", IsRoot: true}
	member := &sts.CallerIdentity{SessionID: sid, AccountID: "222222222222", PrincipalARN: "arn:aws:iam::222222222222:role/OrganizationAccountAccessRole", IsRoot: true}

	_, body := callEC2Form(t, svc, "CreateTransitGateway", url.Values{}, owner)
	tgwID := xmlExtract(body, "transitGatewayId")
	tgwARN := "arn:aws:ec2:us-east-1:111111111111:transit-gateway/" + tgwID

	_, mVpcBody := callEC2Form(t, svc, "CreateVpc", url.Values{"CidrBlock": {"10.20.0.0/16"}}, member)
	mVpcID := xmlExtract(mVpcBody, "vpcId")
	_, mSubBody := callEC2Form(t, svc, "CreateSubnet", url.Values{"VpcId": {mVpcID}, "CidrBlock": {"10.20.1.0/24"}}, member)
	mSubID := xmlExtract(mSubBody, "subnetId")
	_, mRtbBody := callEC2Form(t, svc, "CreateRouteTable", url.Values{"VpcId": {mVpcID}}, member)
	mRtbID := xmlExtract(mRtbBody, "routeTableId")

	// Share TGW with member
	res.shared[member.AccountID] = map[string]bool{tgwARN: true}

	code, desc := callEC2Form(t, svc, "DescribeTransitGateways", url.Values{}, member)
	if code != 200 || !strings.Contains(desc, tgwID) {
		t.Fatalf("expected member to see shared TGW, got %d %s", code, desc)
	}

	// Member attaches member VPC to shared TGW (must NOT hit ec2cp/store.go account-mismatch error!)
	code, attBody := callEC2Form(t, svc, "CreateTransitGatewayVpcAttachment", url.Values{
		"TransitGatewayId": {tgwID},
		"VpcId":            {mVpcID},
		"SubnetIds.1":      {mSubID},
	}, member)
	if code != 200 {
		t.Fatalf("CreateTransitGatewayVpcAttachment failed: %d %s", code, attBody)
	}
	attID := xmlExtract(attBody, "transitGatewayAttachmentId")
	if attID == "" {
		t.Fatalf("missing attachment id in %s", attBody)
	}

	// Member creates route pointing to shared TGW
	code, rtBody := callEC2Form(t, svc, "CreateRoute", url.Values{
		"RouteTableId":         {mRtbID},
		"DestinationCidrBlock": {"10.0.0.0/16"},
		"TransitGatewayId":     {tgwID},
	}, member)
	if code != 200 {
		t.Fatalf("CreateRoute to shared TGW failed: %d %s", code, rtBody)
	}

	// Both member and owner see the attachment
	_, mAtts := callEC2Form(t, svc, "DescribeTransitGatewayVpcAttachments", url.Values{}, member)
	_, oAtts := callEC2Form(t, svc, "DescribeTransitGatewayVpcAttachments", url.Values{}, owner)
	if !strings.Contains(mAtts, attID) || !strings.Contains(oAtts, attID) {
		t.Fatalf("expected both member & owner to see attachment %s\nmember=%s\nowner=%s", attID, mAtts, oAtts)
	}
}
