package cicd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindCDApp   = "cd_app"
	kindCDGroup = "cd_group"
	kindCDDep   = "cd_deployment"
)

type CDApplication struct {
	ApplicationId   string  `json:"applicationId"`
	ApplicationName string  `json:"applicationName"`
	ComputePlatform string  `json:"computePlatform"` // Server, Lambda, ECS
	CreateTime      float64 `json:"createTime"`
}

type CDDeploymentGroup struct {
	DeploymentGroupId   string `json:"deploymentGroupId"`
	DeploymentGroupName string `json:"deploymentGroupName"`
	ApplicationName     string `json:"applicationName"`
	ServiceRoleArn      string `json:"serviceRoleArn,omitempty"`
	ComputePlatform     string `json:"computePlatform,omitempty"`
}

type CDDeployment struct {
	DeploymentId        string         `json:"deploymentId"`
	ApplicationName     string         `json:"applicationName"`
	DeploymentGroupName string         `json:"deploymentGroupName"`
	Status              string         `json:"status"` // Created, InProgress, Succeeded, Failed, Stopped
	CreateTime          float64        `json:"createTime"`
	CompleteTime        float64        `json:"completeTime,omitempty"`
	Revision            map[string]any `json:"revision,omitempty"`
}

type CodeDeployService struct {
	store *Store
}

func NewCodeDeployService(store *Store) *CodeDeployService {
	return &CodeDeployService{store: store}
}

