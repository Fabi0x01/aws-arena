package ec2cp

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func resourceKindFromID(resID string) (kind, resType string, ok bool) {
	switch {
	case strings.HasPrefix(resID, "i-"):
		return "instance", "instance", true
	case strings.HasPrefix(resID, "vpc-"):
		return "vpc", "vpc", true
	case strings.HasPrefix(resID, "subnet-"):
		return "subnet", "subnet", true
	case strings.HasPrefix(resID, "vol-"):
		return "volume", "volume", true
	case strings.HasPrefix(resID, "rtb-"):
		return "rtb", "route-table", true
	case strings.HasPrefix(resID, "sg-"):
		return "sg", "security-group", true
	case strings.HasPrefix(resID, "igw-"):
		return "igw", "internet-gateway", true
	case strings.HasPrefix(resID, "nat-"):
		return "nat", "natgateway", true
	case strings.HasPrefix(resID, "eipalloc-"):
		return "eip", "elastic-ip", true
	case strings.HasPrefix(resID, "acl-"):
		return "nacl", "network-acl", true
	case strings.HasPrefix(resID, "pcx-"):
		return "peering", "vpc-peering-connection", true
	case strings.HasPrefix(resID, "vpce-"):
		return "vpce", "vpc-endpoint", true
	case strings.HasPrefix(resID, "snap-"):
		return "snapshot", "snapshot", true
	case strings.HasPrefix(resID, "key-"):
		return "keypair", "key-pair", true
	case strings.HasPrefix(resID, "ami-"):
		return "image", "image", true
	case strings.HasPrefix(resID, "fl-"):
		return "flowlog", "vpc-flow-log", true
	case strings.HasPrefix(resID, "tgw-attach-"):
		return "tgw_attach", "transit-gateway-attachment", true
	case strings.HasPrefix(resID, "tgw-rtb-"):
		return "tgw_rtb", "transit-gateway-route-table", true
	case strings.HasPrefix(resID, "tgw-"):
		return "tgw", "transit-gateway", true
	case strings.HasPrefix(resID, "lt-"):
		return "launch_template", "launch-template", true
	default:
		return "", "", false
	}
}

func applyTagUpdate(tags *map[string]string, setTags map[string]string, delKeys []string) {
	if *tags == nil && len(setTags) > 0 {
		*tags = map[string]string{}
	}
	for k, v := range setTags {
		(*tags)[k] = v
	}
	if *tags != nil {
		for _, k := range delKeys {
			delete(*tags, k)
		}
	}
}

func (s *Service) mutateResourceTags(ctx context.Context, sid, acct, fallbackReg, resID string, setTags map[string]string, delKeys []string) {
	kind, _, ok := resourceKindFromID(resID)
	if !ok {
		return
	}
	keepReg := func(r string) string {
		if r != "" {
			return r
		}
		return fallbackReg
	}
	sameReg := func(r string) bool {
		return fallbackReg == "" || r == "" || r == fallbackReg
	}
	switch kind {
	case "instance":
		var v Instance
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "vpc":
		var v VPC
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "subnet":
		var v Subnet
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "volume":
		var v Volume
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "rtb":
		var v RouteTable
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "sg":
		var v SecurityGroup
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "igw":
		var v InternetGateway
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "nat":
		var v NatGateway
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "eip":
		var v ElasticIP
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.AllocationID, v)
		}
	case "nacl":
		var v NetworkAcl
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "peering":
		var v VpcPeering
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "vpce":
		var v VpcEndpoint
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "snapshot":
		var v Snapshot
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "keypair":
		var v KeyPair
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "image":
		var v Image
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "flowlog":
		var v FlowLog
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "tgw":
		var v TransitGateway
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "tgw_attach":
		var v TransitGatewayVpcAttachment
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "tgw_rtb":
		var v TransitGatewayRouteTable
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	case "launch_template":
		var v LaunchTemplate
		if ok, _ := s.store.Get(ctx, sid, kind, resID, &v); ok && ownsAccount(v.AccountID, acct) && sameReg(v.Region) {
			applyTagUpdate(&v.Tags, setTags, delKeys)
			_ = s.store.Put(ctx, sid, acct, keepReg(v.Region), kind, v.ID, v)
		}
	}
}

