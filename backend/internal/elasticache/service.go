package elasticache

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const ecXMLNS = "http://elasticache.amazonaws.com/doc/2015-02-02/"

type Service struct {
	store    *Store
	docker   dockerctl.Client
	ec2Store *ec2cp.Store
	rec      *reconciler.Reconciler
	onChange func(sid string)
}

func NewService(d *db.Store, docker dockerctl.Client, ec2Store *ec2cp.Store, rec *reconciler.Reconciler) *Service {
	return &Service{store: NewStore(d), docker: docker, ec2Store: ec2Store, rec: rec}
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
	_, _ = fmt.Fprintf(w, `<%sResponse xmlns="%s"><%sResult>%s</%sResult><ResponseMetadata><RequestId>req-%d</RequestId></ResponseMetadata></%sResponse>`, op, ecXMLNS, op, inner, op, time.Now().UnixNano(), op)
}

func writeErr(w http.ResponseWriter, code int, errCode, msg string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(code)
	_, _ = fmt.Fprintf(w, `<ErrorResponse xmlns="%s"><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error><RequestId>req-%d</RequestId></ErrorResponse>`, ecXMLNS, xmlEsc(errCode), xmlEsc(msg), time.Now().UnixNano())
}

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
	if parsed.Service == "memorydb" {
		return s.handleMemoryDB(w, r, parsed, caller)
	}
	ctx := r.Context()
	sid, acct, reg := caller.SessionID, caller.AccountID, parsed.Region
	if reg == "" {
		reg = "us-east-1"
	}
	vals := parseForm(r, parsed.RawBody)

	switch parsed.Operation {
	case "CreateCacheCluster":
		id := strings.TrimSpace(vals.Get("CacheClusterId"))
		engine := strings.ToLower(strings.TrimSpace(vals.Get("Engine")))
		if engine == "" {
			engine = "valkey"
		}
		if id == "" {
			writeErr(w, http.StatusBadRequest, "InvalidParameterValue", "CacheClusterId required")
			return true
		}
		port := intVal(vals.Get("Port"), defaultPort(engine))
		cc := &CacheCluster{
			CacheClusterId:       id,
			ARN:                  fmt.Sprintf("arn:aws:elasticache:%s:%s:cluster:%s", reg, acct, id),
			Engine:               engine,
			EngineVersion:        vals.Get("EngineVersion"),
			CacheNodeType:        vals.Get("CacheNodeType"),
			CacheClusterStatus:   "available",
			NumCacheNodes:        intVal(vals.Get("NumCacheNodes"), 1),
			Port:                 port,
			EndpointAddress:      fmt.Sprintf("%s.%s.%s.cache.amazonaws.com", id, acct, reg),
			CacheSubnetGroupName: vals.Get("CacheSubnetGroupName"),
			SecurityGroupIds:     parseList(vals, "SecurityGroupIds.member."),
			CacheParameterGroup:  vals.Get("CacheParameterGroupName"),
			AuthToken:            vals.Get("AuthToken"),
			CreatedAt:            time.Now().UTC().Format(time.RFC3339),
			AccountID:            acct,
			Region:               reg,
		}
		if cc.CacheNodeType == "" {
			cc.CacheNodeType = "cache.t3.micro"
		}
		if cc.EngineVersion == "" {
			if engine == "memcached" {
				cc.EngineVersion = "1.6.22"
			} else {
				cc.EngineVersion = "7.2"
			}
		}
		if err := s.startClusterContainer(ctx, sid, acct, reg, cc); err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		if snapName := strings.TrimSpace(vals.Get("SnapshotName")); snapName != "" && s.docker != nil && cc.ContainerID != "" && !strings.EqualFold(cc.Engine, "memcached") {
			var sn Snapshot
			if ok, _ := s.store.Get(ctx, sid, acct, reg, "snapshot", snapName, &sn); ok && strings.TrimSpace(sn.SnapshotDataBase64) != "" {
				_, _, _, _ = s.docker.Exec(ctx, cc.ContainerID, []string{
					"sh", "-c",
					fmt.Sprintf("printf '%%s' %q | base64 -d > /data/dump.rdb", strings.TrimSpace(sn.SnapshotDataBase64)),
				})
			}
		}
		_ = s.store.Put(ctx, sid, acct, reg, "cluster", id, cc)
		s.notify(sid)
		writeXML(w, http.StatusOK, "CreateCacheCluster", renderClusterXML(cc))
		return true

	case "DescribeCacheClusters":
		id := strings.TrimSpace(vals.Get("CacheClusterId"))
		var list []*CacheCluster
		if id != "" {
			var cc CacheCluster
			if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", id, &cc); !ok {
				writeErr(w, http.StatusNotFound, "CacheClusterNotFound", "CacheCluster "+id+" not found.")
				return true
			}
			list = []*CacheCluster{&cc}
		} else {
			raws, _ := s.store.ListRaw(ctx, sid, acct, reg, "cluster")
			for _, raw := range raws {
				var cc CacheCluster
				if json.Unmarshal([]byte(raw), &cc) == nil {
					cp := cc
					list = append(list, &cp)
				}
			}
		}
		var b strings.Builder
		b.WriteString("<CacheClusters>")
		for _, cc := range list {
			b.WriteString(renderClusterXML(cc))
		}
		b.WriteString("</CacheClusters>")
		writeXML(w, http.StatusOK, "DescribeCacheClusters", b.String())
		return true

	case "ModifyCacheCluster":
		id := strings.TrimSpace(vals.Get("CacheClusterId"))
		var cc CacheCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", id, &cc); !ok {
			writeErr(w, http.StatusNotFound, "CacheClusterNotFound", "CacheCluster "+id+" not found.")
			return true
		}
		if n := vals.Get("NumCacheNodes"); n != "" {
			cc.NumCacheNodes = intVal(n, cc.NumCacheNodes)
		}
		sgChanged := false
		if sgs := parseList(vals, "SecurityGroupIds.member."); len(sgs) > 0 {
			cc.SecurityGroupIds = sgs
			sgChanged = true
		}
		_ = s.store.Put(ctx, sid, acct, reg, "cluster", id, &cc)
		if sgChanged && s.rec != nil && cc.ContainerID != "" && cc.SubnetId != "" && s.ec2Store != nil {
			var sub ec2cp.Subnet
			if ok, _ := s.ec2Store.Get(ctx, sid, "subnet", cc.SubnetId, &sub); ok && sub.RouterIP != "" {
				_ = s.rec.ApplyECSTaskSecurityGroups(ctx, sid, acct, cc.ContainerID, sub.RouterIP, cc.SecurityGroupIds, nil)
			}
		}
		s.notify(sid)
		writeXML(w, http.StatusOK, "ModifyCacheCluster", renderClusterXML(&cc))
		return true

	case "RebootCacheCluster":
		id := strings.TrimSpace(vals.Get("CacheClusterId"))
		var cc CacheCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", id, &cc); !ok {
			writeErr(w, http.StatusNotFound, "CacheClusterNotFound", "CacheCluster "+id+" not found.")
			return true
		}
		if s.docker != nil && cc.ContainerID != "" {
			_ = s.docker.StopContainer(ctx, cc.ContainerID)
			_ = s.docker.StartContainer(ctx, cc.ContainerID)
		}
		writeXML(w, http.StatusOK, "RebootCacheCluster", renderClusterXML(&cc))
		return true

	case "DeleteCacheCluster":
		id := strings.TrimSpace(vals.Get("CacheClusterId"))
		var cc CacheCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", id, &cc); !ok {
			writeErr(w, http.StatusNotFound, "CacheClusterNotFound", "CacheCluster "+id+" not found.")
			return true
		}
		if s.docker != nil && cc.ContainerID != "" {
			_ = s.docker.StopRemoveContainer(ctx, cc.ContainerID)
		}
		cc.CacheClusterStatus = "deleting"
		_ = s.store.Delete(ctx, sid, acct, reg, "cluster", id)
		s.notify(sid)
		writeXML(w, http.StatusOK, "DeleteCacheCluster", renderClusterXML(&cc))
		return true

	case "CreateReplicationGroup":
		id := strings.TrimSpace(vals.Get("ReplicationGroupId"))
		engine := strings.ToLower(strings.TrimSpace(vals.Get("Engine")))
		if engine == "" {
			engine = "valkey"
		}
		numClusters := intVal(vals.Get("NumCacheClusters"), 2)
		if numClusters < 1 {
			numClusters = 1
		}
		port := intVal(vals.Get("Port"), defaultPort(engine))
		var members []string
		vpcID := ""
		primaryIP := ""
		for i := 1; i <= numClusters; i++ {
			mid := fmt.Sprintf("%s-%03d", id, i)
			cc := &CacheCluster{
				CacheClusterId:       mid,
				ARN:                  fmt.Sprintf("arn:aws:elasticache:%s:%s:cluster:%s", reg, acct, mid),
				Engine:               engine,
				EngineVersion:        "7.2",
				CacheNodeType:        vals.Get("CacheNodeType"),
				CacheClusterStatus:   "available",
				NumCacheNodes:        1,
				Port:                 port,
				EndpointAddress:      fmt.Sprintf("%s.%s.%s.cache.amazonaws.com", mid, acct, reg),
				CacheSubnetGroupName: vals.Get("CacheSubnetGroupName"),
				SecurityGroupIds:     parseList(vals, "SecurityGroupIds.member."),
				AuthToken:            vals.Get("AuthToken"),
				ReplicationGroupId:   id,
				CreatedAt:            time.Now().UTC().Format(time.RFC3339),
				AccountID:            acct,
				Region:               reg,
			}
			if i >= 2 && primaryIP != "" {
				cc.ReplicaOfIP = primaryIP
				cc.ReplicaOfPort = port
			}
			if cc.CacheNodeType == "" {
				cc.CacheNodeType = "cache.t3.micro"
			}
			_ = s.startClusterContainer(ctx, sid, acct, reg, cc)
			if i == 1 && cc.PrivateIP != "" {
				primaryIP = cc.PrivateIP
			}
			if vpcID == "" {
				vpcID = cc.VpcId
			}
			_ = s.store.Put(ctx, sid, acct, reg, "cluster", mid, cc)
			members = append(members, mid)
		}
		rg := &ReplicationGroup{
			ReplicationGroupId: id,
			ARN:                fmt.Sprintf("arn:aws:elasticache:%s:%s:replicationgroup:%s", reg, acct, id),
			Description:        vals.Get("ReplicationGroupDescription"),
			Status:             "available",
			Engine:             engine,
			Port:               port,
			PrimaryEndpoint:    fmt.Sprintf("%s.%s.%s.cache.amazonaws.com", id, acct, reg),
			ReaderEndpoint:     fmt.Sprintf("%s-ro.%s.%s.cache.amazonaws.com", id, acct, reg),
			MemberClusters:     members,
			VpcId:              vpcID,
			AccountID:          acct,
			Region:             reg,
			CreatedAt:          time.Now().UTC().Format(time.RFC3339),
		}
		_ = s.store.Put(ctx, sid, acct, reg, "replication_group", id, rg)
		s.notify(sid)
		writeXML(w, http.StatusOK, "CreateReplicationGroup", renderRepGroupXML(rg))
		return true

	case "DescribeReplicationGroups":
		id := strings.TrimSpace(vals.Get("ReplicationGroupId"))
		var list []*ReplicationGroup
		if id != "" {
			var rg ReplicationGroup
			if ok, _ := s.store.Get(ctx, sid, acct, reg, "replication_group", id, &rg); !ok {
				writeErr(w, http.StatusNotFound, "ReplicationGroupNotFoundFault", "ReplicationGroup "+id+" not found.")
				return true
			}
			list = []*ReplicationGroup{&rg}
		} else {
			raws, _ := s.store.ListRaw(ctx, sid, acct, reg, "replication_group")
			for _, raw := range raws {
				var rg ReplicationGroup
				if json.Unmarshal([]byte(raw), &rg) == nil {
					cp := rg
					list = append(list, &cp)
				}
			}
		}
		var b strings.Builder
		b.WriteString("<ReplicationGroupsList>")
		for _, rg := range list {
			b.WriteString(renderRepGroupXML(rg))
		}
		b.WriteString("</ReplicationGroupsList>")
		writeXML(w, http.StatusOK, "DescribeReplicationGroups", b.String())
		return true

	case "ModifyReplicationGroup":
		id := strings.TrimSpace(vals.Get("ReplicationGroupId"))
		var rg ReplicationGroup
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "replication_group", id, &rg); !ok {
			writeErr(w, http.StatusNotFound, "ReplicationGroupNotFoundFault", "ReplicationGroup "+id+" not found.")
			return true
		}
		if d := vals.Get("ReplicationGroupDescription"); d != "" {
			rg.Description = d
		}
		_ = s.store.Put(ctx, sid, acct, reg, "replication_group", id, &rg)
		writeXML(w, http.StatusOK, "ModifyReplicationGroup", renderRepGroupXML(&rg))
		return true

	case "TestFailover":
		id := strings.TrimSpace(vals.Get("ReplicationGroupId"))
		var rg ReplicationGroup
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "replication_group", id, &rg); !ok {
			writeErr(w, http.StatusNotFound, "ReplicationGroupNotFoundFault", "ReplicationGroup "+id+" not found.")
			return true
		}
		if len(rg.MemberClusters) >= 2 {
			rg.MemberClusters[0], rg.MemberClusters[1] = rg.MemberClusters[1], rg.MemberClusters[0]
			var newPrimary, oldPrimary CacheCluster
			okNew, _ := s.store.Get(ctx, sid, acct, reg, "cluster", rg.MemberClusters[0], &newPrimary)
			okOld, _ := s.store.Get(ctx, sid, acct, reg, "cluster", rg.MemberClusters[1], &oldPrimary)
			if s.docker != nil && !strings.EqualFold(rg.Engine, "memcached") {
				cli := "valkey-cli"
				if strings.EqualFold(rg.Engine, "redis") {
					cli = "redis-cli"
				}
				if okNew && newPrimary.ContainerID != "" {
					_, _, _, _ = s.docker.Exec(ctx, newPrimary.ContainerID, []string{cli, "REPLICAOF", "NO", "ONE"})
					newPrimary.ReplicaOfIP = ""
					newPrimary.ReplicaOfPort = 0
					_ = s.store.Put(ctx, sid, acct, reg, "cluster", newPrimary.CacheClusterId, &newPrimary)
				}
				if okOld && oldPrimary.ContainerID != "" && newPrimary.PrivateIP != "" {
					rp := rg.Port
					if rp <= 0 {
						rp = 6379
					}
					_, _, _, _ = s.docker.Exec(ctx, oldPrimary.ContainerID, []string{cli, "REPLICAOF", newPrimary.PrivateIP, fmt.Sprintf("%d", rp)})
					oldPrimary.ReplicaOfIP = newPrimary.PrivateIP
					oldPrimary.ReplicaOfPort = rp
					_ = s.store.Put(ctx, sid, acct, reg, "cluster", oldPrimary.CacheClusterId, &oldPrimary)
				}
			}
			_ = s.store.Put(ctx, sid, acct, reg, "replication_group", id, &rg)
			s.notify(sid)
		}
		writeXML(w, http.StatusOK, "TestFailover", renderRepGroupXML(&rg))
		return true

	case "DeleteReplicationGroup":
		id := strings.TrimSpace(vals.Get("ReplicationGroupId"))
		var rg ReplicationGroup
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "replication_group", id, &rg); !ok {
			writeErr(w, http.StatusNotFound, "ReplicationGroupNotFoundFault", "ReplicationGroup "+id+" not found.")
			return true
		}
		for _, mid := range rg.MemberClusters {
			var cc CacheCluster
			if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", mid, &cc); ok {
				if s.docker != nil && cc.ContainerID != "" {
					_ = s.docker.StopRemoveContainer(ctx, cc.ContainerID)
				}
				_ = s.store.Delete(ctx, sid, acct, reg, "cluster", mid)
			}
		}
		_ = s.store.Delete(ctx, sid, acct, reg, "replication_group", id)
		s.notify(sid)
		writeXML(w, http.StatusOK, "DeleteReplicationGroup", renderRepGroupXML(&rg))
		return true

	case "CreateSnapshot":
		name := strings.TrimSpace(vals.Get("SnapshotName"))
		ccID := strings.TrimSpace(vals.Get("CacheClusterId"))
		engine := "valkey"
		snapB64 := ""
		var cc CacheCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", ccID, &cc); ok {
			engine = cc.Engine
			if s.docker != nil && cc.ContainerID != "" && !strings.EqualFold(engine, "memcached") {
				cli := "valkey-cli"
				if strings.EqualFold(engine, "redis") {
					cli = "redis-cli"
				}
				_, _, _, _ = s.docker.Exec(ctx, cc.ContainerID, []string{cli, "SAVE"})
				if out, _, code, err := s.docker.Exec(ctx, cc.ContainerID, []string{"sh", "-c", "base64 /data/dump.rdb 2>/dev/null || true"}); err == nil && code == 0 {
					snapB64 = strings.TrimSpace(out)
				}
			}
		}
		sn := &Snapshot{
			SnapshotName:       name,
			ARN:                fmt.Sprintf("arn:aws:elasticache:%s:%s:snapshot:%s", reg, acct, name),
			CacheClusterId:     ccID,
			Engine:             engine,
			SnapshotStatus:     "available",
			SnapshotDataBase64: snapB64,
			CreatedAt:          time.Now().UTC().Format(time.RFC3339),
		}
		_ = s.store.Put(ctx, sid, acct, reg, "snapshot", name, sn)
		writeXML(w, http.StatusOK, "CreateSnapshot", fmt.Sprintf(`<Snapshot><SnapshotName>%s</SnapshotName><ARN>%s</ARN><CacheClusterId>%s</CacheClusterId><Engine>%s</Engine><SnapshotStatus>%s</SnapshotStatus></Snapshot>`, xmlEsc(sn.SnapshotName), xmlEsc(sn.ARN), xmlEsc(sn.CacheClusterId), xmlEsc(sn.Engine), xmlEsc(sn.SnapshotStatus)))
		return true

	case "DescribeSnapshots":
		raws, _ := s.store.ListRaw(ctx, sid, acct, reg, "snapshot")
		var b strings.Builder
		b.WriteString("<Snapshots>")
		for _, raw := range raws {
			var sn Snapshot
			if json.Unmarshal([]byte(raw), &sn) == nil {
				fmt.Fprintf(&b, `<Snapshot><SnapshotName>%s</SnapshotName><ARN>%s</ARN><CacheClusterId>%s</CacheClusterId><Engine>%s</Engine><SnapshotStatus>%s</SnapshotStatus></Snapshot>`, xmlEsc(sn.SnapshotName), xmlEsc(sn.ARN), xmlEsc(sn.CacheClusterId), xmlEsc(sn.Engine), xmlEsc(sn.SnapshotStatus))
			}
		}
		b.WriteString("</Snapshots>")
		writeXML(w, http.StatusOK, "DescribeSnapshots", b.String())
		return true

	case "DeleteSnapshot":
		_ = s.store.Delete(ctx, sid, acct, reg, "snapshot", strings.TrimSpace(vals.Get("SnapshotName")))
		writeXML(w, http.StatusOK, "DeleteSnapshot", "")
		return true

	case "CreateCacheSubnetGroup":
		name := strings.TrimSpace(vals.Get("CacheSubnetGroupName"))
		subIDs := parseList(vals, "SubnetIds.member.")
		vpcID := ""
		if s.ec2Store != nil && len(subIDs) > 0 {
			var sub ec2cp.Subnet
			if ok, _ := s.ec2Store.Get(ctx, sid, "subnet", subIDs[0], &sub); ok {
				vpcID = sub.VpcID
			}
		}
		sg := &CacheSubnetGroup{
			CacheSubnetGroupName:        name,
			ARN:                         fmt.Sprintf("arn:aws:elasticache:%s:%s:subnetgroup:%s", reg, acct, name),
			CacheSubnetGroupDescription: vals.Get("CacheSubnetGroupDescription"),
			VpcId:                       vpcID,
			SubnetIds:                   subIDs,
		}
		_ = s.store.Put(ctx, sid, acct, reg, "subnet_group", name, sg)
		writeXML(w, http.StatusOK, "CreateCacheSubnetGroup", renderSubnetGroupXML(sg))
		return true

	case "DescribeCacheSubnetGroups":
		raws, _ := s.store.ListRaw(ctx, sid, acct, reg, "subnet_group")
		var b strings.Builder
		b.WriteString("<CacheSubnetGroups>")
		for _, raw := range raws {
			var sg CacheSubnetGroup
			if json.Unmarshal([]byte(raw), &sg) == nil {
				b.WriteString(renderSubnetGroupXML(&sg))
			}
		}
		b.WriteString("</CacheSubnetGroups>")
		writeXML(w, http.StatusOK, "DescribeCacheSubnetGroups", b.String())
		return true

	case "DeleteCacheSubnetGroup":
		_ = s.store.Delete(ctx, sid, acct, reg, "subnet_group", strings.TrimSpace(vals.Get("CacheSubnetGroupName")))
		writeXML(w, http.StatusOK, "DeleteCacheSubnetGroup", "")
		return true

	case "CreateCacheParameterGroup":
		name := strings.TrimSpace(vals.Get("CacheParameterGroupName"))
		pg := &CacheParameterGroup{
			CacheParameterGroupName:   name,
			ARN:                       fmt.Sprintf("arn:aws:elasticache:%s:%s:parametergroup:%s", reg, acct, name),
			CacheParameterGroupFamily: vals.Get("CacheParameterGroupFamily"),
			Description:               vals.Get("Description"),
		}
		_ = s.store.Put(ctx, sid, acct, reg, "param_group", name, pg)
		writeXML(w, http.StatusOK, "CreateCacheParameterGroup", fmt.Sprintf(`<CacheParameterGroup><CacheParameterGroupName>%s</CacheParameterGroupName><CacheParameterGroupFamily>%s</CacheParameterGroupFamily><Description>%s</Description></CacheParameterGroup>`, xmlEsc(pg.CacheParameterGroupName), xmlEsc(pg.CacheParameterGroupFamily), xmlEsc(pg.Description)))
		return true

	case "DescribeCacheParameterGroups":
		raws, _ := s.store.ListRaw(ctx, sid, acct, reg, "param_group")
		var b strings.Builder
		b.WriteString("<CacheParameterGroups>")
		for _, raw := range raws {
			var pg CacheParameterGroup
			if json.Unmarshal([]byte(raw), &pg) == nil {
				fmt.Fprintf(&b, `<CacheParameterGroup><CacheParameterGroupName>%s</CacheParameterGroupName><CacheParameterGroupFamily>%s</CacheParameterGroupFamily><Description>%s</Description></CacheParameterGroup>`, xmlEsc(pg.CacheParameterGroupName), xmlEsc(pg.CacheParameterGroupFamily), xmlEsc(pg.Description))
			}
		}
		b.WriteString("</CacheParameterGroups>")
		writeXML(w, http.StatusOK, "DescribeCacheParameterGroups", b.String())
		return true

	case "ModifyCacheParameterGroup":
		name := strings.TrimSpace(vals.Get("CacheParameterGroupName"))
		var pg CacheParameterGroup
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "param_group", name, &pg); !ok {
			writeErr(w, http.StatusNotFound, "CacheParameterGroupNotFound", "CacheParameterGroup "+name+" not found.")
			return true
		}
		if pg.Parameters == nil {
			pg.Parameters = map[string]string{}
		}
		updated := map[string]string{}
		for i := 1; i <= 100; i++ {
			pk := strings.TrimSpace(vals.Get(fmt.Sprintf("ParameterNameValues.member.%d.ParameterName", i)))
			if pk == "" {
				continue
			}
			pv := vals.Get(fmt.Sprintf("ParameterNameValues.member.%d.ParameterValue", i))
			pg.Parameters[pk] = pv
			updated[pk] = pv
		}
		_ = s.store.Put(ctx, sid, acct, reg, "param_group", name, &pg)
		if s.docker != nil && len(updated) > 0 {
			if raws, err := s.store.ListRaw(ctx, sid, acct, reg, "cluster"); err == nil {
				for _, raw := range raws {
					var cc CacheCluster
					if json.Unmarshal([]byte(raw), &cc) == nil && cc.CacheParameterGroup == name && cc.ContainerID != "" && !strings.EqualFold(cc.Engine, "memcached") {
						cli := "valkey-cli"
						if strings.EqualFold(cc.Engine, "redis") {
							cli = "redis-cli"
						}
						for pk, pv := range updated {
							_, _, _, _ = s.docker.Exec(ctx, cc.ContainerID, []string{cli, "CONFIG", "SET", pk, pv})
						}
					}
				}
			}
		}
		writeXML(w, http.StatusOK, "ModifyCacheParameterGroup", fmt.Sprintf(`<CacheParameterGroupName>%s</CacheParameterGroupName>`, xmlEsc(pg.CacheParameterGroupName)))
		return true

	case "DeleteCacheParameterGroup":
		_ = s.store.Delete(ctx, sid, acct, reg, "param_group", strings.TrimSpace(vals.Get("CacheParameterGroupName")))
		writeXML(w, http.StatusOK, "DeleteCacheParameterGroup", "")
		return true

	case "AddTagsToResource":
		kind, id := parseECARN(vals.Get("ResourceName"))
		tags := s.store.GetTags(ctx, sid, acct, reg, kind, id)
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
		s.store.SetTags(ctx, sid, acct, reg, kind, id, tags)
		writeXML(w, http.StatusOK, "AddTagsToResource", "")
		return true

	case "RemoveTagsFromResource":
		kind, id := parseECARN(vals.Get("ResourceName"))
		tags := s.store.GetTags(ctx, sid, acct, reg, kind, id)
		for _, tk := range parseList(vals, "TagKeys.member.") {
			delete(tags, tk)
		}
		s.store.SetTags(ctx, sid, acct, reg, kind, id, tags)
		writeXML(w, http.StatusOK, "RemoveTagsFromResource", "")
		return true

	case "ListTagsForResource":
		kind, id := parseECARN(vals.Get("ResourceName"))
		tags := s.store.GetTags(ctx, sid, acct, reg, kind, id)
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

