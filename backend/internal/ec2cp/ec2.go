package ec2cp

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func (s *Service) handleInstances(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	f := r.Form

	switch p.Operation {
	case "RunInstances":
		subID := f.Get("SubnetId")
		var sub Subnet
		if ok, _ := s.store.Get(ctx, sid, "subnet", subID, &sub); !ok || !ownsAccount(sub.AccountID, acct) || !sameRegion(sub.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidSubnetID.NotFound", "subnet not found: "+subID)
			return true
		}
		privIP, err := AllocateNextIP(sub.CidrBlock, s.store.UsedSubnetIPs(ctx, sid, subID))
		if err != nil {
			writeEC2Error(w, http.StatusBadRequest, "InsufficientAddressCapacity", err.Error())
			return true
		}
		instType := f.Get("InstanceType")
		if instType == "" {
			instType = "t3.micro"
		}
		imgID := f.Get("ImageId")
		if imgID == "" {
			imgID = "ami-arena-al2023"
		}
		tokens := f.Get("MetadataOptions.HttpTokens")
		if tokens == "" {
			tokens = "required"
		}
		var sgs []string
		for i := 1; i <= 10; i++ {
			if sgID := f.Get(fmt.Sprintf("SecurityGroupId.%d", i)); sgID != "" {
				var sg SecurityGroup
				if ok, _ := s.store.Get(ctx, sid, "sg", sgID, &sg); !ok || !ownsAccount(sg.AccountID, acct) || !sameRegion(sg.Region, reg) {
					writeEC2Error(w, http.StatusBadRequest, "InvalidGroup.NotFound", "security group not found: "+sgID)
					return true
				}
				sgs = append(sgs, sgID)
			}
		}
		if len(sgs) == 0 {
			allSGs, _ := ListTypedByAccount[SecurityGroup](ctx, s.store, sid, acct, "sg")
			for _, g := range allSGs {
				if g.VpcID == sub.VpcID && g.Name == "default" && sameRegion(g.Region, reg) {
					sgs = []string{g.ID}
					break
				}
			}
		}
		pubIP := ""
		if f.Get("AssociatePublicIpAddress") == "true" || sub.MapPublicIPOnLaunch {
			// Scan session-wide so Public IPs never collide across accounts in reconciler.ingressTargets.
			existing, _ := ListTyped[Instance](ctx, s.store, sid, "instance")
			used := make(map[string]bool, len(existing))
			for _, ex := range existing {
				if ex.PublicIP != "" {
					used[ex.PublicIP] = true
				}
			}
			pubIP = allocatePublicIP(used, "203.0.113")
		}
		keyName := strings.TrimSpace(f.Get("KeyName"))
		if keyName != "" {
			kps, _ := ListTypedByAccount[KeyPair](ctx, s.store, sid, acct, "keypair")
			found := false
			for _, kp := range kps {
				if kp.Name == keyName && (kp.Region == "" || reg == "" || kp.Region == reg) {
					found = true
					break
				}
			}
			if !found {
				writeEC2Error(w, http.StatusBadRequest, "InvalidKeyPair.NotFound", fmt.Sprintf("The key pair '%s' does not exist", keyName))
				return true
			}
		}
		inst := Instance{
			ID:                    newID("i"),
			AccountID:             acct,
			Region:                reg,
			VpcID:                 sub.VpcID,
			SubnetID:              subID,
			AvailabilityZone:      sub.AvailabilityZone,
			ImageID:               imgID,
			InstanceType:          instType,
			KeyName:               keyName,
			PrivateIP:             privIP,
			PublicIP:              pubIP,
			SecurityGroupIDs:      sgs,
			IamInstanceProfileARN: f.Get("IamInstanceProfile.Arn"),
			UserData:              f.Get("UserData"),
			HttpTokens:            tokens,
			State:                 "running",
			LaunchTime:            time.Now().UTC().Format(time.RFC3339Nano),
			Tags:                  parseTagSpecs(f),
		}
		_ = s.store.Put(ctx, sid, acct, reg, "instance", inst.ID, inst)
		s.emit(sid, "instance", inst.ID)
		keyXML := ""
		if inst.KeyName != "" {
			keyXML = fmt.Sprintf(`<keyName>%s</keyName>`, xmlEsc(inst.KeyName))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<RunInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><instancesSet><item><instanceId>%s</instanceId><imageId>%s</imageId><instanceType>%s</instanceType>%s<vpcId>%s</vpcId><subnetId>%s</subnetId><placement><availabilityZone>%s</availabilityZone></placement><privateIpAddress>%s</privateIpAddress><ipAddress>%s</ipAddress><instanceState><code>16</code><name>running</name></instanceState>%s</item></instancesSet></RunInstancesResponse>`, inst.ID, xmlEsc(inst.ImageID), xmlEsc(inst.InstanceType), keyXML, inst.VpcID, inst.SubnetID, xmlEsc(inst.AvailabilityZone), inst.PrivateIP, inst.PublicIP, formatTagSet(inst.Tags)))
		return true

	case "DescribeInstances":
		insts, _ := ListTypedByAccount[Instance](ctx, s.store, sid, acct, "instance")
		ids := parseListParam(f, "InstanceId")
		filters := parseEC2Filters(f)
		matched := make([]Instance, 0, len(insts))
		for _, i := range insts {
			if reg != "" && i.Region != "" && i.Region != reg {
				continue
			}
			if len(ids) > 0 && !slices.Contains(ids, i.ID) {
				continue
			}
			if !matchFilter(filters, "instance-id", i.ID) ||
				!matchFilter(filters, "instance-state-name", i.State) ||
				!matchFilter(filters, "vpc-id", i.VpcID) ||
				!matchFilter(filters, "subnet-id", i.SubnetID) ||
				!matchFilter(filters, "private-ip-address", i.PrivateIP) ||
				!matchFilter(filters, "image-id", i.ImageID) ||
				!matchFilter(filters, "instance-type", i.InstanceType) ||
				!matchFilter(filters, "key-name", i.KeyName) ||
				!matchTagFilters(filters, i.Tags) {
				continue
			}
			matched = append(matched, i)
		}
		sort.Slice(matched, func(i, j int) bool { return matched[i].ID < matched[j].ID })
		page, nextTok, err := paginateSlice(matched, f, 100, 1000)
		if err != nil {
			writePaginationError(w, err)
			return true
		}
		var items strings.Builder
		for _, i := range page {
			var gs strings.Builder
			for _, sgID := range i.SecurityGroupIDs {
				fmt.Fprintf(&gs, `<item><groupId>%s</groupId></item>`, xmlEsc(sgID))
			}
			profXML := ""
			if i.IamInstanceProfileARN != "" {
				profXML = fmt.Sprintf(`<iamInstanceProfile><arn>%s</arn></iamInstanceProfile>`, xmlEsc(i.IamInstanceProfileARN))
			}
			keyXML := ""
			if i.KeyName != "" {
				keyXML = fmt.Sprintf(`<keyName>%s</keyName>`, xmlEsc(i.KeyName))
			}
			httpTok := i.HttpTokens
			if httpTok == "" {
				httpTok = "required"
			}
			fmt.Fprintf(&items, `<item><instanceId>%s</instanceId><imageId>%s</imageId><instanceType>%s</instanceType>%s<vpcId>%s</vpcId><subnetId>%s</subnetId><placement><availabilityZone>%s</availabilityZone></placement><privateIpAddress>%s</privateIpAddress><ipAddress>%s</ipAddress><instanceState><name>%s</name></instanceState><groupSet>%s</groupSet>%s<metadataOptions><httpTokens>%s</httpTokens></metadataOptions>%s</item>`,
				i.ID, xmlEsc(i.ImageID), xmlEsc(i.InstanceType), keyXML, i.VpcID, i.SubnetID, xmlEsc(i.AvailabilityZone), i.PrivateIP, i.PublicIP, i.State, gs.String(), profXML, xmlEsc(httpTok), formatTagSet(i.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><reservationSet><item><instancesSet>%s</instancesSet></item></reservationSet>%s</DescribeInstancesResponse>`, items.String(), nextTokenXML(nextTok)))
		return true

	case "StopInstances", "StartInstances", "TerminateInstances":
		newState := "stopped"
		if p.Operation == "StartInstances" {
			newState = "running"
		} else if p.Operation == "TerminateInstances" {
			newState = "terminated"
		}
		var items strings.Builder
		for i := 1; i <= 20; i++ {
			id := f.Get(fmt.Sprintf("InstanceId.%d", i))
			if id == "" {
				break
			}
			var inst Instance
			ok, _ := s.store.Get(ctx, sid, "instance", id, &inst)
			if !ok || !ownsAccount(inst.AccountID, acct) || (reg != "" && inst.Region != "" && inst.Region != reg) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidInstanceID.NotFound", "instance not found: "+id)
				return true
			}
			if p.Operation == "TerminateInstances" && inst.DisableApiTermination {
				writeEC2Error(w, http.StatusBadRequest, "OperationNotPermitted", fmt.Sprintf("The instance '%s' may not be terminated. Modify its 'disableApiTermination' instance attribute and try again.", id))
				return true
			}
			inst.State = newState
			instReg := inst.Region
			if instReg == "" {
				instReg = reg
			}
			_ = s.store.Put(ctx, sid, acct, instReg, "instance", inst.ID, inst)
			s.emit(sid, "instance", inst.ID)
			fmt.Fprintf(&items, `<item><instanceId>%s</instanceId><currentState><name>%s</name></currentState></item>`, id, newState)
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<%sResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><instancesSet>%s</instancesSet></%sResponse>`, p.Operation, items.String(), p.Operation))
		return true
	}
	return false
}
