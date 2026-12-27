package reconciler

import (
	"context"
	"fmt"
	"log"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/observability"
)

func (r *Reconciler) reconcileVPCs(
	ctx context.Context,
	sessionID string,
	vpcs []ec2cp.VPC,
	subnets []ec2cp.Subnet,
	igws []ec2cp.InternetGateway,
	nats []ec2cp.NatGateway,
	rtbs []ec2cp.RouteTable,
	acls []ec2cp.NetworkAcl,
	vpces []ec2cp.VpcEndpoint,
	pcxs []ec2cp.VpcPeering,
	sgs []ec2cp.SecurityGroup,
	insts []ec2cp.Instance,
	tgwAtts []ec2cp.TransitGatewayVpcAttachment,
) error {
	labels := map[string]string{"aws-arena.session": sessionID, "aws-arena.role": "vpc"}

	r.mu.RLock()
	airGapped := r.cfg.AirGapped
	extraFn := r.extraSGMembers
	r53Fn := r.route53Resolver
	flowLogFn := r.onFlowLog
	r.mu.RUnlock()

	gwURL, gwHost, _, _ := gatewayURLAndHost(r.cfg.GatewayInternalAddr)
	if gwURL == "" {
		gwURL = "http://aws-arena-core:4568"
		gwHost = "aws-arena-core"
	}
	tunnelTok := r.TunnelToken(sessionID)
	imdsURL := fmt.Sprintf("http://%s:4569", gwHost)

	sgMembers := map[string][]string{}
	for _, inst := range insts {
		if inst.State == "terminated" || inst.PrivateIP == "" {
			continue
		}
		for _, sgID := range inst.SecurityGroupIDs {
			sgMembers[sgID] = append(sgMembers[sgID], inst.PrivateIP)
		}
	}
	if extraFn != nil {
		for sgID, ips := range extraFn(ctx, sessionID, "") {
			sgMembers[sgID] = append(sgMembers[sgID], ips...)
		}
	}

	var efsMTs []efsMountTargetRecord
	var flowLogs []ec2cp.FlowLog
	if r.store != nil {
		efsMTs, _ = ec2cp.ListTyped[efsMountTargetRecord](ctx, r.store, sessionID, "efs_mount_target")
		flowLogs, _ = ec2cp.ListTyped[ec2cp.FlowLog](ctx, r.store, sessionID, "flowlog")
	}

	egressNet := ""
	for _, v := range vpcs {
		var vpcSubs []ec2cp.Subnet
		for _, s := range subnets {
			if s.VpcID == v.ID {
				netName := fmt.Sprintf("aws-arena-%s-%s", sessionID, s.ID)
				_, err := r.docker.EnsureNetwork(ctx, netName, s.CidrBlock, true, labels)
				if err != nil {
					return err
				}
				vpcSubs = append(vpcSubs, s)
			}
		}
		// Never attach vpc-router to Docker's default bridge network: wait until a subnet exists.
		if len(vpcSubs) == 0 {
			continue
		}

		routerName := fmt.Sprintf("aws-arena-router-%s-%s", sessionID, v.ID)

		firstNet := fmt.Sprintf("aws-arena-%s-%s", sessionID, vpcSubs[0].ID)
		if _, err := r.docker.RunContainer(ctx, dockerctl.ContainerSpec{
			Name:    routerName,
			Image:   r.cfg.RouterImage,
			Network: firstNet,
			IP:      vpcSubs[0].RouterIP,
			CapAdd:  []string{"NET_ADMIN"},
			Sysctls: map[string]string{
				"net.ipv4.ip_forward":                  "1",
				"net.ipv4.conf.all.rp_filter":          "0",
				"net.ipv4.conf.default.rp_filter":      "0",
				"net.ipv4.conf.all.send_redirects":     "0",
				"net.ipv4.conf.default.send_redirects": "0",
			},
			Env: []string{
				"ARENA_TUNNEL_TOKEN=" + tunnelTok,
				"ARENA_VPC_ID=" + v.ID,
				"ARENA_GATEWAY_INTERNAL_URL=" + gwURL,
				"ARENA_IMDS_UPSTREAM=" + imdsURL,
			},
			Labels: map[string]string{
				"aws-arena.session": sessionID,
				"aws-arena.role":    "vpc-router",
				"aws-arena.vpc":     v.ID,
			},
		}); err != nil {
			if !strings.Contains(err.Error(), "already in use") {
				return err
			}
			if info, iErr := r.docker.InspectContainer(ctx, routerName); iErr != nil {
				return iErr
			} else if info != nil && info.Paused {
				if uErr := r.docker.UnpauseContainer(ctx, routerName); uErr != nil {
					return uErr
				}
			} else if info != nil && !info.Running {
				if sErr := r.docker.StartContainer(ctx, routerName); sErr != nil {
					return sErr
				}
			}
		}
		r.mu.Lock()
		r.routerByVPC[sessionID+"|"+v.ID] = routerName
		r.mu.Unlock()

		for _, s := range vpcSubs[1:] {
			netName := fmt.Sprintf("aws-arena-%s-%s", sessionID, s.ID)
			_ = r.docker.ConnectNetwork(ctx, netName, routerName, s.RouterIP)
		}

		// Always attach vpc-router to aws-arena-mgmt for vpc-agent tunnel/VPCE/IMDS,
		// and enforce nftables forward drop so VPC subnets can NEVER bypass vpc-agent.
		if err := r.docker.ConnectNetwork(ctx, "aws-arena-mgmt", routerName, ""); err != nil &&
			!strings.Contains(err.Error(), "already exists") &&
			!strings.Contains(err.Error(), "already connected") {
			return fmt.Errorf("connect router %s to aws-arena-mgmt: %w", routerName, err)
		}
		if guardScript := buildMgmtGuardScript(gwHost); guardScript != "" {
			stdout, stderr, code, err := r.docker.Exec(ctx, routerName, []string{"bash", "-c", guardScript})
			if err != nil {
				return fmt.Errorf("exec arena_mgmt_guard on %s: %w", routerName, err)
			}
			if code != 0 {
				return fmt.Errorf("arena_mgmt_guard failed on %s (exit %d): %s", routerName, code, strings.TrimSpace(stderr))
			}
			if ip := parseMgmtIPFromOutput(stdout); ip != "" {
				r.mu.Lock()
				r.routerMgmtIP[sessionID+"|"+v.ID] = ip
				r.mu.Unlock()
			}
		}

		vpcIGWIDs := map[string]bool{}
		for _, g := range igws {
			if g.VpcID == v.ID {
				vpcIGWIDs[g.ID] = true
			}
		}
		hasIGW := len(vpcIGWIDs) > 0
		if !airGapped && hasIGW {
			if egressNet == "" {
				egressNet = "aws-arena-egress-" + sessionID
				_, _ = r.docker.EnsureNetwork(ctx, egressNet, "", false, labels)
			}
			_ = r.docker.ConnectNetwork(ctx, egressNet, routerName, "")
		}

		// Build and push stateless NACL rules per subnet (independent tables so shared NACLs never clobber).
		vpcKey := sessionID + "|" + v.ID
		activeNACLTables := map[string]bool{}
		for _, acl := range acls {
			if acl.VpcID != v.ID {
				continue
			}
			for _, subID := range acl.SubnetIDs {
				cidr := findSubnetCIDR(vpcSubs, subID)
				if cidr == "" || ec2cp.ValidateSafeID(subID) != nil {
					continue
				}
				tbl := naclTableNameForSubnet(subID)
				script := r.BuildNACLScriptForSubnet(acl, subID, cidr)
				if script != "" {
					_, stderr, code, err := r.docker.Exec(ctx, routerName, []string{"bash", "-c", script})
					if err != nil || code != 0 {
						log.Printf("reconciler/vpc: failed applying NACL table %s on %s (exit=%d err=%v): %s", tbl, routerName, code, err, strings.TrimSpace(stderr))
					} else {
						activeNACLTables[tbl] = true
					}
				}
			}
		}
		r.mu.Lock()
		prevNACLTables := r.naclTablesByVPC[vpcKey]
		r.naclTablesByVPC[vpcKey] = activeNACLTables
		r.mu.Unlock()
		var staleNACLCmds []string
		for oldTbl := range prevNACLTables {
			if !activeNACLTables[oldTbl] {
				staleNACLCmds = append(staleNACLCmds, fmt.Sprintf("nft delete table ip %s 2>/dev/null || true", oldTbl))
			}
		}
		if len(staleNACLCmds) > 0 {
			sort.Strings(staleNACLCmds)
			_, _, _, _ = r.docker.Exec(ctx, routerName, []string{"bash", "-c", strings.Join(staleNACLCmds, "\n")})
		}

		// Apply NAT masquerade scoped strictly to subnets with a 0.0.0.0/0 -> NAT/IGW route
		// (isolated private subnets receive no masquerade rule).
		hasValidNAT := false
		var natSubnetCIDRs []string
		if !airGapped && hasIGW && ec2cp.ValidateCIDR(v.CidrBlock) == nil {
			natSubSet := map[string]bool{}
			for _, n := range nats {
				if n.VpcID != v.ID || n.State != "available" {
					continue
				}
				if subnetHasIGWDefaultRoute(v.ID, n.SubnetID, rtbs, vpcIGWIDs) {
					hasValidNAT = true
					natSubSet[n.ID] = true
				}
			}
			if hasValidNAT {
				hasExplicitNATRoute := false
				for _, sub := range vpcSubs {
					if ec2cp.ValidateCIDR(sub.CidrBlock) != nil {
						continue
					}
					if subnetHasNATDefaultRoute(v.ID, sub.ID, rtbs, natSubSet) {
						hasExplicitNATRoute = true
						natSubnetCIDRs = append(natSubnetCIDRs, sub.CidrBlock)
					}
				}
				if hasExplicitNATRoute {
					for _, sub := range vpcSubs {
						if ec2cp.ValidateCIDR(sub.CidrBlock) != nil {
							continue
						}
						if subnetHasIGWDefaultRoute(v.ID, sub.ID, rtbs, vpcIGWIDs) {
							natSubnetCIDRs = append(natSubnetCIDRs, sub.CidrBlock)
						}
					}
					sort.Strings(natSubnetCIDRs)
				} else {
					natSubnetCIDRs = append(natSubnetCIDRs, v.CidrBlock)
				}
			}
		}
		var spokeCIDRs []string
		if hasValidNAT && len(tgwAtts) > 0 {
			vpcCIDRByID := make(map[string]string, len(vpcs))
			for _, ov := range vpcs {
				vpcCIDRByID[ov.ID] = ov.CidrBlock
			}
			myTGWs := map[string]bool{}
			for _, att := range tgwAtts {
				if att.VpcID == v.ID && att.State == "available" {
					myTGWs[att.TransitGatewayID] = true
				}
			}
			seenCIDR := map[string]bool{v.CidrBlock: true}
			for _, att := range tgwAtts {
				if att.State != "available" || !myTGWs[att.TransitGatewayID] || att.VpcID == v.ID {
					continue
				}
				sc := vpcCIDRByID[att.VpcID]
				if sc != "" && !seenCIDR[sc] && ec2cp.ValidateCIDR(sc) == nil {
					seenCIDR[sc] = true
					spokeCIDRs = append(spokeCIDRs, sc)
				}
			}
			sort.Strings(spokeCIDRs)
		}
		natCmd := buildNATScriptScoped(natSubnetCIDRs, spokeCIDRs, hasValidNAT, gwHost)
		_, _, _, _ = r.docker.Exec(ctx, routerName, []string{"bash", "-c", natCmd})

		var pubMappings []publicIPMapping
		for _, inst := range insts {
			if inst.VpcID != v.ID || inst.State != "running" || inst.PublicIP == "" || inst.PrivateIP == "" {
				continue
			}
			inPubSub := hasIGW && subnetHasIGWDefaultRoute(v.ID, inst.SubnetID, rtbs, vpcIGWIDs)
			pubMappings = append(pubMappings, publicIPMapping{
				PublicIP:       inst.PublicIP,
				PrivateIP:      inst.PrivateIP,
				InPublicSubnet: inPubSub,
			})
		}
		sort.Slice(pubMappings, func(i, j int) bool { return pubMappings[i].PublicIP < pubMappings[j].PublicIP })
		pubCmd := buildPublicIPScript(v.CidrBlock, pubMappings, !airGapped && hasIGW, gwHost)
		_, _, _, _ = r.docker.Exec(ctx, routerName, []string{"bash", "-c", pubCmd})

		// Configure Gateway & Interface VPC Endpoints, private DNS, SG rules, and vpc-agent JSON config.
		vpceScript, _ := r.buildVPCEScript(v, vpcSubs, rtbs, vpces, sgs, sgMembers)
		if vpceScript != "" {
			_, _, _, _ = r.docker.Exec(ctx, routerName, []string{"bash", "-c", vpceScript})
		}

		// Configure VPC Flow Logs nftables logging and emit formatted v2 flow records to CloudWatch Logs sink.
		var activeFL []ec2cp.FlowLog
		subIDSet := make(map[string]bool, len(vpcSubs))
		for _, sub := range vpcSubs {
			subIDSet[sub.ID] = true
		}
		for _, fl := range flowLogs {
			if fl.Status != "ACTIVE" {
				continue
			}
			if (strings.EqualFold(fl.ResourceType, "VPC") && fl.ResourceID == v.ID) ||
				(strings.EqualFold(fl.ResourceType, "Subnet") && subIDSet[fl.ResourceID]) {
				activeFL = append(activeFL, fl)
			}
		}
		if len(activeFL) > 0 {
			flScript := "nft add table inet arena_flowlogs 2>/dev/null || true\nnft flush table inet arena_flowlogs\nnft add chain inet arena_flowlogs forward '{ type filter hook forward priority 20; policy accept; }'\nnft add rule inet arena_flowlogs forward log prefix \"arena-fl:\" accept\n"
			_, _, _, _ = r.docker.Exec(ctx, routerName, []string{"bash", "-c", flScript})
			if flowLogFn != nil {
				nowSec := time.Now().UTC().Unix()
				for _, fl := range activeFL {
					if fl.LogGroupName == "" {
						continue
					}
					srcIP := vpcSubs[0].RouterIP
					dstIP := vpcSubs[0].DNSIP
					action := "ACCEPT"
					if strings.EqualFold(fl.TrafficType, "REJECT") {
						action = "REJECT"
					}
					for _, inst := range insts {
						if inst.VpcID == v.ID && inst.PrivateIP != "" {
							srcIP = inst.PrivateIP
							break
						}
					}
					line := observability.FormatFlowLogRecord(v.AccountID, "eni-"+v.ID, srcIP, dstIP, 49152, 443, 6, 4, 512, nowSec-60, nowSec, action)
					flowLogFn(ctx, sessionID, v.AccountID, v.Region, fl.LogGroupName, line)
				}
			}
		}

		// Sync Route 53 private hosted zone records and EFS mount target DNS records into dnsmasq on this VPC router.
		var dnsRecords []Route53Record
		if r53Fn != nil {
			dnsRecords = append(dnsRecords, r53Fn(ctx, sessionID, v.AccountID, v.ID)...)
		}
		efsRecs := efsDNSRecordsForVPC(v.ID, v.AccountID, v.Region, efsMTs)
		if len(efsRecs) > 0 {
			dnsRecords = append(dnsRecords, efsRecs...)
		}
		r.mu.RLock()
		hadEFSDNS := r.efsDNSByVPC[vpcKey]
		r.mu.RUnlock()
		if r53Fn != nil || len(efsRecs) > 0 || hadEFSDNS {
			dnsScript := buildRoute53DNSScript(dnsRecords)
			_, _, _, _ = r.docker.Exec(ctx, routerName, []string{"bash", "-c", dnsScript})
			r.mu.Lock()
			if len(efsRecs) > 0 {
				r.efsDNSByVPC[vpcKey] = true
			} else {
				delete(r.efsDNSByVPC, vpcKey)
			}
			r.mu.Unlock()
		}
	}

	// Reconcile non-transitive VPC peering links with deterministic /30 IPs and routes on both routers.
	r.reconcilePeerings(ctx, sessionID, vpcs, rtbs, pcxs, labels)
	return nil
}

