package rds

import (
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const rdsXMLNS = "http://rds.amazonaws.com/doc/2014-10-31/"

type Service struct {
	store    *Store
	docker   dockerctl.Client
	ec2Store *ec2cp.Store
	rec      *reconciler.Reconciler
	snapDir  string
	onChange func(sid string)

	dataMu   sync.Mutex
	embedDBs map[string]*sql.DB
	txs      map[string]*dataAPITx
}

func NewService(d *db.Store, docker dockerctl.Client, ec2Store *ec2cp.Store, rec *reconciler.Reconciler, snapDir string) *Service {
	return &Service{
		store:    NewStore(d),
		docker:   docker,
		ec2Store: ec2Store,
		rec:      rec,
		snapDir:  snapDir,
		embedDBs: make(map[string]*sql.DB),
		txs:      make(map[string]*dataAPITx),
	}
}

func (s *Service) SetOnChange(fn func(sid string)) { s.onChange = fn }

func (s *Service) notify(sid string) {
	if s.onChange != nil {
		s.onChange(sid)
	}
}

func parseForm(r *http.Request, body []byte) url.Values {
	vals := url.Values{}
	if parsed, err := url.ParseQuery(string(body)); err == nil {
		for k, vs := range parsed {
			vals[k] = append(vals[k], vs...)
		}
	}
	for k, vs := range r.URL.Query() {
		if _, exists := vals[k]; !exists {
			vals[k] = append(vals[k], vs...)
		}
	}
	return vals
}

func parseList(vals url.Values, prefix string) []string {
	var out []string
	for k, vs := range vals {
		if strings.HasPrefix(k, prefix) && len(vs) > 0 && vs[0] != "" {
			out = append(out, vs[0])
		}
	}
	return out
}

func xmlEsc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func writeXML(w http.ResponseWriter, code int, op, inner string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(code)
	_, _ = fmt.Fprintf(w, `<%sResponse xmlns="%s"><%sResult>%s</%sResult><ResponseMetadata><RequestId>req-%d</RequestId></ResponseMetadata></%sResponse>`, op, rdsXMLNS, op, inner, op, time.Now().UnixNano(), op)
}

func writeErr(w http.ResponseWriter, code int, errCode, msg string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(code)
	_, _ = fmt.Fprintf(w, `<ErrorResponse xmlns="%s"><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error><RequestId>req-%d</RequestId></ErrorResponse>`, rdsXMLNS, xmlEsc(errCode), xmlEsc(msg), time.Now().UnixNano())
}

func boolVal(s string) bool { return strings.EqualFold(strings.TrimSpace(s), "true") }
func intVal(s string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return n
	}
	return def
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, parsed *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if parsed == nil || caller == nil {
		return false
	}
	if parsed.Service == "rds-data" {
		return s.handleDataAPI(w, r, parsed, caller)
	}
	ctx := r.Context()
	sid, acct, reg := caller.SessionID, caller.AccountID, parsed.Region
	if reg == "" {
		reg = "us-east-1"
	}
	vals := parseForm(r, parsed.RawBody)
	if parsed.Service == "docdb" || s.isDocDBRequest(ctx, sid, acct, reg, parsed.Operation, vals) {
		return s.handleDocDB(w, r, parsed, caller)
	}

	switch parsed.Operation {
	case "CreateDBInstance":
		id := strings.TrimSpace(vals.Get("DBInstanceIdentifier"))
		engine := strings.ToLower(strings.TrimSpace(vals.Get("Engine")))
		if id == "" || engine == "" {
			writeErr(w, http.StatusBadRequest, "InvalidParameterValue", "DBInstanceIdentifier and Engine are required")
			return true
		}
		var existing DBInstance
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "instance", id, &existing); ok {
			writeErr(w, http.StatusBadRequest, "DBInstanceAlreadyExists", "DB instance already exists: "+id)
			return true
		}
		ev := vals.Get("EngineVersion")
		if ev == "" {
			ev = defaultEngineVersion(engine)
		}
		port := intVal(vals.Get("Port"), defaultPort(engine))
		inst := &DBInstance{
			DBInstanceIdentifier:             id,
			DBInstanceArn:                    fmt.Sprintf("arn:aws:rds:%s:%s:db:%s", reg, acct, id),
			DBClusterIdentifier:              vals.Get("DBClusterIdentifier"),
			Engine:                           engine,
			EngineVersion:                    ev,
			DBInstanceClass:                  vals.Get("DBInstanceClass"),
			DBInstanceStatus:                 "available",
			MasterUsername:                   vals.Get("MasterUsername"),
			MasterUserPassword:               vals.Get("MasterUserPassword"),
			DBName:                           vals.Get("DBName"),
			EndpointAddress:                  fmt.Sprintf("%s.%s.%s.rds.amazonaws.com", id, acct, reg),
			EndpointPort:                     port,
			AllocatedStorage:                 intVal(vals.Get("AllocatedStorage"), 20),
			StorageType:                      vals.Get("StorageType"),
			StorageEncrypted:                 boolVal(vals.Get("StorageEncrypted")),
			KmsKeyId:                         vals.Get("KmsKeyId"),
			PubliclyAccessible:               boolVal(vals.Get("PubliclyAccessible")),
			MultiAZ:                          boolVal(vals.Get("MultiAZ")),
			BackupRetentionPeriod:            intVal(vals.Get("BackupRetentionPeriod"), 1),
			DBSubnetGroupName:                vals.Get("DBSubnetGroupName"),
			AvailabilityZone:                 vals.Get("AvailabilityZone"),
			VpcSecurityGroupIds:              parseList(vals, "VpcSecurityGroupIds.member."),
			DBParameterGroupName:             vals.Get("DBParameterGroupName"),
			IAMDatabaseAuthenticationEnabled: boolVal(vals.Get("EnableIAMDatabaseAuthentication")),
			DeletionProtection:               boolVal(vals.Get("DeletionProtection")),
			CreatedAt:                        time.Now().UTC().Format(time.RFC3339),
			AccountID:                        acct,
			Region:                           reg,
		}
		if inst.DBInstanceClass == "" {
			inst.DBInstanceClass = "db.t3.micro"
		}
		if inst.StorageType == "" {
			inst.StorageType = "gp3"
		}
		if err := s.startInstanceContainer(ctx, sid, acct, reg, inst); err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalFailure", "launch DB container: "+err.Error())
			return true
		}
		if err := s.store.Put(ctx, sid, acct, reg, "instance", id, inst); err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		// Attach to Aurora cluster if DBClusterIdentifier specified.
		if inst.DBClusterIdentifier != "" {
			var cl DBCluster
			if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", inst.DBClusterIdentifier, &cl); ok {
				cl.Members = append(cl.Members, id)
				if cl.VpcId == "" {
					cl.VpcId = inst.VpcId
				}
				_ = s.store.Put(ctx, sid, acct, reg, "cluster", cl.DBClusterIdentifier, &cl)
			}
		}
		s.notify(sid)
		writeXML(w, http.StatusOK, "CreateDBInstance", renderDBInstanceXML(inst))
		return true

	case "DescribeDBInstances":
		id := strings.TrimSpace(vals.Get("DBInstanceIdentifier"))
		var list []*DBInstance
		if id != "" {
			var inst DBInstance
			ok, _ := s.store.Get(ctx, sid, acct, reg, "instance", id, &inst)
			if !ok {
				writeErr(w, http.StatusNotFound, "DBInstanceNotFound", "DBInstance "+id+" not found.")
				return true
			}
			list = []*DBInstance{&inst}
		} else {
			raws, _ := s.store.ListRaw(ctx, sid, acct, reg, "instance")
			for _, raw := range raws {
				var inst DBInstance
				if json.Unmarshal([]byte(raw), &inst) == nil {
					cp := inst
					list = append(list, &cp)
				}
			}
		}
		var b strings.Builder
		b.WriteString("<DBInstances>")
		for _, inst := range list {
			b.WriteString(renderDBInstanceXML(inst))
		}
		b.WriteString("</DBInstances>")
		writeXML(w, http.StatusOK, "DescribeDBInstances", b.String())
		return true

	case "ModifyDBInstance":
		id := strings.TrimSpace(vals.Get("DBInstanceIdentifier"))
		var inst DBInstance
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "instance", id, &inst); !ok {
			writeErr(w, http.StatusNotFound, "DBInstanceNotFound", "DBInstance "+id+" not found.")
			return true
		}
		if c := vals.Get("DBInstanceClass"); c != "" {
			inst.DBInstanceClass = c
		}
		sgChanged := false
		if sgs := parseList(vals, "VpcSecurityGroupIds.member."); len(sgs) > 0 {
			inst.VpcSecurityGroupIds = sgs
			sgChanged = true
		}
		if v := vals.Get("PubliclyAccessible"); v != "" {
			inst.PubliclyAccessible = boolVal(v)
		}
		if v := vals.Get("MultiAZ"); v != "" {
			inst.MultiAZ = boolVal(v)
		}
		if v := vals.Get("BackupRetentionPeriod"); v != "" {
			inst.BackupRetentionPeriod = intVal(v, inst.BackupRetentionPeriod)
		}
		if v := vals.Get("DeletionProtection"); v != "" {
			inst.DeletionProtection = boolVal(v)
		}
		if v := vals.Get("EnableIAMDatabaseAuthentication"); v != "" {
			inst.IAMDatabaseAuthenticationEnabled = boolVal(v)
		}
		if v := vals.Get("AllocatedStorage"); v != "" {
			inst.AllocatedStorage = intVal(v, inst.AllocatedStorage)
		}
		_ = s.store.Put(ctx, sid, acct, reg, "instance", id, &inst)
		if sgChanged && s.rec != nil && inst.ContainerID != "" && inst.SubnetId != "" && s.ec2Store != nil {
			var sub ec2cp.Subnet
			if ok, _ := s.ec2Store.Get(ctx, sid, "subnet", inst.SubnetId, &sub); ok && sub.RouterIP != "" {
				_ = s.rec.ApplyECSTaskSecurityGroups(ctx, sid, acct, inst.ContainerID, sub.RouterIP, inst.VpcSecurityGroupIds, nil)
			}
		}
		s.notify(sid)
		writeXML(w, http.StatusOK, "ModifyDBInstance", renderDBInstanceXML(&inst))
		return true

	case "DeleteDBInstance":
		id := strings.TrimSpace(vals.Get("DBInstanceIdentifier"))
		var inst DBInstance
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "instance", id, &inst); !ok {
			writeErr(w, http.StatusNotFound, "DBInstanceNotFound", "DBInstance "+id+" not found.")
			return true
		}
		if inst.DeletionProtection {
			writeErr(w, http.StatusBadRequest, "InvalidParameterCombination", "Cannot delete protected DB Instance")
			return true
		}
		if !boolVal(vals.Get("SkipFinalSnapshot")) {
			if snapID := vals.Get("FinalDBSnapshotIdentifier"); snapID != "" {
				s.createSnapshotInternal(ctx, sid, acct, reg, &inst, snapID)
			}
		}
		if s.docker != nil && inst.ContainerID != "" {
			_ = s.docker.StopRemoveContainer(ctx, inst.ContainerID)
		}
		inst.DBInstanceStatus = "deleting"
		_ = s.store.Delete(ctx, sid, acct, reg, "instance", id)
		s.notify(sid)
		writeXML(w, http.StatusOK, "DeleteDBInstance", renderDBInstanceXML(&inst))
		return true

	case "RebootDBInstance":
		id := strings.TrimSpace(vals.Get("DBInstanceIdentifier"))
		var inst DBInstance
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "instance", id, &inst); !ok {
			writeErr(w, http.StatusNotFound, "DBInstanceNotFound", "DBInstance "+id+" not found.")
			return true
		}
		if s.docker != nil && inst.ContainerID != "" {
			_ = s.docker.StopContainer(ctx, inst.ContainerID)
			_ = s.docker.StartContainer(ctx, inst.ContainerID)
		}
		writeXML(w, http.StatusOK, "RebootDBInstance", renderDBInstanceXML(&inst))
		return true

	case "StopDBInstance":
		id := strings.TrimSpace(vals.Get("DBInstanceIdentifier"))
		var inst DBInstance
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "instance", id, &inst); !ok {
			writeErr(w, http.StatusNotFound, "DBInstanceNotFound", "DBInstance "+id+" not found.")
			return true
		}
		if s.docker != nil && inst.ContainerID != "" {
			_ = s.docker.StopContainer(ctx, inst.ContainerID)
		}
		inst.DBInstanceStatus = "stopped"
		_ = s.store.Put(ctx, sid, acct, reg, "instance", id, &inst)
		s.notify(sid)
		writeXML(w, http.StatusOK, "StopDBInstance", renderDBInstanceXML(&inst))
		return true

	case "StartDBInstance":
		id := strings.TrimSpace(vals.Get("DBInstanceIdentifier"))
		var inst DBInstance
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "instance", id, &inst); !ok {
			writeErr(w, http.StatusNotFound, "DBInstanceNotFound", "DBInstance "+id+" not found.")
			return true
		}
		if s.docker != nil && inst.ContainerID != "" {
			_ = s.docker.StartContainer(ctx, inst.ContainerID)
		}
		inst.DBInstanceStatus = "available"
		_ = s.store.Put(ctx, sid, acct, reg, "instance", id, &inst)
		s.notify(sid)
		writeXML(w, http.StatusOK, "StartDBInstance", renderDBInstanceXML(&inst))
		return true

	case "CreateDBInstanceReadReplica":
		id := strings.TrimSpace(vals.Get("DBInstanceIdentifier"))
		srcID := strings.TrimSpace(vals.Get("SourceDBInstanceIdentifier"))
		var src DBInstance
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "instance", srcID, &src); !ok {
			writeErr(w, http.StatusNotFound, "DBInstanceNotFound", "Source DBInstance "+srcID+" not found.")
			return true
		}
		rep := src
		rep.DBInstanceIdentifier = id
		rep.DBInstanceArn = fmt.Sprintf("arn:aws:rds:%s:%s:db:%s", reg, acct, id)
		rep.EndpointAddress = fmt.Sprintf("%s.%s.%s.rds.amazonaws.com", id, acct, reg)
		rep.ReadReplicaSourceDBInstanceID = srcID
		rep.ContainerID = ""
		rep.PrivateIP = ""
		rep.DBInstanceStatus = "available"
		rep.CreatedAt = time.Now().UTC().Format(time.RFC3339)
		if err := s.startInstanceContainer(ctx, sid, acct, reg, &rep); err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		if s.docker != nil && src.ContainerID != "" && rep.ContainerID != "" {
			if dumpPath, dErr := s.captureSnapshotDump(ctx, &src, "replica-sync-"+id); dErr == nil && dumpPath != "" {
				s.restoreSnapshotDump(ctx, &rep, dumpPath)
				_ = os.Remove(dumpPath)
			}
		}
		_ = s.store.Put(ctx, sid, acct, reg, "instance", id, &rep)
		s.notify(sid)
		writeXML(w, http.StatusOK, "CreateDBInstanceReadReplica", renderDBInstanceXML(&rep))
		return true

	case "PromoteReadReplica":
		id := strings.TrimSpace(vals.Get("DBInstanceIdentifier"))
		var inst DBInstance
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "instance", id, &inst); !ok {
			writeErr(w, http.StatusNotFound, "DBInstanceNotFound", "DBInstance "+id+" not found.")
			return true
		}
		inst.ReadReplicaSourceDBInstanceID = ""
		_ = s.store.Put(ctx, sid, acct, reg, "instance", id, &inst)
		writeXML(w, http.StatusOK, "PromoteReadReplica", renderDBInstanceXML(&inst))
		return true

	case "CreateDBCluster":
		id := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		engine := strings.ToLower(strings.TrimSpace(vals.Get("Engine")))
		if id == "" || engine == "" {
			writeErr(w, http.StatusBadRequest, "InvalidParameterValue", "DBClusterIdentifier and Engine required")
			return true
		}
		cl := &DBCluster{
			DBClusterIdentifier:              id,
			DBClusterArn:                     fmt.Sprintf("arn:aws:rds:%s:%s:cluster:%s", reg, acct, id),
			Engine:                           engine,
			EngineVersion:                    vals.Get("EngineVersion"),
			Status:                           "available",
			Endpoint:                         fmt.Sprintf("%s.cluster-%s.%s.rds.amazonaws.com", id, acct, reg),
			ReaderEndpoint:                   fmt.Sprintf("%s.cluster-ro-%s.%s.rds.amazonaws.com", id, acct, reg),
			Port:                             intVal(vals.Get("Port"), defaultPort(engine)),
			MasterUsername:                   vals.Get("MasterUsername"),
			MasterUserPassword:               vals.Get("MasterUserPassword"),
			DatabaseName:                     vals.Get("DatabaseName"),
			DBSubnetGroupName:                vals.Get("DBSubnetGroupName"),
			VpcSecurityGroupIds:              parseList(vals, "VpcSecurityGroupIds.member."),
			StorageEncrypted:                 boolVal(vals.Get("StorageEncrypted")),
			BackupRetentionPeriod:            intVal(vals.Get("BackupRetentionPeriod"), 1),
			IAMDatabaseAuthenticationEnabled: boolVal(vals.Get("EnableIAMDatabaseAuthentication")),
			CreatedAt:                        time.Now().UTC().Format(time.RFC3339),
			AccountID:                        acct,
			Region:                           reg,
		}
		if cl.EngineVersion == "" {
			cl.EngineVersion = defaultEngineVersion(engine)
		}
		if sub, ok := s.resolveSubnet(ctx, sid, acct, reg, cl.DBSubnetGroupName); ok {
			cl.VpcId = sub.VpcID
		}
		_ = s.store.Put(ctx, sid, acct, reg, "cluster", id, cl)
		s.notify(sid)
		writeXML(w, http.StatusOK, "CreateDBCluster", renderDBClusterXML(cl))
		return true

	case "DescribeDBClusters":
		id := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		var list []*DBCluster
		if id != "" {
			var cl DBCluster
			ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", id, &cl)
			if !ok {
				writeErr(w, http.StatusNotFound, "DBClusterNotFoundFault", "DBCluster "+id+" not found.")
				return true
			}
			list = []*DBCluster{&cl}
		} else {
			raws, _ := s.store.ListRaw(ctx, sid, acct, reg, "cluster")
			for _, raw := range raws {
				var cl DBCluster
				if json.Unmarshal([]byte(raw), &cl) == nil {
					cp := cl
					list = append(list, &cp)
				}
			}
		}
		var b strings.Builder
		b.WriteString("<DBClusters>")
		for _, cl := range list {
			b.WriteString(renderDBClusterXML(cl))
		}
		b.WriteString("</DBClusters>")
		writeXML(w, http.StatusOK, "DescribeDBClusters", b.String())
		return true

	case "ModifyDBCluster":
		id := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		var cl DBCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", id, &cl); !ok {
			writeErr(w, http.StatusNotFound, "DBClusterNotFoundFault", "DBCluster "+id+" not found.")
			return true
		}
		if v := vals.Get("BackupRetentionPeriod"); v != "" {
			cl.BackupRetentionPeriod = intVal(v, cl.BackupRetentionPeriod)
		}
		if v := vals.Get("EnableIAMDatabaseAuthentication"); v != "" {
			cl.IAMDatabaseAuthenticationEnabled = boolVal(v)
		}
		_ = s.store.Put(ctx, sid, acct, reg, "cluster", id, &cl)
		writeXML(w, http.StatusOK, "ModifyDBCluster", renderDBClusterXML(&cl))
		return true

	case "FailoverDBCluster":
		id := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		var cl DBCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", id, &cl); !ok {
			writeErr(w, http.StatusNotFound, "DBClusterNotFoundFault", "DBCluster "+id+" not found.")
			return true
		}
		if len(cl.Members) >= 2 {
			target := vals.Get("TargetDBInstanceIdentifier")
			if target != "" {
				for i, m := range cl.Members {
					if m == target {
						cl.Members[0], cl.Members[i] = cl.Members[i], cl.Members[0]
						break
					}
				}
			} else {
				cl.Members[0], cl.Members[1] = cl.Members[1], cl.Members[0]
			}
			_ = s.store.Put(ctx, sid, acct, reg, "cluster", id, &cl)
			s.notify(sid)
		}
		writeXML(w, http.StatusOK, "FailoverDBCluster", renderDBClusterXML(&cl))
		return true

	case "DeleteDBCluster":
		id := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		var cl DBCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", id, &cl); !ok {
			writeErr(w, http.StatusNotFound, "DBClusterNotFoundFault", "DBCluster "+id+" not found.")
			return true
		}
		_ = s.store.Delete(ctx, sid, acct, reg, "cluster", id)
		s.notify(sid)
		writeXML(w, http.StatusOK, "DeleteDBCluster", renderDBClusterXML(&cl))
		return true

	case "CreateDBSnapshot":
		snapID := strings.TrimSpace(vals.Get("DBSnapshotIdentifier"))
		instID := strings.TrimSpace(vals.Get("DBInstanceIdentifier"))
		var inst DBInstance
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "instance", instID, &inst); !ok {
			writeErr(w, http.StatusNotFound, "DBInstanceNotFound", "DBInstance "+instID+" not found.")
			return true
		}
		sn := s.createSnapshotInternal(ctx, sid, acct, reg, &inst, snapID)
		writeXML(w, http.StatusOK, "CreateDBSnapshot", renderDBSnapshotXML(sn))
		return true

	case "DescribeDBSnapshots":
		raws, _ := s.store.ListRaw(ctx, sid, acct, reg, "snapshot")
		var b strings.Builder
		b.WriteString("<DBSnapshots>")
		for _, raw := range raws {
			var sn DBSnapshot
			if json.Unmarshal([]byte(raw), &sn) == nil {
				b.WriteString(renderDBSnapshotXML(&sn))
			}
		}
		b.WriteString("</DBSnapshots>")
		writeXML(w, http.StatusOK, "DescribeDBSnapshots", b.String())
		return true

	case "DeleteDBSnapshot":
		snapID := strings.TrimSpace(vals.Get("DBSnapshotIdentifier"))
		var sn DBSnapshot
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "snapshot", snapID, &sn); !ok {
			writeErr(w, http.StatusNotFound, "DBSnapshotNotFound", "Snapshot "+snapID+" not found.")
			return true
		}
		_ = s.store.Delete(ctx, sid, acct, reg, "snapshot", snapID)
		writeXML(w, http.StatusOK, "DeleteDBSnapshot", renderDBSnapshotXML(&sn))
		return true

	case "RestoreDBInstanceFromDBSnapshot":
		id := strings.TrimSpace(vals.Get("DBInstanceIdentifier"))
		snapID := strings.TrimSpace(vals.Get("DBSnapshotIdentifier"))
		var sn DBSnapshot
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "snapshot", snapID, &sn); !ok {
			writeErr(w, http.StatusNotFound, "DBSnapshotNotFound", "Snapshot "+snapID+" not found.")
			return true
		}
		inst := &DBInstance{
			DBInstanceIdentifier: id,
			DBInstanceArn:        fmt.Sprintf("arn:aws:rds:%s:%s:db:%s", reg, acct, id),
			Engine:               sn.Engine,
			EngineVersion:        sn.EngineVersion,
			DBInstanceClass:      vals.Get("DBInstanceClass"),
			DBInstanceStatus:     "available",
			MasterUsername:       sn.MasterUsername,
			DBName:               sn.DBName,
			EndpointAddress:      fmt.Sprintf("%s.%s.%s.rds.amazonaws.com", id, acct, reg),
			EndpointPort:         sn.Port,
			AllocatedStorage:     sn.AllocatedStorage,
			StorageEncrypted:     sn.Encrypted,
			DBSubnetGroupName:    vals.Get("DBSubnetGroupName"),
			CreatedAt:            time.Now().UTC().Format(time.RFC3339),
			AccountID:            acct,
			Region:               reg,
		}
		if inst.DBInstanceClass == "" {
			inst.DBInstanceClass = "db.t3.micro"
		}
		_ = s.startInstanceContainer(ctx, sid, acct, reg, inst)
		s.restoreSnapshotDump(ctx, inst, sn.DumpPath)
		_ = s.store.Put(ctx, sid, acct, reg, "instance", id, inst)
		s.notify(sid)
		writeXML(w, http.StatusOK, "RestoreDBInstanceFromDBSnapshot", renderDBInstanceXML(inst))
		return true

	case "CopyDBSnapshot":
		srcID := strings.TrimSpace(vals.Get("SourceDBSnapshotIdentifier"))
		dstID := strings.TrimSpace(vals.Get("TargetDBSnapshotIdentifier"))
		var sn DBSnapshot
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "snapshot", srcID, &sn); !ok {
			writeErr(w, http.StatusNotFound, "DBSnapshotNotFound", "Snapshot "+srcID+" not found.")
			return true
		}
		sn.DBSnapshotIdentifier = dstID
		sn.DBSnapshotArn = fmt.Sprintf("arn:aws:rds:%s:%s:snapshot:%s", reg, acct, dstID)
		sn.SnapshotCreateTime = time.Now().UTC().Format(time.RFC3339)
		_ = s.store.Put(ctx, sid, acct, reg, "snapshot", dstID, &sn)
		writeXML(w, http.StatusOK, "CopyDBSnapshot", renderDBSnapshotXML(&sn))
		return true

	case "CreateDBSubnetGroup":
		name := strings.TrimSpace(vals.Get("DBSubnetGroupName"))
		subIDs := parseList(vals, "SubnetIds.member.")
		vpcID := ""
		if s.ec2Store != nil && len(subIDs) > 0 {
			var sub ec2cp.Subnet
			if ok, _ := s.ec2Store.Get(ctx, sid, "subnet", subIDs[0], &sub); ok {
				vpcID = sub.VpcID
			}
		}
		sg := &DBSubnetGroup{
			DBSubnetGroupName:        name,
			DBSubnetGroupArn:         fmt.Sprintf("arn:aws:rds:%s:%s:subgrp:%s", reg, acct, name),
			DBSubnetGroupDescription: vals.Get("DBSubnetGroupDescription"),
			VpcId:                    vpcID,
			SubnetIds:                subIDs,
			SubnetGroupStatus:        "Complete",
		}
		_ = s.store.Put(ctx, sid, acct, reg, "subnet_group", name, sg)
		writeXML(w, http.StatusOK, "CreateDBSubnetGroup", renderDBSubnetGroupXML(sg))
		return true

	case "DescribeDBSubnetGroups":
		raws, _ := s.store.ListRaw(ctx, sid, acct, reg, "subnet_group")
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
		_ = s.store.Delete(ctx, sid, acct, reg, "subnet_group", strings.TrimSpace(vals.Get("DBSubnetGroupName")))
		writeXML(w, http.StatusOK, "DeleteDBSubnetGroup", "")
		return true

	case "CreateDBParameterGroup":
		name := strings.TrimSpace(vals.Get("DBParameterGroupName"))
		pg := &DBParameterGroup{
			DBParameterGroupName:   name,
			DBParameterGroupArn:    fmt.Sprintf("arn:aws:rds:%s:%s:pg:%s", reg, acct, name),
			DBParameterGroupFamily: vals.Get("DBParameterGroupFamily"),
			Description:            vals.Get("Description"),
			Parameters:             map[string]string{},
		}
		_ = s.store.Put(ctx, sid, acct, reg, "param_group", name, pg)
		writeXML(w, http.StatusOK, "CreateDBParameterGroup", renderDBParamGroupXML(pg))
		return true

	case "DescribeDBParameterGroups":
		raws, _ := s.store.ListRaw(ctx, sid, acct, reg, "param_group")
		var b strings.Builder
		b.WriteString("<DBParameterGroups>")
		for _, raw := range raws {
			var pg DBParameterGroup
			if json.Unmarshal([]byte(raw), &pg) == nil {
				b.WriteString(renderDBParamGroupXML(&pg))
			}
		}
		b.WriteString("</DBParameterGroups>")
		writeXML(w, http.StatusOK, "DescribeDBParameterGroups", b.String())
		return true

	case "ModifyDBParameterGroup":
		name := strings.TrimSpace(vals.Get("DBParameterGroupName"))
		var pg DBParameterGroup
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "param_group", name, &pg); !ok {
			writeErr(w, http.StatusNotFound, "DBParameterGroupNotFound", "Parameter group "+name+" not found.")
			return true
		}
		if pg.Parameters == nil {
			pg.Parameters = map[string]string{}
		}
		names := map[string]string{}
		pvals := map[string]string{}
		for k, vs := range vals {
			if strings.HasPrefix(k, "Parameters.member.") && len(vs) > 0 {
				parts := strings.Split(strings.TrimPrefix(k, "Parameters.member."), ".")
				if len(parts) == 2 {
					if parts[1] == "ParameterName" {
						names[parts[0]] = vs[0]
					} else if parts[1] == "ParameterValue" {
						pvals[parts[0]] = vs[0]
					}
				}
			}
		}
		for idx, pn := range names {
			pg.Parameters[pn] = pvals[idx]
		}
		_ = s.store.Put(ctx, sid, acct, reg, "param_group", name, &pg)
		writeXML(w, http.StatusOK, "ModifyDBParameterGroup", fmt.Sprintf(`<DBParameterGroupName>%s</DBParameterGroupName>`, xmlEsc(name)))
		return true

	case "DescribeDBParameters":
		name := strings.TrimSpace(vals.Get("DBParameterGroupName"))
		var pg DBParameterGroup
		_, _ = s.store.Get(ctx, sid, acct, reg, "param_group", name, &pg)
		var b strings.Builder
		b.WriteString("<Parameters>")
		for k, v := range pg.Parameters {
			fmt.Fprintf(&b, `<Parameter><ParameterName>%s</ParameterName><ParameterValue>%s</ParameterValue><Source>user</Source></Parameter>`, xmlEsc(k), xmlEsc(v))
		}
		b.WriteString("</Parameters>")
		writeXML(w, http.StatusOK, "DescribeDBParameters", b.String())
		return true

	case "DeleteDBParameterGroup":
		_ = s.store.Delete(ctx, sid, acct, reg, "param_group", strings.TrimSpace(vals.Get("DBParameterGroupName")))
		writeXML(w, http.StatusOK, "DeleteDBParameterGroup", "")
		return true

	case "CreateDBProxy":
		name := strings.TrimSpace(vals.Get("DBProxyName"))
		pr := &DBProxy{
			DBProxyName:         name,
			DBProxyArn:          fmt.Sprintf("arn:aws:rds:%s:%s:db-proxy:%s", reg, acct, name),
			EngineFamily:        vals.Get("EngineFamily"),
			Endpoint:            fmt.Sprintf("%s.proxy-%s.%s.rds.amazonaws.com", name, acct, reg),
			RoleArn:             vals.Get("RoleArn"),
			VpcSubnetIds:        parseList(vals, "VpcSubnetIds.member."),
			VpcSecurityGroupIds: parseList(vals, "VpcSecurityGroupIds.member."),
			RequireTLS:          boolVal(vals.Get("RequireTLS")),
			Status:              "available",
			CreatedAt:           time.Now().UTC().Format(time.RFC3339),
			AccountID:           acct,
			Region:              reg,
		}
		if s.ec2Store != nil && len(pr.VpcSubnetIds) > 0 {
			var sub ec2cp.Subnet
			if ok, _ := s.ec2Store.Get(ctx, sid, "subnet", pr.VpcSubnetIds[0], &sub); ok {
				pr.VpcId = sub.VpcID
			}
		}
		_ = s.store.Put(ctx, sid, acct, reg, "proxy", name, pr)
		s.notify(sid)
		writeXML(w, http.StatusOK, "CreateDBProxy", renderDBProxyXML(pr))
		return true

	case "DescribeDBProxies":
		raws, _ := s.store.ListRaw(ctx, sid, acct, reg, "proxy")
		var b strings.Builder
		b.WriteString("<DBProxies>")
		for _, raw := range raws {
			var pr DBProxy
			if json.Unmarshal([]byte(raw), &pr) == nil {
				b.WriteString(renderDBProxyXML(&pr))
			}
		}
		b.WriteString("</DBProxies>")
		writeXML(w, http.StatusOK, "DescribeDBProxies", b.String())
		return true

	case "RegisterDBProxyTargets":
		name := strings.TrimSpace(vals.Get("DBProxyName"))
		var pr DBProxy
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "proxy", name, &pr); !ok {
			writeErr(w, http.StatusNotFound, "DBProxyNotFoundFault", "DBProxy "+name+" not found.")
			return true
		}
		instIDs := parseList(vals, "DBInstanceIdentifiers.member.")
		clusterIDs := parseList(vals, "DBClusterIdentifiers.member.")
		targetType := "RDS_INSTANCE"
		targetID := ""
		if len(instIDs) > 0 {
			pr.TargetDBInstanceID = instIDs[0]
			targetID = instIDs[0]
			var inst DBInstance
			if ok, _ := s.store.Get(ctx, sid, acct, reg, "instance", instIDs[0], &inst); ok {
				pr.TargetAddr = inst.PrivateIP
				pr.TargetPort = inst.EndpointPort
			}
		} else if len(clusterIDs) > 0 {
			pr.TargetDBClusterID = clusterIDs[0]
			targetID = clusterIDs[0]
			targetType = "TRACKED_CLUSTER"
			var cl DBCluster
			if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", clusterIDs[0], &cl); ok {
				pr.TargetAddr = cl.Endpoint
				pr.TargetPort = cl.Port
				if len(cl.Members) > 0 {
					var writer DBInstance
					if okW, _ := s.store.Get(ctx, sid, acct, reg, "instance", cl.Members[0], &writer); okW && writer.PrivateIP != "" {
						pr.TargetAddr = writer.PrivateIP
						pr.TargetPort = writer.EndpointPort
					}
				}
			}
		}
		// Allocate VPC private IP and optionally launch pgbouncer container for real Docker Postgres proxies.
		if targetID != "" && s.ec2Store != nil && len(pr.VpcSubnetIds) > 0 && pr.PrivateIP == "" {
			var sub ec2cp.Subnet
			if okSub, _ := s.ec2Store.Get(ctx, sid, "subnet", pr.VpcSubnetIds[0], &sub); okSub {
				if ip, err := ec2cp.AllocateNextIP(sub.CidrBlock, s.ec2Store.UsedSubnetIPs(ctx, sid, sub.ID)); err == nil {
					pr.PrivateIP = ip
				}
				if s.docker != nil && !isFakeDocker(s.docker) && strings.EqualFold(pr.EngineFamily, "POSTGRESQL") && pr.TargetAddr != "" && pr.ContainerID == "" && s.docker.ImageExists(ctx, "edoburu/pgbouncer:latest") {
					if cid, runErr := s.docker.RunContainer(ctx, dockerctl.ContainerSpec{
						Name:    fmt.Sprintf("aws-arena-rdsproxy-%s-%s", sid, sanitizeID(pr.DBProxyName)),
						Image:   "edoburu/pgbouncer:latest",
						Network: fmt.Sprintf("aws-arena-%s-%s", sid, sub.ID),
						IP:      pr.PrivateIP,
						Env:     []string{fmt.Sprintf("DB_HOST=%s", pr.TargetAddr), fmt.Sprintf("DB_PORT=%d", pr.TargetPort), "POOL_MODE=transaction", "MAX_CLIENT_CONN=100"},
						Labels:  map[string]string{"aws-arena.session": sid, "aws-arena.role": "rds-proxy", "aws-arena.proxy": pr.DBProxyName},
					}); runErr == nil && cid != "" {
						pr.ContainerID = cid
					}
				}
			}
		}
		if targetID != "" {
			_ = s.store.Put(ctx, sid, acct, reg, "proxy", name, &pr)
			s.notify(sid)
		}
		writeXML(w, http.StatusOK, "RegisterDBProxyTargets", fmt.Sprintf(`<DBProxyTargets><member><RdsResourceId>%s</RdsResourceId><Endpoint>%s</Endpoint><Port>%d</Port><Type>%s</Type></member></DBProxyTargets>`, xmlEsc(targetID), xmlEsc(pr.Endpoint), pr.TargetPort, targetType))
		return true

	case "DescribeDBProxyTargets":
		name := strings.TrimSpace(vals.Get("DBProxyName"))
		var pr DBProxy
		_, _ = s.store.Get(ctx, sid, acct, reg, "proxy", name, &pr)
		inner := "<DBProxyTargets/>"
		if pr.TargetDBInstanceID != "" {
			inner = fmt.Sprintf(`<DBProxyTargets><member><RdsResourceId>%s</RdsResourceId><Endpoint>%s</Endpoint><Port>%d</Port><Type>RDS_INSTANCE</Type></member></DBProxyTargets>`, xmlEsc(pr.TargetDBInstanceID), xmlEsc(pr.Endpoint), pr.TargetPort)
		} else if pr.TargetDBClusterID != "" {
			inner = fmt.Sprintf(`<DBProxyTargets><member><RdsResourceId>%s</RdsResourceId><Endpoint>%s</Endpoint><Port>%d</Port><Type>TRACKED_CLUSTER</Type></member></DBProxyTargets>`, xmlEsc(pr.TargetDBClusterID), xmlEsc(pr.Endpoint), pr.TargetPort)
		}
		writeXML(w, http.StatusOK, "DescribeDBProxyTargets", inner)
		return true

	case "DeleteDBProxy":
		name := strings.TrimSpace(vals.Get("DBProxyName"))
		var pr DBProxy
		_, _ = s.store.Get(ctx, sid, acct, reg, "proxy", name, &pr)
		if pr.ContainerID != "" && s.docker != nil {
			_ = s.docker.StopRemoveContainer(ctx, pr.ContainerID)
		}
		_ = s.store.Delete(ctx, sid, acct, reg, "proxy", name)
		s.notify(sid)
		writeXML(w, http.StatusOK, "DeleteDBProxy", renderDBProxyXML(&pr))
		return true

	case "AddTagsToResource":
		resARN := vals.Get("ResourceName")
		kind, id := parseRDSARN(resARN)
		if tags, err := s.store.GetTags(ctx, sid, acct, reg, kind, id); err == nil {
			keys := map[string]string{}
			tvals := map[string]string{}
			for k, vs := range vals {
				if strings.HasPrefix(k, "Tags.member.") && len(vs) > 0 {
					parts := strings.Split(strings.TrimPrefix(k, "Tags.member."), ".")
					if len(parts) == 2 {
						if parts[1] == "Key" {
							keys[parts[0]] = vs[0]
						} else if parts[1] == "Value" {
							tvals[parts[0]] = vs[0]
						}
					}
				}
			}
			for idx, tk := range keys {
				tags[tk] = tvals[idx]
			}
			_ = s.store.SetTags(ctx, sid, acct, reg, kind, id, tags)
		}
		writeXML(w, http.StatusOK, "AddTagsToResource", "")
		return true

	case "RemoveTagsFromResource":
		resARN := vals.Get("ResourceName")
		kind, id := parseRDSARN(resARN)
		if tags, err := s.store.GetTags(ctx, sid, acct, reg, kind, id); err == nil {
			for _, tk := range parseList(vals, "TagKeys.member.") {
				delete(tags, tk)
			}
			_ = s.store.SetTags(ctx, sid, acct, reg, kind, id, tags)
		}
		writeXML(w, http.StatusOK, "RemoveTagsFromResource", "")
		return true

	case "ListTagsForResource":
		resARN := vals.Get("ResourceName")
		kind, id := parseRDSARN(resARN)
		tags, _ := s.store.GetTags(ctx, sid, acct, reg, kind, id)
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

