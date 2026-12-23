package efsmt

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	mtKind = "efs_mount_target"
	apKind = "efs_access_point"
)

var (
	validFSIDRe = regexp.MustCompile(`^fs-[0-9a-f]+$`)
	validMTIDRe = regexp.MustCompile(`^fsmt-[0-9a-f]+$`)
	validAPIDRe = regexp.MustCompile(`^fsap-[0-9a-f]+$`)
)

// AccessPoint mirrors the AWS EFS AccessPointDescription wire shape.
type AccessPoint struct {
	AccessPointId  string            `json:"AccessPointId"`
	AccessPointArn string            `json:"AccessPointArn"`
	FileSystemId   string            `json:"FileSystemId"`
	OwnerId        string            `json:"OwnerId"`
	Name           string            `json:"Name,omitempty"`
	LifeCycleState string            `json:"LifeCycleState"`
	PosixUser      *PosixUser        `json:"PosixUser,omitempty"`
	RootDirectory  *RootDirectory    `json:"RootDirectory,omitempty"`
	Tags           []EFSTag          `json:"Tags,omitempty"`
	Region         string            `json:"-"`
}

type PosixUser struct {
	Uid           int   `json:"Uid"`
	Gid           int   `json:"Gid"`
	SecondaryGids []int `json:"SecondaryGids,omitempty"`
}

type CreationInfo struct {
	OwnerUid    int    `json:"OwnerUid"`
	OwnerGid    int    `json:"OwnerGid"`
	Permissions string `json:"Permissions"`
}

type RootDirectory struct {
	Path         string        `json:"Path,omitempty"`
	CreationInfo *CreationInfo `json:"CreationInfo,omitempty"`
}

type EFSTag struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

type storedAccessPoint struct {
	AccessPoint
	Region string `json:"_region"`
}

// MountTarget mirrors the AWS EFS MountTargetDescription wire shape.
type MountTarget struct {
	OwnerId              string `json:"OwnerId"`
	MountTargetId        string `json:"MountTargetId"`
	FileSystemId         string `json:"FileSystemId"`
	SubnetId             string `json:"SubnetId"`
	LifeCycleState       string `json:"LifeCycleState"`
	IpAddress            string `json:"IpAddress"`
	NetworkInterfaceId   string `json:"NetworkInterfaceId"`
	AvailabilityZoneId   string `json:"AvailabilityZoneId"`
	AvailabilityZoneName string `json:"AvailabilityZoneName"`
	VpcId                string `json:"VpcId"`
}

// storedMountTarget persists MountTarget plus its region and attached security groups.
type storedMountTarget struct {
	MountTarget
	Region         string   `json:"_region"`
	SecurityGroups []string `json:"_security_groups"`
}

type Service struct {
	ec2Store *ec2cp.Store
	docker   dockerctl.Client
	onChange func(sessionID string)
	writeMu  sync.Mutex
	mu       sync.RWMutex
}

func NewService(ec2Store *ec2cp.Store) *Service {
	return &Service{ec2Store: ec2Store}
}

// SetDocker wires a Docker client so CreateFileSystem/DeleteFileSystem manage session-labeled EFS volumes.
func (s *Service) SetDocker(d dockerctl.Client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.docker = d
}

