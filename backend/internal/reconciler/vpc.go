package reconciler

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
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
) error {
	labels := map[string]string{"aws-arena.session": sessionID, "aws-arena.role": "vpc"}

	r.mu.RLock()
	airGapped := r.cfg.AirGapped
	r.mu.RUnlock()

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
			Labels: map[string]string{
				"aws-arena.session": sessionID,
				"aws-arena.role":    "vpc-router",
				"aws-arena.vpc":     v.ID,
			},
		}); err != nil && !strings.Contains(err.Error(), "already in use") {
			return err
		}
		r.mu.Lock()
		r.routerByVPC[sessionID+"|"+v.ID] = routerName
		r.mu.Unlock()

		for _, s := range vpcSubs[1:] {
			netName := fmt.Sprintf("aws-arena-%s-%s", sessionID, s.ID)
			_ = r.docker.ConnectNetwork(ctx, netName, routerName, s.RouterIP)
		}
		hasIGW := false
		for _, g := range igws {
			if g.VpcID == v.ID {
				hasIGW = true
				break
			}
		}
		if !airGapped && hasIGW {
			if egressNet == "" {
				egressNet = "aws-arena-egress-" + sessionID
				_, _ = r.docker.EnsureNetwork(ctx, egressNet, "", false, labels)
			}
			_ = r.docker.ConnectNetwork(ctx, egressNet, routerName, "")
		}

		// Build and push stateless NACL rules per subnet.
		for _, acl := range acls {
			if acl.VpcID != v.ID {
				continue
			}
			for _, subID := range acl.SubnetIDs {
				cidr := findSubnetCIDR(vpcSubs, subID)
				if cidr == "" {
					continue
				}
				script := r.BuildNACLScript(acl, cidr)
				_, _, _, _ = r.docker.Exec(ctx, routerName, []string{"bash", "-c", script})
			}
		}

		// Apply NAT masquerade for NAT Gateways in this VPC.
		for _, n := range nats {
			if n.VpcID == v.ID && !airGapped && hasIGW && ec2cp.ValidateCIDR(v.CidrBlock) == nil {
				natCmd := fmt.Sprintf("nft add table ip arena_nat 2>/dev/null || true; nft add chain ip arena_nat postrouting '{ type nat hook postrouting priority 100 ; }' 2>/dev/null || true; nft add rule ip arena_nat postrouting oifname != lo ip saddr %s masquerade 2>/dev/null || true", v.CidrBlock)
				_, _, _, _ = r.docker.Exec(ctx, routerName, []string{"bash", "-c", natCmd})
			}
		}

		// Configure Gateway & Interface VPC Endpoints (and private DNS).
		vpceScript, hasActiveVPCE := r.buildVPCEScript(v, vpcSubs, rtbs, vpces)
		if hasActiveVPCE {
			_ = r.docker.ConnectNetwork(ctx, "aws-arena-mgmt", routerName, "")
		} else {
			_ = r.docker.DisconnectNetwork(ctx, "aws-arena-mgmt", routerName)
		}
		if vpceScript != "" {
			_, _, _, _ = r.docker.Exec(ctx, routerName, []string{"bash", "-c", vpceScript})
		}

		// Sync Route 53 private hosted zone records into dnsmasq on this VPC router.
		r.mu.RLock()
		r53Fn := r.route53Resolver
		r.mu.RUnlock()
		if r53Fn != nil {
			dnsScript := buildRoute53DNSScript(r53Fn(ctx, sessionID, v.AccountID, v.ID))
			_, _, _, _ = r.docker.Exec(ctx, routerName, []string{"bash", "-c", dnsScript})
		}

		// Non-transitive VPC peering links (single-hop only).
		for _, pcx := range pcxs {
			if pcx.Status == "active" && (pcx.RequesterVpcID == v.ID || pcx.AccepterVpcID == v.ID) {
				peerNet := fmt.Sprintf("aws-arena-pcx-%s-%s", sessionID, pcx.ID)
				_, _ = r.docker.EnsureNetwork(ctx, peerNet, "", true, labels)
				_ = r.docker.ConnectNetwork(ctx, peerNet, routerName, "")
			}
		}
	}
	return nil
}

func findSubnetCIDR(subs []ec2cp.Subnet, subID string) string {
	for _, s := range subs {
		if s.ID == subID {
			return s.CidrBlock
		}
	}
	return ""
}

// BuildNACLScript generates strictly STATELESS nftables rules in ascending rule number order.
// It deliberately omits conntrack (`ct state established,related`) so missing ephemeral ports
// (1024-65535) drop return traffic just like real AWS NACLs.
func (r *Reconciler) BuildNACLScript(nacl ec2cp.NetworkAcl, subnetCIDR string) string {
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

	tbl := "arena_nacl_" + strings.ReplaceAll(nacl.ID, "-", "_")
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
			if e.FromPort > 0 && e.ToPort > 0 {
				if e.FromPort == e.ToPort {
					protoMatch = fmt.Sprintf("tcp dport %d ", e.FromPort)
				} else {
					protoMatch = fmt.Sprintf("tcp dport %d-%d ", e.FromPort, e.ToPort)
				}
			} else {
				protoMatch = "ip protocol tcp "
			}
		case "17", "udp":
			if e.FromPort > 0 && e.ToPort > 0 {
				if e.FromPort == e.ToPort {
					protoMatch = fmt.Sprintf("udp dport %d ", e.FromPort)
				} else {
					protoMatch = fmt.Sprintf("udp dport %d-%d ", e.FromPort, e.ToPort)
				}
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