func (s *Service) createSnapshotInternal(ctx context.Context, sid, acct, reg string, inst *DBInstance, snapID string) *DBSnapshot {
	dumpPath, _ := s.captureSnapshotDump(ctx, inst, snapID)
	sn := &DBSnapshot{
		DBSnapshotIdentifier: snapID,
		DBSnapshotArn:        fmt.Sprintf("arn:aws:rds:%s:%s:snapshot:%s", reg, acct, snapID),
		DBInstanceIdentifier: inst.DBInstanceIdentifier,
		Engine:               inst.Engine,
		EngineVersion:        inst.EngineVersion,
		Status:               "available",
		AllocatedStorage:     inst.AllocatedStorage,
		Encrypted:            inst.StorageEncrypted,
		Port:                 inst.EndpointPort,
		MasterUsername:       inst.MasterUsername,
		DBName:               inst.DBName,
		DumpPath:             dumpPath,
		SnapshotCreateTime:   time.Now().UTC().Format(time.RFC3339),
	}
	_ = s.store.Put(ctx, sid, acct, reg, "snapshot", snapID, sn)
	return sn
}

func parseRDSARN(arn string) (kind, id string) {
	parts := strings.Split(arn, ":")
	if len(parts) < 7 {
		return "instance", arn
	}
	switch parts[5] {
	case "db":
		return "instance", parts[6]
	case "cluster":
		return "cluster", parts[6]
	case "snapshot":
		return "snapshot", parts[6]
	case "subgrp":
		return "subnet_group", parts[6]
	case "pg":
		return "param_group", parts[6]
	case "db-proxy":
		return "proxy", parts[6]
	}
	return "instance", parts[6]
}

