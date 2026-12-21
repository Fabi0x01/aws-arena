package elasticache

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

type DNSRecord struct {
	Name   string
	Type   string
	Values []string
}

var safeIDRe = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

func sanitizeID(s string) string { return safeIDRe.ReplaceAllString(s, "-") }

func defaultPort(engine string) int {
	if strings.EqualFold(engine, "memcached") {
		return 11211
	}
	return 6379
}

func engineImage(engine string) string {
	if strings.EqualFold(engine, "memcached") {
		if v := os.Getenv("ARENA_MEMCACHED_IMAGE"); v != "" {
			return v
		}
		return "memcached:1.6-alpine"
	}
	if v := os.Getenv("ARENA_VALKEY_IMAGE"); v != "" {
		return v
	}
	return "valkey/valkey:7.2-alpine"
}

func (s *Service) resolveSubnet(ctx context.Context, sid, acct, reg, sgName string) (ec2cp.Subnet, bool) {
	if s.ec2Store == nil {
		return ec2cp.Subnet{}, false
	}
	if sgName != "" {
		var sg CacheSubnetGroup
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "subnet_group", sgName, &sg); ok && len(sg.SubnetIds) > 0 {
			var sub ec2cp.Subnet
			if found, _ := s.ec2Store.Get(ctx, sid, "subnet", sg.SubnetIds[0], &sub); found {
				return sub, true
			}
		}
	}
	if raws, err := s.ec2Store.ListRawByAccount(ctx, sid, acct, "subnet"); err == nil {
		for _, raw := range raws {
			var sub ec2cp.Subnet
			if json.Unmarshal(raw, &sub) == nil && (sub.Region == "" || sub.Region == reg) {
				return sub, true
			}
		}
	}
	return ec2cp.Subnet{}, false
}

func (s *Service) startClusterContainer(ctx context.Context, sid, acct, reg string, cc *CacheCluster) error {
	sub, hasSub := s.resolveSubnet(ctx, sid, acct, reg, cc.CacheSubnetGroupName)
	if hasSub {
		cc.VpcId = sub.VpcID
		cc.SubnetId = sub.ID
		if cc.PrivateIP == "" {
			if ip, err := ec2cp.AllocateNextIP(sub.CidrBlock, s.ec2Store.UsedSubnetIPs(ctx, sid, sub.ID)); err == nil {
				cc.PrivateIP = ip
			}
		}
	}
	if s.docker == nil {
		return nil
	}
	var cmd []string
	if !strings.EqualFold(cc.Engine, "memcached") {
		var args []string
		if cc.AuthToken != "" {
			args = append(args, "--requirepass", cc.AuthToken)
		}
		if cc.ReplicaOfIP != "" {
			rPort := cc.ReplicaOfPort
			if rPort <= 0 {
				rPort = 6379
			}
			args = append(args, "--replicaof", cc.ReplicaOfIP, fmt.Sprintf("%d", rPort))
			if cc.AuthToken != "" {
				args = append(args, "--masterauth", cc.AuthToken)
			}
		}
		if len(args) > 0 {
			cmd = append([]string{"valkey-server"}, args...)
		}
	}
	img := engineImage(cc.Engine)
	if !s.docker.ImageExists(ctx, img) {
		pullCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
		err := s.docker.PullImage(pullCtx, img, "")
		cancel()
		if err != nil {
			return fmt.Errorf("pull ElastiCache image %s: %w", img, err)
		}
	}
	spec := dockerctl.ContainerSpec{
		Name:        fmt.Sprintf("aws-arena-ec-%s-%s", sid, sanitizeID(cc.CacheClusterId)),
		Image:       img,
		Cmd:         cmd,
		MemoryBytes: 256 << 20,
		CPUs:        0.5,
		Labels: map[string]string{
			"aws-arena.session": sid,
			"aws-arena.role":    "elasticache",
			"aws-arena.ec-id":   cc.CacheClusterId,
		},
	}
	if hasSub {
		spec.Network = fmt.Sprintf("aws-arena-%s-%s", sid, sub.ID)
		spec.IP = cc.PrivateIP
		if sub.RouterIP != "" {
			spec.DNS = []string{sub.RouterIP}
		}
	}
	cid, err := s.docker.RunContainer(ctx, spec)
	if err != nil {
		return err
	}
	cc.ContainerID = cid
	if s.rec != nil && hasSub && sub.RouterIP != "" && len(cc.SecurityGroupIds) > 0 {
		if err := s.rec.ApplyECSTaskSecurityGroups(ctx, sid, acct, cid, sub.RouterIP, cc.SecurityGroupIds, nil); err != nil {
			log.Printf("elasticache %s: apply SG warning: %v", cc.CacheClusterId, err)
		}
	}
	return nil
}

