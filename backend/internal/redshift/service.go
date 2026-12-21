package redshift

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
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

const rsXMLNS = "http://redshift.amazonaws.com/doc/2012-12-01/"

type Service struct {
	store          *Store
	docker         dockerctl.Client
	ec2Store       *ec2cp.Store
	rec            *reconciler.Reconciler
	gw             *gateway.Gateway
	callerProvider func(sid string) *sts.CallerIdentity
	s3Fetcher      func(ctx context.Context, sid, reg, bucket, key string) ([]byte, error)
	s3Putter       func(ctx context.Context, sid, reg, bucket, key string, data []byte) error
	onChange       func(sid string)

	mu       sync.Mutex
	embedDBs map[string]*sql.DB
}

func NewService(d *db.Store, docker dockerctl.Client, ec2Store *ec2cp.Store, rec *reconciler.Reconciler, gw *gateway.Gateway, callerProvider func(sid string) *sts.CallerIdentity) *Service {
	return &Service{
		store:          NewStore(d),
		docker:         docker,
		ec2Store:       ec2Store,
		rec:            rec,
		gw:             gw,
		callerProvider: callerProvider,
		embedDBs:       make(map[string]*sql.DB),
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
	_, _ = fmt.Fprintf(w, `<%sResponse xmlns="%s"><%sResult>%s</%sResult><ResponseMetadata><RequestId>req-%d</RequestId></ResponseMetadata></%sResponse>`, op, rsXMLNS, op, inner, op, time.Now().UnixNano(), op)
}

func writeErr(w http.ResponseWriter, code int, errCode, msg string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(code)
	_, _ = fmt.Fprintf(w, `<ErrorResponse xmlns="%s"><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error><RequestId>req-%d</RequestId></ErrorResponse>`, rsXMLNS, xmlEsc(errCode), xmlEsc(msg), time.Now().UnixNano())
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, parsed *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if parsed == nil || caller == nil {
		return false
	}
	if parsed.Service == "redshift-data" {
		return s.handleDataAPI(w, r, parsed, caller)
	}
	ctx := r.Context()
	sid, acct, reg := caller.SessionID, caller.AccountID, parsed.Region
	if reg == "" {
		reg = "us-east-1"
	}
	vals := parseForm(r, parsed.RawBody)

	switch parsed.Operation {
	case "CreateCluster":
		id := strings.TrimSpace(vals.Get("ClusterIdentifier"))
		if id == "" {
			writeErr(w, http.StatusBadRequest, "InvalidParameterValue", "ClusterIdentifier required")
			return true
		}
		dbName := vals.Get("DBName")
		if dbName == "" {
			dbName = "dev"
		}
		user := vals.Get("MasterUsername")
		if user == "" {
			user = "awsuser"
		}
		nodes, _ := strconv.Atoi(vals.Get("NumberOfNodes"))
		if nodes <= 0 {
			nodes = 1
		}
		nodeType := vals.Get("NodeType")
		if nodeType == "" {
			nodeType = "dc2.large"
		}
		cl := &Cluster{
			ClusterIdentifier:   id,
			ARN:                 fmt.Sprintf("arn:aws:redshift:%s:%s:cluster:%s", reg, acct, id),
			DBName:              dbName,
			MasterUsername:      user,
			MasterUserPassword:  vals.Get("MasterUserPassword"),
			NodeType:            nodeType,
			NumberOfNodes:       nodes,
			ClusterStatus:       "available",
			EndpointAddress:     fmt.Sprintf("%s.%s.%s.redshift.amazonaws.com", id, acct, reg),
			Port:                5439,
			ClusterSubnetGroup:  vals.Get("ClusterSubnetGroupName"),
			VpcSecurityGroupIds: parseList(vals, "VpcSecurityGroupIds.member."),
			CreatedAt:           time.Now().UTC().Format(time.RFC3339),
			AccountID:           acct,
			Region:              reg,
		}
		if err := s.startClusterContainer(ctx, sid, acct, reg, cl); err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		_ = s.store.Put(ctx, sid, acct, reg, "cluster", id, cl)
		s.notify(sid)
		writeXML(w, http.StatusOK, "CreateCluster", renderClusterXML(cl))
		return true

	case "DescribeClusters":
		id := strings.TrimSpace(vals.Get("ClusterIdentifier"))
		var list []*Cluster
		if id != "" {
			var cl Cluster
			if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", id, &cl); !ok {
				writeErr(w, http.StatusNotFound, "ClusterNotFound", "Cluster "+id+" not found.")
				return true
			}
			list = []*Cluster{&cl}
		} else {
			raws, _ := s.store.ListRaw(ctx, sid, acct, reg, "cluster")
			for _, raw := range raws {
				var cl Cluster
				if json.Unmarshal([]byte(raw), &cl) == nil {
					cp := cl
					list = append(list, &cp)
				}
			}
		}
		var b strings.Builder
		b.WriteString("<Clusters>")
		for _, cl := range list {
			b.WriteString(renderClusterXML(cl))
		}
		b.WriteString("</Clusters>")
		writeXML(w, http.StatusOK, "DescribeClusters", b.String())
		return true

	case "ModifyCluster":
		id := strings.TrimSpace(vals.Get("ClusterIdentifier"))
		var cl Cluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", id, &cl); !ok {
			writeErr(w, http.StatusNotFound, "ClusterNotFound", "Cluster "+id+" not found.")
			return true
		}
		if n := vals.Get("NodeType"); n != "" {
			cl.NodeType = n
		}
		if nn, err := strconv.Atoi(vals.Get("NumberOfNodes")); err == nil && nn > 0 {
			cl.NumberOfNodes = nn
		}
		_ = s.store.Put(ctx, sid, acct, reg, "cluster", id, &cl)
		writeXML(w, http.StatusOK, "ModifyCluster", renderClusterXML(&cl))
		return true

	case "PauseCluster":
		id := strings.TrimSpace(vals.Get("ClusterIdentifier"))
		var cl Cluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", id, &cl); !ok {
			writeErr(w, http.StatusNotFound, "ClusterNotFound", "Cluster "+id+" not found.")
			return true
		}
		if s.docker != nil && cl.ContainerID != "" {
			_ = s.docker.StopContainer(ctx, cl.ContainerID)
		}
		cl.ClusterStatus = "paused"
		_ = s.store.Put(ctx, sid, acct, reg, "cluster", id, &cl)
		s.notify(sid)
		writeXML(w, http.StatusOK, "PauseCluster", renderClusterXML(&cl))
		return true

	case "ResumeCluster":
		id := strings.TrimSpace(vals.Get("ClusterIdentifier"))
		var cl Cluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", id, &cl); !ok {
			writeErr(w, http.StatusNotFound, "ClusterNotFound", "Cluster "+id+" not found.")
			return true
		}
		if s.docker != nil && cl.ContainerID != "" {
			_ = s.docker.StartContainer(ctx, cl.ContainerID)
		}
		cl.ClusterStatus = "available"
		_ = s.store.Put(ctx, sid, acct, reg, "cluster", id, &cl)
		s.notify(sid)
		writeXML(w, http.StatusOK, "ResumeCluster", renderClusterXML(&cl))
		return true

	case "RebootCluster":
		id := strings.TrimSpace(vals.Get("ClusterIdentifier"))
		var cl Cluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", id, &cl); !ok {
			writeErr(w, http.StatusNotFound, "ClusterNotFound", "Cluster "+id+" not found.")
			return true
		}
		if s.docker != nil && cl.ContainerID != "" {
			_ = s.docker.StopContainer(ctx, cl.ContainerID)
			_ = s.docker.StartContainer(ctx, cl.ContainerID)
		}
		writeXML(w, http.StatusOK, "RebootCluster", renderClusterXML(&cl))
		return true

	case "DeleteCluster":
		id := strings.TrimSpace(vals.Get("ClusterIdentifier"))
		var cl Cluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", id, &cl); !ok {
			writeErr(w, http.StatusNotFound, "ClusterNotFound", "Cluster "+id+" not found.")
			return true
		}
		if s.docker != nil && cl.ContainerID != "" {
			_ = s.docker.StopRemoveContainer(ctx, cl.ContainerID)
		}
		cl.ClusterStatus = "deleting"
		_ = s.store.Delete(ctx, sid, acct, reg, "cluster", id)
		s.notify(sid)
		writeXML(w, http.StatusOK, "DeleteCluster", renderClusterXML(&cl))
		return true

	case "CreateClusterSubnetGroup":
		name := strings.TrimSpace(vals.Get("ClusterSubnetGroupName"))
		subIDs := parseList(vals, "SubnetIds.member.")
		vpcID := ""
		if s.ec2Store != nil && len(subIDs) > 0 {
			var sub ec2cp.Subnet
			if ok, _ := s.ec2Store.Get(ctx, sid, "subnet", subIDs[0], &sub); ok {
				vpcID = sub.VpcID
			}
		}
		sg := &SubnetGroup{ClusterSubnetGroupName: name, Description: vals.Get("Description"), VpcId: vpcID, SubnetIds: subIDs}
		_ = s.store.Put(ctx, sid, acct, reg, "subnet_group", name, sg)
		writeXML(w, http.StatusOK, "CreateClusterSubnetGroup", fmt.Sprintf(`<ClusterSubnetGroup><ClusterSubnetGroupName>%s</ClusterSubnetGroupName><Description>%s</Description><VpcId>%s</VpcId></ClusterSubnetGroup>`, xmlEsc(sg.ClusterSubnetGroupName), xmlEsc(sg.Description), xmlEsc(sg.VpcId)))
		return true

	case "DescribeClusterSubnetGroups":
		raws, _ := s.store.ListRaw(ctx, sid, acct, reg, "subnet_group")
		var b strings.Builder
		b.WriteString("<ClusterSubnetGroups>")
		for _, raw := range raws {
			var sg SubnetGroup
			if json.Unmarshal([]byte(raw), &sg) == nil {
				fmt.Fprintf(&b, `<ClusterSubnetGroup><ClusterSubnetGroupName>%s</ClusterSubnetGroupName><Description>%s</Description><VpcId>%s</VpcId></ClusterSubnetGroup>`, xmlEsc(sg.ClusterSubnetGroupName), xmlEsc(sg.Description), xmlEsc(sg.VpcId))
			}
		}
		b.WriteString("</ClusterSubnetGroups>")
		writeXML(w, http.StatusOK, "DescribeClusterSubnetGroups", b.String())
		return true

	case "DeleteClusterSubnetGroup":
		_ = s.store.Delete(ctx, sid, acct, reg, "subnet_group", strings.TrimSpace(vals.Get("ClusterSubnetGroupName")))
		writeXML(w, http.StatusOK, "DeleteClusterSubnetGroup", "")
		return true

	case "CreateClusterSnapshot":
		snapID := strings.TrimSpace(vals.Get("SnapshotIdentifier"))
		cid := strings.TrimSpace(vals.Get("ClusterIdentifier"))
		dumpSQL := ""
		var cl Cluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", cid, &cl); ok && s.docker != nil && cl.ContainerID != "" && !isFakeDocker(s.docker) {
			if out, _, code, err := s.docker.Exec(ctx, cl.ContainerID, []string{"pg_dump", "-p", "5439", "-U", cl.MasterUsername, cl.DBName}); err == nil && code == 0 {
				dumpSQL = out
			}
		}
		sn := &Snapshot{
			SnapshotIdentifier: snapID,
			ClusterIdentifier:  cid,
			Status:             "available",
			DumpSQL:            dumpSQL,
			CreatedAt:          time.Now().UTC().Format(time.RFC3339),
		}
		_ = s.store.Put(ctx, sid, acct, reg, "snapshot", sn.SnapshotIdentifier, sn)
		writeXML(w, http.StatusOK, "CreateClusterSnapshot", fmt.Sprintf(`<Snapshot><SnapshotIdentifier>%s</SnapshotIdentifier><ClusterIdentifier>%s</ClusterIdentifier><Status>%s</Status></Snapshot>`, xmlEsc(sn.SnapshotIdentifier), xmlEsc(sn.ClusterIdentifier), xmlEsc(sn.Status)))
		return true

	case "RestoreFromClusterSnapshot":
		id := strings.TrimSpace(vals.Get("ClusterIdentifier"))
		snapID := strings.TrimSpace(vals.Get("SnapshotIdentifier"))
		if id == "" || snapID == "" {
			writeErr(w, http.StatusBadRequest, "InvalidParameterValue", "ClusterIdentifier and SnapshotIdentifier are required")
			return true
		}
		var sn Snapshot
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "snapshot", snapID, &sn); !ok {
			writeErr(w, http.StatusNotFound, "ClusterSnapshotNotFound", "Snapshot "+snapID+" not found.")
			return true
		}
		dbName := vals.Get("DBName")
		if dbName == "" {
			dbName = "dev"
		}
		user := vals.Get("MasterUsername")
		if user == "" {
			user = "awsuser"
		}
		cl := &Cluster{
			ClusterIdentifier:  id,
			ARN:                fmt.Sprintf("arn:aws:redshift:%s:%s:cluster:%s", reg, acct, id),
			DBName:             dbName,
			MasterUsername:     user,
			MasterUserPassword: vals.Get("MasterUserPassword"),
			NodeType:           "dc2.large",
			NumberOfNodes:      1,
			ClusterStatus:      "available",
			EndpointAddress:    fmt.Sprintf("%s.%s.%s.redshift.amazonaws.com", id, acct, reg),
			Port:               5439,
			ClusterSubnetGroup: vals.Get("ClusterSubnetGroupName"),
			CreatedAt:          time.Now().UTC().Format(time.RFC3339),
			AccountID:          acct,
			Region:             reg,
		}
		if err := s.startClusterContainer(ctx, sid, acct, reg, cl); err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		if sn.DumpSQL != "" {
			if s.docker != nil && !isFakeDocker(s.docker) && cl.ContainerID != "" {
				b64 := base64.StdEncoding.EncodeToString([]byte(sn.DumpSQL))
				_, _, _, _ = s.docker.Exec(ctx, cl.ContainerID, []string{
					"sh", "-c",
					fmt.Sprintf("printf '%%s' %q | base64 -d | psql -p 5439 -U %q -d %q", b64, cl.MasterUsername, cl.DBName),
				})
			} else {
				_, _, _ = s.execRawSQL(ctx, sid, cl.DBName, cl, sn.DumpSQL)
			}
		}
		_ = s.store.Put(ctx, sid, acct, reg, "cluster", id, cl)
		s.notify(sid)
		writeXML(w, http.StatusOK, "RestoreFromClusterSnapshot", renderClusterXML(cl))
		return true

	case "DescribeClusterSnapshots":
		raws, _ := s.store.ListRaw(ctx, sid, acct, reg, "snapshot")
		var b strings.Builder
		b.WriteString("<Snapshots>")
		for _, raw := range raws {
			var sn Snapshot
			if json.Unmarshal([]byte(raw), &sn) == nil {
				fmt.Fprintf(&b, `<Snapshot><SnapshotIdentifier>%s</SnapshotIdentifier><ClusterIdentifier>%s</ClusterIdentifier><Status>%s</Status></Snapshot>`, xmlEsc(sn.SnapshotIdentifier), xmlEsc(sn.ClusterIdentifier), xmlEsc(sn.Status))
			}
		}
		b.WriteString("</Snapshots>")
		writeXML(w, http.StatusOK, "DescribeClusterSnapshots", b.String())
		return true

	case "DeleteClusterSnapshot":
		_ = s.store.Delete(ctx, sid, acct, reg, "snapshot", strings.TrimSpace(vals.Get("SnapshotIdentifier")))
		writeXML(w, http.StatusOK, "DeleteClusterSnapshot", "")
		return true
	}
	return false
}

