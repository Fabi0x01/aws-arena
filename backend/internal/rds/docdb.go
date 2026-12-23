package rds

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindDocDBCluster     = "docdb_cluster"
	kindDocDBInstance    = "docdb_instance"
	kindDocDBSubnetGroup = "docdb_subnet_group"
	kindDocDBSnapshot    = "docdb_snapshot"
	kindDocDBTags        = "docdb_tags"
)

type DocDBCluster struct {
	DBClusterIdentifier string   `json:"db_cluster_identifier"`
	DBClusterArn        string   `json:"db_cluster_arn"`
	Engine              string   `json:"engine"`
	EngineVersion       string   `json:"engine_version"`
	Status              string   `json:"status"`
	Endpoint            string   `json:"endpoint"`
	ReaderEndpoint      string   `json:"reader_endpoint"`
	Port                int      `json:"port"`
	MasterUsername      string   `json:"master_username"`
	MasterUserPassword  string   `json:"master_password,omitempty"`
	DBSubnetGroupName   string   `json:"db_subnet_group_name,omitempty"`
	VpcId               string   `json:"vpc_id,omitempty"`
	SubnetId            string   `json:"subnet_id,omitempty"`
	VpcSecurityGroupIds []string `json:"vpc_security_group_ids,omitempty"`
	StorageEncrypted    bool     `json:"storage_encrypted"`
	TLSEnabled          bool     `json:"tls_enabled,omitempty"`
	Members             []string `json:"members,omitempty"`
	ContainerID         string   `json:"container_id,omitempty"`
	PrivateIP           string   `json:"private_ip,omitempty"`
	CreatedAt           string   `json:"created_at"`
	AccountID           string   `json:"account_id"`
	Region              string   `json:"region"`
}

type DocDBInstance struct {
	DBInstanceIdentifier string `json:"db_instance_identifier"`
	DBInstanceArn        string `json:"db_instance_arn"`
	DBClusterIdentifier  string `json:"db_cluster_identifier"`
	Engine               string `json:"engine"`
	DBInstanceClass      string `json:"db_instance_class"`
	DBInstanceStatus     string `json:"db_instance_status"`
	EndpointAddress      string `json:"endpoint_address"`
	Port                 int    `json:"port"`
	CreatedAt            string `json:"created_at"`
}

type DocDBSnapshot struct {
	DBClusterSnapshotIdentifier string `json:"db_cluster_snapshot_identifier"`
	DBClusterSnapshotArn        string `json:"db_cluster_snapshot_arn"`
	DBClusterIdentifier         string `json:"db_cluster_identifier"`
	Engine                      string `json:"engine"`
	Status                      string `json:"status"`
	SnapshotPath                string `json:"snapshot_path,omitempty"`
	SnapshotCreateTime          string `json:"snapshot_create_time"`
}

func docdbImage() string {
	if env := strings.TrimSpace(os.Getenv("ARENA_DOCDB_IMAGE")); env != "" {
		return env
	}
	return "mongo:7"
}

