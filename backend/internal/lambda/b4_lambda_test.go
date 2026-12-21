package lambda

import (
	"strings"
	"testing"
	"time"
)

func TestB4WeightedAliasXRayAndSGMembers(t *testing.T) {
	a := &AliasConfig{
		FunctionVersion: "1",
		RoutingConfig:   &AliasRoutingConfig{AdditionalVersionWeights: map[string]float64{"2": 1.0}},
	}
	if got := pickWeightedAliasVersion(a); got != "2" {
		t.Fatalf("expected weight 1.0 to route to version 2, got %s", got)
	}
	a0 := &AliasConfig{
		FunctionVersion: "1",
		RoutingConfig:   &AliasRoutingConfig{AdditionalVersionWeights: map[string]float64{"2": 0.0}},
	}
	if got := pickWeightedAliasVersion(a0); got != "1" {
		t.Fatalf("expected weight 0.0 to route to version 1, got %s", got)
	}

	now := time.Now().UTC()
	tid, hdr := GenerateXRayTraceHeader(now)
	if !strings.HasPrefix(tid, "1-") || !strings.Contains(hdr, "Sampled=1") {
		t.Fatalf("unexpected X-Ray trace header: tid=%s hdr=%s", tid, hdr)
	}
	seg := BuildXRaySegmentJSON("my-fn", tid, now, now.Add(15*time.Millisecond), false)
	if !strings.Contains(seg, `"AWS::Lambda::Function"`) || !strings.Contains(seg, tid) {
		t.Fatalf("unexpected X-Ray segment: %s", seg)
	}

	pool := NewPool(nil, nil, nil, nil, "")
	pool.entries["k1"] = &warmEntry{sessionID: "s1", ip: "10.0.1.25", securityGroups: []string{"sg-lam"}}
	if got := pool.ActiveSGMembers("s1", "111111111111"); len(got["sg-lam"]) != 1 || got["sg-lam"][0] != "10.0.1.25" {
		t.Fatalf("unexpected pool SG members: %v", got)
	}
}
