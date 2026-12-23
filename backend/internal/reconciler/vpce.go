package reconciler

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

var (
	safeGWHostRe = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
	safeRegionRe = regexp.MustCompile(`^[a-z0-9-]+$`)
)

type vpceRouteJSON struct {
	BindIP   string `json:"bind_ip"`
	Port     int    `json:"port"`
	VPCEID   string `json:"vpce_id"`
	Upstream string `json:"upstream"`
}

type vpceRoutesFileJSON struct {
	Routes []vpceRouteJSON `json:"routes"`
}

func validGatewayInternalAddr(addr string) bool {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil || !safeGWHostRe.MatchString(host) {
		return false
	}
	p, err := strconv.Atoi(portStr)
	return err == nil && p >= 1 && p <= 65535
}

func gatewayURLAndHost(raw string) (gwURL, gwHost, gwAddr string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "http://aws-arena-core:4568", "aws-arena-core", "aws-arena-core:4568", true
	}
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", "", "", false
		}
		host := u.Hostname()
		if host == "" || !safeGWHostRe.MatchString(host) {
			return "", "", "", false
		}
		if ps := u.Port(); ps != "" {
			p, perr := strconv.Atoi(ps)
			if perr != nil || p < 1 || p > 65535 {
				return "", "", "", false
			}
		}
		return strings.TrimRight(raw, "/"), host, u.Host, true
	}
	if !validGatewayInternalAddr(raw) {
		return "", "", "", false
	}
	host, _, _ := net.SplitHostPort(raw)
	return "http://" + raw, host, raw, true
}