func (s *Service) startDocDBClusterContainer(ctx context.Context, sid, acct, reg string, cl *DocDBCluster) error {
	sub, hasSub := ec2cp.Subnet{}, false
	if s.ec2Store != nil && cl.DBSubnetGroupName != "" {
		var sg DBSubnetGroup
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBSubnetGroup, cl.DBSubnetGroupName, &sg); ok && len(sg.SubnetIds) > 0 {
			hasSub, _ = s.ec2Store.Get(ctx, sid, "subnet", sg.SubnetIds[0], &sub)
		}
	}
	if !hasSub {
		sub, hasSub = s.resolveSubnet(ctx, sid, acct, reg, cl.DBSubnetGroupName)
	}
	if hasSub {
		cl.VpcId = sub.VpcID
		cl.SubnetId = sub.ID
		if cl.PrivateIP == "" {
			used := s.ec2Store.UsedSubnetIPs(ctx, sid, sub.ID)
			if ip, err := ec2cp.AllocateNextIP(sub.CidrBlock, used); err == nil {
				cl.PrivateIP = ip
			}
		}
	}
	if s.docker == nil {
		return nil
	}
	img := docdbImage()
	if !isFakeDocker(s.docker) && !s.docker.ImageExists(ctx, img) {
		pullCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
		err := s.docker.PullImage(pullCtx, img, "")
		cancel()
		if err != nil {
			return fmt.Errorf("pull DocumentDB image %s: %w", img, err)
		}
	}
	user := cl.MasterUsername
	if user == "" {
		user = "docdbadmin"
	}
	pass := cl.MasterUserPassword
	if pass == "" {
		pass = "arena-docdb-pass"
	}
	spec := dockerctl.ContainerSpec{
		Name:  fmt.Sprintf("aws-arena-docdb-%s-%s", sid, sanitizeID(cl.DBClusterIdentifier)),
		Image: img,
		Cmd:   []string{"mongod", "--replSet", "rs0", "--bind_ip_all"},
		Env: []string{
			"MONGO_INITDB_ROOT_USERNAME=" + user,
			"MONGO_INITDB_ROOT_PASSWORD=" + pass,
		},
		MemoryBytes: 512 << 20,
		CPUs:        1.0,
		Labels: map[string]string{
			"aws-arena.session":  sid,
			"aws-arena.role":     "docdb",
			"aws-arena.docdb-id": cl.DBClusterIdentifier,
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
	if !isFakeDocker(s.docker) {
		go func(containerID, u, p string) {
			initCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			for i := 0; i < 15; i++ {
				_, _, code, err := s.docker.Exec(initCtx, containerID, []string{
					"mongosh", "--quiet", "-u", u, "-p", p, "--authenticationDatabase", "admin",
					"--eval", "try{rs.status()}catch(e){rs.initiate()}",
				})
				if err == nil && code == 0 {
					return
				}
				time.Sleep(1 * time.Second)
			}
		}(cid, user, pass)
	}
	if s.rec != nil && hasSub && sub.RouterIP != "" && len(cl.VpcSecurityGroupIds) > 0 {
		if err := s.rec.ApplyECSTaskSecurityGroups(ctx, sid, acct, cid, sub.RouterIP, cl.VpcSecurityGroupIds, nil); err != nil {
			log.Printf("docdb %s: apply SG warning: %v", cl.DBClusterIdentifier, err)
		}
	}
	return nil
}

// isDocDBRequest detects real AWS CLI/SDK DocumentDB calls (which sign SigV4 as "rds")
// by checking Engine=docdb or whether the referenced resource lives under kindDocDB*.
func (s *Service) isDocDBRequest(ctx context.Context, sid, acct, reg, op string, vals map[string][]string) bool {
	get := func(k string) string {
		if vs := vals[k]; len(vs) > 0 {
			return strings.TrimSpace(vs[0])
		}
		return ""
	}
	if strings.EqualFold(get("Engine"), "docdb") {
		return true
	}
	var tmp map[string]any
	if cid := get("DBClusterIdentifier"); cid != "" {
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBCluster, cid, &tmp); ok {
			return true
		}
	}
	if iid := get("DBInstanceIdentifier"); iid != "" {
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBInstance, iid, &tmp); ok {
			return true
		}
	}
	if sg := get("DBSubnetGroupName"); sg != "" {
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBSubnetGroup, sg, &tmp); ok {
			return true
		}
	}
	if sn := get("DBClusterSnapshotIdentifier"); sn != "" {
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBSnapshot, sn, &tmp); ok {
			return true
		}
	}
	if op == "FailoverDBCluster" && get("DBClusterIdentifier") != "" {
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBCluster, get("DBClusterIdentifier"), &tmp); ok {
			return true
		}
	}
	return false
}

