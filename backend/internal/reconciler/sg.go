package reconciler

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

// BuildSGScript emits STATEFUL nftables rules (`ct state established,related accept` first)
// with dynamic named nft sets for SG-to-SG rules so intra-subnet filtering works identically to AWS.
func (r *Reconciler) BuildSGScript(sgs []ec2cp.SecurityGroup, memberIPs map[string][]string) string {
	var b strings.Builder
	b.WriteString("nft add table inet arena_sg 2>/dev/null || true\n")
	b.WriteString("nft flush table inet arena_sg\n")

	// Declare dynamic sets for referenced SourceSecurityGroupIds.
	declared := map[string]bool{}
	for _, sg := range sgs {
		for _, rule := range append(append([]ec2cp.SGRule(nil), sg.Ingress...), sg.Egress...) {
			if rule.SourceSecurityGroupID == "" || declared[rule.SourceSecurityGroupID] || ec2cp.ValidateSafeID(rule.SourceSecurityGroupID) != nil {
				continue
			}
			declared[rule.SourceSecurityGroupID] = true
			setName := strings.ReplaceAll(rule.SourceSecurityGroupID, "-", "_")
			fmt.Fprintf(&b, "nft add set inet arena_sg %s '{ type ipv4_addr; }'\n", setName)
			var validIPs []string
			for _, ip := range memberIPs[rule.SourceSecurityGroupID] {
				if addr, err := netip.ParseAddr(ip); err == nil && addr.Is4() {
					validIPs = append(validIPs, addr.String())
				}
			}
			if len(validIPs) > 0 {
				fmt.Fprintf(&b, "nft add element inet arena_sg %s '{ %s }'\n", setName, strings.Join(validIPs, ", "))
			}
		}
	}

	b.WriteString("nft add chain inet arena_sg input '{ type filter hook input priority 0; policy drop; }'\n")
	b.WriteString("nft add chain inet arena_sg output '{ type filter hook output priority 0; policy drop; }'\n")
	b.WriteString("nft add rule inet arena_sg input iif lo accept\n")
	b.WriteString("nft add rule inet arena_sg output oif lo accept\n")
	b.WriteString("nft add rule inet arena_sg input ct state established,related accept\n")
	b.WriteString("nft add rule inet arena_sg output ct state established,related accept\n")

	emitRule := func(chain string, rule ec2cp.SGRule) {
		if ec2cp.ValidateProtocol(rule.Protocol) != nil || ec2cp.ValidatePort(rule.FromPort) != nil || ec2cp.ValidatePort(rule.ToPort) != nil {
			return
		}
		addrField := "ip saddr"
		if chain == "output" {
			addrField = "ip daddr"
		}
		match := ""
		if rule.SourceSecurityGroupID != "" {
			if ec2cp.ValidateSafeID(rule.SourceSecurityGroupID) != nil {
				return
			}
			match = fmt.Sprintf("%s @%s ", addrField, strings.ReplaceAll(rule.SourceSecurityGroupID, "-", "_"))
		} else if rule.CidrIP != "" {
			if ec2cp.ValidateCIDR(rule.CidrIP) != nil {
				return
			}
			match = fmt.Sprintf("%s %s ", addrField, rule.CidrIP)
		}
		proto := ""
		switch strings.ToLower(rule.Protocol) {
		case "tcp", "6":
			if rule.FromPort > 0 && rule.ToPort > 0 {
				if rule.FromPort == rule.ToPort {
					proto = fmt.Sprintf("tcp dport %d ", rule.FromPort)
				} else {
					proto = fmt.Sprintf("tcp dport %d-%d ", rule.FromPort, rule.ToPort)
				}
			} else {
				proto = "ip protocol tcp "
			}
		case "udp", "17":
			if rule.FromPort > 0 && rule.ToPort > 0 {
				proto = fmt.Sprintf("udp dport %d-%d ", rule.FromPort, rule.ToPort)
			} else {
				proto = "ip protocol udp "
			}
		case "icmp", "1":
			proto = "ip protocol icmp "
		}
		fmt.Fprintf(&b, "nft add rule inet arena_sg %s %s%saccept\n", chain, match, proto)
	}

	for _, sg := range sgs {
		for _, rule := range sg.Ingress {
			emitRule("input", rule)
		}
		for _, rule := range sg.Egress {
			emitRule("output", rule)
		}
	}
	return b.String()
}

func (r *Reconciler) reconcileSGs(ctx context.Context, sessionID string, sgs []ec2cp.SecurityGroup, insts []ec2cp.Instance) error {
	sgByID := map[string]ec2cp.SecurityGroup{}
	for _, sg := range sgs {
		sgByID[sg.ID] = sg
	}
	members := map[string][]string{}
	for _, inst := range insts {
		if inst.State == "terminated" || inst.PrivateIP == "" {
			continue
		}
		for _, sgID := range inst.SecurityGroupIDs {
			members[sgID] = append(members[sgID], inst.PrivateIP)
		}
	}
	for _, inst := range insts {
		if inst.State != "running" || inst.ContainerID == "" {
			continue
		}
		var attached []ec2cp.SecurityGroup
		for _, sgID := range inst.SecurityGroupIDs {
			if sg, ok := sgByID[sgID]; ok {
				attached = append(attached, sg)
			}
		}
		// Always reconcile even when len(attached)==0 so detached SGs flush back to default drop.
		script := r.BuildSGScript(attached, members)
		// Apply nftables from outside the unprivileged EC2 container using a short-lived netns helper.
		helperName := fmt.Sprintf("aws-arena-sg-helper-%s", inst.ID)
		_ = r.docker.StopRemoveContainer(ctx, helperName)
		id, err := r.docker.RunContainer(ctx, dockerctl.ContainerSpec{
			Name:        helperName,
			Image:       r.cfg.RouterImage,
			NetworkMode: "container:" + inst.ContainerID,
			CapAdd:      []string{"NET_ADMIN"},
			Cmd:         []string{"bash", "-c", script},
			Labels:      map[string]string{"aws-arena.session": sessionID, "aws-arena.role": "sg-helper"},
		})
		if err == nil {
			waitCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			_, _ = r.docker.WaitContainer(waitCtx, id)
			cancel()
			_ = r.docker.StopRemoveContainer(ctx, id)
		}
	}
	return nil
}