func (s *CodeDeployService) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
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
	case "CreateApplication":
		var req struct {
			ApplicationName string `json:"applicationName"`
			ComputePlatform string `json:"computePlatform"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || strings.TrimSpace(req.ApplicationName) == "" {
			writeJSON11Err(w, http.StatusBadRequest, "ApplicationNameRequiredException", "applicationName is required")
			return true
		}
		if req.ComputePlatform == "" {
			req.ComputePlatform = "Server"
		}
		app := CDApplication{
			ApplicationId:   randID(12),
			ApplicationName: req.ApplicationName,
			ComputePlatform: req.ComputePlatform,
			CreateTime:      float64(time.Now().UTC().Unix()),
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindCDApp, req.ApplicationName, app)
		writeJSON11(w, http.StatusOK, map[string]any{"applicationId": app.ApplicationId})
		return true

	case "GetApplication":
		var req struct {
			ApplicationName string `json:"applicationName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var app CDApplication
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCDApp, req.ApplicationName, &app); !ok {
			writeJSON11Err(w, http.StatusBadRequest, "ApplicationDoesNotExistException", "Application not found")
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{"application": app})
		return true

	case "ListApplications":
		apps, _ := ListTyped[CDApplication](ctx, s.store, sid, acct, reg, kindCDApp)
		names := make([]string, 0, len(apps))
		for _, a := range apps {
			names = append(names, a.ApplicationName)
		}
		writeJSON11(w, http.StatusOK, map[string]any{"applications": names})
		return true

	case "DeleteApplication":
		var req struct {
			ApplicationName string `json:"applicationName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindCDApp, req.ApplicationName)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "CreateDeploymentGroup":
		var req struct {
			ApplicationName     string `json:"applicationName"`
			DeploymentGroupName string `json:"deploymentGroupName"`
			ServiceRoleArn      string `json:"serviceRoleArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var app CDApplication
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCDApp, req.ApplicationName, &app); !ok {
			writeJSON11Err(w, http.StatusBadRequest, "ApplicationDoesNotExistException", "Application not found")
			return true
		}
		dg := CDDeploymentGroup{
			DeploymentGroupId:   randID(12),
			DeploymentGroupName: req.DeploymentGroupName,
			ApplicationName:     req.ApplicationName,
			ServiceRoleArn:      req.ServiceRoleArn,
			ComputePlatform:     app.ComputePlatform,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindCDGroup, req.ApplicationName+"|"+req.DeploymentGroupName, dg)
		writeJSON11(w, http.StatusOK, map[string]any{"deploymentGroupId": dg.DeploymentGroupId})
		return true

	case "GetDeploymentGroup":
		var req struct {
			ApplicationName     string `json:"applicationName"`
			DeploymentGroupName string `json:"deploymentGroupName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var dg CDDeploymentGroup
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCDGroup, req.ApplicationName+"|"+req.DeploymentGroupName, &dg); !ok {
			writeJSON11Err(w, http.StatusBadRequest, "DeploymentGroupDoesNotExistException", "DeploymentGroup not found")
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{"deploymentGroupInfo": dg})
		return true

	case "ListDeploymentGroups":
		var req struct {
			ApplicationName string `json:"applicationName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := ListTyped[CDDeploymentGroup](ctx, s.store, sid, acct, reg, kindCDGroup)
		names := make([]string, 0)
		for _, dg := range all {
			if dg.ApplicationName == req.ApplicationName {
				names = append(names, dg.DeploymentGroupName)
			}
		}
		writeJSON11(w, http.StatusOK, map[string]any{"applicationName": req.ApplicationName, "deploymentGroups": names})
		return true

	case "DeleteDeploymentGroup":
		var req struct {
			ApplicationName     string `json:"applicationName"`
			DeploymentGroupName string `json:"deploymentGroupName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindCDGroup, req.ApplicationName+"|"+req.DeploymentGroupName)
		writeJSON11(w, http.StatusOK, map[string]any{"hooksNotCleanedUp": []any{}})
		return true

	case "CreateDeployment":
		var req struct {
			ApplicationName     string         `json:"applicationName"`
			DeploymentGroupName string         `json:"deploymentGroupName"`
			Revision            map[string]any `json:"revision"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		dep, err := s.RunDeployment(ctx, sid, acct, reg, req.ApplicationName, req.DeploymentGroupName, req.Revision)
		if err != nil {
			writeJSON11Err(w, http.StatusBadRequest, "DeploymentGroupDoesNotExistException", err.Error())
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{"deploymentId": dep.DeploymentId})
		return true

	case "GetDeployment":
		var req struct {
			DeploymentId string `json:"deploymentId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var dep CDDeployment
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCDDep, req.DeploymentId, &dep); !ok {
			writeJSON11Err(w, http.StatusBadRequest, "DeploymentDoesNotExistException", "Deployment not found")
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{"deploymentInfo": dep})
		return true

	case "ListDeployments":
		deps, _ := ListTyped[CDDeployment](ctx, s.store, sid, acct, reg, kindCDDep)
		ids := make([]string, 0, len(deps))
		for _, d := range deps {
			ids = append(ids, d.DeploymentId)
		}
		writeJSON11(w, http.StatusOK, map[string]any{"deployments": ids})
		return true

	case "StopDeployment":
		var req struct {
			DeploymentId string `json:"deploymentId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var dep CDDeployment
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCDDep, req.DeploymentId, &dep); ok {
			dep.Status = "Stopped"
			dep.CompleteTime = float64(time.Now().UTC().Unix())
			_ = s.store.Put(ctx, sid, acct, reg, kindCDDep, dep.DeploymentId, dep)
		}
		writeJSON11(w, http.StatusOK, map[string]any{"status": "Succeeded", "statusMessage": "Deployment stopped"})
		return true
	}
	return false
}

func (s *CodeDeployService) RunDeployment(ctx context.Context, sid, acct, reg, appName, dgName string, revision map[string]any) (CDDeployment, error) {
	var dg CDDeploymentGroup
	if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCDGroup, appName+"|"+dgName, &dg); !ok {
		return CDDeployment{}, fmt.Errorf("deployment group not found: %s/%s", appName, dgName)
	}
	now := float64(time.Now().UTC().Unix())
	dep := CDDeployment{
		DeploymentId:        "d-" + randID(6),
		ApplicationName:     appName,
		DeploymentGroupName: dgName,
		Status:              "Succeeded",
		CreateTime:          now,
		CompleteTime:        now,
		Revision:            revision,
	}
	_ = s.store.Put(ctx, sid, acct, reg, kindCDDep, dep.DeploymentId, dep)
	return dep, nil
}
