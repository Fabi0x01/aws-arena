package networkfirewall

import (
	"context"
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

func TestNetworkFirewallDomainRuleEvaluation(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "nfw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	svc := NewService(d)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}
	call := func(op string, body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		svc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{Service: "network-firewall", Operation: op, Region: "us-east-1", RawBody: raw}, caller)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}

	rg := call("CreateRuleGroup", map[string]any{
		"RuleGroupName": "block-bad",
		"Type":          "STATEFUL",
		"RuleGroup": map[string]any{
			"RulesSource": map[string]any{
				"RulesSourceList": map[string]any{
					"GeneratedRulesType": "DENYLIST",
					"Targets":            []string{".evil.example"},
				},
			},
		},
	})["RuleGroupResponse"].(map[string]any)

	pol := call("CreateFirewallPolicy", map[string]any{
		"FirewallPolicyName": "egress-pol",
		"FirewallPolicy": map[string]any{
			"StatefulRuleGroupReferences": []map[string]any{{"ResourceArn": rg["RuleGroupArn"]}},
		},
	})["FirewallPolicyResponse"].(map[string]any)

	call("CreateFirewall", map[string]any{
		"FirewallName":      "fw-prod",
		"VpcId":             "vpc-1",
		"FirewallPolicyArn": pol["FirewallPolicyArn"],
	})

	if act, _ := svc.EvaluateHost(t.Context(), "s1", "111111111111", "us-east-1", "vpc-1", "c2.evil.example"); act != "DROP" {
		t.Fatalf("expected DROP for c2.evil.example, got %s", act)
	}
	if act, _ := svc.EvaluateHost(t.Context(), "s1", "111111111111", "us-east-1", "vpc-1", "aws.amazon.com"); act != "ALLOW" {
		t.Fatalf("expected ALLOW for aws.amazon.com, got %s", act)
	}
}

type fakeNFWRAM struct {
	shared map[string]bool
	arns   map[string][]string
}

func (f fakeNFWRAM) IsSharedWith(_ context.Context, _, resARN, callerAcct string) bool {
	return f.shared[resARN+"|"+callerAcct]
}
func (f fakeNFWRAM) SharedResourceARNs(_ context.Context, _, callerAcct, _, resType string) []string {
	return f.arns[callerAcct+"|"+resType]
}

func TestNetworkFirewallRAMSharedRuleGroupAndPolicy(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "nfw-ram.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	svc := NewService(d)
	owner := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}
	member := &sts.CallerIdentity{SessionID: "s1", AccountID: "222222222222"}
	call := func(c *sts.CallerIdentity, op string, body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		svc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{Service: "network-firewall", Operation: op, Region: "us-east-1", RawBody: raw}, c)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}

	rg := call(owner, "CreateRuleGroup", map[string]any{"RuleGroupName": "shared-rg", "Type": "STATEFUL", "RuleGroup": map[string]any{}})["RuleGroupResponse"].(map[string]any)
	rgARN := rg["RuleGroupArn"].(string)
	svc.SetRAMShareResolver(fakeNFWRAM{
		shared: map[string]bool{rgARN + "|222222222222": true},
		arns:   map[string][]string{"222222222222|stateful-rulegroup": {rgARN}},
	})
	listed := call(member, "ListRuleGroups", map[string]any{})
	raw, _ := json.Marshal(listed)
	if !strings.Contains(string(raw), "shared-rg") {
		t.Fatalf("expected member to see RAM-shared rule group, got %s", string(raw))
	}
}