// ApplySecurityGroupsToContainer applies stateful nftables Security Group rules
// onto an arbitrary container (e.g. VPC-attached Lambda RIE or RDS/ElastiCache TCP proxy).
func (r *Reconciler) ApplySecurityGroupsToContainer(ctx context.Context, sessionID, containerID string, sgIDs []string) error {
	script := r.buildContainerSGScript(ctx, sessionID, "", sgIDs)
	if script == "" || containerID == "" {
		return nil
	}
	return r.applySGScript(ctx, sessionID, containerID, script)
}

// ApplyLambdaSecurityGroups applies stateful SG rules and permits vpc-router to reach
// the Lambda RIE invocation listener on TCP/8080.
func (r *Reconciler) ApplyLambdaSecurityGroups(ctx context.Context, sessionID, accountID, containerID, routerIP string, sgIDs []string) error {
	script := r.buildContainerSGScript(ctx, sessionID, accountID, sgIDs)
	if script == "" || containerID == "" {
		return nil
	}
	if addr, err := netip.ParseAddr(routerIP); err == nil && addr.Is4() {
		script += fmt.Sprintf("nft add rule inet arena_sg input ip saddr %s tcp dport 8080 accept\n", addr.String())
	}
	return r.applySGScript(ctx, sessionID, containerID, script)
}

// ApplyTCPProxySecurityGroups applies stateful SG rules and permits outbound socat
// forwarding to the upstream emulator listener on aws-arena-mgmt.
func (r *Reconciler) ApplyTCPProxySecurityGroups(ctx context.Context, sessionID, accountID, containerID, upstreamIP string, upstreamPort int, sgIDs []string) error {
	script := r.buildContainerSGScript(ctx, sessionID, accountID, sgIDs)
	if script == "" || containerID == "" {
		return nil
	}
	if addr, err := netip.ParseAddr(upstreamIP); err == nil && addr.Is4() && upstreamPort >= 1 && upstreamPort <= 65535 {
		script += fmt.Sprintf("nft add rule inet arena_sg output ip daddr %s tcp dport %d accept\n", addr.String(), upstreamPort)
	}
	return r.applySGScript(ctx, sessionID, containerID, script)
}

func (r *Reconciler) buildContainerSGScript(ctx context.Context, sessionID, accountID string, sgIDs []string) string {
	if r.store == nil {
		return ""
	}
	var sgs []ec2cp.SecurityGroup
	var insts []ec2cp.Instance
	if accountID != "" {
		sgs, _ = ec2cp.ListTypedByAccount[ec2cp.SecurityGroup](ctx, r.store, sessionID, accountID, "sg")
		insts, _ = ec2cp.ListTypedByAccount[ec2cp.Instance](ctx, r.store, sessionID, accountID, "instance")
	} else {
		sgs, _ = ec2cp.ListTyped[ec2cp.SecurityGroup](ctx, r.store, sessionID, "sg")
		insts, _ = ec2cp.ListTyped[ec2cp.Instance](ctx, r.store, sessionID, "instance")
	}
	sgByID := map[string]ec2cp.SecurityGroup{}
	for _, sg := range sgs {
		sgByID[sg.ID] = sg
	}
	members := map[string][]string{}
	for _, inst := range insts {
		if inst.State == "terminated" || inst.PrivateIP == "" {
			continue
		}
		for _, sgID := range inst.SecurityGroupIDs {
			members[sgID] = append(members[sgID], inst.PrivateIP)
		}
	}
	var attached []ec2cp.SecurityGroup
	for _, sgID := range sgIDs {
		if sg, ok := sgByID[sgID]; ok {
			attached = append(attached, sg)
		}
	}
	return r.BuildSGScript(attached, members)
}

func (r *Reconciler) applySGScript(ctx context.Context, sessionID, containerID, script string) error {
	shortID := containerID
	if len(shortID) > 12 {
		shortID = shortID[:12]
	}
	helperName := fmt.Sprintf("aws-arena-sg-helper-%s", shortID)
	_ = r.docker.StopRemoveContainer(ctx, helperName)
	id, err := r.docker.RunContainer(ctx, dockerctl.ContainerSpec{
		Name:        helperName,
		Image:       r.cfg.RouterImage,
		NetworkMode: "container:" + containerID,
		CapAdd:      []string{"NET_ADMIN"},
		Cmd:         []string{"bash", "-c", script},
		Labels:      map[string]string{"aws-arena.session": sessionID, "aws-arena.role": "sg-helper"},
	})
	if err != nil {
		return err
	}
	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	_, _ = r.docker.WaitContainer(waitCtx, id)
	cancel()
	_ = r.docker.StopRemoveContainer(ctx, id)
	return nil
}