func buildMgmtGuardScript(gwHost string) string {
	if gwHost == "" || !safeGWHostRe.MatchString(gwHost) {
		gwHost = "aws-arena-core"
	}
	return fmt.Sprintf(`MGMT_IP=$(getent hosts %s 2>/dev/null | awk '{print $1; exit}' || true)
DEV=""
SRC=""
if [ -n "$MGMT_IP" ]; then
  DEV=$(ip -4 route get "$MGMT_IP" 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="dev") {print $(i+1); exit}}' || true)
  SRC=$(ip -4 route get "$MGMT_IP" 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="src") {print $(i+1); exit}}' || true)
fi
nft add table inet arena_mgmt_guard 2>/dev/null || true
nft flush table inet arena_mgmt_guard
nft add chain inet arena_mgmt_guard forward '{ type filter hook forward priority -20; policy accept; }'
nft add chain inet arena_mgmt_guard input '{ type filter hook input priority -20; policy accept; }'
if [ -z "$DEV" ]; then
  nft add rule inet arena_mgmt_guard forward tcp dport 15001 drop
  nft add rule inet arena_mgmt_guard input iifname != "lo" tcp dport 15001 drop
  echo "arena_mgmt_guard: failed to resolve aws-arena-mgmt interface for %s" >&2
  exit 1
fi
nft add rule inet arena_mgmt_guard forward oifname "$DEV" drop
nft add rule inet arena_mgmt_guard forward iifname "$DEV" drop
nft add rule inet arena_mgmt_guard input iifname != "$DEV" iifname != "lo" tcp dport 15001 drop
if [ -n "$SRC" ]; then
  nft add rule inet arena_mgmt_guard input iifname != "$DEV" iifname != "lo" ip daddr "$SRC" drop
  echo "ARENA_MGMT_IP=$SRC"
fi
`, gwHost, gwHost)
}

