package redshift

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
)

type DNSRecord struct {
	Name   string
	Type   string
	Values []string
}

var (
	safeIDRe = regexp.MustCompile(`[^a-zA-Z0-9_-]`)
	copyRe   = regexp.MustCompile(`(?is)^\s*COPY\s+([a-zA-Z0-9_."]+)\s+FROM\s+'s3://([^/]+)/([^']+)'`)
	unloadRe = regexp.MustCompile(`(?is)^\s*UNLOAD\s*\(\s*'(.+?)'\s*\)\s+TO\s+'s3://([^/]+)/([^']+)'`)
)

func sanitizeID(s string) string { return safeIDRe.ReplaceAllString(s, "-") }

func rsImage() string {
	if v := os.Getenv("ARENA_REDSHIFT_IMAGE"); v != "" {
		return v
	}
	return "postgres:16-alpine"
}

func (s *Service) resolveSubnet(ctx context.Context, sid, acct, reg, sgName string) (ec2cp.Subnet, bool) {
	if s.ec2Store == nil {
		return ec2cp.Subnet{}, false
	}
	if sgName != "" {
		var sg SubnetGroup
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

func (s *Service) startClusterContainer(ctx context.Context, sid, acct, reg string, cl *Cluster) error {
	sub, hasSub := s.resolveSubnet(ctx, sid, acct, reg, cl.ClusterSubnetGroup)
	if hasSub {
		cl.VpcId = sub.VpcID
		cl.SubnetId = sub.ID
		if cl.PrivateIP == "" {
			if ip, err := ec2cp.AllocateNextIP(sub.CidrBlock, s.ec2Store.UsedSubnetIPs(ctx, sid, sub.ID)); err == nil {
				cl.PrivateIP = ip
			}
		}
	}
	if s.docker == nil {
		return nil
	}
	pass := cl.MasterUserPassword
	if pass == "" {
		pass = "arena-rs-pass"
	}
	img := rsImage()
	if !s.docker.ImageExists(ctx, img) {
		pullCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
		err := s.docker.PullImage(pullCtx, img, "")
		cancel()
		if err != nil {
			return fmt.Errorf("pull Redshift image %s: %w", img, err)
		}
	}
	spec := dockerctl.ContainerSpec{
		Name:        fmt.Sprintf("aws-arena-rs-%s-%s", sid, sanitizeID(cl.ClusterIdentifier)),
		Image:       img,
		Cmd:         []string{"-p", "5439"},
		Env:         []string{"POSTGRES_USER=" + cl.MasterUsername, "POSTGRES_PASSWORD=" + pass, "POSTGRES_DB=" + cl.DBName},
		MemoryBytes: 512 << 20,
		CPUs:        1.0,
		Labels: map[string]string{
			"aws-arena.session": sid,
			"aws-arena.role":    "redshift",
			"aws-arena.rs-id":   cl.ClusterIdentifier,
		},
	}
	if hasSub {
		spec.Network = fmt.Sprintf("aws-arena-%s-%s", sid, sub.ID)
		spec.IP = cl.PrivateIP
		if sub.RouterIP != "" {
			spec.DNS = []string{sub.RouterIP}
		}
	}
	cid, err := s.docker.RunContainer(ctx, spec)
	if err != nil {
		return err
	}
	cl.ContainerID = cid
	if hasSub && s.rec != nil && len(cl.VpcSecurityGroupIds) > 0 {
		if sgErr := s.rec.ApplyECSTaskSecurityGroups(ctx, sid, acct, cid, sub.RouterIP, cl.VpcSecurityGroupIds, nil); sgErr != nil {
			_ = s.docker.StopRemoveContainer(context.Background(), cid)
			cl.ContainerID = ""
			return fmt.Errorf("apply redshift security groups: %w", sgErr)
		}
	}
	return nil
}

func (s *Service) getEmbeddedDB(key string) (*sql.DB, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if dbh, ok := s.embedDBs[key]; ok {
		return dbh, nil
	}
	dbh, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	dbh.SetMaxOpenConns(1)
	s.embedDBs[key] = dbh
	return dbh, nil
}

func (s *Service) s3Get(ctx context.Context, sid, reg, bucket, key string) ([]byte, error) {
	if s.s3Fetcher != nil {
		return s.s3Fetcher(ctx, sid, reg, bucket, key)
	}
	if s.gw == nil || s.callerProvider == nil {
		return nil, fmt.Errorf("gateway not configured for S3 COPY")
	}
	caller := s.callerProvider(sid)
	if caller == nil {
		return nil, fmt.Errorf("no caller credentials")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/"+bucket+"/"+key, nil)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
	}
	gateway.SignRequestV4(req, nil, caller.AccessKeyID, caller.SecretAccessKey, reg, "s3", time.Now().UTC())
	rr := httptest.NewRecorder()
	s.gw.ServeHTTP(rr, req)
	if rr.Code >= 400 {
		return nil, fmt.Errorf("S3 GET s3://%s/%s failed: HTTP %d", bucket, key, rr.Code)
	}
	return rr.Body.Bytes(), nil
}

func (s *Service) s3Put(ctx context.Context, sid, reg, bucket, key string, data []byte) error {
	if s.s3Putter != nil {
		return s.s3Putter(ctx, sid, reg, bucket, key, data)
	}
	if s.gw == nil || s.callerProvider == nil {
		return fmt.Errorf("gateway not configured for S3 UNLOAD")
	}
	caller := s.callerProvider(sid)
	if caller == nil {
		return fmt.Errorf("no caller credentials")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, "/"+bucket+"/"+key, bytes.NewReader(data))
	if err != nil {
		return err
	}
	if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
	}
	gateway.SignRequestV4(req, data, caller.AccessKeyID, caller.SecretAccessKey, reg, "s3", time.Now().UTC())
	rr := httptest.NewRecorder()
	s.gw.ServeHTTP(rr, req)
	if rr.Code >= 400 {
		return fmt.Errorf("S3 PUT s3://%s/%s failed: HTTP %d", bucket, key, rr.Code)
	}
	return nil
}

func isFakeDocker(d dockerctl.Client) bool {
	if d == nil {
		return true
	}
	type marker interface{ IsFakeClient() bool }
	fc, ok := d.(marker)
	return ok && fc.IsFakeClient()
}

func (s *Service) execSQL(ctx context.Context, sid, reg, dbName string, cl *Cluster, query string) (cols []string, rows [][]string, err error) {
	if m := copyRe.FindStringSubmatch(query); m != nil {
		tbl, bkt, key := m[1], m[2], m[3]
		data, err := s.s3Get(ctx, sid, reg, bkt, key)
		if err != nil {
			return nil, nil, err
		}
		records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
		if err != nil {
			return nil, nil, fmt.Errorf("parse CSV: %w", err)
		}
		for _, rec := range records {
			quoted := make([]string, len(rec))
			for i, v := range rec {
				quoted[i] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
			}
			ins := fmt.Sprintf("INSERT INTO %s VALUES (%s)", tbl, strings.Join(quoted, ","))
			if _, _, err := s.execRawSQL(ctx, sid, dbName, cl, ins); err != nil {
				return nil, nil, err
			}
		}
		return []string{"rows_loaded"}, [][]string{{fmt.Sprintf("%d", len(records))}}, nil
	}

	if m := unloadRe.FindStringSubmatch(query); m != nil {
		innerSQL, bkt, prefix := m[1], m[2], m[3]
		c, r, err := s.execRawSQL(ctx, sid, dbName, cl, innerSQL)
		if err != nil {
			return nil, nil, err
		}
		var buf bytes.Buffer
		w := csv.NewWriter(&buf)
		w.Comma = '|'
		for _, row := range r {
			_ = w.Write(row)
		}
		w.Flush()
		targetKey := prefix
		if strings.HasSuffix(targetKey, "/") {
			targetKey += "0000_part_00"
		}
		if err := s.s3Put(ctx, sid, reg, bkt, targetKey, buf.Bytes()); err != nil {
			return nil, nil, err
		}
		return c, r, nil
	}

	return s.execRawSQL(ctx, sid, dbName, cl, query)
}

func (s *Service) execRawSQL(ctx context.Context, sid, dbName string, cl *Cluster, query string) ([]string, [][]string, error) {
	if s.docker != nil && !isFakeDocker(s.docker) && cl.ContainerID != "" {
		targetDB := strings.TrimSpace(dbName)
		if targetDB == "" {
			targetDB = cl.DBName
		}
		stdout, stderr, code, err := s.docker.Exec(ctx, cl.ContainerID, []string{"psql", "-p", "5439", "-U", cl.MasterUsername, "-d", targetDB, "-A", "-F", "\t", "--pset", "footer=off", "-c", query})
		if err != nil || code != 0 {
			return nil, nil, fmt.Errorf("psql error (code=%d): %s %v", code, stderr, err)
		}
		var cols []string
		var out [][]string
		lines := strings.Split(strings.TrimSpace(stdout), "\n")
		upper := strings.ToUpper(strings.TrimSpace(query))
		isSelect := strings.HasPrefix(upper, "SELECT") || strings.HasPrefix(upper, "WITH") || strings.HasPrefix(upper, "SHOW") || strings.HasPrefix(upper, "EXPLAIN")
		if isSelect && len(lines) > 0 && lines[0] != "" {
			cols = strings.Split(lines[0], "\t")
			lines = lines[1:]
		}
		for _, line := range lines {
			if line == "" {
				continue
			}
			out = append(out, strings.Split(line, "\t"))
		}
		return cols, out, nil
	}
	dbh, err := s.getEmbeddedDB(sid + "|" + cl.ClusterIdentifier)
	if err != nil {
		return nil, nil, err
	}
	upper := strings.ToUpper(strings.TrimSpace(query))
	if strings.HasPrefix(upper, "SELECT") || strings.HasPrefix(upper, "PRAGMA") || strings.HasPrefix(upper, "WITH") {
		rows, err := dbh.QueryContext(ctx, query)
		if err != nil {
			return nil, nil, err
		}
		defer rows.Close()
		cols, _ := rows.Columns()
		var out [][]string
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				return nil, nil, err
			}
			rec := make([]string, len(cols))
			for i, v := range vals {
				if v != nil {
					if b, ok := v.([]byte); ok {
						rec[i] = string(b)
					} else {
						rec[i] = fmt.Sprint(v)
					}
				}
			}
			out = append(out, rec)
		}
		return cols, out, rows.Err()
	}
	_, err = dbh.ExecContext(ctx, query)
	return nil, nil, err
}

