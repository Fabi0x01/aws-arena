package ec2cp

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const maxRunInstancesCount = 50

func resolveProfileARN(acct, arn, name string) string {
	arn = strings.TrimSpace(arn)
	if arn != "" {
		return arn
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if strings.HasPrefix(name, "arn:") {
		return name
	}
	return fmt.Sprintf("arn:aws:iam::%s:instance-profile/%s", acct, name)
}

func (s *Service) handleInstances(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	f := r.Form

	switch p.Operation {
	case "RunInstances":
		// 1. Parse MinCount / MaxCount.
		minCount, maxCount := 1, 1
		rawMin := strings.TrimSpace(f.Get("MinCount"))
		rawMax := strings.TrimSpace(f.Get("MaxCount"))
		if rawMin != "" {
			n, err := strconv.Atoi(rawMin)
			if err != nil || n <= 0 {
				writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", "MinCount must be a positive integer")
				return true
			}
			minCount = n
			if rawMax == "" {
				maxCount = minCount
			}
		}
		if rawMax != "" {
			n, err := strconv.Atoi(rawMax)
			if err != nil || n <= 0 {
				writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", "MaxCount must be a positive integer")
				return true
			}
			maxCount = n
		}
		if minCount > maxCount {
			writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", "MinCount cannot be greater than MaxCount")
			return true
		}
		if maxCount > maxRunInstancesCount {
			writeEC2Error(w, http.StatusBadRequest, "InstanceLimitExceeded", fmt.Sprintf("MaxCount cannot exceed %d", maxRunInstancesCount))
			return true
		}

		// 2. Resolve optional LaunchTemplate.
		var ltVer *LaunchTemplateVersion
		ltID := strings.TrimSpace(f.Get("LaunchTemplate.LaunchTemplateId"))
		ltName := strings.TrimSpace(f.Get("LaunchTemplate.LaunchTemplateName"))
		if ltID != "" || ltName != "" {
			_, ver, err := ResolveLaunchTemplate(ctx, s.store, sid, acct, reg, ltID, ltName, f.Get("LaunchTemplate.Version"))
			if err != nil {
				code, msg, ok := strings.Cut(err.Error(), ": ")
				if !ok {
					code, msg = "InvalidLaunchTemplateId.NotFound", err.Error()
				}
				writeEC2Error(w, http.StatusBadRequest, code, msg)
				return true
			}
			ltVer = ver
		}

		// 3. Resolve SubnetId (also check NetworkInterface.1.SubnetId used by AWS CLI --associate-public-ip-address).
		subID := strings.TrimSpace(f.Get("SubnetId"))
		if subID == "" {
			subID = strings.TrimSpace(f.Get("NetworkInterface.1.SubnetId"))
		}
		var sub Subnet
		if subID == "" {
			allVPCs, _ := ListTypedByAccount[VPC](ctx, s.store, sid, acct, "vpc")
			allSubs, _ := ListTypedByAccount[Subnet](ctx, s.store, sid, acct, "subnet")
			defaultVPCs := map[string]bool{}
			for _, v := range allVPCs {
				if sameRegion(v.Region, reg) && v.Tags["aws-arena:default"] == "true" {
					defaultVPCs[v.ID] = true
				}
			}
			sort.Slice(allSubs, func(i, j int) bool { return allSubs[i].ID < allSubs[j].ID })
			var fallback *Subnet
			for i := range allSubs {
				cand := &allSubs[i]
				if !sameRegion(cand.Region, reg) {
					continue
				}
				if defaultVPCs[cand.VpcID] {
					sub = *cand
					subID = cand.ID
					break
				}
				if fallback == nil {
					fallback = cand
				}
			}
			if subID == "" && fallback != nil {
				sub = *fallback
				subID = fallback.ID
			}
			if subID == "" {
				writeEC2Error(w, http.StatusBadRequest, "InvalidSubnetID.NotFound", "no subnet found in default VPC")
				return true
			}
		} else {
			if ok, _ := s.store.Get(ctx, sid, "subnet", subID, &sub); !ok || (!ownsAccount(sub.AccountID, acct) && !s.isResourceSharedWith(ctx, sid, ec2ARN(sub.Region, sub.AccountID, "subnet", sub.ID), acct)) || !sameRegion(sub.Region, reg) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidSubnetID.NotFound", "subnet not found: "+subID)
				return true
			}
		}

		// 4. Merge LaunchTemplate defaults with explicit request overrides.
		instType := strings.TrimSpace(f.Get("InstanceType"))
		if instType == "" && ltVer != nil {
			instType = ltVer.InstanceType
		}
		if instType == "" {
			instType = "t3.micro"
		}
		imgID := strings.TrimSpace(f.Get("ImageId"))
		if imgID == "" && ltVer != nil {
			imgID = ltVer.ImageID
		}
		if imgID == "" {
			imgID = "ami-arena-al2023"
		}
		isBuiltInAMI := false
		for _, bi := range BuiltInImages(reg) {
			if bi.ID == imgID {
				isBuiltInAMI = true
				break
			}
		}
		if !isBuiltInAMI {
			var img Image
			if ok, _ := s.store.Get(ctx, sid, "image", imgID, &img); !ok || !ownsAccount(img.AccountID, acct) || !sameRegion(img.Region, reg) || img.State == "deregistered" {
				writeEC2Error(w, http.StatusBadRequest, "InvalidAMIID.NotFound", "image not found: "+imgID)
				return true
			}
		}
		tokens := f.Get("MetadataOptions.HttpTokens")
		if tokens == "" {
			tokens = "required"
		}
		keyName := strings.TrimSpace(f.Get("KeyName"))
		if keyName == "" && ltVer != nil {
			keyName = ltVer.KeyName
		}
		userData := f.Get("UserData")
		if userData == "" && ltVer != nil {
			userData = ltVer.UserData
		}
		profileARN := resolveProfileARN(acct, f.Get("IamInstanceProfile.Arn"), f.Get("IamInstanceProfile.Name"))
		if profileARN == "" && ltVer != nil {
			profileARN = resolveProfileARN(acct, "", ltVer.IamInstanceProfile)
		}

		var sgCandidates []string
		for i := 1; i <= 10; i++ {
			if sgID := f.Get(fmt.Sprintf("SecurityGroupId.%d", i)); sgID != "" {
				sgCandidates = append(sgCandidates, sgID)
			}
		}
		if len(sgCandidates) == 0 {
			for i := 1; i <= 10; i++ {
				if sgID := f.Get(fmt.Sprintf("NetworkInterface.1.SecurityGroupId.%d", i)); sgID != "" {
					sgCandidates = append(sgCandidates, sgID)
				} else if sgID := f.Get(fmt.Sprintf("NetworkInterface.1.Groups.%d", i)); sgID != "" {
					sgCandidates = append(sgCandidates, sgID)
				}
			}
		}
		if len(sgCandidates) == 0 && ltVer != nil && len(ltVer.SecurityGroupIDs) > 0 {
			sgCandidates = append(sgCandidates, ltVer.SecurityGroupIDs...)
		}
		var sgs []string
		subOwner := sub.AccountID
		if subOwner == "" {
			subOwner = acct
		}
		for _, sgID := range sgCandidates {
			var sg SecurityGroup
			if ok, _ := s.store.Get(ctx, sid, "sg", sgID, &sg); !ok || (!ownsAccount(sg.AccountID, acct) && sg.VpcID != sub.VpcID) || !sameRegion(sg.Region, reg) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidGroup.NotFound", "security group not found: "+sgID)
				return true
			}
			sgs = append(sgs, sgID)
		}
		if len(sgs) == 0 {
			allSGs, _ := ListTypedByAccount[SecurityGroup](ctx, s.store, sid, subOwner, "sg")
			for _, g := range allSGs {
				if g.VpcID == sub.VpcID && g.Name == "default" && sameRegion(g.Region, reg) {
					sgs = []string{g.ID}
					break
				}
			}
		}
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

		// 5. Parse & validate BlockDeviceMappings (explicit overrides LT if provided).
		bdms := parseBlockDeviceMappings(f, "BlockDeviceMapping")
		if len(bdms) == 0 && ltVer != nil && len(ltVer.BlockDeviceMappings) > 0 {
			bdms = ltVer.BlockDeviceMappings
		}
		snapByID := map[string]Snapshot{}
		for _, bdm := range bdms {
			if bdm.SnapshotID == "" {
				continue
			}
			var snap Snapshot
			if ok, _ := s.store.Get(ctx, sid, "snapshot", bdm.SnapshotID, &snap); !ok || !ownsAccount(snap.AccountID, acct) || !sameRegion(snap.Region, reg) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidSnapshot.NotFound", "snapshot not found: "+bdm.SnapshotID)
				return true
			}
			snapByID[bdm.SnapshotID] = snap
		}

		s.mu.Lock()
		volEnsureHook := s.volumeEnsureHook
		snapRestoreHook := s.snapshotRestoreHook
		volRemoveHook := s.volumeRemoveHook
		s.mu.Unlock()

		wantPub := f.Get("AssociatePublicIpAddress") == "true" || f.Get("NetworkInterface.1.AssociatePublicIpAddress") == "true" || sub.MapPublicIPOnLaunch
		usedPriv := s.store.UsedSubnetIPs(ctx, sid, subID)
		usedPub := map[string]bool{}
		if wantPub {
			// Scan session-wide so Public IPs never collide across accounts in reconciler.ingressTargets.
			existing, _ := ListTyped[Instance](ctx, s.store, sid, "instance")
			for _, ex := range existing {
				if ex.PublicIP != "" {
					usedPub[ex.PublicIP] = true
				}
			}
		}
		tags := parseTagSpecs(f)
		launchTime := time.Now().UTC().Format(time.RFC3339Nano)
		var launched []Instance
		var createdVolIDs []string
		type pendingEvent struct {
			kind string
			id   string
		}
		var pendingEvents []pendingEvent
		for idx := 0; idx < maxCount; idx++ {
			privIP, err := AllocateNextIP(sub.CidrBlock, usedPriv)
			if err != nil {
				if len(launched) < minCount {
					for _, prev := range launched {
						_ = s.store.Delete(ctx, sid, "instance", prev.ID)
					}
					for _, vid := range createdVolIDs {
						_ = s.store.Delete(ctx, sid, "volume", vid)
						if volRemoveHook != nil {
							_ = volRemoveHook(ctx, sid, vid)
						}
					}
					writeEC2Error(w, http.StatusBadRequest, "InsufficientAddressCapacity", err.Error())
					return true
				}
				break
			}
			usedPriv[privIP] = true
			pubIP := ""
			if wantPub {
				pubIP = allocatePublicIP(usedPub, "203.0.113")
				if pubIP != "" {
					usedPub[pubIP] = true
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
				SecurityGroupIDs:      append([]string(nil), sgs...),
				IamInstanceProfileARN: profileARN,
				UserData:              userData,
				HttpTokens:            tokens,
				State:                 "running",
				LaunchTime:            launchTime,
				Tags:                  tags,
			}
			_ = s.store.Put(ctx, sid, acct, reg, "instance", inst.ID, inst)
			launched = append(launched, inst)
			for _, bdm := range bdms {
				size := bdm.VolumeSize
				encrypted := bdm.Encrypted
				kmsKey := bdm.KmsKeyID
				if bdm.SnapshotID != "" {
					sn := snapByID[bdm.SnapshotID]
					if size <= 0 {
						size = sn.SizeGB
					}
					if !encrypted && sn.Encrypted {
						encrypted = true
					}
					if kmsKey == "" {
						kmsKey = sn.KmsKeyID
					}
				}
				if size <= 0 {
					size = 8
				}
				volType := bdm.VolumeType
				if volType == "" {
					volType = "gp3"
				}
				vol := Volume{
					ID:                  newID("vol"),
					AccountID:           acct,
					Region:              reg,
					AvailabilityZone:    sub.AvailabilityZone,
					SizeGB:              size,
					VolumeType:          volType,
					Iops:                bdm.Iops,
					Encrypted:           encrypted,
					KmsKeyID:            kmsKey,
					SnapshotID:          bdm.SnapshotID,
					DeleteOnTermination: bdm.DeleteOnTermination,
					State:               "in-use",
					InstanceID:          inst.ID,
					Device:              bdm.DeviceName,
				}
				_ = s.store.Put(ctx, sid, acct, reg, "volume", vol.ID, vol)
				createdVolIDs = append(createdVolIDs, vol.ID)
				if bdm.SnapshotID != "" && snapRestoreHook != nil {
					if err := snapRestoreHook(ctx, sid, bdm.SnapshotID, vol.ID); err != nil {
						for _, prev := range launched {
							_ = s.store.Delete(ctx, sid, "instance", prev.ID)
						}
						for _, vid := range createdVolIDs {
							_ = s.store.Delete(ctx, sid, "volume", vid)
							if volRemoveHook != nil {
								_ = volRemoveHook(ctx, sid, vid)
							}
						}
						writeEC2Error(w, http.StatusInternalServerError, "InternalError", err.Error())
						return true
					}
				} else if volEnsureHook != nil {
					_ = volEnsureHook(ctx, sid, vol.ID)
				}
				pendingEvents = append(pendingEvents, pendingEvent{"volume", vol.ID})
			}
			pendingEvents = append(pendingEvents, pendingEvent{"instance", inst.ID})
		}
		for _, ev := range pendingEvents {
			s.emit(sid, ev.kind, ev.id)
		}

		var items strings.Builder
		for _, inst := range launched {
			keyXML := ""
			if inst.KeyName != "" {
				keyXML = fmt.Sprintf(`<keyName>%s</keyName>`, xmlEsc(inst.KeyName))
			}
			profXML := ""
			if inst.IamInstanceProfileARN != "" {
				profXML = fmt.Sprintf(`<iamInstanceProfile><arn>%s</arn></iamInstanceProfile>`, xmlEsc(inst.IamInstanceProfileARN))
			}
			fmt.Fprintf(&items, `<item><instanceId>%s</instanceId><imageId>%s</imageId><instanceType>%s</instanceType>%s<launchTime>%s</launchTime><vpcId>%s</vpcId><subnetId>%s</subnetId><placement><availabilityZone>%s</availabilityZone></placement><privateIpAddress>%s</privateIpAddress><ipAddress>%s</ipAddress><instanceState><code>16</code><name>running</name></instanceState>%s%s</item>`,
				inst.ID, xmlEsc(inst.ImageID), xmlEsc(inst.InstanceType), keyXML, xmlEsc(inst.LaunchTime), inst.VpcID, inst.SubnetID, xmlEsc(inst.AvailabilityZone), inst.PrivateIP, inst.PublicIP, profXML, formatTagSet(inst.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<RunInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><instancesSet>%s</instancesSet></RunInstancesResponse>`, items.String()))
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
			ltXML := ""
			if i.LaunchTime != "" {
				ltXML = fmt.Sprintf(`<launchTime>%s</launchTime>`, xmlEsc(i.LaunchTime))
			}
			httpTok := i.HttpTokens
			if httpTok == "" {
				httpTok = "required"
			}
			fmt.Fprintf(&items, `<item><instanceId>%s</instanceId><imageId>%s</imageId><instanceType>%s</instanceType>%s%s<vpcId>%s</vpcId><subnetId>%s</subnetId><placement><availabilityZone>%s</availabilityZone></placement><privateIpAddress>%s</privateIpAddress><ipAddress>%s</ipAddress><instanceState><name>%s</name></instanceState><groupSet>%s</groupSet>%s<metadataOptions><httpTokens>%s</httpTokens></metadataOptions>%s</item>`,
				i.ID, xmlEsc(i.ImageID), xmlEsc(i.InstanceType), keyXML, ltXML, i.VpcID, i.SubnetID, xmlEsc(i.AvailabilityZone), i.PrivateIP, i.PublicIP, i.State, gs.String(), profXML, xmlEsc(httpTok), formatTagSet(i.Tags))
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
		s.mu.Lock()
		volRemoveHook := s.volumeRemoveHook
		s.mu.Unlock()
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
			if (p.Operation == "StartInstances" || p.Operation == "StopInstances") && inst.State == "terminated" {
				action := "started"
				if p.Operation == "StopInstances" {
					action = "stopped"
				}
				writeEC2Error(w, http.StatusBadRequest, "IncorrectInstanceState", fmt.Sprintf("instance %s is terminated and cannot be %s", id, action))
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
			if p.Operation == "TerminateInstances" {
				vols, _ := ListTypedByAccount[Volume](ctx, s.store, sid, acct, "volume")
				for _, v := range vols {
					if v.InstanceID != inst.ID || !sameRegion(v.Region, instReg) {
						continue
					}
					if v.DeleteOnTermination {
						_ = s.store.Delete(ctx, sid, "volume", v.ID)
						if volRemoveHook != nil {
							_ = volRemoveHook(ctx, sid, v.ID)
						}
					} else {
						v.InstanceID = ""
						v.Device = ""
						v.State = "available"
						vReg := v.Region
						if vReg == "" {
							vReg = instReg
						}
						_ = s.store.Put(ctx, sid, acct, vReg, "volume", v.ID, v)
					}
					s.emit(sid, "volume", v.ID)
				}
			}
			s.emit(sid, "instance", inst.ID)
			fmt.Fprintf(&items, `<item><instanceId>%s</instanceId><currentState><name>%s</name></currentState></item>`, id, newState)
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<%sResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><instancesSet>%s</instancesSet></%sResponse>`, p.Operation, items.String(), p.Operation))
		return true
	}
	return false
}
