package reconciler

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

type instanceLimits struct {
	cpus float64
	mem  int64
}

var nonTagCharRe = regexp.MustCompile(`[^a-z0-9._-]+`)

func sanitizeDockerTagPart(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = nonTagCharRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-._")
	if s == "" {
		return "x"
	}
	return s
}

const maxDockerImageRefLen = 128

func boundedImageRef(prefix, tag string, rawParts ...string) string {
	sanitized := make([]string, len(rawParts))
	for i, p := range rawParts {
		sanitized[i] = sanitizeDockerTagPart(p)
	}
	body := strings.Join(sanitized, "-")
	ref := prefix + body + ":" + tag
	if len(ref) <= maxDockerImageRefLen {
		return ref
	}
	sum := sha256.Sum256([]byte(strings.Join(rawParts, "|")))
	hash := hex.EncodeToString(sum[:])[:12]
	maxBody := maxDockerImageRefLen - len(prefix) - len(tag) - 1 - 1 - len(hash)
	if maxBody < 1 {
		return prefix + hash + ":" + tag
	}
	trunc := strings.TrimRight(body[:maxBody], "-._")
	if trunc == "" {
		return prefix + hash + ":" + tag
	}
	return prefix + trunc + "-" + hash + ":" + tag
}

func sanitizeAMIImageTag(sessionID, amiID string) string {
	return boundedImageRef("aws-arena/ami-", "latest", sessionID, amiID)
}

func sanitizeTempRebindTag(sessionID, instID, nonce string) string {
	return boundedImageRef("aws-arena/rebind-", "latest", sessionID, instID, nonce)
}

func instanceContainerName(sessionID, instID string) string {
	return fmt.Sprintf("aws-arena-ec2-%s-%s", sessionID, instID)
}

func ebsVolumeName(sessionID, volID string) string {
	return fmt.Sprintf("aws-arena-vol-%s-%s", sessionID, volID)
}

func ebsSnapshotVolumeName(sessionID, snapID string) string {
	return fmt.Sprintf("aws-arena-snap-%s-%s", sessionID, snapID)
}

func efsVolumeName(sessionID, fsID string) string {
	return fmt.Sprintf("aws-arena-efs-%s-%s", sessionID, fsID)
}

func limitsForType(instanceType string) instanceLimits {
	switch instanceType {
	case "t3.nano":
		return instanceLimits{cpus: 0.5, mem: 512 * 1024 * 1024}
	case "t3.small":
		return instanceLimits{cpus: 1, mem: 2048 * 1024 * 1024}
	default: // t3.micro and fallback
		return instanceLimits{cpus: 1, mem: 1024 * 1024 * 1024}
	}
}

func (r *Reconciler) ReconcileVolume(ctx context.Context, sessionID string, vol ec2cp.Volume) error {
	return r.EnsureEBSVolume(ctx, sessionID, vol.ID)
}

func (r *Reconciler) EnsureEBSVolume(ctx context.Context, sessionID, volID string) error {
	return r.docker.EnsureVolume(ctx, ebsVolumeName(sessionID, volID), map[string]string{
		"aws-arena.session": sessionID,
		"aws-arena.role":    "ebs",
		"aws-arena.volume":  volID,
	})
}

func (r *Reconciler) RemoveEBSVolume(ctx context.Context, sessionID, volID string) error {
	return r.docker.RemoveVolume(ctx, ebsVolumeName(sessionID, volID))
}

func (r *Reconciler) CreateEBSSnapshot(ctx context.Context, sessionID, volID, snapID string) error {
	srcVol := ebsVolumeName(sessionID, volID)
	dstVol := ebsSnapshotVolumeName(sessionID, snapID)
	if err := r.EnsureEBSVolume(ctx, sessionID, volID); err != nil {
		return err
	}
	if err := r.docker.EnsureVolume(ctx, dstVol, map[string]string{
		"aws-arena.session":  sessionID,
		"aws-arena.role":     "ebs-snapshot",
		"aws-arena.snapshot": snapID,
	}); err != nil {
		return err
	}
	if err := r.docker.CopyVolume(ctx, sessionID, srcVol, dstVol, r.cfg.RouterImage); err != nil {
		_ = r.docker.RemoveVolume(context.Background(), dstVol)
		return err
	}
	return nil
}