func renderDBInstanceXML(inst *DBInstance) string {
	var sgs strings.Builder
	sgs.WriteString("<VpcSecurityGroups>")
	for _, sg := range inst.VpcSecurityGroupIds {
		fmt.Fprintf(&sgs, `<VpcSecurityGroupMembership><VpcSecurityGroupId>%s</VpcSecurityGroupId><Status>active</Status></VpcSecurityGroupMembership>`, xmlEsc(sg))
	}
	sgs.WriteString("</VpcSecurityGroups>")
	localPortXML := ""
	if inst.LocalPort > 0 {
		localPortXML = fmt.Sprintf(`<LocalPort>%d</LocalPort>`, inst.LocalPort)
	}
	return fmt.Sprintf(`<DBInstance><DBInstanceIdentifier>%s</DBInstanceIdentifier><DBInstanceArn>%s</DBInstanceArn><DBClusterIdentifier>%s</DBClusterIdentifier><Engine>%s</Engine><EngineVersion>%s</EngineVersion><DBInstanceClass>%s</DBInstanceClass><DBInstanceStatus>%s</DBInstanceStatus><MasterUsername>%s</MasterUsername><DBName>%s</DBName><Endpoint><Address>%s</Address><Port>%d</Port></Endpoint>%s<AllocatedStorage>%d</AllocatedStorage><StorageType>%s</StorageType><StorageEncrypted>%v</StorageEncrypted><PubliclyAccessible>%v</PubliclyAccessible><MultiAZ>%v</MultiAZ><BackupRetentionPeriod>%d</BackupRetentionPeriod><IAMDatabaseAuthenticationEnabled>%v</IAMDatabaseAuthenticationEnabled><DeletionProtection>%v</DeletionProtection><AvailabilityZone>%s</AvailabilityZone><DBSubnetGroup><DBSubnetGroupName>%s</DBSubnetGroupName><VpcId>%s</VpcId></DBSubnetGroup>%s<ReadReplicaSourceDBInstanceIdentifier>%s</ReadReplicaSourceDBInstanceIdentifier><InstanceCreateTime>%s</InstanceCreateTime></DBInstance>`,
		xmlEsc(inst.DBInstanceIdentifier), xmlEsc(inst.DBInstanceArn), xmlEsc(inst.DBClusterIdentifier), xmlEsc(inst.Engine), xmlEsc(inst.EngineVersion), xmlEsc(inst.DBInstanceClass), xmlEsc(inst.DBInstanceStatus), xmlEsc(inst.MasterUsername), xmlEsc(inst.DBName), xmlEsc(inst.EndpointAddress), inst.EndpointPort, localPortXML, inst.AllocatedStorage, xmlEsc(inst.StorageType), inst.StorageEncrypted, inst.PubliclyAccessible, inst.MultiAZ, inst.BackupRetentionPeriod, inst.IAMDatabaseAuthenticationEnabled, inst.DeletionProtection, xmlEsc(inst.AvailabilityZone), xmlEsc(inst.DBSubnetGroupName), xmlEsc(inst.VpcId), sgs.String(), xmlEsc(inst.ReadReplicaSourceDBInstanceID), xmlEsc(inst.CreatedAt))
}

