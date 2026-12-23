package cicd

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindCPPipeline = "cp_pipeline"
	kindCPExec     = "cp_execution"
)

type CPPipeline struct {
	Name          string         `json:"name"`
	RoleArn       string         `json:"roleArn,omitempty"`
	ArtifactStore map[string]any `json:"artifactStore,omitempty"`
	Stages        []CPStageDef   `json:"stages"`
	Version       int            `json:"version"`
	Created       float64        `json:"created"`
	Updated       float64        `json:"updated"`
	Raw           map[string]any `json:"-"`
}

type CPStageDef struct {
	Name    string        `json:"name"`
	Actions []CPActionDef `json:"actions"`
}

type CPActionDef struct {
	Name            string            `json:"name"`
	ActionTypeId    map[string]string `json:"actionTypeId"`
	Configuration   map[string]any    `json:"configuration,omitempty"`
	InputArtifacts  []map[string]any  `json:"inputArtifacts,omitempty"`
	OutputArtifacts []map[string]any  `json:"outputArtifacts,omitempty"`
}

type CPExecution struct {
	PipelineExecutionId string             `json:"pipelineExecutionId"`
	PipelineName        string             `json:"pipelineName"`
	PipelineVersion     int                `json:"pipelineVersion"`
	Status              string             `json:"status"` // InProgress, Succeeded, Failed
	StartTime           float64            `json:"startTime"`
	LastUpdateTime      float64            `json:"lastUpdateTime"`
	StageStates         []CPStageExecState `json:"stageStates"`
}

type CPStageExecState struct {
	StageName       string              `json:"stageName"`
	ActionStates    []CPActionExecState `json:"actionStates"`
	LatestExecution map[string]any      `json:"latestExecution"`
}

type CPActionExecState struct {
	ActionName      string         `json:"actionName"`
	LatestExecution map[string]any `json:"latestExecution"`
}

type CodePipelineService struct {
	store      *Store
	codeBuild  *CodeBuildService
	codeDeploy *CodeDeployService
	mu         sync.RWMutex
	codeCommit *CodeCommitService
	gw         http.Handler
	seedCaller CallerFunc
}

func NewCodePipelineService(store *Store, cb *CodeBuildService, cd *CodeDeployService) *CodePipelineService {
	return &CodePipelineService{store: store, codeBuild: cb, codeDeploy: cd}
}

func (s *CodePipelineService) SetCodeCommit(cc *CodeCommitService) {
	s.mu.Lock()
	s.codeCommit = cc
	s.mu.Unlock()
}

func (s *CodePipelineService) SetGateway(gw http.Handler, seedCaller CallerFunc) {
	s.mu.Lock()
	s.gw = gw
	s.seedCaller = seedCaller
	s.mu.Unlock()
}

