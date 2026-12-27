package elasticache

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindMemoryDBCluster     = "memorydb_cluster"
	kindMemoryDBACL         = "memorydb_acl"
	kindMemoryDBUser        = "memorydb_user"
	kindMemoryDBSubnetGroup = "memorydb_subnet_group"
	kindMemoryDBSnapshot    = "memorydb_snapshot"
	kindMemoryDBTags        = "memorydb_tags"
)

type MemoryDBCluster struct {
	Name              string   `json:"Name"`
	ARN               string   `json:"ARN"`
	Description       string   `json:"Description,omitempty"`
	Status            string   `json:"Status"`
	NodeType          string   `json:"NodeType"`
	NumberOfShards    int      `json:"NumberOfShards"`
	Engine            string   `json:"Engine"`
	EngineVersion     string   `json:"EngineVersion"`
	ACLName           string   `json:"ACLName"`
	SubnetGroupName   string   `json:"SubnetGroupName,omitempty"`
	SecurityGroupIds  []string `json:"SecurityGroupIds,omitempty"`
	ClusterEndpoint   string   `json:"ClusterEndpointAddress"`
	Port              int      `json:"Port"`
	TLSEnabled        bool     `json:"TLSEnabled"`
	VpcId             string   `json:"VpcId,omitempty"`
	SubnetId          string   `json:"SubnetId,omitempty"`
	PrivateIP         string   `json:"PrivateIP,omitempty"`
	ContainerID       string   `json:"ContainerID,omitempty"`
	ShardContainerIDs []string `json:"ShardContainerIDs,omitempty"`
	CreatedAt         string   `json:"CreatedAt"`
	AccountID         string   `json:"AccountID"`
	Region            string   `json:"Region"`
}

func (c *MemoryDBCluster) toAPI() map[string]any {
	shards := make([]map[string]any, 0, c.NumberOfShards)
	n := c.NumberOfShards
	if n < 1 {
		n = 1
	}
	for i := 0; i < n; i++ {
		shards = append(shards, map[string]any{
			"Name":   fmt.Sprintf("%04d", i+1),
			"Status": "available",
			"Slots":  fmt.Sprintf("%d-%d", i*(16384/n), (i+1)*(16384/n)-1),
			"Nodes": []map[string]any{
				{
					"Name":     fmt.Sprintf("%s-%04d-001", c.Name, i+1),
					"Status":   "available",
					"Endpoint": map[string]any{"Address": c.ClusterEndpoint, "Port": c.Port},
				},
			},
		})
	}
	return map[string]any{
		"Name":             c.Name,
		"ARN":              c.ARN,
		"Description":      c.Description,
		"Status":           c.Status,
		"NodeType":         c.NodeType,
		"NumberOfShards":   n,
		"Engine":           c.Engine,
		"EngineVersion":    c.EngineVersion,
		"ACLName":          c.ACLName,
		"SubnetGroupName":  c.SubnetGroupName,
		"SecurityGroupIds": c.SecurityGroupIds,
		"TLSEnabled":       c.TLSEnabled,
		"Shards":           shards,
		"ClusterEndpoint": map[string]any{
			"Address": c.ClusterEndpoint,
			"Port":    c.Port,
		},
	}
}

type MemoryDBAuthMode struct {
	Type          string   `json:"Type,omitempty"`
	Passwords     []string `json:"-"`
	PasswordCount int      `json:"PasswordCount,omitempty"`
}

type MemoryDBACL struct {
	Name      string   `json:"Name"`
	ARN       string   `json:"ARN"`
	Status    string   `json:"Status"`
	UserNames []string `json:"UserNames,omitempty"`
}

type MemoryDBUser struct {
	Name               string           `json:"Name"`
	ARN                string           `json:"ARN"`
	Status             string           `json:"Status"`
	AccessString       string           `json:"AccessString"`
	AuthenticationMode MemoryDBAuthMode `json:"AuthenticationMode,omitempty"`
	Passwords          []string         `json:"_passwords,omitempty"`
	ACLNames           []string         `json:"ACLNames,omitempty"`
}

