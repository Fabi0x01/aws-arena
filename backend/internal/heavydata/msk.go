package heavydata

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindMSKCluster = "msk_cluster"
	kindMSKConfig  = "msk_config"
)

type MSKCluster struct {
	ClusterArn          string   `json:"clusterArn"`
	ClusterName         string   `json:"clusterName"`
	State               string   `json:"state"`
	ClusterType         string   `json:"clusterType,omitempty"`
	KafkaVersion        string   `json:"kafkaVersion,omitempty"`
	CreationTime        string   `json:"creationTime"`
	BootstrapBroker     string   `json:"_bootstrapBroker,omitempty"`
	HostBootstrapBroker string   `json:"_hostBootstrapBroker,omitempty"`
	HostPort            int      `json:"_hostPort,omitempty"`
	VpcID               string   `json:"_vpcId,omitempty"`
	SubnetID            string   `json:"_subnetId,omitempty"`
	SubnetIDs           []string `json:"_subnetIds,omitempty"`
	SecurityGroups      []string `json:"_securityGroups,omitempty"`
	PrivateIP           string   `json:"_privateIp,omitempty"`
	ContainerID         string   `json:"_containerId,omitempty"`
	AccountID           string   `json:"_accountId,omitempty"`
	Region              string   `json:"_region,omitempty"`
}

type MSKConfig struct {
	Arn              string `json:"arn"`
	Name             string `json:"name"`
	Description      string `json:"description,omitempty"`
	CreationTime     string `json:"creationTime"`
	ServerProperties string `json:"serverProperties,omitempty"`
}

type MSKService struct {
	store    *Store
	docker   dockerctl.Client
	ec2Store *ec2cp.Store
	rec      *reconciler.Reconciler
	mu       sync.Mutex
	onChange func(sid string)
}

func NewMSKService(store *Store, docker dockerctl.Client, ec2Store *ec2cp.Store) *MSKService {
	return &MSKService{store: store, docker: docker, ec2Store: ec2Store}
}

func (s *MSKService) SetOnChange(fn func(sid string)) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

func (s *MSKService) SetReconciler(r *reconciler.Reconciler) {
	s.mu.Lock()
	s.rec = r
	s.mu.Unlock()
}

func (s *MSKService) notify(sid string) {
	s.mu.Lock()
	fn := s.onChange
	s.mu.Unlock()
	if fn != nil {
		fn(sid)
	}
}

func mskImage() string {
	if env := strings.TrimSpace(os.Getenv("ARENA_MSK_IMAGE")); env != "" {
		return env
	}
	return "redpandadata/redpanda:v24.2.10"
}

func (s *MSKService) resolveSubnet(ctx context.Context, sid, acct string, preferred []string) (ec2cp.Subnet, bool) {
	if s.ec2Store == nil {
		return ec2cp.Subnet{}, false
	}
	for _, subID := range preferred {
		var sub ec2cp.Subnet
		if ok, _ := s.ec2Store.Get(ctx, sid, "subnet", subID, &sub); ok {
			return sub, true
		}
	}
	subs, _ := ec2cp.ListTypedByAccount[ec2cp.Subnet](ctx, s.ec2Store, sid, acct, "subnet")
	if len(subs) > 0 {
		return subs[0], true
	}
	return ec2cp.Subnet{}, false
}