func (s *Service) handleDocDB(w http.ResponseWriter, r *http.Request, parsed *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid, acct, reg := caller.SessionID, caller.AccountID, parsed.Region
	if reg == "" {
		reg = "us-east-1"
	}
	vals := parseForm(r, parsed.RawBody)

	switch parsed.Operation {
	case "CreateDBCluster":
		id := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		if id == "" {
			writeErr(w, http.StatusBadRequest, "InvalidParameterValue", "DBClusterIdentifier is required")
			return true
		}
		var existing DocDBCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBCluster, id, &existing); ok {
			writeErr(w, http.StatusBadRequest, "DBClusterAlreadyExists", "DocumentDB cluster already exists: "+id)
			return true
		}
		ev := vals.Get("EngineVersion")
		if ev == "" {
			ev = "5.0.0"
		}
		user := vals.Get("MasterUsername")
		if user == "" {
			user = "docdbadmin"
		}
		cl := &DocDBCluster{
			DBClusterIdentifier: id,
			DBClusterArn:        fmt.Sprintf("arn:aws:rds:%s:%s:cluster:%s", reg, acct, id),
			Engine:              "docdb",
			EngineVersion:       ev,
			Status:              "available",
			Endpoint:            fmt.Sprintf("%s.cluster-%s.%s.docdb.amazonaws.com", id, acct, reg),
			ReaderEndpoint:      fmt.Sprintf("%s.cluster-ro-%s.%s.docdb.amazonaws.com", id, acct, reg),
			Port:                intVal(vals.Get("Port"), 27017),
			MasterUsername:      user,
			MasterUserPassword:  vals.Get("MasterUserPassword"),
			DBSubnetGroupName:   vals.Get("DBSubnetGroupName"),
			VpcSecurityGroupIds: parseList(vals, "VpcSecurityGroupIds.member."),
			StorageEncrypted:    boolVal(vals.Get("StorageEncrypted")),
			TLSEnabled:          boolVal(vals.Get("TLSEnabled")),
			CreatedAt:           time.Now().UTC().Format(time.RFC3339),
			AccountID:           acct,
			Region:              reg,
		}
		if err := s.startDocDBClusterContainer(ctx, sid, acct, reg, cl); err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalFailure", "launch DocumentDB container: "+err.Error())
			return true
		}
		if err := s.store.Put(ctx, sid, acct, reg, kindDocDBCluster, id, cl); err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		s.notify(sid)
		writeXML(w, http.StatusOK, "CreateDBCluster", renderDocDBClusterXML(cl))
		return true

	case "DescribeDBClusters":
		id := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		var list []*DocDBCluster
		if id != "" {
			var cl DocDBCluster
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBCluster, id, &cl); !ok {
				writeErr(w, http.StatusNotFound, "DBClusterNotFound", "DBCluster "+id+" not found.")
				return true
			}
			list = []*DocDBCluster{&cl}
		} else {
			raws, _ := s.store.ListRaw(ctx, sid, acct, reg, kindDocDBCluster)
			for _, raw := range raws {
				var cl DocDBCluster
				if json.Unmarshal([]byte(raw), &cl) == nil {
					cp := cl
					list = append(list, &cp)
				}
			}
		}
		var b strings.Builder
		b.WriteString("<DBClusters>")
		for _, cl := range list {
			b.WriteString(renderDocDBClusterXML(cl))
		}
		b.WriteString("</DBClusters>")
		writeXML(w, http.StatusOK, "DescribeDBClusters", b.String())
		return true

	case "ModifyDBCluster":
		id := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		var cl DocDBCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBCluster, id, &cl); !ok {
			writeErr(w, http.StatusNotFound, "DBClusterNotFound", "DBCluster "+id+" not found.")
			return true
		}
		if sgs := parseList(vals, "VpcSecurityGroupIds.member."); len(sgs) > 0 {
			cl.VpcSecurityGroupIds = sgs
		}
		if ev := vals.Get("EngineVersion"); ev != "" {
			cl.EngineVersion = ev
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindDocDBCluster, id, &cl)
		s.notify(sid)
		writeXML(w, http.StatusOK, "ModifyDBCluster", renderDocDBClusterXML(&cl))
		return true

	case "DeleteDBCluster":
		id := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		var cl DocDBCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBCluster, id, &cl); !ok {
			writeErr(w, http.StatusNotFound, "DBClusterNotFound", "DBCluster "+id+" not found.")
			return true
		}
		if s.docker != nil && cl.ContainerID != "" {
			_ = s.docker.StopRemoveContainer(ctx, cl.ContainerID)
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindDocDBCluster, id)
		s.notify(sid)
		writeXML(w, http.StatusOK, "DeleteDBCluster", renderDocDBClusterXML(&cl))
		return true

	case "CreateDBInstance":
		id := strings.TrimSpace(vals.Get("DBInstanceIdentifier"))
		cid := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		if id == "" || cid == "" {
			writeErr(w, http.StatusBadRequest, "InvalidParameterValue", "DBInstanceIdentifier and DBClusterIdentifier are required")
			return true
		}
		var cl DocDBCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBCluster, cid, &cl); !ok {
			writeErr(w, http.StatusNotFound, "DBClusterNotFound", "DBCluster "+cid+" not found.")
			return true
		}
		cls := vals.Get("DBInstanceClass")
		if cls == "" {
			cls = "db.t3.medium"
		}
		inst := &DocDBInstance{
			DBInstanceIdentifier: id,
			DBInstanceArn:        fmt.Sprintf("arn:aws:rds:%s:%s:db:%s", reg, acct, id),
			DBClusterIdentifier:  cid,
			Engine:               "docdb",
			DBInstanceClass:      cls,
			DBInstanceStatus:     "available",
			EndpointAddress:      cl.Endpoint,
			Port:                 cl.Port,
			CreatedAt:            time.Now().UTC().Format(time.RFC3339),
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindDocDBInstance, id, inst)
		cl.Members = append(cl.Members, id)
		_ = s.store.Put(ctx, sid, acct, reg, kindDocDBCluster, cid, &cl)
		s.notify(sid)
		writeXML(w, http.StatusOK, "CreateDBInstance", renderDocDBInstanceXML(inst))
		return true

	case "DescribeDBInstances":
		id := strings.TrimSpace(vals.Get("DBInstanceIdentifier"))
		var list []*DocDBInstance
		if id != "" {
			var inst DocDBInstance
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBInstance, id, &inst); !ok {
				writeErr(w, http.StatusNotFound, "DBInstanceNotFound", "DBInstance "+id+" not found.")
				return true
			}
			list = []*DocDBInstance{&inst}
		} else {
			raws, _ := s.store.ListRaw(ctx, sid, acct, reg, kindDocDBInstance)
			for _, raw := range raws {
				var inst DocDBInstance
				if json.Unmarshal([]byte(raw), &inst) == nil {
					cp := inst
					list = append(list, &cp)
				}
			}
		}
		var b strings.Builder
		b.WriteString("<DBInstances>")
		for _, inst := range list {
			b.WriteString(renderDocDBInstanceXML(inst))
		}
		b.WriteString("</DBInstances>")
		writeXML(w, http.StatusOK, "DescribeDBInstances", b.String())
		return true

	case "DeleteDBInstance":
		id := strings.TrimSpace(vals.Get("DBInstanceIdentifier"))
		var inst DocDBInstance
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBInstance, id, &inst); !ok {
			writeErr(w, http.StatusNotFound, "DBInstanceNotFound", "DBInstance "+id+" not found.")
			return true
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindDocDBInstance, id)
		if inst.DBClusterIdentifier != "" {
			var cl DocDBCluster
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBCluster, inst.DBClusterIdentifier, &cl); ok {
				next := make([]string, 0, len(cl.Members))
				for _, m := range cl.Members {
					if m != id {
						next = append(next, m)
					}
				}
				cl.Members = next
				_ = s.store.Put(ctx, sid, acct, reg, kindDocDBCluster, cl.DBClusterIdentifier, &cl)
			}
		}
		s.notify(sid)
		writeXML(w, http.StatusOK, "DeleteDBInstance", renderDocDBInstanceXML(&inst))
		return true

	case "CreateDBSubnetGroup":
		name := strings.TrimSpace(vals.Get("DBSubnetGroupName"))
		if name == "" {
			writeErr(w, http.StatusBadRequest, "InvalidParameterValue", "DBSubnetGroupName is required")
			return true
		}
		subs := parseList(vals, "SubnetIds.member.")
		vpcID := ""
		if len(subs) > 0 && s.ec2Store != nil {
			var sub ec2cp.Subnet
			if found, _ := s.ec2Store.Get(ctx, sid, "subnet", subs[0], &sub); found {
				vpcID = sub.VpcID
			}
		}
		sg := &DBSubnetGroup{
			DBSubnetGroupName:        name,
			DBSubnetGroupArn:         fmt.Sprintf("arn:aws:rds:%s:%s:subgrp:%s", reg, acct, name),
			DBSubnetGroupDescription: vals.Get("DBSubnetGroupDescription"),
			VpcId:                    vpcID,
			SubnetIds:                subs,
			SubnetGroupStatus:        "Complete",
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindDocDBSubnetGroup, name, sg)
		writeXML(w, http.StatusOK, "CreateDBSubnetGroup", renderDBSubnetGroupXML(sg))
		return true

	case "DescribeDBSubnetGroups":
		raws, _ := s.store.ListRaw(ctx, sid, acct, reg, kindDocDBSubnetGroup)
		var b strings.Builder
		b.WriteString("<DBSubnetGroups>")
		for _, raw := range raws {
			var sg DBSubnetGroup
			if json.Unmarshal([]byte(raw), &sg) == nil {
				b.WriteString(renderDBSubnetGroupXML(&sg))
			}
		}
		b.WriteString("</DBSubnetGroups>")
		writeXML(w, http.StatusOK, "DescribeDBSubnetGroups", b.String())
		return true

	case "DeleteDBSubnetGroup":
		name := strings.TrimSpace(vals.Get("DBSubnetGroupName"))
		_ = s.store.Delete(ctx, sid, acct, reg, kindDocDBSubnetGroup, name)
		writeXML(w, http.StatusOK, "DeleteDBSubnetGroup", "")
		return true

	case "CreateDBClusterSnapshot":
		snapID := strings.TrimSpace(vals.Get("DBClusterSnapshotIdentifier"))
		cid := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		if snapID == "" || cid == "" {
			writeErr(w, http.StatusBadRequest, "InvalidParameterValue", "DBClusterSnapshotIdentifier and DBClusterIdentifier are required")
			return true
		}
		var cl DocDBCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBCluster, cid, &cl); !ok {
			writeErr(w, http.StatusNotFound, "DBClusterNotFound", "DBCluster "+cid+" not found.")
			return true
		}
		snapPath := filepath.Join(s.snapDir, "docdb", sid, sanitizeID(snapID)+".archive.gz")
		_ = os.MkdirAll(filepath.Dir(snapPath), 0o755)
		if s.docker != nil && cl.ContainerID != "" {
			user := cl.MasterUsername
			if user == "" {
				user = "docdbadmin"
			}
			pass := cl.MasterUserPassword
			if pass == "" {
				pass = "arena-docdb-pass"
			}
			dumpOut, _, code, err := s.docker.Exec(ctx, cl.ContainerID, []string{
				"mongodump", "--archive", "--gzip",
				"-u", user, "-p", pass, "--authenticationDatabase", "admin",
			})
			if err == nil && code == 0 && len(dumpOut) > 0 {
				_ = os.WriteFile(snapPath, []byte(dumpOut), 0o600)
			} else if isFakeDocker(s.docker) {
				_ = os.WriteFile(snapPath, []byte(dumpOut), 0o600)
			}
		}
		sn := &DocDBSnapshot{
			DBClusterSnapshotIdentifier: snapID,
			DBClusterSnapshotArn:        fmt.Sprintf("arn:aws:rds:%s:%s:cluster-snapshot:%s", reg, acct, snapID),
			DBClusterIdentifier:         cid,
			Engine:                      "docdb",
			Status:                      "available",
			SnapshotPath:                snapPath,
			SnapshotCreateTime:          time.Now().UTC().Format(time.RFC3339),
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindDocDBSnapshot, snapID, sn)
		writeXML(w, http.StatusOK, "CreateDBClusterSnapshot", renderDocDBSnapshotXML(sn))
		return true

	case "RestoreDBClusterFromSnapshot":
		id := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		snapID := strings.TrimSpace(vals.Get("SnapshotIdentifier"))
		if id == "" || snapID == "" {
			writeErr(w, http.StatusBadRequest, "InvalidParameterValue", "DBClusterIdentifier and SnapshotIdentifier are required")
			return true
		}
		var sn DocDBSnapshot
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBSnapshot, snapID, &sn); !ok {
			writeErr(w, http.StatusNotFound, "DBClusterSnapshotNotFound", "Snapshot "+snapID+" not found.")
			return true
		}
		var existing DocDBCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBCluster, id, &existing); ok {
			writeErr(w, http.StatusBadRequest, "DBClusterAlreadyExists", "DocumentDB cluster already exists: "+id)
			return true
		}
		user := vals.Get("MasterUsername")
		if user == "" {
			user = "docdbadmin"
		}
		pass := vals.Get("MasterUserPassword")
		if pass == "" {
			pass = "arena-docdb-pass"
		}
		cl := &DocDBCluster{
			DBClusterIdentifier: id,
			DBClusterArn:        fmt.Sprintf("arn:aws:rds:%s:%s:cluster:%s", reg, acct, id),
			Engine:              "docdb",
			EngineVersion:       "5.0.0",
			Status:              "available",
			Endpoint:            fmt.Sprintf("%s.cluster-%s.%s.docdb.amazonaws.com", id, acct, reg),
			ReaderEndpoint:      fmt.Sprintf("%s.cluster-ro-%s.%s.docdb.amazonaws.com", id, acct, reg),
			Port:                intVal(vals.Get("Port"), 27017),
			MasterUsername:      user,
			MasterUserPassword:  pass,
			DBSubnetGroupName:   vals.Get("DBSubnetGroupName"),
			VpcSecurityGroupIds: parseList(vals, "VpcSecurityGroupIds.member."),
			CreatedAt:           time.Now().UTC().Format(time.RFC3339),
			AccountID:           acct,
			Region:              reg,
		}
		if err := s.startDocDBClusterContainer(ctx, sid, acct, reg, cl); err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalFailure", "restore DocumentDB container: "+err.Error())
			return true
		}
		if s.docker != nil && cl.ContainerID != "" && sn.SnapshotPath != "" {
			if raw, err := os.ReadFile(sn.SnapshotPath); err == nil && len(raw) > 0 {
				b64 := base64.StdEncoding.EncodeToString(raw)
				_, _, _, _ = s.docker.Exec(ctx, cl.ContainerID, []string{
					"sh", "-c",
					fmt.Sprintf("printf '%%s' %q | base64 -d | mongorestore --archive --gzip -u %q -p %q --authenticationDatabase admin", b64, user, pass),
				})
			}
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindDocDBCluster, id, cl)
		s.notify(sid)
		writeXML(w, http.StatusOK, "RestoreDBClusterFromSnapshot", renderDocDBClusterXML(cl))
		return true

	case "FailoverDBCluster":
		id := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		target := strings.TrimSpace(vals.Get("TargetDBInstanceIdentifier"))
		var cl DocDBCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBCluster, id, &cl); !ok {
			writeErr(w, http.StatusNotFound, "DBClusterNotFound", "DBCluster "+id+" not found.")
			return true
		}
		if len(cl.Members) > 1 {
			newIdx := 1
			if target != "" {
				found := -1
				for i, m := range cl.Members {
					if m == target {
						found = i
						break
					}
				}
				if found < 0 {
					writeErr(w, http.StatusBadRequest, "InvalidDBInstanceState", "Target instance "+target+" is not a member of cluster "+id)
					return true
				}
				newIdx = found
			}
			promoted := cl.Members[newIdx]
			rest := make([]string, 0, len(cl.Members)-1)
			for i, m := range cl.Members {
				if i != newIdx {
					rest = append(rest, m)
				}
			}
			cl.Members = append([]string{promoted}, rest...)
			_ = s.store.Put(ctx, sid, acct, reg, kindDocDBCluster, id, &cl)
			s.notify(sid)
		}
		writeXML(w, http.StatusOK, "FailoverDBCluster", renderDocDBClusterXML(&cl))
		return true

	case "DescribeDBClusterSnapshots":
		raws, _ := s.store.ListRaw(ctx, sid, acct, reg, kindDocDBSnapshot)
		var b strings.Builder
		b.WriteString("<DBClusterSnapshots>")
		for _, raw := range raws {
			var sn DocDBSnapshot
			if json.Unmarshal([]byte(raw), &sn) == nil {
				b.WriteString(renderDocDBSnapshotXML(&sn))
			}
		}
		b.WriteString("</DBClusterSnapshots>")
		writeXML(w, http.StatusOK, "DescribeDBClusterSnapshots", b.String())
		return true

	case "DeleteDBClusterSnapshot":
		snapID := strings.TrimSpace(vals.Get("DBClusterSnapshotIdentifier"))
		var sn DocDBSnapshot
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDocDBSnapshot, snapID, &sn); !ok {
			writeErr(w, http.StatusNotFound, "DBClusterSnapshotNotFound", "Snapshot "+snapID+" not found.")
			return true
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindDocDBSnapshot, snapID)
		writeXML(w, http.StatusOK, "DeleteDBClusterSnapshot", renderDocDBSnapshotXML(&sn))
		return true

	case "AddTagsToResource":
		resArn := vals.Get("ResourceName")
		tags := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindDocDBTags, resArn, &tags)
		for i := 1; i <= 50; i++ {
			k := vals.Get(fmt.Sprintf("Tags.member.%d.Key", i))
			if k == "" {
				continue
			}
			tags[k] = vals.Get(fmt.Sprintf("Tags.member.%d.Value", i))
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindDocDBTags, resArn, tags)
		writeXML(w, http.StatusOK, "AddTagsToResource", "")
		return true

	case "ListTagsForResource":
		resArn := vals.Get("ResourceName")
		tags := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindDocDBTags, resArn, &tags)
		var b strings.Builder
		b.WriteString("<TagList>")
		for k, v := range tags {
			fmt.Fprintf(&b, `<Tag><Key>%s</Key><Value>%s</Value></Tag>`, xmlEsc(k), xmlEsc(v))
		}
		b.WriteString("</TagList>")
		writeXML(w, http.StatusOK, "ListTagsForResource", b.String())
		return true
	}
	return false
}