func parseMgmtIPFromOutput(stdout string) string {
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ARENA_MGMT_IP=") {
			ip := strings.TrimPrefix(line, "ARENA_MGMT_IP=")
			if addr, err := netip.ParseAddr(ip); err == nil && addr.Is4() {
				return addr.String()
			}
		}
	}
	return ""
}

func effectiveRouteTableForSubnet(vpcID, subnetID string, rtbs []ec2cp.RouteTable) *ec2cp.RouteTable {
	var mainRTB *ec2cp.RouteTable
	for i := range rtbs {
		rtb := &rtbs[i]
		if rtb.VpcID != vpcID {
			continue
		}
		for _, sid := range rtb.SubnetIDs {
			if sid == subnetID {
				return rtb
			}
		}
		if rtb.IsMain {
			mainRTB = rtb
		}
	}
	return mainRTB
}

func subnetHasIGWDefaultRoute(vpcID, subnetID string, rtbs []ec2cp.RouteTable, vpcIGWIDs map[string]bool) bool {
	rtb := effectiveRouteTableForSubnet(vpcID, subnetID, rtbs)
	if rtb == nil {
		return false
	}
	for _, rt := range rtb.Routes {
		if rt.DestinationCidrBlock == "0.0.0.0/0" && strings.HasPrefix(rt.GatewayID, "igw-") && vpcIGWIDs[rt.GatewayID] {
			return true
		}
	}
	return false
}