func parseECARN(arn string) (kind, id string) {
	parts := strings.Split(arn, ":")
	if len(parts) < 7 {
		return "cluster", arn
	}
	switch parts[5] {
	case "replicationgroup":
		return "replication_group", parts[6]
	case "snapshot":
		return "snapshot", parts[6]
	default:
		return "cluster", parts[6]
	}
}

func renderClusterXML(cc *CacheCluster) string {
	return fmt.Sprintf(`<CacheCluster><CacheClusterId>%s</CacheClusterId><ARN>%s</ARN><Engine>%s</Engine><EngineVersion>%s</EngineVersion><CacheNodeType>%s</CacheNodeType><CacheClusterStatus>%s</CacheClusterStatus><NumCacheNodes>%d</NumCacheNodes><CacheNodes><CacheNode><CacheNodeId>0001</CacheNodeId><CacheNodeStatus>available</CacheNodeStatus><Endpoint><Address>%s</Address><Port>%d</Port></Endpoint></CacheNode></CacheNodes></CacheCluster>`,
		xmlEsc(cc.CacheClusterId), xmlEsc(cc.ARN), xmlEsc(cc.Engine), xmlEsc(cc.EngineVersion), xmlEsc(cc.CacheNodeType), xmlEsc(cc.CacheClusterStatus), cc.NumCacheNodes, xmlEsc(cc.EndpointAddress), cc.Port)
}