func (s *CodePipelineService) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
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
	case "CreatePipeline":
		var req struct {
			Pipeline CPPipeline `json:"pipeline"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || strings.TrimSpace(req.Pipeline.Name) == "" {
			writeJSON11Err(w, http.StatusBadRequest, "InvalidStructureException", "pipeline.name is required")
			return true
		}
		now := float64(time.Now().UTC().Unix())
		req.Pipeline.Version = 1
		req.Pipeline.Created = now
		req.Pipeline.Updated = now
		_ = s.store.Put(ctx, sid, acct, reg, kindCPPipeline, req.Pipeline.Name, req.Pipeline)
		writeJSON11(w, http.StatusOK, map[string]any{
			"pipeline": req.Pipeline,
			"metadata": map[string]any{"pipelineArn": fmt.Sprintf("arn:aws:codepipeline:%s:%s:%s", reg, acct, req.Pipeline.Name), "created": now, "updated": now},
		})
		return true

	case "GetPipeline":
		var req struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var pl CPPipeline
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCPPipeline, req.Name, &pl); !ok {
			writeJSON11Err(w, http.StatusBadRequest, "PipelineNotFoundException", "Pipeline not found: "+req.Name)
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{
			"pipeline": pl,
			"metadata": map[string]any{"pipelineArn": fmt.Sprintf("arn:aws:codepipeline:%s:%s:%s", reg, acct, pl.Name), "created": pl.Created, "updated": pl.Updated},
		})
		return true

	case "UpdatePipeline":
		var req struct {
			Pipeline CPPipeline `json:"pipeline"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var existing CPPipeline
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCPPipeline, req.Pipeline.Name, &existing); !ok {
			writeJSON11Err(w, http.StatusBadRequest, "PipelineNotFoundException", "Pipeline not found")
			return true
		}
		req.Pipeline.Version = existing.Version + 1
		req.Pipeline.Created = existing.Created
		req.Pipeline.Updated = float64(time.Now().UTC().Unix())
		_ = s.store.Put(ctx, sid, acct, reg, kindCPPipeline, req.Pipeline.Name, req.Pipeline)
		writeJSON11(w, http.StatusOK, map[string]any{"pipeline": req.Pipeline})
		return true

	case "DeletePipeline":
		var req struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindCPPipeline, req.Name)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "ListPipelines":
		list, _ := ListTyped[CPPipeline](ctx, s.store, sid, acct, reg, kindCPPipeline)
		summaries := make([]map[string]any, 0, len(list))
		for _, pl := range list {
			summaries = append(summaries, map[string]any{"name": pl.Name, "version": pl.Version, "created": pl.Created, "updated": pl.Updated})
		}
		writeJSON11(w, http.StatusOK, map[string]any{"pipelines": summaries})
		return true

	case "StartPipelineExecution":
		var req struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		exec, err := s.executePipeline(ctx, sid, acct, reg, req.Name)
		if err != nil {
			writeJSON11Err(w, http.StatusBadRequest, "PipelineNotFoundException", err.Error())
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{"pipelineExecutionId": exec.PipelineExecutionId})
		return true

	case "GetPipelineState":
		var req struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var pl CPPipeline
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCPPipeline, req.Name, &pl); !ok {
			writeJSON11Err(w, http.StatusBadRequest, "PipelineNotFoundException", "Pipeline not found")
			return true
		}
		execs, _ := ListTyped[CPExecution](ctx, s.store, sid, acct, reg, kindCPExec)
		var latest *CPExecution
		for i := range execs {
			if execs[i].PipelineName == req.Name {
				if latest == nil || execs[i].StartTime >= latest.StartTime {
					latest = &execs[i]
				}
			}
		}
		stages := []CPStageExecState{}
		if latest != nil {
			stages = latest.StageStates
		}
		writeJSON11(w, http.StatusOK, map[string]any{"pipelineName": pl.Name, "pipelineVersion": pl.Version, "stageStates": stages})
		return true

	case "GetPipelineExecution":
		var req struct {
			PipelineName        string `json:"pipelineName"`
			PipelineExecutionId string `json:"pipelineExecutionId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var exec CPExecution
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCPExec, req.PipelineExecutionId, &exec); !ok {
			writeJSON11Err(w, http.StatusBadRequest, "PipelineExecutionNotFoundException", "Execution not found")
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{"pipelineExecution": exec})
		return true

	case "ListPipelineExecutions":
		var req struct {
			PipelineName string `json:"pipelineName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		execs, _ := ListTyped[CPExecution](ctx, s.store, sid, acct, reg, kindCPExec)
		out := make([]CPExecution, 0)
		for _, e := range execs {
			if e.PipelineName == req.PipelineName {
				out = append(out, e)
			}
		}
		writeJSON11(w, http.StatusOK, map[string]any{"pipelineExecutionSummaries": out})
		return true

	case "ListActionExecutions":
		var req struct {
			PipelineName string `json:"pipelineName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		execs, _ := ListTyped[CPExecution](ctx, s.store, sid, acct, reg, kindCPExec)
		details := make([]map[string]any, 0)
		for _, e := range execs {
			if req.PipelineName != "" && e.PipelineName != req.PipelineName {
				continue
			}
			for _, st := range e.StageStates {
				for _, a := range st.ActionStates {
					details = append(details, map[string]any{
						"pipelineExecutionId": e.PipelineExecutionId,
						"stageName":           st.StageName,
						"actionName":          a.ActionName,
						"status":              a.LatestExecution["status"],
						"summary":             a.LatestExecution["summary"],
						"token":               a.LatestExecution["token"],
						"externalExecutionId": a.LatestExecution["externalExecutionId"],
						"lastUpdateTime":      e.LastUpdateTime,
					})
				}
			}
		}
		writeJSON11(w, http.StatusOK, map[string]any{"actionExecutionDetails": details})
		return true

	case "PutApprovalResult":
		var req struct {
			PipelineName string `json:"pipelineName"`
			StageName    string `json:"stageName"`
			ActionName   string `json:"actionName"`
			Result       struct {
				Summary string `json:"summary"`
				Status  string `json:"status"` // Approved, Rejected
			} `json:"result"`
			Token string `json:"token"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		execs, _ := ListTyped[CPExecution](ctx, s.store, sid, acct, reg, kindCPExec)
		for i := range execs {
			if execs[i].PipelineName != req.PipelineName || execs[i].Status != "InProgress" {
				continue
			}
			updated := false
			for si := range execs[i].StageStates {
				st := &execs[i].StageStates[si]
				if st.StageName != req.StageName {
					continue
				}
				for ai := range st.ActionStates {
					if st.ActionStates[ai].ActionName == req.ActionName {
						if expected, _ := st.ActionStates[ai].LatestExecution["token"].(string); expected != "" && req.Token != "" && req.Token != expected {
							writeJSON11Err(w, http.StatusBadRequest, "InvalidApprovalTokenException", "Approval token mismatch")
							return true
						}
						newSt := "Succeeded"
						if strings.EqualFold(req.Result.Status, "Rejected") {
							newSt = "Failed"
						}
						st.ActionStates[ai].LatestExecution = map[string]any{"status": newSt, "summary": req.Result.Summary}
						st.LatestExecution = map[string]any{"pipelineExecutionId": execs[i].PipelineExecutionId, "status": newSt}
						updated = true
					}
				}
			}
			if updated {
				// Resume remaining stages if approved.
				if strings.EqualFold(req.Result.Status, "Approved") {
					var pl CPPipeline
					if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCPPipeline, req.PipelineName, &pl); ok {
						s.advanceExecution(ctx, sid, acct, reg, pl, &execs[i])
					}
				} else {
					execs[i].Status = "Failed"
				}
				execs[i].LastUpdateTime = float64(time.Now().UTC().Unix())
				_ = s.store.Put(ctx, sid, acct, reg, kindCPExec, execs[i].PipelineExecutionId, execs[i])
				writeJSON11(w, http.StatusOK, map[string]any{"approvedAt": execs[i].LastUpdateTime})
				return true
			}
		}
		writeJSON11Err(w, http.StatusBadRequest, "InvalidApprovalTokenException", "No pending approval action found")
		return true
	}
	return false
}