func (s *Service) ActiveSGMembers(ctx context.Context, sid, acctID string) map[string][]string {
	out := map[string][]string{}
	raws, err := s.store.ListAllBySession(ctx, sid, "cluster")
	if err != nil {
		return out
	}
	for _, raw := range raws {
		var cc CacheCluster
		if json.Unmarshal([]byte(raw), &cc) != nil || cc.PrivateIP == "" {
			continue
		}
		if acctID != "" && cc.AccountID != acctID {
			continue
		}
		for _, sg := range cc.SecurityGroupIds {
			out[sg] = append(out[sg], cc.PrivateIP)
		}
	}
	if mdbRaws, err := s.store.ListAllBySession(ctx, sid, kindMemoryDBCluster); err == nil {
		for _, raw := range mdbRaws {
			var cl MemoryDBCluster
			if json.Unmarshal([]byte(raw), &cl) != nil || cl.PrivateIP == "" {
				continue
			}
			if acctID != "" && cl.AccountID != acctID {
				continue
			}
			for _, sg := range cl.SecurityGroupIds {
				out[sg] = append(out[sg], cl.PrivateIP)
			}
		}
	}
	return out
}

func (s *Service) DNSRecordsForVPC(ctx context.Context, sid, acctID, vpcID string) []DNSRecord {
	var out []DNSRecord
	byID := map[string]CacheCluster{}
	if raws, err := s.store.ListAllBySession(ctx, sid, "cluster"); err == nil {
		for _, raw := range raws {
			var cc CacheCluster
			if json.Unmarshal([]byte(raw), &cc) != nil {
				continue
			}
			byID[cc.CacheClusterId] = cc
			if acctID != "" && cc.AccountID != acctID {
				continue
			}
			if vpcID != "" && cc.VpcId != vpcID {
				continue
			}
			if cc.EndpointAddress != "" && cc.PrivateIP != "" {
				out = append(out, DNSRecord{Name: cc.EndpointAddress, Type: "A", Values: []string{cc.PrivateIP}})
			}
		}
	}
	if raws, err := s.store.ListAllBySession(ctx, sid, "replication_group"); err == nil {
		for _, raw := range raws {
			var rg ReplicationGroup
			if json.Unmarshal([]byte(raw), &rg) != nil {
				continue
			}
			if acctID != "" && rg.AccountID != acctID {
				continue
			}
			if vpcID != "" && rg.VpcId != vpcID {
				continue
			}
			if len(rg.MemberClusters) == 0 {
				continue
			}
			if p, ok := byID[rg.MemberClusters[0]]; ok && p.PrivateIP != "" {
				out = append(out, DNSRecord{Name: rg.PrimaryEndpoint, Type: "A", Values: []string{p.PrivateIP}})
				roIP := p.PrivateIP
				if len(rg.MemberClusters) > 1 {
					if r, ok := byID[rg.MemberClusters[len(rg.MemberClusters)-1]]; ok && r.PrivateIP != "" {
						roIP = r.PrivateIP
					}
				}
				out = append(out, DNSRecord{Name: rg.ReaderEndpoint, Type: "A", Values: []string{roIP}})
			}
		}
	}
	if raws, err := s.store.ListAllBySession(ctx, sid, kindMemoryDBCluster); err == nil {
		for _, raw := range raws {
			var cl MemoryDBCluster
			if json.Unmarshal([]byte(raw), &cl) != nil {
				continue
			}
			if acctID != "" && cl.AccountID != acctID {
				continue
			}
			if vpcID != "" && cl.VpcId != vpcID {
				continue
			}
			if cl.ClusterEndpoint != "" && cl.PrivateIP != "" {
				out = append(out, DNSRecord{Name: cl.ClusterEndpoint, Type: "A", Values: []string{cl.PrivateIP}})
			}
		}
	}
	return out
}

