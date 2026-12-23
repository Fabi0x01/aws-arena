package extraservices

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindNeptuneCluster     = "neptune_cluster"
	kindNeptuneInstance    = "neptune_instance"
	kindNeptuneSnapshot    = "neptune_snapshot"
	kindNeptuneSubnetGroup = "neptune_subnet_group"
	kindNeptuneTags        = "neptune_tags"
)

type neptuneCluster struct {
	ID             string   `json:"id"`
	Arn            string   `json:"arn"`
	Engine         string   `json:"engine"`
	EngineVersion  string   `json:"engine_version"`
	Status         string   `json:"status"`
	Endpoint       string   `json:"endpoint"`
	ReaderEndpoint string   `json:"reader_endpoint"`
	Port           int      `json:"port"`
	DBSubnetGroup  string   `json:"db_subnet_group,omitempty"`
	IAMAuthEnabled bool     `json:"iam_auth_enabled"`
	StorageEncrypt bool     `json:"storage_encrypted"`
	Members        []string `json:"members,omitempty"`
	CreatedAt      string   `json:"created_at"`
}

type neptuneInstance struct {
	ID            string `json:"id"`
	Arn           string `json:"arn"`
	ClusterID     string `json:"cluster_id"`
	InstanceClass string `json:"instance_class"`
	Engine        string `json:"engine"`
	EngineVersion string `json:"engine_version"`
	Status        string `json:"status"`
	Endpoint      string `json:"endpoint"`
	Port          int    `json:"port"`
	AZ            string `json:"az,omitempty"`
	CreatedAt     string `json:"created_at"`
}

type neptuneSnapshot struct {
	ID            string `json:"id"`
	Arn           string `json:"arn"`
	ClusterID     string `json:"cluster_id"`
	Engine        string `json:"engine"`
	EngineVersion string `json:"engine_version"`
	Status        string `json:"status"`
	Port          int    `json:"port"`
	CreatedAt     string `json:"created_at"`
}

type neptuneSubnetGroup struct {
	Name        string   `json:"name"`
	Arn         string   `json:"arn"`
	Description string   `json:"description"`
	VpcID       string   `json:"vpc_id,omitempty"`
	Subnets     []string `json:"subnets,omitempty"`
	Status      string   `json:"status"`
}

func nxmlEsc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func writeNeptuneXML(w http.ResponseWriter, status int, action, inner string) {
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><%sResponse xmlns="http://rds.amazonaws.com/doc/2014-10-31/"><%sResult>%s</%sResult><ResponseMetadata><RequestId>req-neptune</RequestId></ResponseMetadata></%sResponse>`, action, action, inner, action, action)
}

func writeNeptuneErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><ErrorResponse xmlns="http://rds.amazonaws.com/doc/2014-10-31/"><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error><RequestId>req-neptune</RequestId></ErrorResponse>`, nxmlEsc(code), nxmlEsc(msg))
}

func parseNList(vals url.Values, prefix string) []string {
	var out []string
	for i := 1; ; i++ {
		v := strings.TrimSpace(vals.Get(fmt.Sprintf("%s%d", prefix, i)))
		if v == "" {
			break
		}
		out = append(out, v)
	}
	return out
}

func renderNeptuneCluster(cl neptuneCluster) string {
	var mem strings.Builder
	mem.WriteString("<DBClusterMembers>")
	for i, m := range cl.Members {
		fmt.Fprintf(&mem, `<DBClusterMember><DBInstanceIdentifier>%s</DBInstanceIdentifier><IsClusterWriter>%v</IsClusterWriter></DBClusterMember>`, nxmlEsc(m), i == 0)
	}
	mem.WriteString("</DBClusterMembers>")
	return fmt.Sprintf(`<DBCluster><DBClusterIdentifier>%s</DBClusterIdentifier><DBClusterArn>%s</DBClusterArn><Engine>%s</Engine><EngineVersion>%s</EngineVersion><Status>%s</Status><Endpoint>%s</Endpoint><ReaderEndpoint>%s</ReaderEndpoint><Port>%d</Port><DBSubnetGroup>%s</DBSubnetGroup><IAMDatabaseAuthenticationEnabled>%v</IAMDatabaseAuthenticationEnabled><StorageEncrypted>%v</StorageEncrypted>%s<ClusterCreateTime>%s</ClusterCreateTime></DBCluster>`,
		nxmlEsc(cl.ID), nxmlEsc(cl.Arn), nxmlEsc(cl.Engine), nxmlEsc(cl.EngineVersion), nxmlEsc(cl.Status),
		nxmlEsc(cl.Endpoint), nxmlEsc(cl.ReaderEndpoint), cl.Port, nxmlEsc(cl.DBSubnetGroup),
		cl.IAMAuthEnabled, cl.StorageEncrypt, mem.String(), nxmlEsc(cl.CreatedAt))
}