func (s *MSKService) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.store == nil {
		return false
	}
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	if reg == "" {
		reg = "us-east-1"
	}

	switch p.Operation {
	case "CreateCluster", "CreateClusterV2":
		var rawMap map[string]any
		_ = json.Unmarshal(p.RawBody, &rawMap)
		clusterName := firstString(rawMap, "clusterName", "ClusterName")
		if strings.TrimSpace(clusterName) == "" {
			writeErr(w, http.StatusBadRequest, "BadRequestException", "clusterName is required")
			return true
		}
		clusterType := "PROVISIONED"
		kafkaVer := firstString(rawMap, "kafkaVersion", "KafkaVersion")
		var subnets, sgs []string
		// Parse Provisioned.BrokerNodeGroupInfo (camelCase or PascalCase)
		if bng := nestedMap(rawMap, "brokerNodeGroupInfo", "BrokerNodeGroupInfo"); bng != nil {
			subnets = append(subnets, strSlice(bng, "clientSubnets", "ClientSubnets")...)
			sgs = append(sgs, strSlice(bng, "securityGroups", "SecurityGroups")...)
		}
		if prov := nestedMap(rawMap, "provisioned", "Provisioned"); prov != nil {
			if kafkaVer == "" {
				kafkaVer = firstString(prov, "kafkaVersion", "KafkaVersion")
			}
			if bng := nestedMap(prov, "brokerNodeGroupInfo", "BrokerNodeGroupInfo"); bng != nil {
				subnets = append(subnets, strSlice(bng, "clientSubnets", "ClientSubnets")...)
				sgs = append(sgs, strSlice(bng, "securityGroups", "SecurityGroups")...)
			}
		}
		// Parse Serverless.VpcConfigs (camelCase or PascalCase)
		if sl := nestedMap(rawMap, "serverless", "Serverless"); sl != nil {
			clusterType = "SERVERLESS"
			if vcfgs := mapSlice(sl, "vpcConfigs", "VpcConfigs"); len(vcfgs) > 0 {
				subnets = append(subnets, strSlice(vcfgs[0], "subnetIds", "SubnetIds")...)
				sgs = append(sgs, strSlice(vcfgs[0], "securityGroupIds", "SecurityGroupIds")...)
			}
		}
		if kafkaVer == "" {
			kafkaVer = "3.7.x"
		}

		suffix := randHex(8)
		arn := fmt.Sprintf("arn:aws:kafka:%s:%s:cluster/%s/%s", reg, acct, clusterName, suffix)
		brokerHost := fmt.Sprintf("%s.%s.kafka.%s.amazonaws.com", clusterName, sid[:min(8, len(sid))], reg)
		broker := brokerHost + ":9092"

		sub, hasSub := s.resolveSubnet(ctx, sid, acct, subnets)
		vpcID, subID, privIP := "", "", "127.0.0.1"
		if hasSub {
			vpcID = sub.VpcID
			subID = sub.ID
			used := s.ec2Store.UsedSubnetIPs(ctx, sid, sub.ID)
			if ip, err := ec2cp.AllocateNextIP(sub.CidrBlock, used); err == nil {
				privIP = ip
			}
		}

		hostPort := 0
		hostBroker := ""
		containerID := ""
		if s.docker != nil {
			img := mskImage()
			if !isFakeHDDocker(s.docker) && !s.docker.ImageExists(ctx, img) {
				pullCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
				err := s.docker.PullImage(pullCtx, img, "")
				cancel()
				if err != nil {
					writeErr(w, http.StatusInternalServerError, "InternalServerErrorException", "pull MSK Redpanda image failed: "+err.Error())
					return true
				}
			}
			hostPort = allocFreePort()
			if hostPort > 0 {
				hostBroker = fmt.Sprintf("127.0.0.1:%d", hostPort)
			}
			advExt := hostBroker
			if advExt == "" {
				advExt = "127.0.0.1:19092"
			}
			spec := dockerctl.ContainerSpec{
				Name:  fmt.Sprintf("aws-arena-msk-%s-%s", sid, suffix),
				Image: img,
				Cmd: []string{
					"redpanda", "start",
					"--smp", "1",
					"--memory", "256M",
					"--overprovisioned",
					"--node-id", "0",
					"--kafka-addr", "internal://0.0.0.0:9092,external://0.0.0.0:19092",
					"--advertise-kafka-addr", fmt.Sprintf("internal://%s:9092,external://%s", brokerHost, advExt),
				},
				MemoryBytes: 512 << 20,
				CPUs:        1.0,
				Labels: map[string]string{
					"aws-arena.session": sid,
					"aws-arena.role":    "msk",
					"aws-arena.msk-id":  suffix,
					"aws-arena.account": acct,
					"aws-arena.region":  reg,
				},
			}
			if hostPort > 0 {
				spec.PortBindings = map[string]string{
					"19092/tcp": hostBroker,
				}
			}
			if hasSub {
				spec.Network = fmt.Sprintf("aws-arena-%s-%s", sid, sub.ID)
				spec.IP = privIP
				if sub.RouterIP != "" {
					spec.DNS = []string{sub.RouterIP}
				}
			}
			cid, err := s.docker.RunContainer(ctx, spec)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "InternalServerErrorException", "start MSK container failed: "+err.Error())
				return true
			}
			containerID = cid
			s.mu.Lock()
			rec := s.rec
			s.mu.Unlock()
			if rec != nil && hasSub && sub.RouterIP != "" && len(sgs) > 0 {
				if err := rec.ApplyECSTaskSecurityGroups(ctx, sid, acct, cid, sub.RouterIP, sgs, nil); err != nil {
					log.Printf("msk %s: apply SG warning: %v", clusterName, err)
				}
			}
		}

		cl := MSKCluster{
			ClusterArn:          arn,
			ClusterName:         clusterName,
			State:               "ACTIVE",
			ClusterType:         clusterType,
			KafkaVersion:        kafkaVer,
			CreationTime:        time.Now().UTC().Format(time.RFC3339),
			BootstrapBroker:     broker,
			HostBootstrapBroker: hostBroker,
			HostPort:            hostPort,
			VpcID:               vpcID,
			SubnetID:            subID,
			SubnetIDs:           subnets,
			SecurityGroups:      sgs,
			PrivateIP:           privIP,
			ContainerID:         containerID,
			AccountID:           acct,
			Region:              reg,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindMSKCluster, arn, cl)
		s.notify(sid)
		writeJSON(w, http.StatusOK, map[string]any{"clusterArn": cl.ClusterArn, "clusterName": cl.ClusterName, "state": cl.State, "clusterType": cl.ClusterType})
		return true

	case "ListClusters", "ListClustersV2":
		list, _ := ListTyped[MSKCluster](ctx, s.store, sid, acct, reg, kindMSKCluster)
		writeJSON(w, http.StatusOK, map[string]any{"clusterInfoList": list})
		return true

	case "DescribeCluster", "DescribeClusterV2":
		arn := extractPathARN(r.URL.EscapedPath(), "/clusters/")
		var cl MSKCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMSKCluster, arn, &cl); !ok {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Cluster not found: "+arn)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"clusterInfo": cl})
		return true

	case "GetBootstrapBrokers":
		arn := extractPathARN(r.URL.EscapedPath(), "/clusters/")
		arn = strings.TrimSuffix(arn, "/bootstrap-brokers")
		var cl MSKCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMSKCluster, arn, &cl); !ok {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Cluster not found: "+arn)
			return true
		}
		out := map[string]any{
			"bootstrapBrokerString":        cl.BootstrapBroker,
			"bootstrapBrokerStringTls":     cl.BootstrapBroker,
			"bootstrapBrokerStringSaslIam": cl.BootstrapBroker,
		}
		if cl.HostBootstrapBroker != "" {
			out["bootstrapBrokerStringPublicSaslIam"] = cl.HostBootstrapBroker
			out["bootstrapBrokerStringPublicTls"] = cl.HostBootstrapBroker
		}
		writeJSON(w, http.StatusOK, out)
		return true

	case "DeleteCluster":
		arn := extractPathARN(r.URL.EscapedPath(), "/clusters/")
		var cl MSKCluster
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMSKCluster, arn, &cl); ok && cl.ContainerID != "" && s.docker != nil {
			_ = s.docker.StopRemoveContainer(ctx, cl.ContainerID)
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindMSKCluster, arn)
		s.notify(sid)
		writeJSON(w, http.StatusOK, map[string]any{"clusterArn": arn, "state": "DELETING"})
		return true

	case "CreateConfiguration":
		var req struct {
			Name             string `json:"name"`
			Description      string `json:"description"`
			ServerProperties string `json:"serverProperties"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		arn := fmt.Sprintf("arn:aws:kafka:%s:%s:configuration/%s/%s", reg, acct, req.Name, randHex(8))
		cfg := MSKConfig{Arn: arn, Name: req.Name, Description: req.Description, CreationTime: time.Now().UTC().Format(time.RFC3339), ServerProperties: req.ServerProperties}
		_ = s.store.Put(ctx, sid, acct, reg, kindMSKConfig, arn, cfg)
		writeJSON(w, http.StatusOK, cfg)
		return true

	case "ListConfigurations":
		list, _ := ListTyped[MSKConfig](ctx, s.store, sid, acct, reg, kindMSKConfig)
		writeJSON(w, http.StatusOK, map[string]any{"configurations": list})
		return true

	case "DescribeConfiguration":
		arn := extractPathARN(r.URL.EscapedPath(), "/configurations/")
		var cfg MSKConfig
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMSKConfig, arn, &cfg); !ok {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Configuration not found")
			return true
		}
		writeJSON(w, http.StatusOK, cfg)
		return true

	case "DeleteConfiguration":
		arn := extractPathARN(r.URL.EscapedPath(), "/configurations/")
		_ = s.store.Delete(ctx, sid, acct, reg, kindMSKConfig, arn)
		writeJSON(w, http.StatusOK, map[string]any{"arn": arn, "state": "DELETING"})
		return true
	}
	return false
}

func (s *MSKService) ActiveSGMembers(ctx context.Context, sid, acctID string) map[string][]string {
	list, _ := ListTyped[MSKCluster](ctx, s.store, sid, acctID, "", kindMSKCluster)
	out := map[string][]string{}
	for _, cl := range list {
		if cl.PrivateIP == "" || cl.PrivateIP == "127.0.0.1" {
			continue
		}
		for _, sg := range cl.SecurityGroups {
			out[sg] = append(out[sg], cl.PrivateIP)
		}
	}
	return out
}

func (s *MSKService) DNSRecordsForVPC(ctx context.Context, sid, acctID, vpcID string) []reconciler.Route53Record {
	list, _ := ListTyped[MSKCluster](ctx, s.store, sid, acctID, "", kindMSKCluster)
	var out []reconciler.Route53Record
	for _, cl := range list {
		if cl.VpcID == vpcID && cl.PrivateIP != "" {
			host, _, _ := strings.Cut(cl.BootstrapBroker, ":")
			out = append(out, reconciler.Route53Record{Name: host, Type: "A", Values: []string{cl.PrivateIP}})
		}
	}
	return out
}

func (s *MSKService) UsedSubnetIPs(ctx context.Context, sid, subnetID string) []string {
	rows, err := s.store.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM dataplane_resources WHERE session_id=? AND kind=?`, sid, kindMSKCluster)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var cl MSKCluster
			if json.Unmarshal([]byte(raw), &cl) == nil && cl.SubnetID == subnetID && cl.PrivateIP != "" && cl.PrivateIP != "127.0.0.1" {
				out = append(out, cl.PrivateIP)
			}
		}
	}
	return out
}

