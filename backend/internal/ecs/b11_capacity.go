package ecs

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func builtInCapacityProviders(reg, acct string) []CapacityProvider {
	return []CapacityProvider{
		{
			CapacityProviderArn: fmt.Sprintf("arn:aws:ecs:%s:%s:capacity-provider/FARGATE", reg, acct),
			Name:                "FARGATE",
			Status:              "ACTIVE",
			AccountID:           acct,
			Region:              reg,
		},
		{
			CapacityProviderArn: fmt.Sprintf("arn:aws:ecs:%s:%s:capacity-provider/FARGATE_SPOT", reg, acct),
			Name:                "FARGATE_SPOT",
			Status:              "ACTIVE",
			AccountID:           acct,
			Region:              reg,
		},
	}
}

func (s *Service) handleCapacityProviders(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	if reg == "" {
		reg = "us-east-1"
	}

	switch p.Operation {
	case "CreateCapacityProvider":
		var req struct {
			Name string `json:"name"`
			Tags []Tag  `json:"tags"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECSError(w, http.StatusBadRequest, "ClientException", err.Error())
			return true
		}
		name := strings.TrimSpace(req.Name)
		if name == "" {
			writeECSError(w, http.StatusBadRequest, "InvalidParameterException", "name is required")
			return true
		}
		if name == "FARGATE" || name == "FARGATE_SPOT" {
			writeECSError(w, http.StatusBadRequest, "InvalidParameterException", "reserved capacity provider name: "+name)
			return true
		}
		arn := fmt.Sprintf("arn:aws:ecs:%s:%s:capacity-provider/%s", reg, acct, name)
		cp := CapacityProvider{
			CapacityProviderArn: arn,
			Name:                name,
			Status:              "ACTIVE",
			Tags:                req.Tags,
			AccountID:           acct,
			Region:              reg,
		}
		if err := s.store.Put(ctx, sid, acct, reg, "capacity_provider", arn, cp); err != nil {
			writeECSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		writeECSJSON(w, http.StatusOK, map[string]any{"capacityProvider": cp})
		return true

	case "DescribeCapacityProviders":
		var req struct {
			CapacityProviders []string `json:"capacityProviders"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		byName := map[string]CapacityProvider{}
		byARN := map[string]CapacityProvider{}
		for _, bi := range builtInCapacityProviders(reg, acct) {
			byName[bi.Name] = bi
			byARN[bi.CapacityProviderArn] = bi
		}
		custom, _ := ListTyped[CapacityProvider](ctx, s.store, sid, acct, "capacity_provider")
		for _, cp := range custom {
			if !sameRegion(cp.Region, reg) {
				continue
			}
			byName[cp.Name] = cp
			byARN[cp.CapacityProviderArn] = cp
		}
		var out []CapacityProvider
		failures := make([]map[string]string, 0)
		if len(req.CapacityProviders) == 0 {
			for _, cp := range byName {
				out = append(out, cp)
			}
			sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		} else {
			for _, ref := range req.CapacityProviders {
				if cp, ok := byName[ref]; ok {
					out = append(out, cp)
				} else if cp, ok := byARN[ref]; ok {
					out = append(out, cp)
				} else {
					failures = append(failures, map[string]string{"arn": ref, "reason": "MISSING"})
				}
			}
		}
		if out == nil {
			out = []CapacityProvider{}
		}
		writeECSJSON(w, http.StatusOK, map[string]any{"capacityProviders": out, "failures": failures})
		return true

	case "DeleteCapacityProvider":
		var req struct {
			CapacityProvider string `json:"capacityProvider"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		ref := strings.TrimSpace(req.CapacityProvider)
		if ref == "FARGATE" || ref == "FARGATE_SPOT" {
			writeECSError(w, http.StatusBadRequest, "InvalidParameterException", "cannot delete built-in capacity provider")
			return true
		}
		arn := ref
		if !strings.HasPrefix(arn, "arn:") {
			arn = fmt.Sprintf("arn:aws:ecs:%s:%s:capacity-provider/%s", reg, acct, ref)
		}
		var cp CapacityProvider
		ok, _ := s.store.Get(ctx, sid, "capacity_provider", arn, &cp)
		if !ok || cp.AccountID != acct || !sameRegion(cp.Region, reg) {
			writeECSError(w, http.StatusBadRequest, "InvalidParameterException", "capacity provider not found: "+ref)
			return true
		}
		_ = s.store.Delete(ctx, sid, "capacity_provider", arn)
		cp.Status = "INACTIVE"
		cp.UpdateStatus = "DELETE_COMPLETE"
		writeECSJSON(w, http.StatusOK, map[string]any{"capacityProvider": cp})
		return true

	case "PutClusterCapacityProviders":
		var req struct {
			Cluster                         string                         `json:"cluster"`
			CapacityProviders               []string                       `json:"capacityProviders"`
			DefaultCapacityProviderStrategy []CapacityProviderStrategyItem `json:"defaultCapacityProviderStrategy"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECSError(w, http.StatusBadRequest, "ClientException", err.Error())
			return true
		}
		cl, ok, _ := s.resolveCluster(ctx, sid, acct, reg, req.Cluster)
		if !ok {
			writeECSError(w, http.StatusBadRequest, "ClusterNotFoundException", "Cluster not found.")
			return true
		}
		cl.CapacityProviders = req.CapacityProviders
		cl.DefaultCapacityProviderStrategy = req.DefaultCapacityProviderStrategy
		if err := s.store.Put(ctx, sid, acct, reg, "cluster", cl.ClusterArn, cl); err != nil {
			writeECSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		s.enrichClusterCounts(ctx, sid, acct, &cl)
		writeECSJSON(w, http.StatusOK, map[string]any{"cluster": cl})
		return true
	}
	return false
}
