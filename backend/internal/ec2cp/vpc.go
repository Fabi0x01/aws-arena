package ec2cp

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func boolPtr(v bool) *bool { return &v }

func parseTagSpecs(f url.Values) map[string]string {
	tags := map[string]string{}
	for i := 1; i <= 20; i++ {
		if f.Get(fmt.Sprintf("TagSpecification.%d.ResourceType", i)) == "" && f.Get(fmt.Sprintf("TagSpecification.%d.Tag.1.Key", i)) == "" {
			break
		}
		for j := 1; j <= 50; j++ {
			k := f.Get(fmt.Sprintf("TagSpecification.%d.Tag.%d.Key", i, j))
			if k == "" {
				break
			}
			tags[k] = f.Get(fmt.Sprintf("TagSpecification.%d.Tag.%d.Value", i, j))
		}
	}
	return tags
}

func formatTagSet(tags map[string]string) string {
	if len(tags) == 0 {
		return "<tagSet/>"
	}
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("<tagSet>")
	for _, k := range keys {
		fmt.Fprintf(&b, "<item><key>%s</key><value>%s</value></item>", xmlEsc(k), xmlEsc(tags[k]))
	}
	b.WriteString("</tagSet>")
	return b.String()
}

func parseListParams(f url.Values, prefix string) []string {
	prefix = strings.TrimSuffix(prefix, ".")
	var out []string
	for i := 1; i <= 100; i++ {
		v := f.Get(fmt.Sprintf("%s.%d", prefix, i))
		if v == "" {
			break
		}
		out = append(out, v)
	}
	return out
}

func parseFilters(f url.Values) map[string][]string {
	out := map[string][]string{}
	for i := 1; i <= 50; i++ {
		name := f.Get(fmt.Sprintf("Filter.%d.Name", i))
		if name == "" {
			break
		}
		vals := parseListParams(f, fmt.Sprintf("Filter.%d.Value", i))
		if len(vals) > 0 {
			out[name] = append(out[name], vals...)
		}
	}
	return out
}

func matchTagFilter(filters map[string][]string, tags map[string]string) bool {
	for k, vals := range filters {
		if strings.HasPrefix(k, "tag:") {
			tk := strings.TrimPrefix(k, "tag:")
			tv, exists := tags[tk]
			if !exists || !slices.Contains(vals, tv) {
				return false
			}
		}
	}
	return true
}

