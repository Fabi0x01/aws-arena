package reconciler

import (
	"context"
	"crypto/sha256"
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
	subnets []ec2cp.Subnet,
	rtbs []ec2cp.RouteTable,
	tgws []ec2cp.TransitGateway,
	atts []ec2cp.TransitGatewayVpcAttachment,
	tgwRTBs []ec2cp.TransitGatewayRouteTable,
) error {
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
			tgwNamePrefix := "aws-arena-tgw-" + sessionID + "-"
			for _, n := range allNets {
				if n.ID == "" {
					continue
				}
				subnet, sErr := r.docker.InspectNetworkSubnet(ctx, n.ID)
				if sErr != nil || subnet == "" {
					continue
				}
				existingCIDRs = append(existingCIDRs, subnet)
				if n.Labels["aws-arena.session"] == sessionID && strings.HasPrefix(n.ID, tgwNamePrefix) {
					tgwID := strings.TrimPrefix(n.ID, tgwNamePrefix)
					if tgwID != "" && ec2cp.ValidateSafeID(tgwID) == nil {
						if parsed, ok := parseSlotFromCIDR(subnet, "100.64."); ok {
							slotKey := prefix + tgwID
							r.mu.Lock()
							if _, exists := r.tgwSlot[slotKey]; !exists {
								r.tgwSlot[slotKey] = parsed
							}
							r.mu.Unlock()
						}
					}
				}
			}
		}
		// Pre-hydrate active TGWs by deterministic network name (handles real Docker where n.ID is a hash).
		for _, tgw := range activeTGWs {
			slotKey := prefix + tgw.ID
			r.mu.Lock()
			_, hasSlot := r.tgwSlot[slotKey]
			r.mu.Unlock()
			if hasSlot {
				continue
			}
			tgwNet := fmt.Sprintf("aws-arena-tgw-%s-%s", sessionID, tgw.ID)
			if subnet, sErr := r.docker.InspectNetworkSubnet(ctx, tgwNet); sErr == nil && subnet != "" {
				existingCIDRs = append(existingCIDRs, subnet)
				if parsed, ok := parseSlotFromCIDR(subnet, "100.64."); ok {
					r.mu.Lock()
					if _, exists := r.tgwSlot[slotKey]; !exists {
						r.tgwSlot[slotKey] = parsed
					}
					r.mu.Unlock()
				}
			}
		}
	}

	desiredByVPC := make(map[string]map[string]string)       // vpcID -> destCIDR -> nextHopIP
	desiredPolicyByVPC := make(map[string]map[string]string) // vpcID -> subnetCIDR -> nextHopIP ("blackhole" or peerIP) in per-hop tables (100+)
	activeSlotKeys := make(map[string]bool, len(activeTGWs))

	for _, tgw := range activeTGWs {
		slotKey := sessionID + "|" + tgw.ID
		activeSlotKeys[slotKey] = true
		tgwNet := fmt.Sprintf("aws-arena-tgw-%s-%s", sessionID, tgw.ID)

		r.mu.Lock()
		slot, hasSlot := r.tgwSlot[slotKey]
		r.mu.Unlock()
		if !hasSlot && r.docker != nil {
			if existingSubnet, sErr := r.docker.InspectNetworkSubnet(ctx, tgwNet); sErr == nil && existingSubnet != "" {
				if parsed, ok := parseSlotFromCIDR(existingSubnet, "100.64."); ok {
					slot = parsed
					hasSlot = true
					r.mu.Lock()
					r.tgwSlot[slotKey] = slot
					r.mu.Unlock()
				}
			}
		}
		r.mu.Lock()
		if !hasSlot {
			usedSlots := make(map[int]bool)
			for _, s := range r.tgwSlot {
				usedSlots[s] = true
			}
			for cand := 1; cand <= 250; cand++ {
				if usedSlots[cand] {
					continue
				}
				candCIDR := fmt.Sprintf("100.64.%d.0/24", cand)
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
				return fmt.Errorf("transit gateway CIDR pool exhausted (100.64.1.0/24–100.64.250.0/24)")
			}
			r.tgwSlot[slotKey] = slot
		}
		r.mu.Unlock()

		tgwCIDR := fmt.Sprintf("100.64.%d.0/24", slot)

		var tgwAtts []ec2cp.TransitGatewayVpcAttachment
		for _, a := range atts {
			if a.TransitGatewayID == tgw.ID && a.State == "available" {
				tgwAtts = append(tgwAtts, a)
			}
		}
		if len(tgwAtts) == 0 {
			r.mu.Lock()
			prevConn := r.tgwConnected[slotKey]
			delete(r.tgwConnected, slotKey)
			delete(r.tgwSlot, slotKey)
			attPrefix := slotKey + "|"
			for k := range r.tgwAttIP {
				if strings.HasPrefix(k, attPrefix) {
					delete(r.tgwAttIP, k)
				}
			}
			r.mu.Unlock()
			for routerName := range prevConn {
				_ = r.docker.DisconnectNetwork(ctx, tgwNet, routerName)
			}
			_ = r.docker.RemoveNetwork(ctx, tgwNet)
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
		activeAttIDs := make(map[string]bool, len(tgwAtts))
		for _, att := range tgwAtts {
			activeAttIDs[att.ID] = true
		}

		// Disconnect removed attachments BEFORE freeing their IPs for reuse.
		var toDisconnect []string
		r.mu.Lock()
		prevConn := r.tgwConnected[slotKey]
		nextConn := make(map[string]string, len(tgwAtts))
		for routerName, attID := range prevConn {
			if !activeAttIDs[attID] {
				toDisconnect = append(toDisconnect, routerName)
			} else {
				nextConn[routerName] = attID
			}
		}
		r.mu.Unlock()
		for _, routerName := range toDisconnect {
			_ = r.docker.DisconnectNetwork(ctx, tgwNet, routerName)
		}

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
		for _, att := range tgwAtts {
			if rn := r.routerByVPC[sessionID+"|"+att.VpcID]; rn != "" {
				nextConn[rn] = att.ID
			}
		}
		r.tgwConnected[slotKey] = nextConn
		r.mu.Unlock()

		for _, att := range tgwAtts {
			ip := attIP[att.ID]
			if ip == "" {
				continue
			}
			routerName := r.RouterForVPCSession(sessionID, att.VpcID)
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
				// Support 0.0.0.0/0 via Linux policy routing table 100 so vpc-router's main default route is never clobbered.
				if rr.DestinationCidrBlock == "0.0.0.0/0" {
					targetHop := ""
					if rr.State == "blackhole" {
						targetHop = "blackhole"
					} else if rr.State == "active" && rr.AttachmentID != "" && rr.AttachmentID != srcAtt.ID {
						if pip := attIP[rr.AttachmentID]; pip != "" {
							if _, err := netip.ParseAddr(pip); err == nil {
								targetHop = pip
							}
						}
					}
					if targetHop == "" {
						continue
					}
					for _, sub := range subnets {
						if sub.VpcID != srcAtt.VpcID || ec2cp.ValidateCIDR(sub.CidrBlock) != nil {
							continue
						}
						eff := effectiveRouteTableForSubnet(srcAtt.VpcID, sub.ID, rtbs)
						if eff == nil {
							continue
						}
						for _, vr := range eff.Routes {
							if vr.TransitGatewayID == tgw.ID && vr.DestinationCidrBlock == "0.0.0.0/0" {
								if desiredPolicyByVPC[srcAtt.VpcID] == nil {
									desiredPolicyByVPC[srcAtt.VpcID] = make(map[string]string)
								}
								desiredPolicyByVPC[srcAtt.VpcID][sub.CidrBlock] = targetHop
								break
							}
						}
					}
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

	// Clean up deleted TGWs for this session.
	var staleTGWs []string
	r.mu.Lock()
	for k := range r.tgwSlot {
		if strings.HasPrefix(k, prefix) && !activeSlotKeys[k] {
			staleTGWs = append(staleTGWs, k)
		}
	}
	for _, sk := range staleTGWs {
		tgwID := strings.TrimPrefix(sk, prefix)
		prevConn := r.tgwConnected[sk]
		delete(r.tgwConnected, sk)
		delete(r.tgwSlot, sk)
		attPrefix := sk + "|"
		for ak := range r.tgwAttIP {
			if strings.HasPrefix(ak, attPrefix) {
				delete(r.tgwAttIP, ak)
			}
		}
		tgwNet := fmt.Sprintf("aws-arena-tgw-%s-%s", sessionID, tgwID)
		r.mu.Unlock()
		for routerName := range prevConn {
			_ = r.docker.DisconnectNetwork(ctx, tgwNet, routerName)
		}
		_ = r.docker.RemoveNetwork(ctx, tgwNet)
		r.mu.Lock()
	}
	r.mu.Unlock()

	// Reconcile pushed routes (delete removed/blackholed CIDRs, replace active routes).
	seenVPCs := make(map[string]bool)
	for vpcID := range desiredByVPC {
		seenVPCs[vpcID] = true
	}
	for vpcID := range desiredPolicyByVPC {
		seenVPCs[vpcID] = true
	}
	r.mu.RLock()
	for k := range r.tgwRoutesByVPC {
		if strings.HasPrefix(k, prefix) {
			seenVPCs[strings.TrimPrefix(k, prefix)] = true
		}
	}
	for k := range r.tgwPolicyRulesByVPC {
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
		desired := desiredByVPC[vpcID]
		desiredPolicy := desiredPolicyByVPC[vpcID]
		r.mu.RLock()
		prev := r.tgwRoutesByVPC[key]
		prevPolicy := r.tgwPolicyRulesByVPC[key]
		prevTables := r.tgwPolicyTablesByVPC[key]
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

		// Policy routing per distinct next-hop table (100, 101, ...) for TGW 0.0.0.0/0 routes.
		// pref 100 keeps all non-default routes (VPC local, peering, specific TGW) in main via suppress_prefixlength 0.
		for oldSub := range prevPolicy {
			if _, stillWanted := desiredPolicy[oldSub]; !stillWanted && ec2cp.ValidateCIDR(oldSub) == nil {
				cmds = append(cmds, fmt.Sprintf("ip rule del pref 100 from %s 2>/dev/null || true", oldSub))
				cmds = append(cmds, fmt.Sprintf("ip rule del pref 200 from %s 2>/dev/null || true", oldSub))
			}
		}
		nextPolicySet := make(map[string]bool, len(desiredPolicy))
		nextTables := make(map[int]bool)
		if len(desiredPolicy) > 0 {
			hopSet := make(map[string]bool)
			for _, hop := range desiredPolicy {
				hopSet[hop] = true
			}
			hops := make([]string, 0, len(hopSet))
			for h := range hopSet {
				hops = append(hops, h)
			}
			sort.Strings(hops)
			tableByHop := make(map[string]int, len(hops))
			for i, h := range hops {
				tid := 100 + i
				tableByHop[h] = tid
				nextTables[tid] = true
				if h == "blackhole" {
					cmds = append(cmds, fmt.Sprintf("ip route replace blackhole default table %d", tid))
				} else {
					cmds = append(cmds, fmt.Sprintf("ip route replace default via %s table %d", h, tid))
				}
			}

			subCIDRs := make([]string, 0, len(desiredPolicy))
			for sc := range desiredPolicy {
				subCIDRs = append(subCIDRs, sc)
			}
			sort.Strings(subCIDRs)
			for _, sc := range subCIDRs {
				tid := tableByHop[desiredPolicy[sc]]
				cmds = append(cmds, fmt.Sprintf("ip rule del pref 100 from %s 2>/dev/null || true", sc))
				cmds = append(cmds, fmt.Sprintf("ip rule del pref 200 from %s 2>/dev/null || true", sc))
				cmds = append(cmds, fmt.Sprintf("ip rule add pref 100 from %s lookup main suppress_prefixlength 0", sc))
				cmds = append(cmds, fmt.Sprintf("ip rule add pref 200 from %s lookup %d", sc, tid))
				nextPolicySet[sc] = true
			}
		}
		staleTableIDs := make([]int, 0)
		for oldTID := range prevTables {
			if !nextTables[oldTID] {
				staleTableIDs = append(staleTableIDs, oldTID)
			}
		}
		sort.Ints(staleTableIDs)
		for _, oldTID := range staleTableIDs {
			cmds = append(cmds, fmt.Sprintf("ip route del default table %d 2>/dev/null || true", oldTID))
		}

		ok := true
		if len(cmds) > 0 {
			_, _, code, err := r.docker.Exec(ctx, routerName, []string{"bash", "-c", strings.Join(cmds, "\n")})
			if err != nil || code != 0 {
				ok = false
			}
		}
		if !ok {
			continue
		}
		r.mu.Lock()
		if len(nextSet) == 0 {
			delete(r.tgwRoutesByVPC, key)
		} else {
			r.tgwRoutesByVPC[key] = nextSet
		}
		if len(nextPolicySet) == 0 {
			delete(r.tgwPolicyRulesByVPC, key)
		} else {
			r.tgwPolicyRulesByVPC[key] = nextPolicySet
		}
		if len(nextTables) == 0 {
			delete(r.tgwPolicyTablesByVPC, key)
		} else {
			r.tgwPolicyTablesByVPC[key] = nextTables
		}
		r.mu.Unlock()
	}
	_ = vpcByID
	r.reconcileTGWPeerings(ctx, sessionID, tgws, atts, tgwRTBs, labels)
	return nil
}

func (r *Reconciler) reconcileTGWPeerings(
	ctx context.Context,
	sessionID string,
	tgws []ec2cp.TransitGateway,
	atts []ec2cp.TransitGatewayVpcAttachment,
	tgwRTBs []ec2cp.TransitGatewayRouteTable,
	labels map[string]string,
) {
	if r.store == nil || r.docker == nil {
		return
	}
	peers, _ := ec2cp.ListTyped[ec2cp.TransitGatewayPeeringAttachment](ctx, r.store, sessionID, "tgw_peer")
	if len(peers) == 0 {
		return
	}
	attByTGW := map[string][]string{}
	for _, a := range atts {
		if a.State == "available" {
			attByTGW[a.TransitGatewayID] = append(attByTGW[a.TransitGatewayID], a.VpcID)
		}
	}
	for _, pa := range peers {
		if pa.State != "available" {
			continue
		}
		// Deterministic /24 subnet in 100.65.x.0/24 per peering attachment so both TGW sides share L3 reachability.
		sum := sha256.Sum256([]byte(sessionID + "|" + pa.ID))
		octet := int(sum[0])
		if octet == 0 {
			octet = 1
		}
		peerCIDR := fmt.Sprintf("100.65.%d.0/24", octet)
		peerNet := fmt.Sprintf("aws-arena-tgw-peer-%s-%s", sessionID, pa.ID)
		_, _ = r.docker.EnsureNetwork(ctx, peerNet, peerCIDR, true, labels)

		reqVPCs := append([]string(nil), attByTGW[pa.RequesterTGWID]...)
		accVPCs := append([]string(nil), attByTGW[pa.AccepterTGWID]...)
		sort.Strings(reqVPCs)
		sort.Strings(accVPCs)

		peerIPByVPC := map[string]string{}
		nextHost := 10
		for _, vpcID := range reqVPCs {
			ip := fmt.Sprintf("100.65.%d.%d", octet, nextHost)
			nextHost++
			peerIPByVPC[vpcID] = ip
			_ = r.docker.ConnectNetwork(ctx, peerNet, fmt.Sprintf("aws-arena-router-%s-%s", sessionID, vpcID), ip)
		}
		for _, vpcID := range accVPCs {
			ip := fmt.Sprintf("100.65.%d.%d", octet, nextHost)
			nextHost++
			peerIPByVPC[vpcID] = ip
			_ = r.docker.ConnectNetwork(ctx, peerNet, fmt.Sprintf("aws-arena-router-%s-%s", sessionID, vpcID), ip)
		}

		// Install explicit ip route replace <cidr> via <remoteRouterIP> for active static routes targeting this peering attachment.
		for _, rt := range tgwRTBs {
			for _, sr := range rt.StaticRoutes {
				if sr.AttachmentID != pa.ID || sr.State != "active" || ec2cp.ValidateCIDR(sr.DestinationCidrBlock) != nil {
					continue
				}
				var localVPCs, remoteVPCs []string
				switch rt.TransitGatewayID {
				case pa.RequesterTGWID:
					localVPCs, remoteVPCs = reqVPCs, accVPCs
				case pa.AccepterTGWID:
					localVPCs, remoteVPCs = accVPCs, reqVPCs
				default:
					continue
				}
				if len(remoteVPCs) == 0 {
					continue
				}
				nextHop := peerIPByVPC[remoteVPCs[0]]
				if nextHop == "" {
					continue
				}
				for _, vpcID := range localVPCs {
					router := fmt.Sprintf("aws-arena-router-%s-%s", sessionID, vpcID)
					_, _, _, _ = r.docker.Exec(ctx, router, []string{"bash", "-c", fmt.Sprintf("ip route replace %s via %s", sr.DestinationCidrBlock, nextHop)})
				}
			}
		}
	}
}