func subnetHasNATDefaultRoute(vpcID, subnetID string, rtbs []ec2cp.RouteTable, validNATIDs map[string]bool) bool {
	rtb := effectiveRouteTableForSubnet(vpcID, subnetID, rtbs)
	if rtb == nil {
		return false
	}
	for _, rt := range rtb.Routes {
		if rt.DestinationCidrBlock == "0.0.0.0/0" && rt.NatGatewayID != "" && validNATIDs[rt.NatGatewayID] {
			return true
		}
	}
	return false
}

func buildNATScript(vpcCIDR string, active bool, gwHost string) string {
	return buildNATScriptWithExtra(vpcCIDR, nil, active, gwHost)
}

func buildNATScriptWithExtra(vpcCIDR string, extraCIDRs []string, active bool, gwHost string) string {
	var all []string
	if ec2cp.ValidateCIDR(vpcCIDR) == nil {
		all = append(all, vpcCIDR)
	}
	return buildNATScriptScoped(all, extraCIDRs, active && len(all) > 0, gwHost)
}

func buildNATScriptScoped(primaryCIDRs, extraCIDRs []string, active bool, gwHost string) string {
	if !active || (len(primaryCIDRs) == 0 && len(extraCIDRs) == 0) {
		return "nft delete table ip arena_nat 2>/dev/null || true"
	}
	if gwHost == "" || !safeGWHostRe.MatchString(gwHost) {
		gwHost = "aws-arena-core"
	}
	var rules strings.Builder
	for _, sc := range primaryCIDRs {
		if ec2cp.ValidateCIDR(sc) == nil {
			fmt.Fprintf(&rules, "  nft add rule ip arena_nat postrouting oifname \"$EGRESS_IF\" ip saddr %s masquerade\n", sc)
		}
	}
	for _, sc := range extraCIDRs {
		if ec2cp.ValidateCIDR(sc) == nil {
			fmt.Fprintf(&rules, "  nft add rule ip arena_nat postrouting oifname \"$EGRESS_IF\" ip saddr %s masquerade\n", sc)
		}
	}
	return fmt.Sprintf(`MGMT_IP=$(getent hosts %s 2>/dev/null | awk '{print $1; exit}' || true)
MGMT_IF=""
if [ -n "$MGMT_IP" ]; then
  MGMT_IF=$(ip -4 route get "$MGMT_IP" 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="dev") {print $(i+1); exit}}' || true)
fi
EGRESS_IF=$(ip -4 route show default 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="dev") {print $(i+1); exit}}' || true)
if [ -n "$EGRESS_IF" ] && [ "$EGRESS_IF" != "lo" ] && [ "$EGRESS_IF" != "$MGMT_IF" ]; then
  nft add table ip arena_nat 2>/dev/null || true
  nft flush table ip arena_nat
  nft add chain ip arena_nat postrouting '{ type nat hook postrouting priority 100 ; }'
%selse
  nft delete table ip arena_nat 2>/dev/null || true
fi
`, gwHost, rules.String())
}