func renderDBClusterXML(cl *DBCluster) string {
	var mem strings.Builder
	mem.WriteString("<DBClusterMembers>")
	for i, m := range cl.Members {
		fmt.Fprintf(&mem, `<DBClusterMember><DBInstanceIdentifier>%s</DBInstanceIdentifier><IsClusterWriter>%v</IsClusterWriter></DBClusterMember>`, xmlEsc(m), i == 0)
	}
	mem.WriteString("</DBClusterMembers>")
	return fmt.Sprintf(`<DBCluster><DBClusterIdentifier>%s</DBClusterIdentifier><DBClusterArn>%s</DBClusterArn><Engine>%s</Engine><EngineVersion>%s</EngineVersion><Status>%s</Status><Endpoint>%s</Endpoint><ReaderEndpoint>%s</ReaderEndpoint><Port>%d</Port><MasterUsername>%s</MasterUsername><DatabaseName>%s</DatabaseName><StorageEncrypted>%v</StorageEncrypted><BackupRetentionPeriod>%d</BackupRetentionPeriod><IAMDatabaseAuthenticationEnabled>%v</IAMDatabaseAuthenticationEnabled>%s<ClusterCreateTime>%s</ClusterCreateTime></DBCluster>`,
		xmlEsc(cl.DBClusterIdentifier), xmlEsc(cl.DBClusterArn), xmlEsc(cl.Engine), xmlEsc(cl.EngineVersion), xmlEsc(cl.Status), xmlEsc(cl.Endpoint), xmlEsc(cl.ReaderEndpoint), cl.Port, xmlEsc(cl.MasterUsername), xmlEsc(cl.DatabaseName), cl.StorageEncrypted, cl.BackupRetentionPeriod, cl.IAMDatabaseAuthenticationEnabled, mem.String(), xmlEsc(cl.CreatedAt))
}