func (u MemoryDBUser) toAPI() map[string]any {
	modeType := u.AuthenticationMode.Type
	if modeType == "" {
		if len(u.Passwords) > 0 {
			modeType = "password"
		} else {
			modeType = "no-password"
		}
	}
	return map[string]any{
		"Name":         u.Name,
		"ARN":          u.ARN,
		"Status":       u.Status,
		"AccessString": u.AccessString,
		"ACLNames":     u.ACLNames,
		"AuthenticationMode": map[string]any{
			"Type":          modeType,
			"PasswordCount": len(u.Passwords),
		},
	}
}

type MemoryDBSubnetGroup struct {
	Name        string   `json:"Name"`
	ARN         string   `json:"ARN"`
	Description string   `json:"Description,omitempty"`
	VpcId       string   `json:"VpcId,omitempty"`
	SubnetIds   []string `json:"SubnetIds,omitempty"`
}

type MemoryDBSnapshot struct {
	Name        string `json:"Name"`
	ARN         string `json:"ARN"`
	ClusterName string `json:"ClusterName"`
	Status      string `json:"Status"`
	Source      string `json:"Source"`
	CreatedAt   string `json:"CreatedAt"`
}

type fakeClientMarker interface {
	IsFakeClient() bool
}

func isFakeDocker(d dockerctl.Client) bool {
	fc, ok := d.(fakeClientMarker)
	return ok && fc.IsFakeClient()
}

func writeMemoryDBJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeMemoryDBErr(w http.ResponseWriter, code int, errType, msg string) {
	writeMemoryDBJSON(w, code, map[string]string{
		"__type":  errType,
		"message": msg,
	})
}

func (s *Service) startMemoryDBContainer(ctx context.Context, sid, acct, reg string, cl *MemoryDBCluster) error {
	sub, hasSub := ec2cp.Subnet{}, false
	if s.ec2Store != nil && cl.SubnetGroupName != "" {
		var sg MemoryDBSubnetGroup
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMemoryDBSubnetGroup, cl.SubnetGroupName, &sg); ok && len(sg.SubnetIds) > 0 {
			hasSub, _ = s.ec2Store.Get(ctx, sid, "subnet", sg.SubnetIds[0], &sub)
		}
	}
	if !hasSub {
		sub, hasSub = s.resolveSubnet(ctx, sid, acct, reg, cl.SubnetGroupName)
	}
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
	img := engineImage("valkey")
	if !isFakeDocker(s.docker) && !s.docker.ImageExists(ctx, img) {
		pullCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
		err := s.docker.PullImage(pullCtx, img, "")
		cancel()
		if err != nil {
			return fmt.Errorf("pull MemoryDB image %s: %w", img, err)
		}
	}
	cmd := []string{"valkey-server", "--appendonly", "yes"}
	if cl.NumberOfShards > 1 {
		cmd = []string{"valkey-server", "--appendonly", "yes", "--cluster-enabled", "yes", "--cluster-config-file", "nodes.conf", "--cluster-node-timeout", "5000"}
	}
	spec := dockerctl.ContainerSpec{
		Name:        fmt.Sprintf("aws-arena-mdb-%s-%s", sid, sanitizeID(cl.Name)),
		Image:       img,
		Cmd:         cmd,
		MemoryBytes: 256 << 20,
		CPUs:        0.5,
		Labels: map[string]string{
			"aws-arena.session": sid,
			"aws-arena.role":    "memorydb",
			"aws-arena.mdb-id":  cl.Name,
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
	// Spawn extra shard containers when NumShards > 1 (best-effort capped at 4).
	extraShards := cl.NumberOfShards - 1
	if extraShards > 3 {
		extraShards = 3
	}
	for i := 1; i <= extraShards; i++ {
		shardSpec := spec
		shardSpec.Name = fmt.Sprintf("aws-arena-mdb-%s-%s-s%d", sid, sanitizeID(cl.Name), i+1)
		shardSpec.IP = ""
		if hasSub {
			if ip, err := ec2cp.AllocateNextIP(sub.CidrBlock, s.ec2Store.UsedSubnetIPs(ctx, sid, sub.ID)); err == nil {
				shardSpec.IP = ip
			}
		}
		if scid, err := s.docker.RunContainer(ctx, shardSpec); err == nil {
			cl.ShardContainerIDs = append(cl.ShardContainerIDs, scid)
		}
	}
	if s.rec != nil && hasSub && sub.RouterIP != "" && len(cl.SecurityGroupIds) > 0 {
		if err := s.rec.ApplyECSTaskSecurityGroups(ctx, sid, acct, cid, sub.RouterIP, cl.SecurityGroupIds, nil); err != nil {
			log.Printf("memorydb %s: apply SG warning: %v", cl.Name, err)
		}
	}
	s.syncACLToCluster(ctx, sid, acct, reg, cl, nil)
	return nil
}

func (s *Service) clusterContainerIDs(cl *MemoryDBCluster) []string {
	out := make([]string, 0, 1+len(cl.ShardContainerIDs))
	if cl.ContainerID != "" {
		out = append(out, cl.ContainerID)
	}
	out = append(out, cl.ShardContainerIDs...)
	return out
}

func (s *Service) syncACLToCluster(ctx context.Context, sid, acct, reg string, cl *MemoryDBCluster, removedUsers []string) {
	if s.docker == nil || cl == nil {
		return
	}
	var acl MemoryDBACL
	if cl.ACLName != "" {
		_, _ = s.store.Get(ctx, sid, acct, reg, kindMemoryDBACL, cl.ACLName, &acl)
	}
	cids := s.clusterContainerIDs(cl)
	for _, uname := range acl.UserNames {
		if uname == "" || uname == "default" {
			continue
		}
		var u MemoryDBUser
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMemoryDBUser, uname, &u); !ok {
			continue
		}
		access := strings.Fields(u.AccessString)
		if len(access) == 0 {
			access = []string{"on", "~*", "+@all"}
		}
		cmd := []string{"valkey-cli", "ACL", "SETUSER", u.Name}
		hasOn := false
		for _, tok := range access {
			if tok == "on" || tok == "off" {
				hasOn = true
			}
			cmd = append(cmd, tok)
		}
		if !hasOn {
			cmd = append(cmd, "on")
		}
		if len(u.Passwords) > 0 {
			for _, pw := range u.Passwords {
				cmd = append(cmd, ">"+pw)
			}
		} else {
			cmd = append(cmd, "nopass")
		}
		for _, cid := range cids {
			_, _, _, _ = s.docker.Exec(ctx, cid, cmd)
		}
	}
	for _, uname := range removedUsers {
		if uname == "" || uname == "default" {
			continue
		}
		for _, cid := range cids {
			_, _, _, _ = s.docker.Exec(ctx, cid, []string{"valkey-cli", "ACL", "DELUSER", uname})
		}
	}
}

