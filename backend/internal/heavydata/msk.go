package heavydata

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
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
	ClusterArn      string   `json:"clusterArn"`
	ClusterName     string   `json:"clusterName"`
	State           string   `json:"state"`
	ClusterType     string   `json:"clusterType,omitempty"`
	CreationTime    string   `json:"creationTime"`
	BootstrapBroker string   `json:"_bootstrapBroker,omitempty"`
	VpcID           string   `json:"_vpcId,omitempty"`
	SubnetIDs       []string `json:"_subnetIds,omitempty"`
	SecurityGroups  []string `json:"_securityGroups,omitempty"`
	PrivateIP       string   `json:"_privateIp,omitempty"`
	ContainerID     string   `json:"_containerId,omitempty"`
	AccountID       string   `json:"_accountId,omitempty"`
	Region          string   `json:"_region,omitempty"`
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

func (s *MSKService) notify(sid string) {
	s.mu.Lock()
	fn := s.onChange
	s.mu.Unlock()
	if fn != nil {
		fn(sid)
	}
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
		var req struct {
			ClusterName      string `json:"clusterName"`
			Provisioned      struct {
				BrokerNodeGroupInfo struct {
					ClientSubnets  []string `json:"clientSubnets"`
					SecurityGroups []string `json:"securityGroups"`
				} `json:"brokerNodeGroupInfo"`
			} `json:"provisioned"`
			BrokerNodeGroupInfo struct {
				ClientSubnets  []string `json:"clientSubnets"`
				SecurityGroups []string `json:"securityGroups"`
			} `json:"brokerNodeGroupInfo"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if strings.TrimSpace(req.ClusterName) == "" {
			writeErr(w, http.StatusBadRequest, "BadRequestException", "clusterName is required")
			return true
		}
		subnets := req.BrokerNodeGroupInfo.ClientSubnets
		sgs := req.BrokerNodeGroupInfo.SecurityGroups
		if len(subnets) == 0 {
			subnets = req.Provisioned.BrokerNodeGroupInfo.ClientSubnets
			sgs = req.Provisioned.BrokerNodeGroupInfo.SecurityGroups
		}
		arn := fmt.Sprintf("arn:aws:kafka:%s:%s:cluster/%s/%s", reg, acct, req.ClusterName, randHex(8))
		ip := "127.0.0.1"
		vpcID := ""
		if len(subnets) > 0 && s.ec2Store != nil {
			var sub ec2cp.Subnet
			if ok, _ := s.ec2Store.Get(ctx, sid, "subnet", subnets[0], &sub); ok {
				vpcID = sub.VpcID
			}
		}
		broker := fmt.Sprintf("%s.%s.kafka.%s.amazonaws.com:9092", req.ClusterName, sid[:min(8, len(sid))], reg)
		cl := MSKCluster{
			ClusterArn:      arn,
			ClusterName:     req.ClusterName,
			State:           "ACTIVE",
			ClusterType:     "PROVISIONED",
			CreationTime:    time.Now().UTC().Format(time.RFC3339),
			BootstrapBroker: broker,
			VpcID:           vpcID,
			SubnetIDs:       subnets,
			SecurityGroups:  sgs,
			PrivateIP:       ip,
			AccountID:       acct,
			Region:          reg,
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
			writeErr(w, http.StatusNotFound, "NotFoundException", "Cluster not found")
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"bootstrapBrokerString":    cl.BootstrapBroker,
			"bootstrapBrokerStringTls": cl.BootstrapBroker,
		})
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
		if cl.PrivateIP == "" {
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

func (s *MSKService) PauseSession(ctx context.Context, sid string) error { return nil }
func (s *MSKService) ResumeSession(ctx context.Context, sid string) error { return nil }
func (s *MSKService) StopSession(ctx context.Context, sid string) error { return nil }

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