func (s *MSKService) forEachSessionCluster(ctx context.Context, sid string, fn func(MSKCluster)) {
	rows, err := s.store.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM dataplane_resources WHERE session_id=? AND kind=?`, sid, kindMSKCluster)
	if err != nil {
		return
	}
	defer rows.Close()
	var list []MSKCluster
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var cl MSKCluster
			if json.Unmarshal([]byte(raw), &cl) == nil {
				list = append(list, cl)
			}
		}
	}
	for _, cl := range list {
		fn(cl)
	}
}

func (s *MSKService) PauseSession(ctx context.Context, sid string) error {
	if s.docker == nil {
		return nil
	}
	s.forEachSessionCluster(ctx, sid, func(cl MSKCluster) {
		if cl.ContainerID != "" {
			_ = s.docker.PauseContainer(ctx, cl.ContainerID)
		}
	})
	return nil
}

func (s *MSKService) ResumeSession(ctx context.Context, sid string) error {
	if s.docker == nil {
		return nil
	}
	s.forEachSessionCluster(ctx, sid, func(cl MSKCluster) {
		if cl.ContainerID != "" {
			_ = s.docker.UnpauseContainer(ctx, cl.ContainerID)
		}
	})
	return nil
}

func (s *MSKService) StopSession(ctx context.Context, sid string) error {
	if s.docker == nil {
		return nil
	}
	s.forEachSessionCluster(ctx, sid, func(cl MSKCluster) {
		if cl.ContainerID != "" {
			_ = s.docker.StopRemoveContainer(ctx, cl.ContainerID)
		}
	})
	return nil
}

func extractPathARN(escapedPath, marker string) string {
	idx := strings.Index(escapedPath, marker)
	if idx < 0 {
		return ""
	}
	raw := escapedPath[idx+len(marker):]
	if unesc, err := url.PathUnescape(raw); err == nil {
		return unesc
	}
	return raw
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func nestedMap(m map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		if nm, ok := m[k].(map[string]any); ok {
			return nm
		}
	}
	return nil
}

func mapSlice(m map[string]any, keys ...string) []map[string]any {
	for _, k := range keys {
		arr, ok := m[k].([]any)
		if !ok {
			continue
		}
		out := make([]map[string]any, 0, len(arr))
		for _, e := range arr {
			if nm, ok := e.(map[string]any); ok {
				out = append(out, nm)
			}
		}
		return out
	}
	return nil
}

func strSlice(m map[string]any, keys ...string) []string {
	for _, k := range keys {
		arr, ok := m[k].([]any)
		if !ok {
			continue
		}
		out := make([]string, 0, len(arr))
		for _, e := range arr {
			if s, ok := e.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}
