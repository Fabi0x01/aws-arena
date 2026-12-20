package controltower

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestCreateLandingZoneHonorsExplicitRegions(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "ct-regions.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()

	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	orgsSvc := orgs.NewService(orgs.NewStore(d), eval)
	ctSvc := NewService(d, orgsSvc, ec2cp.NewStore(d))

	raw := []byte(`{"regions":["eu-west-1","eu-central-1"]}`)
	req := httptest.NewRequest(http.MethodPost, "/create-landing-zone", nil)
	rec := httptest.NewRecorder()
	caller := &sts.CallerIdentity{SessionID: "sess-reg", AccountID: "111111111111", PrincipalARN: "arn:aws:iam::111111111111:root"}
	if !ctSvc.HandleAWS(rec, req, &gateway.ParsedRequest{
		Service: "controltower", Operation: "CreateLandingZone", Region: "us-east-1", RawBody: raw,
	}, caller) {
		t.Fatal("expected CreateLandingZone handled")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	lz, err := ctSvc.GetLandingZone(context.Background(), "sess-reg")
	if err != nil || lz == nil {
		t.Fatalf("GetLandingZone failed: %v", err)
	}
	want := []string{"eu-west-1", "eu-central-1"}
	if !reflect.DeepEqual(lz.Regions, want) {
		t.Fatalf("expected regions %v, got %v", want, lz.Regions)
	}

	// Empty body falls back to p.Region.
	rec2 := httptest.NewRecorder()
	caller2 := &sts.CallerIdentity{SessionID: "sess-fallback", AccountID: "111111111111", PrincipalARN: "arn:aws:iam::111111111111:root"}
	ctSvc.HandleAWS(rec2, req, &gateway.ParsedRequest{
		Service: "controltower", Operation: "CreateLandingZone", Region: "us-west-2",
	}, caller2)
	lz2, _ := ctSvc.GetLandingZone(context.Background(), "sess-fallback")
	if lz2 == nil || !reflect.DeepEqual(lz2.Regions, []string{"us-west-2"}) {
		t.Fatalf("expected fallback regions [us-west-2], got %+v", lz2)
	}
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["arn"] == "" || resp["operationIdentifier"] == "" {
		t.Fatalf("missing arn/operationIdentifier in response: %+v", resp)
	}
}