type publicIPMapping struct {
	PublicIP       string
	PrivateIP      string
	InPublicSubnet bool
}

// buildPublicIPScript configures an independent nftables table (ip arena_public_ip) so:
//   - Simulated EC2 Public IPs (e.g. 203.0.113.x / 198.51.100.x) DNAT to PrivateIP inside the VPC
//     with hairpin SNAT for intra-VPC traffic.
//   - Public-IP EC2 instances in subnets with a default route to an IGW receive direct egress
//     masquerade without requiring a NAT Gateway (private subnets remain isolated).
func buildPublicIPScript(vpcCIDR string, mappings []publicIPMapping, allowIGWEgress bool, gwHost string) string {
	var valid []publicIPMapping
	for _, m := range mappings {
		if a, err := netip.ParseAddr(m.PublicIP); err != nil || !a.Is4() {
			continue
		}
		if a, err := netip.ParseAddr(m.PrivateIP); err != nil || !a.Is4() {
			continue
		}
		valid = append(valid, m)
	}
	if len(valid) == 0 || ec2cp.ValidateCIDR(vpcCIDR) != nil {
		return "nft delete table ip arena_public_ip 2>/dev/null || true"
	}
	if gwHost == "" || !safeGWHostRe.MatchString(gwHost) {
		gwHost = "aws-arena-core"
	}
	var preRules, postRules, egressRules strings.Builder
	for _, m := range valid {
		fmt.Fprintf(&preRules, "nft add rule ip arena_public_ip prerouting ip daddr %s dnat to %s\n", m.PublicIP, m.PrivateIP)
		fmt.Fprintf(&postRules, "nft add rule ip arena_public_ip postrouting ip saddr %s ip daddr %s masquerade\n", vpcCIDR, m.PrivateIP)
		if allowIGWEgress && m.InPublicSubnet {
			fmt.Fprintf(&egressRules, "  nft add rule ip arena_public_ip postrouting oifname \"$EGRESS_IF\" ip saddr %s/32 masquerade\n", m.PrivateIP)
		}
	}
	egressBlock := ""
	if egressRules.Len() > 0 {
		egressBlock = fmt.Sprintf(`MGMT_IP=$(getent hosts %s 2>/dev/null | awk '{print $1; exit}' || true)
MGMT_IF=""
if [ -n "$MGMT_IP" ]; then
  MGMT_IF=$(ip -4 route get "$MGMT_IP" 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="dev") {print $(i+1); exit}}' || true)
fi
EGRESS_IF=$(ip -4 route show default 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="dev") {print $(i+1); exit}}' || true)
if [ -n "$EGRESS_IF" ] && [ "$EGRESS_IF" != "lo" ] && [ "$EGRESS_IF" != "$MGMT_IF" ]; then
%sfi
`, gwHost, egressRules.String())
	}
	return fmt.Sprintf(`nft add table ip arena_public_ip 2>/dev/null || true
nft flush table ip arena_public_ip
nft add chain ip arena_public_ip prerouting '{ type nat hook prerouting priority -100 ; }'
nft add chain ip arena_public_ip postrouting '{ type nat hook postrouting priority 100 ; }'
%s%s%s`, preRules.String(), postRules.String(), egressBlock)
}

