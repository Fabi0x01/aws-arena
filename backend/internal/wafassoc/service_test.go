package wafassoc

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

func TestWAFv2AssociationOverlayAndIsolation(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "waf.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := NewService(ec2cp.NewStore(st))
	c1 := &sts.CallerIdentity{SessionID: "s-waf", AccountID: "111111111111"}
	c2 := &sts.CallerIdentity{SessionID: "s-waf", AccountID: "222222222222"}
	acl1 := "arn:aws:wafv2:us-east-1:111111111111:regional/webacl/my-acl/abc"
	alb1 := "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/my-alb/123"
	alb2 := "arn:aws:elasticloadbalancing:us-east-1:222222222222:loadbalancer/app/other/456"

	call := func(c *sts.CallerIdentity, op, body string) (*httptest.ResponseRecorder, bool) {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		rec := httptest.NewRecorder()
		ok := svc.HandleAWS(rec, req, &gateway.ParsedRequest{Service: "wafv2", Operation: op, Region: "us-east-1", RawBody: []byte(body)}, c)
		return rec, ok
	}

	// Non-association op returns false (proxies to emulator).
	if _, ok := call(c1, "CreateWebACL", `{}`); ok {
		t.Fatalf("CreateWebACL must return false to proxy to aws-emulator")
	}

	// Cross-account, malformed non-ARN, empty account, and wrong-region resources rejected.
	if rec, ok := call(c1, "AssociateWebACL", `{"WebACLArn":"`+acl1+`","ResourceArn":"`+alb2+`"}`); !ok || rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 cross-account AssociateWebACL, got ok=%v code=%d", ok, rec.Code)
	}
	if rec, _ := call(c1, "AssociateWebACL", `{"WebACLArn":"`+acl1+`","ResourceArn":"not-an-arn"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 malformed ResourceArn, got %d", rec.Code)
	}
	if rec, _ := call(c1, "AssociateWebACL", `{"WebACLArn":"`+acl1+`","ResourceArn":"arn:aws:elasticloadbalancing:us-east-1::loadbalancer/app/empty/1"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 empty-account ResourceArn, got %d", rec.Code)
	}
	if rec, _ := call(c1, "AssociateWebACL", `{"WebACLArn":"`+acl1+`","ResourceArn":"arn:aws:elasticloadbalancing:eu-west-1:111111111111:loadbalancer/app/other/1"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 wrong-region ResourceArn, got %d", rec.Code)
	}

	// Associate + List + Get + Disassociate.
	if rec, _ := call(c1, "AssociateWebACL", `{"WebACLArn":"`+acl1+`","ResourceArn":"`+alb1+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("AssociateWebACL: %d %s", rec.Code, rec.Body.String())
	}
	if rec, _ := call(c1, "ListResourcesForWebACL", `{"WebACLArn":"`+acl1+`"}`); !strings.Contains(rec.Body.String(), alb1) {
		t.Fatalf("ListResourcesForWebACL missing ALB: %s", rec.Body.String())
	}
	if rec, _ := call(c2, "ListResourcesForWebACL", `{"WebACLArn":"`+acl1+`"}`); strings.Contains(rec.Body.String(), alb1) {
		t.Fatalf("cross-account ListResourcesForWebACL leaked ALB")
	}
	if rec, _ := call(c1, "DisassociateWebACL", `{"ResourceArn":"`+alb1+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("DisassociateWebACL: %d", rec.Code)
	}
	all, _ := svc.ListAll(context.Background(), "s-waf", "111111111111")
	if len(all) != 0 {
		t.Fatalf("expected 0 associations after disassociate, got %d", len(all))
	}
}
