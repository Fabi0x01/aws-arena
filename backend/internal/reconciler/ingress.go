package reconciler

import (
	"strconv"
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

// parseIngressHostAndPort parses:
//   - <ip-or-dashed>.ingress.localhost -> (<ip-or-dashed>, 80, true)
//   - <ip-or-dashed>-p<port>.ingress.localhost -> (<ip-or-dashed>, <port>, true)
//   - p<port>.<ip-or-dashed>.ingress.localhost -> (<ip-or-dashed>, <port>, true)
func parseIngressHostAndPort(host string) (ipKey string, port int, ok bool) {
	clean := host
	if idx := strings.IndexByte(clean, ':'); idx >= 0 {
		clean = clean[:idx]
	}
	sub := strings.TrimSuffix(strings.ToLower(clean), ".ingress.localhost")
	if sub == strings.ToLower(clean) || sub == "" {
		return "", 0, false
	}
	// Prefix form: p<port>.<ip-or-dashed>
	if strings.HasPrefix(sub, "p") {
		if dot := strings.IndexByte(sub, '.'); dot > 1 {
			pStr := sub[1:dot]
			if p, err := strconv.Atoi(pStr); err == nil && p >= 1 && p <= 65535 {
				rest := sub[dot+1:]
				if rest != "" {
					return rest, p, true
				}
			} else {
				return "", 0, false
			}
		}
	}
	// Suffix form: <ip-or-dashed>-p<port>
	if idx := strings.LastIndex(sub, "-p"); idx > 0 {
		pStr := sub[idx+2:]
		if pStr != "" {
			p, err := strconv.Atoi(pStr)
			if err != nil || p < 1 || p > 65535 {
				return "", 0, false
			}
			return sub[:idx], p, true
		}
	}
	return sub, 80, true
}

// ResolveIngressTarget resolves <public-ip-or-dashed>[-p<port>].ingress.localhost:8080 strictly to the
// VPC router + instance private IP so host-originated requests traverse the VPC IGW/NACL/SG path.
func (r *Reconciler) ResolveIngressTarget(host string) (vpcRouterName, targetIP string, targetPort int, ok bool) {
	sub, port, parsed := parseIngressHostAndPort(host)
	if !parsed {
		return "", "", 0, false
	}
	r.mu.RLock()
	suffix := "|" + sub
	for k, entry := range r.ingressTargets {
		if strings.HasSuffix(k, suffix) {
			r.mu.RUnlock()
			return entry.routerName, entry.targetIP, port, true
		}
	}
	r.mu.RUnlock()
	return "", "", 0, false
}

// ResolveIngressTargetForSession resolves an ingress host strictly within sessionID.
func (r *Reconciler) ResolveIngressTargetForSession(sessionID, host string) (vpcRouterName, targetIP string, targetPort int, ok bool) {
	sub, port, parsed := parseIngressHostAndPort(host)
	if !parsed {
		return "", "", 0, false
	}
	r.mu.RLock()
	entry, found := r.ingressTargets[sessionID+"|"+sub]
	r.mu.RUnlock()
	if !found {
		return "", "", 0, false
	}
	return entry.routerName, entry.targetIP, port, true
}