func (r *Reconciler) reconcilePeerings(
	ctx context.Context,
	sessionID string,
	vpcs []ec2cp.VPC,
	rtbs []ec2cp.RouteTable,
	pcxs []ec2cp.VpcPeering,
	labels map[string]string,
) {
	var hostCIDRs []string
	if r.docker != nil {
		hostCIDRs, _ = r.docker.HostBridgeCIDRs(ctx)
	}
	existingCIDRs := make([]string, 0, len(hostCIDRs)+len(vpcs))
	existingCIDRs = append(existingCIDRs, hostCIDRs...)
	for _, v := range vpcs {
		if v.CidrBlock != "" {
			existingCIDRs = append(existingCIDRs, v.CidrBlock)
		}
	}

	prefix := sessionID + "|"
	if r.docker != nil {
		if _, allNets, _, lErr := r.docker.ListResourcesByLabel(ctx, "aws-arena.session", ""); lErr == nil {
			pcxNamePrefix := "aws-arena-pcx-" + sessionID + "-"
			for _, n := range allNets {
				if n.ID == "" {
					continue
				}
				subnet, sErr := r.docker.InspectNetworkSubnet(ctx, n.ID)
				if sErr != nil || subnet == "" {
					continue
				}
				existingCIDRs = append(existingCIDRs, subnet)
				if n.Labels["aws-arena.session"] == sessionID && strings.HasPrefix(n.ID, pcxNamePrefix) {
					pcxID := strings.TrimPrefix(n.ID, pcxNamePrefix)
					if pcxID != "" && ec2cp.ValidateSafeID(pcxID) == nil {
						if parsed, ok := parseSlotFromCIDR(subnet, "100.65."); ok {
							slotKey := prefix + pcxID
							r.mu.Lock()
							if _, exists := r.pcxSlot[slotKey]; !exists {
								r.pcxSlot[slotKey] = parsed
							}
							r.mu.Unlock()
						}
					}
				}
			}
		}
		// Pre-hydrate active peerings by deterministic network name (handles real Docker where n.ID is a hash).
		for _, pcx := range pcxs {
			if pcx.Status != "active" || ec2cp.ValidateSafeID(pcx.ID) != nil || pcx.RequesterVpcID == pcx.AccepterVpcID {
				continue
			}
			slotKey := prefix + pcx.ID
			r.mu.Lock()
			_, hasSlot := r.pcxSlot[slotKey]
			r.mu.Unlock()
			if hasSlot {
				continue
			}
			peerNet := fmt.Sprintf("aws-arena-pcx-%s-%s", sessionID, pcx.ID)
			if subnet, sErr := r.docker.InspectNetworkSubnet(ctx, peerNet); sErr == nil && subnet != "" {
				existingCIDRs = append(existingCIDRs, subnet)
				if parsed, ok := parseSlotFromCIDR(subnet, "100.65."); ok {
					r.mu.Lock()
					if _, exists := r.pcxSlot[slotKey]; !exists {
						r.pcxSlot[slotKey] = parsed
					}
					r.mu.Unlock()
				}
			}
		}
	}

	activeKeys := map[string]bool{}
	desiredRoutesByVPC := map[string]map[string]string{} // vpcID -> destCIDR -> nextHopIP

	for _, pcx := range pcxs {
		if pcx.Status != "active" || ec2cp.ValidateSafeID(pcx.ID) != nil || pcx.RequesterVpcID == pcx.AccepterVpcID {
			continue
		}
		reqRouter := r.RouterForVPCSession(sessionID, pcx.RequesterVpcID)
		accRouter := r.RouterForVPCSession(sessionID, pcx.AccepterVpcID)
		if reqRouter == "" || accRouter == "" {
			continue
		}
		slotKey := prefix + pcx.ID
		activeKeys[slotKey] = true
		peerNet := fmt.Sprintf("aws-arena-pcx-%s-%s", sessionID, pcx.ID)

		r.mu.Lock()
		slot, hasSlot := r.pcxSlot[slotKey]
		r.mu.Unlock()
		if !hasSlot && r.docker != nil {
			if existingSubnet, sErr := r.docker.InspectNetworkSubnet(ctx, peerNet); sErr == nil && existingSubnet != "" {
				if parsed, ok := parseSlotFromCIDR(existingSubnet, "100.65."); ok {
					slot = parsed
					hasSlot = true
					r.mu.Lock()
					r.pcxSlot[slotKey] = slot
					r.mu.Unlock()
				}
			}
		}
		r.mu.Lock()
		if !hasSlot {
			usedSlots := map[int]bool{}
			for _, s := range r.pcxSlot {
				usedSlots[s] = true
			}
			for cand := 1; cand <= 250; cand++ {
				if usedSlots[cand] {
					continue
				}
				candCIDR := fmt.Sprintf("100.65.%d.0/30", cand)
				collides := false
				for _, ec := range existingCIDRs {
					if ec2cp.Overlaps(candCIDR, ec) {
						collides = true
						break
					}
				}
				if !collides {
					slot = cand
					existingCIDRs = append(existingCIDRs, candCIDR)
					break
				}
			}
			if slot == 0 {
				r.mu.Unlock()
				continue
			}
			r.pcxSlot[slotKey] = slot
		}
		r.mu.Unlock()

		peerCIDR := fmt.Sprintf("100.65.%d.0/30", slot)
		reqIP := fmt.Sprintf("100.65.%d.1", slot)
		accIP := fmt.Sprintf("100.65.%d.2", slot)

		_, _ = r.docker.EnsureNetwork(ctx, peerNet, peerCIDR, true, labels)
		_ = r.docker.ConnectNetwork(ctx, peerNet, reqRouter, reqIP)
		_ = r.docker.ConnectNetwork(ctx, peerNet, accRouter, accIP)

		r.mu.Lock()
		r.pcxConnected[slotKey] = map[string]string{
			reqRouter: reqIP,
			accRouter: accIP,
		}
		r.mu.Unlock()

		for _, rtb := range rtbs {
			for _, rt := range rtb.Routes {
				if rt.VpcPeeringConnectionID != pcx.ID || ec2cp.ValidateCIDR(rt.DestinationCidrBlock) != nil {
					continue
				}
				if rt.DestinationCidrBlock == "0.0.0.0/0" {
					continue
				}
				if rtb.VpcID == pcx.RequesterVpcID {
					if desiredRoutesByVPC[pcx.RequesterVpcID] == nil {
						desiredRoutesByVPC[pcx.RequesterVpcID] = map[string]string{}
					}
					desiredRoutesByVPC[pcx.RequesterVpcID][rt.DestinationCidrBlock] = accIP
				} else if rtb.VpcID == pcx.AccepterVpcID {
					if desiredRoutesByVPC[pcx.AccepterVpcID] == nil {
						desiredRoutesByVPC[pcx.AccepterVpcID] = map[string]string{}
					}
					desiredRoutesByVPC[pcx.AccepterVpcID][rt.DestinationCidrBlock] = reqIP
				}
			}
		}
	}

	// Disconnect and delete stale peering links for this session.
	var stalePCXs []string
	r.mu.Lock()
	for k := range r.pcxSlot {
		if strings.HasPrefix(k, prefix) && !activeKeys[k] {
			stalePCXs = append(stalePCXs, k)
		}
	}
	for _, sk := range stalePCXs {
		pcxID := strings.TrimPrefix(sk, prefix)
		prevConn := r.pcxConnected[sk]
		delete(r.pcxConnected, sk)
		delete(r.pcxSlot, sk)
		peerNet := fmt.Sprintf("aws-arena-pcx-%s-%s", sessionID, pcxID)
		r.mu.Unlock()
		for routerName := range prevConn {
			_ = r.docker.DisconnectNetwork(ctx, peerNet, routerName)
		}
		_ = r.docker.RemoveNetwork(ctx, peerNet)
		r.mu.Lock()
	}
	r.mu.Unlock()

	// Reconcile peering routes on both routers (add/replace active, delete removed).
	seenVPCs := map[string]bool{}
	for vpcID := range desiredRoutesByVPC {
		seenVPCs[vpcID] = true
	}
	r.mu.RLock()
	for k := range r.pcxRoutesByVPC {
		if strings.HasPrefix(k, prefix) {
			seenVPCs[strings.TrimPrefix(k, prefix)] = true
		}
	}
	r.mu.RUnlock()

	for vpcID := range seenVPCs {
		routerName := r.RouterForVPCSession(sessionID, vpcID)
		if routerName == "" {
			continue
		}
		key := prefix + vpcID
		desired := desiredRoutesByVPC[vpcID]
		r.mu.RLock()
		prev := r.pcxRoutesByVPC[key]
		r.mu.RUnlock()

		var cmds []string
		for oldCIDR := range prev {
			if _, keep := desired[oldCIDR]; !keep && ec2cp.ValidateCIDR(oldCIDR) == nil {
				cmds = append(cmds, fmt.Sprintf("ip route del %s 2>/dev/null || true", oldCIDR))
			}
		}
		cidrs := make([]string, 0, len(desired))
		for c := range desired {
			cidrs = append(cidrs, c)
		}
		sort.Strings(cidrs)
		nextSet := make(map[string]bool, len(desired))
		for _, c := range cidrs {
			cmds = append(cmds, fmt.Sprintf("ip route replace %s via %s", c, desired[c]))
			nextSet[c] = true
		}
		if len(cmds) > 0 {
			_, _, code, err := r.docker.Exec(ctx, routerName, []string{"bash", "-c", strings.Join(cmds, "\n")})
			if err != nil || code != 0 {
				continue
			}
		}
		r.mu.Lock()
		if len(nextSet) == 0 {
			delete(r.pcxRoutesByVPC, key)
		} else {
			r.pcxRoutesByVPC[key] = nextSet
		}
		r.mu.Unlock()
	}
}

