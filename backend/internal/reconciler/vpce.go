package reconciler

import (
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

var safeGWHostRe = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

func validGatewayInternalAddr(addr string) bool {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil || !safeGWHostRe.MatchString(host) {
		return false
	}
	p, err := strconv.Atoi(portStr)
	return err == nil && p >= 1 && p <= 65535
}

// VPCEServicePrivateDNS maps an AWS VPC Endpoint service name (e.g.
// com.amazonaws.us-east-1.ecr.dkr) to the PrivateLink DNS domain(s) it serves.
func VPCEServicePrivateDNS(serviceName, region string) []string {
	prefix := "com.amazonaws." + region + "."
	svcName := strings.TrimPrefix(serviceName, prefix)
	if svcName == serviceName {
		parts := strings.Split(serviceName, ".")
		svcName = parts[len(parts)-1]
	}
	switch svcName {
	case "ecr.api":
		return []string{fmt.Sprintf("api.ecr.%s.amazonaws.com", region)}
	case "ecr.dkr":
		return []string{fmt.Sprintf("dkr.ecr.%s.amazonaws.com", region)}
	default:
		return []string{fmt.Sprintf("%s.%s.amazonaws.com", svcName, region)}
	}
}

// buildVPCEScript configures Gateway and Interface VPC Endpoints on vpc-router.
// Isolated private subnets with no IGW, NAT, or VPCE receive NO route or socat listener to GatewayInternalAddr.
func (r *Reconciler) buildVPCEScript(vpc ec2cp.VPC, vpcSubs []ec2cp.Subnet, rtbs []ec2cp.RouteTable, vpces []ec2cp.VpcEndpoint) (string, bool) {
	var b strings.Builder
	var dnsLines []string
	dnsChanged := false
	bindIPSet := map[string]bool{}

	associatedSubnets := map[string]bool{}
	for _, rtb := range rtbs {
		if rtb.VpcID != vpc.ID || rtb.IsMain {
			continue
		}
		for _, sid := range rtb.SubnetIDs {
			associatedSubnets[sid] = true
		}
	}

	addBindForSubnet := func(sub ec2cp.Subnet) {
		if addr, err := netip.ParseAddr(sub.RouterIP); err == nil && addr.Is4() {
			bindIPSet[addr.String()] = true
		}
	}

	for _, vpce := range vpces {
		if vpce.VpcID != vpc.ID {
			continue
		}
		if ec2cp.ValidateVPCEServiceName(vpce.ServiceName) != nil || ec2cp.ValidateSafeID(vpce.ID) != nil {
			continue
		}
		fqdns := VPCEServicePrivateDNS(vpce.ServiceName, vpc.Region)
		fqdn := fqdns[0]

		if vpce.Type == "Gateway" {
			// Verify at least one route table in this VPC references the endpoint.
			attached := false
			for _, rtb := range rtbs {
				if rtb.VpcID != vpc.ID {
					continue
				}
				refsVPCE := false
				for _, rt := range rtb.Routes {
					if rt.VpcEndpointID == vpce.ID {
						refsVPCE = true
						break
					}
				}
				if !refsVPCE {
					continue
				}
				attached = true
				for _, sub := range vpcSubs {
					if slices.Contains(rtb.SubnetIDs, sub.ID) || (rtb.IsMain && !associatedSubnets[sub.ID]) {
						addBindForSubnet(sub)
					}
				}
			}
			if !attached {
				continue
			}
			dnsChanged = true
			fmt.Fprintf(&b, "# Gateway VPCE %s (%s)\n", vpce.ID, vpce.ServiceName)
			var gwDNS []string
			for _, d := range fqdns {
				gwDNS = append(gwDNS, fmt.Sprintf("address=/%s/169.254.169.253", d))
			}
			fmt.Fprintf(&b, "cat > /etc/dnsmasq.d/vpce-%s.conf <<'EOF'\n%s\nEOF\n", vpce.ID, strings.Join(gwDNS, "\n"))
			fmt.Fprintf(&b, "echo 'proxy_set_header X-Arena-Source-Vpce: %s -> %s' > /var/run/arena/vpce-%s.cfg\n", vpce.ID, r.cfg.GatewayInternalAddr, vpce.ID)
		} else if vpce.Type == "Interface" && vpce.ENIIP != "" {
			if addr, err := netip.ParseAddr(vpce.ENIIP); err != nil || !addr.Is4() {
				continue
			}
			if len(vpce.SubnetIDs) == 0 {
				for _, sub := range vpcSubs {
					addBindForSubnet(sub)
				}
			} else {
				for _, sub := range vpcSubs {
					if slices.Contains(vpce.SubnetIDs, sub.ID) {
						addBindForSubnet(sub)
					}
				}
			}
			fmt.Fprintf(&b, "# Interface VPCE %s (%s -> %s)\n", vpce.ID, fqdn, vpce.ENIIP)
			if vpce.PrivateDNSEnabled {
				for _, d := range fqdns {
					dnsLines = append(dnsLines, fmt.Sprintf("address=/%s/%s", d, vpce.ENIIP))
				}
				dnsChanged = true
			}
			fmt.Fprintf(&b, "echo 'proxy_set_header X-Arena-Source-Vpce: %s -> %s' > /var/run/arena/vpce-%s.cfg\n", vpce.ID, r.cfg.GatewayInternalAddr, vpce.ID)
		}
	}

	if len(dnsLines) > 0 {
		fmt.Fprintf(&b, "cat > /etc/dnsmasq.d/arena-vpce.conf <<'EOF'\n%s\nEOF\n", strings.Join(dnsLines, "\n"))
	}
	if dnsChanged {
		b.WriteString("pkill -HUP dnsmasq 2>/dev/null || true\n")
	}

	hasActiveVPCE := len(bindIPSet) > 0 && validGatewayInternalAddr(r.cfg.GatewayInternalAddr)
	if hasActiveVPCE {
		ips := make([]string, 0, len(bindIPSet))
		for ip := range bindIPSet {
			ips = append(ips, ip)
		}
		sort.Strings(ips)
		for _, ip := range ips {
			fmt.Fprintf(&b, "ss -tln | grep -q \"%s:4568\" || setsid socat TCP-LISTEN:4568,bind=%s,fork,reuseaddr TCP:%s </dev/null >/var/log/vpce-socat.log 2>&1 &\n", ip, ip, r.cfg.GatewayInternalAddr)
		}
	} else {
		b.WriteString("pkill -x socat 2>/dev/null || true\n")
	}
	return b.String(), hasActiveVPCE
}
