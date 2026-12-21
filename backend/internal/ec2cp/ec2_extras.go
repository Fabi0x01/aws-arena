package ec2cp

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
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

func BuiltInImages(region string) []Image {
	if region == "" {
		region = "us-east-1"
	}
	return []Image{
		{
			ID:           "ami-arena-al2023",
			AccountID:    "amazon",
			Region:       region,
			Name:         "al2023-ami-2023.6-kernel-6.1-x86_64",
			Description:  "Amazon Linux 2023 minimal runtime image (local AWS Arena)",
			State:        "available",
			Architecture: "x86_64",
			OwnerID:      "amazon",
			BuiltIn:      true,
			CreatedAt:    "2026-01-01T00:00:00Z",
		},
		{
			ID:           "ami-arena-ubuntu2404",
			AccountID:    "amazon",
			Region:       region,
			Name:         "ubuntu/images/hvm-ssd-gp3/ubuntu-noble-24.04-amd64-server",
			Description:  "Ubuntu 24.04 LTS minimal runtime image (local AWS Arena)",
			State:        "available",
			Architecture: "x86_64",
			OwnerID:      "amazon",
			BuiltIn:      true,
			CreatedAt:    "2026-01-01T00:00:00Z",
		},
	}
}

func AvailabilityZonesForRegion(region string) []string {
	if region == "" {
		region = "us-east-1"
	}
	return []string{region + "a", region + "b", region + "c"}
}

