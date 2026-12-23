package cicd

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindCDApp   = "cd_app"
	kindCDGroup = "cd_group"
	kindCDDep   = "cd_deployment"
)

var builtInDeploymentConfigs = []string{
	"CodeDeployDefault.AllAtOnce",
	"CodeDeployDefault.OneAtATime",
	"CodeDeployDefault.HalfAtATime",
	"CodeDeployDefault.LambdaAllAtOnce",
	"CodeDeployDefault.LambdaCanary10Percent5Minutes",
	"CodeDeployDefault.LambdaLinear10PercentEvery1Minute",
	"CodeDeployDefault.ECSAllAtOnce",
	"CodeDeployDefault.ECSLinear10PercentEvery1Minutes",
}

type CDApplication struct {
	ApplicationId   string  `json:"applicationId"`
	ApplicationName string  `json:"applicationName"`
	ComputePlatform string  `json:"computePlatform"` // Server, Lambda, ECS
	CreateTime      float64 `json:"createTime"`
}

type CDDeploymentGroup struct {
	DeploymentGroupId    string           `json:"deploymentGroupId"`
	DeploymentGroupName  string           `json:"deploymentGroupName"`
	ApplicationName      string           `json:"applicationName"`
	ServiceRoleArn       string           `json:"serviceRoleArn,omitempty"`
	ComputePlatform      string           `json:"computePlatform,omitempty"`
	DeploymentConfigName string           `json:"deploymentConfigName,omitempty"`
	Ec2TagFilters        []map[string]any `json:"ec2TagFilters,omitempty"`
	AutoScalingGroups    []string         `json:"autoScalingGroups,omitempty"`
	EcsServices          []map[string]any `json:"ecsServices,omitempty"`
	LoadBalancerInfo     map[string]any   `json:"loadBalancerInfo,omitempty"`
	DeploymentStyle      map[string]any   `json:"deploymentStyle,omitempty"`
}

type CDLifecycleEvent struct {
	LifecycleEventName string         `json:"lifecycleEventName"`
	Status             string         `json:"status"` // Pending, InProgress, Succeeded, Failed, Skipped
	Diagnostics        map[string]any `json:"diagnostics,omitempty"`
	StartTime          float64        `json:"startTime,omitempty"`
	EndTime            float64        `json:"endTime,omitempty"`
}

type CDDeployment struct {
	DeploymentId         string             `json:"deploymentId"`
	ApplicationName      string             `json:"applicationName"`
	DeploymentGroupName  string             `json:"deploymentGroupName"`
	DeploymentConfigName string             `json:"deploymentConfigName,omitempty"`
	Description          string             `json:"description,omitempty"`
	Status               string             `json:"status"` // Created, InProgress, Succeeded, Failed, Stopped
	CreateTime           float64            `json:"createTime"`
	CompleteTime         float64            `json:"completeTime,omitempty"`
	Revision             map[string]any     `json:"revision,omitempty"`
	DeploymentOverview   map[string]int     `json:"deploymentOverview,omitempty"`
	ErrorInformation     map[string]string  `json:"errorInformation,omitempty"`
	LifecycleEvents      []CDLifecycleEvent `json:"lifecycleEvents,omitempty"`
}

type CDAppSpec struct {
	Version   any                   `yaml:"version" json:"version"`
	OS        string                `yaml:"os" json:"os"`
	Resources []map[string]any      `yaml:"Resources" json:"Resources"`
	Hooks     any                   `yaml:"Hooks" json:"Hooks"`
	HooksLC   map[string][]CDHook   `yaml:"hooks" json:"hooks"`
}

type CDHook struct {
	Location string `yaml:"location" json:"location"`
	RunAs    string `yaml:"runas" json:"runas"`
	Timeout  int    `yaml:"timeout" json:"timeout"`
}

// Runtime callbacks wired in main.go (optional; degrade gracefully when nil).
type LambdaInvokeFn func(ctx context.Context, sid, acct, reg, fnName string, payload []byte) ([]byte, error)
type LambdaAliasUpdateFn func(ctx context.Context, sid, acct, reg, fnName, aliasName, targetVersion string, routingWeights map[string]float64) error
type ECSUpdateServiceFn func(ctx context.Context, sid, acct, reg, cluster, service, taskDefinition string) error