func (s *Service) handleEBSAndTags(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	f := r.Form

	switch p.Operation {
	case "CreateVolume":
		snapID := strings.TrimSpace(f.Get("SnapshotId"))
		var srcSnap Snapshot
		if snapID != "" {
			if ok, _ := s.store.Get(ctx, sid, "snapshot", snapID, &srcSnap); !ok || !ownsAccount(srcSnap.AccountID, acct) || !sameRegion(srcSnap.Region, reg) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidSnapshot.NotFound", "snapshot not found: "+snapID)
				return true
			}
		}
		encrypted := f.Get("Encrypted") == "true"
		kmsKey := f.Get("KmsKeyId")
		if snapID != "" {
			if !encrypted && srcSnap.Encrypted {
				encrypted = true
			}
			if kmsKey == "" {
				kmsKey = srcSnap.KmsKeyID
			}
		}
		if encrypted && s.eval != nil {
			res := kmsKey
			if res == "" {
				res = "*"
			}
			dec := s.eval.Evaluate(ctx, sid, iam.EvalRequest{
				AccountID: acct, PrincipalARN: caller.PrincipalARN, Action: "kms:GenerateDataKey", Resource: res, SessionPolicy: caller.SessionPolicy,
			})
			if !dec.Allowed {
				writeEC2Error(w, http.StatusForbidden, "UnauthorizedOperation", "caller lacks kms:GenerateDataKey for encrypted EBS volume")
				return true
			}
		}
		size, _ := strconv.Atoi(f.Get("Size"))
		if size <= 0 && srcSnap.SizeGB > 0 {
			size = srcSnap.SizeGB
		}
		if size <= 0 {
			size = 8
		}
		volType := f.Get("VolumeType")
		if volType == "" {
			volType = "gp3"
		}
		iops, _ := strconv.Atoi(f.Get("Iops"))
		vol := Volume{
			ID: newID("vol"), AccountID: acct, Region: reg, AvailabilityZone: f.Get("AvailabilityZone"),
			SizeGB: size, VolumeType: volType, Iops: iops, Encrypted: encrypted, KmsKeyID: kmsKey,
			SnapshotID: snapID, State: "available", Tags: parseTagSpecs(f),
		}
		_ = s.store.Put(ctx, sid, acct, reg, "volume", vol.ID, vol)
		s.mu.Lock()
		snapRestoreHook := s.snapshotRestoreHook
		volEnsureHook := s.volumeEnsureHook
		s.mu.Unlock()
		if snapID != "" && snapRestoreHook != nil {
			if err := snapRestoreHook(ctx, sid, snapID, vol.ID); err != nil {
				_ = s.store.Delete(ctx, sid, "volume", vol.ID)
				writeEC2Error(w, http.StatusInternalServerError, "InternalError", fmt.Sprintf("failed restoring volume from snapshot %s: %v", snapID, err))
				return true
			}
		} else if volEnsureHook != nil {
			_ = volEnsureHook(ctx, sid, vol.ID)
		}
		s.emit(sid, "volume", vol.ID)
		snapXML := ""
		if vol.SnapshotID != "" {
			snapXML = fmt.Sprintf(`<snapshotId>%s</snapshotId>`, xmlEsc(vol.SnapshotID))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateVolumeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><volumeId>%s</volumeId><size>%d</size><volumeType>%s</volumeType><iops>%d</iops><availabilityZone>%s</availabilityZone>%s<encrypted>%t</encrypted><kmsKeyId>%s</kmsKeyId><status>available</status>%s</CreateVolumeResponse>`, vol.ID, vol.SizeGB, xmlEsc(vol.VolumeType), vol.Iops, xmlEsc(vol.AvailabilityZone), snapXML, vol.Encrypted, xmlEsc(vol.KmsKeyID), formatTagSet(vol.Tags)))
		return true

	case "ModifyVolume":
		id := f.Get("VolumeId")
		var vol Volume
		if ok, _ := s.store.Get(ctx, sid, "volume", id, &vol); !ok || !ownsAccount(vol.AccountID, acct) || (reg != "" && vol.Region != "" && vol.Region != reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVolume.NotFound", "volume not found: "+id)
			return true
		}
		if szStr := f.Get("Size"); szStr != "" {
			newSize, err := strconv.Atoi(szStr)
			if err != nil || newSize < vol.SizeGB {
				writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", fmt.Sprintf("new size must be >= current size (%d GiB)", vol.SizeGB))
				return true
			}
			vol.SizeGB = newSize
		}
		if vt := f.Get("VolumeType"); vt != "" {
			vol.VolumeType = vt
		}
		if iopsStr := f.Get("Iops"); iopsStr != "" {
			n, err := strconv.Atoi(iopsStr)
			if err != nil || n <= 0 {
				writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", "Iops must be a positive integer")
				return true
			}
			vol.Iops = n
		}
		volReg := vol.Region
		if volReg == "" {
			volReg = reg
		}
		_ = s.store.Put(ctx, sid, acct, volReg, "volume", vol.ID, vol)
		s.emit(sid, "volume", vol.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<ModifyVolumeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><volumeModification><volumeId>%s</volumeId><modificationState>completed</modificationState><targetSize>%d</targetSize><targetVolumeType>%s</targetVolumeType><targetIops>%d</targetIops></volumeModification></ModifyVolumeResponse>`, vol.ID, vol.SizeGB, xmlEsc(vol.VolumeType), vol.Iops))
		return true

	case "AttachVolume":
		var vol Volume
		if ok, _ := s.store.Get(ctx, sid, "volume", f.Get("VolumeId"), &vol); !ok || !ownsAccount(vol.AccountID, acct) || !sameRegion(vol.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVolume.NotFound", "volume not found: "+f.Get("VolumeId"))
			return true
		}
		if vol.State != "available" {
			writeEC2Error(w, http.StatusBadRequest, "VolumeInUse", fmt.Sprintf("volume %s is already attached to %s", vol.ID, vol.InstanceID))
			return true
		}
		var inst Instance
		if ok, _ := s.store.Get(ctx, sid, "instance", f.Get("InstanceId"), &inst); !ok || !ownsAccount(inst.AccountID, acct) || !sameRegion(inst.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidInstanceID.NotFound", "instance not found: "+f.Get("InstanceId"))
			return true
		}
		if inst.State == "terminated" {
			writeEC2Error(w, http.StatusBadRequest, "IncorrectInstanceState", fmt.Sprintf("instance %s is terminated", inst.ID))
			return true
		}
		if vol.AvailabilityZone != "" && inst.AvailabilityZone != "" && vol.AvailabilityZone != inst.AvailabilityZone {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVolume.ZoneMismatch", fmt.Sprintf("The volume '%s' is not in the same availability zone as instance '%s'", vol.ID, inst.ID))
			return true
		}
		vol.InstanceID = inst.ID
		vol.Device = f.Get("Device")
		vol.State = "in-use"
		volReg := vol.Region
		if volReg == "" {
			volReg = reg
		}
		_ = s.store.Put(ctx, sid, acct, volReg, "volume", vol.ID, vol)
		s.emit(sid, "volume", vol.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<AttachVolumeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><volumeId>%s</volumeId><instanceId>%s</instanceId><device>%s</device><status>attached</status></AttachVolumeResponse>`, vol.ID, vol.InstanceID, xmlEsc(vol.Device)))
		return true

	case "DetachVolume":
		var vol Volume
		if ok, _ := s.store.Get(ctx, sid, "volume", f.Get("VolumeId"), &vol); !ok || !ownsAccount(vol.AccountID, acct) || !sameRegion(vol.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVolume.NotFound", "volume not found: "+f.Get("VolumeId"))
			return true
		}
		vol.InstanceID = ""
		vol.Device = ""
		vol.State = "available"
		volReg := vol.Region
		if volReg == "" {
			volReg = reg
		}
		_ = s.store.Put(ctx, sid, acct, volReg, "volume", vol.ID, vol)
		s.emit(sid, "volume", vol.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DetachVolumeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><volumeId>%s</volumeId><status>detached</status></DetachVolumeResponse>`, vol.ID))
		return true

	case "DescribeVolumes":
		vols, _ := ListTypedByAccount[Volume](ctx, s.store, sid, acct, "volume")
		ids := parseListParam(f, "VolumeId")
		filters := parseEC2Filters(f)
		matched := make([]Volume, 0, len(vols))
		for _, v := range vols {
			if reg != "" && v.Region != "" && v.Region != reg {
				continue
			}
			if len(ids) > 0 && !slices.Contains(ids, v.ID) {
				continue
			}
			vt := v.VolumeType
			if vt == "" {
				vt = "gp3"
			}
			if !matchFilter(filters, "volume-id", v.ID) ||
				!matchFilter(filters, "status", v.State) ||
				!matchFilter(filters, "size", strconv.Itoa(v.SizeGB)) ||
				!matchFilter(filters, "volume-type", vt) ||
				!matchFilter(filters, "availability-zone", v.AvailabilityZone) ||
				!matchTagFilters(filters, v.Tags) {
				continue
			}
			if _, ok := filters["attachment.instance-id"]; ok {
				if v.InstanceID == "" || !matchFilter(filters, "attachment.instance-id", v.InstanceID) {
					continue
				}
			}
			matched = append(matched, v)
		}
		sort.Slice(matched, func(i, j int) bool { return matched[i].ID < matched[j].ID })
		page, nextTok, err := paginateSlice(matched, f, 100, 500)
		if err != nil {
			writePaginationError(w, err)
			return true
		}
		var items strings.Builder
		for _, v := range page {
			vt := v.VolumeType
			if vt == "" {
				vt = "gp3"
			}
			attXML := ""
			if v.InstanceID != "" {
				attXML = fmt.Sprintf(`<item><volumeId>%s</volumeId><instanceId>%s</instanceId><device>%s</device><status>attached</status></item>`, v.ID, xmlEsc(v.InstanceID), xmlEsc(v.Device))
			}
			fmt.Fprintf(&items, `<item><volumeId>%s</volumeId><size>%d</size><volumeType>%s</volumeType><iops>%d</iops><availabilityZone>%s</availabilityZone><status>%s</status><encrypted>%t</encrypted><kmsKeyId>%s</kmsKeyId><attachmentSet>%s</attachmentSet>%s</item>`,
				v.ID, v.SizeGB, xmlEsc(vt), v.Iops, xmlEsc(v.AvailabilityZone), v.State, v.Encrypted, xmlEsc(v.KmsKeyID), attXML, formatTagSet(v.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeVolumesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><volumeSet>%s</volumeSet>%s</DescribeVolumesResponse>`, items.String(), nextTokenXML(nextTok)))
		return true

	case "DeleteVolume":
		id := f.Get("VolumeId")
		var vol Volume
		if ok, _ := s.store.Get(ctx, sid, "volume", id, &vol); !ok || !ownsAccount(vol.AccountID, acct) || !sameRegion(vol.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVolume.NotFound", "volume not found: "+id)
			return true
		}
		if vol.State == "in-use" {
			writeEC2Error(w, http.StatusBadRequest, "VolumeInUse", "volume is currently attached to "+vol.InstanceID)
			return true
		}
		_ = s.store.Delete(ctx, sid, "volume", id)
		s.mu.Lock()
		volRemoveHook := s.volumeRemoveHook
		s.mu.Unlock()
		if volRemoveHook != nil {
			_ = volRemoveHook(ctx, sid, id)
		}
		s.emit(sid, "volume", id)
		writeEC2XML(w, http.StatusOK, `<DeleteVolumeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DeleteVolumeResponse>`)
		return true

	case "CreateSnapshot":
		var vol Volume
		if ok, _ := s.store.Get(ctx, sid, "volume", f.Get("VolumeId"), &vol); !ok || !ownsAccount(vol.AccountID, acct) || !sameRegion(vol.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVolume.NotFound", "volume not found: "+f.Get("VolumeId"))
			return true
		}
		snapID := newID("snap")
		s.mu.Lock()
		snapCreateHook := s.snapshotCreateHook
		s.mu.Unlock()
		if snapCreateHook != nil {
			if err := snapCreateHook(ctx, sid, vol.ID, snapID); err != nil {
				writeEC2Error(w, http.StatusInternalServerError, "InternalError", fmt.Sprintf("failed creating snapshot of volume %s: %v", vol.ID, err))
				return true
			}
		}
		snap := Snapshot{
			ID: snapID, VolumeID: vol.ID, AccountID: acct, Region: reg, SizeGB: vol.SizeGB,
			Encrypted: vol.Encrypted, KmsKeyID: vol.KmsKeyID, Description: f.Get("Description"), State: "completed",
			Tags: parseTagSpecs(f),
		}
		_ = s.store.Put(ctx, sid, acct, reg, "snapshot", snap.ID, snap)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateSnapshotResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><snapshotId>%s</snapshotId><volumeId>%s</volumeId><volumeSize>%d</volumeSize><status>completed</status><encrypted>%t</encrypted><description>%s</description>%s</CreateSnapshotResponse>`, snap.ID, snap.VolumeID, snap.SizeGB, snap.Encrypted, xmlEsc(snap.Description), formatTagSet(snap.Tags)))
		return true

	case "CopySnapshot":
		srcID := f.Get("SourceSnapshotId")
		srcReg := f.Get("SourceRegion")
		if srcReg == "" {
			srcReg = reg
		}
		var src Snapshot
		if ok, _ := s.store.Get(ctx, sid, "snapshot", srcID, &src); !ok || !ownsAccount(src.AccountID, acct) || (srcReg != "" && src.Region != "" && src.Region != srcReg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidSnapshot.NotFound", "source snapshot not found: "+srcID)
			return true
		}
		encrypted := src.Encrypted
		if f.Get("Encrypted") == "true" {
			encrypted = true
		}
		kmsKey := src.KmsKeyID
		if k := f.Get("KmsKeyId"); k != "" {
			kmsKey = k
			encrypted = true
		}
		if encrypted && s.eval != nil {
			res := kmsKey
			if res == "" {
				res = "*"
			}
			dec := s.eval.Evaluate(ctx, sid, iam.EvalRequest{
				AccountID: acct, PrincipalARN: caller.PrincipalARN, Action: "kms:GenerateDataKey", Resource: res, SessionPolicy: caller.SessionPolicy,
			})
			if !dec.Allowed {
				writeEC2Error(w, http.StatusForbidden, "UnauthorizedOperation", "caller lacks kms:GenerateDataKey for encrypted EBS snapshot copy")
				return true
			}
		}
		desc := f.Get("Description")
		if desc == "" {
			desc = "Copied from " + srcID
		}
		dst := Snapshot{
			ID: newID("snap"), VolumeID: src.VolumeID, AccountID: acct, Region: reg, SizeGB: src.SizeGB,
			Encrypted: encrypted, KmsKeyID: kmsKey, Description: desc, State: "completed", Tags: parseTagSpecs(f),
		}
		s.mu.Lock()
		copyHook := s.snapshotCopyHook
		s.mu.Unlock()
		if copyHook != nil {
			if err := copyHook(ctx, sid, srcID, dst.ID); err != nil {
				writeEC2Error(w, http.StatusInternalServerError, "InternalError", "failed copying snapshot data: "+err.Error())
				return true
			}
		}
		_ = s.store.Put(ctx, sid, acct, reg, "snapshot", dst.ID, dst)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CopySnapshotResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><snapshotId>%s</snapshotId></CopySnapshotResponse>`, dst.ID))
		return true

	case "DescribeSnapshots":
		snaps, _ := ListTypedByAccount[Snapshot](ctx, s.store, sid, acct, "snapshot")
		ids := parseListParam(f, "SnapshotId")
		owners := parseListParam(f, "Owner")
		filters := parseEC2Filters(f)
		matched := make([]Snapshot, 0, len(snaps))
		for _, sn := range snaps {
			if reg != "" && sn.Region != "" && sn.Region != reg {
				continue
			}
			if len(ids) > 0 && !slices.Contains(ids, sn.ID) {
				continue
			}
			owner := sn.AccountID
			if owner == "" {
				owner = acct
			}
			if len(owners) > 0 {
				okOwner := false
				for _, ow := range owners {
					if ow == owner || (ow == "self" && owner == acct) {
						okOwner = true
						break
					}
				}
				if !okOwner {
					continue
				}
			}
			if !matchFilter(filters, "snapshot-id", sn.ID) ||
				!matchFilter(filters, "volume-id", sn.VolumeID) ||
				!matchFilter(filters, "status", sn.State) ||
				!matchFilter(filters, "owner-id", owner) ||
				!matchFilter(filters, "description", sn.Description) ||
				!matchTagFilters(filters, sn.Tags) {
				continue
			}
			matched = append(matched, sn)
		}
		sort.Slice(matched, func(i, j int) bool { return matched[i].ID < matched[j].ID })
		page, nextTok, err := paginateSlice(matched, f, 100, 1000)
		if err != nil {
			writePaginationError(w, err)
			return true
		}
		var items strings.Builder
		for _, sn := range page {
			fmt.Fprintf(&items, `<item><snapshotId>%s</snapshotId><volumeId>%s</volumeId><volumeSize>%d</volumeSize><status>%s</status><encrypted>%t</encrypted><description>%s</description>%s</item>`,
				sn.ID, sn.VolumeID, sn.SizeGB, sn.State, sn.Encrypted, xmlEsc(sn.Description), formatTagSet(sn.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeSnapshotsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><snapshotSet>%s</snapshotSet>%s</DescribeSnapshotsResponse>`, items.String(), nextTokenXML(nextTok)))
		return true

	case "DeleteSnapshot":
		id := f.Get("SnapshotId")
		var snap Snapshot
		if ok, _ := s.store.Get(ctx, sid, "snapshot", id, &snap); !ok || !ownsAccount(snap.AccountID, acct) || !sameRegion(snap.Region, reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidSnapshot.NotFound", "snapshot not found: "+id)
			return true
		}
		_ = s.store.Delete(ctx, sid, "snapshot", id)
		s.mu.Lock()
		snapRemoveHook := s.snapshotRemoveHook
		s.mu.Unlock()
		if snapRemoveHook != nil {
			_ = snapRemoveHook(ctx, sid, id)
		}
		writeEC2XML(w, http.StatusOK, `<DeleteSnapshotResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DeleteSnapshotResponse>`)
		return true

	case "CreateTags":
		tags := map[string]string{}
		for i := 1; i <= 50; i++ {
			k := f.Get(fmt.Sprintf("Tag.%d.Key", i))
			if k == "" {
				break
			}
			tags[k] = f.Get(fmt.Sprintf("Tag.%d.Value", i))
		}
		for _, resID := range parseListParams(f, "ResourceId") {
			s.mutateResourceTags(ctx, sid, acct, reg, resID, tags, nil)
		}
		writeEC2XML(w, http.StatusOK, `<CreateTagsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></CreateTagsResponse>`)
		return true

	case "DeleteTags":
		var delKeys []string
		for i := 1; i <= 50; i++ {
			k := f.Get(fmt.Sprintf("Tag.%d.Key", i))
			if k == "" {
				break
			}
			delKeys = append(delKeys, k)
		}
		for _, resID := range parseListParams(f, "ResourceId") {
			s.mutateResourceTags(ctx, sid, acct, reg, resID, nil, delKeys)
		}
		writeEC2XML(w, http.StatusOK, `<DeleteTagsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DeleteTagsResponse>`)
		return true

	case "DescribeTags":
		filters := parseFilters(f)
		var items strings.Builder
		emitTags := func(resID, resType, itemReg string, tags map[string]string) {
			if len(tags) == 0 {
				return
			}
			if reg != "" && itemReg != "" && itemReg != reg {
				return
			}
			if fv, ok := filters["resource-id"]; ok && !slices.Contains(fv, resID) {
				return
			}
			if fv, ok := filters["resource-type"]; ok && !slices.Contains(fv, resType) {
				return
			}
			for k, v := range tags {
				if fv, ok := filters["key"]; ok && !slices.Contains(fv, k) {
					continue
				}
				if fv, ok := filters["value"]; ok && !slices.Contains(fv, v) {
					continue
				}
				fmt.Fprintf(&items, `<item><resourceId>%s</resourceId><resourceType>%s</resourceType><key>%s</key><value>%s</value></item>`,
					xmlEsc(resID), xmlEsc(resType), xmlEsc(k), xmlEsc(v))
			}
		}
		if list, err := ListTypedByAccount[VPC](ctx, s.store, sid, acct, "vpc"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "vpc", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[Subnet](ctx, s.store, sid, acct, "subnet"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "subnet", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[RouteTable](ctx, s.store, sid, acct, "rtb"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "route-table", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[InternetGateway](ctx, s.store, sid, acct, "igw"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "internet-gateway", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[NatGateway](ctx, s.store, sid, acct, "nat"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "natgateway", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[ElasticIP](ctx, s.store, sid, acct, "eip"); err == nil {
			for _, x := range list {
				emitTags(x.AllocationID, "elastic-ip", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[VpcPeering](ctx, s.store, sid, acct, "peering"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "vpc-peering-connection", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[SecurityGroup](ctx, s.store, sid, acct, "sg"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "security-group", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[NetworkAcl](ctx, s.store, sid, acct, "nacl"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "network-acl", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[VpcEndpoint](ctx, s.store, sid, acct, "vpce"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "vpc-endpoint", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[Instance](ctx, s.store, sid, acct, "instance"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "instance", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[Volume](ctx, s.store, sid, acct, "volume"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "volume", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[Snapshot](ctx, s.store, sid, acct, "snapshot"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "snapshot", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[KeyPair](ctx, s.store, sid, acct, "keypair"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "key-pair", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[Image](ctx, s.store, sid, acct, "image"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "image", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[FlowLog](ctx, s.store, sid, acct, "flowlog"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "vpc-flow-log", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[TransitGateway](ctx, s.store, sid, acct, "tgw"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "transit-gateway", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[TransitGatewayVpcAttachment](ctx, s.store, sid, acct, "tgw_attach"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "transit-gateway-attachment", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[TransitGatewayRouteTable](ctx, s.store, sid, acct, "tgw_rtb"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "transit-gateway-route-table", x.Region, x.Tags)
			}
		}
		if list, err := ListTypedByAccount[LaunchTemplate](ctx, s.store, sid, acct, "launch_template"); err == nil {
			for _, x := range list {
				emitTags(x.ID, "launch-template", x.Region, x.Tags)
			}
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeTagsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><tagSet>%s</tagSet></DescribeTagsResponse>`, items.String()))
		return true
	}
	return false
}