// SetOnChange registers a callback fired when mount targets or their SGs change.
func (s *Service) SetOnChange(fn func(sessionID string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onChange = fn
}

func (s *Service) notifyChange(sid string) {
	s.mu.RLock()
	fn := s.onChange
	s.mu.RUnlock()
	if fn != nil {
		fn(sid)
	}
}

// EFSVolumeName returns the canonical Docker volume name shared by EC2, ECS, and Lambda.
func EFSVolumeName(sessionID, fsID string) string {
	return fmt.Sprintf("aws-arena-efs-%s-%s", sessionID, fsID)
}

// EnsureFileSystemVolume creates the session-labeled Docker volume backing fsID if Docker is wired.
func (s *Service) EnsureFileSystemVolume(ctx context.Context, sessionID, fsID string) error {
	if s == nil || !validFSIDRe.MatchString(fsID) {
		return nil
	}
	s.mu.RLock()
	d := s.docker
	s.mu.RUnlock()
	if d == nil {
		return nil
	}
	return d.EnsureVolume(ctx, EFSVolumeName(sessionID, fsID), map[string]string{
		"aws-arena.session": sessionID,
		"aws-arena.role":    "efs",
		"aws-arena.efs":     fsID,
	})
}

// RemoveFileSystemVolume removes the Docker volume backing fsID if Docker is wired.
func (s *Service) RemoveFileSystemVolume(ctx context.Context, sessionID, fsID string) error {
	if s == nil || !validFSIDRe.MatchString(fsID) {
		return nil
	}
	s.mu.RLock()
	d := s.docker
	s.mu.RUnlock()
	if d == nil {
		return nil
	}
	return d.RemoveVolume(ctx, EFSVolumeName(sessionID, fsID))
}

func mtKey(acct, reg, mtID string) string {
	return acct + "|" + reg + "|" + mtID
}

func newID(prefix string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeEFSError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("X-Amzn-Errortype", code)
	writeJSON(w, status, map[string]string{
		"ErrorCode": code,
		"Message":   msg,
	})
}

func extractEscapedID(rawPath, prefix string) (string, bool) {
	if !strings.HasPrefix(rawPath, prefix) {
		return "", false
	}
	seg := strings.TrimPrefix(rawPath, prefix)
	if seg == "" || strings.Contains(seg, "/") || strings.Contains(strings.ToLower(seg), "%2f") {
		return "", false
	}
	unesc, err := url.PathUnescape(seg)
	if err != nil || unesc == "" || strings.Contains(unesc, "/") {
		return "", false
	}
	return unesc, true
}

func stripEFSVersionPrefix(rawPath string) string {
	if strings.HasPrefix(rawPath, "/2015-02-01/") {
		return strings.TrimPrefix(rawPath, "/2015-02-01")
	}
	if strings.HasPrefix(rawPath, "/2019-07-01/") {
		return strings.TrimPrefix(rawPath, "/2019-07-01")
	}
	return rawPath
}

func azIDFromName(region, az string) string {
	shortReg := "use1"
	if parts := strings.Split(region, "-"); len(parts) >= 3 && len(parts[0]) >= 2 && len(parts[1]) >= 1 {
		shortReg = parts[0][:2] + parts[1][:1] + parts[2]
	}
	if az == "" {
		return shortReg + "-az1"
	}
	suffix := az[len(az)-1:]
	switch suffix {
	case "a":
		return shortReg + "-az1"
	case "b":
		return shortReg + "-az2"
	case "c":
		return shortReg + "-az3"
	case "d":
		return shortReg + "-az4"
	case "e":
		return shortReg + "-az5"
	case "f":
		return shortReg + "-az6"
	default:
		return shortReg + "-az1"
	}
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if s.ec2Store == nil || caller == nil || p == nil {
		return false
	}
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	rawPath := stripEFSVersionPrefix(strings.TrimRight(r.URL.EscapedPath(), "/"))

	switch p.Operation {
	case "CreateMountTarget":
		s.handleCreateMountTarget(w, r, p, sid, acct, reg)
		return true
	case "CreateAccessPoint":
		s.handleCreateAccessPoint(w, r, p, sid, acct, reg)
		return true
	case "DescribeAccessPoints":
		s.handleDescribeAccessPoints(w, r, sid, acct, reg)
		return true
	case "DeleteAccessPoint":
		apID, ok := extractEscapedID(rawPath, "/access-points/")
		if !ok || !validAPIDRe.MatchString(apID) {
			writeEFSError(w, http.StatusBadRequest, "BadRequest", "invalid access point ID")
			return true
		}
		var existing storedAccessPoint
		found, _ := s.ec2Store.Get(ctx, sid, apKind, mtKey(acct, reg, apID), &existing)
		if !found || existing.OwnerId != acct || existing.Region != reg {
			writeEFSError(w, http.StatusNotFound, "AccessPointNotFound", "The access point '"+apID+"' does not exist")
			return true
		}
		_ = s.ec2Store.Delete(ctx, sid, apKind, mtKey(acct, reg, apID))
		w.WriteHeader(http.StatusNoContent)
		return true
	case "DescribeMountTargets":
		s.handleDescribeMountTargets(w, r, sid, acct, reg)
		return true
	case "DeleteMountTarget":
		mtID, ok := extractEscapedID(rawPath, "/mount-targets/")
		if !ok || !validMTIDRe.MatchString(mtID) {
			writeEFSError(w, http.StatusBadRequest, "BadRequest", "invalid mount target ID")
			return true
		}
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
		var existing storedMountTarget
		found, err := s.ec2Store.Get(ctx, sid, mtKind, mtKey(acct, reg, mtID), &existing)
		if err != nil {
			writeEFSError(w, http.StatusInternalServerError, "InternalServerError", err.Error())
			return true
		}
		if !found || existing.OwnerId != acct || existing.Region != reg {
			writeEFSError(w, http.StatusNotFound, "MountTargetNotFound", "The mount target '"+mtID+"' does not exist")
			return true
		}
		if err := s.ec2Store.Delete(ctx, sid, mtKind, mtKey(acct, reg, mtID)); err != nil {
			writeEFSError(w, http.StatusInternalServerError, "InternalServerError", err.Error())
			return true
		}
		s.notifyChange(sid)
		w.WriteHeader(http.StatusNoContent)
		return true
	case "DescribeMountTargetSecurityGroups":
		mtID, ok := extractEscapedID(strings.TrimSuffix(rawPath, "/security-groups"), "/mount-targets/")
		if !ok || !validMTIDRe.MatchString(mtID) {
			writeEFSError(w, http.StatusBadRequest, "BadRequest", "invalid mount target ID")
			return true
		}
		var existing storedMountTarget
		found, err := s.ec2Store.Get(ctx, sid, mtKind, mtKey(acct, reg, mtID), &existing)
		if err != nil {
			writeEFSError(w, http.StatusInternalServerError, "InternalServerError", err.Error())
			return true
		}
		if !found || existing.OwnerId != acct || existing.Region != reg {
			writeEFSError(w, http.StatusNotFound, "MountTargetNotFound", "The mount target '"+mtID+"' does not exist")
			return true
		}
		sgs := existing.SecurityGroups
		if sgs == nil {
			sgs = []string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"SecurityGroups": sgs})
		return true
	case "ModifyMountTargetSecurityGroups":
		mtID, ok := extractEscapedID(strings.TrimSuffix(rawPath, "/security-groups"), "/mount-targets/")
		if !ok || !validMTIDRe.MatchString(mtID) {
			writeEFSError(w, http.StatusBadRequest, "BadRequest", "invalid mount target ID")
			return true
		}
		var req struct {
			SecurityGroups []string `json:"SecurityGroups"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeEFSError(w, http.StatusBadRequest, "BadRequest", "invalid request body")
			return true
		}
		if len(req.SecurityGroups) < 1 || len(req.SecurityGroups) > 5 {
			writeEFSError(w, http.StatusBadRequest, "InvalidParameter", "SecurityGroups must contain between 1 and 5 security group IDs")
			return true
		}
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
		var existing storedMountTarget
		found, err := s.ec2Store.Get(ctx, sid, mtKind, mtKey(acct, reg, mtID), &existing)
		if err != nil {
			writeEFSError(w, http.StatusInternalServerError, "InternalServerError", err.Error())
			return true
		}
		if !found || existing.OwnerId != acct || existing.Region != reg {
			writeEFSError(w, http.StatusNotFound, "MountTargetNotFound", "The mount target '"+mtID+"' does not exist")
			return true
		}
		if err := s.validateSGs(ctx, sid, acct, reg, existing.VpcId, req.SecurityGroups); err != nil {
			writeEFSError(w, http.StatusBadRequest, "SecurityGroupNotFound", err.Error())
			return true
		}
		existing.SecurityGroups = append([]string{}, req.SecurityGroups...)
		if err := s.ec2Store.Put(ctx, sid, acct, reg, mtKind, mtKey(acct, reg, mtID), existing); err != nil {
			writeEFSError(w, http.StatusInternalServerError, "InternalServerError", err.Error())
			return true
		}
		s.notifyChange(sid)
		w.WriteHeader(http.StatusNoContent)
		return true
	case "DeleteFileSystem":
		fsID, ok := extractEscapedID(rawPath, "/file-systems/")
		if !ok {
			writeEFSError(w, http.StatusBadRequest, "BadRequest", "invalid file system ID")
			return true
		}
		s.writeMu.Lock()
		all, err := ec2cp.ListTypedByAccount[storedMountTarget](ctx, s.ec2Store, sid, acct, mtKind)
		s.writeMu.Unlock()
		if err != nil {
			writeEFSError(w, http.StatusInternalServerError, "InternalServerError", err.Error())
			return true
		}
		for _, mt := range all {
			if mt.OwnerId == acct && mt.Region == reg && mt.FileSystemId == fsID {
				writeEFSError(w, http.StatusConflict, "FileSystemInUse", "File system has mount targets")
				return true
			}
		}
		return false
	}
	return false
}

type efsErr struct{ msg string }

func (e efsErr) Error() string { return e.msg }

func (s *Service) validateSGs(ctx context.Context, sid, acct, reg, vpcID string, sgIDs []string) error {
	for _, sgID := range sgIDs {
		var sg ec2cp.SecurityGroup
		ok, err := s.ec2Store.Get(ctx, sid, "sg", sgID, &sg)
		if err != nil || !ok || sg.AccountID != acct || sg.Region != reg {
			return efsErr{msg: "The security group '" + sgID + "' does not exist"}
		}
		if sg.VpcID != vpcID {
			return efsErr{msg: "The security group '" + sgID + "' does not belong to VPC '" + vpcID + "'"}
		}
	}
	return nil
}

func (s *Service) handleCreateMountTarget(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, sid, acct, reg string) {
	ctx := r.Context()
	var req struct {
		FileSystemId   string   `json:"FileSystemId"`
		SubnetId       string   `json:"SubnetId"`
		IpAddress      string   `json:"IpAddress"`
		SecurityGroups []string `json:"SecurityGroups"`
	}
	if err := json.Unmarshal(p.RawBody, &req); err != nil {
		writeEFSError(w, http.StatusBadRequest, "BadRequest", "invalid JSON body")
		return
	}
	if !validFSIDRe.MatchString(req.FileSystemId) {
		writeEFSError(w, http.StatusBadRequest, "BadRequest", "invalid FileSystemId")
		return
	}
	if req.SubnetId == "" {
		writeEFSError(w, http.StatusBadRequest, "BadRequest", "SubnetId is required")
		return
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	var sub ec2cp.Subnet
	ok, err := s.ec2Store.Get(ctx, sid, "subnet", req.SubnetId, &sub)
	if err != nil {
		writeEFSError(w, http.StatusInternalServerError, "InternalServerError", err.Error())
		return
	}
	if !ok || sub.AccountID != acct || sub.Region != reg {
		writeEFSError(w, http.StatusBadRequest, "SubnetNotFound", "The subnet ID '"+req.SubnetId+"' does not exist")
		return
	}

	all, err := ec2cp.ListTypedByAccount[storedMountTarget](ctx, s.ec2Store, sid, acct, mtKind)
	if err != nil {
		writeEFSError(w, http.StatusInternalServerError, "InternalServerError", err.Error())
		return
	}
	used := s.ec2Store.UsedSubnetIPs(ctx, sid, req.SubnetId)
	for _, mt := range all {
		if mt.OwnerId != acct || mt.Region != reg {
			continue
		}
		if mt.SubnetId == req.SubnetId && mt.IpAddress != "" {
			used[mt.IpAddress] = true
		}
		if mt.FileSystemId == req.FileSystemId {
			if mt.SubnetId == req.SubnetId || (sub.AvailabilityZone != "" && mt.AvailabilityZoneName == sub.AvailabilityZone) {
				writeEFSError(w, http.StatusConflict, "MountTargetConflict", "Mount target already exists in this subnet or availability zone")
				return
			}
		}
	}

	ipAddr := strings.TrimSpace(req.IpAddress)
	if ipAddr != "" {
		parsedIP, err := netip.ParseAddr(ipAddr)
		if err != nil || !parsedIP.Is4() || parsedIP.Is4In6() {
			writeEFSError(w, http.StatusBadRequest, "BadRequest", "invalid IPv4 IpAddress")
			return
		}
		prefix, err := netip.ParsePrefix(sub.CidrBlock)
		if err != nil || !prefix.Addr().Is4() || prefix.Bits() < 1 || prefix.Bits() > 30 {
			writeEFSError(w, http.StatusBadRequest, "BadRequest", "invalid or unusable subnet CIDR "+sub.CidrBlock)
			return
		}
		if !prefix.Contains(parsedIP) {
			writeEFSError(w, http.StatusBadRequest, "BadRequest", "IpAddress is outside subnet CIDR "+sub.CidrBlock)
			return
		}
		if ipAddr == sub.RouterIP || ipAddr == sub.DNSIP {
			writeEFSError(w, http.StatusBadRequest, "BadRequest", "IpAddress is reserved by VPC subnet")
			return
		}
		masked := prefix.Masked().Addr().As4()
		hostBits := uint32(32 - prefix.Bits())
		base := uint32(masked[0])<<24 | uint32(masked[1])<<16 | uint32(masked[2])<<8 | uint32(masked[3])
		bcast := base | ((uint32(1) << hostBits) - 1)
		gw := bcast - 1
		gwStr := netip.AddrFrom4([4]byte{byte(gw >> 24), byte(gw >> 16), byte(gw >> 8), byte(gw)}).String()
		bcastStr := netip.AddrFrom4([4]byte{byte(bcast >> 24), byte(bcast >> 16), byte(bcast >> 8), byte(bcast)}).String()
		if ipAddr == prefix.Masked().Addr().String() || ipAddr == bcastStr || ipAddr == gwStr {
			writeEFSError(w, http.StatusBadRequest, "BadRequest", "IpAddress is reserved by VPC subnet")
			return
		}
		if used[ipAddr] {
			writeEFSError(w, http.StatusBadRequest, "IpAddressInUse", "IP address "+ipAddr+" is already in use")
			return
		}
	} else {
		allocated, err := ec2cp.AllocateNextIP(sub.CidrBlock, used)
		if err != nil {
			writeEFSError(w, http.StatusBadRequest, "BadRequest", err.Error())
			return
		}
		ipAddr = allocated
	}

	sgs := req.SecurityGroups
	if len(sgs) > 0 {
		if err := s.validateSGs(ctx, sid, acct, reg, sub.VpcID, sgs); err != nil {
			writeEFSError(w, http.StatusBadRequest, "SecurityGroupNotFound", err.Error())
			return
		}
	} else {
		allSGs, err := ec2cp.ListTypedByAccount[ec2cp.SecurityGroup](ctx, s.ec2Store, sid, acct, "sg")
		if err != nil {
			writeEFSError(w, http.StatusInternalServerError, "InternalServerError", err.Error())
			return
		}
		for _, sg := range allSGs {
			if sg.Region == reg && sg.VpcID == sub.VpcID && sg.Name == "default" {
				sgs = []string{sg.ID}
				break
			}
		}
	}
	if sgs == nil {
		sgs = []string{}
	}

	mtID := newID("fsmt")
	rec := storedMountTarget{
		MountTarget: MountTarget{
			OwnerId:              acct,
			MountTargetId:        mtID,
			FileSystemId:         req.FileSystemId,
			SubnetId:             req.SubnetId,
			LifeCycleState:       "available",
			IpAddress:            ipAddr,
			NetworkInterfaceId:   newID("eni"),
			AvailabilityZoneId:   azIDFromName(reg, sub.AvailabilityZone),
			AvailabilityZoneName: sub.AvailabilityZone,
			VpcId:                sub.VpcID,
		},
		Region:         reg,
		SecurityGroups: append([]string{}, sgs...),
	}
	if err := s.ec2Store.Put(ctx, sid, acct, reg, mtKind, mtKey(acct, reg, mtID), rec); err != nil {
		writeEFSError(w, http.StatusInternalServerError, "InternalServerError", err.Error())
		return
	}
	_ = s.EnsureFileSystemVolume(ctx, sid, req.FileSystemId)
	s.notifyChange(sid)
	writeJSON(w, http.StatusOK, rec.MountTarget)
}

func (s *Service) handleDescribeMountTargets(w http.ResponseWriter, r *http.Request, sid, acct, reg string) {
	q := r.URL.Query()
	fsID := strings.TrimSpace(q.Get("FileSystemId"))
	mtID := strings.TrimSpace(q.Get("MountTargetId"))

	all, err := ec2cp.ListTypedByAccount[storedMountTarget](r.Context(), s.ec2Store, sid, acct, mtKind)
	if err != nil {
		writeEFSError(w, http.StatusInternalServerError, "InternalServerError", err.Error())
		return
	}
	out := make([]MountTarget, 0)
	for _, mt := range all {
		if mt.OwnerId != acct || mt.Region != reg {
			continue
		}
		if mtID != "" && mt.MountTargetId != mtID {
			continue
		}
		if fsID != "" && mt.FileSystemId != fsID {
			continue
		}
		out = append(out, mt.MountTarget)
	}
	if mtID != "" && len(out) == 0 {
		writeEFSError(w, http.StatusNotFound, "MountTargetNotFound", "The mount target '"+mtID+"' does not exist")
		return
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MountTargetId < out[j].MountTargetId })
	writeJSON(w, http.StatusOK, map[string]any{"MountTargets": out})
}

func (s *Service) handleCreateAccessPoint(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, sid, acct, reg string) {
	ctx := r.Context()
	var req struct {
		FileSystemId  string         `json:"FileSystemId"`
		PosixUser     *PosixUser     `json:"PosixUser"`
		RootDirectory *RootDirectory `json:"RootDirectory"`
		Tags          []EFSTag       `json:"Tags"`
	}
	if err := json.Unmarshal(p.RawBody, &req); err != nil || !validFSIDRe.MatchString(strings.TrimSpace(req.FileSystemId)) {
		writeEFSError(w, http.StatusBadRequest, "BadRequest", "valid FileSystemId is required")
		return
	}
	apID := newID("fsap")
	name := ""
	for _, t := range req.Tags {
		if t.Key == "Name" {
			name = t.Value
			break
		}
	}
	rd := req.RootDirectory
	if rd == nil {
		rd = &RootDirectory{Path: "/"}
	} else if rd.Path == "" {
		rd.Path = "/"
	}
	rec := storedAccessPoint{
		AccessPoint: AccessPoint{
			AccessPointId:  apID,
			AccessPointArn: fmt.Sprintf("arn:aws:elasticfilesystem:%s:%s:access-point/%s", reg, acct, apID),
			FileSystemId:   req.FileSystemId,
			OwnerId:        acct,
			Name:           name,
			LifeCycleState: "available",
			PosixUser:      req.PosixUser,
			RootDirectory:  rd,
			Tags:           req.Tags,
		},
		Region: reg,
	}
	if err := s.ec2Store.Put(ctx, sid, acct, reg, apKind, mtKey(acct, reg, apID), rec); err != nil {
		writeEFSError(w, http.StatusInternalServerError, "InternalServerError", err.Error())
		return
	}
	_ = s.EnsureFileSystemVolume(ctx, sid, req.FileSystemId)
	if s.docker != nil && rd.Path != "" {
		// Provision AccessPoint root directory inside backing volume when running against real Docker.
		if _, isFake := s.docker.(*dockerctl.FakeClient); !isFake {
			cleanPath := path.Clean("/" + rd.Path)
			uid, gid, perms := 0, 0, "0755"
			if rd.CreationInfo != nil {
				uid = rd.CreationInfo.OwnerUid
				gid = rd.CreationInfo.OwnerGid
				if rd.CreationInfo.Permissions != "" {
					perms = rd.CreationInfo.Permissions
				}
			}
			initCmd := fmt.Sprintf("mkdir -p %q && chown %d:%d %q && chmod %s %q", "/efs"+cleanPath, uid, gid, "/efs"+cleanPath, perms, "/efs"+cleanPath)
			if cid, runErr := s.docker.RunContainer(ctx, dockerctl.ContainerSpec{
				Name:  fmt.Sprintf("aws-arena-efsap-%s-%s", sid, apID),
				Image: "alpine:3.20",
				Cmd:   []string{"sh", "-c", initCmd},
				Binds: []string{EFSVolumeName(sid, req.FileSystemId) + ":/efs"},
			}); runErr == nil && cid != "" {
				_ = s.docker.StopRemoveContainer(ctx, cid)
			}
		}
	}
	writeJSON(w, http.StatusOK, rec.AccessPoint)
}

func (s *Service) handleDescribeAccessPoints(w http.ResponseWriter, r *http.Request, sid, acct, reg string) {
	q := r.URL.Query()
	fsID := strings.TrimSpace(q.Get("FileSystemId"))
	apID := strings.TrimSpace(q.Get("AccessPointId"))
	all, err := ec2cp.ListTypedByAccount[storedAccessPoint](r.Context(), s.ec2Store, sid, acct, apKind)
	if err != nil {
		writeEFSError(w, http.StatusInternalServerError, "InternalServerError", err.Error())
		return
	}
	out := make([]AccessPoint, 0)
	for _, ap := range all {
		if ap.OwnerId != acct || ap.Region != reg {
			continue
		}
		if apID != "" && ap.AccessPointId != apID {
			continue
		}
		if fsID != "" && ap.FileSystemId != fsID {
			continue
		}
		out = append(out, ap.AccessPoint)
	}
	if apID != "" && len(out) == 0 {
		writeEFSError(w, http.StatusNotFound, "AccessPointNotFound", "The access point '"+apID+"' does not exist")
		return
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AccessPointId < out[j].AccessPointId })
	writeJSON(w, http.StatusOK, map[string]any{"AccessPoints": out})
}

// ResolveAccessPoint returns an EFS Access Point by ID for ECS/Lambda mount resolution.
func (s *Service) ResolveAccessPoint(ctx context.Context, sid, acct, reg, apID string) (AccessPoint, bool) {
	if s == nil || s.ec2Store == nil || apID == "" {
		return AccessPoint{}, false
	}
	var rec storedAccessPoint
	ok, err := s.ec2Store.Get(ctx, sid, apKind, mtKey(acct, reg, apID), &rec)
	if err != nil || !ok || rec.OwnerId != acct || rec.Region != reg {
		return AccessPoint{}, false
	}
	return rec.AccessPoint, true
}

// MountTargetCounts returns mount target counts per FileSystemId for (sid, accountID, region).
func (s *Service) MountTargetCounts(ctx context.Context, sid, accountID, region string) (map[string]int, error) {
	counts := map[string]int{}
	if s == nil || s.ec2Store == nil {
		return counts, nil
	}
	all, err := ec2cp.ListTypedByAccount[storedMountTarget](ctx, s.ec2Store, sid, accountID, mtKind)
	if err != nil {
		return nil, err
	}
	for _, mt := range all {
		if mt.OwnerId == accountID && mt.Region == region {
			counts[mt.FileSystemId]++
		}
	}
	return counts, nil
}

func extractFSIDFromARNs(arns []string) string {
	for _, a := range arns {
		if idx := strings.Index(a, ":file-system/"); idx >= 0 {
			fsID := a[idx+len(":file-system/"):]
			if validFSIDRe.MatchString(fsID) {
				return fsID
			}
		}
	}
	return ""
}

// TransformEFSResponse creates/removes backing Docker volumes on CreateFileSystem/DeleteFileSystem
// and injects accurate NumberOfMountTargets from Go's efsmt overlay into DescribeFileSystems responses.
func TransformEFSResponse(ctx context.Context, s *Service, p *gateway.ParsedRequest, sid, accountID string, statusCode int, body []byte) []byte {
	if s == nil || p == nil || p.Service != "elasticfilesystem" || statusCode >= 400 {
		return body
	}
	switch p.Operation {
	case "CreateFileSystem":
		if len(body) > 0 {
			var doc struct {
				FileSystemId string `json:"FileSystemId"`
			}
			if json.Unmarshal(body, &doc) == nil && validFSIDRe.MatchString(doc.FileSystemId) {
				_ = s.EnsureFileSystemVolume(ctx, sid, doc.FileSystemId)
			}
		}
		return body
	case "DeleteFileSystem":
		if fsID := extractFSIDFromARNs(p.ResourceARNs); fsID != "" {
			counts, err := s.MountTargetCounts(ctx, sid, accountID, p.Region)
			if err == nil && counts[fsID] == 0 {
				_ = s.RemoveFileSystemVolume(ctx, sid, fsID)
			}
		}
		return body
	case "DescribeFileSystems":
		if len(body) == 0 {
			return body
		}
	default:
		return body
	}
	var doc map[string]any
	if json.Unmarshal(body, &doc) != nil || doc == nil {
		return body
	}
	rawList, ok := doc["FileSystems"].([]any)
	if !ok {
		return body
	}
	counts, err := s.MountTargetCounts(ctx, sid, accountID, p.Region)
	if err != nil {
		return body
	}
	changed := false
	for _, item := range rawList {
		fs, ok := item.(map[string]any)
		if !ok {
			continue
		}
		fsID, _ := fs["FileSystemId"].(string)
		if fsID == "" {
			continue
		}
		fs["NumberOfMountTargets"] = counts[fsID]
		changed = true
	}
	if !changed {
		return body
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return body
	}
	return out
}