func renderNeptuneInstance(in neptuneInstance) string {
	return fmt.Sprintf(`<DBInstance><DBInstanceIdentifier>%s</DBInstanceIdentifier><DBInstanceArn>%s</DBInstanceArn><DBClusterIdentifier>%s</DBClusterIdentifier><DBInstanceClass>%s</DBInstanceClass><Engine>%s</Engine><EngineVersion>%s</EngineVersion><DBInstanceStatus>%s</DBInstanceStatus><Endpoint><Address>%s</Address><Port>%d</Port></Endpoint><AvailabilityZone>%s</AvailabilityZone><InstanceCreateTime>%s</InstanceCreateTime></DBInstance>`,
		nxmlEsc(in.ID), nxmlEsc(in.Arn), nxmlEsc(in.ClusterID), nxmlEsc(in.InstanceClass),
		nxmlEsc(in.Engine), nxmlEsc(in.EngineVersion), nxmlEsc(in.Status), nxmlEsc(in.Endpoint), in.Port,
		nxmlEsc(in.AZ), nxmlEsc(in.CreatedAt))
}

func renderNeptuneSnapshot(sn neptuneSnapshot) string {
	return fmt.Sprintf(`<DBClusterSnapshot><DBClusterSnapshotIdentifier>%s</DBClusterSnapshotIdentifier><DBClusterSnapshotArn>%s</DBClusterSnapshotArn><DBClusterIdentifier>%s</DBClusterIdentifier><Engine>%s</Engine><EngineVersion>%s</EngineVersion><Status>%s</Status><Port>%d</Port><SnapshotCreateTime>%s</SnapshotCreateTime></DBClusterSnapshot>`,
		nxmlEsc(sn.ID), nxmlEsc(sn.Arn), nxmlEsc(sn.ClusterID), nxmlEsc(sn.Engine), nxmlEsc(sn.EngineVersion), nxmlEsc(sn.Status), sn.Port, nxmlEsc(sn.CreatedAt))
}

func renderNeptuneSubnetGroup(sg neptuneSubnetGroup) string {
	var subs strings.Builder
	subs.WriteString("<Subnets>")
	for _, id := range sg.Subnets {
		fmt.Fprintf(&subs, `<Subnet><SubnetIdentifier>%s</SubnetIdentifier></Subnet>`, nxmlEsc(id))
	}
	subs.WriteString("</Subnets>")
	return fmt.Sprintf(`<DBSubnetGroup><DBSubnetGroupName>%s</DBSubnetGroupName><DBSubnetGroupArn>%s</DBSubnetGroupArn><DBSubnetGroupDescription>%s</DBSubnetGroupDescription><VpcId>%s</VpcId><SubnetGroupStatus>%s</SubnetGroupStatus>%s</DBSubnetGroup>`,
		nxmlEsc(sg.Name), nxmlEsc(sg.Arn), nxmlEsc(sg.Description), nxmlEsc(sg.VpcID), nxmlEsc(sg.Status), subs.String())
}

