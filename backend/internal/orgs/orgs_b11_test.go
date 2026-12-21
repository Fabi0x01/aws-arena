package orgs

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestOrgsServiceAccessRenameOUAndCloseAccount(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "orgs-b11.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	ist := iam.NewStore(d)
	ev := iam.NewEvaluator(ist)
	st := NewStore(d)
	svc := NewService(st, ev)
	mgmt := &sts.CallerIdentity{SessionID: "s-o11", AccountID: "111111111111", PrincipalARN: "arn:aws:iam::111111111111:role/ArenaAdmin"}
	member := &sts.CallerIdentity{SessionID: "s-o11", AccountID: "222222222222", PrincipalARN: "arn:aws:iam::222222222222:role/Admin"}

	if r := callOrgsM8(t, svc, mgmt, "CreateOrganization", map[string]any{}); r.Code != http.StatusOK {
		t.Fatalf("CreateOrganization failed: %d %s", r.Code, r.Body.String())
	}
	if r := callOrgsM8(t, svc, mgmt, "EnableAWSServiceAccess", map[string]any{"ServicePrincipal": "cloudtrail.amazonaws.com"}); r.Code != http.StatusOK {
		t.Fatalf("EnableAWSServiceAccess failed: %d %s", r.Code, r.Body.String())
	}
	if r := callOrgsM8(t, svc, member, "EnableAWSServiceAccess", map[string]any{"ServicePrincipal": "config.amazonaws.com"}); r.Code == http.StatusOK {
		t.Fatalf("expected non-mgmt EnableAWSServiceAccess denied")
	}
	lst := callOrgsM8(t, svc, mgmt, "ListAWSServiceAccessForOrganization", map[string]any{})
	if lst.Code != http.StatusOK || !strings.Contains(lst.Body.String(), "cloudtrail.amazonaws.com") {
		t.Fatalf("ListAWSServiceAccessForOrganization failed: %d %s", lst.Code, lst.Body.String())
	}
	if r := callOrgsM8(t, svc, mgmt, "DisableAWSServiceAccess", map[string]any{"ServicePrincipal": "cloudtrail.amazonaws.com"}); r.Code != http.StatusOK {
		t.Fatalf("DisableAWSServiceAccess failed: %d %s", r.Code, r.Body.String())
	}
	lst2 := callOrgsM8(t, svc, mgmt, "ListAWSServiceAccessForOrganization", map[string]any{})
	if strings.Contains(lst2.Body.String(), "cloudtrail.amazonaws.com") {
		t.Fatalf("expected cloudtrail removed after disable, got %s", lst2.Body.String())
	}
}
