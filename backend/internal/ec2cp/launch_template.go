package ec2cp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func parseBlockDeviceMappings(f url.Values, prefix string) []BlockDeviceMapping {
	var out []BlockDeviceMapping
	for i := 1; i <= 20; i++ {
		base := fmt.Sprintf("%s.%d.", prefix, i)
		dev := strings.TrimSpace(f.Get(base + "DeviceName"))
		snap := strings.TrimSpace(f.Get(base + "Ebs.SnapshotId"))
		szStr := strings.TrimSpace(f.Get(base + "Ebs.VolumeSize"))
		vt := strings.TrimSpace(f.Get(base + "Ebs.VolumeType"))
		if dev == "" && snap == "" && szStr == "" && vt == "" {
			continue
		}
		if dev == "" {
			dev = fmt.Sprintf("/dev/xvd%c", 'f'+i-1)
		}
		sz, _ := strconv.Atoi(szStr)
		iops, _ := strconv.Atoi(strings.TrimSpace(f.Get(base + "Ebs.Iops")))
		delOnTerm := strings.EqualFold(strings.TrimSpace(f.Get(base+"Ebs.DeleteOnTermination")), "true")
		if strings.TrimSpace(f.Get(base+"Ebs.DeleteOnTermination")) == "" {
			delOnTerm = true // AWS defaults EBS root/BDM DeleteOnTermination to true unless explicitly false.
		}
		out = append(out, BlockDeviceMapping{
			DeviceName:          dev,
			VolumeSize:          sz,
			VolumeType:          vt,
			Iops:                iops,
			SnapshotID:          snap,
			Encrypted:           strings.EqualFold(strings.TrimSpace(f.Get(base+"Ebs.Encrypted")), "true"),
			KmsKeyID:            strings.TrimSpace(f.Get(base + "Ebs.KmsKeyId")),
			DeleteOnTermination: delOnTerm,
		})
	}
	return out
}

func parseLTVersionData(f url.Values, verNum int64) LaunchTemplateVersion {
	it := strings.TrimSpace(f.Get("LaunchTemplateData.InstanceType"))
	if it == "" {
		it = "t3.micro"
	}
	img := strings.TrimSpace(f.Get("LaunchTemplateData.ImageId"))
	if img == "" {
		img = "ami-arena-al2023"
	}
	profile := strings.TrimSpace(f.Get("LaunchTemplateData.IamInstanceProfile.Name"))
	if profile == "" {
		profile = strings.TrimSpace(f.Get("LaunchTemplateData.IamInstanceProfile.Arn"))
	}
	return LaunchTemplateVersion{
		VersionNumber:       verNum,
		VersionDescription:  f.Get("VersionDescription"),
		ImageID:             img,
		InstanceType:        it,
		KeyName:             strings.TrimSpace(f.Get("LaunchTemplateData.KeyName")),
		SecurityGroupIDs:    parseListParams(f, "LaunchTemplateData.SecurityGroupId"),
		UserData:            f.Get("LaunchTemplateData.UserData"),
		IamInstanceProfile:  profile,
		BlockDeviceMappings: parseBlockDeviceMappings(f, "LaunchTemplateData.BlockDeviceMapping"),
		CreatedAt:           time.Now().UTC().Format(time.RFC3339),
	}
}

func formatLaunchTemplateXML(lt LaunchTemplate) string {
	return fmt.Sprintf(
		`<item><launchTemplateId>%s</launchTemplateId><launchTemplateName>%s</launchTemplateName><createTime>%s</createTime><createdBy>%s</createdBy><defaultVersionNumber>%d</defaultVersionNumber><latestVersionNumber>%d</latestVersionNumber>%s</item>`,
		xmlEsc(lt.ID), xmlEsc(lt.Name), xmlEsc(lt.CreatedAt), xmlEsc(lt.AccountID),
		lt.DefaultVersionNumber, lt.LatestVersionNumber, formatTagSet(lt.Tags),
	)
}