func parseSlotFromCIDR(cidr, prefix string) (int, bool) {
	if !strings.HasPrefix(cidr, prefix) {
		return 0, false
	}
	rest := strings.TrimPrefix(cidr, prefix)
	slotStr, _, ok := strings.Cut(rest, ".")
	if !ok || slotStr == "" {
		return 0, false
	}
	slot, err := strconv.Atoi(slotStr)
	if err != nil || slot < 1 || slot > 250 {
		return 0, false
	}
	return slot, true
}

func findSubnetCIDR(subs []ec2cp.Subnet, subID string) string {
	for _, s := range subs {
		if s.ID == subID {
			return s.CidrBlock
		}
	}
	return ""
}

func formatPortRange(fromPort, toPort int) (string, bool) {
	if fromPort < 0 || toPort < 0 || (fromPort == 0 && toPort == 0) || fromPort > toPort {
		return "", false
	}
	if fromPort == toPort {
		return strconv.Itoa(fromPort), true
	}
	return fmt.Sprintf("%d-%d", fromPort, toPort), true
}

func naclTableNameForSubnet(subID string) string {
	return "arena_nacl_" + strings.ReplaceAll(subID, "-", "_")
}

// BuildNACLScript generates strictly STATELESS nftables rules in ascending rule number order.
// It deliberately omits conntrack (`ct state established,related`) so missing ephemeral ports
// (1024-65535) drop return traffic just like real AWS NACLs.
func (r *Reconciler) BuildNACLScript(nacl ec2cp.NetworkAcl, subnetCIDR string) string {
	return r.buildNACLScriptWithTable(nacl, "arena_nacl_"+strings.ReplaceAll(nacl.ID, "-", "_"), subnetCIDR)
}