func (r *Reconciler) CopyEBSSnapshot(ctx context.Context, sessionID, srcSnapID, dstSnapID string) error {
	srcVol := ebsSnapshotVolumeName(sessionID, srcSnapID)
	dstVol := ebsSnapshotVolumeName(sessionID, dstSnapID)
	if err := r.docker.EnsureVolume(ctx, dstVol, map[string]string{
		"aws-arena.session":  sessionID,
		"aws-arena.role":     "ebs-snapshot",
		"aws-arena.snapshot": dstSnapID,
	}); err != nil {
		return err
	}
	if err := r.docker.CopyVolume(ctx, sessionID, srcVol, dstVol, r.cfg.RouterImage); err != nil {
		_ = r.docker.RemoveVolume(context.Background(), dstVol)
		return err
	}
	return nil
}

func (r *Reconciler) RestoreEBSSnapshot(ctx context.Context, sessionID, snapID, volID string) error {
	srcVol := ebsSnapshotVolumeName(sessionID, snapID)
	dstVol := ebsVolumeName(sessionID, volID)
	if err := r.EnsureEBSVolume(ctx, sessionID, volID); err != nil {
		return err
	}
	if err := r.docker.CopyVolume(ctx, sessionID, srcVol, dstVol, r.cfg.RouterImage); err != nil {
		_ = r.docker.RemoveVolume(context.Background(), dstVol)
		return err
	}
	return nil
}

func (r *Reconciler) RemoveEBSSnapshot(ctx context.Context, sessionID, snapID string) error {
	return r.docker.RemoveVolume(ctx, ebsSnapshotVolumeName(sessionID, snapID))
}

func (r *Reconciler) RebootInstance(ctx context.Context, sessionID string, inst ec2cp.Instance) error {
	ref := inst.ContainerID
	if ref == "" {
		ref = instanceContainerName(sessionID, inst.ID)
	}
	return r.docker.RestartContainer(ctx, ref)
}

func (r *Reconciler) GetInstanceConsoleOutput(ctx context.Context, sessionID string, inst ec2cp.Instance) (string, error) {
	ref := inst.ContainerID
	if ref == "" {
		ref = instanceContainerName(sessionID, inst.ID)
	}
	return r.docker.ContainerLogs(ctx, ref, 200)
}

func (r *Reconciler) CreateImageFromInstance(ctx context.Context, sessionID string, inst ec2cp.Instance, amiID string) (string, error) {
	ref := inst.ContainerID
	if ref == "" {
		ref = instanceContainerName(sessionID, inst.ID)
	}
	repoTag := sanitizeAMIImageTag(sessionID, amiID)
	_, err := r.docker.CommitContainer(ctx, ref, repoTag, map[string]string{
		"aws-arena.session": sessionID,
		"aws-arena.role":    "ami",
		"aws-arena.ami":     amiID,
	})
	if err != nil {
		return "", err
	}
	return repoTag, nil
}

func (r *Reconciler) RemoveImage(ctx context.Context, dockerImage string) error {
	if dockerImage == "" {
		return nil
	}
	return r.docker.RemoveImage(ctx, dockerImage, true)
}