func renderRepGroupXML(rg *ReplicationGroup) string {
	var mem strings.Builder
	mem.WriteString("<MemberClusters>")
	for _, m := range rg.MemberClusters {
		fmt.Fprintf(&mem, `<ClusterId>%s</ClusterId>`, xmlEsc(m))
	}
	mem.WriteString("</MemberClusters>")
	return fmt.Sprintf(`<ReplicationGroup><ReplicationGroupId>%s</ReplicationGroupId><ARN>%s</ARN><Description>%s</Description><Status>%s</Status>%s<NodeGroups><NodeGroup><NodeGroupId>0001</NodeGroupId><PrimaryEndpoint><Address>%s</Address><Port>%d</Port></PrimaryEndpoint><ReaderEndpoint><Address>%s</Address><Port>%d</Port></ReaderEndpoint></NodeGroup></NodeGroups></ReplicationGroup>`,
		xmlEsc(rg.ReplicationGroupId), xmlEsc(rg.ARN), xmlEsc(rg.Description), xmlEsc(rg.Status), mem.String(), xmlEsc(rg.PrimaryEndpoint), rg.Port, xmlEsc(rg.ReaderEndpoint), rg.Port)
}

func renderSubnetGroupXML(sg *CacheSubnetGroup) string {
	return fmt.Sprintf(`<CacheSubnetGroup><CacheSubnetGroupName>%s</CacheSubnetGroupName><ARN>%s</ARN><CacheSubnetGroupDescription>%s</CacheSubnetGroupDescription><VpcId>%s</VpcId></CacheSubnetGroup>`,
		xmlEsc(sg.CacheSubnetGroupName), xmlEsc(sg.ARN), xmlEsc(sg.CacheSubnetGroupDescription), xmlEsc(sg.VpcId))
}