func (s *CodePipelineService) executePipeline(ctx context.Context, sid, acct, reg, name string) (CPExecution, error) {
	var pl CPPipeline
	if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCPPipeline, name, &pl); !ok {
		return CPExecution{}, fmt.Errorf("pipeline not found: %s", name)
	}
	now := float64(time.Now().UTC().Unix())
	exec := CPExecution{
		PipelineExecutionId: randID(16),
		PipelineName:        name,
		PipelineVersion:     pl.Version,
		Status:              "InProgress",
		StartTime:           now,
		LastUpdateTime:      now,
		StageStates:         make([]CPStageExecState, 0, len(pl.Stages)),
	}
	for _, st := range pl.Stages {
		as := make([]CPActionExecState, 0, len(st.Actions))
		for _, a := range st.Actions {
			as = append(as, CPActionExecState{ActionName: a.Name, LatestExecution: map[string]any{"status": "Pending"}})
		}
		exec.StageStates = append(exec.StageStates, CPStageExecState{
			StageName:       st.Name,
			ActionStates:    as,
			LatestExecution: map[string]any{"pipelineExecutionId": exec.PipelineExecutionId, "status": "Pending"},
		})
	}
	s.advanceExecution(ctx, sid, acct, reg, pl, &exec)
	_ = s.store.Put(ctx, sid, acct, reg, kindCPExec, exec.PipelineExecutionId, exec)
	return exec, nil
}