func (s *Service) syncACLAcrossClusters(ctx context.Context, sid, acct, reg, aclName string, removedUsers []string) {
	raws, _ := s.store.ListRaw(ctx, sid, acct, reg, kindMemoryDBCluster)
	for _, raw := range raws {
		var cl MemoryDBCluster
		if json.Unmarshal([]byte(raw), &cl) == nil && cl.ACLName == aclName {
			s.syncACLToCluster(ctx, sid, acct, reg, &cl, removedUsers)
		}
	}
}

func (s *Service) ensureDefaultOpenAccessACL(ctx context.Context, sid, acct, reg string) {
	var acl MemoryDBACL
	if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMemoryDBACL, "open-access", &acl); !ok {
		acl = MemoryDBACL{
			Name:      "open-access",
			ARN:       fmt.Sprintf("arn:aws:memorydb:%s:%s:acl/open-access", reg, acct),
			Status:    "active",
			UserNames: []string{"default"},
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindMemoryDBACL, "open-access", &acl)
	}
}

func (s *Service) handleMemoryDB(w http.ResponseWriter, r *http.Request, parsed *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid, acct, reg := caller.SessionID, caller.AccountID, parsed.Region
	if reg == "" {
		reg = "us-east-1"
	}

	switch parsed.Operation {
	case "CreateCluster":
		var req struct {
			ClusterName      string   `json:"ClusterName"`
			NodeType         string   `json:"NodeType"`
			ACLName          string   `json:"ACLName"`
			Description      string   `json:"Description"`
			NumShards        int      `json:"NumShards"`
			Engine           string   `json:"Engine"`
			EngineVersion    string   `json:"EngineVersion"`
			Port             int      `json:"Port"`
			SubnetGroupName  string   `json:"SubnetGroupName"`
			SecurityGroupIds []string `json:"SecurityGroupIds"`
			TLSEnabled       bool     `json:"TLSEnabled"`
			SnapshotName     string   `json:"SnapshotName"`
		}
		if err := json.Unmarshal(parsed.RawBody, &req); err != nil {
			writeMemoryDBErr(w, http.StatusBadRequest, "InvalidParameterValueException", err.Error())
			return true
		}
		name := strings.TrimSpace(req.ClusterName)
		if name == "" {
			writeMemoryDBErr(w, http.StatusBadRequest, "InvalidParameterValueException", "ClusterName is required")
			return true
		}
		var existing MemoryDBCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMemoryDBCluster, name, &existing); ok {
			writeMemoryDBErr(w, http.StatusBadRequest, "ClusterAlreadyExistsFault", "Cluster already exists: "+name)
			return true
		}
		s.ensureDefaultOpenAccessACL(ctx, sid, acct, reg)
		if req.ACLName == "" {
			req.ACLName = "open-access"
		}
		if req.NodeType == "" {
			req.NodeType = "db.t4g.small"
		}
		if req.NumShards <= 0 {
			req.NumShards = 1
		}
		if req.Engine == "" {
			req.Engine = "valkey"
		}
		if req.EngineVersion == "" {
			req.EngineVersion = "7.2"
		}
		if req.Port <= 0 {
			req.Port = 6379
		}
		cl := &MemoryDBCluster{
			Name:             name,
			ARN:              fmt.Sprintf("arn:aws:memorydb:%s:%s:cluster/%s", reg, acct, name),
			Description:      req.Description,
			Status:           "available",
			NodeType:         req.NodeType,
			NumberOfShards:   req.NumShards,
			Engine:           req.Engine,
			EngineVersion:    req.EngineVersion,
			ACLName:          req.ACLName,
			SubnetGroupName:  req.SubnetGroupName,
			SecurityGroupIds: req.SecurityGroupIds,
			ClusterEndpoint:  fmt.Sprintf("clustercfg.%s.%s.memorydb.%s.amazonaws.com", name, acct, reg),
			Port:             req.Port,
			TLSEnabled:       req.TLSEnabled,
			CreatedAt:        time.Now().UTC().Format(time.RFC3339),
			AccountID:        acct,
			Region:           reg,
		}
		if err := s.startMemoryDBContainer(ctx, sid, acct, reg, cl); err != nil {
			writeMemoryDBErr(w, http.StatusInternalServerError, "ServiceUpdateNotFoundFault", "launch MemoryDB container: "+err.Error())
			return true
		}
		if req.SnapshotName != "" && s.docker != nil && cl.ContainerID != "" {
			_, _, _, _ = s.docker.Exec(ctx, cl.ContainerID, []string{"valkey-cli", "CONFIG", "SET", "dbfilename", req.SnapshotName + ".rdb"})
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindMemoryDBCluster, name, cl)
		s.notify(sid)
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"Cluster": cl.toAPI()})
		return true

	case "DescribeClusters":
		var req struct {
			ClusterName string `json:"ClusterName"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		out := make([]map[string]any, 0)
		if req.ClusterName != "" {
			var cl MemoryDBCluster
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMemoryDBCluster, req.ClusterName, &cl); !ok {
				writeMemoryDBErr(w, http.StatusNotFound, "ClusterNotFoundFault", "Cluster not found: "+req.ClusterName)
				return true
			}
			out = append(out, cl.toAPI())
		} else {
			raws, _ := s.store.ListRaw(ctx, sid, acct, reg, kindMemoryDBCluster)
			for _, raw := range raws {
				var cl MemoryDBCluster
				if json.Unmarshal([]byte(raw), &cl) == nil {
					out = append(out, cl.toAPI())
				}
			}
		}
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"Clusters": out})
		return true

	case "UpdateCluster":
		var req struct {
			ClusterName      string   `json:"ClusterName"`
			Description      *string  `json:"Description"`
			NodeType         string   `json:"NodeType"`
			ACLName          string   `json:"ACLName"`
			SecurityGroupIds []string `json:"SecurityGroupIds"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		var cl MemoryDBCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMemoryDBCluster, req.ClusterName, &cl); !ok {
			writeMemoryDBErr(w, http.StatusNotFound, "ClusterNotFoundFault", "Cluster not found: "+req.ClusterName)
			return true
		}
		if req.Description != nil {
			cl.Description = *req.Description
		}
		if req.NodeType != "" {
			cl.NodeType = req.NodeType
		}
		aclChanged := false
		if req.ACLName != "" && req.ACLName != cl.ACLName {
			cl.ACLName = req.ACLName
			aclChanged = true
		}
		if len(req.SecurityGroupIds) > 0 {
			cl.SecurityGroupIds = req.SecurityGroupIds
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindMemoryDBCluster, cl.Name, &cl)
		if aclChanged {
			s.syncACLToCluster(ctx, sid, acct, reg, &cl, nil)
		}
		s.notify(sid)
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"Cluster": cl.toAPI()})
		return true

	case "DeleteCluster":
		var req struct {
			ClusterName string `json:"ClusterName"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		var cl MemoryDBCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMemoryDBCluster, req.ClusterName, &cl); !ok {
			writeMemoryDBErr(w, http.StatusNotFound, "ClusterNotFoundFault", "Cluster not found: "+req.ClusterName)
			return true
		}
		if s.docker != nil {
			for _, cid := range s.clusterContainerIDs(&cl) {
				_ = s.docker.StopRemoveContainer(ctx, cid)
			}
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindMemoryDBCluster, req.ClusterName)
		s.notify(sid)
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"Cluster": cl.toAPI()})
		return true

	case "CreateACL":
		var req struct {
			ACLName   string   `json:"ACLName"`
			UserNames []string `json:"UserNames"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		if req.ACLName == "" {
			writeMemoryDBErr(w, http.StatusBadRequest, "InvalidParameterValueException", "ACLName is required")
			return true
		}
		acl := &MemoryDBACL{
			Name:      req.ACLName,
			ARN:       fmt.Sprintf("arn:aws:memorydb:%s:%s:acl/%s", reg, acct, req.ACLName),
			Status:    "active",
			UserNames: req.UserNames,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindMemoryDBACL, acl.Name, acl)
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"ACL": acl})
		return true

	case "DescribeACLs":
		s.ensureDefaultOpenAccessACL(ctx, sid, acct, reg)
		raws, _ := s.store.ListRaw(ctx, sid, acct, reg, kindMemoryDBACL)
		out := make([]MemoryDBACL, 0, len(raws))
		for _, raw := range raws {
			var acl MemoryDBACL
			if json.Unmarshal([]byte(raw), &acl) == nil {
				out = append(out, acl)
			}
		}
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"ACLs": out})
		return true

	case "DeleteACL":
		var req struct {
			ACLName string `json:"ACLName"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		var acl MemoryDBACL
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMemoryDBACL, req.ACLName, &acl); !ok {
			writeMemoryDBErr(w, http.StatusNotFound, "ACLNotFoundFault", "ACL not found: "+req.ACLName)
			return true
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindMemoryDBACL, req.ACLName)
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"ACL": acl})
		return true

	case "UpdateACL":
		var req struct {
			ACLName           string   `json:"ACLName"`
			UserNamesToAdd    []string `json:"UserNamesToAdd"`
			UserNamesToRemove []string `json:"UserNamesToRemove"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		var acl MemoryDBACL
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMemoryDBACL, req.ACLName, &acl); !ok {
			writeMemoryDBErr(w, http.StatusNotFound, "ACLNotFoundFault", "ACL not found: "+req.ACLName)
			return true
		}
		set := map[string]bool{}
		for _, u := range acl.UserNames {
			set[u] = true
		}
		for _, u := range req.UserNamesToAdd {
			if u != "" {
				set[u] = true
			}
		}
		for _, u := range req.UserNamesToRemove {
			delete(set, u)
		}
		acl.UserNames = make([]string, 0, len(set))
		for u := range set {
			acl.UserNames = append(acl.UserNames, u)
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindMemoryDBACL, acl.Name, &acl)
		s.syncACLAcrossClusters(ctx, sid, acct, reg, acl.Name, req.UserNamesToRemove)
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"ACL": acl})
		return true

	case "CreateUser":
		var req struct {
			UserName           string           `json:"UserName"`
			AccessString       string           `json:"AccessString"`
			AuthenticationMode MemoryDBAuthMode `json:"AuthenticationMode"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		if req.UserName == "" {
			writeMemoryDBErr(w, http.StatusBadRequest, "InvalidParameterValueException", "UserName is required")
			return true
		}
		if req.AccessString == "" {
			req.AccessString = "on ~* +@all"
		}
		u := &MemoryDBUser{
			Name:               req.UserName,
			ARN:                fmt.Sprintf("arn:aws:memorydb:%s:%s:user/%s", reg, acct, req.UserName),
			Status:             "active",
			AccessString:       req.AccessString,
			AuthenticationMode: MemoryDBAuthMode{Type: req.AuthenticationMode.Type},
			Passwords:          req.AuthenticationMode.Passwords,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindMemoryDBUser, u.Name, u)
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"User": u.toAPI()})
		return true

	case "UpdateUser":
		var req struct {
			UserName           string            `json:"UserName"`
			AccessString       string            `json:"AccessString"`
			AuthenticationMode *MemoryDBAuthMode `json:"AuthenticationMode"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		var u MemoryDBUser
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMemoryDBUser, req.UserName, &u); !ok {
			writeMemoryDBErr(w, http.StatusNotFound, "UserNotFoundFault", "User not found: "+req.UserName)
			return true
		}
		if req.AccessString != "" {
			u.AccessString = req.AccessString
		}
		if req.AuthenticationMode != nil {
			if req.AuthenticationMode.Type != "" {
				u.AuthenticationMode.Type = req.AuthenticationMode.Type
			}
			if len(req.AuthenticationMode.Passwords) > 0 {
				u.Passwords = req.AuthenticationMode.Passwords
			}
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindMemoryDBUser, u.Name, &u)
		// Sync all ACLs containing this user.
		if aclRaws, err := s.store.ListRaw(ctx, sid, acct, reg, kindMemoryDBACL); err == nil {
			for _, raw := range aclRaws {
				var acl MemoryDBACL
				if json.Unmarshal([]byte(raw), &acl) == nil {
					for _, un := range acl.UserNames {
						if un == u.Name {
							s.syncACLAcrossClusters(ctx, sid, acct, reg, acl.Name, nil)
							break
						}
					}
				}
			}
		}
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"User": u.toAPI()})
		return true

	case "DescribeUsers":
		raws, _ := s.store.ListRaw(ctx, sid, acct, reg, kindMemoryDBUser)
		out := make([]map[string]any, 0, len(raws))
		for _, raw := range raws {
			var u MemoryDBUser
			if json.Unmarshal([]byte(raw), &u) == nil {
				out = append(out, u.toAPI())
			}
		}
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"Users": out})
		return true

	case "DeleteUser":
		var req struct {
			UserName string `json:"UserName"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		var u MemoryDBUser
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMemoryDBUser, req.UserName, &u); !ok {
			writeMemoryDBErr(w, http.StatusNotFound, "UserNotFoundFault", "User not found: "+req.UserName)
			return true
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindMemoryDBUser, req.UserName)
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"User": u})
		return true

	case "CreateSubnetGroup":
		var req struct {
			SubnetGroupName string   `json:"SubnetGroupName"`
			Description     string   `json:"Description"`
			SubnetIds       []string `json:"SubnetIds"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		if req.SubnetGroupName == "" {
			writeMemoryDBErr(w, http.StatusBadRequest, "InvalidParameterValueException", "SubnetGroupName is required")
			return true
		}
		vpcID := ""
		if len(req.SubnetIds) > 0 && s.ec2Store != nil {
			var sub ec2cp.Subnet
			if found, _ := s.ec2Store.Get(ctx, sid, "subnet", req.SubnetIds[0], &sub); found {
				vpcID = sub.VpcID
			}
		}
		sg := &MemoryDBSubnetGroup{
			Name:        req.SubnetGroupName,
			ARN:         fmt.Sprintf("arn:aws:memorydb:%s:%s:subnetgroup/%s", reg, acct, req.SubnetGroupName),
			Description: req.Description,
			VpcId:       vpcID,
			SubnetIds:   req.SubnetIds,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindMemoryDBSubnetGroup, sg.Name, sg)
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"SubnetGroup": sg})
		return true

	case "DescribeSubnetGroups":
		raws, _ := s.store.ListRaw(ctx, sid, acct, reg, kindMemoryDBSubnetGroup)
		out := make([]MemoryDBSubnetGroup, 0, len(raws))
		for _, raw := range raws {
			var sg MemoryDBSubnetGroup
			if json.Unmarshal([]byte(raw), &sg) == nil {
				out = append(out, sg)
			}
		}
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"SubnetGroups": out})
		return true

	case "DeleteSubnetGroup":
		var req struct {
			SubnetGroupName string `json:"SubnetGroupName"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		var sg MemoryDBSubnetGroup
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMemoryDBSubnetGroup, req.SubnetGroupName, &sg); !ok {
			writeMemoryDBErr(w, http.StatusNotFound, "SubnetGroupNotFoundFault", "SubnetGroup not found: "+req.SubnetGroupName)
			return true
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindMemoryDBSubnetGroup, req.SubnetGroupName)
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"SubnetGroup": sg})
		return true

	case "CreateSnapshot":
		var req struct {
			ClusterName  string `json:"ClusterName"`
			SnapshotName string `json:"SnapshotName"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		if req.SnapshotName == "" || req.ClusterName == "" {
			writeMemoryDBErr(w, http.StatusBadRequest, "InvalidParameterValueException", "ClusterName and SnapshotName are required")
			return true
		}
		var cl MemoryDBCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMemoryDBCluster, req.ClusterName, &cl); ok && s.docker != nil && !isFakeDocker(s.docker) && cl.ContainerID != "" {
			_, _, _, _ = s.docker.Exec(ctx, cl.ContainerID, []string{"valkey-cli", "BGSAVE"})
		}
		sn := &MemoryDBSnapshot{
			Name:        req.SnapshotName,
			ARN:         fmt.Sprintf("arn:aws:memorydb:%s:%s:snapshot/%s", reg, acct, req.SnapshotName),
			ClusterName: req.ClusterName,
			Status:      "available",
			Source:      "manual",
			CreatedAt:   time.Now().UTC().Format(time.RFC3339),
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindMemoryDBSnapshot, sn.Name, sn)
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"Snapshot": sn})
		return true

	case "DescribeSnapshots":
		raws, _ := s.store.ListRaw(ctx, sid, acct, reg, kindMemoryDBSnapshot)
		out := make([]MemoryDBSnapshot, 0, len(raws))
		for _, raw := range raws {
			var sn MemoryDBSnapshot
			if json.Unmarshal([]byte(raw), &sn) == nil {
				out = append(out, sn)
			}
		}
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"Snapshots": out})
		return true

	case "DeleteSnapshot":
		var req struct {
			SnapshotName string `json:"SnapshotName"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		var sn MemoryDBSnapshot
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMemoryDBSnapshot, req.SnapshotName, &sn); !ok {
			writeMemoryDBErr(w, http.StatusNotFound, "SnapshotNotFoundFault", "Snapshot not found: "+req.SnapshotName)
			return true
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindMemoryDBSnapshot, req.SnapshotName)
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"Snapshot": sn})
		return true

	case "TagResource":
		var req struct {
			ResourceArn string `json:"ResourceArn"`
			Tags        []struct {
				Key   string `json:"Key"`
				Value string `json:"Value"`
			} `json:"Tags"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		tags := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindMemoryDBTags, req.ResourceArn, &tags)
		for _, t := range req.Tags {
			tags[t.Key] = t.Value
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindMemoryDBTags, req.ResourceArn, tags)
		list := make([]map[string]string, 0, len(tags))
		for k, v := range tags {
			list = append(list, map[string]string{"Key": k, "Value": v})
		}
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"TagList": list})
		return true

	case "ListTags":
		var req struct {
			ResourceArn string `json:"ResourceArn"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		tags := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindMemoryDBTags, req.ResourceArn, &tags)
		list := make([]map[string]string, 0, len(tags))
		for k, v := range tags {
			list = append(list, map[string]string{"Key": k, "Value": v})
		}
		writeMemoryDBJSON(w, http.StatusOK, map[string]any{"TagList": list})
		return true
	}
	return false
}