func (s *Service) handleDataAPI(w http.ResponseWriter, r *http.Request, parsed *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid, acct, reg := caller.SessionID, caller.AccountID, parsed.Region
	if reg == "" {
		reg = "us-east-1"
	}

	switch parsed.Operation {
	case "ExecuteStatement":
		var req struct {
			ClusterIdentifier string `json:"ClusterIdentifier"`
			Database          string `json:"Database"`
			Sql               string `json:"Sql"`
		}
		if err := json.Unmarshal(parsed.RawBody, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"__type": "ValidationException", "message": err.Error()})
			return true
		}
		var cl Cluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", req.ClusterIdentifier, &cl); !ok {
			writeJSON(w, http.StatusBadRequest, map[string]string{"__type": "ResourceNotFoundException", "message": "Cluster not found"})
			return true
		}
		cols, rows, err := s.execSQL(ctx, sid, reg, req.Database, &cl, req.Sql)
		stmtID := fmt.Sprintf("stmt-%d", time.Now().UnixNano())
		rec := &StatementRecord{
			Id:                stmtID,
			ClusterIdentifier: cl.ClusterIdentifier,
			Database:          req.Database,
			QueryString:       req.Sql,
			Status:            "FINISHED",
			Columns:           cols,
			Rows:              rows,
			ResultRows:        int64(len(rows)),
			CreatedAt:         float64(time.Now().UTC().UnixNano()) / 1e9,
		}
		if err != nil {
			rec.Status = "FAILED"
			rec.Error = err.Error()
		}
		_ = s.store.Put(ctx, sid, acct, reg, "statement", stmtID, rec)
		writeJSON(w, http.StatusOK, map[string]any{
			"Id":                stmtID,
			"ClusterIdentifier": cl.ClusterIdentifier,
			"Database":          req.Database,
			"CreatedAt":         rec.CreatedAt,
		})
		return true

	case "DescribeStatement":
		var req struct {
			Id string `json:"Id"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		var rec StatementRecord
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "statement", req.Id, &rec); !ok {
			writeJSON(w, http.StatusBadRequest, map[string]string{"__type": "ResourceNotFoundException", "message": "Statement not found"})
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"Id":                rec.Id,
			"ClusterIdentifier": rec.ClusterIdentifier,
			"Database":          rec.Database,
			"QueryString":       rec.QueryString,
			"Status":            rec.Status,
			"Error":             rec.Error,
			"HasResultSet":      len(rec.Rows) > 0 || len(rec.Columns) > 0,
			"ResultRows":        rec.ResultRows,
			"CreatedAt":         rec.CreatedAt,
		})
		return true

	case "GetStatementResult":
		var req struct {
			Id string `json:"Id"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		var rec StatementRecord
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "statement", req.Id, &rec); !ok {
			writeJSON(w, http.StatusBadRequest, map[string]string{"__type": "ResourceNotFoundException", "message": "Statement not found"})
			return true
		}
		meta := make([]map[string]any, 0, len(rec.Columns))
		for _, c := range rec.Columns {
			meta = append(meta, map[string]any{"name": c, "typeName": "varchar"})
		}
		records := make([][]map[string]string, 0, len(rec.Rows))
		for _, row := range rec.Rows {
			rCells := make([]map[string]string, 0, len(row))
			for _, cell := range row {
				rCells = append(rCells, map[string]string{"stringValue": cell})
			}
			records = append(records, rCells)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ColumnMetadata": meta,
			"Records":        records,
			"TotalNumRows":   rec.ResultRows,
		})
		return true

	case "ListStatements":
		raws, _ := s.store.ListRaw(ctx, sid, acct, reg, "statement")
		out := make([]map[string]any, 0, len(raws))
		for _, raw := range raws {
			var rec StatementRecord
			if json.Unmarshal([]byte(raw), &rec) == nil {
				out = append(out, map[string]any{
					"Id":          rec.Id,
					"QueryString": rec.QueryString,
					"Status":      rec.Status,
					"CreatedAt":   rec.CreatedAt,
				})
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"Statements": out})
		return true

	case "CancelStatement":
		writeJSON(w, http.StatusOK, map[string]any{"Status": true})
		return true

	case "ListDatabases":
		var req struct {
			ClusterIdentifier string `json:"ClusterIdentifier"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		dbs := []string{"dev"}
		var cl Cluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", req.ClusterIdentifier, &cl); ok && cl.DBName != "" {
			dbs = []string{cl.DBName}
		}
		writeJSON(w, http.StatusOK, map[string]any{"Databases": dbs})
		return true

	case "ListSchemas":
		writeJSON(w, http.StatusOK, map[string]any{"Schemas": []string{"public"}})
		return true

	case "ListTables":
		var req struct {
			ClusterIdentifier string `json:"ClusterIdentifier"`
			Database          string `json:"Database"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		var cl Cluster
		tables := []map[string]string{}
		if ok, _ := s.store.Get(ctx, sid, acct, reg, "cluster", req.ClusterIdentifier, &cl); ok {
			qStr := "SELECT name FROM sqlite_master WHERE type='table'"
			if s.docker != nil && !isFakeDocker(s.docker) && cl.ContainerID != "" {
				qStr = "SELECT table_name FROM information_schema.tables WHERE table_schema='public' ORDER BY table_name"
			}
			_, rows, err := s.execRawSQL(ctx, sid, req.Database, &cl, qStr)
			if err == nil {
				for _, r := range rows {
					if len(r) > 0 {
						tables = append(tables, map[string]string{"name": r[0], "type": "TABLE", "schema": "public"})
					}
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"Tables": tables})
		return true
	}
	return false
}

func renderClusterXML(cl *Cluster) string {
	return fmt.Sprintf(`<Cluster><ClusterIdentifier>%s</ClusterIdentifier><ClusterNamespaceArn>%s</ClusterNamespaceArn><DBName>%s</DBName><MasterUsername>%s</MasterUsername><NodeType>%s</NodeType><NumberOfNodes>%d</NumberOfNodes><ClusterStatus>%s</ClusterStatus><Endpoint><Address>%s</Address><Port>%d</Port></Endpoint><ClusterCreateTime>%s</ClusterCreateTime></Cluster>`,
		xmlEsc(cl.ClusterIdentifier), xmlEsc(cl.ARN), xmlEsc(cl.DBName), xmlEsc(cl.MasterUsername), xmlEsc(cl.NodeType), cl.NumberOfNodes, xmlEsc(cl.ClusterStatus), xmlEsc(cl.EndpointAddress), cl.Port, xmlEsc(cl.CreatedAt))
}