func (s *Service) handleNeptune(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	ctx, sid, acct, reg := r.Context(), c.SessionID, c.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	vals, _ := url.ParseQuery(string(p.RawBody))
	for k, vs := range r.URL.Query() {
		if _, exists := vals[k]; !exists {
			vals[k] = vs
		}
	}
	now := time.Now().UTC().Format(time.RFC3339)

	switch p.Operation {
	case "CreateDBCluster":
		id := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		if id == "" {
			writeNeptuneErr(w, http.StatusBadRequest, "InvalidParameterValue", "DBClusterIdentifier is required")
			return true
		}
		ver := strings.TrimSpace(vals.Get("EngineVersion"))
		if ver == "" {
			ver = "1.3.2.1"
		}
		port, _ := strconv.Atoi(vals.Get("Port"))
		if port <= 0 {
			port = 8182
		}
		cl := neptuneCluster{
			ID:             id,
			Arn:            fmt.Sprintf("arn:aws:rds:%s:%s:cluster:%s", reg, acct, id),
			Engine:         "neptune",
			EngineVersion:  ver,
			Status:         "available",
			Endpoint:       fmt.Sprintf("%s.cluster-%s.%s.neptune.amazonaws.com", id, acct, reg),
			ReaderEndpoint: fmt.Sprintf("%s.cluster-ro-%s.%s.neptune.amazonaws.com", id, acct, reg),
			Port:           port,
			DBSubnetGroup:  vals.Get("DBSubnetGroupName"),
			IAMAuthEnabled: strings.EqualFold(vals.Get("EnableIAMDatabaseAuthentication"), "true"),
			StorageEncrypt: strings.EqualFold(vals.Get("StorageEncrypted"), "true"),
			CreatedAt:      now,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindNeptuneCluster, id, cl)
		writeNeptuneXML(w, http.StatusOK, "CreateDBCluster", renderNeptuneCluster(cl))
		return true

	case "DescribeDBClusters":
		filterID := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		list, _ := ListTyped[neptuneCluster](ctx, s.store, sid, acct, reg, kindNeptuneCluster)
		var b strings.Builder
		b.WriteString("<DBClusters>")
		for _, cl := range list {
			if filterID != "" && cl.ID != filterID {
				continue
			}
			b.WriteString(renderNeptuneCluster(cl))
		}
		b.WriteString("</DBClusters>")
		writeNeptuneXML(w, http.StatusOK, "DescribeDBClusters", b.String())
		return true

	case "ModifyDBCluster":
		id := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		var cl neptuneCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindNeptuneCluster, id, &cl); !ok {
			writeNeptuneErr(w, http.StatusNotFound, "DBClusterNotFoundFault", "DBCluster "+id+" not found.")
			return true
		}
		if ver := strings.TrimSpace(vals.Get("EngineVersion")); ver != "" {
			cl.EngineVersion = ver
		}
		if iamAuth := strings.TrimSpace(vals.Get("EnableIAMDatabaseAuthentication")); iamAuth != "" {
			cl.IAMAuthEnabled = strings.EqualFold(iamAuth, "true")
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindNeptuneCluster, id, cl)
		writeNeptuneXML(w, http.StatusOK, "ModifyDBCluster", renderNeptuneCluster(cl))
		return true

	case "FailoverDBCluster":
		id := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		var cl neptuneCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindNeptuneCluster, id, &cl); !ok {
			writeNeptuneErr(w, http.StatusNotFound, "DBClusterNotFoundFault", "DBCluster "+id+" not found.")
			return true
		}
		if len(cl.Members) > 1 {
			cl.Members[0], cl.Members[1] = cl.Members[1], cl.Members[0]
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindNeptuneCluster, id, cl)
		writeNeptuneXML(w, http.StatusOK, "FailoverDBCluster", renderNeptuneCluster(cl))
		return true

	case "DeleteDBCluster":
		id := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		var cl neptuneCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindNeptuneCluster, id, &cl); !ok {
			writeNeptuneErr(w, http.StatusNotFound, "DBClusterNotFoundFault", "DBCluster "+id+" not found.")
			return true
		}
		cl.Status = "deleting"
		_ = s.store.Delete(ctx, sid, acct, reg, kindNeptuneCluster, id)
		writeNeptuneXML(w, http.StatusOK, "DeleteDBCluster", renderNeptuneCluster(cl))
		return true

	case "CreateDBInstance":
		id := strings.TrimSpace(vals.Get("DBInstanceIdentifier"))
		clID := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		cls := strings.TrimSpace(vals.Get("DBInstanceClass"))
		if cls == "" {
			cls = "db.t3.medium"
		}
		in := neptuneInstance{
			ID:            id,
			Arn:           fmt.Sprintf("arn:aws:rds:%s:%s:db:%s", reg, acct, id),
			ClusterID:     clID,
			InstanceClass: cls,
			Engine:        "neptune",
			EngineVersion: "1.3.2.1",
			Status:        "available",
			Endpoint:      fmt.Sprintf("%s.%s.%s.neptune.amazonaws.com", id, acct, reg),
			Port:          8182,
			AZ:            reg + "a",
			CreatedAt:     now,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindNeptuneInstance, id, in)
		if clID != "" {
			var cl neptuneCluster
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindNeptuneCluster, clID, &cl); ok {
				cl.Members = append(cl.Members, id)
				_ = s.store.Put(ctx, sid, acct, reg, kindNeptuneCluster, clID, cl)
			}
		}
		writeNeptuneXML(w, http.StatusOK, "CreateDBInstance", renderNeptuneInstance(in))
		return true

	case "DescribeDBInstances":
		filterID := strings.TrimSpace(vals.Get("DBInstanceIdentifier"))
		list, _ := ListTyped[neptuneInstance](ctx, s.store, sid, acct, reg, kindNeptuneInstance)
		var b strings.Builder
		b.WriteString("<DBInstances>")
		for _, in := range list {
			if filterID != "" && in.ID != filterID {
				continue
			}
			b.WriteString(renderNeptuneInstance(in))
		}
		b.WriteString("</DBInstances>")
		writeNeptuneXML(w, http.StatusOK, "DescribeDBInstances", b.String())
		return true

	case "DeleteDBInstance":
		id := strings.TrimSpace(vals.Get("DBInstanceIdentifier"))
		var in neptuneInstance
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindNeptuneInstance, id, &in); !ok {
			writeNeptuneErr(w, http.StatusNotFound, "DBInstanceNotFound", "DBInstance "+id+" not found.")
			return true
		}
		in.Status = "deleting"
		_ = s.store.Delete(ctx, sid, acct, reg, kindNeptuneInstance, id)
		writeNeptuneXML(w, http.StatusOK, "DeleteDBInstance", renderNeptuneInstance(in))
		return true

	case "CreateDBClusterSnapshot":
		snID := strings.TrimSpace(vals.Get("DBClusterSnapshotIdentifier"))
		clID := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		sn := neptuneSnapshot{
			ID:            snID,
			Arn:           fmt.Sprintf("arn:aws:rds:%s:%s:cluster-snapshot:%s", reg, acct, snID),
			ClusterID:     clID,
			Engine:        "neptune",
			EngineVersion: "1.3.2.1",
			Status:        "available",
			Port:          8182,
			CreatedAt:     now,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindNeptuneSnapshot, snID, sn)
		writeNeptuneXML(w, http.StatusOK, "CreateDBClusterSnapshot", renderNeptuneSnapshot(sn))
		return true

	case "DescribeDBClusterSnapshots":
		list, _ := ListTyped[neptuneSnapshot](ctx, s.store, sid, acct, reg, kindNeptuneSnapshot)
		var b strings.Builder
		b.WriteString("<DBClusterSnapshots>")
		for _, sn := range list {
			b.WriteString(renderNeptuneSnapshot(sn))
		}
		b.WriteString("</DBClusterSnapshots>")
		writeNeptuneXML(w, http.StatusOK, "DescribeDBClusterSnapshots", b.String())
		return true

	case "DeleteDBClusterSnapshot":
		snID := strings.TrimSpace(vals.Get("DBClusterSnapshotIdentifier"))
		var sn neptuneSnapshot
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindNeptuneSnapshot, snID, &sn); !ok {
			writeNeptuneErr(w, http.StatusNotFound, "DBClusterSnapshotNotFoundFault", "Snapshot not found")
			return true
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindNeptuneSnapshot, snID)
		writeNeptuneXML(w, http.StatusOK, "DeleteDBClusterSnapshot", renderNeptuneSnapshot(sn))
		return true

	case "RestoreDBClusterFromSnapshot":
		clID := strings.TrimSpace(vals.Get("DBClusterIdentifier"))
		cl := neptuneCluster{
			ID:             clID,
			Arn:            fmt.Sprintf("arn:aws:rds:%s:%s:cluster:%s", reg, acct, clID),
			Engine:         "neptune",
			EngineVersion:  "1.3.2.1",
			Status:         "available",
			Endpoint:       fmt.Sprintf("%s.cluster-%s.%s.neptune.amazonaws.com", clID, acct, reg),
			ReaderEndpoint: fmt.Sprintf("%s.cluster-ro-%s.%s.neptune.amazonaws.com", clID, acct, reg),
			Port:           8182,
			CreatedAt:      now,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindNeptuneCluster, clID, cl)
		writeNeptuneXML(w, http.StatusOK, "RestoreDBClusterFromSnapshot", renderNeptuneCluster(cl))
		return true

	case "CreateDBSubnetGroup":
		name := strings.TrimSpace(vals.Get("DBSubnetGroupName"))
		sg := neptuneSubnetGroup{
			Name:        name,
			Arn:         fmt.Sprintf("arn:aws:rds:%s:%s:subgrp:%s", reg, acct, name),
			Description: vals.Get("DBSubnetGroupDescription"),
			Subnets:     parseNList(vals, "SubnetIds.member."),
			Status:      "Complete",
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindNeptuneSubnetGroup, name, sg)
		writeNeptuneXML(w, http.StatusOK, "CreateDBSubnetGroup", renderNeptuneSubnetGroup(sg))
		return true

	case "DescribeDBSubnetGroups":
		list, _ := ListTyped[neptuneSubnetGroup](ctx, s.store, sid, acct, reg, kindNeptuneSubnetGroup)
		var b strings.Builder
		b.WriteString("<DBSubnetGroups>")
		for _, sg := range list {
			b.WriteString(renderNeptuneSubnetGroup(sg))
		}
		b.WriteString("</DBSubnetGroups>")
		writeNeptuneXML(w, http.StatusOK, "DescribeDBSubnetGroups", b.String())
		return true

	case "DeleteDBSubnetGroup":
		_ = s.store.Delete(ctx, sid, acct, reg, kindNeptuneSubnetGroup, strings.TrimSpace(vals.Get("DBSubnetGroupName")))
		writeNeptuneXML(w, http.StatusOK, "DeleteDBSubnetGroup", "")
		return true

	case "AddTagsToResource":
		arn := vals.Get("ResourceName")
		tags := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindNeptuneTags, arn, &tags)
		for i := 1; ; i++ {
			k := vals.Get(fmt.Sprintf("Tags.member.%d.Key", i))
			if k == "" {
				break
			}
			tags[k] = vals.Get(fmt.Sprintf("Tags.member.%d.Value", i))
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindNeptuneTags, arn, tags)
		writeNeptuneXML(w, http.StatusOK, "AddTagsToResource", "")
		return true

	case "RemoveTagsFromResource":
		arn := vals.Get("ResourceName")
		tags := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindNeptuneTags, arn, &tags)
		for _, k := range parseNList(vals, "TagKeys.member.") {
			delete(tags, k)
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindNeptuneTags, arn, tags)
		writeNeptuneXML(w, http.StatusOK, "RemoveTagsFromResource", "")
		return true

	case "ListTagsForResource":
		arn := vals.Get("ResourceName")
		tags := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindNeptuneTags, arn, &tags)
		var b strings.Builder
		b.WriteString("<TagList>")
		for k, v := range tags {
			fmt.Fprintf(&b, `<Tag><Key>%s</Key><Value>%s</Value></Tag>`, nxmlEsc(k), nxmlEsc(v))
		}
		b.WriteString("</TagList>")
		writeNeptuneXML(w, http.StatusOK, "ListTagsForResource", b.String())
		return true
	}
	return false
}
