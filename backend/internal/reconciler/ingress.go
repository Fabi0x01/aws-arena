package reconciler

import (
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func (r *Reconciler) updateIngressMap(sessionID string, _ []ec2cp.VPC, insts []ec2cp.Instance) {
	prefix := sessionID + "|"
	r.mu.Lock()
	defer r.mu.Unlock()
	for k := range r.ingressTargets {
		if strings.HasPrefix(k, prefix) {
			delete(r.ingressTargets, k)
		}
	}
	for _, i := range insts {
		if i.State == "running" && i.PublicIP != "" {
			router := r.routerByVPC[prefix+i.VpcID]
			entry := ingressEntry{routerName: router, targetIP: i.PrivateIP, targetPort: 80}
			r.ingressTargets[prefix+i.PublicIP] = entry
			// Also allow dashed form (e.g. 203-0-113-10.ingress.localhost).
			dashed := strings.ReplaceAll(i.PublicIP, ".", "-")
			r.ingressTargets[prefix+dashed] = entry
		}
	}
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
	suffix := "|" + sub
	for k, entry := range r.ingressTargets {
		if strings.HasSuffix(k, suffix) {
			r.mu.RUnlock()
			return entry.routerName, entry.targetIP, entry.targetPort, true
		}
	}
	r.mu.RUnlock()
	return "", "", 0, false
}

// ResolveIngressTargetForSession resolves an ingress host strictly within sessionID.
func (r *Reconciler) ResolveIngressTargetForSession(sessionID, host string) (vpcRouterName, targetIP string, targetPort int, ok bool) {
	clean := host
	if idx := strings.IndexByte(clean, ':'); idx >= 0 {
		clean = clean[:idx]
	}
	sub := strings.TrimSuffix(clean, ".ingress.localhost")
	if sub == clean || sub == "" {
		return "", "", 0, false
	}
	r.mu.RLock()
	entry, found := r.ingressTargets[sessionID+"|"+sub]
	r.mu.RUnlock()
	if !found {
		return "", "", 0, false
	}
	return entry.routerName, entry.targetIP, entry.targetPort, true
}