func renderDocDBClusterXML(cl *DocDBCluster) string {
	var mem strings.Builder
	mem.WriteString("<DBClusterMembers>")
	for i, m := range cl.Members {
		fmt.Fprintf(&mem, `<DBClusterMember><DBInstanceIdentifier>%s</DBInstanceIdentifier><IsClusterWriter>%v</IsClusterWriter></DBClusterMember>`, xmlEsc(m), i == 0)
	}
	mem.WriteString("</DBClusterMembers>")
	return fmt.Sprintf(`<DBCluster><DBClusterIdentifier>%s</DBClusterIdentifier><DBClusterArn>%s</DBClusterArn><Engine>%s</Engine><EngineVersion>%s</EngineVersion><Status>%s</Status><Endpoint>%s</Endpoint><ReaderEndpoint>%s</ReaderEndpoint><Port>%d</Port><MasterUsername>%s</MasterUsername><StorageEncrypted>%v</StorageEncrypted>%s<ClusterCreateTime>%s</ClusterCreateTime></DBCluster>`,
		xmlEsc(cl.DBClusterIdentifier), xmlEsc(cl.DBClusterArn), xmlEsc(cl.Engine), xmlEsc(cl.EngineVersion), xmlEsc(cl.Status), xmlEsc(cl.Endpoint), xmlEsc(cl.ReaderEndpoint), cl.Port, xmlEsc(cl.MasterUsername), cl.StorageEncrypted, mem.String(), xmlEsc(cl.CreatedAt))
}