func (s *CodePipelineService) advanceExecution(ctx context.Context, sid, acct, reg string, pl CPPipeline, exec *CPExecution) {
	for si, stDef := range pl.Stages {
		stState := &exec.StageStates[si]
		if cur, _ := stState.LatestExecution["status"].(string); cur == "Succeeded" {
			continue
		}
		stageStatus := "Succeeded"
		for ai, aDef := range stDef.Actions {
			aState := &stState.ActionStates[ai]
			if cur, _ := aState.LatestExecution["status"].(string); cur == "Succeeded" {
				continue
			}
			category := aDef.ActionTypeId["category"]
			provider := aDef.ActionTypeId["provider"]
			switch {
			case category == "Approval":
				aState.LatestExecution = map[string]any{"status": "InProgress", "token": randID(8)}
				stState.LatestExecution = map[string]any{"pipelineExecutionId": exec.PipelineExecutionId, "status": "InProgress"}
				exec.Status = "InProgress"
				return
			case category == "Build" && provider == "CodeBuild" && s.codeBuild != nil:
				projName, _ := aDef.Configuration["ProjectName"].(string)
				if projName != "" {
					b, err := s.codeBuild.StartBuildSyncOrAsync(ctx, sid, acct, reg, projName, "", true)
					if err != nil || b.BuildStatus != "SUCCEEDED" {
						aState.LatestExecution = map[string]any{"status": "Failed", "externalExecutionId": b.Id}
						stageStatus = "Failed"
						break
					}
					aState.LatestExecution = map[string]any{"status": "Succeeded", "externalExecutionId": b.Id}
					continue
				}
				aState.LatestExecution = map[string]any{"status": "Succeeded"}
			case category == "Deploy" && provider == "CodeDeploy" && s.codeDeploy != nil:
				appName, _ := aDef.Configuration["ApplicationName"].(string)
				dgName, _ := aDef.Configuration["DeploymentGroupName"].(string)
				if appName != "" && dgName != "" {
					dep, err := s.codeDeploy.RunDeployment(ctx, sid, acct, reg, appName, dgName, nil)
					if err != nil || dep.Status != "Succeeded" {
						aState.LatestExecution = map[string]any{"status": "Failed", "externalExecutionId": dep.DeploymentId}
						stageStatus = "Failed"
						break
					}
					aState.LatestExecution = map[string]any{"status": "Succeeded", "externalExecutionId": dep.DeploymentId}
					continue
				}
				aState.LatestExecution = map[string]any{"status": "Succeeded"}
			case category == "Source" && provider == "CodeCommit":
				s.mu.RLock()
				cc := s.codeCommit
				s.mu.RUnlock()
				repoName, _ := aDef.Configuration["RepositoryName"].(string)
				if cc != nil && repoName != "" {
					if _, ok := cc.getRepo(ctx, sid, acct, reg, repoName); !ok {
						aState.LatestExecution = map[string]any{"status": "Failed", "summary": "CodeCommit repository not found: " + repoName}
						stageStatus = "Failed"
						break
					}
				}
				aState.LatestExecution = map[string]any{"status": "Succeeded", "summary": "Source checked: " + repoName}
			case category == "Source" && provider == "S3":
				s.mu.RLock()
				gw, sc := s.gw, s.seedCaller
				s.mu.RUnlock()
				bucket, _ := aDef.Configuration["S3Bucket"].(string)
				key, _ := aDef.Configuration["S3ObjectKey"].(string)
				if gw != nil && sc != nil && bucket != "" && key != "" {
					if caller := sc(sid); caller != nil {
						req := httptest.NewRequest(http.MethodHead, "/"+url.PathEscape(bucket)+"/"+strings.TrimPrefix(key, "/"), nil)
						req = req.WithContext(ctx)
						gateway.SignRequestV4(req, nil, caller.AccessKeyID, caller.SecretAccessKey, reg, "s3", time.Now().UTC())
						rr := httptest.NewRecorder()
						gw.ServeHTTP(rr, req)
						if rr.Code >= 400 {
							aState.LatestExecution = map[string]any{"status": "Failed", "summary": fmt.Sprintf("S3 source %s/%s not found (%d)", bucket, key, rr.Code)}
							stageStatus = "Failed"
							break
						}
					}
				}
				aState.LatestExecution = map[string]any{"status": "Succeeded", "summary": "S3 source verified"}
			case category == "Deploy" && provider == "S3":
				s.mu.RLock()
				gw, sc := s.gw, s.seedCaller
				s.mu.RUnlock()
				bucket, _ := aDef.Configuration["BucketName"].(string)
				if gw != nil && sc != nil && bucket != "" {
					if caller := sc(sid); caller != nil {
						marker := []byte(fmt.Sprintf(`{"pipeline":%q,"executionId":%q,"deployedAt":%q}`, pl.Name, exec.PipelineExecutionId, time.Now().UTC().Format(time.RFC3339)))
						req := httptest.NewRequest(http.MethodPut, "/"+url.PathEscape(bucket)+"/_codepipeline/"+exec.PipelineExecutionId+".json", bytes.NewReader(marker))
						req = req.WithContext(ctx)
						gateway.SignRequestV4(req, marker, caller.AccessKeyID, caller.SecretAccessKey, reg, "s3", time.Now().UTC())
						rr := httptest.NewRecorder()
						gw.ServeHTTP(rr, req)
						if rr.Code >= 400 {
							aState.LatestExecution = map[string]any{"status": "Failed", "summary": fmt.Sprintf("S3 deploy failed (%d)", rr.Code)}
							stageStatus = "Failed"
							break
						}
					}
				}
				aState.LatestExecution = map[string]any{"status": "Succeeded", "summary": "Deployed to S3 bucket " + bucket}
			case category == "Invoke" && provider == "Lambda" || (category == "Deploy" && provider == "Lambda"):
				s.mu.RLock()
				gw, sc := s.gw, s.seedCaller
				s.mu.RUnlock()
				fnName, _ := aDef.Configuration["FunctionName"].(string)
				if gw != nil && sc != nil && fnName != "" {
					if caller := sc(sid); caller != nil {
						payload, _ := json.Marshal(map[string]any{"CodePipeline.job": map[string]any{"id": exec.PipelineExecutionId, "pipelineName": pl.Name}})
						req := httptest.NewRequest(http.MethodPost, "/2015-03-31/functions/"+url.PathEscape(fnName)+"/invocations", bytes.NewReader(payload))
						req = req.WithContext(ctx)
						gateway.SignRequestV4(req, payload, caller.AccessKeyID, caller.SecretAccessKey, reg, "lambda", time.Now().UTC())
						rr := httptest.NewRecorder()
						gw.ServeHTTP(rr, req)
						if rr.Code >= 400 {
							aState.LatestExecution = map[string]any{"status": "Failed", "summary": fmt.Sprintf("Lambda invoke failed (%d)", rr.Code)}
							stageStatus = "Failed"
							break
						}
					}
				}
				aState.LatestExecution = map[string]any{"status": "Succeeded", "summary": "Invoked Lambda " + fnName}
			case category == "Source" && provider == "ECR":
				s.mu.RLock()
				gw, sc := s.gw, s.seedCaller
				s.mu.RUnlock()
				repoName, _ := aDef.Configuration["RepositoryName"].(string)
				if gw != nil && sc != nil && repoName != "" {
					if caller := sc(sid); caller != nil {
						raw, _ := json.Marshal(map[string]any{"repositoryName": repoName})
						req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw)).WithContext(ctx)
						req.Header.Set("Content-Type", "application/x-amz-json-1.1")
						req.Header.Set("X-Amz-Target", "AmazonEC2ContainerRegistry_V20150921.DescribeImages")
						gateway.SignRequestV4(req, raw, caller.AccessKeyID, caller.SecretAccessKey, reg, "ecr", time.Now().UTC())
						rr := httptest.NewRecorder()
						gw.ServeHTTP(rr, req)
						if rr.Code >= 400 {
							aState.LatestExecution = map[string]any{"status": "Failed", "summary": fmt.Sprintf("ECR lookup failed (%d)", rr.Code)}
							stageStatus = "Failed"
							break
						}
					}
				}
				aState.LatestExecution = map[string]any{"status": "Succeeded", "summary": "ECR image verified: " + repoName}
			case category == "Deploy" && provider == "CloudFormation":
				s.mu.RLock()
				gw, sc := s.gw, s.seedCaller
				s.mu.RUnlock()
				stackName, _ := aDef.Configuration["StackName"].(string)
				if gw != nil && sc != nil && stackName != "" {
					if caller := sc(sid); caller != nil {
						f := url.Values{"Action": {"DescribeStacks"}, "StackName": {stackName}}
						chkReq := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(f.Encode())).WithContext(ctx)
						chkReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
						gateway.SignRequestV4(chkReq, []byte(f.Encode()), caller.AccessKeyID, caller.SecretAccessKey, reg, "cloudformation", time.Now().UTC())
						chkRR := httptest.NewRecorder()
						gw.ServeHTTP(chkRR, chkReq)
						action := "CreateStack"
						if chkRR.Code == http.StatusOK {
							action = "UpdateStack"
						}
						mf := url.Values{"Action": {action}, "StackName": {stackName}}
						if tb, ok := aDef.Configuration["TemplateBody"].(string); ok && tb != "" {
							mf.Set("TemplateBody", tb)
						}
						if tu, ok := aDef.Configuration["TemplatePath"].(string); ok && strings.HasPrefix(tu, "s3://") {
							mf.Set("TemplateURL", tu)
						}
						req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(mf.Encode())).WithContext(ctx)
						req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
						gateway.SignRequestV4(req, []byte(mf.Encode()), caller.AccessKeyID, caller.SecretAccessKey, reg, "cloudformation", time.Now().UTC())
						rr := httptest.NewRecorder()
						gw.ServeHTTP(rr, req)
						if rr.Code >= 400 {
							aState.LatestExecution = map[string]any{"status": "Failed", "summary": fmt.Sprintf("CloudFormation %s failed (%d)", action, rr.Code)}
							stageStatus = "Failed"
							break
						}
					}
				}
				aState.LatestExecution = map[string]any{"status": "Succeeded", "summary": "CloudFormation stack deployed: " + stackName}
			case category == "Deploy" && provider == "ECS":
				s.mu.RLock()
				gw, sc := s.gw, s.seedCaller
				s.mu.RUnlock()
				cluster, _ := aDef.Configuration["ClusterName"].(string)
				service, _ := aDef.Configuration["ServiceName"].(string)
				if gw != nil && sc != nil && service != "" {
					if caller := sc(sid); caller != nil {
						raw, _ := json.Marshal(map[string]any{"cluster": cluster, "service": service, "forceNewDeployment": true})
						req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw)).WithContext(ctx)
						req.Header.Set("Content-Type", "application/x-amz-json-1.1")
						req.Header.Set("X-Amz-Target", "AmazonEC2ContainerServiceV20141113.UpdateService")
						gateway.SignRequestV4(req, raw, caller.AccessKeyID, caller.SecretAccessKey, reg, "ecs", time.Now().UTC())
						rr := httptest.NewRecorder()
						gw.ServeHTTP(rr, req)
						if rr.Code >= 400 {
							aState.LatestExecution = map[string]any{"status": "Failed", "summary": fmt.Sprintf("ECS UpdateService failed (%d)", rr.Code)}
							stageStatus = "Failed"
							break
						}
					}
				}
				aState.LatestExecution = map[string]any{"status": "Succeeded", "summary": fmt.Sprintf("Updated ECS service %s/%s", cluster, service)}
			default:
				aState.LatestExecution = map[string]any{"status": "Succeeded"}
			}
			// Upload real artifact zip to configured S3 artifactStore for every outputArtifact.
			if stageStatus == "Succeeded" && len(aDef.OutputArtifacts) > 0 && pl.ArtifactStore != nil {
				if loc, _ := pl.ArtifactStore["location"].(string); loc != "" {
					s.uploadOutputArtifacts(ctx, sid, reg, loc, pl.Name, exec.PipelineExecutionId, stDef.Name, aDef.Name, aDef.OutputArtifacts)
				}
			}
		}
		stState.LatestExecution = map[string]any{"pipelineExecutionId": exec.PipelineExecutionId, "status": stageStatus}
		if stageStatus != "Succeeded" {
			exec.Status = "Failed"
			return
		}
	}
	exec.Status = "Succeeded"
	exec.LastUpdateTime = float64(time.Now().UTC().Unix())
}