func (s *Service) ActiveSGMembers(ctx context.Context, sid, acctID string) map[string][]string {
	out := map[string][]string{}
	raws, _ := s.store.ListAllBySession(ctx, sid, "cluster")
	for _, raw := range raws {
		var cl Cluster
		if json.Unmarshal([]byte(raw), &cl) != nil || cl.PrivateIP == "" || cl.ClusterStatus == "paused" {
			continue
		}
		if acctID != "" && cl.AccountID != acctID {
			continue
		}
		for _, sg := range cl.VpcSecurityGroupIds {
			out[sg] = append(out[sg], cl.PrivateIP)
		}
	}
	return out
}

func (s *Service) DNSRecordsForVPC(ctx context.Context, sid, acctID, vpcID string) []DNSRecord {
	var out []DNSRecord
	raws, _ := s.store.ListAllBySession(ctx, sid, "cluster")
	for _, raw := range raws {
		var cl Cluster
		if json.Unmarshal([]byte(raw), &cl) != nil || cl.EndpointAddress == "" || cl.PrivateIP == "" {
			continue
		}
		if acctID != "" && cl.AccountID != acctID {
			continue
		}
		if vpcID != "" && cl.VpcId != vpcID {
			continue
		}
		out = append(out, DNSRecord{Name: cl.EndpointAddress, Type: "A", Values: []string{cl.PrivateIP}})
	}
	return out
}

