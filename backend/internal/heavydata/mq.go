package heavydata

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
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
	kindMQBroker = "mq_broker"
	kindMQConfig = "mq_config"
)

type MQBroker struct {
	BrokerId           string           `json:"brokerId"`
	BrokerArn          string           `json:"brokerArn"`
	BrokerName         string           `json:"brokerName"`
	BrokerState        string           `json:"brokerState"`
	EngineType         string           `json:"engineType"`
	EngineVersion      string           `json:"engineVersion,omitempty"`
	DeploymentMode     string           `json:"deploymentMode,omitempty"`
	HostInstanceType   string           `json:"hostInstanceType,omitempty"`
	PubliclyAccessible bool             `json:"publiclyAccessible"`
	BrokerInstances    []map[string]any `json:"brokerInstances,omitempty"`
	Users              []map[string]any `json:"users,omitempty"` // usernames only; passwords never returned
	VpcID              string           `json:"_vpcId,omitempty"`
	SubnetID           string           `json:"_subnetId,omitempty"`
	SubnetIDs          []string         `json:"_subnetIds,omitempty"`
	SecurityGroups     []string         `json:"_securityGroups,omitempty"`
	PrivateIP          string           `json:"_privateIp,omitempty"`
	EndpointHost       string           `json:"_endpointHost,omitempty"`
	HostPort           int              `json:"_hostPort,omitempty"`
	ConsoleHostPort    int              `json:"_consoleHostPort,omitempty"`
	ContainerID        string           `json:"_containerId,omitempty"`
	AccountID          string           `json:"_accountId,omitempty"`
	Region             string           `json:"_region,omitempty"`
}

type MQConfig struct {
	Id            string `json:"id"`
	Arn           string `json:"arn"`
	Name          string `json:"name"`
	EngineType    string `json:"engineType"`
	EngineVersion string `json:"engineVersion,omitempty"`
	Description   string `json:"description,omitempty"`
	Created       string `json:"created"`
}

type MQService struct {
	store    *Store
	docker   dockerctl.Client
	ec2Store *ec2cp.Store
	rec      *reconciler.Reconciler
	mu       sync.Mutex
	onChange func(sid string)
}

func NewMQService(store *Store, docker dockerctl.Client, ec2Store *ec2cp.Store) *MQService {
	return &MQService{store: store, docker: docker, ec2Store: ec2Store}
}

func (s *MQService) SetOnChange(fn func(sid string)) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

func (s *MQService) SetReconciler(r *reconciler.Reconciler) {
	s.mu.Lock()
	s.rec = r
	s.mu.Unlock()
}

func (s *MQService) notify(sid string) {
	s.mu.Lock()
	fn := s.onChange
	s.mu.Unlock()
	if fn != nil {
		fn(sid)
	}
}

func mqImage(engineType string) (image string, brokerPort, consolePort int, proto string) {
	if strings.EqualFold(engineType, "ACTIVEMQ") {
		img := strings.TrimSpace(os.Getenv("ARENA_MQ_ACTIVEMQ_IMAGE"))
		if img == "" {
			img = "apache/activemq-artemis:2.37.0-alpine"
		}
		return img, 61616, 8161, "tcp"
	}
	img := strings.TrimSpace(os.Getenv("ARENA_MQ_RABBITMQ_IMAGE"))
	if img == "" {
		img = "rabbitmq:3.13-management-alpine"
	}
	return img, 5672, 15672, "amqp"
}

func allocFreePort() int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func isFakeHDDocker(d dockerctl.Client) bool {
	_, ok := d.(*dockerctl.FakeClient)
	return ok
}