func renderDocDBInstanceXML(inst *DocDBInstance) string {
	return fmt.Sprintf(`<DBInstance><DBInstanceIdentifier>%s</DBInstanceIdentifier><DBInstanceArn>%s</DBInstanceArn><DBClusterIdentifier>%s</DBClusterIdentifier><Engine>%s</Engine><DBInstanceClass>%s</DBInstanceClass><DBInstanceStatus>%s</DBInstanceStatus><Endpoint><Address>%s</Address><Port>%d</Port></Endpoint><InstanceCreateTime>%s</InstanceCreateTime></DBInstance>`,
		xmlEsc(inst.DBInstanceIdentifier), xmlEsc(inst.DBInstanceArn), xmlEsc(inst.DBClusterIdentifier), xmlEsc(inst.Engine), xmlEsc(inst.DBInstanceClass), xmlEsc(inst.DBInstanceStatus), xmlEsc(inst.EndpointAddress), inst.Port, xmlEsc(inst.CreatedAt))
}

func renderDocDBSnapshotXML(sn *DocDBSnapshot) string {
	return fmt.Sprintf(`<DBClusterSnapshot><DBClusterSnapshotIdentifier>%s</DBClusterSnapshotIdentifier><DBClusterSnapshotArn>%s</DBClusterSnapshotArn><DBClusterIdentifier>%s</DBClusterIdentifier><Engine>%s</Engine><Status>%s</Status><SnapshotCreateTime>%s</SnapshotCreateTime></DBClusterSnapshot>`,
		xmlEsc(sn.DBClusterSnapshotIdentifier), xmlEsc(sn.DBClusterSnapshotArn), xmlEsc(sn.DBClusterIdentifier), xmlEsc(sn.Engine), xmlEsc(sn.Status), xmlEsc(sn.SnapshotCreateTime))
}
