package lakeformation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestLakeFormationEnforceAccess(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "lf.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	svc := NewService(d)
	ctx := context.Background()
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}
	admin := "arn:aws:iam::111111111111:role/DataAdmin"
	analyst := "arn:aws:iam::111111111111:role/Analyst"
	other := "arn:aws:iam::111111111111:role/Other"

	call := func(op string, body map[string]any) {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "lakeformation", Operation: op, Region: "us-east-1", RawBody: raw}
		if !svc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/"+op, nil), p, caller) {
			t.Fatalf("%s not handled", op)
		}
		if rr.Code >= 400 {
			t.Fatalf("%s failed: %d %s", op, rr.Code, rr.Body.String())
		}
	}

	// Default IAM_ALLOWED_PRINCIPALS allows unrestricted table
	if ok, _ := svc.EnforceAccess(ctx, "s1", "111111111111", "us-east-1", other, "raw_db", "events", "SELECT"); !ok {
		t.Fatal("expected IAM fallback allow before explicit LF grants")
	}

	// Configure admin + grant explicit table permission to Analyst
	call("PutDataLakeSettings", map[string]any{
		"DataLakeSettings": map[string]any{
			"DataLakeAdmins": []map[string]string{{"DataLakePrincipalIdentifier": admin}},
		},
	})
	call("GrantPermissions", map[string]any{
		"Principal":   map[string]string{"DataLakePrincipalIdentifier": analyst},
		"Resource":    map[string]any{"Table": map[string]string{"DatabaseName": "raw_db", "Name": "events"}},
		"Permissions": []string{"SELECT"},
	})

	if ok, _ := svc.EnforceAccess(ctx, "s1", "111111111111", "us-east-1", admin, "raw_db", "events", "DROP"); !ok {
		t.Fatal("expected DataLakeAdmin allowed")
	}
	if ok, _ := svc.EnforceAccess(ctx, "s1", "111111111111", "us-east-1", analyst, "raw_db", "events", "SELECT"); !ok {
		t.Fatal("expected Analyst SELECT allowed")
	}
	if ok, _ := svc.EnforceAccess(ctx, "s1", "111111111111", "us-east-1", other, "raw_db", "events", "SELECT"); ok {
		t.Fatal("expected Other denied once explicit LF grants exist on table")
	}

	// LF-Tag based access grant
	call("CreateLFTag", map[string]any{"TagKey": "tier", "TagValues": []string{"gold", "silver"}})
	call("AddLFTagsToResource", map[string]any{
		"Resource": map[string]any{"Table": map[string]string{"DatabaseName": "curated", "Name": "orders"}},
		"LFTags":   []map[string]any{{"TagKey": "tier", "TagValues": []string{"gold"}}},
	})
	call("GrantPermissions", map[string]any{
		"Principal": map[string]string{"DataLakePrincipalIdentifier": other},
		"Resource": map[string]any{
			"LFTagPolicy": map[string]any{
				"ResourceType": "TABLE",
				"Expression":   []map[string]any{{"TagKey": "tier", "TagValues": []string{"gold"}}},
			},
		},
		"Permissions": []string{"SELECT"},
	})
	if ok, _ := svc.EnforceAccess(ctx, "s1", "111111111111", "us-east-1", other, "curated", "orders", "SELECT"); !ok {
		t.Fatal("expected LF-Tag policy grant to allow Other on curated.orders")
	}
}