func (s *Service) PauseSession(ctx context.Context, sid string) error {
	if s.docker == nil {
		return nil
	}
	raws, _ := s.store.ListAllBySession(ctx, sid, "cluster")
	for _, raw := range raws {
		var cl Cluster
		if json.Unmarshal([]byte(raw), &cl) == nil && cl.ContainerID != "" {
			_ = s.docker.StopContainer(ctx, cl.ContainerID)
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
		var cl Cluster
		if json.Unmarshal([]byte(raw), &cl) == nil && cl.ContainerID != "" && cl.ClusterStatus == "available" {
			_ = s.docker.StartContainer(ctx, cl.ContainerID)
		}
	}
	return nil
}

func (s *Service) StopSession(ctx context.Context, sid string) error {
	s.mu.Lock()
	prefix := sid + "|"
	for k, dbh := range s.embedDBs {
		if strings.HasPrefix(k, prefix) {
			_ = dbh.Close()
			delete(s.embedDBs, k)
		}
	}
	s.mu.Unlock()
	if s.docker == nil {
		return nil
	}
	raws, _ := s.store.ListAllBySession(ctx, sid, "cluster")
	for _, raw := range raws {
		var cl Cluster
		if json.Unmarshal([]byte(raw), &cl) == nil && cl.ContainerID != "" {
			_ = s.docker.StopRemoveContainer(ctx, cl.ContainerID)
		}
	}
	return nil
}

// UsedSubnetIPs reports PrivateIPs held by Redshift clusters in subnetID.
func (s *Service) UsedSubnetIPs(ctx context.Context, sid, subnetID string) []string {
	raws, err := s.store.ListAllBySession(ctx, sid, "cluster")
	if err != nil {
		return nil
	}
	var out []string
	for _, raw := range raws {
		var cl Cluster
		if json.Unmarshal([]byte(raw), &cl) == nil && cl.SubnetId == subnetID && cl.PrivateIP != "" {
			out = append(out, cl.PrivateIP)
		}
	}
	return out
}