func formatLTVersionXML(lt LaunchTemplate, v LaunchTemplateVersion) string {
	var sgs strings.Builder
	for _, sg := range v.SecurityGroupIDs {
		fmt.Fprintf(&sgs, `<item>%s</item>`, xmlEsc(sg))
	}
	profXML := ""
	if v.IamInstanceProfile != "" {
		if strings.HasPrefix(v.IamInstanceProfile, "arn:") {
			profXML = fmt.Sprintf(`<iamInstanceProfile><arn>%s</arn></iamInstanceProfile>`, xmlEsc(v.IamInstanceProfile))
		} else {
			profXML = fmt.Sprintf(`<iamInstanceProfile><name>%s</name></iamInstanceProfile>`, xmlEsc(v.IamInstanceProfile))
		}
	}
	return fmt.Sprintf(
		`<item><launchTemplateId>%s</launchTemplateId><launchTemplateName>%s</launchTemplateName><versionNumber>%d</versionNumber><versionDescription>%s</versionDescription><createTime>%s</createTime><defaultVersion>%t</defaultVersion><launchTemplateData><imageId>%s</imageId><instanceType>%s</instanceType><keyName>%s</keyName><securityGroupIdSet>%s</securityGroupIdSet>%s<userData>%s</userData></launchTemplateData></item>`,
		xmlEsc(lt.ID), xmlEsc(lt.Name), v.VersionNumber, xmlEsc(v.VersionDescription), xmlEsc(v.CreatedAt),
		v.VersionNumber == lt.DefaultVersionNumber, xmlEsc(v.ImageID), xmlEsc(v.InstanceType),
		xmlEsc(v.KeyName), sgs.String(), profXML, xmlEsc(v.UserData),
	)
}

func (s *Service) findLaunchTemplate(r *http.Request, sid, acct, reg, id, name string) (*LaunchTemplate, bool) {
	lt, ok := findLaunchTemplateInStore(r.Context(), s.store, sid, acct, reg, id, name)
	return lt, ok
}

func findLaunchTemplateInStore(ctx context.Context, store *Store, sid, acct, reg, id, name string) (*LaunchTemplate, bool) {
	if id != "" {
		var lt LaunchTemplate
		if ok, _ := store.Get(ctx, sid, "launch_template", id, &lt); ok && ownsAccount(lt.AccountID, acct) && (lt.Region == "" || reg == "" || lt.Region == reg) {
			return &lt, true
		}
		return nil, false
	}
	if name != "" {
		all, _ := ListTypedByAccount[LaunchTemplate](ctx, store, sid, acct, "launch_template")
		for i := range all {
			if all[i].Name == name && (all[i].Region == "" || reg == "" || all[i].Region == reg) {
				return &all[i], true
			}
		}
	}
	return nil, false
}

// ResolveLaunchTemplate resolves a launch template and requested version ($Default, $Latest, or numeric)
// scoped strictly to (sid, acct, reg).
func ResolveLaunchTemplate(ctx context.Context, store *Store, sid, acct, reg, id, name, version string) (*LaunchTemplate, *LaunchTemplateVersion, error) {
	lt, ok := findLaunchTemplateInStore(ctx, store, sid, acct, reg, id, name)
	if !ok || lt == nil {
		if id != "" {
			return nil, nil, fmt.Errorf("InvalidLaunchTemplateId.NotFound: launch template not found: %s", id)
		}
		return nil, nil, fmt.Errorf("InvalidLaunchTemplateName.NotFound: launch template not found: %s", name)
	}
	verStr := strings.TrimSpace(version)
	var targetNum int64
	switch verStr {
	case "", "$Default":
		targetNum = lt.DefaultVersionNumber
	case "$Latest":
		targetNum = lt.LatestVersionNumber
	default:
		n, err := strconv.ParseInt(verStr, 10, 64)
		if err != nil || n <= 0 {
			return nil, nil, fmt.Errorf("InvalidParameterValue: invalid launch template version: %s", version)
		}
		targetNum = n
	}
	for i := range lt.Versions {
		if lt.Versions[i].VersionNumber == targetNum {
			v := lt.Versions[i]
			return lt, &v, nil
		}
	}
	return nil, nil, fmt.Errorf("InvalidLaunchTemplateVersion.NotFound: version %s not found for %s", version, lt.ID)
}