func renderDBSnapshotXML(sn *DBSnapshot) string {
	return fmt.Sprintf(`<DBSnapshot><DBSnapshotIdentifier>%s</DBSnapshotIdentifier><DBSnapshotArn>%s</DBSnapshotArn><DBInstanceIdentifier>%s</DBInstanceIdentifier><Engine>%s</Engine><EngineVersion>%s</EngineVersion><Status>%s</Status><AllocatedStorage>%d</AllocatedStorage><Encrypted>%v</Encrypted><Port>%d</Port><MasterUsername>%s</MasterUsername><SnapshotCreateTime>%s</SnapshotCreateTime></DBSnapshot>`,
		xmlEsc(sn.DBSnapshotIdentifier), xmlEsc(sn.DBSnapshotArn), xmlEsc(sn.DBInstanceIdentifier), xmlEsc(sn.Engine), xmlEsc(sn.EngineVersion), xmlEsc(sn.Status), sn.AllocatedStorage, sn.Encrypted, sn.Port, xmlEsc(sn.MasterUsername), xmlEsc(sn.SnapshotCreateTime))
}

func renderDBSubnetGroupXML(sg *DBSubnetGroup) string {
	var subs strings.Builder
	subs.WriteString("<Subnets>")
	for _, id := range sg.SubnetIds {
		fmt.Fprintf(&subs, `<Subnet><SubnetIdentifier>%s</SubnetIdentifier></Subnet>`, xmlEsc(id))
	}
	subs.WriteString("</Subnets>")
	return fmt.Sprintf(`<DBSubnetGroup><DBSubnetGroupName>%s</DBSubnetGroupName><DBSubnetGroupArn>%s</DBSubnetGroupArn><DBSubnetGroupDescription>%s</DBSubnetGroupDescription><VpcId>%s</VpcId><SubnetGroupStatus>%s</SubnetGroupStatus>%s</DBSubnetGroup>`,
		xmlEsc(sg.DBSubnetGroupName), xmlEsc(sg.DBSubnetGroupArn), xmlEsc(sg.DBSubnetGroupDescription), xmlEsc(sg.VpcId), xmlEsc(sg.SubnetGroupStatus), subs.String())
}