type CodeDeployService struct {
	store             *Store
	mu                sync.RWMutex
	docker            dockerctl.Client
	ec2Store          *ec2cp.Store
	lambdaInvoker     LambdaInvokeFn
	lambdaAliasUpdate LambdaAliasUpdateFn
	ecsUpdater        ECSUpdateServiceFn
	gw                http.Handler
	seedCaller        CallerFunc
}

func NewCodeDeployService(store *Store) *CodeDeployService {
	return &CodeDeployService{store: store}
}

func (s *CodeDeployService) SetGateway(gw http.Handler, seedCaller CallerFunc) {
	s.mu.Lock()
	s.gw = gw
	s.seedCaller = seedCaller
	s.mu.Unlock()
}

func (s *CodeDeployService) SetDocker(d dockerctl.Client) {
	s.mu.Lock()
	s.docker = d
	s.mu.Unlock()
}

func (s *CodeDeployService) SetEC2Store(es *ec2cp.Store) {
	s.mu.Lock()
	s.ec2Store = es
	s.mu.Unlock()
}

func (s *CodeDeployService) SetLambdaInvoker(fn LambdaInvokeFn) {
	s.mu.Lock()
	s.lambdaInvoker = fn
	s.mu.Unlock()
}

func (s *CodeDeployService) SetLambdaAliasUpdater(fn LambdaAliasUpdateFn) {
	s.mu.Lock()
	s.lambdaAliasUpdate = fn
	s.mu.Unlock()
}

