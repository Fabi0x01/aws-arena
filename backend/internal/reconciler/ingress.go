package reconciler

import (
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func (r *Reconciler) updateIngressMap(_ []ec2cp.VPC, insts []ec2cp.Instance) {
	r.mu.Lock()
	defer r.mu.Unlock()
	next := make(map[string]ingressEntry)
	for _, i := range insts {
		if i.State == "running" && i.PublicIP != "" {
			router := r.routerByVPC[i.VpcID]
			next[i.PublicIP] = ingressEntry{routerName: router, targetIP: i.PrivateIP, targetPort: 80}
			// Also allow dashed form (e.g. 203-0-113-10.ingress.localhost).
			dashed := strings.ReplaceAll(i.PublicIP, ".", "-")
			next[dashed] = ingressEntry{routerName: router, targetIP: i.PrivateIP, targetPort: 80}
		}
	}
	r.ingressTargets = next
}

// ResolveIngressTarget resolves <public-ip-or-dashed>.ingress.localhost:8080 strictly to the
// VPC router + instance private IP so host-originated requests traverse the VPC IGW/NACL/SG path.
func (r *Reconciler) ResolveIngressTarget(host string) (vpcRouterName, targetIP string, targetPort int, ok bool) {
	clean := host
	if idx := strings.IndexByte(clean, ':'); idx >= 0 {
		clean = clean[:idx]
	}
	sub := strings.TrimSuffix(clean, ".ingress.localhost")
	if sub == clean || sub == "" {
		return "", "", 0, false
	}
	r.mu.RLock()
	entry, found := r.ingressTargets[sub]
	r.mu.RUnlock()
	if !found {
		return "", "", 0, false
	}
	return entry.routerName, entry.targetIP, entry.targetPort, true
}