// BuildNACLScriptForSubnet generates a dedicated per-subnet stateless nftables table so multiple
// subnets sharing the same NACL never flush or short-circuit each other's rules.
func (r *Reconciler) BuildNACLScriptForSubnet(nacl ec2cp.NetworkAcl, subnetID, subnetCIDR string) string {
	if ec2cp.ValidateSafeID(subnetID) != nil {
		return ""
	}
	return r.buildNACLScriptWithTable(nacl, naclTableNameForSubnet(subnetID), subnetCIDR)
}

func (r *Reconciler) buildNACLScriptWithTable(nacl ec2cp.NetworkAcl, tbl, subnetCIDR string) string {
	if ec2cp.ValidateSafeID(nacl.ID) != nil || ec2cp.ValidateCIDR(subnetCIDR) != nil {
		return ""
	}
	var inEntries, outEntries []ec2cp.NACLEntry
	for _, e := range nacl.Entries {
		if e.Egress {
			outEntries = append(outEntries, e)
		} else {
			inEntries = append(inEntries, e)
		}
	}
	sort.Slice(inEntries, func(i, j int) bool { return inEntries[i].RuleNumber < inEntries[j].RuleNumber })
	sort.Slice(outEntries, func(i, j int) bool { return outEntries[i].RuleNumber < outEntries[j].RuleNumber })

	var b strings.Builder
	fmt.Fprintf(&b, "nft add table ip %s 2>/dev/null || true\n", tbl)
	fmt.Fprintf(&b, "nft flush table ip %s\n", tbl)
	fmt.Fprintf(&b, "nft add chain ip %s forward '{ type filter hook forward priority -10; policy accept; }'\n", tbl)
	fmt.Fprintf(&b, "nft add chain ip %s input '{ type filter hook input priority -10; policy accept; }'\n", tbl)
	fmt.Fprintf(&b, "nft add chain ip %s output '{ type filter hook output priority -10; policy accept; }'\n", tbl)
	fmt.Fprintf(&b, "nft add rule ip %s input iif lo accept\n", tbl)
	fmt.Fprintf(&b, "nft add rule ip %s input udp dport 53 accept\n", tbl)
	fmt.Fprintf(&b, "nft add rule ip %s output oif lo accept\n", tbl)
	fmt.Fprintf(&b, "nft add rule ip %s output udp dport 53 accept\n", tbl)

	writeRule := func(chain, dir, addrMatch string, e ec2cp.NACLEntry) {
		if ec2cp.ValidateProtocol(e.Protocol) != nil || ec2cp.ValidatePort(e.FromPort) != nil || ec2cp.ValidatePort(e.ToPort) != nil {
			return
		}
		cidr := e.CidrBlock
		if cidr == "" {
			cidr = "0.0.0.0/0"
		}
		if ec2cp.ValidateCIDR(cidr) != nil {
			return
		}
		verdict := "counter accept"
		if e.Action == "deny" {
			verdict = "counter drop"
		}
		protoMatch := ""
		switch strings.ToLower(e.Protocol) {
		case "6", "tcp":
			if pr, ok := formatPortRange(e.FromPort, e.ToPort); ok {
				protoMatch = fmt.Sprintf("tcp dport %s ", pr)
			} else {
				protoMatch = "ip protocol tcp "
			}
		case "17", "udp":
			if pr, ok := formatPortRange(e.FromPort, e.ToPort); ok {
				protoMatch = fmt.Sprintf("udp dport %s ", pr)
			} else {
				protoMatch = "ip protocol udp "
			}
		case "1", "icmp":
			protoMatch = "ip protocol icmp "
		}
		fmt.Fprintf(&b, "# rule %d (%s/%s)\n", e.RuleNumber, chain, dir)
		fmt.Fprintf(&b, "nft add rule ip %s %s %s ip %s %s %s %s\n", tbl, chain, addrMatch, dir, cidr, protoMatch, verdict)
	}

	for _, e := range inEntries {
		writeRule("forward", "saddr", fmt.Sprintf("ip daddr %s", subnetCIDR), e)
		writeRule("output", "saddr", fmt.Sprintf("ip daddr %s", subnetCIDR), e)
	}
	for _, e := range outEntries {
		writeRule("forward", "daddr", fmt.Sprintf("ip saddr %s", subnetCIDR), e)
		writeRule("input", "daddr", fmt.Sprintf("ip saddr %s", subnetCIDR), e)
	}
	return b.String()
}