func (s *Service) PauseSession(ctx context.Context, sid string) error {
	if s.docker == nil {
		return nil
	}
	raws, _ := s.store.ListAllBySession(ctx, sid, "cluster")
	for _, raw := range raws {
		var cc CacheCluster
		if json.Unmarshal([]byte(raw), &cc) == nil && cc.ContainerID != "" {
			_ = s.docker.StopContainer(ctx, cc.ContainerID)
		}
	}
	if mdbRaws, err := s.store.ListAllBySession(ctx, sid, kindMemoryDBCluster); err == nil {
		for _, raw := range mdbRaws {
			var cl MemoryDBCluster
			if json.Unmarshal([]byte(raw), &cl) == nil && cl.ContainerID != "" {
				_ = s.docker.StopContainer(ctx, cl.ContainerID)
			}
		}
	}
	return nil
}

func (s *Service) ResumeSession(ctx context.Context, sid string) error {
	if s.docker == nil {
		return nil
	}
	raws, _ := s.store.ListAllBySession(ctx, sid, "cluster")
	for _, raw := range raws {
		var cc CacheCluster
		if json.Unmarshal([]byte(raw), &cc) == nil && cc.ContainerID != "" {
			_ = s.docker.StartContainer(ctx, cc.ContainerID)
		}
	}
	if mdbRaws, err := s.store.ListAllBySession(ctx, sid, kindMemoryDBCluster); err == nil {
		for _, raw := range mdbRaws {
			var cl MemoryDBCluster
			if json.Unmarshal([]byte(raw), &cl) == nil && cl.ContainerID != "" {
				_ = s.docker.StartContainer(ctx, cl.ContainerID)
			}
		}
	}
	return nil
}

func (s *Service) StopSession(ctx context.Context, sid string) error {
	if s.docker == nil {
		return nil
	}
	raws, _ := s.store.ListAllBySession(ctx, sid, "cluster")
	for _, raw := range raws {
		var cc CacheCluster
		if json.Unmarshal([]byte(raw), &cc) == nil && cc.ContainerID != "" {
			_ = s.docker.StopRemoveContainer(ctx, cc.ContainerID)
		}
	}
	if mdbRaws, err := s.store.ListAllBySession(ctx, sid, kindMemoryDBCluster); err == nil {
		for _, raw := range mdbRaws {
			var cl MemoryDBCluster
			if json.Unmarshal([]byte(raw), &cl) == nil {
				for _, cid := range s.clusterContainerIDs(&cl) {
					_ = s.docker.StopRemoveContainer(ctx, cid)
				}
			}
		}
	}
	return nil
}

// UsedSubnetIPs reports PrivateIPs held by ElastiCache and MemoryDB clusters in subnetID.
func (s *Service) UsedSubnetIPs(ctx context.Context, sid, subnetID string) []string {
	var out []string
	if raws, err := s.store.ListAllBySession(ctx, sid, "cluster"); err == nil {
		for _, raw := range raws {
			var cc CacheCluster
			if json.Unmarshal([]byte(raw), &cc) == nil && cc.SubnetId == subnetID && cc.PrivateIP != "" {
				out = append(out, cc.PrivateIP)
			}
		}
	}
	if mdbRaws, err := s.store.ListAllBySession(ctx, sid, kindMemoryDBCluster); err == nil {
		for _, raw := range mdbRaws {
			var cl MemoryDBCluster
			if json.Unmarshal([]byte(raw), &cl) == nil && cl.SubnetId == subnetID && cl.PrivateIP != "" {
				out = append(out, cl.PrivateIP)
			}
		}
	}
	return out
}
