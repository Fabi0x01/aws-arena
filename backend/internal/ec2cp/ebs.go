package ec2cp

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func (s *Service) handleEBSAndTags(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	f := r.Form

	switch p.Operation {
	case "CreateVolume":
		encrypted := f.Get("Encrypted") == "true"
		kmsKey := f.Get("KmsKeyId")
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
		if size <= 0 {
			size = 8
		}
		vol := Volume{
			ID: newID("vol"), AccountID: acct, Region: reg, AvailabilityZone: f.Get("AvailabilityZone"),
			SizeGB: size, Encrypted: encrypted, KmsKeyID: kmsKey, State: "available",
		}
		_ = s.store.Put(ctx, sid, acct, reg, "volume", vol.ID, vol)
		s.emit(sid, "volume", vol.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateVolumeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><volumeId>%s</volumeId><size>%d</size><availabilityZone>%s</availabilityZone><encrypted>%t</encrypted><kmsKeyId>%s</kmsKeyId><status>available</status></CreateVolumeResponse>`, vol.ID, vol.SizeGB, xmlEsc(vol.AvailabilityZone), vol.Encrypted, xmlEsc(vol.KmsKeyID)))
		return true

	case "AttachVolume":
		var vol Volume
		if ok, _ := s.store.Get(ctx, sid, "volume", f.Get("VolumeId"), &vol); !ok || !ownsAccount(vol.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVolume.NotFound", "volume not found: "+f.Get("VolumeId"))
			return true
		}
		var inst Instance
		if ok, _ := s.store.Get(ctx, sid, "instance", f.Get("InstanceId"), &inst); !ok || !ownsAccount(inst.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidInstanceID.NotFound", "instance not found: "+f.Get("InstanceId"))
			return true
		}
		vol.InstanceID = f.Get("InstanceId")
		vol.Device = f.Get("Device")
		vol.State = "in-use"
		_ = s.store.Put(ctx, sid, acct, reg, "volume", vol.ID, vol)
		s.emit(sid, "volume", vol.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<AttachVolumeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><volumeId>%s</volumeId><instanceId>%s</instanceId><device>%s</device><status>attached</status></AttachVolumeResponse>`, vol.ID, vol.InstanceID, xmlEsc(vol.Device)))
		return true

	case "DetachVolume":
		var vol Volume
		if ok, _ := s.store.Get(ctx, sid, "volume", f.Get("VolumeId"), &vol); !ok || !ownsAccount(vol.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVolume.NotFound", "volume not found: "+f.Get("VolumeId"))
			return true
		}
		vol.InstanceID = ""
		vol.Device = ""
		vol.State = "available"
		_ = s.store.Put(ctx, sid, acct, reg, "volume", vol.ID, vol)
		s.emit(sid, "volume", vol.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DetachVolumeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><volumeId>%s</volumeId><status>detached</status></DetachVolumeResponse>`, vol.ID))
		return true

	case "DescribeVolumes":
		vols, _ := ListTypedByAccount[Volume](ctx, s.store, sid, acct, "volume")
		var items strings.Builder
		for _, v := range vols {
			attXML := ""
			if v.InstanceID != "" {
				attXML = fmt.Sprintf(`<item><volumeId>%s</volumeId><instanceId>%s</instanceId><device>%s</device><status>attached</status></item>`, v.ID, xmlEsc(v.InstanceID), xmlEsc(v.Device))
			}
			fmt.Fprintf(&items, `<item><volumeId>%s</volumeId><size>%d</size><availabilityZone>%s</availabilityZone><status>%s</status><encrypted>%t</encrypted><kmsKeyId>%s</kmsKeyId><attachmentSet>%s</attachmentSet></item>`,
				v.ID, v.SizeGB, xmlEsc(v.AvailabilityZone), v.State, v.Encrypted, xmlEsc(v.KmsKeyID), attXML)
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeVolumesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><volumeSet>%s</volumeSet></DescribeVolumesResponse>`, items.String()))
		return true

	case "DeleteVolume":
		id := f.Get("VolumeId")
		var vol Volume
		if ok, _ := s.store.Get(ctx, sid, "volume", id, &vol); !ok || !ownsAccount(vol.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVolume.NotFound", "volume not found: "+id)
			return true
		}
		if vol.State == "in-use" {
			writeEC2Error(w, http.StatusBadRequest, "VolumeInUse", "volume is currently attached to "+vol.InstanceID)
			return true
		}
		_ = s.store.Delete(ctx, sid, "volume", id)
		s.emit(sid, "volume", id)
		writeEC2XML(w, http.StatusOK, `<DeleteVolumeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DeleteVolumeResponse>`)
		return true

	case "CreateSnapshot":
		var vol Volume
		if ok, _ := s.store.Get(ctx, sid, "volume", f.Get("VolumeId"), &vol); !ok || !ownsAccount(vol.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidVolume.NotFound", "volume not found: "+f.Get("VolumeId"))
			return true
		}
		snap := Snapshot{
			ID: newID("snap"), VolumeID: vol.ID, AccountID: acct, Region: reg, SizeGB: vol.SizeGB,
			Encrypted: vol.Encrypted, KmsKeyID: vol.KmsKeyID, Description: f.Get("Description"), State: "completed",
		}
		_ = s.store.Put(ctx, sid, acct, reg, "snapshot", snap.ID, snap)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateSnapshotResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><snapshotId>%s</snapshotId><volumeId>%s</volumeId><status>completed</status><encrypted>%t</encrypted></CreateSnapshotResponse>`, snap.ID, snap.VolumeID, snap.Encrypted))
		return true

	case "DescribeSnapshots":
		snaps, _ := ListTypedByAccount[Snapshot](ctx, s.store, sid, acct, "snapshot")
		var items strings.Builder
		for _, sn := range snaps {
			fmt.Fprintf(&items, `<item><snapshotId>%s</snapshotId><volumeId>%s</volumeId><status>%s</status><encrypted>%t</encrypted></item>`, sn.ID, sn.VolumeID, sn.State, sn.Encrypted)
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeSnapshotsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><snapshotSet>%s</snapshotSet></DescribeSnapshotsResponse>`, items.String()))
		return true

	case "DeleteSnapshot":
		id := f.Get("SnapshotId")
		var snap Snapshot
		if ok, _ := s.store.Get(ctx, sid, "snapshot", id, &snap); !ok || !ownsAccount(snap.AccountID, acct) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidSnapshot.NotFound", "snapshot not found: "+id)
			return true
		}
		_ = s.store.Delete(ctx, sid, "snapshot", id)
		writeEC2XML(w, http.StatusOK, `<DeleteSnapshotResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DeleteSnapshotResponse>`)
		return true

	case "CreateTags":
		tags := map[string]string{}
		for i := 1; i <= 20; i++ {
			k := f.Get(fmt.Sprintf("Tag.%d.Key", i))
			if k == "" {
				break
			}
			tags[k] = f.Get(fmt.Sprintf("Tag.%d.Value", i))
		}
		for i := 1; i <= 20; i++ {
			resID := f.Get(fmt.Sprintf("ResourceId.%d", i))
			if resID == "" {
				break
			}
			switch {
			case strings.HasPrefix(resID, "i-"):
				var inst Instance
				if ok, _ := s.store.Get(ctx, sid, "instance", resID, &inst); ok && ownsAccount(inst.AccountID, acct) {
					if inst.Tags == nil {
						inst.Tags = map[string]string{}
					}
					for k, v := range tags {
						inst.Tags[k] = v
					}
					_ = s.store.Put(ctx, sid, acct, reg, "instance", inst.ID, inst)
				}
			case strings.HasPrefix(resID, "vpc-"):
				var v VPC
				if ok, _ := s.store.Get(ctx, sid, "vpc", resID, &v); ok && ownsAccount(v.AccountID, acct) {
					if v.Tags == nil {
						v.Tags = map[string]string{}
					}
					for k, val := range tags {
						v.Tags[k] = val
					}
					_ = s.store.Put(ctx, sid, acct, reg, "vpc", v.ID, v)
				}
			case strings.HasPrefix(resID, "subnet-"):
				var sub Subnet
				if ok, _ := s.store.Get(ctx, sid, "subnet", resID, &sub); ok && ownsAccount(sub.AccountID, acct) {
					if sub.Tags == nil {
						sub.Tags = map[string]string{}
					}
					for k, val := range tags {
						sub.Tags[k] = val
					}
					_ = s.store.Put(ctx, sid, acct, reg, "subnet", sub.ID, sub)
				}
			case strings.HasPrefix(resID, "vol-"):
				var vol Volume
				if ok, _ := s.store.Get(ctx, sid, "volume", resID, &vol); ok && ownsAccount(vol.AccountID, acct) {
					if vol.Tags == nil {
						vol.Tags = map[string]string{}
					}
					for k, val := range tags {
						vol.Tags[k] = val
					}
					_ = s.store.Put(ctx, sid, acct, reg, "volume", vol.ID, vol)
				}
			case strings.HasPrefix(resID, "rtb-"):
				var rtb RouteTable
				if ok, _ := s.store.Get(ctx, sid, "rtb", resID, &rtb); ok && ownsAccount(rtb.AccountID, acct) {
					if rtb.Tags == nil {
						rtb.Tags = map[string]string{}
					}
					for k, val := range tags {
						rtb.Tags[k] = val
					}
					_ = s.store.Put(ctx, sid, acct, reg, "rtb", rtb.ID, rtb)
				}
			case strings.HasPrefix(resID, "sg-"):
				var sg SecurityGroup
				if ok, _ := s.store.Get(ctx, sid, "sg", resID, &sg); ok && ownsAccount(sg.AccountID, acct) {
					if sg.Tags == nil {
						sg.Tags = map[string]string{}
					}
					for k, val := range tags {
						sg.Tags[k] = val
					}
					_ = s.store.Put(ctx, sid, acct, reg, "sg", sg.ID, sg)
				}
			}
		}
		writeEC2XML(w, http.StatusOK, `<CreateTagsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></CreateTagsResponse>`)
		return true

	case "DescribeTags":
		writeEC2XML(w, http.StatusOK, `<DescribeTagsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><tagSet/></DescribeTagsResponse>`)
		return true
	}
	return false
}