func boolVal(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

func (s *Service) handleVPCAndNet(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	f := r.Form

	switch p.Operation {
	case "CreateVpc":
		cidr := f.Get("CidrBlock")
		if err := ValidateCIDR(cidr); err != nil {
			writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", err.Error())
			return true
		}
		if s.hostCIDRs != nil {
			bridges, err := s.hostCIDRs(ctx)
			if err != nil {
				writeEC2Error(w, http.StatusInternalServerError, "InternalError", "failed to inspect host Docker networks: "+err.Error())
				return true
			}
			for _, b := range bridges {
				if Overlaps(cidr, b) {
					writeEC2Error(w, http.StatusBadRequest, "InvalidVpcRange", fmt.Sprintf("CIDR %s overlaps host Docker network %s", cidr, b))
					return true
				}
			}
		}
		existingVPCs, _ := ListTyped[VPC](ctx, s.store, sid, "vpc")
		for _, ev := range existingVPCs {
			if ev.CidrBlock != "" && Overlaps(cidr, ev.CidrBlock) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidVpcRange", fmt.Sprintf("CIDR %s overlaps existing VPC %s (%s)", cidr, ev.ID, ev.CidrBlock))
				return true
			}
		}
		v := VPC{
			ID: newID("vpc"), AccountID: acct, Region: reg, CidrBlock: cidr, State: "available",
			EnableDnsSupport: boolPtr(true), EnableDnsHostnames: boolPtr(true),
			Tags: parseTagSpecs(f),
		}
		_ = s.store.Put(ctx, sid, acct, reg, "vpc", v.ID, v)
		s.emit(sid, "vpc", v.ID)

		// Default main route table with local route.
		rtb := RouteTable{
			ID: newID("rtb"), VpcID: v.ID, AccountID: acct, Region: reg, IsMain: true,
			Routes: []Route{{DestinationCidrBlock: cidr, GatewayID: "local"}},
		}
		_ = s.store.Put(ctx, sid, acct, reg, "rtb", rtb.ID, rtb)
		// Default permissive NACL (stateless rules, 100 allow all, 32767 deny all).
		acl := NetworkAcl{
			ID: newID("acl"), VpcID: v.ID, AccountID: acct, Region: reg, IsDefault: true,
			Entries: []NACLEntry{
				{RuleNumber: 100, Protocol: "-1", Action: "allow", Egress: false, CidrBlock: "0.0.0.0/0"},
				{RuleNumber: 32767, Protocol: "-1", Action: "deny", Egress: false, CidrBlock: "0.0.0.0/0"},
				{RuleNumber: 100, Protocol: "-1", Action: "allow", Egress: true, CidrBlock: "0.0.0.0/0"},
				{RuleNumber: 32767, Protocol: "-1", Action: "deny", Egress: true, CidrBlock: "0.0.0.0/0"},
			},
		}
		_ = s.store.Put(ctx, sid, acct, reg, "nacl", acl.ID, acl)
		// Default SG.
		sg := SecurityGroup{
			ID: newID("sg"), VpcID: v.ID, AccountID: acct, Region: reg, Name: "default", Description: "default VPC security group",
			Egress: []SGRule{{Protocol: "-1", CidrIP: "0.0.0.0/0"}},
		}
		_ = s.store.Put(ctx, sid, acct, reg, "sg", sg.ID, sg)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateVpcResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><vpc><vpcId>%s</vpcId><ownerId>%s</ownerId><state>available</state><cidrBlock>%s</cidrBlock><dhcpOptionsId>dopt-arena</dhcpOptionsId><instanceTenancy>default</instanceTenancy><isDefault>false</isDefault>%s</vpc></CreateVpcResponse>`, v.ID, xmlEsc(acct), xmlEsc(v.CidrBlock), formatTagSet(v.Tags)))
		return true

	case "DescribeVpcs":
		vpcs, _ := ListTypedByAccount[VPC](ctx, s.store, sid, acct, "vpc")
		ids := parseListParams(f, "VpcId")
		filters := parseFilters(f)
		var items strings.Builder
		for _, v := range vpcs {
			if !sameRegion(v.Region, reg) {
				continue
			}
			if len(ids) > 0 && !slices.Contains(ids, v.ID) {
				continue
			}
			if fv, ok := filters["vpc-id"]; ok && !slices.Contains(fv, v.ID) {
				continue
			}
			if fv, ok := filters["cidr"]; ok && !slices.Contains(fv, v.CidrBlock) {
				continue
			}
			if fv, ok := filters["cidr-block"]; ok && !slices.Contains(fv, v.CidrBlock) {
				continue
			}
			if fv, ok := filters["is-default"]; ok && !slices.Contains(fv, "false") {
				continue
			}
			if fv, ok := filters["state"]; ok && !slices.Contains(fv, v.State) {
				continue
			}
			if !matchTagFilter(filters, v.Tags) {
				continue
			}
			owner := v.AccountID
			if owner == "" {
				owner = acct
			}
			fmt.Fprintf(&items, `<item><vpcId>%s</vpcId><ownerId>%s</ownerId><state>%s</state><cidrBlock>%s</cidrBlock><dhcpOptionsId>dopt-arena</dhcpOptionsId><instanceTenancy>default</instanceTenancy><isDefault>false</isDefault>%s</item>`, v.ID, xmlEsc(owner), v.State, xmlEsc(v.CidrBlock), formatTagSet(v.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeVpcsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><vpcSet>%s</vpcSet></DescribeVpcsResponse>`, items.String()))
		return true

	case "DescribeVpcAttribute":
		id := f.Get("VpcId")
		var v VPC
		if ok, _ := s.store.Get(ctx, sid, "vpc", id, &v); !ok || !ownsAccount(v.AccountID, acct) || !sameRegion(v.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpcID.NotFound", "vpc not found: "+id)
			return true
		}
		attr := f.Get("Attribute")
		switch attr {
		case "enableDnsSupport":
			writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeVpcAttributeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><vpcId>%s</vpcId><enableDnsSupport><value>%t</value></enableDnsSupport></DescribeVpcAttributeResponse>`, v.ID, boolVal(v.EnableDnsSupport, true)))
		case "enableDnsHostnames":
			writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeVpcAttributeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><vpcId>%s</vpcId><enableDnsHostnames><value>%t</value></enableDnsHostnames></DescribeVpcAttributeResponse>`, v.ID, boolVal(v.EnableDnsHostnames, true)))
		case "enableNetworkAddressUsageMetrics":
			writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeVpcAttributeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><vpcId>%s</vpcId><enableNetworkAddressUsageMetrics><value>false</value></enableNetworkAddressUsageMetrics></DescribeVpcAttributeResponse>`, v.ID))
		default:
			writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", "unsupported vpc attribute: "+attr)
		}
		return true

	case "ModifyVpcAttribute":
		id := f.Get("VpcId")
		var v VPC
		if ok, _ := s.store.Get(ctx, sid, "vpc", id, &v); !ok || !ownsAccount(v.AccountID, acct) || !sameRegion(v.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpcID.NotFound", "vpc not found: "+id)
			return true
		}
		if raw := f.Get("EnableDnsSupport.Value"); raw != "" {
			v.EnableDnsSupport = boolPtr(raw == "true")
		}
		if raw := f.Get("EnableDnsHostnames.Value"); raw != "" {
			v.EnableDnsHostnames = boolPtr(raw == "true")
		}
		_ = s.store.Put(ctx, sid, acct, reg, "vpc", v.ID, v)
		s.emit(sid, "vpc", v.ID)
		writeEC2XML(w, http.StatusOK, `<ModifyVpcAttributeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></ModifyVpcAttributeResponse>`)
		return true

	case "DescribeAccountAttributes":
		writeEC2XML(w, http.StatusOK, `<DescribeAccountAttributesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><accountAttributeSet><item><attributeName>supported-platforms</attributeName><attributeValueSet><item><attributeValue>VPC</attributeValue></item></attributeValueSet></item><item><attributeName>default-vpc</attributeName><attributeValueSet><item><attributeValue>none</attributeValue></item></attributeValueSet></item></accountAttributeSet></DescribeAccountAttributesResponse>`)
		return true

	case "DeleteVpc":
		id := f.Get("VpcId")
		var v VPC
		if ok, _ := s.store.Get(ctx, sid, "vpc", id, &v); !ok || !ownsAccount(v.AccountID, acct) || !sameRegion(v.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpcID.NotFound", "vpc not found: "+id)
			return true
		}
		_ = s.store.Delete(ctx, sid, "vpc", id)
		s.emit(sid, "vpc", id)
		writeEC2XML(w, http.StatusOK, `<DeleteVpcResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DeleteVpcResponse>`)
		return true

	case "CreateSubnet":
		vpcID := f.Get("VpcId")
		var v VPC
		if ok, _ := s.store.Get(ctx, sid, "vpc", vpcID, &v); !ok || !ownsAccount(v.AccountID, acct) || !sameRegion(v.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpcID.NotFound", "vpc not found: "+vpcID)
			return true
		}
		cidr := f.Get("CidrBlock")
		routerIP, dnsIP, err := SubnetReservedIPs(cidr)
		if err != nil {
			writeEC2Error(w, http.StatusBadRequest, "InvalidSubnet.Range", err.Error())
			return true
		}
		az := f.Get("AvailabilityZone")
		if az == "" {
			az = reg + "a"
		}
		sub := Subnet{ID: newID("subnet"), VpcID: vpcID, AccountID: acct, Region: reg, CidrBlock: cidr, AvailabilityZone: az, RouterIP: routerIP, DNSIP: dnsIP, Tags: parseTagSpecs(f)}
		_ = s.store.Put(ctx, sid, acct, reg, "subnet", sub.ID, sub)
		s.emit(sid, "subnet", sub.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateSubnetResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><subnet><subnetId>%s</subnetId><ownerId>%s</ownerId><vpcId>%s</vpcId><cidrBlock>%s</cidrBlock><availabilityZone>%s</availabilityZone><mapPublicIpOnLaunch>%t</mapPublicIpOnLaunch><state>available</state>%s</subnet></CreateSubnetResponse>`, sub.ID, xmlEsc(acct), sub.VpcID, xmlEsc(sub.CidrBlock), xmlEsc(sub.AvailabilityZone), sub.MapPublicIPOnLaunch, formatTagSet(sub.Tags)))
		return true

	case "DescribeSubnets":
		subs, _ := ListTypedByAccount[Subnet](ctx, s.store, sid, acct, "subnet")
		ids := parseListParams(f, "SubnetId")
		filters := parseFilters(f)
		var items strings.Builder
		for _, sub := range subs {
			if !sameRegion(sub.Region, reg) {
				continue
			}
			if len(ids) > 0 && !slices.Contains(ids, sub.ID) {
				continue
			}
			if fv, ok := filters["subnet-id"]; ok && !slices.Contains(fv, sub.ID) {
				continue
			}
			if fv, ok := filters["vpc-id"]; ok && !slices.Contains(fv, sub.VpcID) {
				continue
			}
			if fv, ok := filters["cidr-block"]; ok && !slices.Contains(fv, sub.CidrBlock) {
				continue
			}
			if fv, ok := filters["cidr"]; ok && !slices.Contains(fv, sub.CidrBlock) {
				continue
			}
			if fv, ok := filters["availability-zone"]; ok && !slices.Contains(fv, sub.AvailabilityZone) {
				continue
			}
			if !matchTagFilter(filters, sub.Tags) {
				continue
			}
			owner := sub.AccountID
			if owner == "" {
				owner = acct
			}
			fmt.Fprintf(&items, `<item><subnetId>%s</subnetId><ownerId>%s</ownerId><vpcId>%s</vpcId><cidrBlock>%s</cidrBlock><availabilityZone>%s</availabilityZone><mapPublicIpOnLaunch>%t</mapPublicIpOnLaunch><state>available</state>%s</item>`, sub.ID, xmlEsc(owner), sub.VpcID, xmlEsc(sub.CidrBlock), xmlEsc(sub.AvailabilityZone), sub.MapPublicIPOnLaunch, formatTagSet(sub.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeSubnetsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><subnetSet>%s</subnetSet></DescribeSubnetsResponse>`, items.String()))
		return true

	case "ModifySubnetAttribute":
		var sub Subnet
		if ok, _ := s.store.Get(ctx, sid, "subnet", f.Get("SubnetId"), &sub); !ok || !ownsAccount(sub.AccountID, acct) || !sameRegion(sub.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidSubnetID.NotFound", "subnet not found: "+f.Get("SubnetId"))
			return true
		}
		if f.Get("MapPublicIpOnLaunch.Value") != "" {
			sub.MapPublicIPOnLaunch = f.Get("MapPublicIpOnLaunch.Value") == "true"
		}
		_ = s.store.Put(ctx, sid, acct, reg, "subnet", sub.ID, sub)
		s.emit(sid, "subnet", sub.ID)
		writeEC2XML(w, http.StatusOK, `<ModifySubnetAttributeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></ModifySubnetAttributeResponse>`)
		return true

	case "DeleteSubnet":
		id := f.Get("SubnetId")
		var sub Subnet
		if ok, _ := s.store.Get(ctx, sid, "subnet", id, &sub); !ok || !ownsAccount(sub.AccountID, acct) || !sameRegion(sub.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidSubnetID.NotFound", "subnet not found: "+id)
			return true
		}
		_ = s.store.Delete(ctx, sid, "subnet", id)
		s.emit(sid, "subnet", id)
		writeEC2XML(w, http.StatusOK, `<DeleteSubnetResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DeleteSubnetResponse>`)
		return true

	case "CreateInternetGateway":
		igw := InternetGateway{ID: newID("igw"), AccountID: acct, Region: reg, Tags: parseTagSpecs(f)}
		_ = s.store.Put(ctx, sid, acct, reg, "igw", igw.ID, igw)
		s.emit(sid, "igw", igw.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateInternetGatewayResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><internetGateway><internetGatewayId>%s</internetGatewayId><ownerId>%s</ownerId>%s</internetGateway></CreateInternetGatewayResponse>`, igw.ID, xmlEsc(acct), formatTagSet(igw.Tags)))
		return true

	case "AttachInternetGateway":
		var igw InternetGateway
		if ok, _ := s.store.Get(ctx, sid, "igw", f.Get("InternetGatewayId"), &igw); !ok || !ownsAccount(igw.AccountID, acct) || !sameRegion(igw.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidInternetGatewayID.NotFound", "internet gateway not found: "+f.Get("InternetGatewayId"))
			return true
		}
		var v VPC
		if ok, _ := s.store.Get(ctx, sid, "vpc", f.Get("VpcId"), &v); !ok || !ownsAccount(v.AccountID, acct) || !sameRegion(v.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpcID.NotFound", "vpc not found: "+f.Get("VpcId"))
			return true
		}
		igw.VpcID = f.Get("VpcId")
		_ = s.store.Put(ctx, sid, acct, reg, "igw", igw.ID, igw)
		s.emit(sid, "igw", igw.ID)
		writeEC2XML(w, http.StatusOK, `<AttachInternetGatewayResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></AttachInternetGatewayResponse>`)
		return true

	case "DetachInternetGateway":
		var igw InternetGateway
		if ok, _ := s.store.Get(ctx, sid, "igw", f.Get("InternetGatewayId"), &igw); !ok || !ownsAccount(igw.AccountID, acct) || !sameRegion(igw.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidInternetGatewayID.NotFound", "internet gateway not found: "+f.Get("InternetGatewayId"))
			return true
		}
		igw.VpcID = ""
		_ = s.store.Put(ctx, sid, acct, reg, "igw", igw.ID, igw)
		s.emit(sid, "igw", igw.ID)
		writeEC2XML(w, http.StatusOK, `<DetachInternetGatewayResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DetachInternetGatewayResponse>`)
		return true

	case "DeleteInternetGateway":
		id := f.Get("InternetGatewayId")
		var igw InternetGateway
		if ok, _ := s.store.Get(ctx, sid, "igw", id, &igw); !ok || !ownsAccount(igw.AccountID, acct) || !sameRegion(igw.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidInternetGatewayID.NotFound", "internet gateway not found: "+id)
			return true
		}
		if igw.VpcID != "" {
			writeEC2Error(w, http.StatusBadRequest, "DependencyViolation", "internet gateway is still attached to vpc "+igw.VpcID)
			return true
		}
		_ = s.store.Delete(ctx, sid, "igw", id)
		s.emit(sid, "igw", id)
		writeEC2XML(w, http.StatusOK, `<DeleteInternetGatewayResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DeleteInternetGatewayResponse>`)
		return true

	case "DescribeInternetGateways":
		igws, _ := ListTypedByAccount[InternetGateway](ctx, s.store, sid, acct, "igw")
		ids := parseListParams(f, "InternetGatewayId")
		filters := parseFilters(f)
		var items strings.Builder
		for _, g := range igws {
			if !sameRegion(g.Region, reg) {
				continue
			}
			if len(ids) > 0 && !slices.Contains(ids, g.ID) {
				continue
			}
			if fv, ok := filters["internet-gateway-id"]; ok && !slices.Contains(fv, g.ID) {
				continue
			}
			if fv, ok := filters["attachment.vpc-id"]; ok && !slices.Contains(fv, g.VpcID) {
				continue
			}
			if !matchTagFilter(filters, g.Tags) {
				continue
			}
			att := ""
			if g.VpcID != "" {
				att = fmt.Sprintf(`<item><vpcId>%s</vpcId><state>available</state></item>`, xmlEsc(g.VpcID))
			}
			owner := g.AccountID
			if owner == "" {
				owner = acct
			}
			fmt.Fprintf(&items, `<item><internetGatewayId>%s</internetGatewayId><ownerId>%s</ownerId><attachmentSet>%s</attachmentSet>%s</item>`, g.ID, xmlEsc(owner), att, formatTagSet(g.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeInternetGatewaysResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><internetGatewaySet>%s</internetGatewaySet></DescribeInternetGatewaysResponse>`, items.String()))
		return true

	case "AllocateAddress":
		// Scan session-wide so EIPs never collide across accounts in reconciler.ingressTargets.
		eips, _ := ListTyped[ElasticIP](ctx, s.store, sid, "eip")
		used := make(map[string]bool, len(eips))
		for _, e := range eips {
			used[e.PublicIP] = true
		}
		pubIP := allocatePublicIP(used, "198.51.100")
		if pubIP == "" {
			writeEC2Error(w, http.StatusBadRequest, "AddressLimitExceeded", "elastic IP pool exhausted")
			return true
		}
		eip := ElasticIP{AllocationID: newID("eipalloc"), PublicIP: pubIP, AccountID: acct, Region: reg, Tags: parseTagSpecs(f)}
		_ = s.store.Put(ctx, sid, acct, reg, "eip", eip.AllocationID, eip)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<AllocateAddressResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><allocationId>%s</allocationId><publicIp>%s</publicIp><domain>vpc</domain></AllocateAddressResponse>`, eip.AllocationID, eip.PublicIP))
		return true

	case "DescribeAddresses":
		eips, _ := ListTypedByAccount[ElasticIP](ctx, s.store, sid, acct, "eip")
		allocIDs := parseListParams(f, "AllocationId")
		pubIPs := parseListParams(f, "PublicIp")
		filters := parseFilters(f)
		var items strings.Builder
		for _, e := range eips {
			if reg != "" && e.Region != "" && e.Region != reg {
				continue
			}
			if len(allocIDs) > 0 && !slices.Contains(allocIDs, e.AllocationID) {
				continue
			}
			if len(pubIPs) > 0 && !slices.Contains(pubIPs, e.PublicIP) {
				continue
			}
			if fv, ok := filters["allocation-id"]; ok && !slices.Contains(fv, e.AllocationID) {
				continue
			}
			if fv, ok := filters["instance-id"]; ok && !slices.Contains(fv, e.InstanceID) {
				continue
			}
			if !matchTagFilter(filters, e.Tags) {
				continue
			}
			instXML := ""
			if e.InstanceID != "" {
				instXML = fmt.Sprintf(`<instanceId>%s</instanceId>`, xmlEsc(e.InstanceID))
			}
			assocXML := ""
			if e.AssociationID != "" {
				assocXML = fmt.Sprintf(`<associationId>%s</associationId>`, xmlEsc(e.AssociationID))
			}
			fmt.Fprintf(&items, `<item><allocationId>%s</allocationId><publicIp>%s</publicIp><domain>vpc</domain>%s%s%s</item>`,
				e.AllocationID, e.PublicIP, instXML, assocXML, formatTagSet(e.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeAddressesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><addressesSet>%s</addressesSet></DescribeAddressesResponse>`, items.String()))
		return true

	case "AssociateAddress":
		allocID := f.Get("AllocationId")
		pubIP := f.Get("PublicIp")
		instID := f.Get("InstanceId")
		var eip ElasticIP
		found := false
		if allocID != "" {
			if ok, _ := s.store.Get(ctx, sid, "eip", allocID, &eip); ok && ownsAccount(eip.AccountID, acct) && (reg == "" || eip.Region == "" || eip.Region == reg) {
				found = true
			}
		} else if pubIP != "" {
			eips, _ := ListTypedByAccount[ElasticIP](ctx, s.store, sid, acct, "eip")
			for _, ex := range eips {
				if ex.PublicIP == pubIP && (reg == "" || ex.Region == "" || ex.Region == reg) {
					eip = ex
					found = true
					break
				}
			}
		}
		if !found {
			writeEC2Error(w, http.StatusBadRequest, "InvalidAllocationID.NotFound", "elastic IP not found")
			return true
		}
		nats, _ := ListTypedByAccount[NatGateway](ctx, s.store, sid, acct, "nat")
		for _, n := range nats {
			if n.AllocationID == eip.AllocationID {
				writeEC2Error(w, http.StatusBadRequest, "InvalidAllocationID.InUse", "elastic IP is currently in use by NAT gateway "+n.ID)
				return true
			}
		}
		var inst Instance
		if ok, _ := s.store.Get(ctx, sid, "instance", instID, &inst); !ok || !ownsAccount(inst.AccountID, acct) || (reg != "" && inst.Region != "" && inst.Region != reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidInstanceID.NotFound", "instance not found: "+instID)
			return true
		}
		// Disassociate any previous EIP attached to this instance, and clear previous instance's PublicIP if this EIP moved.
		if eip.InstanceID != "" && eip.InstanceID != inst.ID {
			var prevInst Instance
			if ok, _ := s.store.Get(ctx, sid, "instance", eip.InstanceID, &prevInst); ok && ownsAccount(prevInst.AccountID, acct) && prevInst.PublicIP == eip.PublicIP {
				prevInst.PublicIP = ""
				pReg := prevInst.Region
				if pReg == "" {
					pReg = reg
				}
				_ = s.store.Put(ctx, sid, acct, pReg, "instance", prevInst.ID, prevInst)
				s.emit(sid, "instance", prevInst.ID)
			}
		}
		allEips, _ := ListTypedByAccount[ElasticIP](ctx, s.store, sid, acct, "eip")
		for _, prev := range allEips {
			if prev.InstanceID == inst.ID && prev.AllocationID != eip.AllocationID {
				prev.InstanceID = ""
				prev.AssociationID = ""
				pReg := prev.Region
				if pReg == "" {
					pReg = reg
				}
				_ = s.store.Put(ctx, sid, acct, pReg, "eip", prev.AllocationID, prev)
			}
		}
		eip.InstanceID = inst.ID
		eip.AssociationID = newID("eipassoc")
		eipReg := eip.Region
		if eipReg == "" {
			eipReg = reg
		}
		_ = s.store.Put(ctx, sid, acct, eipReg, "eip", eip.AllocationID, eip)
		inst.PublicIP = eip.PublicIP
		instReg := inst.Region
		if instReg == "" {
			instReg = reg
		}
		_ = s.store.Put(ctx, sid, acct, instReg, "instance", inst.ID, inst)
		s.emit(sid, "instance", inst.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<AssociateAddressResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return><associationId>%s</associationId></AssociateAddressResponse>`, eip.AssociationID))
		return true

	case "DisassociateAddress":
		assocID := f.Get("AssociationId")
		pubIP := f.Get("PublicIp")
		allEips, _ := ListTypedByAccount[ElasticIP](ctx, s.store, sid, acct, "eip")
		var target *ElasticIP
		for i := range allEips {
			if (reg != "" && allEips[i].Region != "" && allEips[i].Region != reg) {
				continue
			}
			if (assocID != "" && allEips[i].AssociationID == assocID) || (pubIP != "" && allEips[i].PublicIP == pubIP) {
				target = &allEips[i]
				break
			}
		}
		if target == nil {
			writeEC2Error(w, http.StatusBadRequest, "InvalidAssociationID.NotFound", "elastic IP association not found")
			return true
		}
		prevInstID := target.InstanceID
		target.InstanceID = ""
		target.AssociationID = ""
		tReg := target.Region
		if tReg == "" {
			tReg = reg
		}
		_ = s.store.Put(ctx, sid, acct, tReg, "eip", target.AllocationID, *target)
		if prevInstID != "" {
			var inst Instance
			if ok, _ := s.store.Get(ctx, sid, "instance", prevInstID, &inst); ok && ownsAccount(inst.AccountID, acct) && inst.PublicIP == target.PublicIP {
				inst.PublicIP = ""
				instReg := inst.Region
				if instReg == "" {
					instReg = reg
				}
				_ = s.store.Put(ctx, sid, acct, instReg, "instance", inst.ID, inst)
				s.emit(sid, "instance", inst.ID)
			}
		}
		writeEC2XML(w, http.StatusOK, `<DisassociateAddressResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DisassociateAddressResponse>`)
		return true

	case "ReleaseAddress":
		allocID := f.Get("AllocationId")
		var eip ElasticIP
		if ok, _ := s.store.Get(ctx, sid, "eip", allocID, &eip); !ok || !ownsAccount(eip.AccountID, acct) || (reg != "" && eip.Region != "" && eip.Region != reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidAllocationID.NotFound", "allocation not found: "+allocID)
			return true
		}
		if eip.InstanceID != "" {
			writeEC2Error(w, http.StatusBadRequest, "InvalidAllocationID.InUse", "elastic IP is currently associated with instance "+eip.InstanceID)
			return true
		}
		nats, _ := ListTypedByAccount[NatGateway](ctx, s.store, sid, acct, "nat")
		for _, n := range nats {
			if n.AllocationID == allocID {
				writeEC2Error(w, http.StatusBadRequest, "InvalidAllocationID.InUse", "elastic IP is currently in use by NAT gateway "+n.ID)
				return true
			}
		}
		_ = s.store.Delete(ctx, sid, "eip", allocID)
		writeEC2XML(w, http.StatusOK, `<ReleaseAddressResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></ReleaseAddressResponse>`)
		return true

	case "CreateNatGateway":
		subID := f.Get("SubnetId")
		var sub Subnet
		if ok, _ := s.store.Get(ctx, sid, "subnet", subID, &sub); !ok || !ownsAccount(sub.AccountID, acct) || (reg != "" && sub.Region != "" && sub.Region != reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidSubnetID.NotFound", "subnet not found: "+subID)
			return true
		}
		if allocID := f.Get("AllocationId"); allocID != "" {
			var eip ElasticIP
			if ok, _ := s.store.Get(ctx, sid, "eip", allocID, &eip); !ok || !ownsAccount(eip.AccountID, acct) || (reg != "" && eip.Region != "" && eip.Region != reg) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidAllocationID.NotFound", "allocation not found: "+allocID)
				return true
			}
			if eip.InstanceID != "" {
				writeEC2Error(w, http.StatusBadRequest, "InvalidAllocationID.InUse", "elastic IP is currently associated with instance "+eip.InstanceID)
				return true
			}
			nats, _ := ListTypedByAccount[NatGateway](ctx, s.store, sid, acct, "nat")
			for _, n := range nats {
				if n.AllocationID == allocID {
					writeEC2Error(w, http.StatusBadRequest, "InvalidAllocationID.InUse", "elastic IP is currently in use by NAT gateway "+n.ID)
					return true
				}
			}
		}
		privIP, _ := AllocateNextIP(sub.CidrBlock, s.store.UsedSubnetIPs(ctx, sid, subID))
		nat := NatGateway{ID: newID("nat"), AccountID: acct, Region: reg, VpcID: sub.VpcID, SubnetID: subID, AllocationID: f.Get("AllocationId"), PrivateIP: privIP, State: "available", Tags: parseTagSpecs(f)}
		_ = s.store.Put(ctx, sid, acct, reg, "nat", nat.ID, nat)
		s.emit(sid, "nat", nat.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateNatGatewayResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><natGateway><natGatewayId>%s</natGatewayId><vpcId>%s</vpcId><subnetId>%s</subnetId><state>available</state>%s</natGateway></CreateNatGatewayResponse>`, nat.ID, nat.VpcID, nat.SubnetID, formatTagSet(nat.Tags)))
		return true

	case "DescribeNatGateways":
		nats, _ := ListTypedByAccount[NatGateway](ctx, s.store, sid, acct, "nat")
		var items strings.Builder
		for _, n := range nats {
			if reg != "" && n.Region != "" && n.Region != reg {
				continue
			}
			fmt.Fprintf(&items, `<item><natGatewayId>%s</natGatewayId><vpcId>%s</vpcId><subnetId>%s</subnetId><state>%s</state>%s</item>`, n.ID, n.VpcID, n.SubnetID, n.State, formatTagSet(n.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeNatGatewaysResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><natGatewaySet>%s</natGatewaySet></DescribeNatGatewaysResponse>`, items.String()))
		return true

	case "DeleteNatGateway":
		id := f.Get("NatGatewayId")
		var nat NatGateway
		if ok, _ := s.store.Get(ctx, sid, "nat", id, &nat); !ok || !ownsAccount(nat.AccountID, acct) || !sameRegion(nat.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "NatGatewayNotFound", "nat gateway not found: "+id)
			return true
		}
		_ = s.store.Delete(ctx, sid, "nat", id)
		s.emit(sid, "nat", id)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DeleteNatGatewayResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><natGatewayId>%s</natGatewayId></DeleteNatGatewayResponse>`, id))
		return true

	case "CreateRouteTable":
		vpcID := f.Get("VpcId")
		var v VPC
		if ok, _ := s.store.Get(ctx, sid, "vpc", vpcID, &v); !ok || !ownsAccount(v.AccountID, acct) || !sameRegion(v.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpcID.NotFound", "vpc not found: "+vpcID)
			return true
		}
		rtb := RouteTable{ID: newID("rtb"), VpcID: vpcID, AccountID: acct, Region: reg, Routes: []Route{{DestinationCidrBlock: v.CidrBlock, GatewayID: "local"}}, Tags: parseTagSpecs(f)}
		_ = s.store.Put(ctx, sid, acct, reg, "rtb", rtb.ID, rtb)
		s.emit(sid, "rtb", rtb.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateRouteTableResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><routeTable><routeTableId>%s</routeTableId><ownerId>%s</ownerId><vpcId>%s</vpcId>%s</routeTable></CreateRouteTableResponse>`, rtb.ID, xmlEsc(acct), rtb.VpcID, formatTagSet(rtb.Tags)))
		return true

	case "CreateRoute", "ReplaceRoute":
		dst := f.Get("DestinationCidrBlock")
		if dst != "" {
			if err := ValidateCIDR(dst); err != nil {
				writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", err.Error())
				return true
			}
		}
		var rtb RouteTable
		if ok, _ := s.store.Get(ctx, sid, "rtb", f.Get("RouteTableId"), &rtb); !ok || !ownsAccount(rtb.AccountID, acct) || !sameRegion(rtb.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidRouteTableID.NotFound", "route table not found: "+f.Get("RouteTableId"))
			return true
		}
		tgwID := f.Get("TransitGatewayId")
		if tgwID != "" {
			var tgw TransitGateway
			if ok, _ := s.store.Get(ctx, sid, "tgw", tgwID, &tgw); !ok || tgw.State == "deleted" || !ownsAccount(tgw.AccountID, acct) || (tgw.Region != "" && reg != "" && tgw.Region != reg) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidTransitGatewayID.NotFound", "transit gateway not found: "+tgwID)
				return true
			}
		}
		nr := Route{
			DestinationCidrBlock:   dst,
			DestinationPrefixList:  f.Get("DestinationPrefixListId"),
			GatewayID:              f.Get("GatewayId"),
			NatGatewayID:           f.Get("NatGatewayId"),
			VpcPeeringConnectionID: f.Get("VpcPeeringConnectionId"),
			VpcEndpointID:          f.Get("VpcEndpointId"),
			TransitGatewayID:       tgwID,
		}
		replaced := false
		for i := range rtb.Routes {
			if rtb.Routes[i].DestinationCidrBlock == nr.DestinationCidrBlock && nr.DestinationCidrBlock != "" {
				rtb.Routes[i] = nr
				replaced = true
			}
		}
		if !replaced {
			rtb.Routes = append(rtb.Routes, nr)
		}
		_ = s.store.Put(ctx, sid, acct, reg, "rtb", rtb.ID, rtb)
		s.emit(sid, "rtb", rtb.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<%sResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></%sResponse>`, p.Operation, p.Operation))
		return true

	case "DeleteRoute":
		var rtb RouteTable
		if ok, _ := s.store.Get(ctx, sid, "rtb", f.Get("RouteTableId"), &rtb); !ok || !ownsAccount(rtb.AccountID, acct) || !sameRegion(rtb.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidRouteTableID.NotFound", "route table not found: "+f.Get("RouteTableId"))
			return true
		}
		dst := f.Get("DestinationCidrBlock")
		kept := rtb.Routes[:0]
		for _, rt := range rtb.Routes {
			if rt.DestinationCidrBlock != dst {
				kept = append(kept, rt)
			}
		}
		rtb.Routes = kept
		_ = s.store.Put(ctx, sid, acct, reg, "rtb", rtb.ID, rtb)
		s.emit(sid, "rtb", rtb.ID)
		writeEC2XML(w, http.StatusOK, `<DeleteRouteResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DeleteRouteResponse>`)
		return true

	case "AssociateRouteTable":
		subID := f.Get("SubnetId")
		rtbID := f.Get("RouteTableId")
		var rtb RouteTable
		if ok, _ := s.store.Get(ctx, sid, "rtb", rtbID, &rtb); !ok || !ownsAccount(rtb.AccountID, acct) || !sameRegion(rtb.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidRouteTableID.NotFound", "route table not found: "+rtbID)
			return true
		}
		if subID != "" {
			var sub Subnet
			if ok, _ := s.store.Get(ctx, sid, "subnet", subID, &sub); !ok || !ownsAccount(sub.AccountID, acct) || !sameRegion(sub.Region, reg) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidSubnetID.NotFound", "subnet not found: "+subID)
				return true
			}
		}
		rtbs, _ := ListTypedByAccount[RouteTable](ctx, s.store, sid, acct, "rtb")
		for _, rt := range rtbs {
			if !sameRegion(rt.Region, reg) {
				continue
			}
			changed := false
			filtered := rt.SubnetIDs[:0]
			for _, x := range rt.SubnetIDs {
				if x == subID {
					changed = true
					continue
				}
				filtered = append(filtered, x)
			}
			rt.SubnetIDs = filtered
			if rt.ID == rtbID {
				rt.SubnetIDs = append(rt.SubnetIDs, subID)
				changed = true
			}
			if changed {
				_ = s.store.Put(ctx, sid, acct, reg, "rtb", rt.ID, rt)
			}
		}
		s.emit(sid, "rtb", rtbID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<AssociateRouteTableResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><associationId>rtbassoc-%s-%s</associationId></AssociateRouteTableResponse>`, rtbID, subID))
		return true

	case "DisassociateRouteTable":
		assocID := f.Get("AssociationId")
		rtbID := f.Get("RouteTableId")
		subID := f.Get("SubnetId")
		if strings.HasPrefix(assocID, "rtbassoc-") && (rtbID == "" || subID == "") {
			parts := strings.TrimPrefix(assocID, "rtbassoc-")
			if idx := strings.Index(parts, "-subnet-"); idx >= 0 {
				rtbID = parts[:idx]
				subID = parts[idx+1:]
			}
		}
		var rtb RouteTable
		if ok, _ := s.store.Get(ctx, sid, "rtb", rtbID, &rtb); !ok || !ownsAccount(rtb.AccountID, acct) || !sameRegion(rtb.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidAssociationID.NotFound", "route table association not found: "+assocID)
			return true
		}
		if subID == "" {
			writeEC2Error(w, http.StatusBadRequest, "InvalidAssociationID.NotFound", "route table association not found: "+assocID)
			return true
		}
		removed := false
		filtered := make([]string, 0, len(rtb.SubnetIDs))
		for _, x := range rtb.SubnetIDs {
			if x == subID {
				removed = true
				continue
			}
			filtered = append(filtered, x)
		}
		if !removed {
			writeEC2Error(w, http.StatusBadRequest, "InvalidAssociationID.NotFound", "route table association not found: "+assocID)
			return true
		}
		rtb.SubnetIDs = filtered
		_ = s.store.Put(ctx, sid, acct, reg, "rtb", rtb.ID, rtb)
		s.emit(sid, "rtb", rtbID)
		writeEC2XML(w, http.StatusOK, `<DisassociateRouteTableResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DisassociateRouteTableResponse>`)
		return true

	case "DeleteRouteTable":
		id := f.Get("RouteTableId")
		var rtb RouteTable
		if ok, _ := s.store.Get(ctx, sid, "rtb", id, &rtb); !ok || !ownsAccount(rtb.AccountID, acct) || !sameRegion(rtb.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidRouteTableID.NotFound", "route table not found: "+id)
			return true
		}
		if rtb.IsMain {
			writeEC2Error(w, http.StatusBadRequest, "DependencyViolation", "cannot delete main route table")
			return true
		}
		if len(rtb.SubnetIDs) > 0 {
			writeEC2Error(w, http.StatusBadRequest, "DependencyViolation", "route table has associated subnets")
			return true
		}
		_ = s.store.Delete(ctx, sid, "rtb", id)
		s.emit(sid, "rtb", id)
		writeEC2XML(w, http.StatusOK, `<DeleteRouteTableResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DeleteRouteTableResponse>`)
		return true

	case "DescribeRouteTables":
		rtbs, _ := ListTypedByAccount[RouteTable](ctx, s.store, sid, acct, "rtb")
		ids := parseListParams(f, "RouteTableId")
		filters := parseFilters(f)
		var items strings.Builder
		for _, rt := range rtbs {
			if !sameRegion(rt.Region, reg) {
				continue
			}
			if len(ids) > 0 && !slices.Contains(ids, rt.ID) {
				continue
			}
			if fv, ok := filters["route-table-id"]; ok && !slices.Contains(fv, rt.ID) {
				continue
			}
			if fv, ok := filters["vpc-id"]; ok && !slices.Contains(fv, rt.VpcID) {
				continue
			}
			if fv, ok := filters["association.main"]; ok {
				want := strconv.FormatBool(rt.IsMain)
				if !slices.Contains(fv, want) {
					continue
				}
			}
			if fv, ok := filters["association.subnet-id"]; ok {
				hit := false
				for _, sID := range rt.SubnetIDs {
					if slices.Contains(fv, sID) {
						hit = true
						break
					}
				}
				if !hit {
					continue
				}
			}
			if !matchTagFilter(filters, rt.Tags) {
				continue
			}
			var routes strings.Builder
			for _, r := range rt.Routes {
				tgwXML := ""
				if r.TransitGatewayID != "" {
					tgwXML = "<transitGatewayId>" + xmlEsc(r.TransitGatewayID) + "</transitGatewayId>"
				}
				fmt.Fprintf(&routes, `<item><destinationCidrBlock>%s</destinationCidrBlock><gatewayId>%s</gatewayId><natGatewayId>%s</natGatewayId><vpcPeeringConnectionId>%s</vpcPeeringConnectionId><vpcEndpointId>%s</vpcEndpointId>%s<state>active</state></item>`, xmlEsc(r.DestinationCidrBlock), xmlEsc(r.GatewayID), xmlEsc(r.NatGatewayID), xmlEsc(r.VpcPeeringConnectionID), xmlEsc(r.VpcEndpointID), tgwXML)
			}
			var assocs strings.Builder
			if rt.IsMain {
				fmt.Fprintf(&assocs, `<item><routeTableAssociationId>rtbassoc-%s-main</routeTableAssociationId><routeTableId>%s</routeTableId><main>true</main></item>`, rt.ID, rt.ID)
			}
			for _, sub := range rt.SubnetIDs {
				fmt.Fprintf(&assocs, `<item><routeTableAssociationId>rtbassoc-%s-%s</routeTableAssociationId><routeTableId>%s</routeTableId><subnetId>%s</subnetId><main>false</main></item>`, xmlEsc(rt.ID), xmlEsc(sub), xmlEsc(rt.ID), xmlEsc(sub))
			}
			owner := rt.AccountID
			if owner == "" {
				owner = acct
			}
			fmt.Fprintf(&items, `<item><routeTableId>%s</routeTableId><ownerId>%s</ownerId><vpcId>%s</vpcId><routeSet>%s</routeSet><associationSet>%s</associationSet>%s</item>`, rt.ID, xmlEsc(owner), rt.VpcID, routes.String(), assocs.String(), formatTagSet(rt.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeRouteTablesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><routeTableSet>%s</routeTableSet></DescribeRouteTablesResponse>`, items.String()))
		return true

	case "CreateVpcPeeringConnection":
		reqVPCID := f.Get("VpcId")
		var rv VPC
		if ok, _ := s.store.Get(ctx, sid, "vpc", reqVPCID, &rv); !ok || !ownsAccount(rv.AccountID, acct) || !sameRegion(rv.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpcID.NotFound", "vpc not found: "+reqVPCID)
			return true
		}
		pcx := VpcPeering{ID: newID("pcx"), AccountID: acct, Region: reg, RequesterVpcID: reqVPCID, AccepterVpcID: f.Get("PeerVpcId"), Status: "pending-acceptance", Tags: parseTagSpecs(f)}
		_ = s.store.Put(ctx, sid, acct, reg, "peering", pcx.ID, pcx)
		s.emit(sid, "peering", pcx.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateVpcPeeringConnectionResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><vpcPeeringConnection><vpcPeeringConnectionId>%s</vpcPeeringConnectionId><status><code>pending-acceptance</code></status>%s</vpcPeeringConnection></CreateVpcPeeringConnectionResponse>`, pcx.ID, formatTagSet(pcx.Tags)))
		return true

	case "AcceptVpcPeeringConnection":
		var pcx VpcPeering
		if ok, _ := s.store.Get(ctx, sid, "peering", f.Get("VpcPeeringConnectionId"), &pcx); !ok {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpcPeeringConnectionID.NotFound", "peering connection not found: "+f.Get("VpcPeeringConnectionId"))
			return true
		}
		var reqV, accV VPC
		_, _ = s.store.Get(ctx, sid, "vpc", pcx.RequesterVpcID, &reqV)
		_, _ = s.store.Get(ctx, sid, "vpc", pcx.AccepterVpcID, &accV)
		if !ownsAccount(pcx.AccountID, acct) && !ownsAccount(reqV.AccountID, acct) && !ownsAccount(accV.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpcPeeringConnectionID.NotFound", "peering connection not found: "+f.Get("VpcPeeringConnectionId"))
			return true
		}
		pcx.Status = "active"
		ownerAcct := pcx.AccountID
		if ownerAcct == "" {
			ownerAcct = reqV.AccountID
		}
		_ = s.store.Put(ctx, sid, ownerAcct, reg, "peering", pcx.ID, pcx)
		s.emit(sid, "peering", pcx.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<AcceptVpcPeeringConnectionResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><vpcPeeringConnection><vpcPeeringConnectionId>%s</vpcPeeringConnectionId><status><code>active</code></status></vpcPeeringConnection></AcceptVpcPeeringConnectionResponse>`, pcx.ID))
		return true

	case "DescribeVpcPeeringConnections":
		pcxs, _ := ListTypedByAccount[VpcPeering](ctx, s.store, sid, acct, "peering")
		var items strings.Builder
		for _, x := range pcxs {
			if reg != "" && x.Region != "" && x.Region != reg {
				continue
			}
			fmt.Fprintf(&items, `<item><vpcPeeringConnectionId>%s</vpcPeeringConnectionId><requesterVpcInfo><vpcId>%s</vpcId></requesterVpcInfo><accepterVpcInfo><vpcId>%s</vpcId></accepterVpcInfo><status><code>%s</code></status>%s</item>`, x.ID, xmlEsc(x.RequesterVpcID), xmlEsc(x.AccepterVpcID), x.Status, formatTagSet(x.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeVpcPeeringConnectionsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><vpcPeeringConnectionSet>%s</vpcPeeringConnectionSet></DescribeVpcPeeringConnectionsResponse>`, items.String()))
		return true

	case "DeleteVpcPeeringConnection":
		id := f.Get("VpcPeeringConnectionId")
		var pcx VpcPeering
		if ok, _ := s.store.Get(ctx, sid, "peering", id, &pcx); !ok {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpcPeeringConnectionID.NotFound", "peering connection not found: "+id)
			return true
		}
		var reqV, accV VPC
		_, _ = s.store.Get(ctx, sid, "vpc", pcx.RequesterVpcID, &reqV)
		_, _ = s.store.Get(ctx, sid, "vpc", pcx.AccepterVpcID, &accV)
		if !ownsAccount(pcx.AccountID, acct) && !ownsAccount(reqV.AccountID, acct) && !ownsAccount(accV.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpcPeeringConnectionID.NotFound", "peering connection not found: "+id)
			return true
		}
		_ = s.store.Delete(ctx, sid, "peering", id)
		s.emit(sid, "peering", id)
		writeEC2XML(w, http.StatusOK, `<DeleteVpcPeeringConnectionResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DeleteVpcPeeringConnectionResponse>`)
		return true

	case "CreateSecurityGroup":
		vpcID := f.Get("VpcId")
		var v VPC
		if ok, _ := s.store.Get(ctx, sid, "vpc", vpcID, &v); !ok || !ownsAccount(v.AccountID, acct) || !sameRegion(v.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpcID.NotFound", "vpc not found: "+vpcID)
			return true
		}
		sg := SecurityGroup{
			ID: newID("sg"), VpcID: vpcID, AccountID: acct, Region: reg,
			Name: f.Get("GroupName"), Description: f.Get("GroupDescription"),
			Egress: []SGRule{{Protocol: "-1", CidrIP: "0.0.0.0/0"}},
			Tags:   parseTagSpecs(f),
		}
		_ = s.store.Put(ctx, sid, acct, reg, "sg", sg.ID, sg)
		s.emit(sid, "sg", sg.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateSecurityGroupResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return><groupId>%s</groupId></CreateSecurityGroupResponse>`, sg.ID))
		return true

	case "DescribeSecurityGroups":
		sgs, _ := ListTypedByAccount[SecurityGroup](ctx, s.store, sid, acct, "sg")
		ids := parseListParams(f, "GroupId")
		names := parseListParams(f, "GroupName")
		filters := parseFilters(f)
		formatRules := func(rules []SGRule) string {
			var rb strings.Builder
			for _, rl := range rules {
				var ranges, pairs strings.Builder
				if rl.CidrIP != "" {
					fmt.Fprintf(&ranges, `<item><cidrIp>%s</cidrIp></item>`, xmlEsc(rl.CidrIP))
				}
				if rl.SourceSecurityGroupID != "" {
					fmt.Fprintf(&pairs, `<item><groupId>%s</groupId><userId>%s</userId></item>`, xmlEsc(rl.SourceSecurityGroupID), xmlEsc(acct))
				}
				fmt.Fprintf(&rb, `<item><ipProtocol>%s</ipProtocol><fromPort>%d</fromPort><toPort>%d</toPort><ipRanges>%s</ipRanges><groups>%s</groups></item>`,
					xmlEsc(rl.Protocol), rl.FromPort, rl.ToPort, ranges.String(), pairs.String())
			}
			return rb.String()
		}
		var items strings.Builder
		for _, g := range sgs {
			if !sameRegion(g.Region, reg) {
				continue
			}
			if len(ids) > 0 && !slices.Contains(ids, g.ID) {
				continue
			}
			if len(names) > 0 && !slices.Contains(names, g.Name) {
				continue
			}
			if fv, ok := filters["group-id"]; ok && !slices.Contains(fv, g.ID) {
				continue
			}
			if fv, ok := filters["group-name"]; ok && !slices.Contains(fv, g.Name) {
				continue
			}
			if fv, ok := filters["vpc-id"]; ok && !slices.Contains(fv, g.VpcID) {
				continue
			}
			if !matchTagFilter(filters, g.Tags) {
				continue
			}
			owner := g.AccountID
			if owner == "" {
				owner = acct
			}
			fmt.Fprintf(&items, `<item><groupId>%s</groupId><ownerId>%s</ownerId><groupName>%s</groupName><vpcId>%s</vpcId><groupDescription>%s</groupDescription><ipPermissions>%s</ipPermissions><ipPermissionsEgress>%s</ipPermissionsEgress>%s</item>`,
				g.ID, xmlEsc(owner), xmlEsc(g.Name), g.VpcID, xmlEsc(g.Description), formatRules(g.Ingress), formatRules(g.Egress), formatTagSet(g.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeSecurityGroupsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><securityGroupInfo>%s</securityGroupInfo></DescribeSecurityGroupsResponse>`, items.String()))
		return true

	case "DescribeSecurityGroupRules":
		sgs, _ := ListTypedByAccount[SecurityGroup](ctx, s.store, sid, acct, "sg")
		ids := parseListParams(f, "SecurityGroupRuleId")
		filters := parseFilters(f)
		var items strings.Builder
		emitRule := func(g SecurityGroup, owner string, isEgress bool, idx int, rl SGRule) {
			rid := fmt.Sprintf("sgr-%s-%d-%t", strings.TrimPrefix(g.ID, "sg-"), idx, isEgress)
			if len(ids) > 0 && !slices.Contains(ids, rid) {
				return
			}
			if fv, ok := filters["security-group-rule-id"]; ok && !slices.Contains(fv, rid) {
				return
			}
			cidrTag := ""
			if rl.CidrIP != "" {
				cidrTag = fmt.Sprintf("<cidrIpv4>%s</cidrIpv4>", xmlEsc(rl.CidrIP))
			}
			refTag := ""
			if rl.SourceSecurityGroupID != "" {
				refTag = fmt.Sprintf("<referencedGroupInfo><groupId>%s</groupId><userId>%s</userId></referencedGroupInfo>", xmlEsc(rl.SourceSecurityGroupID), xmlEsc(owner))
			}
			fmt.Fprintf(&items, `<item><securityGroupRuleId>%s</securityGroupRuleId><groupId>%s</groupId><groupOwnerId>%s</groupOwnerId><isEgress>%t</isEgress><ipProtocol>%s</ipProtocol><fromPort>%d</fromPort><toPort>%d</toPort>%s%s</item>`,
				xmlEsc(rid), xmlEsc(g.ID), xmlEsc(owner), isEgress, xmlEsc(rl.Protocol), rl.FromPort, rl.ToPort, cidrTag, refTag)
		}
		for _, g := range sgs {
			if !sameRegion(g.Region, reg) {
				continue
			}
			owner := g.AccountID
			if owner == "" {
				owner = acct
			}
			if fv, ok := filters["group-id"]; ok && !slices.Contains(fv, g.ID) {
				continue
			}
			if fv, ok := filters["group-owner-id"]; ok && !slices.Contains(fv, owner) {
				continue
			}
			if !matchTagFilter(filters, g.Tags) {
				continue
			}
			for i, rl := range g.Ingress {
				emitRule(g, owner, false, i, rl)
			}
			for i, rl := range g.Egress {
				emitRule(g, owner, true, i, rl)
			}
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeSecurityGroupRulesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><securityGroupRuleSet>%s</securityGroupRuleSet></DescribeSecurityGroupRulesResponse>`, items.String()))
		return true

	case "AuthorizeSecurityGroupIngress", "AuthorizeSecurityGroupEgress":
		rules := parseSGRules(f)
		for _, rl := range rules {
			if err := ValidateProtocol(rl.Protocol); err != nil {
				writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", err.Error())
				return true
			}
			if err := ValidatePort(rl.FromPort); err != nil {
				writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", err.Error())
				return true
			}
			if err := ValidatePort(rl.ToPort); err != nil {
				writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", err.Error())
				return true
			}
			if rl.CidrIP != "" {
				if err := ValidateCIDR(rl.CidrIP); err != nil {
					writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", err.Error())
					return true
				}
			}
			if rl.SourceSecurityGroupID != "" {
				if err := ValidateSafeID(rl.SourceSecurityGroupID); err != nil {
					writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", err.Error())
					return true
				}
			}
		}
		var sg SecurityGroup
		if ok, _ := s.store.Get(ctx, sid, "sg", f.Get("GroupId"), &sg); !ok || !ownsAccount(sg.AccountID, acct) || !sameRegion(sg.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidGroup.NotFound", "security group not found: "+f.Get("GroupId"))
			return true
		}
		if p.Operation == "AuthorizeSecurityGroupIngress" {
			sg.Ingress = append(sg.Ingress, rules...)
		} else {
			sg.Egress = append(sg.Egress, rules...)
		}
		_ = s.store.Put(ctx, sid, acct, reg, "sg", sg.ID, sg)
		s.emit(sid, "sg", sg.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<%sResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></%sResponse>`, p.Operation, p.Operation))
		return true

	case "RevokeSecurityGroupIngress", "RevokeSecurityGroupEgress":
		var sg SecurityGroup
		if ok, _ := s.store.Get(ctx, sid, "sg", f.Get("GroupId"), &sg); !ok || !ownsAccount(sg.AccountID, acct) || !sameRegion(sg.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidGroup.NotFound", "security group not found: "+f.Get("GroupId"))
			return true
		}
		toDrop := parseSGRules(f)
		filter := func(existing []SGRule) []SGRule {
			var out []SGRule
			for _, e := range existing {
				drop := false
				for _, d := range toDrop {
					if e == d {
						drop = true
					}
				}
				if !drop {
					out = append(out, e)
				}
			}
			return out
		}
		if p.Operation == "RevokeSecurityGroupIngress" {
			sg.Ingress = filter(sg.Ingress)
		} else {
			sg.Egress = filter(sg.Egress)
		}
		_ = s.store.Put(ctx, sid, acct, reg, "sg", sg.ID, sg)
		s.emit(sid, "sg", sg.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<%sResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></%sResponse>`, p.Operation, p.Operation))
		return true

	case "DeleteSecurityGroup":
		id := f.Get("GroupId")
		var sg SecurityGroup
		if ok, _ := s.store.Get(ctx, sid, "sg", id, &sg); !ok || !ownsAccount(sg.AccountID, acct) || !sameRegion(sg.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidGroup.NotFound", "security group not found: "+id)
			return true
		}
		if sg.Name == "default" {
			writeEC2Error(w, http.StatusBadRequest, "CannotDelete", "cannot delete default security group")
			return true
		}
		_ = s.store.Delete(ctx, sid, "sg", id)
		s.emit(sid, "sg", id)
		writeEC2XML(w, http.StatusOK, `<DeleteSecurityGroupResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DeleteSecurityGroupResponse>`)
		return true

	case "CreateNetworkAcl":
		vpcID := f.Get("VpcId")
		var v VPC
		if ok, _ := s.store.Get(ctx, sid, "vpc", vpcID, &v); !ok || !ownsAccount(v.AccountID, acct) || !sameRegion(v.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVpcID.NotFound", "vpc not found: "+vpcID)
			return true
		}
		acl := NetworkAcl{
			ID: newID("acl"), VpcID: vpcID, AccountID: acct, Region: reg,
			Entries: []NACLEntry{
				{RuleNumber: 32767, Protocol: "-1", Action: "deny", Egress: false, CidrBlock: "0.0.0.0/0"},
				{RuleNumber: 32767, Protocol: "-1", Action: "deny", Egress: true, CidrBlock: "0.0.0.0/0"},
			},
			Tags: parseTagSpecs(f),
		}
		_ = s.store.Put(ctx, sid, acct, reg, "nacl", acl.ID, acl)
		s.emit(sid, "nacl", acl.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateNetworkAclResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><networkAcl><networkAclId>%s</networkAclId><ownerId>%s</ownerId><vpcId>%s</vpcId>%s</networkAcl></CreateNetworkAclResponse>`, acl.ID, xmlEsc(acct), acl.VpcID, formatTagSet(acl.Tags)))
		return true

	case "CreateNetworkAclEntry", "ReplaceNetworkAclEntry":
		proto := f.Get("Protocol")
		cidr := f.Get("CidrBlock")
		fp, _ := strconv.Atoi(f.Get("PortRange.From"))
		tp, _ := strconv.Atoi(f.Get("PortRange.To"))
		if err := ValidateProtocol(proto); err != nil {
			writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", err.Error())
			return true
		}
		if err := ValidatePort(fp); err != nil {
			writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", err.Error())
			return true
		}
		if err := ValidatePort(tp); err != nil {
			writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", err.Error())
			return true
		}
		if cidr != "" {
			if err := ValidateCIDR(cidr); err != nil {
				writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", err.Error())
				return true
			}
		}
		var acl NetworkAcl
		if ok, _ := s.store.Get(ctx, sid, "nacl", f.Get("NetworkAclId"), &acl); !ok || !ownsAccount(acl.AccountID, acct) || !sameRegion(acl.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidNetworkAclID.NotFound", "network ACL not found: "+f.Get("NetworkAclId"))
			return true
		}
		rn, _ := strconv.Atoi(f.Get("RuleNumber"))
		entry := NACLEntry{
			RuleNumber: rn,
			Protocol:   proto,
			Action:     strings.ToLower(f.Get("RuleAction")),
			Egress:     f.Get("Egress") == "true",
			CidrBlock:  cidr,
			FromPort:   fp,
			ToPort:     tp,
		}
		replaced := false
		for i := range acl.Entries {
			if acl.Entries[i].RuleNumber == entry.RuleNumber && acl.Entries[i].Egress == entry.Egress {
				acl.Entries[i] = entry
				replaced = true
			}
		}
		if !replaced {
			acl.Entries = append(acl.Entries, entry)
		}
		_ = s.store.Put(ctx, sid, acct, reg, "nacl", acl.ID, acl)
		s.emit(sid, "nacl", acl.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<%sResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></%sResponse>`, p.Operation, p.Operation))
		return true

	case "DeleteNetworkAclEntry":
		var acl NetworkAcl
		if ok, _ := s.store.Get(ctx, sid, "nacl", f.Get("NetworkAclId"), &acl); !ok || !ownsAccount(acl.AccountID, acct) || !sameRegion(acl.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidNetworkAclID.NotFound", "network ACL not found: "+f.Get("NetworkAclId"))
			return true
		}
		rn, _ := strconv.Atoi(f.Get("RuleNumber"))
		eg := f.Get("Egress") == "true"
		kept := acl.Entries[:0]
		for _, e := range acl.Entries {
			if !(e.RuleNumber == rn && e.Egress == eg) {
				kept = append(kept, e)
			}
		}
		acl.Entries = kept
		_ = s.store.Put(ctx, sid, acct, reg, "nacl", acl.ID, acl)
		s.emit(sid, "nacl", acl.ID)
		writeEC2XML(w, http.StatusOK, `<DeleteNetworkAclEntryResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DeleteNetworkAclEntryResponse>`)
		return true

	case "ReplaceNetworkAclAssociation":
		aclID := f.Get("NetworkAclId")
		subID := f.Get("SubnetId")
		var acl NetworkAcl
		if ok, _ := s.store.Get(ctx, sid, "nacl", aclID, &acl); !ok || !ownsAccount(acl.AccountID, acct) || !sameRegion(acl.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidNetworkAclID.NotFound", "network ACL not found: "+aclID)
			return true
		}
		if subID != "" {
			var sub Subnet
			if ok, _ := s.store.Get(ctx, sid, "subnet", subID, &sub); !ok || !ownsAccount(sub.AccountID, acct) || !sameRegion(sub.Region, reg) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidSubnetID.NotFound", "subnet not found: "+subID)
				return true
			}
		}
		acls, _ := ListTypedByAccount[NetworkAcl](ctx, s.store, sid, acct, "nacl")
		for _, a := range acls {
			if !sameRegion(a.Region, reg) {
				continue
			}
			changed := false
			filtered := make([]string, 0, len(a.SubnetIDs))
			for _, x := range a.SubnetIDs {
				if x == subID {
					changed = true
					continue
				}
				filtered = append(filtered, x)
			}
			a.SubnetIDs = filtered
			if a.ID == aclID && subID != "" {
				a.SubnetIDs = append(a.SubnetIDs, subID)
				changed = true
			}
			if changed {
				_ = s.store.Put(ctx, sid, acct, reg, "nacl", a.ID, a)
			}
		}
		s.emit(sid, "nacl", aclID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<ReplaceNetworkAclAssociationResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><newAssociationId>%s</newAssociationId></ReplaceNetworkAclAssociationResponse>`, newID("aclassoc")))
		return true

	case "DescribeNetworkAcls":
		acls, _ := ListTypedByAccount[NetworkAcl](ctx, s.store, sid, acct, "nacl")
		ids := parseListParams(f, "NetworkAclId")
		filters := parseFilters(f)
		var items strings.Builder
		for _, a := range acls {
			if !sameRegion(a.Region, reg) {
				continue
			}
			if len(ids) > 0 && !slices.Contains(ids, a.ID) {
				continue
			}
			if fv, ok := filters["network-acl-id"]; ok && !slices.Contains(fv, a.ID) {
				continue
			}
			if fv, ok := filters["vpc-id"]; ok && !slices.Contains(fv, a.VpcID) {
				continue
			}
			if fv, ok := filters["default"]; ok && !slices.Contains(fv, strconv.FormatBool(a.IsDefault)) {
				continue
			}
			if fv, ok := filters["association.subnet-id"]; ok {
				matched := false
				for _, subID := range a.SubnetIDs {
					if slices.Contains(fv, subID) {
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
			}
			if !matchTagFilter(filters, a.Tags) {
				continue
			}
			var entries strings.Builder
			for _, e := range a.Entries {
				portXML := ""
				if e.FromPort > 0 || e.ToPort > 0 {
					portXML = fmt.Sprintf(`<portRange><from>%d</from><to>%d</to></portRange>`, e.FromPort, e.ToPort)
				}
				fmt.Fprintf(&entries, `<item><ruleNumber>%d</ruleNumber><protocol>%s</protocol><ruleAction>%s</ruleAction><egress>%t</egress><cidrBlock>%s</cidrBlock>%s</item>`,
					e.RuleNumber, xmlEsc(e.Protocol), xmlEsc(e.Action), e.Egress, xmlEsc(e.CidrBlock), portXML)
			}
			var assocs strings.Builder
			for _, subID := range a.SubnetIDs {
				fmt.Fprintf(&assocs, `<item><networkAclId>%s</networkAclId><subnetId>%s</subnetId></item>`, a.ID, xmlEsc(subID))
			}
			owner := a.AccountID
			if owner == "" {
				owner = acct
			}
			fmt.Fprintf(&items, `<item><networkAclId>%s</networkAclId><ownerId>%s</ownerId><vpcId>%s</vpcId><default>%t</default><entrySet>%s</entrySet><associationSet>%s</associationSet>%s</item>`,
				a.ID, xmlEsc(owner), a.VpcID, a.IsDefault, entries.String(), assocs.String(), formatTagSet(a.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeNetworkAclsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><networkAclSet>%s</networkAclSet></DescribeNetworkAclsResponse>`, items.String()))
		return true

	case "DeleteNetworkAcl":
		id := f.Get("NetworkAclId")
		var acl NetworkAcl
		if ok, _ := s.store.Get(ctx, sid, "nacl", id, &acl); !ok || !ownsAccount(acl.AccountID, acct) || !sameRegion(acl.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidNetworkAclID.NotFound", "network ACL not found: "+id)
			return true
		}
		if acl.IsDefault {
			writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", "cannot delete default network ACL")
			return true
		}
		if len(acl.SubnetIDs) > 0 {
			writeEC2Error(w, http.StatusBadRequest, "DependencyViolation", "network ACL has associated subnets")
			return true
		}
		_ = s.store.Delete(ctx, sid, "nacl", id)
		s.emit(sid, "nacl", id)
		writeEC2XML(w, http.StatusOK, `<DeleteNetworkAclResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DeleteNetworkAclResponse>`)
		return true
	}
	return false
}

func parseSGRules(f map[string][]string) []SGRule {
	get := func(k string) string {
		if vs := f[k]; len(vs) > 0 {
			return vs[0]
		}
		return ""
	}
	var out []SGRule
	for i := 1; i <= 50; i++ {
		prefix := fmt.Sprintf("IpPermissions.%d.", i)
		proto := get(prefix + "IpProtocol")
		if proto == "" {
			break
		}
		fp, _ := strconv.Atoi(get(prefix + "FromPort"))
		tp, _ := strconv.Atoi(get(prefix + "ToPort"))
		matched := false
		for j := 1; j <= 20; j++ {
			if cidr := get(fmt.Sprintf("%sIpRanges.%d.CidrIp", prefix, j)); cidr != "" {
				out = append(out, SGRule{Protocol: proto, FromPort: fp, ToPort: tp, CidrIP: cidr})
				matched = true
			}
			if sg := get(fmt.Sprintf("%sGroups.%d.GroupId", prefix, j)); sg != "" {
				out = append(out, SGRule{Protocol: proto, FromPort: fp, ToPort: tp, SourceSecurityGroupID: sg})
				matched = true
			}
		}
		if !matched {
			out = append(out, SGRule{Protocol: proto, FromPort: fp, ToPort: tp})
		}
	}
	if len(out) == 0 && get("IpProtocol") != "" {
		fp, _ := strconv.Atoi(get("FromPort"))
		tp, _ := strconv.Atoi(get("ToPort"))
		out = append(out, SGRule{
			Protocol:              get("IpProtocol"),
			FromPort:              fp,
			ToPort:                tp,
			CidrIP:                get("CidrIp"),
			SourceSecurityGroupID: get("SourceSecurityGroupId"),
		})
	}
	return out
}
