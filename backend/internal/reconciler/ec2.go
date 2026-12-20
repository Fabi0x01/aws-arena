package reconciler

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

type instanceLimits struct {
	cpus float64
	mem  int64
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
	volName := fmt.Sprintf("aws-arena-vol-%s-%s", sessionID, vol.ID)
	return r.docker.EnsureVolume(ctx, volName, map[string]string{
		"aws-arena.session": sessionID,
		"aws-arena.role":    "ebs",
		"aws-arena.volume":  vol.ID,
	})
}

func (r *Reconciler) ReconcileInstance(ctx context.Context, sessionID string, inst ec2cp.Instance) error {
	name := fmt.Sprintf("aws-arena-ec2-%s-%s", sessionID, inst.ID)
	if inst.State == "terminated" || inst.State == "stopped" {
		_ = r.docker.StopRemoveContainer(ctx, name)
		return nil
	}

	image := r.cfg.EC2AL2023Image
	if strings.Contains(strings.ToLower(inst.ImageID), "ubuntu") {
		image = r.cfg.EC2UbuntuImage
	}

	lim := limitsForType(inst.InstanceType)
	netName := fmt.Sprintf("aws-arena-%s-%s", sessionID, inst.SubnetID)

	// Attach EBS Docker volumes currently in-use on this instance & configure subnet DNS.
	var binds []string
	var dnsServers []string
	if r.store != nil {
		var sub ec2cp.Subnet
		if ok, _ := r.store.Get(ctx, sessionID, "subnet", inst.SubnetID, &sub); ok && sub.RouterIP != "" {
			dnsServers = []string{sub.RouterIP}
		}
		vols, _ := ec2cp.ListTyped[ec2cp.Volume](ctx, r.store, sessionID, "volume")
		for _, v := range vols {
			if v.InstanceID == inst.ID && v.State == "in-use" {
				_ = r.ReconcileVolume(ctx, sessionID, v)
				volName := fmt.Sprintf("aws-arena-vol-%s-%s", sessionID, v.ID)
				binds = append(binds, fmt.Sprintf("%s:/mnt/arena-ebs/%s", volName, v.ID))
			}
		}
	}

	spec := dockerctl.ContainerSpec{
		Name:        name,
		Image:       image,
		Network:     netName,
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
			"aws-arena.session":  sessionID,
			"aws-arena.role":     "ec2",
			"aws-arena.instance": inst.ID,
		},
	}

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
			if latest.State == "stopped" || latest.State == "terminated" {
				_ = r.docker.StopRemoveContainer(ctx, cid)
				return nil
			}
			latest.ContainerID = cid
			_ = r.store.Put(ctx, sessionID, latest.AccountID, latest.Region, "instance", latest.ID, latest)
		}
	}
	r.mu.Lock()
	r.ec2Containers[sessionID+"|"+inst.ID] = cid
	r.mu.Unlock()
	return nil
}