func (s *CodePipelineService) uploadOutputArtifacts(ctx context.Context, sid, reg, bucket, pipeline, execID, stage, action string, outputs []map[string]any) {
	s.mu.RLock()
	gw, sc := s.gw, s.seedCaller
	s.mu.RUnlock()
	if gw == nil || sc == nil {
		return
	}
	caller := sc(sid)
	if caller == nil {
		return
	}
	for _, out := range outputs {
		name, _ := out["name"].(string)
		if name == "" {
			continue
		}
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		if w, err := zw.Create("artifact.json"); err == nil {
			meta, _ := json.Marshal(map[string]string{
				"pipeline":    pipeline,
				"executionId": execID,
				"stage":       stage,
				"action":      action,
				"artifact":    name,
				"createdAt":   time.Now().UTC().Format(time.RFC3339),
			})
			_, _ = w.Write(meta)
		}
		_ = zw.Close()
		key := fmt.Sprintf("/%s/%s/%s/%s.zip", url.PathEscape(bucket), url.PathEscape(pipeline), url.PathEscape(execID), url.PathEscape(name))
		req := httptest.NewRequest(http.MethodPut, key, bytes.NewReader(buf.Bytes())).WithContext(ctx)
		req.Header.Set("Content-Type", "application/zip")
		gateway.SignRequestV4(req, buf.Bytes(), caller.AccessKeyID, caller.SecretAccessKey, reg, "s3", time.Now().UTC())
		rr := httptest.NewRecorder()
		gw.ServeHTTP(rr, req)
	}
}