func (s *MQService) resolveSubnet(ctx context.Context, sid, acct string, preferred []string) (ec2cp.Subnet, bool) {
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

func (s *MQService) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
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
	case "CreateBroker":
		var req struct {
			BrokerName         string   `json:"brokerName"`
			EngineType         string   `json:"engineType"`
			EngineVersion      string   `json:"engineVersion"`
			DeploymentMode     string   `json:"deploymentMode"`
			HostInstanceType   string   `json:"hostInstanceType"`
			PubliclyAccessible *bool    `json:"publiclyAccessible"`
			SubnetIds          []string `json:"subnetIds"`
			SecurityGroups     []string `json:"securityGroups"`
			Users              []struct {
				Username string `json:"username"`
				Password string `json:"password"`
			} `json:"users"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if strings.TrimSpace(req.BrokerName) == "" {
			writeErr(w, http.StatusBadRequest, "BadRequestException", "brokerName is required")
			return true
		}
		if req.EngineType == "" {
			req.EngineType = "RABBITMQ"
		}
		if req.DeploymentMode == "" {
			req.DeploymentMode = "SINGLE_INSTANCE"
		}
		public := true
		if req.PubliclyAccessible != nil {
			public = *req.PubliclyAccessible
		}

		id := "b-" + randHex(8)
		arn := fmt.Sprintf("arn:aws:mq:%s:%s:broker:%s:%s", reg, acct, req.BrokerName, id)
		host := fmt.Sprintf("%s.mq.%s.amazonaws.com", id, reg)
		img, brokerPort, consolePort, proto := mqImage(req.EngineType)

		adminUser, adminPass := "admin", "ArenaBroker123!"
		safeUsers := make([]map[string]any, 0, len(req.Users))
		for i, u := range req.Users {
			if u.Username != "" {
				safeUsers = append(safeUsers, map[string]any{"username": u.Username, "consoleAccess": true})
				if i == 0 {
					adminUser = u.Username
					if u.Password != "" {
						adminPass = u.Password
					}
				}
			}
		}
		if len(safeUsers) == 0 {
			safeUsers = append(safeUsers, map[string]any{"username": adminUser, "consoleAccess": true})
		}

		sub, hasSub := s.resolveSubnet(ctx, sid, acct, req.SubnetIds)
		vpcID, subID, privIP := "", "", "127.0.0.1"
		if hasSub {
			vpcID = sub.VpcID
			subID = sub.ID
			used := s.ec2Store.UsedSubnetIPs(ctx, sid, sub.ID)
			if ip, err := ec2cp.AllocateNextIP(sub.CidrBlock, used); err == nil {
				privIP = ip
			}
		}

		hostPort, consoleHostPort := 0, 0
		containerID := ""
		if s.docker != nil {
			if !isFakeHDDocker(s.docker) && !s.docker.ImageExists(ctx, img) {
				pullCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
				err := s.docker.PullImage(pullCtx, img, "")
				cancel()
				if err != nil {
					writeErr(w, http.StatusInternalServerError, "InternalServerErrorException", "pull MQ image failed: "+err.Error())
					return true
				}
			}
			var env []string
			if strings.EqualFold(req.EngineType, "ACTIVEMQ") {
				env = []string{"ARTEMIS_USER=" + adminUser, "ARTEMIS_PASSWORD=" + adminPass}
			} else {
				env = []string{"RABBITMQ_DEFAULT_USER=" + adminUser, "RABBITMQ_DEFAULT_PASS=" + adminPass}
			}
			spec := dockerctl.ContainerSpec{
				Name:        fmt.Sprintf("aws-arena-mq-%s-%s", sid, id),
				Image:       img,
				Env:         env,
				MemoryBytes: 512 << 20,
				CPUs:        1.0,
				Labels: map[string]string{
					"aws-arena.session": sid,
					"aws-arena.role":    "mq",
					"aws-arena.mq-id":   id,
					"aws-arena.account": acct,
					"aws-arena.region":  reg,
				},
			}
			if public {
				hostPort = allocFreePort()
				consoleHostPort = allocFreePort()
				if hostPort > 0 && consoleHostPort > 0 {
					spec.PortBindings = map[string]string{
						fmt.Sprintf("%d/tcp", brokerPort):  fmt.Sprintf("127.0.0.1:%d", hostPort),
						fmt.Sprintf("%d/tcp", consolePort): fmt.Sprintf("127.0.0.1:%d", consoleHostPort),
					}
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
				writeErr(w, http.StatusInternalServerError, "InternalServerErrorException", "start MQ container failed: "+err.Error())
				return true
			}
			containerID = cid
			s.mu.Lock()
			rec := s.rec
			s.mu.Unlock()
			if rec != nil && hasSub && sub.RouterIP != "" && len(req.SecurityGroups) > 0 {
				if err := rec.ApplyECSTaskSecurityGroups(ctx, sid, acct, cid, sub.RouterIP, req.SecurityGroups, nil); err != nil {
					log.Printf("mq %s: apply SG warning: %v", id, err)
				}
			}
		}

		endpoints := []string{fmt.Sprintf("%s://%s:%d", proto, host, brokerPort)}
		consoleURL := fmt.Sprintf("http://%s:%d", host, consolePort)
		if hostPort > 0 {
			endpoints = append(endpoints, fmt.Sprintf("%s://127.0.0.1:%d", proto, hostPort))
		}
		if consoleHostPort > 0 {
			consoleURL = fmt.Sprintf("http://127.0.0.1:%d", consoleHostPort)
		}

		br := MQBroker{
			BrokerId:           id,
			BrokerArn:          arn,
			BrokerName:         req.BrokerName,
			BrokerState:        "RUNNING",
			EngineType:         strings.ToUpper(req.EngineType),
			EngineVersion:      req.EngineVersion,
			DeploymentMode:     req.DeploymentMode,
			HostInstanceType:   req.HostInstanceType,
			PubliclyAccessible: public,
			Users:              safeUsers,
			BrokerInstances: []map[string]any{
				{
					"consoleURL": consoleURL,
					"endpoints":  endpoints,
					"ipAddress":  privIP,
				},
			},
			VpcID:           vpcID,
			SubnetID:        subID,
			SubnetIDs:       req.SubnetIds,
			SecurityGroups:  req.SecurityGroups,
			PrivateIP:       privIP,
			EndpointHost:    host,
			HostPort:        hostPort,
			ConsoleHostPort: consoleHostPort,
			ContainerID:     containerID,
			AccountID:       acct,
			Region:          reg,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindMQBroker, id, br)
		s.notify(sid)
		writeJSON(w, http.StatusOK, map[string]any{"brokerArn": br.BrokerArn, "brokerId": br.BrokerId})
		return true

	case "ListBrokers":
		list, _ := ListTyped[MQBroker](ctx, s.store, sid, acct, reg, kindMQBroker)
		summaries := make([]map[string]any, 0, len(list))
		for _, b := range list {
			summaries = append(summaries, map[string]any{
				"brokerArn":        b.BrokerArn,
				"brokerId":         b.BrokerId,
				"brokerName":       b.BrokerName,
				"brokerState":      b.BrokerState,
				"engineType":       b.EngineType,
				"deploymentMode":   b.DeploymentMode,
				"hostInstanceType": b.HostInstanceType,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"brokerSummaries": summaries})
		return true

	case "DescribeBroker":
		id := extractPathARN(r.URL.EscapedPath(), "/brokers/")
		var br MQBroker
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMQBroker, id, &br); !ok {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Broker not found: "+id)
			return true
		}
		writeJSON(w, http.StatusOK, br)
		return true

	case "UpdateBroker":
		id := extractPathARN(r.URL.EscapedPath(), "/brokers/")
		var req struct {
			EngineVersion    string   `json:"engineVersion"`
			HostInstanceType string   `json:"hostInstanceType"`
			SecurityGroups   []string `json:"securityGroups"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var br MQBroker
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMQBroker, id, &br); !ok {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Broker not found")
			return true
		}
		if req.EngineVersion != "" {
			br.EngineVersion = req.EngineVersion
		}
		if req.HostInstanceType != "" {
			br.HostInstanceType = req.HostInstanceType
		}
		if req.SecurityGroups != nil {
			br.SecurityGroups = req.SecurityGroups
			s.mu.Lock()
			rec := s.rec
			s.mu.Unlock()
			if rec != nil && br.ContainerID != "" && br.SubnetID != "" && s.ec2Store != nil {
				var sub ec2cp.Subnet
				if ok, _ := s.ec2Store.Get(ctx, sid, "subnet", br.SubnetID, &sub); ok && sub.RouterIP != "" {
					_ = rec.ApplyECSTaskSecurityGroups(ctx, sid, acct, br.ContainerID, sub.RouterIP, br.SecurityGroups, nil)
				}
			}
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindMQBroker, id, br)
		s.notify(sid)
		writeJSON(w, http.StatusOK, map[string]any{"brokerId": id, "engineVersion": br.EngineVersion, "hostInstanceType": br.HostInstanceType, "securityGroups": br.SecurityGroups})
		return true

	case "DeleteBroker":
		id := extractPathARN(r.URL.EscapedPath(), "/brokers/")
		var br MQBroker
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMQBroker, id, &br); ok && br.ContainerID != "" && s.docker != nil {
			_ = s.docker.StopRemoveContainer(ctx, br.ContainerID)
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindMQBroker, id)
		s.notify(sid)
		writeJSON(w, http.StatusOK, map[string]any{"brokerId": id})
		return true

	case "RebootBroker":
		id := strings.TrimSuffix(extractPathARN(r.URL.EscapedPath(), "/brokers/"), "/reboot")
		var br MQBroker
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMQBroker, id, &br); !ok {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Broker not found: "+id)
			return true
		}
		if br.ContainerID != "" && s.docker != nil {
			br.BrokerState = "REBOOT_IN_PROGRESS"
			_ = s.store.Put(ctx, sid, acct, reg, kindMQBroker, id, br)
			if err := s.docker.RestartContainer(ctx, br.ContainerID); err != nil {
				writeErr(w, http.StatusInternalServerError, "InternalServerErrorException", "reboot failed: "+err.Error())
				return true
			}
			br.BrokerState = "RUNNING"
			_ = s.store.Put(ctx, sid, acct, reg, kindMQBroker, id, br)
		}
		writeJSON(w, http.StatusOK, map[string]any{"brokerId": id})
		return true

	case "CreateConfiguration":
		var req struct {
			Name          string `json:"name"`
			EngineType    string `json:"engineType"`
			EngineVersion string `json:"engineVersion"`
			Description   string `json:"description"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		id := "c-" + randHex(8)
		cfg := MQConfig{Id: id, Arn: fmt.Sprintf("arn:aws:mq:%s:%s:configuration:%s", reg, acct, id), Name: req.Name, EngineType: req.EngineType, EngineVersion: req.EngineVersion, Description: req.Description, Created: time.Now().UTC().Format(time.RFC3339)}
		_ = s.store.Put(ctx, sid, acct, reg, kindMQConfig, id, cfg)
		writeJSON(w, http.StatusOK, cfg)
		return true

	case "ListConfigurations":
		list, _ := ListTyped[MQConfig](ctx, s.store, sid, acct, reg, kindMQConfig)
		writeJSON(w, http.StatusOK, map[string]any{"configurations": list})
		return true

	case "DescribeConfiguration":
		id := extractPathARN(r.URL.EscapedPath(), "/configurations/")
		var cfg MQConfig
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMQConfig, id, &cfg); !ok {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Configuration not found")
			return true
		}
		writeJSON(w, http.StatusOK, cfg)
		return true

	case "UpdateConfiguration":
		id := extractPathARN(r.URL.EscapedPath(), "/configurations/")
		var cfg MQConfig
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindMQConfig, id, &cfg); !ok {
			writeErr(w, http.StatusNotFound, "NotFoundException", "Configuration not found")
			return true
		}
		writeJSON(w, http.StatusOK, cfg)
		return true
	}
	return false
}

func (s *MQService) ActiveSGMembers(ctx context.Context, sid, acctID string) map[string][]string {
	list, _ := ListTyped[MQBroker](ctx, s.store, sid, acctID, "", kindMQBroker)
	out := map[string][]string{}
	for _, b := range list {
		if b.PrivateIP == "" || b.PrivateIP == "127.0.0.1" {
			continue
		}
		for _, sg := range b.SecurityGroups {
			out[sg] = append(out[sg], b.PrivateIP)
		}
	}
	return out
}

func (s *MQService) DNSRecordsForVPC(ctx context.Context, sid, acctID, vpcID string) []reconciler.Route53Record {
	list, _ := ListTyped[MQBroker](ctx, s.store, sid, acctID, "", kindMQBroker)
	var out []reconciler.Route53Record
	for _, b := range list {
		if b.VpcID == vpcID && b.PrivateIP != "" && b.EndpointHost != "" {
			out = append(out, reconciler.Route53Record{Name: b.EndpointHost, Type: "A", Values: []string{b.PrivateIP}})
		}
	}
	return out
}

func (s *MQService) UsedSubnetIPs(ctx context.Context, sid, subnetID string) []string {
	rows, err := s.store.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM dataplane_resources WHERE session_id=? AND kind=?`, sid, kindMQBroker)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var b MQBroker
			if json.Unmarshal([]byte(raw), &b) == nil && b.SubnetID == subnetID && b.PrivateIP != "" && b.PrivateIP != "127.0.0.1" {
				out = append(out, b.PrivateIP)
			}
		}
	}
	return out
}