func (s *Service) handleEC2Extras(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	f := r.Form

	switch p.Operation {
	case "RebootInstances":
		ids := parseListParams(f, "InstanceId")
		if len(ids) == 0 {
			writeEC2Error(w, http.StatusBadRequest, "MissingParameter", "InstanceId is required")
			return true
		}
		s.mu.Lock()
		rebootHook := s.rebootHook
		s.mu.Unlock()
		for _, id := range ids {
			var inst Instance
			ok, _ := s.store.Get(ctx, sid, "instance", id, &inst)
			if !ok || !ownsAccount(inst.AccountID, acct) || (reg != "" && inst.Region != "" && inst.Region != reg) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidInstanceID.NotFound", "instance not found: "+id)
				return true
			}
			if inst.State != "running" {
				writeEC2Error(w, http.StatusBadRequest, "IncorrectInstanceState", fmt.Sprintf("instance %s is not running (state: %s)", id, inst.State))
				return true
			}
			if rebootHook != nil {
				if err := rebootHook(ctx, sid, inst); err != nil {
					s.emit(sid, "instance", inst.ID)
					writeEC2Error(w, http.StatusInternalServerError, "InternalError", fmt.Sprintf("failed to reboot instance %s: %v", id, err))
					return true
				}
			}
			s.emit(sid, "instance", inst.ID)
		}
		writeEC2XML(w, http.StatusOK, `<RebootInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></RebootInstancesResponse>`)
		return true

	case "ModifyInstanceAttribute":
		id := f.Get("InstanceId")
		var inst Instance
		if ok, _ := s.store.Get(ctx, sid, "instance", id, &inst); !ok || !ownsAccount(inst.AccountID, acct) || (reg != "" && inst.Region != "" && inst.Region != reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidInstanceID.NotFound", "instance not found: "+id)
			return true
		}
		changed := false
		if instType := f.Get("InstanceType.Value"); instType != "" {
			if inst.State != "stopped" {
				writeEC2Error(w, http.StatusBadRequest, "IncorrectInstanceState", "instance must be stopped to modify InstanceType")
				return true
			}
			inst.InstanceType = instType
			changed = true
		}
		if ud := f.Get("UserData.Value"); ud != "" {
			if inst.State != "stopped" {
				writeEC2Error(w, http.StatusBadRequest, "IncorrectInstanceState", "instance must be stopped to modify UserData")
				return true
			}
			inst.UserData = ud
			changed = true
		}
		if dat := f.Get("DisableApiTermination.Value"); dat != "" {
			inst.DisableApiTermination = strings.EqualFold(dat, "true")
			changed = true
		}
		if sgIDs := parseListParams(f, "GroupId"); len(sgIDs) > 0 {
			for _, sgID := range sgIDs {
				var sg SecurityGroup
				if ok, _ := s.store.Get(ctx, sid, "sg", sgID, &sg); !ok || !ownsAccount(sg.AccountID, acct) || (reg != "" && sg.Region != "" && sg.Region != reg) {
					writeEC2Error(w, http.StatusBadRequest, "InvalidGroup.NotFound", "security group not found: "+sgID)
					return true
				}
				if sg.VpcID != "" && inst.VpcID != "" && sg.VpcID != inst.VpcID {
					writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", fmt.Sprintf("security group %s does not belong to VPC %s", sgID, inst.VpcID))
					return true
				}
			}
			inst.SecurityGroupIDs = sgIDs
			changed = true
		}
		if changed {
			instReg := inst.Region
			if instReg == "" {
				instReg = reg
			}
			_ = s.store.Put(ctx, sid, acct, instReg, "instance", inst.ID, inst)
			s.emit(sid, "instance", inst.ID)
		}
		writeEC2XML(w, http.StatusOK, `<ModifyInstanceAttributeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></ModifyInstanceAttributeResponse>`)
		return true

	case "DescribeInstanceAttribute":
		id := f.Get("InstanceId")
		attr := f.Get("Attribute")
		var inst Instance
		if ok, _ := s.store.Get(ctx, sid, "instance", id, &inst); !ok || !ownsAccount(inst.AccountID, acct) || (reg != "" && inst.Region != "" && inst.Region != reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidInstanceID.NotFound", "instance not found: "+id)
			return true
		}
		var body string
		switch attr {
		case "disableApiTermination":
			body = fmt.Sprintf(`<disableApiTermination><value>%t</value></disableApiTermination>`, inst.DisableApiTermination)
		case "instanceType":
			body = fmt.Sprintf(`<instanceType><value>%s</value></instanceType>`, xmlEsc(inst.InstanceType))
		case "userData":
			body = fmt.Sprintf(`<userData><value>%s</value></userData>`, xmlEsc(inst.UserData))
		case "groupSet":
			var items strings.Builder
			for _, sgID := range inst.SecurityGroupIDs {
				fmt.Fprintf(&items, `<item><groupId>%s</groupId></item>`, xmlEsc(sgID))
			}
			body = fmt.Sprintf(`<groupSet>%s</groupSet>`, items.String())
		default:
			writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", "unsupported Attribute: "+attr)
			return true
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeInstanceAttributeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><instanceId>%s</instanceId>%s</DescribeInstanceAttributeResponse>`, xmlEsc(inst.ID), body))
		return true

	case "GetConsoleOutput":
		id := f.Get("InstanceId")
		var inst Instance
		if ok, _ := s.store.Get(ctx, sid, "instance", id, &inst); !ok || !ownsAccount(inst.AccountID, acct) || (reg != "" && inst.Region != "" && inst.Region != reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidInstanceID.NotFound", "instance not found: "+id)
			return true
		}
		s.mu.Lock()
		consoleHook := s.consoleOutputHook
		s.mu.Unlock()
		var out string
		if inst.State == "running" && consoleHook != nil {
			if logs, err := consoleHook(ctx, sid, inst); err == nil && strings.TrimSpace(logs) != "" {
				out = logs
			}
		}
		if out == "" {
			out = fmt.Sprintf("[%s] instance %s (%s) state=%s ami=%s privateIp=%s\n", time.Now().UTC().Format(time.RFC3339), inst.ID, inst.InstanceType, inst.State, inst.ImageID, inst.PrivateIP)
		}
		encoded := base64.StdEncoding.EncodeToString([]byte(out))
		ts := time.Now().UTC().Format(time.RFC3339)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<GetConsoleOutputResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><instanceId>%s</instanceId><timestamp>%s</timestamp><output>%s</output></GetConsoleOutputResponse>`, xmlEsc(inst.ID), ts, xmlEsc(encoded)))
		return true

	case "AssociateIamInstanceProfile":
		instID := f.Get("InstanceId")
		profARN := f.Get("IamInstanceProfile.Arn")
		if profARN == "" {
			if nm := f.Get("IamInstanceProfile.Name"); nm != "" {
				profARN = fmt.Sprintf("arn:aws:iam::%s:instance-profile/%s", acct, nm)
			}
		}
		if profARN == "" {
			writeEC2Error(w, http.StatusBadRequest, "MissingParameter", "IamInstanceProfile.Arn or Name is required")
			return true
		}
		var inst Instance
		if ok, _ := s.store.Get(ctx, sid, "instance", instID, &inst); !ok || !ownsAccount(inst.AccountID, acct) || (reg != "" && inst.Region != "" && inst.Region != reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidInstanceID.NotFound", "instance not found: "+instID)
			return true
		}
		inst.IamInstanceProfileARN = profARN
		instReg := inst.Region
		if instReg == "" {
			instReg = reg
		}
		_ = s.store.Put(ctx, sid, acct, instReg, "instance", inst.ID, inst)
		s.emit(sid, "instance", inst.ID)
		assocID := "iip-assoc-" + strings.TrimPrefix(inst.ID, "i-")
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<AssociateIamInstanceProfileResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><iamInstanceProfileAssociation><associationId>%s</associationId><instanceId>%s</instanceId><iamInstanceProfile><arn>%s</arn></iamInstanceProfile><state>associated</state></iamInstanceProfileAssociation></AssociateIamInstanceProfileResponse>`, xmlEsc(assocID), inst.ID, xmlEsc(profARN)))
		return true

	case "DisassociateIamInstanceProfile":
		assocID := f.Get("AssociationId")
		instID := strings.TrimSpace(f.Get("InstanceId"))
		if instID == "" && strings.HasPrefix(assocID, "iip-assoc-") {
			instID = "i-" + strings.TrimPrefix(assocID, "iip-assoc-")
		}
		var inst Instance
		if ok, _ := s.store.Get(ctx, sid, "instance", instID, &inst); !ok || !ownsAccount(inst.AccountID, acct) || (reg != "" && inst.Region != "" && inst.Region != reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidAssociationID.NotFound", "association not found: "+assocID)
			return true
		}
		prevARN := inst.IamInstanceProfileARN
		inst.IamInstanceProfileARN = ""
		instReg := inst.Region
		if instReg == "" {
			instReg = reg
		}
		_ = s.store.Put(ctx, sid, acct, instReg, "instance", inst.ID, inst)
		s.emit(sid, "instance", inst.ID)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DisassociateIamInstanceProfileResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><iamInstanceProfileAssociation><associationId>%s</associationId><instanceId>%s</instanceId><iamInstanceProfile><arn>%s</arn></iamInstanceProfile><state>disassociating</state></iamInstanceProfileAssociation></DisassociateIamInstanceProfileResponse>`, xmlEsc(assocID), inst.ID, xmlEsc(prevARN)))
		return true

	case "CreateKeyPair":
		name := strings.TrimSpace(f.Get("KeyName"))
		if name == "" {
			writeEC2Error(w, http.StatusBadRequest, "MissingParameter", "KeyName is required")
			return true
		}
		existing, _ := ListTypedByAccount[KeyPair](ctx, s.store, sid, acct, "keypair")
		for _, kp := range existing {
			if kp.Name == name && (kp.Region == "" || reg == "" || kp.Region == reg) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidKeyPair.Duplicate", fmt.Sprintf("The keypair '%s' already exists.", name))
				return true
			}
		}
		keyType := strings.ToLower(strings.TrimSpace(f.Get("KeyType")))
		if keyType == "" {
			keyType = "rsa"
		}
		var privPEM, fingerprint string
		switch keyType {
		case "ed25519":
			pub, priv, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				writeEC2Error(w, http.StatusInternalServerError, "InternalError", err.Error())
				return true
			}
			der, err := x509.MarshalPKCS8PrivateKey(priv)
			if err != nil {
				writeEC2Error(w, http.StatusInternalServerError, "InternalError", err.Error())
				return true
			}
			privPEM = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
			sum := sha256.Sum256(pub)
			fingerprint = base64.StdEncoding.EncodeToString(sum[:])
		case "rsa":
			priv, err := rsa.GenerateKey(rand.Reader, 2048)
			if err != nil {
				writeEC2Error(w, http.StatusInternalServerError, "InternalError", err.Error())
				return true
			}
			privPEM = string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)}))
			der, _ := x509.MarshalPKIXPublicKey(&priv.PublicKey)
			sum := sha256.Sum256(der)
			fingerprint = base64.StdEncoding.EncodeToString(sum[:])
		default:
			writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", "unsupported KeyType: "+keyType)
			return true
		}
		// Never persist private key material in SQLite — return it once to the caller.
		kp := KeyPair{
			ID:          newID("key"),
			AccountID:   acct,
			Region:      reg,
			Name:        name,
			KeyType:     keyType,
			Fingerprint: fingerprint,
			CreatedAt:   time.Now().UTC().Format(time.RFC3339),
			Tags:        parseTagSpecs(f),
		}
		_ = s.store.Put(ctx, sid, acct, reg, "keypair", kp.ID, kp)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateKeyPairResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><keyPairId>%s</keyPairId><keyName>%s</keyName><keyFingerprint>%s</keyFingerprint><keyMaterial>%s</keyMaterial></CreateKeyPairResponse>`, kp.ID, xmlEsc(kp.Name), xmlEsc(kp.Fingerprint), xmlEsc(privPEM)))
		return true

	case "DescribeKeyPairs":
		kps, _ := ListTypedByAccount[KeyPair](ctx, s.store, sid, acct, "keypair")
		names := parseListParam(f, "KeyName")
		ids := parseListParam(f, "KeyPairId")
		filters := parseEC2Filters(f)
		matched := make([]KeyPair, 0, len(kps))
		for _, kp := range kps {
			if reg != "" && kp.Region != "" && kp.Region != reg {
				continue
			}
			if len(names) > 0 && !slices.Contains(names, kp.Name) {
				continue
			}
			if len(ids) > 0 && !slices.Contains(ids, kp.ID) {
				continue
			}
			if !matchFilter(filters, "key-name", kp.Name) ||
				!matchFilter(filters, "key-pair-id", kp.ID) ||
				!matchFilter(filters, "fingerprint", kp.Fingerprint) ||
				!matchTagFilters(filters, kp.Tags) {
				continue
			}
			matched = append(matched, kp)
		}
		sort.Slice(matched, func(i, j int) bool { return matched[i].ID < matched[j].ID })
		page, nextTok, err := paginateSlice(matched, f, 100, 1000)
		if err != nil {
			writePaginationError(w, err)
			return true
		}
		var items strings.Builder
		for _, kp := range page {
			fmt.Fprintf(&items, `<item><keyPairId>%s</keyPairId><keyName>%s</keyName><keyFingerprint>%s</keyFingerprint><keyType>%s</keyType>%s</item>`, kp.ID, xmlEsc(kp.Name), xmlEsc(kp.Fingerprint), xmlEsc(kp.KeyType), formatTagSet(kp.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeKeyPairsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><keySet>%s</keySet>%s</DescribeKeyPairsResponse>`, items.String(), nextTokenXML(nextTok)))
		return true

	case "DeleteKeyPair":
		name := f.Get("KeyName")
		id := f.Get("KeyPairId")
		kps, _ := ListTypedByAccount[KeyPair](ctx, s.store, sid, acct, "keypair")
		for _, kp := range kps {
			if reg != "" && kp.Region != "" && kp.Region != reg {
				continue
			}
			if (id != "" && kp.ID == id) || (name != "" && kp.Name == name) {
				_ = s.store.Delete(ctx, sid, "keypair", kp.ID)
				break
			}
		}
		writeEC2XML(w, http.StatusOK, `<DeleteKeyPairResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DeleteKeyPairResponse>`)
		return true

	case "DescribeAvailabilityZones":
		azs := AvailabilityZonesForRegion(reg)
		var items strings.Builder
		for _, az := range azs {
			fmt.Fprintf(&items, `<item><zoneName>%s</zoneName><zoneId>%s</zoneId><zoneState>available</zoneState><regionName>%s</regionName><zoneType>availability-zone</zoneType></item>`, xmlEsc(az), xmlEsc(az), xmlEsc(reg))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeAvailabilityZonesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><availabilityZoneInfo>%s</availabilityZoneInfo></DescribeAvailabilityZonesResponse>`, items.String()))
		return true

	case "DescribeImages":
		ids := parseListParam(f, "ImageId")
		owners := parseListParam(f, "Owner")
		filters := parseEC2Filters(f)
		all := BuiltInImages(reg)
		custom, _ := ListTypedByAccount[Image](ctx, s.store, sid, acct, "image")
		for _, img := range custom {
			if reg != "" && img.Region != "" && img.Region != reg {
				continue
			}
			all = append(all, img)
		}
		matched := make([]Image, 0, len(all))
		for _, img := range all {
			if len(ids) > 0 && !slices.Contains(ids, img.ID) {
				continue
			}
			if len(owners) > 0 {
				okOwner := false
				for _, ow := range owners {
					if ow == img.OwnerID || (ow == "self" && img.OwnerID == acct) {
						okOwner = true
						break
					}
				}
				if !okOwner {
					continue
				}
			}
			if !matchFilter(filters, "image-id", img.ID) ||
				!matchFilter(filters, "name", img.Name) ||
				!matchFilter(filters, "state", img.State) ||
				!matchFilter(filters, "architecture", img.Architecture) ||
				!matchFilter(filters, "owner-id", img.OwnerID) ||
				!matchFilter(filters, "is-public", strconv.FormatBool(img.BuiltIn)) ||
				!matchFilter(filters, "root-device-type", "ebs") ||
				!matchFilter(filters, "virtualization-type", "hvm") ||
				!matchTagFilters(filters, img.Tags) {
				continue
			}
			matched = append(matched, img)
		}
		sort.Slice(matched, func(i, j int) bool { return matched[i].ID < matched[j].ID })
		page, nextTok, err := paginateSlice(matched, f, 100, 1000)
		if err != nil {
			writePaginationError(w, err)
			return true
		}
		var items strings.Builder
		for _, img := range page {
			fmt.Fprintf(&items, `<item><imageId>%s</imageId><name>%s</name><description>%s</description><imageState>%s</imageState><architecture>%s</architecture><imageOwnerId>%s</imageOwnerId><creationDate>%s</creationDate>%s</item>`,
				xmlEsc(img.ID), xmlEsc(img.Name), xmlEsc(img.Description), xmlEsc(img.State), xmlEsc(img.Architecture), xmlEsc(img.OwnerID), xmlEsc(img.CreatedAt), formatTagSet(img.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeImagesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><imagesSet>%s</imagesSet>%s</DescribeImagesResponse>`, items.String(), nextTokenXML(nextTok)))
		return true

	case "CreateImage":
		instID := f.Get("InstanceId")
		name := strings.TrimSpace(f.Get("Name"))
		if name == "" {
			writeEC2Error(w, http.StatusBadRequest, "MissingParameter", "Name is required")
			return true
		}
		var inst Instance
		if ok, _ := s.store.Get(ctx, sid, "instance", instID, &inst); !ok || !ownsAccount(inst.AccountID, acct) || (reg != "" && inst.Region != "" && inst.Region != reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidInstanceID.NotFound", "instance not found: "+instID)
			return true
		}
		if inst.State == "terminated" {
			writeEC2Error(w, http.StatusBadRequest, "IncorrectInstanceState", fmt.Sprintf("instance %s is terminated and cannot be imaged", instID))
			return true
		}
		amiID := newID("ami")
		s.mu.Lock()
		createImgHook := s.createImageHook
		s.mu.Unlock()
		dockerImage := ""
		if createImgHook != nil {
			var err error
			dockerImage, err = createImgHook(ctx, sid, inst, amiID)
			if err != nil {
				writeEC2Error(w, http.StatusInternalServerError, "InternalError", fmt.Sprintf("failed to create image from instance %s: %v", instID, err))
				return true
			}
		}
		snap := Snapshot{
			ID: newID("snap"), VolumeID: "root-" + inst.ID, AccountID: acct, Region: reg, SizeGB: 8,
			Description: "Created by CreateImage for " + inst.ID, State: "completed",
		}
		_ = s.store.Put(ctx, sid, acct, reg, "snapshot", snap.ID, snap)
		img := Image{
			ID: amiID, AccountID: acct, Region: reg, Name: name, Description: f.Get("Description"),
			State: "available", Architecture: "x86_64", OwnerID: acct, RootSnapshotID: snap.ID,
			DockerImage: dockerImage, SourceInstanceID: inst.ID,
			CreatedAt: time.Now().UTC().Format(time.RFC3339), Tags: parseTagSpecs(f),
		}
		_ = s.store.Put(ctx, sid, acct, reg, "image", img.ID, img)
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateImageResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><imageId>%s</imageId></CreateImageResponse>`, img.ID))
		return true

	case "DeregisterImage":
		id := f.Get("ImageId")
		var img Image
		if ok, _ := s.store.Get(ctx, sid, "image", id, &img); !ok || !ownsAccount(img.AccountID, acct) || (reg != "" && img.Region != "" && img.Region != reg) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidAMIID.NotFound", "image not found: "+id)
			return true
		}
		_ = s.store.Delete(ctx, sid, "image", id)
		if img.DockerImage != "" {
			s.mu.Lock()
			rmImgHook := s.removeImageHook
			s.mu.Unlock()
			if rmImgHook != nil {
				_ = rmImgHook(ctx, img.DockerImage)
			}
		}
		writeEC2XML(w, http.StatusOK, `<DeregisterImageResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><return>true</return></DeregisterImageResponse>`)
		return true

	case "CreateFlowLogs":
		resIDs := parseListParams(f, "ResourceId")
		if len(resIDs) == 0 {
			writeEC2Error(w, http.StatusBadRequest, "MissingParameter", "ResourceId is required")
			return true
		}
		resType := f.Get("ResourceType")
		if resType == "" {
			resType = "VPC"
		}
		traffic := strings.ToUpper(f.Get("TrafficType"))
		if traffic == "" {
			traffic = "ALL"
		}
		if !slices.Contains([]string{"ACCEPT", "REJECT", "ALL"}, traffic) {
			writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", "unsupported TrafficType: "+traffic)
			return true
		}
		destType := f.Get("LogDestinationType")
		if destType == "" {
			destType = "cloud-watch-logs"
		}
		tags := parseTagSpecs(f)
		// Validate all resource IDs before persisting any flow log.
		for _, rid := range resIDs {
			switch strings.ToLower(resType) {
			case "vpc":
				var v VPC
				if ok, _ := s.store.Get(ctx, sid, "vpc", rid, &v); !ok || !ownsAccount(v.AccountID, acct) || (reg != "" && v.Region != "" && v.Region != reg) {
					writeEC2Error(w, http.StatusBadRequest, "InvalidVpcID.NotFound", "vpc not found: "+rid)
					return true
				}
			case "subnet":
				var sub Subnet
				if ok, _ := s.store.Get(ctx, sid, "subnet", rid, &sub); !ok || !ownsAccount(sub.AccountID, acct) || (reg != "" && sub.Region != "" && sub.Region != reg) {
					writeEC2Error(w, http.StatusBadRequest, "InvalidSubnetID.NotFound", "subnet not found: "+rid)
					return true
				}
			default:
				writeEC2Error(w, http.StatusBadRequest, "InvalidParameterValue", "unsupported ResourceType: "+resType)
				return true
			}
		}
		var flIDs strings.Builder
		for _, rid := range resIDs {
			fl := FlowLog{
				ID:                 newID("fl"),
				AccountID:          acct,
				Region:             reg,
				ResourceID:         rid,
				ResourceType:       resType,
				TrafficType:        traffic,
				LogDestinationType: destType,
				LogGroupName:       f.Get("LogGroupName"),
				LogDestination:     f.Get("LogDestination"),
				Status:             "ACTIVE",
				CreatedAt:          time.Now().UTC().Format(time.RFC3339),
				Tags:               tags,
			}
			_ = s.store.Put(ctx, sid, acct, reg, "flowlog", fl.ID, fl)
			fmt.Fprintf(&flIDs, `<item>%s</item>`, fl.ID)
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateFlowLogsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><flowLogIdSet>%s</flowLogIdSet><unsuccessful/></CreateFlowLogsResponse>`, flIDs.String()))
		return true

	case "DescribeFlowLogs":
		ids := parseListParam(f, "FlowLogId")
		filters := parseEC2Filters(f)
		list, _ := ListTypedByAccount[FlowLog](ctx, s.store, sid, acct, "flowlog")
		matched := make([]FlowLog, 0, len(list))
		for _, fl := range list {
			if reg != "" && fl.Region != "" && fl.Region != reg {
				continue
			}
			if len(ids) > 0 && !slices.Contains(ids, fl.ID) {
				continue
			}
			if !matchFilter(filters, "flow-log-id", fl.ID) ||
				!matchFilter(filters, "resource-id", fl.ResourceID) ||
				!matchFilter(filters, "traffic-type", fl.TrafficType) ||
				!matchFilter(filters, "log-destination-type", fl.LogDestinationType) ||
				!matchFilter(filters, "log-group-name", fl.LogGroupName) ||
				!matchTagFilters(filters, fl.Tags) {
				continue
			}
			matched = append(matched, fl)
		}
		sort.Slice(matched, func(i, j int) bool { return matched[i].ID < matched[j].ID })
		page, nextTok, err := paginateSlice(matched, f, 100, 1000)
		if err != nil {
			writePaginationError(w, err)
			return true
		}
		var items strings.Builder
		for _, fl := range page {
			fmt.Fprintf(&items, `<item><flowLogId>%s</flowLogId><flowLogStatus>%s</flowLogStatus><resourceId>%s</resourceId><trafficType>%s</trafficType><logDestinationType>%s</logDestinationType><logGroupName>%s</logGroupName><logDestination>%s</logDestination><creationTime>%s</creationTime>%s</item>`,
				fl.ID, xmlEsc(fl.Status), xmlEsc(fl.ResourceID), xmlEsc(fl.TrafficType), xmlEsc(fl.LogDestinationType), xmlEsc(fl.LogGroupName), xmlEsc(fl.LogDestination), xmlEsc(fl.CreatedAt), formatTagSet(fl.Tags))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeFlowLogsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><flowLogSet>%s</flowLogSet>%s</DescribeFlowLogsResponse>`, items.String(), nextTokenXML(nextTok)))
		return true

	case "DeleteFlowLogs":
		ids := parseListParams(f, "FlowLogId")
		for _, id := range ids {
			var fl FlowLog
			if ok, _ := s.store.Get(ctx, sid, "flowlog", id, &fl); ok && ownsAccount(fl.AccountID, acct) && (reg == "" || fl.Region == "" || fl.Region == reg) {
				_ = s.store.Delete(ctx, sid, "flowlog", id)
			}
		}
		writeEC2XML(w, http.StatusOK, `<DeleteFlowLogsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><unsuccessful/></DeleteFlowLogsResponse>`)
		return true
	}
	return false
}
