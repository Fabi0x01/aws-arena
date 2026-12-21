package lambda

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	mrand "math/rand"
	"sort"
	"time"
)

func pickWeightedAliasVersion(a *AliasConfig) string {
	if a == nil {
		return "$LATEST"
	}
	if a.RoutingConfig == nil || len(a.RoutingConfig.AdditionalVersionWeights) == 0 {
		return a.FunctionVersion
	}
	r := mrand.Float64()
	keys := make([]string, 0, len(a.RoutingConfig.AdditionalVersionWeights))
	for k := range a.RoutingConfig.AdditionalVersionWeights {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	acc := 0.0
	for _, k := range keys {
		acc += a.RoutingConfig.AdditionalVersionWeights[k]
		if r < acc {
			return k
		}
	}
	return a.FunctionVersion
}

// GenerateXRayTraceHeader generates an AWS X-Ray trace header for Active tracing mode.
func GenerateXRayTraceHeader(now time.Time) (traceID, header string) {
	var rand12 [12]byte
	var rand8 [8]byte
	_, _ = rand.Read(rand12[:])
	_, _ = rand.Read(rand8[:])
	traceID = fmt.Sprintf("1-%08x-%s", now.UTC().Unix(), hex.EncodeToString(rand12[:]))
	parent := hex.EncodeToString(rand8[:])
	return traceID, fmt.Sprintf("Root=%s;Parent=%s;Sampled=1", traceID, parent)
}

// BuildXRaySegmentJSON constructs a valid X-Ray TraceSegment document for a Lambda invocation.
func BuildXRaySegmentJSON(fnName, traceID string, start, end time.Time, hasErr bool) string {
	var segID [8]byte
	_, _ = rand.Read(segID[:])
	doc := map[string]any{
		"name":       fnName,
		"id":         hex.EncodeToString(segID[:]),
		"trace_id":   traceID,
		"start_time": float64(start.UnixNano()) / 1e9,
		"end_time":   float64(end.UnixNano()) / 1e9,
		"origin":     "AWS::Lambda::Function",
		"fault":      hasErr,
	}
	raw, _ := json.Marshal(doc)
	return string(raw)
}

// ActiveSGMembers returns active VPC Lambda container IPs indexed by Security Group ID.
func (p *Pool) ActiveSGMembers(sid, acctID string) map[string][]string {
	_ = acctID
	out := map[string][]string{}
	if p == nil {
		return out
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, e := range p.entries {
		if e.sessionID != sid || e.ip == "" || len(e.securityGroups) == 0 {
			continue
		}
		for _, sg := range e.securityGroups {
			out[sg] = append(out[sg], e.ip)
		}
	}
	return out
}
