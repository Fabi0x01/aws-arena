package avp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestAVPCedarEvaluatorForbidTemplateAndBatch(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "avp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := NewService(store)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	call := func(op string, body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		p := &gateway.ParsedRequest{Service: "verifiedpermissions", Operation: op, Region: "us-east-1", RawBody: raw}
		rr := httptest.NewRecorder()
		if !svc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), p, caller) {
			t.Fatalf("op %s not handled", op)
		}
		if rr.Code != http.StatusOK {
			t.Fatalf("op %s failed: %d %s", op, rr.Code, rr.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}

	ps := call("CreatePolicyStore", map[string]any{"description": "app"})
	psID := ps["policyStoreId"].(string)

	// Schema roundtrip
	call("PutSchema", map[string]any{"policyStoreId": psID, "definition": map[string]any{"cedarJson": `{"MyApp":{}}`}})
	sch := call("GetSchema", map[string]any{"policyStoreId": psID})
	if !strings.Contains(sch["schema"].(string), "MyApp") {
		t.Fatalf("schema mismatch: %+v", sch)
	}

	// Permit group members to view docs when context.mfa == true
	call("CreatePolicy", map[string]any{
		"policyStoreId": psID,
		"definition": map[string]any{
			"static": map[string]any{
				"statement": `permit(principal in Group::"readers", action == Action::"view", resource) when { context.mfa == true && resource.classification != "secret" };`,
			},
		},
	})
	// Forbid overrides permit
	call("CreatePolicy", map[string]any{
		"policyStoreId": psID,
		"definition": map[string]any{
			"static": map[string]any{
				"statement": `forbid(principal == User::"bob", action == Action::"view", resource);`,
			},
		},
	})
	// Template-linked policy
	tmpl := call("CreatePolicyTemplate", map[string]any{
		"policyStoreId": psID,
		"statement":     `permit(principal == ?principal, action == Action::"edit", resource == ?resource);`,
	})
	call("CreatePolicy", map[string]any{
		"policyStoreId": psID,
		"definition": map[string]any{
			"templateLinked": map[string]any{
				"policyTemplateId": tmpl["policyTemplateId"],
				"principal":        map[string]any{"entityType": "User", "entityId": "carol"},
				"resource":         map[string]any{"entityType": "Doc", "entityId": "d1"},
			},
		},
	})

	entities := map[string]any{
		"entityList": []map[string]any{
			{
				"identifier": map[string]any{"entityType": "User", "entityId": "alice"},
				"parents":    []map[string]any{{"entityType": "Group", "entityId": "readers"}},
			},
			{
				"identifier": map[string]any{"entityType": "User", "entityId": "bob"},
				"parents":    []map[string]any{{"entityType": "Group", "entityId": "readers"}},
			},
			{
				"identifier": map[string]any{"entityType": "Doc", "entityId": "d1"},
				"attributes": map[string]any{"classification": "internal"},
			},
			{
				"identifier": map[string]any{"entityType": "Doc", "entityId": "d2"},
				"attributes": map[string]any{"classification": "secret"},
			},
		},
	}

	batch := call("BatchIsAuthorized", map[string]any{
		"policyStoreId": psID,
		"entities":      entities,
		"requests": []map[string]any{
			{"principal": map[string]any{"entityType": "User", "entityId": "alice"}, "action": map[string]any{"actionType": "Action", "actionId": "view"}, "resource": map[string]any{"entityType": "Doc", "entityId": "d1"}, "context": map[string]any{"contextMap": map[string]any{"mfa": map[string]any{"boolean": true}}}},
			{"principal": map[string]any{"entityType": "User", "entityId": "bob"}, "action": map[string]any{"actionType": "Action", "actionId": "view"}, "resource": map[string]any{"entityType": "Doc", "entityId": "d1"}, "context": map[string]any{"contextMap": map[string]any{"mfa": map[string]any{"boolean": true}}}},
			{"principal": map[string]any{"entityType": "User", "entityId": "alice"}, "action": map[string]any{"actionType": "Action", "actionId": "view"}, "resource": map[string]any{"entityType": "Doc", "entityId": "d2"}, "context": map[string]any{"contextMap": map[string]any{"mfa": map[string]any{"boolean": true}}}},
			{"principal": map[string]any{"entityType": "User", "entityId": "carol"}, "action": map[string]any{"actionType": "Action", "actionId": "edit"}, "resource": map[string]any{"entityType": "Doc", "entityId": "d1"}},
		},
	})
	results := batch["results"].([]any)
	want := []string{"ALLOW", "DENY", "DENY", "ALLOW"}
	for i, w := range want {
		got := results[i].(map[string]any)["decision"].(string)
		if got != w {
			t.Fatalf("case %d: want %s, got %s (%+v)", i, w, got, results[i])
		}
	}
}

func TestAVPCedarGoAdvancedOperators(t *testing.T) {
	out := Evaluate([]PolicyItem{
		{PolicyID: "p1", Statement: `permit(principal, action == Action::"read", resource) when { resource.name like "report-*" && context.ip.isInRange(ip("10.0.0.0/8")) };`},
		{PolicyID: "p2", Statement: `forbid(principal, action, resource) unless { context has "ip" };`},
	}, EvalInput{
		Principal: EntityRef{EntityType: "User", EntityID: "ana"},
		Action:    ActionRef{ActionType: "Action", ActionID: "read"},
		Resource:  EntityRef{EntityType: "File", EntityID: "f1"},
		Context:   map[string]any{"ip": map[string]any{"ipaddr": "10.2.3.4"}},
		Entities: map[string]EntityRecord{
			"File::f1": {Identifier: EntityRef{EntityType: "File", EntityID: "f1"}, Attrs: map[string]any{"name": "report-q4"}},
		},
	})
	if out.Decision != "ALLOW" {
		t.Fatalf("expected ALLOW from cedar-go like+isInRange+has, got %+v", out)
	}
	denied := Evaluate([]PolicyItem{
		{PolicyID: "p1", Statement: `permit(principal, action == Action::"read", resource) when { resource.name like "report-*" && context.ip.isInRange(ip("10.0.0.0/8")) };`},
	}, EvalInput{
		Principal: EntityRef{EntityType: "User", EntityID: "ana"},
		Action:    ActionRef{ActionType: "Action", ActionID: "read"},
		Resource:  EntityRef{EntityType: "File", EntityID: "f1"},
		Context:   map[string]any{"ip": map[string]any{"ipaddr": "192.168.1.5"}},
		Entities: map[string]EntityRecord{
			"File::f1": {Identifier: EntityRef{EntityType: "File", EntityID: "f1"}, Attrs: map[string]any{"name": "report-q4"}},
		},
	})
	if denied.Decision != "DENY" {
		t.Fatalf("expected DENY outside 10.0.0.0/8, got %+v", denied)
	}
}