func (s *CodeDeployService) SetECSUpdater(fn ECSUpdateServiceFn) {
	s.mu.Lock()
	s.ecsUpdater = fn
	s.mu.Unlock()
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
			ApplicationName      string           `json:"applicationName"`
			DeploymentGroupName  string           `json:"deploymentGroupName"`
			ServiceRoleArn       string           `json:"serviceRoleArn"`
			DeploymentConfigName string           `json:"deploymentConfigName"`
			Ec2TagFilters        []map[string]any `json:"ec2TagFilters"`
			AutoScalingGroups    []string         `json:"autoScalingGroups"`
			EcsServices          []map[string]any `json:"ecsServices"`
			LoadBalancerInfo     map[string]any   `json:"loadBalancerInfo"`
			DeploymentStyle      map[string]any   `json:"deploymentStyle"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var app CDApplication
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCDApp, req.ApplicationName, &app); !ok {
			writeJSON11Err(w, http.StatusBadRequest, "ApplicationDoesNotExistException", "Application not found")
			return true
		}
		cfgName := req.DeploymentConfigName
		if cfgName == "" {
			switch app.ComputePlatform {
			case "Lambda":
				cfgName = "CodeDeployDefault.LambdaAllAtOnce"
			case "ECS":
				cfgName = "CodeDeployDefault.ECSAllAtOnce"
			default:
				cfgName = "CodeDeployDefault.AllAtOnce"
			}
		}
		dg := CDDeploymentGroup{
			DeploymentGroupId:    randID(12),
			DeploymentGroupName:  req.DeploymentGroupName,
			ApplicationName:      req.ApplicationName,
			ServiceRoleArn:       req.ServiceRoleArn,
			ComputePlatform:      app.ComputePlatform,
			DeploymentConfigName: cfgName,
			Ec2TagFilters:        req.Ec2TagFilters,
			AutoScalingGroups:    req.AutoScalingGroups,
			EcsServices:          req.EcsServices,
			LoadBalancerInfo:     req.LoadBalancerInfo,
			DeploymentStyle:      req.DeploymentStyle,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindCDGroup, req.ApplicationName+"|"+req.DeploymentGroupName, dg)
		writeJSON11(w, http.StatusOK, map[string]any{"deploymentGroupId": dg.DeploymentGroupId})
		return true

	case "UpdateDeploymentGroup":
		var req struct {
			ApplicationName            string           `json:"applicationName"`
			CurrentDeploymentGroupName string           `json:"currentDeploymentGroupName"`
			DeploymentConfigName       string           `json:"deploymentConfigName"`
			ServiceRoleArn             string           `json:"serviceRoleArn"`
			Ec2TagFilters              []map[string]any `json:"ec2TagFilters"`
			EcsServices                []map[string]any `json:"ecsServices"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		key := req.ApplicationName + "|" + req.CurrentDeploymentGroupName
		var dg CDDeploymentGroup
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCDGroup, key, &dg); !ok {
			writeJSON11Err(w, http.StatusBadRequest, "DeploymentGroupDoesNotExistException", "DeploymentGroup not found")
			return true
		}
		if req.DeploymentConfigName != "" {
			dg.DeploymentConfigName = req.DeploymentConfigName
		}
		if req.ServiceRoleArn != "" {
			dg.ServiceRoleArn = req.ServiceRoleArn
		}
		if req.Ec2TagFilters != nil {
			dg.Ec2TagFilters = req.Ec2TagFilters
		}
		if req.EcsServices != nil {
			dg.EcsServices = req.EcsServices
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindCDGroup, key, dg)
		writeJSON11(w, http.StatusOK, map[string]any{"hooksNotCleanedUp": []any{}})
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

	case "ListDeploymentConfigs":
		writeJSON11(w, http.StatusOK, map[string]any{"deploymentConfigsList": builtInDeploymentConfigs})
		return true

	case "GetDeploymentConfig":
		var req struct {
			DeploymentConfigName string `json:"deploymentConfigName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		for _, c := range builtInDeploymentConfigs {
			if c == req.DeploymentConfigName {
				platform := "Server"
				if strings.Contains(c, "Lambda") {
					platform = "Lambda"
				} else if strings.Contains(c, "ECS") {
					platform = "ECS"
				}
				writeJSON11(w, http.StatusOK, map[string]any{
					"deploymentConfigInfo": map[string]any{
						"deploymentConfigName": c,
						"computePlatform":      platform,
					},
				})
				return true
			}
		}
		writeJSON11Err(w, http.StatusBadRequest, "DeploymentConfigDoesNotExistException", "DeploymentConfig not found")
		return true

	case "CreateDeployment":
		var req struct {
			ApplicationName      string         `json:"applicationName"`
			DeploymentGroupName  string         `json:"deploymentGroupName"`
			DeploymentConfigName string         `json:"deploymentConfigName"`
			Description          string         `json:"description"`
			Revision             map[string]any `json:"revision"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		dep, err := s.RunDeploymentWithOptions(ctx, sid, acct, reg, req.ApplicationName, req.DeploymentGroupName, req.DeploymentConfigName, req.Description, req.Revision)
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
		var req struct {
			ApplicationName     string `json:"applicationName"`
			DeploymentGroupName string `json:"deploymentGroupName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		deps, _ := ListTyped[CDDeployment](ctx, s.store, sid, acct, reg, kindCDDep)
		ids := make([]string, 0, len(deps))
		for _, d := range deps {
			if req.ApplicationName != "" && d.ApplicationName != req.ApplicationName {
				continue
			}
			if req.DeploymentGroupName != "" && d.DeploymentGroupName != req.DeploymentGroupName {
				continue
			}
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

// RunDeployment is preserved for CodePipeline and existing tests.
func (s *CodeDeployService) RunDeployment(ctx context.Context, sid, acct, reg, appName, dgName string, revision map[string]any) (CDDeployment, error) {
	return s.RunDeploymentWithOptions(ctx, sid, acct, reg, appName, dgName, "", "", revision)
}

func (s *CodeDeployService) RunDeploymentWithOptions(ctx context.Context, sid, acct, reg, appName, dgName, cfgOverride, description string, revision map[string]any) (CDDeployment, error) {
	var dg CDDeploymentGroup
	if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCDGroup, appName+"|"+dgName, &dg); !ok {
		return CDDeployment{}, fmt.Errorf("deployment group not found: %s/%s", appName, dgName)
	}
	cfgName := cfgOverride
	if cfgName == "" {
		cfgName = dg.DeploymentConfigName
	}
	now := float64(time.Now().UTC().Unix())
	dep := CDDeployment{
		DeploymentId:         "d-" + randID(6),
		ApplicationName:      appName,
		DeploymentGroupName:  dgName,
		DeploymentConfigName: cfgName,
		Description:          description,
		Status:               "InProgress",
		CreateTime:           now,
		Revision:             revision,
		DeploymentOverview:   map[string]int{"Pending": 0, "InProgress": 0, "Succeeded": 0, "Failed": 0, "Skipped": 0},
		LifecycleEvents:      []CDLifecycleEvent{},
	}

	appSpec := parseAppSpecFromRevision(revision)
	if appSpec == nil {
		appSpec = s.fetchS3AppSpec(ctx, sid, reg, revision)
	}

	switch dg.ComputePlatform {
	case "Lambda":
		s.executeLambdaDeployment(ctx, sid, acct, reg, &dep, appSpec)
	case "ECS":
		s.executeECSDeployment(ctx, sid, acct, reg, dg, &dep, appSpec)
	default:
		s.executeServerDeployment(ctx, sid, acct, reg, dg, &dep, appSpec)
	}

	dep.CompleteTime = float64(time.Now().UTC().Unix())
	_ = s.store.Put(ctx, sid, acct, reg, kindCDDep, dep.DeploymentId, dep)
	return dep, nil
}

func (s *CodeDeployService) executeLambdaDeployment(ctx context.Context, sid, acct, reg string, dep *CDDeployment, spec *CDAppSpec) {
	s.mu.RLock()
	invoker := s.lambdaInvoker
	aliasUpd := s.lambdaAliasUpdate
	s.mu.RUnlock()

	if spec == nil || len(spec.Resources) == 0 {
		dep.LifecycleEvents = append(dep.LifecycleEvents, CDLifecycleEvent{LifecycleEventName: "AllowTraffic", Status: "Succeeded", StartTime: dep.CreateTime, EndTime: dep.CreateTime})
		dep.Status = "Succeeded"
		dep.DeploymentOverview["Succeeded"] = 1
		return
	}
	var fnName, aliasName, curVer, tgtVer string
	for _, r := range spec.Resources {
		for _, val := range r {
			m, ok := val.(map[string]any)
			if !ok {
				continue
			}
			props, _ := m["Properties"].(map[string]any)
			if props == nil {
				continue
			}
			fnName, _ = props["Name"].(string)
			aliasName, _ = props["Alias"].(string)
			curVer, _ = props["CurrentVersion"].(string)
			tgtVer, _ = props["TargetVersion"].(string)
		}
	}
	beforeHook, afterHook := extractLambdaHooks(spec.Hooks)

	// 1. BeforeAllowTraffic
	if beforeHook != "" && invoker != nil {
		ev := CDLifecycleEvent{LifecycleEventName: "BeforeAllowTraffic", Status: "InProgress", StartTime: float64(time.Now().UTC().Unix())}
		payload, _ := json.Marshal(map[string]string{"DeploymentId": dep.DeploymentId, "LifecycleEventHookExecutionId": randID(6)})
		if _, err := invoker(ctx, sid, acct, reg, beforeHook, payload); err != nil {
			ev.Status = "Failed"
			ev.EndTime = float64(time.Now().UTC().Unix())
			ev.Diagnostics = map[string]any{"errorCode": "ScriptFailed", "message": err.Error()}
			dep.LifecycleEvents = append(dep.LifecycleEvents, ev)
			dep.Status = "Failed"
			dep.ErrorInformation = map[string]string{"code": "SCRIPT_FAILED", "message": "BeforeAllowTraffic hook failed: " + err.Error()}
			dep.DeploymentOverview["Failed"] = 1
			return
		}
		ev.Status = "Succeeded"
		ev.EndTime = float64(time.Now().UTC().Unix())
		dep.LifecycleEvents = append(dep.LifecycleEvents, ev)
	}

	// 2. AllowTraffic (canary/linear weight step then 100%)
	allowEv := CDLifecycleEvent{LifecycleEventName: "AllowTraffic", Status: "Succeeded", StartTime: float64(time.Now().UTC().Unix())}
	if fnName != "" && aliasName != "" && tgtVer != "" && aliasUpd != nil {
		if strings.Contains(dep.DeploymentConfigName, "Canary") || strings.Contains(dep.DeploymentConfigName, "Linear") {
			if curVer != "" && curVer != tgtVer {
				_ = aliasUpd(ctx, sid, acct, reg, fnName, aliasName, curVer, map[string]float64{tgtVer: 0.1})
			}
		}
		if err := aliasUpd(ctx, sid, acct, reg, fnName, aliasName, tgtVer, nil); err != nil {
			allowEv.Status = "Failed"
			allowEv.Diagnostics = map[string]any{"errorCode": "AliasUpdateFailed", "message": err.Error()}
			allowEv.EndTime = float64(time.Now().UTC().Unix())
			dep.LifecycleEvents = append(dep.LifecycleEvents, allowEv)
			dep.Status = "Failed"
			dep.ErrorInformation = map[string]string{"code": "IAM_ROLE_PERMISSIONS", "message": err.Error()}
			dep.DeploymentOverview["Failed"] = 1
			return
		}
	}
	allowEv.EndTime = float64(time.Now().UTC().Unix())
	dep.LifecycleEvents = append(dep.LifecycleEvents, allowEv)

	// 3. AfterAllowTraffic (with automatic rollback on failure)
	if afterHook != "" && invoker != nil {
		ev := CDLifecycleEvent{LifecycleEventName: "AfterAllowTraffic", Status: "InProgress", StartTime: float64(time.Now().UTC().Unix())}
		payload, _ := json.Marshal(map[string]string{"DeploymentId": dep.DeploymentId, "LifecycleEventHookExecutionId": randID(6)})
		if _, err := invoker(ctx, sid, acct, reg, afterHook, payload); err != nil {
			if fnName != "" && aliasName != "" && curVer != "" && aliasUpd != nil {
				_ = aliasUpd(ctx, sid, acct, reg, fnName, aliasName, curVer, nil)
			}
			ev.Status = "Failed"
			ev.EndTime = float64(time.Now().UTC().Unix())
			ev.Diagnostics = map[string]any{"errorCode": "ScriptFailed", "message": err.Error() + " (rolled back alias)"}
			dep.LifecycleEvents = append(dep.LifecycleEvents, ev)
			dep.Status = "Failed"
			dep.ErrorInformation = map[string]string{"code": "SCRIPT_FAILED", "message": "AfterAllowTraffic failed, rolled back to version " + curVer}
			dep.DeploymentOverview["Failed"] = 1
			return
		}
		ev.Status = "Succeeded"
		ev.EndTime = float64(time.Now().UTC().Unix())
		dep.LifecycleEvents = append(dep.LifecycleEvents, ev)
	}

	dep.Status = "Succeeded"
	dep.DeploymentOverview["Succeeded"] = 1
}

func (s *CodeDeployService) executeECSDeployment(ctx context.Context, sid, acct, reg string, dg CDDeploymentGroup, dep *CDDeployment, spec *CDAppSpec) {
	s.mu.RLock()
	updater := s.ecsUpdater
	s.mu.RUnlock()

	taskDef := ""
	if spec != nil {
		for _, r := range spec.Resources {
			if ts, ok := r["TargetService"].(map[string]any); ok {
				if props, ok := ts["Properties"].(map[string]any); ok {
					taskDef, _ = props["TaskDefinition"].(string)
				}
			}
		}
	}
	ev := CDLifecycleEvent{LifecycleEventName: "Install", Status: "Succeeded", StartTime: float64(time.Now().UTC().Unix())}
	if taskDef != "" && len(dg.EcsServices) > 0 && updater != nil {
		cluster, _ := dg.EcsServices[0]["clusterName"].(string)
		service, _ := dg.EcsServices[0]["serviceName"].(string)
		if err := updater(ctx, sid, acct, reg, cluster, service, taskDef); err != nil {
			ev.Status = "Failed"
			ev.Diagnostics = map[string]any{"errorCode": "ECSUpdateFailed", "message": err.Error()}
			ev.EndTime = float64(time.Now().UTC().Unix())
			dep.LifecycleEvents = append(dep.LifecycleEvents, ev)
			dep.Status = "Failed"
			dep.ErrorInformation = map[string]string{"code": "ECS_UPDATE_FAILED", "message": err.Error()}
			dep.DeploymentOverview["Failed"] = 1
			return
		}
		ev.Diagnostics = map[string]any{"message": fmt.Sprintf("Updated ECS service %s/%s -> %s", cluster, service, taskDef)}
	}
	ev.EndTime = float64(time.Now().UTC().Unix())
	dep.LifecycleEvents = append(dep.LifecycleEvents, ev)
	dep.LifecycleEvents = append(dep.LifecycleEvents, CDLifecycleEvent{LifecycleEventName: "AllowTraffic", Status: "Succeeded", StartTime: ev.EndTime, EndTime: ev.EndTime})
	dep.Status = "Succeeded"
	dep.DeploymentOverview["Succeeded"] = 1
}

func (s *CodeDeployService) executeServerDeployment(ctx context.Context, sid, acct, reg string, dg CDDeploymentGroup, dep *CDDeployment, spec *CDAppSpec) {
	s.mu.RLock()
	docker := s.docker
	ec2St := s.ec2Store
	s.mu.RUnlock()

	if docker == nil || ec2St == nil || spec == nil || len(spec.HooksLC) == 0 {
		dep.LifecycleEvents = append(dep.LifecycleEvents, CDLifecycleEvent{LifecycleEventName: "ApplicationStart", Status: "Succeeded", StartTime: dep.CreateTime, EndTime: dep.CreateTime})
		dep.Status = "Succeeded"
		dep.DeploymentOverview["Succeeded"] = 1
		return
	}
	instances, _ := ec2cp.ListTypedByAccount[ec2cp.Instance](ctx, ec2St, sid, acct, "instance")
	var targets []ec2cp.Instance
	for _, inst := range instances {
		if inst.State != "running" || inst.ContainerID == "" {
			continue
		}
		if len(dg.Ec2TagFilters) == 0 || matchesTagFilters(inst.Tags, dg.Ec2TagFilters) {
			targets = append(targets, inst)
		}
	}
	if len(targets) == 0 {
		dep.LifecycleEvents = append(dep.LifecycleEvents, CDLifecycleEvent{LifecycleEventName: "BeforeInstall", Status: "Skipped", Diagnostics: map[string]any{"message": "No running EC2 instances matched tag filters"}})
		dep.Status = "Succeeded"
		dep.DeploymentOverview["Skipped"] = 1
		return
	}

	hookOrder := []string{"ApplicationStop", "BeforeInstall", "AfterInstall", "ApplicationStart", "ValidateService"}
	succeeded, failed := 0, 0
	for _, inst := range targets {
		instOK := true
		for _, hookName := range hookOrder {
			hooks := spec.HooksLC[hookName]
			if len(hooks) == 0 {
				continue
			}
			for _, h := range hooks {
				ev := CDLifecycleEvent{LifecycleEventName: hookName, StartTime: float64(time.Now().UTC().Unix())}
				stdout, stderr, code, err := docker.Exec(ctx, inst.ContainerID, []string{"sh", "-c", h.Location})
				ev.EndTime = float64(time.Now().UTC().Unix())
				if err != nil || code != 0 {
					ev.Status = "Failed"
					ev.Diagnostics = map[string]any{"errorCode": "ScriptFailed", "scriptName": h.Location, "logTail": strings.TrimSpace(stdout + "\n" + stderr)}
					dep.LifecycleEvents = append(dep.LifecycleEvents, ev)
					instOK = false
					break
				}
				ev.Status = "Succeeded"
				ev.Diagnostics = map[string]any{"scriptName": h.Location, "logTail": strings.TrimSpace(stdout)}
				dep.LifecycleEvents = append(dep.LifecycleEvents, ev)
			}
			if !instOK {
				break
			}
		}
		if instOK {
			succeeded++
		} else {
			failed++
		}
	}
	dep.DeploymentOverview["Succeeded"] = succeeded
	dep.DeploymentOverview["Failed"] = failed
	if failed > 0 {
		dep.Status = "Failed"
		dep.ErrorInformation = map[string]string{"code": "SCRIPT_FAILED", "message": fmt.Sprintf("%d instance(s) failed lifecycle hooks", failed)}
	} else {
		dep.Status = "Succeeded"
	}
}

func (s *CodeDeployService) fetchS3AppSpec(ctx context.Context, sid, reg string, revision map[string]any) *CDAppSpec {
	if revision == nil {
		return nil
	}
	s.mu.RLock()
	gw, sc := s.gw, s.seedCaller
	s.mu.RUnlock()
	if gw == nil || sc == nil {
		return nil
	}
	revType, _ := revision["revisionType"].(string)
	if !strings.EqualFold(revType, "S3") {
		return nil
	}
	s3Loc, _ := revision["s3Location"].(map[string]any)
	if s3Loc == nil {
		return nil
	}
	bucket, _ := s3Loc["bucket"].(string)
	key, _ := s3Loc["key"].(string)
	if bucket == "" || key == "" {
		return nil
	}
	caller := sc(sid)
	if caller == nil {
		return nil
	}
	req := httptest.NewRequest(http.MethodGet, "/"+url.PathEscape(bucket)+"/"+strings.TrimPrefix(key, "/"), nil).WithContext(ctx)
	gateway.SignRequestV4(req, nil, caller.AccessKeyID, caller.SecretAccessKey, reg, "s3", time.Now().UTC())
	rr := httptest.NewRecorder()
	gw.ServeHTTP(rr, req)
	if rr.Code >= 400 || rr.Body.Len() == 0 {
		return nil
	}
	raw := rr.Body.Bytes()
	if zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw))); err == nil {
		for _, f := range zr.File {
			base := strings.ToLower(f.Name)
			if strings.HasSuffix(base, "appspec.yml") || strings.HasSuffix(base, "appspec.yaml") || strings.HasSuffix(base, "appspec.json") {
				if rc, err := f.Open(); err == nil {
					content, _ := io.ReadAll(io.LimitReader(rc, 2<<20))
					_ = rc.Close()
					var spec CDAppSpec
					if yaml.Unmarshal(content, &spec) == nil {
						return &spec
					}
				}
			}
		}
		return nil
	}
	var spec CDAppSpec
	if yaml.Unmarshal(raw, &spec) == nil {
		return &spec
	}
	return nil
}

func parseAppSpecFromRevision(revision map[string]any) *CDAppSpec {
	if revision == nil {
		return nil
	}
	asb, _ := revision["appSpecContent"].(map[string]any)
	if asb == nil {
		return nil
	}
	raw, _ := asb["content"].(string)
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var spec CDAppSpec
	if err := yaml.Unmarshal([]byte(raw), &spec); err != nil {
		return nil
	}
	return &spec
}

func extractLambdaHooks(hooks any) (before, after string) {
	arr, ok := hooks.([]any)
	if !ok {
		return "", ""
	}
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if v, ok := m["BeforeAllowTraffic"].(string); ok {
			before = v
		}
		if v, ok := m["AfterAllowTraffic"].(string); ok {
			after = v
		}
	}
	return before, after
}

func matchesTagFilters(tags map[string]string, filters []map[string]any) bool {
	for _, f := range filters {
		k, _ := f["key"].(string)
		if k == "" {
			k, _ = f["Key"].(string)
		}
		v, _ := f["value"].(string)
		if v == "" {
			v, _ = f["Value"].(string)
		}
		if k != "" {
			tv, ok := tags[k]
			if !ok || (v != "" && tv != v) {
				return false
			}
		}
	}
	return true
}
