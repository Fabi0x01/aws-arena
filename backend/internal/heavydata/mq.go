package heavydata

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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
	BrokerId         string   `json:"brokerId"`
	BrokerArn        string   `json:"brokerArn"`
	BrokerName       string   `json:"brokerName"`
	BrokerState      string   `json:"brokerState"`
	EngineType       string   `json:"engineType"`
	EngineVersion    string   `json:"engineVersion,omitempty"`
	HostInstanceType string   `json:"hostInstanceType,omitempty"`
	BrokerInstances  []map[string]any `json:"brokerInstances,omitempty"`
	VpcID            string   `json:"_vpcId,omitempty"`
	SubnetIDs        []string `json:"_subnetIds,omitempty"`
	SecurityGroups   []string `json:"_securityGroups,omitempty"`
	PrivateIP        string   `json:"_privateIp,omitempty"`
	EndpointHost     string   `json:"_endpointHost,omitempty"`
	ContainerID      string   `json:"_containerId,omitempty"`
	AccountID        string   `json:"_accountId,omitempty"`
	Region           string   `json:"_region,omitempty"`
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

func (s *MQService) notify(sid string) {
	s.mu.Lock()
	fn := s.onChange
	s.mu.Unlock()
	if fn != nil {
		fn(sid)
	}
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
			BrokerName       string   `json:"brokerName"`
			EngineType       string   `json:"engineType"`
			EngineVersion    string   `json:"engineVersion"`
			HostInstanceType string   `json:"hostInstanceType"`
			SubnetIds        []string `json:"subnetIds"`
			SecurityGroups   []string `json:"securityGroups"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.EngineType == "" {
			req.EngineType = "RABBITMQ"
		}
		id := "b-" + randHex(8)
		arn := fmt.Sprintf("arn:aws:mq:%s:%s:broker:%s:%s", reg, acct, req.BrokerName, id)
		host := fmt.Sprintf("%s.mq.%s.amazonaws.com", id, reg)
		port := 5671
		proto := "amqps"
		if strings.EqualFold(req.EngineType, "ACTIVEMQ") {
			port = 61617
			proto = "ssl"
		}
		vpcID := ""
		if len(req.SubnetIds) > 0 && s.ec2Store != nil {
			var sub ec2cp.Subnet
			if ok, _ := s.ec2Store.Get(ctx, sid, "subnet", req.SubnetIds[0], &sub); ok {
				vpcID = sub.VpcID
			}
		}
		br := MQBroker{
			BrokerId:         id,
			BrokerArn:        arn,
			BrokerName:       req.BrokerName,
			BrokerState:      "RUNNING",
			EngineType:       req.EngineType,
			EngineVersion:    req.EngineVersion,
			HostInstanceType: req.HostInstanceType,
			BrokerInstances: []map[string]any{
				{
					"consoleURL": fmt.Sprintf("https://%s:15671", host),
					"endpoints":  []string{fmt.Sprintf("%s://%s:%d", proto, host, port)},
				},
			},
			VpcID:          vpcID,
			SubnetIDs:      req.SubnetIds,
			SecurityGroups: req.SecurityGroups,
			PrivateIP:      "127.0.0.1",
			EndpointHost:   host,
			AccountID:      acct,
			Region:         reg,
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
			EngineVersion    string `json:"engineVersion"`
			HostInstanceType string `json:"hostInstanceType"`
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
		_ = s.store.Put(ctx, sid, acct, reg, kindMQBroker, id, br)
		writeJSON(w, http.StatusOK, map[string]any{"brokerId": id, "engineVersion": br.EngineVersion, "hostInstanceType": br.HostInstanceType})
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
		if b.PrivateIP == "" {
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

func (s *MQService) PauseSession(ctx context.Context, sid string) error { return nil }
func (s *MQService) ResumeSession(ctx context.Context, sid string) error { return nil }
func (s *MQService) StopSession(ctx context.Context, sid string) error { return nil }
