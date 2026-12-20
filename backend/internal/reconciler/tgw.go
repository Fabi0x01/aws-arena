package reconciler

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func cidrContains(superStr, subStr string) bool {
	super, err1 := netip.ParsePrefix(superStr)
	sub, err2 := netip.ParsePrefix(subStr)
	if err1 != nil || err2 != nil {
		return false
	}
	return super.Bits() <= sub.Bits() && super.Contains(sub.Addr())
}

func (r *Reconciler) reconcileTransitGateways(
	ctx context.Context,
	sessionID string,
	vpcs []ec2cp.VPC,
	rtbs []ec2cp.RouteTable,
	tgws []ec2cp.TransitGateway,
	atts []ec2cp.TransitGatewayVpcAttachment,
	tgwRTBs []ec2cp.TransitGatewayRouteTable,
) {
	activeTGWs := make([]ec2cp.TransitGateway, 0, len(tgws))
	for _, t := range tgws {
		if t.State == "available" {
			activeTGWs = append(activeTGWs, t)
		}
	}
	sort.Slice(activeTGWs, func(i, j int) bool {
		if activeTGWs[i].CreatedAt != activeTGWs[j].CreatedAt {
			return activeTGWs[i].CreatedAt < activeTGWs[j].CreatedAt
		}
		return activeTGWs[i].ID < activeTGWs[j].ID
	})

	labels := map[string]string{"aws-arena.session": sessionID, "aws-arena.role": "tgw"}
	vpcByID := make(map[string]ec2cp.VPC, len(vpcs))
	for _, v := range vpcs {
		vpcByID[v.ID] = v
	}
	rtbByID := make(map[string]ec2cp.TransitGatewayRouteTable, len(tgwRTBs))
	for _, rt := range tgwRTBs {
		rtbByID[rt.ID] = rt
	}

	desiredByVPC := make(map[string]map[string]string) // vpcID -> destCIDR -> nextHopIP

	for _, tgw := range activeTGWs {
		slotKey := sessionID + "|" + tgw.ID
		r.mu.Lock()
		slot, hasSlot := r.tgwSlot[slotKey]
		if !hasSlot {
			usedSlots := make(map[int]bool)
			for k, s := range r.tgwSlot {
				if strings.HasPrefix(k, sessionID+"|") {
					usedSlots[s] = true
				}
			}
			for cand := 1; cand <= 250; cand++ {
				if !usedSlots[cand] {
					slot = cand
					break
				}
			}
			if slot == 0 {
				slot = 1
			}
			r.tgwSlot[slotKey] = slot
		}
		r.mu.Unlock()

		tgwCIDR := fmt.Sprintf("100.64.%d.0/24", slot)
		tgwNet := fmt.Sprintf("aws-arena-tgw-%s-%s", sessionID, tgw.ID)

		var tgwAtts []ec2cp.TransitGatewayVpcAttachment
		for _, a := range atts {
			if a.TransitGatewayID == tgw.ID && a.State == "available" {
				tgwAtts = append(tgwAtts, a)
			}
		}
		if len(tgwAtts) == 0 {
			continue
		}
		sort.Slice(tgwAtts, func(i, j int) bool {
			if tgwAtts[i].CreatedAt != tgwAtts[j].CreatedAt {
				return tgwAtts[i].CreatedAt < tgwAtts[j].CreatedAt
			}
			return tgwAtts[i].ID < tgwAtts[j].ID
		})
		_, _ = r.docker.EnsureNetwork(ctx, tgwNet, tgwCIDR, true, labels)

		attIP := make(map[string]string, len(tgwAtts))
		attPrefix := slotKey + "|"
		r.mu.Lock()
		usedIPs := make(map[string]bool)
		activeAttKeys := make(map[string]bool, len(tgwAtts))
		for _, att := range tgwAtts {
			k := attPrefix + att.ID
			activeAttKeys[k] = true
			if existing, ok := r.tgwAttIP[k]; ok && existing != "" {
				attIP[att.ID] = existing
				usedIPs[existing] = true
			}
		}
		// Prune deleted attachments so their IPs can be reused safely.
		for k := range r.tgwAttIP {
			if strings.HasPrefix(k, attPrefix) && !activeAttKeys[k] {
				delete(r.tgwAttIP, k)
			}
		}
		for _, att := range tgwAtts {
			if attIP[att.ID] != "" {
				continue
			}
			for host := 10; host <= 250; host++ {
				cand := fmt.Sprintf("100.64.%d.%d", slot, host)
				if !usedIPs[cand] {
					attIP[att.ID] = cand
					usedIPs[cand] = true
					r.tgwAttIP[attPrefix+att.ID] = cand
					break
				}
			}
		}
		r.mu.Unlock()

		for _, att := range tgwAtts {
			ip := attIP[att.ID]
			if ip == "" {
				continue
			}
			routerName := r.RouterForVPC(att.VpcID)
			if routerName != "" {
				_ = r.docker.ConnectNetwork(ctx, tgwNet, routerName, ip)
			}
		}

		// Compute desired hub-and-spoke routes for each attached VPC.
		for _, srcAtt := range tgwAtts {
			if srcAtt.AssociationRouteTableID == "" {
				continue
			}
			tgwRTB, ok := rtbByID[srcAtt.AssociationRouteTableID]
			if !ok {
				continue
			}
			resolved := ec2cp.ResolveTGWRoutes(ctx, r.store, sessionID, tgwRTB)
			if len(resolved) == 0 {
				continue
			}
			var vpcRoutes []ec2cp.Route
			for _, rt := range rtbs {
				if rt.VpcID != srcAtt.VpcID {
					continue
				}
				for _, route := range rt.Routes {
					if route.TransitGatewayID == tgw.ID && route.DestinationCidrBlock != "" {
						vpcRoutes = append(vpcRoutes, route)
					}
				}
			}
			if len(vpcRoutes) == 0 {
				continue
			}
			if desiredByVPC[srcAtt.VpcID] == nil {
				desiredByVPC[srcAtt.VpcID] = make(map[string]string)
			}
			for _, rr := range resolved {
				if ec2cp.ValidateCIDR(rr.DestinationCidrBlock) != nil {
					continue
				}
				if rr.State == "blackhole" {
					for _, vr := range vpcRoutes {
						if vr.DestinationCidrBlock == rr.DestinationCidrBlock || cidrContains(vr.DestinationCidrBlock, rr.DestinationCidrBlock) {
							desiredByVPC[srcAtt.VpcID][rr.DestinationCidrBlock] = "blackhole"
							break
						}
					}
					continue
				}
				if rr.State != "active" || rr.AttachmentID == "" || rr.AttachmentID == srcAtt.ID {
					continue
				}
				peerIP := attIP[rr.AttachmentID]
				if peerIP == "" {
					continue
				}
				if _, err := netip.ParseAddr(peerIP); err != nil {
					continue
				}
				for _, vr := range vpcRoutes {
					if vr.DestinationCidrBlock == rr.DestinationCidrBlock || cidrContains(vr.DestinationCidrBlock, rr.DestinationCidrBlock) {
						desiredByVPC[srcAtt.VpcID][rr.DestinationCidrBlock] = peerIP
						break
					}
				}
			}
		}
	}

	// Reconcile pushed routes (delete removed/blackholed CIDRs, replace active routes).
	seenVPCs := make(map[string]bool)
	for vpcID := range desiredByVPC {
		seenVPCs[vpcID] = true
	}
	prefix := sessionID + "|"
	r.mu.RLock()
	for k := range r.tgwRoutesByVPC {
		if strings.HasPrefix(k, prefix) {
			seenVPCs[strings.TrimPrefix(k, prefix)] = true
		}
	}
	r.mu.RUnlock()

	for vpcID := range seenVPCs {
		routerName := r.RouterForVPC(vpcID)
		if routerName == "" {
			continue
		}
		key := prefix + vpcID
		desired := desiredByVPC[vpcID]
		r.mu.RLock()
		prev := r.tgwRoutesByVPC[key]
		r.mu.RUnlock()

		var cmds []string
		for oldCIDR := range prev {
			if _, stillWanted := desired[oldCIDR]; !stillWanted && ec2cp.ValidateCIDR(oldCIDR) == nil {
				cmds = append(cmds, fmt.Sprintf("ip route del %s 2>/dev/null || true", oldCIDR))
			}
		}
		nextSet := make(map[string]bool, len(desired))
		cidrs := make([]string, 0, len(desired))
		for c := range desired {
			cidrs = append(cidrs, c)
		}
		sort.Strings(cidrs)
		for _, c := range cidrs {
			if desired[c] == "blackhole" {
				cmds = append(cmds, fmt.Sprintf("ip route replace blackhole %s", c))
			} else {
				cmds = append(cmds, fmt.Sprintf("ip route replace %s via %s", c, desired[c]))
			}
			nextSet[c] = true
		}
		if len(cmds) > 0 {
			_, _, _, _ = r.docker.Exec(ctx, routerName, []string{"bash", "-c", strings.Join(cmds, "\n")})
		}
		r.mu.Lock()
		if len(nextSet) == 0 {
			delete(r.tgwRoutesByVPC, key)
		} else {
			r.tgwRoutesByVPC[key] = nextSet
		}
		r.mu.Unlock()
	}
	_ = vpcByID
}