// efsAllowedBySG checks whether any security group attached to mt permits inbound TCP/2049
// from inst (either via CIDR match on inst.PrivateIP or via a referenced SG in inst.SecurityGroupIDs).
// Fails closed when mt has no SGs, inst has no valid IPv4 PrivateIP, or no rule matches.
func efsAllowedBySG(sgs []ec2cp.SecurityGroup, inst ec2cp.Instance, mt efsMountTargetRecord) bool {
	if len(mt.SecurityGroups) == 0 || inst.PrivateIP == "" {
		return false
	}
	instIP, err := netip.ParseAddr(inst.PrivateIP)
	if err != nil || !instIP.Is4() {
		return false
	}
	sgByID := make(map[string]ec2cp.SecurityGroup, len(sgs))
	for _, sg := range sgs {
		sgByID[sg.ID] = sg
	}
	for _, mtSGID := range mt.SecurityGroups {
		sg, ok := sgByID[mtSGID]
		if !ok {
			continue
		}
		if inst.AccountID != "" && sg.AccountID != "" && sg.AccountID != inst.AccountID {
			continue
		}
		if inst.Region != "" && sg.Region != "" && sg.Region != inst.Region {
			continue
		}
		for _, rule := range sg.Ingress {
			proto := strings.ToLower(strings.TrimSpace(rule.Protocol))
			switch proto {
			case "-1", "all":
				// all protocols/ports
			case "tcp", "6":
				if !(rule.FromPort <= 0 && rule.ToPort <= 0) && !(rule.FromPort <= 2049 && rule.ToPort >= 2049) {
					continue
				}
			default:
				continue
			}
			if rule.SourceSecurityGroupID != "" {
				if slices.Contains(inst.SecurityGroupIDs, rule.SourceSecurityGroupID) {
					return true
				}
				continue
			}
			if rule.CidrIP != "" {
				if pfx, err := netip.ParsePrefix(rule.CidrIP); err == nil && pfx.Contains(instIP) {
					return true
				}
			}
		}
	}
	return false
}

func (r *Reconciler) resolveInstanceImage(ctx context.Context, sessionID string, inst ec2cp.Instance) string {
	if r.store != nil && strings.HasPrefix(inst.ImageID, "ami-") {
		var img ec2cp.Image
		if ok, _ := r.store.Get(ctx, sessionID, "image", inst.ImageID, &img); ok && img.DockerImage != "" {
			acctOK := inst.AccountID == "" || img.AccountID == "" || img.AccountID == inst.AccountID
			regOK := inst.Region == "" || img.Region == "" || img.Region == inst.Region
			if acctOK && regOK {
				return img.DockerImage
			}
		}
	}
	if strings.Contains(strings.ToLower(inst.ImageID), "ubuntu") {
		return r.cfg.EC2UbuntuImage
	}
	return r.cfg.EC2AL2023Image
}

func (r *Reconciler) computeInstanceBindsAndDNS(ctx context.Context, sessionID string, inst ec2cp.Instance) (binds []string, dnsServers []string) {
	if r.store == nil {
		return nil, nil
	}
	var sub ec2cp.Subnet
	if ok, _ := r.store.Get(ctx, sessionID, "subnet", inst.SubnetID, &sub); ok && sub.RouterIP != "" {
		dnsServers = []string{sub.RouterIP}
	}
	// Attached EBS volumes currently in-use on this instance.
	vols, _ := ec2cp.ListTyped[ec2cp.Volume](ctx, r.store, sessionID, "volume")
	for _, v := range vols {
		if v.InstanceID != inst.ID || v.State != "in-use" {
			continue
		}
		if inst.AccountID != "" && v.AccountID != "" && v.AccountID != inst.AccountID {
			continue
		}
		if inst.Region != "" && v.Region != "" && v.Region != inst.Region {
			continue
		}
		_ = r.EnsureEBSVolume(ctx, sessionID, v.ID)
		binds = append(binds, fmt.Sprintf("%s:/mnt/arena-ebs/%s", ebsVolumeName(sessionID, v.ID), v.ID))
	}
	// Shared EFS volumes with a mount target in the instance's VPC allowed by SG TCP/2049.
	if inst.VpcID != "" {
		mts, _ := ec2cp.ListTyped[efsMountTargetRecord](ctx, r.store, sessionID, "efs_mount_target")
		if len(mts) > 0 {
			sgs, _ := ec2cp.ListTyped[ec2cp.SecurityGroup](ctx, r.store, sessionID, "sg")
			allowedFS := map[string]bool{}
			for _, mt := range mts {
				if mt.VpcId != inst.VpcID || mt.FileSystemId == "" {
					continue
				}
				if inst.AccountID != "" && mt.OwnerId != "" && mt.OwnerId != inst.AccountID {
					continue
				}
				if inst.Region != "" && mt.Region != "" && mt.Region != inst.Region {
					continue
				}
				if efsAllowedBySG(sgs, inst, mt) {
					allowedFS[mt.FileSystemId] = true
				}
			}
			for fsID := range allowedFS {
				volName := efsVolumeName(sessionID, fsID)
				_ = r.docker.EnsureVolume(ctx, volName, map[string]string{
					"aws-arena.session": sessionID,
					"aws-arena.role":    "efs",
					"aws-arena.efs":     fsID,
				})
				binds = append(binds, fmt.Sprintf("%s:/mnt/arena-efs/%s", volName, fsID))
			}
		}
	}
	sort.Strings(binds)
	return binds, dnsServers
}