func (s *MQService) forEachSessionBroker(ctx context.Context, sid string, fn func(MQBroker)) {
	rows, err := s.store.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM dataplane_resources WHERE session_id=? AND kind=?`, sid, kindMQBroker)
	if err != nil {
		return
	}
	defer rows.Close()
	var list []MQBroker
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var b MQBroker
			if json.Unmarshal([]byte(raw), &b) == nil {
				list = append(list, b)
			}
		}
	}
	for _, b := range list {
		fn(b)
	}
}

func (s *MQService) PauseSession(ctx context.Context, sid string) error {
	if s.docker == nil {
		return nil
	}
	s.forEachSessionBroker(ctx, sid, func(b MQBroker) {
		if b.ContainerID != "" {
			_ = s.docker.PauseContainer(ctx, b.ContainerID)
		}
	})
	return nil
}

func (s *MQService) ResumeSession(ctx context.Context, sid string) error {
	if s.docker == nil {
		return nil
	}
	s.forEachSessionBroker(ctx, sid, func(b MQBroker) {
		if b.ContainerID != "" {
			_ = s.docker.UnpauseContainer(ctx, b.ContainerID)
		}
	})
	return nil
}

func (s *MQService) StopSession(ctx context.Context, sid string) error {
	if s.docker == nil {
		return nil
	}
	s.forEachSessionBroker(ctx, sid, func(b MQBroker) {
		if b.ContainerID != "" {
			_ = s.docker.StopRemoveContainer(ctx, b.ContainerID)
		}
	})
	return nil
}