func ruleCoversTCPPort(rule ec2cp.SGRule, port int) bool {
	proto := strings.ToLower(rule.Protocol)
	if proto == "-1" || proto == "all" {
		return true
	}
	if proto != "tcp" && proto != "6" {
		return false
	}
	if rule.FromPort < 0 || rule.ToPort < 0 || (rule.FromPort == 0 && rule.ToPort == 0) {
		return true
	}
	return rule.FromPort <= port && port <= rule.ToPort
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

// buildVPCEScript configures Gateway and Interface VPC Endpoints on vpc-router
// via vpc-agent (/var/run/arena/vpce-routes.json), dnsmasq, and inet arena_vpce_sg.
// Isolated private subnets with no IGW, NAT, or VPCE receive NO route or proxy listener.
func (r *Reconciler) buildVPCEScript(
	vpc ec2cp.VPC,
	vpcSubs []ec2cp.Subnet,
	rtbs []ec2cp.RouteTable,
	vpces []ec2cp.VpcEndpoint,
	sgs []ec2cp.SecurityGroup,
	memberIPs map[string][]string,
) (string, bool) {
	var b strings.Builder
	var dnsLines []string
	var gwFiles []struct {
		id    string
		lines []string
	}
	loIPs := map[string]bool{}
	routesByKey := map[string]vpceRouteJSON{}
	routeIsInterface := map[string]bool{}
	vpceIDsByKey := map[string][]string{}
	gwURL, _, _, upstreamOK := gatewayURLAndHost(r.cfg.GatewayInternalAddr)
	validRegion := vpc.Region != "" && safeRegionRe.MatchString(vpc.Region)

	sgByID := make(map[string]ec2cp.SecurityGroup, len(sgs))
	for _, sg := range sgs {
		sgByID[sg.ID] = sg
	}

	associatedSubnets := map[string]bool{}
	for _, rtb := range rtbs {
		if rtb.VpcID != vpc.ID || rtb.IsMain {
			continue
		}
		for _, sid := range rtb.SubnetIDs {
			associatedSubnets[sid] = true
		}
	}

	addRoute := func(bindIP string, port int, vpceID string, isInterface bool) {
		if !upstreamOK || bindIP == "" {
			return
		}
		// Always route Interface & Gateway VPCEs to internalGW (:4568, TrustInternalVPCE: true)
		// so X-Arena-Source-Vpce and X-Arena-Real-Source-IP are authenticated & preserved.
		upstream := gwURL
		key := fmt.Sprintf("%s:%d", bindIP, port)
		if !slices.Contains(vpceIDsByKey[key], vpceID) {
			vpceIDsByKey[key] = append(vpceIDsByKey[key], vpceID)
		}
		if _, exists := routesByKey[key]; !exists || (isInterface && !routeIsInterface[key]) {
			routesByKey[key] = vpceRouteJSON{
				BindIP:   bindIP,
				Port:     port,
				VPCEID:   vpceID,
				Upstream: upstream,
			}
			routeIsInterface[key] = isInterface
		}
	}

	type vpceSGMeta struct {
		eniIP string
		sgs   []ec2cp.SecurityGroup
	}
	vpceSGByID := map[string]vpceSGMeta{}

	for _, vpce := range vpces {
		if vpce.VpcID != vpc.ID {
			continue
		}
		if ec2cp.ValidateVPCEServiceName(vpce.ServiceName) != nil || ec2cp.ValidateSafeID(vpce.ID) != nil {
			continue
		}
		var fqdns []string
		if validRegion {
			fqdns = VPCEServicePrivateDNS(vpce.ServiceName, vpc.Region)
		}

		if vpce.Type == "Gateway" {
			// Verify at least one route table in this VPC references the endpoint.
			attached := false
			var subIPs []string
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
						if addr, err := netip.ParseAddr(sub.RouterIP); err == nil && addr.Is4() {
							subIPs = append(subIPs, addr.String())
						}
					}
				}
			}
			if !attached {
				continue
			}
			loIPs["169.254.169.253"] = true
			addRoute("169.254.169.253", 4568, vpce.ID, false)
			sort.Strings(subIPs)
			for _, ip := range subIPs {
				addRoute(ip, 4568, vpce.ID, false)
			}
			if len(fqdns) > 0 {
				var gwDNS []string
				for _, d := range fqdns {
					gwDNS = append(gwDNS, fmt.Sprintf("address=/%s/169.254.169.253", d))
				}
				gwFiles = append(gwFiles, struct {
					id    string
					lines []string
				}{id: vpce.ID, lines: gwDNS})
			}
		} else if vpce.Type == "Interface" && vpce.ENIIP != "" {
			addr, err := netip.ParseAddr(vpce.ENIIP)
			if err != nil || !addr.Is4() {
				continue
			}
			eniIP := addr.String()
			loIPs[eniIP] = true
			addRoute(eniIP, 4568, vpce.ID, true)
			addRoute(eniIP, 443, vpce.ID, true)
			var subIPs []string
			if len(vpce.SubnetIDs) == 0 {
				for _, sub := range vpcSubs {
					if saddr, serr := netip.ParseAddr(sub.RouterIP); serr == nil && saddr.Is4() {
						subIPs = append(subIPs, saddr.String())
					}
				}
			} else {
				for _, sub := range vpcSubs {
					if slices.Contains(vpce.SubnetIDs, sub.ID) {
						if saddr, serr := netip.ParseAddr(sub.RouterIP); serr == nil && saddr.Is4() {
							subIPs = append(subIPs, saddr.String())
						}
					}
				}
			}
			sort.Strings(subIPs)
			for _, ip := range subIPs {
				addRoute(ip, 4568, vpce.ID, true)
			}
			if vpce.PrivateDNSEnabled && len(fqdns) > 0 {
				for _, d := range fqdns {
					dnsLines = append(dnsLines, fmt.Sprintf("address=/%s/%s", d, eniIP))
				}
			}
			if len(vpce.SecurityGroupIDs) > 0 {
				var attached []ec2cp.SecurityGroup
				for _, sgID := range vpce.SecurityGroupIDs {
					if sg, ok := sgByID[sgID]; ok {
						attached = append(attached, sg)
					}
				}
				vpceSGByID[vpce.ID] = vpceSGMeta{eniIP: eniIP, sgs: attached}
			}
		}
	}

	b.WriteString("mkdir -p /etc/dnsmasq.d /var/run/arena\n")
	// Snapshot existing VPCE DNS config so we restart dnsmasq only when changed (or stale files removed).
	b.WriteString("VPCE_DNS_BEFORE=$(cat /etc/dnsmasq.d/vpce-*.conf /etc/dnsmasq.d/arena-vpce.conf 2>/dev/null || true)\n")
	b.WriteString("rm -f /etc/dnsmasq.d/vpce-*.conf\n")
	for _, gf := range gwFiles {
		fmt.Fprintf(&b, "cat > /etc/dnsmasq.d/vpce-%s.conf <<'ARENA_VPCE_DNS_EOF'\n%s\nARENA_VPCE_DNS_EOF\n", gf.id, strings.Join(gf.lines, "\n"))
	}
	if len(dnsLines) > 0 {
		fmt.Fprintf(&b, "cat > /etc/dnsmasq.d/arena-vpce.conf <<'ARENA_VPCE_DNS_EOF'\n%s\nARENA_VPCE_DNS_EOF\n", strings.Join(dnsLines, "\n"))
	} else {
		b.WriteString(": > /etc/dnsmasq.d/arena-vpce.conf\n")
	}
	b.WriteString("VPCE_DNS_AFTER=$(cat /etc/dnsmasq.d/vpce-*.conf /etc/dnsmasq.d/arena-vpce.conf 2>/dev/null || true)\n")
	b.WriteString(`if [ "$VPCE_DNS_BEFORE" != "$VPCE_DNS_AFTER" ]; then
  pkill -x dnsmasq 2>/dev/null || true
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    pgrep -x dnsmasq >/dev/null 2>&1 || break
    sleep 0.05
  done
  setsid dnsmasq --conf-dir=/etc/dnsmasq.d --no-daemon --log-facility=/var/log/dnsmasq.log </dev/null >>/var/log/dnsmasq.log 2>&1 &
fi
`)

	// Assign active VPCE virtual IPs on loopback idempotently.
	sortedLoIPs := make([]string, 0, len(loIPs))
	for ip := range loIPs {
		sortedLoIPs = append(sortedLoIPs, ip)
	}
	sort.Strings(sortedLoIPs)
	for _, ip := range sortedLoIPs {
		fmt.Fprintf(&b, "ip addr replace %s/32 dev lo 2>/dev/null || true\n", ip)
	}

	keys := make([]string, 0, len(routesByKey))
	for k := range routesByKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	routeList := make([]vpceRouteJSON, 0, len(keys))
	for _, k := range keys {
		routeList = append(routeList, routesByKey[k])
	}

	// Build SG target list covering BOTH each Interface VPCE's ENI IP AND any sub.RouterIP:4568
	// listener routed to that Interface VPCE (scoped to tcp dport <port> on RouterIP so DNS/other ports keep working).
	type sgTarget struct {
		bindIP     string
		port       int
		isENI      bool
		failClosed bool
		sgs        []ec2cp.SecurityGroup
	}
	sgSignature := func(list []ec2cp.SecurityGroup) string {
		ids := make([]string, 0, len(list))
		for _, sg := range list {
			ids = append(ids, sg.ID)
		}
		sort.Strings(ids)
		return strings.Join(ids, ",")
	}
	var sgTargets []sgTarget
	for _, rt := range routeList {
		key := fmt.Sprintf("%s:%d", rt.BindIP, rt.Port)
		if meta, ok := vpceSGByID[rt.VPCEID]; ok && rt.BindIP == meta.eniIP {
			sgTargets = append(sgTargets, sgTarget{
				bindIP: rt.BindIP,
				port:   rt.Port,
				isENI:  true,
				sgs:    meta.sgs,
			})
			continue
		}
		var sgMetas []vpceSGMeta
		sigs := map[string]bool{}
		for _, id := range vpceIDsByKey[key] {
			if meta, ok := vpceSGByID[id]; ok {
				sgMetas = append(sgMetas, meta)
				sigs[sgSignature(meta.sgs)] = true
			}
		}
		if len(sgMetas) == 0 {
			continue
		}
		if len(sigs) > 1 {
			log.Printf("reconciler/vpce: multiple Interface VPCEs with distinct security groups share %s in %s; failing closed on shared listener", key, vpc.ID)
			sgTargets = append(sgTargets, sgTarget{
				bindIP:     rt.BindIP,
				port:       rt.Port,
				isENI:      false,
				failClosed: true,
			})
			continue
		}
		sgTargets = append(sgTargets, sgTarget{
			bindIP: rt.BindIP,
			port:   rt.Port,
			isENI:  false,
			sgs:    sgMetas[0].sgs,
		})
	}

	// Enforce Interface VPCE SecurityGroupIDs ingress rules on ENI IP and mapped sub.RouterIP:4568.
	if len(sgTargets) == 0 {
		b.WriteString("nft delete table inet arena_vpce_sg 2>/dev/null || true\n")
	} else {
		b.WriteString("nft add table inet arena_vpce_sg 2>/dev/null || true\n")
		b.WriteString("nft flush table inet arena_vpce_sg\n")
		declared := map[string]bool{}
		for _, tgt := range sgTargets {
			if tgt.failClosed {
				continue
			}
			for _, sg := range tgt.sgs {
				for _, rule := range sg.Ingress {
					if rule.SourceSecurityGroupID == "" || declared[rule.SourceSecurityGroupID] || ec2cp.ValidateSafeID(rule.SourceSecurityGroupID) != nil {
						continue
					}
					declared[rule.SourceSecurityGroupID] = true
					setName := strings.ReplaceAll(rule.SourceSecurityGroupID, "-", "_")
					fmt.Fprintf(&b, "nft add set inet arena_vpce_sg %s '{ type ipv4_addr; }'\n", setName)
					var validIPs []string
					for _, ip := range memberIPs[rule.SourceSecurityGroupID] {
						if addr, err := netip.ParseAddr(ip); err == nil && addr.Is4() {
							validIPs = append(validIPs, addr.String())
						}
					}
					if len(validIPs) > 0 {
						fmt.Fprintf(&b, "nft add element inet arena_vpce_sg %s '{ %s }'\n", setName, strings.Join(validIPs, ", "))
					}
				}
			}
		}
		b.WriteString("nft add chain inet arena_vpce_sg input '{ type filter hook input priority -5; policy accept; }'\n")
		b.WriteString("nft add rule inet arena_vpce_sg input iif lo accept\n")
		b.WriteString("nft add rule inet arena_vpce_sg input ct state established,related accept\n")
		for _, tgt := range sgTargets {
			if tgt.failClosed {
				fmt.Fprintf(&b, "nft add rule inet arena_vpce_sg input ip daddr %s tcp dport %d drop\n", tgt.bindIP, tgt.port)
				continue
			}
			for _, sg := range tgt.sgs {
				for _, rule := range sg.Ingress {
					if ec2cp.ValidateProtocol(rule.Protocol) != nil || ec2cp.ValidatePort(rule.FromPort) != nil || ec2cp.ValidatePort(rule.ToPort) != nil {
						continue
					}
					srcMatch := ""
					if rule.SourceSecurityGroupID != "" {
						if ec2cp.ValidateSafeID(rule.SourceSecurityGroupID) != nil {
							continue
						}
						srcMatch = fmt.Sprintf("ip saddr @%s ", strings.ReplaceAll(rule.SourceSecurityGroupID, "-", "_"))
					} else if rule.CidrIP != "" {
						if ec2cp.ValidateCIDR(rule.CidrIP) != nil {
							continue
						}
						srcMatch = fmt.Sprintf("ip saddr %s ", rule.CidrIP)
					}
					if !tgt.isENI {
						if !ruleCoversTCPPort(rule, tgt.port) && !ruleCoversTCPPort(rule, 443) {
							continue
						}
						fmt.Fprintf(&b, "nft add rule inet arena_vpce_sg input ip daddr %s tcp dport %d %saccept\n", tgt.bindIP, tgt.port, srcMatch)
						continue
					}
					proto := ""
					switch strings.ToLower(rule.Protocol) {
					case "tcp", "6":
						if pr, ok := formatPortRange(rule.FromPort, rule.ToPort); ok {
							proto = fmt.Sprintf("tcp dport %s ", pr)
						} else {
							proto = "ip protocol tcp "
						}
					case "udp", "17":
						if pr, ok := formatPortRange(rule.FromPort, rule.ToPort); ok {
							proto = fmt.Sprintf("udp dport %s ", pr)
						} else {
							proto = "ip protocol udp "
						}
					case "icmp", "1":
						proto = "ip protocol icmp "
					}
					fmt.Fprintf(&b, "nft add rule inet arena_vpce_sg input ip daddr %s %s%saccept\n", tgt.bindIP, srcMatch, proto)
				}
			}
			if tgt.isENI {
				fmt.Fprintf(&b, "nft add rule inet arena_vpce_sg input ip daddr %s drop\n", tgt.bindIP)
			} else {
				fmt.Fprintf(&b, "nft add rule inet arena_vpce_sg input ip daddr %s tcp dport %d drop\n", tgt.bindIP, tgt.port)
			}
		}
	}

	// Atomically write vpc-agent dynamic routes file and trigger SIGHUP reload.
	payload, _ := json.Marshal(vpceRoutesFileJSON{Routes: routeList})
	fmt.Fprintf(&b, "cat > /var/run/arena/vpce-routes.json.tmp <<'ARENA_VPCE_ROUTES_EOF'\n%s\nARENA_VPCE_ROUTES_EOF\n", string(payload))
	b.WriteString("mv /var/run/arena/vpce-routes.json.tmp /var/run/arena/vpce-routes.json\n")
	b.WriteString("kill -HUP $(cat /var/run/arena/vpc-agent.pid 2>/dev/null) 2>/dev/null || true\n")

	return b.String(), len(routeList) > 0
}