func userDataSHA(userData string) string {
	if userData == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(userData))
	return hex.EncodeToString(sum[:8])
}

func (r *Reconciler) instanceContainerSpec(sessionID string, inst ec2cp.Instance, image string, binds, dnsServers []string) dockerctl.ContainerSpec {
	lim := limitsForType(inst.InstanceType)
	return dockerctl.ContainerSpec{
		Name:        instanceContainerName(sessionID, inst.ID),
		Image:       image,
		Network:     fmt.Sprintf("aws-arena-%s-%s", sessionID, inst.SubnetID),
		IP:          inst.PrivateIP,
		DNS:         dnsServers,
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
		Binds:       binds,
		CPUs:        lim.cpus,
		MemoryBytes: lim.mem,
		PidsLimit:   256,
		Env: []string{
			"AWS_DEFAULT_REGION=" + inst.Region,
			"ARENA_INSTANCE_ID=" + inst.ID,
		},
		Labels: map[string]string{
			"aws-arena.session":       sessionID,
			"aws-arena.role":          "ec2",
			"aws-arena.instance":      inst.ID,
			"aws-arena.instance-type": inst.InstanceType,
			"aws-arena.userdata-sha":  userDataSHA(inst.UserData),
		},
	}
}

func (r *Reconciler) ReconcileInstance(ctx context.Context, sessionID string, inst ec2cp.Instance) error {
	if r.isStopped(sessionID) {
		return nil
	}
	name := instanceContainerName(sessionID, inst.ID)
	key := sessionID + "|" + inst.ID

	if inst.State == "terminated" {
		_ = r.docker.StopRemoveContainer(ctx, name)
		r.mu.Lock()
		delete(r.ec2Containers, key)
		delete(r.ec2Binds, key)
		r.mu.Unlock()
		return nil
	}
	if inst.State == "stopped" {
		_ = r.docker.StopContainer(ctx, name)
		return nil
	}

	binds, dnsServers := r.computeInstanceBindsAndDNS(ctx, sessionID, inst)
	var exists, running, paused bool
	var existingLabels map[string]string
	if info, iErr := r.docker.InspectContainer(ctx, name); iErr == nil && info != nil {
		exists = true
		running = info.Running
		paused = info.Paused
		existingLabels = info.Labels
	} else {
		var exitCode int
		running, exitCode, _ = r.docker.ContainerRunning(ctx, name)
		exists = running || exitCode != -1
	}

	r.mu.RLock()
	prevBinds, hasPrevBinds := r.ec2Binds[key]
	r.mu.RUnlock()

	if exists {
		bindsChanged := hasPrevBinds && !slices.Equal(prevBinds, binds)
		prevType := existingLabels["aws-arena.instance-type"]
		typeChanged := prevType != "" && inst.InstanceType != "" && prevType != inst.InstanceType
		prevUDSHA := existingLabels["aws-arena.userdata-sha"]
		curUDSHA := userDataSHA(inst.UserData)
		userDataChanged := existingLabels != nil && curUDSHA != "" && prevUDSHA != curUDSHA
		if !bindsChanged && !typeChanged {
			if paused {
				if r.isStopped(sessionID) {
					return nil
				}
				if err := r.docker.UnpauseContainer(ctx, name); err != nil {
					if !strings.Contains(err.Error(), "404") && !strings.Contains(err.Error(), "not found") {
						return err
					}
					exists = false
				}
			} else if !running {
				if r.isStopped(sessionID) {
					return nil
				}
				if err := r.docker.StartContainer(ctx, name); err != nil {
					if !strings.Contains(err.Error(), "404") && !strings.Contains(err.Error(), "not found") {
						return err
					}
					// Fall through to recreate if container disappeared concurrently.
					exists = false
				} else if userDataChanged {
					if decoded, decErr := base64.StdEncoding.DecodeString(inst.UserData); decErr == nil {
						b64 := base64.StdEncoding.EncodeToString(decoded)
						cmd := fmt.Sprintf("if [ \"$(cat /var/lib/arena/.user-data-done 2>/dev/null)\" != \"%s\" ]; then echo %s | base64 -d > /var/lib/arena/user-data && chmod +x /var/lib/arena/user-data && bash /var/lib/arena/user-data >> /var/log/cloud-init-output.log 2>&1; echo %s > /var/lib/arena/.user-data-done; fi", curUDSHA, b64, curUDSHA)
						_, _, _, _ = r.docker.Exec(ctx, name, []string{"bash", "-c", cmd})
					}
				}
			}
			if exists {
				if !hasPrevBinds {
					r.mu.Lock()
					r.ec2Binds[key] = slices.Clone(binds)
					r.ec2Containers[key] = name
					r.mu.Unlock()
				}
				return nil
			}
		} else {
			// Hot-attach / hot-detach: commit current rootfs -> remove old -> recreate from committed image with updated binds.
			var nonce [4]byte
			_, _ = rand.Read(nonce[:])
			tmpImg := sanitizeTempRebindTag(sessionID, inst.ID, hex.EncodeToString(nonce[:]))
			if _, err := r.docker.CommitContainer(ctx, name, tmpImg, map[string]string{
				"aws-arena.session": sessionID,
				"aws-arena.role":    "temp-rebind",
			}); err != nil {
				return fmt.Errorf("commit instance %s for rebind: %w", inst.ID, err)
			}
			// Re-check latest state before replacing the container.
			if r.store != nil {
				var latest ec2cp.Instance
				if ok, _ := r.store.Get(ctx, sessionID, "instance", inst.ID, &latest); ok {
					if latest.State == "terminated" {
						_ = r.docker.StopRemoveContainer(ctx, name)
						_ = r.docker.RemoveImage(context.Background(), tmpImg, true)
						r.mu.Lock()
						delete(r.ec2Containers, key)
						delete(r.ec2Binds, key)
						r.mu.Unlock()
						return nil
					}
					if latest.State == "stopped" {
						_ = r.docker.StopContainer(ctx, name)
						_ = r.docker.RemoveImage(context.Background(), tmpImg, true)
						return nil
					}
					inst = latest
					binds, dnsServers = r.computeInstanceBindsAndDNS(ctx, sessionID, inst)
				}
			}

			if err := r.docker.StopRemoveContainer(ctx, name); err != nil {
				return fmt.Errorf("remove instance %s container for rebind (recovery image %s): %w", inst.ID, tmpImg, err)
			}
			spec := r.instanceContainerSpec(sessionID, inst, tmpImg, binds, dnsServers)
			cid, err := r.docker.RunContainer(ctx, spec)
			if err != nil {
				return fmt.Errorf("recreate instance %s container for rebind (recovery image %s): %w", inst.ID, tmpImg, err)
			}
			defer func() {
				_ = r.docker.RemoveImage(context.Background(), tmpImg, true)
			}()
			if r.store != nil {
				var latest ec2cp.Instance
				if ok, _ := r.store.Get(ctx, sessionID, "instance", inst.ID, &latest); ok {
					if latest.State == "terminated" {
						_ = r.docker.StopRemoveContainer(ctx, cid)
						r.mu.Lock()
						delete(r.ec2Containers, key)
						delete(r.ec2Binds, key)
						r.mu.Unlock()
						return nil
					}
					if latest.State == "stopped" {
						_ = r.docker.StopContainer(ctx, cid)
						latest.ContainerID = cid
						_ = r.store.Put(ctx, sessionID, latest.AccountID, latest.Region, "instance", latest.ID, latest)
						r.mu.Lock()
						r.ec2Containers[key] = cid
						r.ec2Binds[key] = slices.Clone(binds)
						r.mu.Unlock()
						return nil
					}
					latest.ContainerID = cid
					_ = r.store.Put(ctx, sessionID, latest.AccountID, latest.Region, "instance", latest.ID, latest)
				}
			}
			r.mu.Lock()
			r.ec2Containers[key] = cid
			r.ec2Binds[key] = slices.Clone(binds)
			r.mu.Unlock()
			return nil
		}
	}

	image := r.resolveInstanceImage(ctx, sessionID, inst)
	spec := r.instanceContainerSpec(sessionID, inst, image, binds, dnsServers)

	cid, err := r.docker.RunContainer(ctx, spec)
	if err != nil {
		if strings.Contains(err.Error(), "already in use") {
			cid = name
		} else {
			return err
		}
	}

	// Inject User Data once on first launch and trigger execution if present.
	if inst.UserData != "" {
		if decoded, decErr := base64.StdEncoding.DecodeString(inst.UserData); decErr == nil {
			b64 := base64.StdEncoding.EncodeToString(decoded)
			cmd := fmt.Sprintf("if [ ! -f /var/lib/arena/.user-data-done ]; then echo %s | base64 -d > /var/lib/arena/user-data && chmod +x /var/lib/arena/user-data && bash /var/lib/arena/user-data >> /var/log/cloud-init-output.log 2>&1; touch /var/lib/arena/.user-data-done; fi", b64)
			_, _, _, _ = r.docker.Exec(ctx, cid, []string{"bash", "-c", cmd})
		}
	}

	if r.store != nil {
		var latest ec2cp.Instance
		if ok, _ := r.store.Get(ctx, sessionID, "instance", inst.ID, &latest); ok {
			if latest.State == "terminated" {
				_ = r.docker.StopRemoveContainer(ctx, cid)
				r.mu.Lock()
				delete(r.ec2Containers, key)
				delete(r.ec2Binds, key)
				r.mu.Unlock()
				return nil
			}
			if latest.State == "stopped" {
				_ = r.docker.StopContainer(ctx, cid)
				latest.ContainerID = cid
				_ = r.store.Put(ctx, sessionID, latest.AccountID, latest.Region, "instance", latest.ID, latest)
				r.mu.Lock()
				r.ec2Containers[key] = cid
				r.ec2Binds[key] = slices.Clone(binds)
				r.mu.Unlock()
				return nil
			}
			latest.ContainerID = cid
			_ = r.store.Put(ctx, sessionID, latest.AccountID, latest.Region, "instance", latest.ID, latest)
		}
	}
	r.mu.Lock()
	r.ec2Containers[key] = cid
	r.ec2Binds[key] = slices.Clone(binds)
	r.mu.Unlock()
	return nil
}
