package rds

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

// DNSRecord mirrors reconciler.Route53Record to avoid circular imports.
type DNSRecord struct {
	Name   string
	Type   string
	Values []string
}

var safeIDRe = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

func sanitizeID(s string) string {
	return safeIDRe.ReplaceAllString(s, "-")
}

func defaultPort(engine string) int {
	e := strings.ToLower(engine)
	if strings.Contains(e, "mysql") || strings.Contains(e, "mariadb") {
		return 3306
	}
	return 5432
}

func defaultEngineVersion(engine string) string {
	switch strings.ToLower(engine) {
	case "mysql", "aurora-mysql":
		return "8.0.41"
	case "mariadb":
		return "11.4.5"
	default:
		return "16.8"
	}
}

func engineImage(engine, engineVersion string) string {
	v := strings.TrimSpace(engineVersion)
	switch strings.ToLower(engine) {
	case "mysql", "aurora-mysql":
		if env := os.Getenv("ARENA_RDS_MYSQL_IMAGE"); env != "" {
			return env
		}
		if strings.HasPrefix(v, "8.4") {
			return "mysql:8.4"
		}
		return "mysql:8.0"
	case "mariadb":
		if env := os.Getenv("ARENA_RDS_MARIADB_IMAGE"); env != "" {
			return env
		}
		return "mariadb:11"
	default:
		if env := os.Getenv("ARENA_RDS_POSTGRES_IMAGE"); env != "" {
			return env
		}
		if strings.HasPrefix(v, "17") {
			return "postgres:17-alpine"
		}
		if strings.HasPrefix(v, "15") {
			return "postgres:15-alpine"
		}
		return "postgres:16-alpine"
	}
}

type fakeClientMarker interface {
	IsFakeClient() bool
}

func isFakeDocker(d dockerctl.Client) bool {
	fc, ok := d.(fakeClientMarker)
	return ok && fc.IsFakeClient()
}

func allocateLocalPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