func (s *Service) handleLaunchTemplates(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	f := r.Form

	switch p.Operation {
	case "CreateLaunchTemplate":
		s.mu.Lock()
		defer s.mu.Unlock()
		name := strings.TrimSpace(f.Get("LaunchTemplateName"))
		if name == "" {
			writeEC2Error(w, http.StatusBadRequest, "MissingParameter", "LaunchTemplateName is required")
			return true
		}
		if _, exists := s.findLaunchTemplate(r, sid, acct, reg, "", name); exists {
			writeEC2Error(w, http.StatusBadRequest, "InvalidLaunchTemplateName.AlreadyExistsException", "Launch template name already in use: "+name)
			return true
		}
		ver := parseLTVersionData(f, 1)
		for _, sgID := range ver.SecurityGroupIDs {
			var sg SecurityGroup
			if ok, _ := s.store.Get(ctx, sid, "sg", sgID, &sg); !ok || !ownsAccount(sg.AccountID, acct) || (reg != "" && sg.Region != "" && sg.Region != reg) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidGroup.NotFound", "security group not found: "+sgID)
				return true
			}
		}
		lt := LaunchTemplate{
			ID:                   newID("lt"),
			Name:                 name,
			AccountID:            acct,
			Region:               reg,
			DefaultVersionNumber: 1,
			LatestVersionNumber:  1,
			Versions:             []LaunchTemplateVersion{ver},
			CreatedAt:            ver.CreatedAt,
			Tags:                 parseTagSpecs(f),
		}
		if err := s.store.Put(ctx, sid, acct, reg, "launch_template", lt.ID, lt); err != nil {
			writeEC2Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateLaunchTemplateResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><launchTemplate>%s</launchTemplate></CreateLaunchTemplateResponse>`,
			strings.TrimSuffix(strings.TrimPrefix(formatLaunchTemplateXML(lt), "<item>"), "</item>")))
		return true

	case "DescribeLaunchTemplates":
		ids := parseListParam(f, "LaunchTemplateId")
		names := parseListParam(f, "LaunchTemplateName")
		filters := parseEC2Filters(f)
		all, _ := ListTypedByAccount[LaunchTemplate](ctx, s.store, sid, acct, "launch_template")
		matched := make([]LaunchTemplate, 0, len(all))
		for _, lt := range all {
			if reg != "" && lt.Region != "" && lt.Region != reg {
				continue
			}
			if len(ids) > 0 && !slices.Contains(ids, lt.ID) {
				continue
			}
			if len(names) > 0 && !slices.Contains(names, lt.Name) {
				continue
			}
			if !matchFilter(filters, "launch-template-id", lt.ID) ||
				!matchFilter(filters, "launch-template-name", lt.Name) ||
				!matchTagFilters(filters, lt.Tags) {
				continue
			}
			matched = append(matched, lt)
		}
		sort.Slice(matched, func(i, j int) bool { return matched[i].ID < matched[j].ID })
		page, nextTok, err := paginateSlice(matched, f, 100, 200)
		if err != nil {
			writePaginationError(w, err)
			return true
		}
		var items strings.Builder
		for _, lt := range page {
			items.WriteString(formatLaunchTemplateXML(lt))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeLaunchTemplatesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><launchTemplates>%s</launchTemplates>%s</DescribeLaunchTemplatesResponse>`, items.String(), nextTokenXML(nextTok)))
		return true

	case "DescribeLaunchTemplateVersions":
		lt, ok := s.findLaunchTemplate(r, sid, acct, reg, f.Get("LaunchTemplateId"), f.Get("LaunchTemplateName"))
		if !ok {
			writeEC2Error(w, http.StatusBadRequest, "InvalidLaunchTemplateId.NotFound", "launch template not found")
			return true
		}
		wantVers := parseListParam(f, "LaunchTemplateVersion")
		matched := make([]LaunchTemplateVersion, 0, len(lt.Versions))
		for _, v := range lt.Versions {
			if len(wantVers) > 0 {
				match := false
				for _, wv := range wantVers {
					if wv == "$Latest" && v.VersionNumber == lt.LatestVersionNumber {
						match = true
					} else if wv == "$Default" && v.VersionNumber == lt.DefaultVersionNumber {
						match = true
					} else if n, err := strconv.ParseInt(wv, 10, 64); err == nil && n == v.VersionNumber {
						match = true
					}
				}
				if !match {
					continue
				}
			}
			matched = append(matched, v)
		}
		sort.Slice(matched, func(i, j int) bool { return matched[i].VersionNumber < matched[j].VersionNumber })
		page, nextTok, err := paginateSlice(matched, f, 100, 200)
		if err != nil {
			writePaginationError(w, err)
			return true
		}
		var items strings.Builder
		for _, v := range page {
			items.WriteString(formatLTVersionXML(*lt, v))
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DescribeLaunchTemplateVersionsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><launchTemplateVersionSet>%s</launchTemplateVersionSet>%s</DescribeLaunchTemplateVersionsResponse>`, items.String(), nextTokenXML(nextTok)))
		return true

	case "CreateLaunchTemplateVersion":
		s.mu.Lock()
		defer s.mu.Unlock()
		lt, ok := s.findLaunchTemplate(r, sid, acct, reg, f.Get("LaunchTemplateId"), f.Get("LaunchTemplateName"))
		if !ok {
			writeEC2Error(w, http.StatusBadRequest, "InvalidLaunchTemplateId.NotFound", "launch template not found")
			return true
		}
		nextNum := lt.LatestVersionNumber + 1
		ver := parseLTVersionData(f, nextNum)
		for _, sgID := range ver.SecurityGroupIDs {
			var sg SecurityGroup
			if ok, _ := s.store.Get(ctx, sid, "sg", sgID, &sg); !ok || !ownsAccount(sg.AccountID, acct) || (reg != "" && sg.Region != "" && sg.Region != reg) {
				writeEC2Error(w, http.StatusBadRequest, "InvalidGroup.NotFound", "security group not found: "+sgID)
				return true
			}
		}
		lt.LatestVersionNumber = nextNum
		lt.Versions = append(lt.Versions, ver)
		if err := s.store.Put(ctx, sid, acct, reg, "launch_template", lt.ID, *lt); err != nil {
			writeEC2Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<CreateLaunchTemplateVersionResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><launchTemplateVersion>%s</launchTemplateVersion></CreateLaunchTemplateVersionResponse>`,
			strings.TrimSuffix(strings.TrimPrefix(formatLTVersionXML(*lt, ver), "<item>"), "</item>")))
		return true

	case "DeleteLaunchTemplate":
		s.mu.Lock()
		defer s.mu.Unlock()
		lt, ok := s.findLaunchTemplate(r, sid, acct, reg, f.Get("LaunchTemplateId"), f.Get("LaunchTemplateName"))
		if !ok {
			writeEC2Error(w, http.StatusBadRequest, "InvalidLaunchTemplateId.NotFound", "launch template not found")
			return true
		}
		if err := s.store.Delete(ctx, sid, "launch_template", lt.ID); err != nil {
			writeEC2Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		writeEC2XML(w, http.StatusOK, fmt.Sprintf(`<DeleteLaunchTemplateResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><launchTemplate>%s</launchTemplate></DeleteLaunchTemplateResponse>`,
			strings.TrimSuffix(strings.TrimPrefix(formatLaunchTemplateXML(*lt), "<item>"), "</item>")))
		return true
	}
	return false
}
