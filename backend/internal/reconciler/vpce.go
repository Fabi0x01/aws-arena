package reconciler

import (
	"fmt"
	"net/netip"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

// buildVPCEScript configures Gateway and Interface VPC Endpoints on vpc-router.
// Isolated private subnets with no IGW, NAT, or VPCE receive NO route to GatewayInternalAddr.
func (r *Reconciler) buildVPCEScript(vpc ec2cp.VPC, rtbs []ec2cp.RouteTable, vpces []ec2cp.VpcEndpoint) string {
	var b strings.Builder
	var dnsLines []string
	dnsChanged := false

	for _, vpce := range vpces {
		if vpce.VpcID != vpc.ID {
			continue
		}
		if ec2cp.ValidateVPCEServiceName(vpce.ServiceName) != nil || ec2cp.ValidateSafeID(vpce.ID) != nil {
			continue
		}
		// Extract service suffix from com.amazonaws.<region>.<svc> (supporting dotted names like ecr.api).
		prefix := "com.amazonaws." + vpc.Region + "."
		svcName := strings.TrimPrefix(vpce.ServiceName, prefix)
		if svcName == vpce.ServiceName {
			parts := strings.Split(vpce.ServiceName, ".")
			svcName = parts[len(parts)-1]
		}
		fqdn := fmt.Sprintf("%s.%s.amazonaws.com", svcName, vpc.Region)

		if vpce.Type == "Gateway" {
			// Verify at least one route table in this VPC references the endpoint.
			attached := false
			for _, rtb := range rtbs {
				if rtb.VpcID != vpc.ID {
					continue
				}
				for _, rt := range rtb.Routes {
					if rt.VpcEndpointID == vpce.ID {
						attached = true
						break
					}
				}
			}
			if !attached {
				continue
			}
			dnsChanged = true
			fmt.Fprintf(&b, "# Gateway VPCE %s (%s)\n", vpce.ID, vpce.ServiceName)
			fmt.Fprintf(&b, "cat > /etc/dnsmasq.d/vpce-%s.conf <<'EOF'\naddress=/%s/169.254.169.253\nEOF\n", vpce.ID, fqdn)
			fmt.Fprintf(&b, "echo 'proxy_set_header X-Arena-Source-Vpce: %s -> %s' > /var/run/arena/vpce-%s.cfg\n", vpce.ID, r.cfg.GatewayInternalAddr, vpce.ID)
		} else if vpce.Type == "Interface" && vpce.ENIIP != "" {
			if addr, err := netip.ParseAddr(vpce.ENIIP); err != nil || !addr.Is4() {
				continue
			}
			fmt.Fprintf(&b, "# Interface VPCE %s (%s -> %s)\n", vpce.ID, fqdn, vpce.ENIIP)
			if vpce.PrivateDNSEnabled {
				dnsLines = append(dnsLines, fmt.Sprintf("address=/%s/%s", fqdn, vpce.ENIIP))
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
	return b.String()
}
