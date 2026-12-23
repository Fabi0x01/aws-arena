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
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type fakePLRAM struct {
	shared map[string]bool
	arns   map[string][]string
}

func (f fakePLRAM) IsSharedWith(_ context.Context, _, resARN, callerAcct string) bool {
	return f.shared[resARN+"|"+callerAcct]
}
func (f fakePLRAM) SharedResourceARNs(_ context.Context, _, callerAcct, _, resType string) []string {
	return f.arns[callerAcct+"|"+resType]
}

func TestManagedPrefixListCRUDAndRAMSharing(t *testing.T) {
	st, err := db.Open(filepath.Join(t.TempDir(), "pl.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	svc := NewService(NewStore(st), nil, nil, nil)
	owner := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}
	member := &sts.CallerIdentity{SessionID: "s1", AccountID: "222222222222"}

	call := func(c *sts.CallerIdentity, op string, form url.Values) (int, string) {
		form.Set("Action", op)
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rr := httptest.NewRecorder()
		svc.HandleAWS(rr, req, &gateway.ParsedRequest{Service: "ec2", Operation: op, Region: "us-east-1"}, c)
		return rr.Code, rr.Body.String()
	}

	code, body := call(owner, "CreateManagedPrefixList", url.Values{
		"PrefixListName":      {"corp-egress"},
		"AddressFamily":       {"IPv4"},
		"MaxEntries":          {"20"},
		"Entry.1.Cidr":        {"10.10.0.0/16"},
		"Entry.1.Description": {"HQ"},
	})
	if code != 200 || !strings.Contains(body, "corp-egress") {
		t.Fatalf("CreateManagedPrefixList failed: %d %s", code, body)
	}
	start := strings.Index(body, "<prefixListId>") + len("<prefixListId>")
	end := strings.Index(body, "</prefixListId>")
	plID := body[start:end]
	plARN := ec2ARN("us-east-1", "111111111111", "prefix-list", plID)

	// ModifyManagedPrefixList increments version & adds entry.
	code, mod := call(owner, "ModifyManagedPrefixList", url.Values{
		"PrefixListId":     {plID},
		"AddEntry.1.Cidr":  {"10.20.0.0/16"},
	})
	if code != 200 || !strings.Contains(mod, "<version>2</version>") {
		t.Fatalf("ModifyManagedPrefixList failed: %d %s", code, mod)
	}

	// Share via RAM -> member sees it in DescribeManagedPrefixLists & GetManagedPrefixListEntries.
	svc.SetRAMShareResolver(fakePLRAM{
		shared: map[string]bool{plARN + "|222222222222": true},
		arns:   map[string][]string{"222222222222|prefix-list": {plARN}},
	})
	code, desc := call(member, "DescribeManagedPrefixLists", url.Values{})
	if code != 200 || !strings.Contains(desc, plID) {
		t.Fatalf("member should see RAM-shared prefix list, got %d %s", code, desc)
	}
	code, ents := call(member, "GetManagedPrefixListEntries", url.Values{"PrefixListId": {plID}})
	if code != 200 || !strings.Contains(ents, "10.20.0.0/16") {
		t.Fatalf("member GetManagedPrefixListEntries failed: %d %s", code, ents)
	}

	// Owner delete succeeds.
	if code, _ = call(owner, "DeleteManagedPrefixList", url.Values{"PrefixListId": {plID}}); code != 200 {
		t.Fatalf("DeleteManagedPrefixList failed: %d", code)
	}
}