func renderDBParamGroupXML(pg *DBParameterGroup) string {
	return fmt.Sprintf(`<DBParameterGroup><DBParameterGroupName>%s</DBParameterGroupName><DBParameterGroupArn>%s</DBParameterGroupArn><DBParameterGroupFamily>%s</DBParameterGroupFamily><Description>%s</Description></DBParameterGroup>`,
		xmlEsc(pg.DBParameterGroupName), xmlEsc(pg.DBParameterGroupArn), xmlEsc(pg.DBParameterGroupFamily), xmlEsc(pg.Description))
}

func renderDBProxyXML(pr *DBProxy) string {
	return fmt.Sprintf(`<DBProxy><DBProxyName>%s</DBProxyName><DBProxyArn>%s</DBProxyArn><EngineFamily>%s</EngineFamily><Endpoint>%s</Endpoint><RoleArn>%s</RoleArn><VpcId>%s</VpcId><RequireTLS>%v</RequireTLS><Status>%s</Status><CreatedDate>%s</CreatedDate></DBProxy>`,
		xmlEsc(pr.DBProxyName), xmlEsc(pr.DBProxyArn), xmlEsc(pr.EngineFamily), xmlEsc(pr.Endpoint), xmlEsc(pr.RoleArn), xmlEsc(pr.VpcId), pr.RequireTLS, xmlEsc(pr.Status), xmlEsc(pr.CreatedAt))
}
