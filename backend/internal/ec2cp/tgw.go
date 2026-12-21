package ec2cp

import (
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func formatTGWXML(t TransitGateway) string {
	return fmt.Sprintf(
		`<item><transitGatewayId>%s</transitGatewayId><ownerId>%s</ownerId><state>%s</state><description>%s</description><creationTime>%s</creationTime><options><amazonSideAsn>%d</amazonSideAsn><autoAcceptSharedAttachments>%s</autoAcceptSharedAttachments><defaultRouteTableAssociation>%s</defaultRouteTableAssociation><associationDefaultRouteTableId>%s</associationDefaultRouteTableId><defaultRouteTablePropagation>%s</defaultRouteTablePropagation><propagationDefaultRouteTableId>%s</propagationDefaultRouteTableId></options>%s</item>`,
		xmlEsc(t.ID), xmlEsc(t.AccountID), xmlEsc(t.State), xmlEsc(t.Description), xmlEsc(t.CreatedAt),
		t.AmazonSideAsn, xmlEsc(t.AutoAcceptSharedAttachments),
		xmlEsc(t.DefaultRouteTableAssociation), xmlEsc(t.AssociationDefaultRouteTableID),
		xmlEsc(t.DefaultRouteTablePropagation), xmlEsc(t.PropagationDefaultRouteTableID),
		formatTagSet(t.Tags),
	)
}

func formatTGWAttachmentXML(a TransitGatewayVpcAttachment) string {
	var subs strings.Builder
	for _, sub := range a.SubnetIDs {
		fmt.Fprintf(&subs, `<item>%s</item>`, xmlEsc(sub))
	}
	return fmt.Sprintf(
		`<item><transitGatewayAttachmentId>%s</transitGatewayAttachmentId><transitGatewayId>%s</transitGatewayId><vpcId>%s</vpcId><vpcOwnerId>%s</vpcOwnerId><state>%s</state><subnetIds>%s</subnetIds><creationTime>%s</creationTime>%s</item>`,
		xmlEsc(a.ID), xmlEsc(a.TransitGatewayID), xmlEsc(a.VpcID), xmlEsc(a.AccountID), xmlEsc(a.State), subs.String(), xmlEsc(a.CreatedAt), formatTagSet(a.Tags),
	)
}

func formatTGWRTBXML(rt TransitGatewayRouteTable) string {
	return fmt.Sprintf(
		`<item><transitGatewayRouteTableId>%s</transitGatewayRouteTableId><transitGatewayId>%s</transitGatewayId><state>%s</state><defaultAssociationRouteTable>%t</defaultAssociationRouteTable><defaultPropagationRouteTable>%t</defaultPropagationRouteTable><creationTime>%s</creationTime>%s</item>`,
		xmlEsc(rt.ID), xmlEsc(rt.TransitGatewayID), xmlEsc(rt.State), rt.DefaultAssociationRouteTable, rt.DefaultPropagationRouteTable, xmlEsc(rt.CreatedAt), formatTagSet(rt.Tags),
	)
}

func (s *Service) handleTransitGateway(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	f := r.Form
	now := time.Now().UTC().Format(time.RFC3339)

	s.mu.Lock()
	defer s.mu.Unlock()

	switch p.Operation {
	case "CreateTransitGateway":
		asn := int64(64512)
		if raw := f.Get("Options.AmazonSideAsn"); raw != "" {
			if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
				asn = n
			}
		}
		autoAccept := f.Get("Options.AutoAcceptSharedAttachments")
		if autoAccept == "" {
			autoAccept = "disable"
		}
		defAssoc := f.Get("Options.DefaultRouteTableAssociation")
		if defAssoc == "" {
			defAssoc = "enable"
		}
		defProp := f.Get("Options.DefaultRouteTablePropagation")
		if defProp == "" {
			defProp = "enable"
		}
		tgw := TransitGateway{
			ID:                           newID("tgw"),
			AccountID:                    acct,
			Region:                       reg,
			Description:                  f.Get("Description"),
			AmazonSideAsn:                asn,
			State:                        "available",
			AutoAcceptSharedAttachments:  autoAccept,
			DefaultRouteTableAssociation: defAssoc,
			DefaultRouteTablePropagation: defProp,
			Tags:                         parseTagSpecs(f),
			CreatedAt:                    now,
		}
		if defAssoc == "enable" || defProp == "enable" {
			rtb := TransitGatewayRouteTable{
				ID:                           newID("tgw-rtb"),
				TransitGatewayID:             tgw.ID,
				AccountID:                    acct,
				Region:                       reg,
				DefaultAssociationRouteTable: defAssoc == "enable",
				DefaultPropagationRouteTable: defProp == "enable",
				State:                        "available",
				CreatedAt:                    now,
			}
			if defAssoc == "enable" {
				tgw.AssociationDefaultRouteTableID = rtb.ID
			}
			if defProp == "enable" {
				tgw.PropagationDefaultRouteTableID = rtb.ID
			}
			_ = s.store.Put(ctx, sid, acct, reg, "tgw_rtb", rtb.ID, rtb)
		}
		_ = s.store.Put(ctx, sid, acct, reg, "tgw", tgw.ID, tgw)
		s.emit(sid, "tgw", tgw.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateTransitGatewayResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGateway>%s</transitGateway></CreateTransitGatewayResponse>`,
			strings.TrimSuffix(strings.TrimPrefix(formatTGWXML(tgw), "<item>"), "</item>")))
		return true

	case "DescribeTransitGateways":
		ids := parseListParam(f, "TransitGatewayIds")
		filters := parseEC2Filters(f)
		all, _ := ListTypedByAccount[TransitGateway](ctx, s.store, sid, acct, "tgw")
		if r := s.ramResolver(); r != nil {
			seen := make(map[string]bool, len(all))
			for _, t := range all {
				seen[t.ID] = true
			}
			for _, arn := range r.SharedResourceARNs(ctx, sid, acct, reg, "transit-gateway") {
				if idx := strings.LastIndex(arn, "/"); idx >= 0 {
					id := arn[idx+1:]
					if seen[id] {
						continue
					}
					var sharedTGW TransitGateway
					if ok, _ := s.store.Get(ctx, sid, "tgw", id, &sharedTGW); ok && sharedTGW.State != "deleted" {
						seen[id] = true
						all = append(all, sharedTGW)
					}
				}
			}
		}
		matched := make([]TransitGateway, 0, len(all))
		for _, t := range all {
			if reg != "" && t.Region != "" && t.Region != reg {
				continue
			}
			if len(ids) > 0 && !slices.Contains(ids, t.ID) {
				continue
			}
			if !matchFilter(filters, "state", t.State) ||
				!matchFilter(filters, "transit-gateway-id", t.ID) ||
				!matchTagFilters(filters, t.Tags) {
				continue
			}
			matched = append(matched, t)
		}
		sort.Slice(matched, func(i, j int) bool { return matched[i].ID < matched[j].ID })
		page, nextTok, err := paginateSlice(matched, f, 100, 1000)
		if err != nil {
			writePaginationError(w, err)
			return true
		}
		var items strings.Builder
		for _, t := range page {
			items.WriteString(formatTGWXML(t))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeTransitGatewaysResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGatewaySet>%s</transitGatewaySet>%s</DescribeTransitGatewaysResponse>`, items.String(), nextTokenXML(nextTok)))
		return true

	case "DeleteTransitGateway":
		id := f.Get("TransitGatewayId")
		var tgw TransitGateway
		if ok, _ := s.store.Get(ctx, sid, "tgw", id, &tgw); !ok || !ownsAccount(tgw.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayID.NotFound", "transit gateway not found: "+id)
			return true
		}
		atts, _ := ListTyped[TransitGatewayVpcAttachment](ctx, s.store, sid, "tgw_attach")
		for _, a := range atts {
			if a.TransitGatewayID == id && a.State == "available" {
				writeEC2Error(w, http.StatusBadRequest, "IncorrectState", "transit gateway has active VPC attachments: "+a.ID)
				return true
			}
		}
		rtbs, _ := ListTypedByAccount[TransitGatewayRouteTable](ctx, s.store, sid, acct, "tgw_rtb")
		for _, rt := range rtbs {
			if rt.TransitGatewayID == id {
				_ = s.store.Delete(ctx, sid, "tgw_rtb", rt.ID)
			}
		}
		_ = s.store.Delete(ctx, sid, "tgw", id)
		s.emit(sid, "tgw", id)
		tgw.State = "deleted"
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DeleteTransitGatewayResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGateway>%s</transitGateway></DeleteTransitGatewayResponse>`,
			strings.TrimSuffix(strings.TrimPrefix(formatTGWXML(tgw), "<item>"), "</item>")))
		return true

	case "CreateTransitGatewayVpcAttachment":
		tgwID := f.Get("TransitGatewayId")
		vpcID := f.Get("VpcId")
		subIDs := parseListParams(f, "SubnetIds")
		if len(subIDs) == 0 {
			writeEC2Error(w, http.StatusBadRequest, "MissingParameter", "SubnetIds is required")
			return true
		}
		var tgw TransitGateway
		if ok, _ := s.store.Get(ctx, sid, "tgw", tgwID, &tgw); !ok || (!ownsAccount(tgw.AccountID, acct) && !s.isResourceSharedWith(ctx, sid, ec2ARN(tgw.Region, tgw.AccountID, "transit-gateway", tgw.ID), acct)) || (reg != "" && tgw.Region != "" && tgw.Region != reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayID.NotFound", "transit gateway not found: "+tgwID)
			return true
		}
		var v VPC
		if ok, _ := s.store.Get(ctx, sid, "vpc", vpcID, &v); !ok || !ownsAccount(v.AccountID, acct) || (reg != "" && v.Region != "" && v.Region != reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpcID.NotFound", "vpc not found: "+vpcID)
			return true
		}
		existingAtts, _ := ListTypedByAccount[TransitGatewayVpcAttachment](ctx, s.store, sid, acct, "tgw_attach")
		for _, ea := range existingAtts {
			if ea.TransitGatewayID == tgwID && ea.VpcID == vpcID && ea.State == "available" {
				writeEC2Error(w, http.StatusBadRequest, "DuplicateTransitGatewayAttachment", "VPC is already attached to this transit gateway: "+ea.ID)
				return true
			}
		}
		for _, subID := range subIDs {
			var sub Subnet
			if ok, _ := s.store.Get(ctx, sid, "subnet", subID, &sub); !ok || sub.VpcID != vpcID || !ownsAccount(sub.AccountID, acct) || (reg != "" && sub.Region != "" && sub.Region != reg) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidSubnetID.NotFound", "subnet not found in VPC: "+subID)
				return true
			}
		}
		att := TransitGatewayVpcAttachment{
			ID:               newID("tgw-attach"),
			TransitGatewayID: tgwID,
			VpcID:            vpcID,
			SubnetIDs:        subIDs,
			AccountID:        acct,
			Region:           reg,
			State:            "available",
			Tags:             parseTagSpecs(f),
			CreatedAt:        now,
		}
		if tgw.AssociationDefaultRouteTableID != "" {
			var rtb TransitGatewayRouteTable
			if ok, _ := s.store.Get(ctx, sid, "tgw_rtb", tgw.AssociationDefaultRouteTableID, &rtb); ok {
				if !slices.Contains(rtb.AssociatedAttachmentIDs, att.ID) {
					rtb.AssociatedAttachmentIDs = append(rtb.AssociatedAttachmentIDs, att.ID)
				}
				att.AssociationRouteTableID = rtb.ID
				rtbOwner := rtb.AccountID
				if rtbOwner == "" {
					rtbOwner = acct
				}
				_ = s.store.Put(ctx, sid, rtbOwner, reg, "tgw_rtb", rtb.ID, rtb)
			}
		}
		if tgw.PropagationDefaultRouteTableID != "" {
			var rtb TransitGatewayRouteTable
			if ok, _ := s.store.Get(ctx, sid, "tgw_rtb", tgw.PropagationDefaultRouteTableID, &rtb); ok {
				if !slices.Contains(rtb.PropagatedAttachmentIDs, att.ID) {
					rtb.PropagatedAttachmentIDs = append(rtb.PropagatedAttachmentIDs, att.ID)
					rtbOwner := rtb.AccountID
					if rtbOwner == "" {
						rtbOwner = acct
					}
					_ = s.store.Put(ctx, sid, rtbOwner, reg, "tgw_rtb", rtb.ID, rtb)
				}
			}
		}
		_ = s.store.Put(ctx, sid, acct, reg, "tgw_attach", att.ID, att)
		s.emit(sid, "tgw_attach", att.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateTransitGatewayVpcAttachmentResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGatewayVpcAttachment>%s</transitGatewayVpcAttachment></CreateTransitGatewayVpcAttachmentResponse>`,
			strings.TrimSuffix(strings.TrimPrefix(formatTGWAttachmentXML(att), "<item>"), "</item>")))
		return true

	case "DescribeTransitGatewayVpcAttachments":
		ids := parseListParam(f, "TransitGatewayAttachmentIds")
		filters := parseEC2Filters(f)
		all, _ := ListTypedByAccount[TransitGatewayVpcAttachment](ctx, s.store, sid, acct, "tgw_attach")
		// Also expose cross-account attachments targeting TGWs owned by acct.
		if allTGWs, _ := ListTypedByAccount[TransitGateway](ctx, s.store, sid, acct, "tgw"); len(allTGWs) > 0 {
			ownedTGWs := make(map[string]bool, len(allTGWs))
			for _, t := range allTGWs {
				ownedTGWs[t.ID] = true
			}
			seen := make(map[string]bool, len(all))
			for _, a := range all {
				seen[a.ID] = true
			}
			if every, err := ListTyped[TransitGatewayVpcAttachment](ctx, s.store, sid, "tgw_attach"); err == nil {
				for _, a := range every {
					if !seen[a.ID] && ownedTGWs[a.TransitGatewayID] {
						seen[a.ID] = true
						all = append(all, a)
					}
				}
			}
		}
		matched := make([]TransitGatewayVpcAttachment, 0, len(all))
		for _, a := range all {
			if reg != "" && a.Region != "" && a.Region != reg {
				continue
			}
			if len(ids) > 0 && !slices.Contains(ids, a.ID) {
				continue
			}
			if !matchFilter(filters, "state", a.State) ||
				!matchFilter(filters, "transit-gateway-id", a.TransitGatewayID) ||
				!matchFilter(filters, "vpc-id", a.VpcID) ||
				!matchTagFilters(filters, a.Tags) {
				continue
			}
			matched = append(matched, a)
		}
		sort.Slice(matched, func(i, j int) bool { return matched[i].ID < matched[j].ID })
		page, nextTok, err := paginateSlice(matched, f, 100, 1000)
		if err != nil {
			writePaginationError(w, err)
			return true
		}
		var items strings.Builder
		for _, a := range page {
			items.WriteString(formatTGWAttachmentXML(a))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeTransitGatewayVpcAttachmentsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGatewayVpcAttachments>%s</transitGatewayVpcAttachments>%s</DescribeTransitGatewayVpcAttachmentsResponse>`, items.String(), nextTokenXML(nextTok)))
		return true

	case "DeleteTransitGatewayVpcAttachment":
		id := f.Get("TransitGatewayAttachmentId")
		var att TransitGatewayVpcAttachment
		if ok, _ := s.store.Get(ctx, sid, "tgw_attach", id, &att); !ok || !ownsAccount(att.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayAttachmentID.NotFound", "attachment not found: "+id)
			return true
		}
		rtbs, _ := ListTyped[TransitGatewayRouteTable](ctx, s.store, sid, "tgw_rtb")
		for _, rt := range rtbs {
			if rt.TransitGatewayID != att.TransitGatewayID {
				continue
			}
			changed := false
			nextA := make([]string, 0, len(rt.AssociatedAttachmentIDs))
			for _, x := range rt.AssociatedAttachmentIDs {
				if x == id {
					changed = true
					continue
				}
				nextA = append(nextA, x)
			}
			nextP := make([]string, 0, len(rt.PropagatedAttachmentIDs))
			for _, x := range rt.PropagatedAttachmentIDs {
				if x == id {
					changed = true
					continue
				}
				nextP = append(nextP, x)
			}
			nextS := make([]TransitGatewayRoute, 0, len(rt.StaticRoutes))
			for _, sr := range rt.StaticRoutes {
				if sr.AttachmentID == id {
					changed = true
					continue
				}
				nextS = append(nextS, sr)
			}
			if changed {
				rt.AssociatedAttachmentIDs = nextA
				rt.PropagatedAttachmentIDs = nextP
				rt.StaticRoutes = nextS
				rtbOwner := rt.AccountID
				if rtbOwner == "" {
					rtbOwner = acct
				}
				_ = s.store.Put(ctx, sid, rtbOwner, reg, "tgw_rtb", rt.ID, rt)
			}
		}
		_ = s.store.Delete(ctx, sid, "tgw_attach", id)
		s.emit(sid, "tgw_attach", id)
		att.State = "deleted"
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DeleteTransitGatewayVpcAttachmentResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGatewayVpcAttachment>%s</transitGatewayVpcAttachment></DeleteTransitGatewayVpcAttachmentResponse>`,
			strings.TrimSuffix(strings.TrimPrefix(formatTGWAttachmentXML(att), "<item>"), "</item>")))
		return true

	case "CreateTransitGatewayRouteTable":
		tgwID := f.Get("TransitGatewayId")
		var tgw TransitGateway
		if ok, _ := s.store.Get(ctx, sid, "tgw", tgwID, &tgw); !ok || !ownsAccount(tgw.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayID.NotFound", "transit gateway not found: "+tgwID)
			return true
		}
		rtb := TransitGatewayRouteTable{
			ID:               newID("tgw-rtb"),
			TransitGatewayID: tgwID,
			AccountID:        acct,
			Region:           reg,
			State:            "available",
			Tags:             parseTagSpecs(f),
			CreatedAt:        now,
		}
		_ = s.store.Put(ctx, sid, acct, reg, "tgw_rtb", rtb.ID, rtb)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateTransitGatewayRouteTableResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGatewayRouteTable>%s</transitGatewayRouteTable></CreateTransitGatewayRouteTableResponse>`,
			strings.TrimSuffix(strings.TrimPrefix(formatTGWRTBXML(rtb), "<item>"), "</item>")))
		return true

	case "DescribeTransitGatewayRouteTables":
		ids := parseListParam(f, "TransitGatewayRouteTableIds")
		filters := parseEC2Filters(f)
		all, _ := ListTypedByAccount[TransitGatewayRouteTable](ctx, s.store, sid, acct, "tgw_rtb")
		matched := make([]TransitGatewayRouteTable, 0, len(all))
		for _, rt := range all {
			if reg != "" && rt.Region != "" && rt.Region != reg {
				continue
			}
			if len(ids) > 0 && !slices.Contains(ids, rt.ID) {
				continue
			}
			if !matchFilter(filters, "state", rt.State) ||
				!matchFilter(filters, "transit-gateway-id", rt.TransitGatewayID) ||
				!matchTagFilters(filters, rt.Tags) {
				continue
			}
			matched = append(matched, rt)
		}
		sort.Slice(matched, func(i, j int) bool { return matched[i].ID < matched[j].ID })
		page, nextTok, err := paginateSlice(matched, f, 100, 1000)
		if err != nil {
			writePaginationError(w, err)
			return true
		}
		var items strings.Builder
		for _, rt := range page {
			items.WriteString(formatTGWRTBXML(rt))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeTransitGatewayRouteTablesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGatewayRouteTables>%s</transitGatewayRouteTables>%s</DescribeTransitGatewayRouteTablesResponse>`, items.String(), nextTokenXML(nextTok)))
		return true

	case "DeleteTransitGatewayRouteTable":
		id := f.Get("TransitGatewayRouteTableId")
		var rt TransitGatewayRouteTable
		if ok, _ := s.store.Get(ctx, sid, "tgw_rtb", id, &rt); !ok || !ownsAccount(rt.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayRouteTableID.NotFound", "tgw route table not found: "+id)
			return true
		}
		if rt.DefaultAssociationRouteTable || rt.DefaultPropagationRouteTable || len(rt.AssociatedAttachmentIDs) > 0 {
			writeEC2Error(w, http.StatusBadRequest, "IncorrectState", "cannot delete default or associated TGW route table")
			return true
		}
		_ = s.store.Delete(ctx, sid, "tgw_rtb", id)
		rt.State = "deleted"
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DeleteTransitGatewayRouteTableResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGatewayRouteTable>%s</transitGatewayRouteTable></DeleteTransitGatewayRouteTableResponse>`,
			strings.TrimSuffix(strings.TrimPrefix(formatTGWRTBXML(rt), "<item>"), "</item>")))
		return true

	case "AssociateTransitGatewayRouteTable":
		rtbID := f.Get("TransitGatewayRouteTableId")
		attID := f.Get("TransitGatewayAttachmentId")
		var rt TransitGatewayRouteTable
		if ok, _ := s.store.Get(ctx, sid, "tgw_rtb", rtbID, &rt); !ok || !ownsAccount(rt.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayRouteTableID.NotFound", "tgw route table not found: "+rtbID)
			return true
		}
		var att TransitGatewayVpcAttachment
		if ok, _ := s.store.Get(ctx, sid, "tgw_attach", attID, &att); !ok || att.TransitGatewayID != rt.TransitGatewayID || !ownsAccount(att.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayAttachmentID.NotFound", "attachment not found: "+attID)
			return true
		}
		if att.AssociationRouteTableID != "" && att.AssociationRouteTableID != rtbID {
			writeEC2Error(w, http.StatusBadRequest, "Resource.AlreadyAssociated", "attachment already associated with "+att.AssociationRouteTableID)
			return true
		}
		if !slices.Contains(rt.AssociatedAttachmentIDs, attID) {
			rt.AssociatedAttachmentIDs = append(rt.AssociatedAttachmentIDs, attID)
			_ = s.store.Put(ctx, sid, acct, reg, "tgw_rtb", rt.ID, rt)
		}
		att.AssociationRouteTableID = rtbID
		_ = s.store.Put(ctx, sid, acct, reg, "tgw_attach", att.ID, att)
		s.emit(sid, "tgw_rtb", rt.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<AssociateTransitGatewayRouteTableResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><association><transitGatewayRouteTableId>%s</transitGatewayRouteTableId><transitGatewayAttachmentId>%s</transitGatewayAttachmentId><resourceId>%s</resourceId><resourceType>vpc</resourceType><state>associated</state></association></AssociateTransitGatewayRouteTableResponse>`,
			xmlEsc(rtbID), xmlEsc(attID), xmlEsc(att.VpcID)))
		return true

	case "DisassociateTransitGatewayRouteTable":
		rtbID := f.Get("TransitGatewayRouteTableId")
		attID := f.Get("TransitGatewayAttachmentId")
		var rt TransitGatewayRouteTable
		if ok, _ := s.store.Get(ctx, sid, "tgw_rtb", rtbID, &rt); !ok || !ownsAccount(rt.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayRouteTableID.NotFound", "tgw route table not found: "+rtbID)
			return true
		}
		next := make([]string, 0, len(rt.AssociatedAttachmentIDs))
		for _, x := range rt.AssociatedAttachmentIDs {
			if x != attID {
				next = append(next, x)
			}
		}
		rt.AssociatedAttachmentIDs = next
		_ = s.store.Put(ctx, sid, acct, reg, "tgw_rtb", rt.ID, rt)
		var att TransitGatewayVpcAttachment
		if ok, _ := s.store.Get(ctx, sid, "tgw_attach", attID, &att); ok && att.AssociationRouteTableID == rtbID {
			att.AssociationRouteTableID = ""
			_ = s.store.Put(ctx, sid, acct, reg, "tgw_attach", att.ID, att)
		}
		s.emit(sid, "tgw_rtb", rt.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DisassociateTransitGatewayRouteTableResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><association><transitGatewayRouteTableId>%s</transitGatewayRouteTableId><transitGatewayAttachmentId>%s</transitGatewayAttachmentId><resourceId>%s</resourceId><resourceType>vpc</resourceType><state>disassociated</state></association></DisassociateTransitGatewayRouteTableResponse>`,
			xmlEsc(rtbID), xmlEsc(attID), xmlEsc(att.VpcID)))
		return true

	case "GetTransitGatewayRouteTableAssociations":
		rtbID := f.Get("TransitGatewayRouteTableId")
		var rt TransitGatewayRouteTable
		if ok, _ := s.store.Get(ctx, sid, "tgw_rtb", rtbID, &rt); !ok || !ownsAccount(rt.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayRouteTableID.NotFound", "tgw route table not found: "+rtbID)
			return true
		}
		var items strings.Builder
		for _, aid := range rt.AssociatedAttachmentIDs {
			var att TransitGatewayVpcAttachment
			if ok, _ := s.store.Get(ctx, sid, "tgw_attach", aid, &att); !ok || !ownsAccount(att.AccountID, acct) {
				continue
			}
			fmt.Fprintf(&items, `<item><transitGatewayAttachmentId>%s</transitGatewayAttachmentId><resourceId>%s</resourceId><resourceType>vpc</resourceType><state>associated</state></item>`, xmlEsc(aid), xmlEsc(att.VpcID))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<GetTransitGatewayRouteTableAssociationsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><associations>%s</associations></GetTransitGatewayRouteTableAssociationsResponse>`, items.String()))
		return true

	case "EnableTransitGatewayRouteTablePropagation":
		rtbID := f.Get("TransitGatewayRouteTableId")
		attID := f.Get("TransitGatewayAttachmentId")
		var rt TransitGatewayRouteTable
		if ok, _ := s.store.Get(ctx, sid, "tgw_rtb", rtbID, &rt); !ok || !ownsAccount(rt.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayRouteTableID.NotFound", "tgw route table not found: "+rtbID)
			return true
		}
		var att TransitGatewayVpcAttachment
		if ok, _ := s.store.Get(ctx, sid, "tgw_attach", attID, &att); !ok || att.TransitGatewayID != rt.TransitGatewayID || !ownsAccount(att.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayAttachmentID.NotFound", "attachment not found: "+attID)
			return true
		}
		if !slices.Contains(rt.PropagatedAttachmentIDs, attID) {
			rt.PropagatedAttachmentIDs = append(rt.PropagatedAttachmentIDs, attID)
			_ = s.store.Put(ctx, sid, acct, reg, "tgw_rtb", rt.ID, rt)
		}
		s.emit(sid, "tgw_rtb", rt.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<EnableTransitGatewayRouteTablePropagationResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><propagation><transitGatewayAttachmentId>%s</transitGatewayAttachmentId><transitGatewayRouteTableId>%s</transitGatewayRouteTableId><resourceId>%s</resourceId><resourceType>vpc</resourceType><state>enabled</state></propagation></EnableTransitGatewayRouteTablePropagationResponse>`,
			xmlEsc(attID), xmlEsc(rtbID), xmlEsc(att.VpcID)))
		return true

	case "DisableTransitGatewayRouteTablePropagation":
		rtbID := f.Get("TransitGatewayRouteTableId")
		attID := f.Get("TransitGatewayAttachmentId")
		var rt TransitGatewayRouteTable
		if ok, _ := s.store.Get(ctx, sid, "tgw_rtb", rtbID, &rt); !ok || !ownsAccount(rt.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayRouteTableID.NotFound", "tgw route table not found: "+rtbID)
			return true
		}
		next := make([]string, 0, len(rt.PropagatedAttachmentIDs))
		for _, x := range rt.PropagatedAttachmentIDs {
			if x != attID {
				next = append(next, x)
			}
		}
		rt.PropagatedAttachmentIDs = next
		_ = s.store.Put(ctx, sid, acct, reg, "tgw_rtb", rt.ID, rt)
		var att TransitGatewayVpcAttachment
		if ok, _ := s.store.Get(ctx, sid, "tgw_attach", attID, &att); !ok || !ownsAccount(att.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayAttachmentID.NotFound", "attachment not found: "+attID)
			return true
		}
		s.emit(sid, "tgw_rtb", rt.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DisableTransitGatewayRouteTablePropagationResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><propagation><transitGatewayAttachmentId>%s</transitGatewayAttachmentId><transitGatewayRouteTableId>%s</transitGatewayRouteTableId><resourceId>%s</resourceId><resourceType>vpc</resourceType><state>disabled</state></propagation></DisableTransitGatewayRouteTablePropagationResponse>`,
			xmlEsc(attID), xmlEsc(rtbID), xmlEsc(att.VpcID)))
		return true

	case "GetTransitGatewayRouteTablePropagations":
		rtbID := f.Get("TransitGatewayRouteTableId")
		var rt TransitGatewayRouteTable
		if ok, _ := s.store.Get(ctx, sid, "tgw_rtb", rtbID, &rt); !ok || !ownsAccount(rt.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayRouteTableID.NotFound", "tgw route table not found: "+rtbID)
			return true
		}
		var items strings.Builder
		for _, aid := range rt.PropagatedAttachmentIDs {
			var att TransitGatewayVpcAttachment
			if ok, _ := s.store.Get(ctx, sid, "tgw_attach", aid, &att); !ok || !ownsAccount(att.AccountID, acct) {
				continue
			}
			fmt.Fprintf(&items, `<item><transitGatewayAttachmentId>%s</transitGatewayAttachmentId><resourceId>%s</resourceId><resourceType>vpc</resourceType><state>enabled</state></item>`, xmlEsc(aid), xmlEsc(att.VpcID))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<GetTransitGatewayRouteTablePropagationsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGatewayRouteTablePropagations>%s</transitGatewayRouteTablePropagations></GetTransitGatewayRouteTablePropagationsResponse>`, items.String()))
		return true

	case "CreateTransitGatewayRoute":
		rtbID := f.Get("TransitGatewayRouteTableId")
		dst := strings.TrimSpace(f.Get("DestinationCidrBlock"))
		pfx, err := netip.ParsePrefix(dst)
		if err != nil {
			writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", fmt.Sprintf("invalid CIDR %q: %v", dst, err))
			return true
		}
		dst = pfx.Masked().String()
		var rt TransitGatewayRouteTable
		if ok, _ := s.store.Get(ctx, sid, "tgw_rtb", rtbID, &rt); !ok || !ownsAccount(rt.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayRouteTableID.NotFound", "tgw route table not found: "+rtbID)
			return true
		}
		blackhole := strings.EqualFold(f.Get("Blackhole"), "true")
		attID := strings.TrimSpace(f.Get("TransitGatewayAttachmentId"))
		state := "active"
		if blackhole {
			state = "blackhole"
			attID = ""
		} else {
			var att TransitGatewayVpcAttachment
			if ok, _ := s.store.Get(ctx, sid, "tgw_attach", attID, &att); !ok || att.TransitGatewayID != rt.TransitGatewayID || !ownsAccount(att.AccountID, acct) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayAttachmentID.NotFound", "attachment not found: "+attID)
				return true
			}
		}
		nr := TransitGatewayRoute{DestinationCidrBlock: dst, AttachmentID: attID, Type: "static", State: state}
		replaced := false
		for i := range rt.StaticRoutes {
			if rt.StaticRoutes[i].DestinationCidrBlock == dst {
				rt.StaticRoutes[i] = nr
				replaced = true
				break
			}
		}
		if !replaced {
			rt.StaticRoutes = append(rt.StaticRoutes, nr)
		}
		_ = s.store.Put(ctx, sid, acct, reg, "tgw_rtb", rt.ID, rt)
		s.emit(sid, "tgw_rtb", rt.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateTransitGatewayRouteResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><route><destinationCidrBlock>%s</destinationCidrBlock><type>static</type><state>%s</state></route></CreateTransitGatewayRouteResponse>`, xmlEsc(dst), state))
		return true

	case "DeleteTransitGatewayRoute":
		rtbID := f.Get("TransitGatewayRouteTableId")
		dst := strings.TrimSpace(f.Get("DestinationCidrBlock"))
		if pfx, err := netip.ParsePrefix(dst); err == nil {
			dst = pfx.Masked().String()
		}
		var rt TransitGatewayRouteTable
		if ok, _ := s.store.Get(ctx, sid, "tgw_rtb", rtbID, &rt); !ok || !ownsAccount(rt.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayRouteTableID.NotFound", "tgw route table not found: "+rtbID)
			return true
		}
		next := make([]TransitGatewayRoute, 0, len(rt.StaticRoutes))
		for _, r := range rt.StaticRoutes {
			if r.DestinationCidrBlock != dst {
				next = append(next, r)
			}
		}
		rt.StaticRoutes = next
		_ = s.store.Put(ctx, sid, acct, reg, "tgw_rtb", rt.ID, rt)
		s.emit(sid, "tgw_rtb", rt.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DeleteTransitGatewayRouteResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><route><destinationCidrBlock>%s</destinationCidrBlock><state>deleted</state></route></DeleteTransitGatewayRouteResponse>`, xmlEsc(dst)))
		return true

	case "SearchTransitGatewayRoutes":
		rtbID := f.Get("TransitGatewayRouteTableId")
		var rt TransitGatewayRouteTable
		if ok, _ := s.store.Get(ctx, sid, "tgw_rtb", rtbID, &rt); !ok || !ownsAccount(rt.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayRouteTableID.NotFound", "tgw route table not found: "+rtbID)
			return true
		}
		merged := ResolveTGWRoutes(r.Context(), s.store, sid, rt)
		var items strings.Builder
		for _, mr := range merged {
			attXML := ""
			if mr.AttachmentID != "" {
				var att TransitGatewayVpcAttachment
				_, _ = s.store.Get(ctx, sid, "tgw_attach", mr.AttachmentID, &att)
				attXML = fmt.Sprintf(`<transitGatewayAttachments><item><transitGatewayAttachmentId>%s</transitGatewayAttachmentId><resourceId>%s</resourceId><resourceType>vpc</resourceType></item></transitGatewayAttachments>`, xmlEsc(mr.AttachmentID), xmlEsc(att.VpcID))
			}
			fmt.Fprintf(&items, `<item><destinationCidrBlock>%s</destinationCidrBlock>%s<type>%s</type><state>%s</state></item>`,
				xmlEsc(mr.DestinationCidrBlock), attXML, xmlEsc(mr.Type), xmlEsc(mr.State))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<SearchTransitGatewayRoutesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><routeSet>%s</routeSet><additionalRoutesAvailable>false</additionalRoutesAvailable></SearchTransitGatewayRoutesResponse>`, items.String()))
		return true

	case "ModifyTransitGateway":
		id := f.Get("TransitGatewayId")
		var tgw TransitGateway
		if ok, _ := s.store.Get(ctx, sid, "tgw", id, &tgw); !ok || !ownsAccount(tgw.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayID.NotFound", "transit gateway not found: "+id)
			return true
		}
		if d := f.Get("Description"); d != "" {
			tgw.Description = d
		}
		if v := f.Get("Options.AutoAcceptSharedAttachments"); v != "" {
			tgw.AutoAcceptSharedAttachments = v
		}
		if v := f.Get("Options.DefaultRouteTableAssociation"); v != "" {
			tgw.DefaultRouteTableAssociation = v
		}
		if v := f.Get("Options.DefaultRouteTablePropagation"); v != "" {
			tgw.DefaultRouteTablePropagation = v
		}
		_ = s.store.Put(ctx, sid, acct, tgw.Region, "tgw", tgw.ID, tgw)
		s.emit(sid, "tgw", tgw.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<ModifyTransitGatewayResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGateway>%s</transitGateway></ModifyTransitGatewayResponse>`,
			strings.TrimSuffix(strings.TrimPrefix(formatTGWXML(tgw), "<item>"), "</item>")))
		return true

	case "ModifyTransitGatewayVpcAttachment":
		id := f.Get("TransitGatewayAttachmentId")
		var att TransitGatewayVpcAttachment
		if ok, _ := s.store.Get(ctx, sid, "tgw_attach", id, &att); !ok || !ownsAccount(att.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayAttachmentID.NotFound", "attachment not found: "+id)
			return true
		}
		addSubs := parseListParams(f, "AddSubnetIds")
		remSubs := parseListParams(f, "RemoveSubnetIds")
		for _, subID := range addSubs {
			if !slices.Contains(att.SubnetIDs, subID) {
				att.SubnetIDs = append(att.SubnetIDs, subID)
			}
		}
		if len(remSubs) > 0 {
			kept := make([]string, 0, len(att.SubnetIDs))
			for _, subID := range att.SubnetIDs {
				if !slices.Contains(remSubs, subID) {
					kept = append(kept, subID)
				}
			}
			att.SubnetIDs = kept
		}
		_ = s.store.Put(ctx, sid, acct, att.Region, "tgw_attach", att.ID, att)
		s.emit(sid, "tgw_attach", att.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<ModifyTransitGatewayVpcAttachmentResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGatewayVpcAttachment>%s</transitGatewayVpcAttachment></ModifyTransitGatewayVpcAttachmentResponse>`,
			strings.TrimSuffix(strings.TrimPrefix(formatTGWAttachmentXML(att), "<item>"), "</item>")))
		return true

	case "CreateTransitGatewayPeeringAttachment":
		reqTGW := f.Get("TransitGatewayId")
		peerTGW := f.Get("PeerTransitGatewayId")
		peerAcct := f.Get("PeerAccountId")
		if peerAcct == "" {
			peerAcct = acct
		}
		peerReg := f.Get("PeerRegion")
		if peerReg == "" {
			peerReg = reg
		}
		var t1, t2 TransitGateway
		if ok, _ := s.store.Get(ctx, sid, "tgw", reqTGW, &t1); !ok || !ownsAccount(t1.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayID.NotFound", "requester transit gateway not found: "+reqTGW)
			return true
		}
		if ok, _ := s.store.Get(ctx, sid, "tgw", peerTGW, &t2); !ok {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayID.NotFound", "peer transit gateway not found: "+peerTGW)
			return true
		}
		pa := TransitGatewayPeeringAttachment{
			ID:               newID("tgw-attach"),
			RequesterTGWID:   reqTGW,
			RequesterOwnerID: acct,
			RequesterRegion:  reg,
			AccepterTGWID:    peerTGW,
			AccepterOwnerID:  peerAcct,
			AccepterRegion:   peerReg,
			State:            "pendingAcceptance",
			Tags:             parseTagSpecs(f),
			CreatedAt:        now,
		}
		_ = s.store.Put(ctx, sid, acct, reg, "tgw_peer", pa.ID, pa)
		s.emit(sid, "tgw", reqTGW)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateTransitGatewayPeeringAttachmentResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGatewayPeeringAttachment>%s</transitGatewayPeeringAttachment></CreateTransitGatewayPeeringAttachmentResponse>`, formatTGWPeerInnerXML(pa)))
		return true

	case "AcceptTransitGatewayPeeringAttachment":
		id := f.Get("TransitGatewayAttachmentId")
		var pa TransitGatewayPeeringAttachment
		if ok, _ := s.store.Get(ctx, sid, "tgw_peer", id, &pa); !ok {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayAttachmentID.NotFound", "peering attachment not found: "+id)
			return true
		}
		pa.State = "available"
		_ = s.store.Put(ctx, sid, pa.RequesterOwnerID, pa.RequesterRegion, "tgw_peer", pa.ID, pa)
		s.emit(sid, "tgw", pa.RequesterTGWID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<AcceptTransitGatewayPeeringAttachmentResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGatewayPeeringAttachment>%s</transitGatewayPeeringAttachment></AcceptTransitGatewayPeeringAttachmentResponse>`, formatTGWPeerInnerXML(pa)))
		return true

	case "RejectTransitGatewayPeeringAttachment":
		id := f.Get("TransitGatewayAttachmentId")
		var pa TransitGatewayPeeringAttachment
		if ok, _ := s.store.Get(ctx, sid, "tgw_peer", id, &pa); !ok {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayAttachmentID.NotFound", "peering attachment not found: "+id)
			return true
		}
		pa.State = "rejected"
		_ = s.store.Put(ctx, sid, pa.RequesterOwnerID, pa.RequesterRegion, "tgw_peer", pa.ID, pa)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<RejectTransitGatewayPeeringAttachmentResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGatewayPeeringAttachment>%s</transitGatewayPeeringAttachment></RejectTransitGatewayPeeringAttachmentResponse>`, formatTGWPeerInnerXML(pa)))
		return true

	case "DescribeTransitGatewayPeeringAttachments":
		peers, _ := ListTyped[TransitGatewayPeeringAttachment](ctx, s.store, sid, "tgw_peer")
		var items strings.Builder
		for _, pa := range peers {
			if pa.RequesterOwnerID != acct && pa.AccepterOwnerID != acct {
				continue
			}
			fmt.Fprintf(&items, `<item>%s</item>`, formatTGWPeerInnerXML(pa))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeTransitGatewayPeeringAttachmentsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGatewayPeeringAttachments>%s</transitGatewayPeeringAttachments></DescribeTransitGatewayPeeringAttachmentsResponse>`, items.String()))
		return true

	case "DeleteTransitGatewayPeeringAttachment":
		id := f.Get("TransitGatewayAttachmentId")
		var pa TransitGatewayPeeringAttachment
		if ok, _ := s.store.Get(ctx, sid, "tgw_peer", id, &pa); !ok {
			writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayAttachmentID.NotFound", "peering attachment not found: "+id)
			return true
		}
		_ = s.store.Delete(ctx, sid, "tgw_peer", id)
		pa.State = "deleted"
		s.emit(sid, "tgw", pa.RequesterTGWID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DeleteTransitGatewayPeeringAttachmentResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGatewayPeeringAttachment>%s</transitGatewayPeeringAttachment></DeleteTransitGatewayPeeringAttachmentResponse>`, formatTGWPeerInnerXML(pa)))
		return true

	case "DescribeTransitGatewayAttachments":
		var items strings.Builder
		vpcAtts, _ := ListTypedByAccount[TransitGatewayVpcAttachment](ctx, s.store, sid, acct, "tgw_attach")
		for _, a := range vpcAtts {
			if reg != "" && a.Region != "" && a.Region != reg {
				continue
			}
			fmt.Fprintf(&items, `<item><transitGatewayAttachmentId>%s</transitGatewayAttachmentId><transitGatewayId>%s</transitGatewayId><transitGatewayOwnerId>%s</transitGatewayOwnerId><resourceOwnerId>%s</resourceOwnerId><resourceType>vpc</resourceType><resourceId>%s</resourceId><state>%s</state><creationTime>%s</creationTime>%s</item>`,
				xmlEsc(a.ID), xmlEsc(a.TransitGatewayID), xmlEsc(a.AccountID), xmlEsc(a.AccountID), xmlEsc(a.VpcID), xmlEsc(a.State), xmlEsc(a.CreatedAt), formatTagSet(a.Tags))
		}
		vpnAtts, _ := ListTypedByAccount[TransitGatewayVpcAttachment](ctx, s.store, sid, acct, "tgw_vpn_attach")
		for _, a := range vpnAtts {
			fmt.Fprintf(&items, `<item><transitGatewayAttachmentId>%s</transitGatewayAttachmentId><transitGatewayId>%s</transitGatewayId><transitGatewayOwnerId>%s</transitGatewayOwnerId><resourceOwnerId>%s</resourceOwnerId><resourceType>vpn</resourceType><resourceId>%s</resourceId><state>%s</state></item>`,
				xmlEsc(a.ID), xmlEsc(a.TransitGatewayID), xmlEsc(a.AccountID), xmlEsc(a.AccountID), xmlEsc(a.VpcID), xmlEsc(a.State))
		}
		peers, _ := ListTyped[TransitGatewayPeeringAttachment](ctx, s.store, sid, "tgw_peer")
		for _, pa := range peers {
			if pa.RequesterOwnerID != acct && pa.AccepterOwnerID != acct {
				continue
			}
			fmt.Fprintf(&items, `<item><transitGatewayAttachmentId>%s</transitGatewayAttachmentId><transitGatewayId>%s</transitGatewayId><transitGatewayOwnerId>%s</transitGatewayOwnerId><resourceOwnerId>%s</resourceOwnerId><resourceType>peering</resourceType><resourceId>%s</resourceId><state>%s</state><creationTime>%s</creationTime>%s</item>`,
				xmlEsc(pa.ID), xmlEsc(pa.RequesterTGWID), xmlEsc(pa.RequesterOwnerID), xmlEsc(pa.AccepterOwnerID), xmlEsc(pa.AccepterTGWID), xmlEsc(pa.State), xmlEsc(pa.CreatedAt), formatTagSet(pa.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeTransitGatewayAttachmentsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><transitGatewayAttachments>%s</transitGatewayAttachments></DescribeTransitGatewayAttachmentsResponse>`, items.String()))
		return true
	}
	return false
}

func formatTGWPeerInnerXML(pa TransitGatewayPeeringAttachment) string {
	return fmt.Sprintf(`<transitGatewayAttachmentId>%s</transitGatewayAttachmentId><requesterTgwInfo><transitGatewayId>%s</transitGatewayId><ownerId>%s</ownerId><region>%s</region></requesterTgwInfo><accepterTgwInfo><transitGatewayId>%s</transitGatewayId><ownerId>%s</ownerId><region>%s</region></accepterTgwInfo><state>%s</state><creationTime>%s</creationTime>%s`,
		xmlEsc(pa.ID), xmlEsc(pa.RequesterTGWID), xmlEsc(pa.RequesterOwnerID), xmlEsc(pa.RequesterRegion),
		xmlEsc(pa.AccepterTGWID), xmlEsc(pa.AccepterOwnerID), xmlEsc(pa.AccepterRegion),
		xmlEsc(pa.State), xmlEsc(pa.CreatedAt), formatTagSet(pa.Tags))
}