func (s *Service) resolveSubnet(ctx context.Context, sid, acct, reg, subnetGroupName string) (ec2cp.Subnet, bool) {
	if s.ec2Store == nil {
		return ec2cp.Subnet{}, false
	}
	if subnetGroupName != "" {
		var sg DBSubnetGroup
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "subnet_group", subnetGroupName, &sg); ok && len(sg.SubnetIds) > 0 {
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

func (s *Service) startInstanceContainer(ctx context.Context, sid, acct, reg string, inst *DBInstance) error {
	sub, hasSub := s.resolveSubnet(ctx, sid, acct, reg, inst.DBSubnetGroupName)
	if hasSub {
		inst.VpcId = sub.VpcID
		inst.SubnetId = sub.ID
		if inst.AvailabilityZone == "" {
			inst.AvailabilityZone = sub.AvailabilityZone
		}
		if inst.PrivateIP == "" {
			used := s.ec2Store.UsedSubnetIPs(ctx, sid, sub.ID)
			if ip, err := ec2cp.AllocateNextIP(sub.CidrBlock, used); err == nil {
				inst.PrivateIP = ip
			}
		}
	}
	if s.docker == nil {
		return nil
	}
	pass := inst.MasterUserPassword
	if pass == "" {
		pass = "arena-rds-pass"
	}
	user := inst.MasterUsername
	if user == "" {
		user = "postgres"
	}
	dbName := inst.DBName
	if dbName == "" {
		dbName = "appdb"
	}
	var env []string
	e := strings.ToLower(inst.Engine)
	switch {
	case strings.Contains(e, "mariadb"):
		env = []string{
			"MARIADB_ROOT_PASSWORD=" + pass,
			"MARIADB_USER=" + user,
			"MARIADB_PASSWORD=" + pass,
			"MARIADB_DATABASE=" + dbName,
		}
	case strings.Contains(e, "mysql"):
		env = []string{
			"MYSQL_ROOT_PASSWORD=" + pass,
			"MYSQL_USER=" + user,
			"MYSQL_PASSWORD=" + pass,
			"MYSQL_DATABASE=" + dbName,
		}
	default:
		env = []string{
			"POSTGRES_USER=" + user,
			"POSTGRES_PASSWORD=" + pass,
			"POSTGRES_DB=" + dbName,
		}
	}
	img := engineImage(inst.Engine, inst.EngineVersion)
	if !s.docker.ImageExists(ctx, img) {
		pullCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
		err := s.docker.PullImage(pullCtx, img, "")
		cancel()
		if err != nil {
			return fmt.Errorf("pull RDS image %s: %w", img, err)
		}
	}
	spec := dockerctl.ContainerSpec{
		Name:        fmt.Sprintf("aws-arena-rds-%s-%s", sid, sanitizeID(inst.DBInstanceIdentifier)),
		Image:       img,
		Env:         env,
		MemoryBytes: 512 << 20,
		CPUs:        1.0,
		Labels: map[string]string{
			"aws-arena.session": sid,
			"aws-arena.role":    "rds",
			"aws-arena.rds-id":  inst.DBInstanceIdentifier,
		},
	}
	if inst.PubliclyAccessible && !isFakeDocker(s.docker) {
		if hp, pErr := allocateLocalPort(); pErr == nil {
			cPort := defaultPort(inst.Engine)
			if inst.EndpointPort > 0 {
				cPort = inst.EndpointPort
			}
			spec.PortBindings = map[string]string{
				fmt.Sprintf("%d/tcp", cPort): fmt.Sprintf("127.0.0.1:%d", hp),
			}
			inst.LocalPort = hp
		} else {
			log.Printf("rds %s: allocate local port warning: %v", inst.DBInstanceIdentifier, pErr)
		}
	}
	attachedLater := false
	if hasSub {
		subNet := fmt.Sprintf("aws-arena-%s-%s", sid, sub.ID)
		if inst.PubliclyAccessible && inst.LocalPort > 0 && !isFakeDocker(s.docker) {
			// Docker silently ignores PortBindings when attached only to --internal networks;
			// start on the per-session non-internal egress network, then connect to the VPC subnet.
			egressNet := "aws-arena-egress-" + sid
			if _, nErr := s.docker.EnsureNetwork(ctx, egressNet, "", false, map[string]string{
				"aws-arena.session": sid,
				"aws-arena.role":    "vpc-egress",
			}); nErr == nil {
				spec.Network = egressNet
				attachedLater = true
			} else {
				log.Printf("rds %s: ensure egress network warning: %v", inst.DBInstanceIdentifier, nErr)
				spec.Network = subNet
				spec.IP = inst.PrivateIP
			}
		} else {
			spec.Network = subNet
			spec.IP = inst.PrivateIP
		}
		if sub.RouterIP != "" {
			spec.DNS = []string{sub.RouterIP}
		}
	}
	cid, err := s.docker.RunContainer(ctx, spec)
	if err != nil {
		return err
	}
	if attachedLater && hasSub {
		subNet := fmt.Sprintf("aws-arena-%s-%s", sid, sub.ID)
		if cErr := s.docker.ConnectNetwork(ctx, subNet, cid, inst.PrivateIP); cErr != nil {
			log.Printf("rds %s: connect subnet %s warning: %v", inst.DBInstanceIdentifier, subNet, cErr)
		}
	}
	inst.ContainerID = cid
	if s.rec != nil && hasSub && sub.RouterIP != "" && len(inst.VpcSecurityGroupIds) > 0 {
		if err := s.rec.ApplyECSTaskSecurityGroups(ctx, sid, acct, cid, sub.RouterIP, inst.VpcSecurityGroupIds, nil); err != nil {
			log.Printf("rds %s: apply SG warning: %v", inst.DBInstanceIdentifier, err)
		}
	}
	return nil
}

func (s *Service) captureSnapshotDump(ctx context.Context, inst *DBInstance, snapID string) (string, error) {
	if s.docker == nil || inst.ContainerID == "" || s.snapDir == "" {
		return "", nil
	}
	if err := os.MkdirAll(s.snapDir, 0o700); err != nil {
		return "", err
	}
	user := inst.MasterUsername
	if user == "" {
		user = "postgres"
	}
	dbName := inst.DBName
	if dbName == "" {
		dbName = "appdb"
	}
	var cmd []string
	e := strings.ToLower(inst.Engine)
	if strings.Contains(e, "mysql") || strings.Contains(e, "mariadb") {
		cmd = []string{"mysqldump", "-u", user, "-p" + inst.MasterUserPassword, dbName}
	} else {
		cmd = []string{"pg_dump", "-U", user, dbName}
	}
	out, _, code, err := s.docker.Exec(ctx, inst.ContainerID, cmd)
	if err != nil || code != 0 {
		return "", fmt.Errorf("dump failed (code=%d): %w", code, err)
	}
	dumpPath := filepath.Join(s.snapDir, sanitizeID(snapID)+".sql")
	if err := os.WriteFile(dumpPath, []byte(out), 0o600); err != nil {
		return "", err
	}
	return dumpPath, nil
}

func (s *Service) restoreSnapshotDump(ctx context.Context, inst *DBInstance, dumpPath string) {
	if s.docker == nil || inst.ContainerID == "" || dumpPath == "" {
		return
	}
	data, err := os.ReadFile(dumpPath)
	if err != nil || len(data) == 0 {
		return
	}
	user := inst.MasterUsername
	if user == "" {
		user = "postgres"
	}
	dbName := inst.DBName
	if dbName == "" {
		dbName = "appdb"
	}
	e := strings.ToLower(inst.Engine)
	b64 := base64.StdEncoding.EncodeToString(data)
	if strings.Contains(e, "mysql") || strings.Contains(e, "mariadb") {
		_, _, _, _ = s.docker.Exec(ctx, inst.ContainerID, []string{
			"sh", "-c",
			fmt.Sprintf("printf '%%s' %q | base64 -d | mysql -u %q -p%q %q", b64, user, inst.MasterUserPassword, dbName),
		})
	} else {
		_, _, _, _ = s.docker.Exec(ctx, inst.ContainerID, []string{
			"sh", "-c",
			fmt.Sprintf("printf '%%s' %q | base64 -d | psql -U %q -d %q", b64, user, dbName),
		})
	}
}

// ActiveSGMembers returns sgID -> []privateIP for all running RDS instances in sid/acctID.
func (s *Service) ActiveSGMembers(ctx context.Context, sid, acctID string) map[string][]string {
	out := map[string][]string{}
	raws, err := s.store.ListAllBySession(ctx, sid, "instance")
	if err != nil {
		return out
	}
	for _, raw := range raws {
		var inst DBInstance
		if json.Unmarshal([]byte(raw), &inst) != nil {
			continue
		}
		if acctID != "" && inst.AccountID != acctID {
			continue
		}
		if inst.PrivateIP == "" || inst.DBInstanceStatus == "stopped" {
			continue
		}
		for _, sg := range inst.VpcSecurityGroupIds {
			out[sg] = append(out[sg], inst.PrivateIP)
		}
	}
	if docRaws, err := s.store.ListAllBySession(ctx, sid, kindDocDBCluster); err == nil {
		for _, raw := range docRaws {
			var cl DocDBCluster
			if json.Unmarshal([]byte(raw), &cl) != nil {
				continue
			}
			if acctID != "" && cl.AccountID != acctID {
				continue
			}
			if cl.PrivateIP == "" || cl.Status == "stopped" || cl.Status == "deleting" {
				continue
			}
			for _, sg := range cl.VpcSecurityGroupIds {
				out[sg] = append(out[sg], cl.PrivateIP)
			}
		}
	}
	return out
}

// DNSRecordsForVPC returns private DNS A records for RDS instances, Aurora clusters, and RDS Proxies in vpcID.
func (s *Service) DNSRecordsForVPC(ctx context.Context, sid, acctID, vpcID string) []DNSRecord {
	var out []DNSRecord
	instByID := map[string]DBInstance{}
	if raws, err := s.store.ListAllBySession(ctx, sid, "instance"); err == nil {
		for _, raw := range raws {
			var inst DBInstance
			if json.Unmarshal([]byte(raw), &inst) != nil {
				continue
			}
			instByID[inst.DBInstanceIdentifier] = inst
			if acctID != "" && inst.AccountID != acctID {
				continue
			}
			if vpcID != "" && inst.VpcId != vpcID {
				continue
			}
			if inst.EndpointAddress != "" && inst.PrivateIP != "" {
				out = append(out, DNSRecord{
					Name:   inst.EndpointAddress,
					Type:   "A",
					Values: []string{inst.PrivateIP},
				})
			}
		}
	}
	if raws, err := s.store.ListAllBySession(ctx, sid, "cluster"); err == nil {
		for _, raw := range raws {
			var cl DBCluster
			if json.Unmarshal([]byte(raw), &cl) != nil {
				continue
			}
			if acctID != "" && cl.AccountID != acctID {
				continue
			}
			if vpcID != "" && cl.VpcId != vpcID {
				continue
			}
			if len(cl.Members) == 0 {
				continue
			}
			if w, ok := instByID[cl.Members[0]]; ok && w.PrivateIP != "" {
				out = append(out, DNSRecord{Name: cl.Endpoint, Type: "A", Values: []string{w.PrivateIP}})
				roIP := w.PrivateIP
				if len(cl.Members) > 1 {
					if r, ok := instByID[cl.Members[len(cl.Members)-1]]; ok && r.PrivateIP != "" {
						roIP = r.PrivateIP
					}
				}
				out = append(out, DNSRecord{Name: cl.ReaderEndpoint, Type: "A", Values: []string{roIP}})
			}
		}
	}
	if raws, err := s.store.ListAllBySession(ctx, sid, "proxy"); err == nil {
		for _, raw := range raws {
			var pr DBProxy
			if json.Unmarshal([]byte(raw), &pr) != nil {
				continue
			}
			if acctID != "" && pr.AccountID != acctID {
				continue
			}
			if vpcID != "" && pr.VpcId != vpcID {
				continue
			}
			if t, ok := instByID[pr.TargetDBInstanceID]; ok && t.PrivateIP != "" {
				out = append(out, DNSRecord{Name: pr.Endpoint, Type: "A", Values: []string{t.PrivateIP}})
			}
		}
	}
	if raws, err := s.store.ListAllBySession(ctx, sid, kindDocDBCluster); err == nil {
		for _, raw := range raws {
			var cl DocDBCluster
			if json.Unmarshal([]byte(raw), &cl) != nil {
				continue
			}
			if acctID != "" && cl.AccountID != acctID {
				continue
			}
			if vpcID != "" && cl.VpcId != vpcID {
				continue
			}
			if cl.Endpoint != "" && cl.PrivateIP != "" {
				out = append(out, DNSRecord{Name: cl.Endpoint, Type: "A", Values: []string{cl.PrivateIP}})
				if cl.ReaderEndpoint != "" {
					out = append(out, DNSRecord{Name: cl.ReaderEndpoint, Type: "A", Values: []string{cl.PrivateIP}})
				}
			}
		}
	}
	return out
}

// ValidateIAMAuthToken validates an RDS IAM DB auth presigned token generated by `aws rds generate-db-auth-token`.
func ValidateIAMAuthToken(token, expectedHost, expectedUser string, now time.Time) bool {
	if !strings.HasPrefix(token, "http://") && !strings.HasPrefix(token, "https://") {
		token = "https://" + token
	}
	u, err := url.Parse(token)
	if err != nil {
		return false
	}
	if expectedHost != "" && !strings.EqualFold(u.Hostname(), expectedHost) && !strings.EqualFold(u.Host, expectedHost) {
		return false
	}
	q := u.Query()
	if q.Get("Action") != "connect" || q.Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" {
		return false
	}
	if expectedUser != "" && q.Get("DBUser") != expectedUser {
		return false
	}
	if q.Get("X-Amz-Signature") == "" || q.Get("X-Amz-Credential") == "" {
		return false
	}
	dateStr := q.Get("X-Amz-Date")
	expiresStr := q.Get("X-Amz-Expires")
	ts, err := time.Parse("20060102T150405Z", dateStr)
	if err != nil {
		return false
	}
	expSec, err := strconv.Atoi(expiresStr)
	if err != nil || expSec <= 0 || expSec > 900 {
		expSec = 900
	}
	return !now.After(ts.Add(time.Duration(expSec) * time.Second))
}

func (s *Service) PauseSession(ctx context.Context, sid string) error {
	if s.docker == nil {
		return nil
	}
	raws, _ := s.store.ListAllBySession(ctx, sid, "instance")
	for _, raw := range raws {
		var inst DBInstance
		if json.Unmarshal([]byte(raw), &inst) == nil && inst.ContainerID != "" {
			_ = s.docker.StopContainer(ctx, inst.ContainerID)
		}
	}
	if docRaws, err := s.store.ListAllBySession(ctx, sid, kindDocDBCluster); err == nil {
		for _, raw := range docRaws {
			var cl DocDBCluster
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
	raws, _ := s.store.ListAllBySession(ctx, sid, "instance")
	for _, raw := range raws {
		var inst DBInstance
		if json.Unmarshal([]byte(raw), &inst) == nil && inst.ContainerID != "" && inst.DBInstanceStatus == "available" {
			_ = s.docker.StartContainer(ctx, inst.ContainerID)
		}
	}
	if docRaws, err := s.store.ListAllBySession(ctx, sid, kindDocDBCluster); err == nil {
		for _, raw := range docRaws {
			var cl DocDBCluster
			if json.Unmarshal([]byte(raw), &cl) == nil && cl.ContainerID != "" && cl.Status == "available" {
				_ = s.docker.StartContainer(ctx, cl.ContainerID)
			}
		}
	}
	return nil
}

func (s *Service) StopSession(ctx context.Context, sid string) error {
	s.closeDataAPIResourcesForSession(sid)
	if s.docker == nil {
		return nil
	}
	raws, _ := s.store.ListAllBySession(ctx, sid, "instance")
	for _, raw := range raws {
		var inst DBInstance
		if json.Unmarshal([]byte(raw), &inst) == nil && inst.ContainerID != "" {
			_ = s.docker.StopRemoveContainer(ctx, inst.ContainerID)
		}
	}
	if docRaws, err := s.store.ListAllBySession(ctx, sid, kindDocDBCluster); err == nil {
		for _, raw := range docRaws {
			var cl DocDBCluster
			if json.Unmarshal([]byte(raw), &cl) == nil && cl.ContainerID != "" {
				_ = s.docker.StopRemoveContainer(ctx, cl.ContainerID)
			}
		}
	}
	return nil
}

// UsedSubnetIPs reports PrivateIPs held by non-deleting RDS instances and DocumentDB clusters in subnetID.
func (s *Service) UsedSubnetIPs(ctx context.Context, sid, subnetID string) []string {
	var out []string
	if raws, err := s.store.ListAllBySession(ctx, sid, "instance"); err == nil {
		for _, raw := range raws {
			var inst DBInstance
			if json.Unmarshal([]byte(raw), &inst) == nil && inst.SubnetId == subnetID && inst.PrivateIP != "" && inst.DBInstanceStatus != "deleting" {
				out = append(out, inst.PrivateIP)
			}
		}
	}
	if docRaws, err := s.store.ListAllBySession(ctx, sid, kindDocDBCluster); err == nil {
		for _, raw := range docRaws {
			var cl DocDBCluster
			if json.Unmarshal([]byte(raw), &cl) == nil && cl.SubnetId == subnetID && cl.PrivateIP != "" && cl.Status != "deleting" {
				out = append(out, cl.PrivateIP)
			}
		}
	}
	return out
}
