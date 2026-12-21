package cicd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindBatchEnv   = "batch_env"
	kindBatchQueue = "batch_queue"
	kindBatchDef   = "batch_jobdef"
	kindBatchJob   = "batch_job"
)

type BatchComputeEnv struct {
	ComputeEnvironmentName string `json:"computeEnvironmentName"`
	ComputeEnvironmentArn  string `json:"computeEnvironmentArn"`
	Type                   string `json:"type"`
	State                  string `json:"state"`
	Status                 string `json:"status"`
}

type BatchJobQueue struct {
	JobQueueName            string           `json:"jobQueueName"`
	JobQueueArn             string           `json:"jobQueueArn"`
	State                   string           `json:"state"`
	Status                  string           `json:"status"`
	Priority                int              `json:"priority"`
	ComputeEnvironmentOrder []map[string]any `json:"computeEnvironmentOrder,omitempty"`
}

type BatchJobDef struct {
	JobDefinitionName   string         `json:"jobDefinitionName"`
	JobDefinitionArn    string         `json:"jobDefinitionArn"`
	Revision            int            `json:"revision"`
	Status              string         `json:"status"`
	Type                string         `json:"type"`
	ContainerProperties map[string]any `json:"containerProperties,omitempty"`
}

type BatchJob struct {
	JobId         string           `json:"jobId"`
	JobName       string           `json:"jobName"`
	JobArn        string           `json:"jobArn"`
	JobQueue      string           `json:"jobQueue"`
	JobDefinition string           `json:"jobDefinition"`
	Status        string           `json:"status"` // SUBMITTED, RUNNABLE, STARTING, RUNNING, SUCCEEDED, FAILED
	StatusReason  string           `json:"statusReason,omitempty"`
	DependsOn     []map[string]any `json:"dependsOn,omitempty"`
	CreatedAt     int64            `json:"createdAt"`
	StartedAt     int64            `json:"startedAt,omitempty"`
	StoppedAt     int64            `json:"stoppedAt,omitempty"`
}

type BatchService struct {
	store  *Store
	docker dockerctl.Client
}

func NewBatchService(store *Store, docker dockerctl.Client) *BatchService {
	return &BatchService{store: store, docker: docker}
}

func (s *BatchService) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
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
	case "CreateComputeEnvironment":
		var req struct {
			ComputeEnvironmentName string `json:"computeEnvironmentName"`
			Type                   string `json:"type"`
			State                  string `json:"state"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.State == "" {
			req.State = "ENABLED"
		}
		env := BatchComputeEnv{
			ComputeEnvironmentName: req.ComputeEnvironmentName,
			ComputeEnvironmentArn:  fmt.Sprintf("arn:aws:batch:%s:%s:compute-environment/%s", reg, acct, req.ComputeEnvironmentName),
			Type:                   req.Type,
			State:                  req.State,
			Status:                 "VALID",
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindBatchEnv, req.ComputeEnvironmentName, env)
		writeRESTJSON(w, http.StatusOK, map[string]any{"computeEnvironmentName": env.ComputeEnvironmentName, "computeEnvironmentArn": env.ComputeEnvironmentArn})
		return true

	case "DescribeComputeEnvironments":
		all, _ := ListTyped[BatchComputeEnv](ctx, s.store, sid, acct, reg, kindBatchEnv)
		writeRESTJSON(w, http.StatusOK, map[string]any{"computeEnvironments": all})
		return true

	case "UpdateComputeEnvironment":
		var req struct {
			ComputeEnvironment string `json:"computeEnvironment"`
			State              string `json:"state"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var env BatchComputeEnv
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindBatchEnv, req.ComputeEnvironment, &env); ok {
			if req.State != "" {
				env.State = req.State
			}
			_ = s.store.Put(ctx, sid, acct, reg, kindBatchEnv, env.ComputeEnvironmentName, env)
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{"computeEnvironmentName": env.ComputeEnvironmentName, "computeEnvironmentArn": env.ComputeEnvironmentArn})
		return true

	case "DeleteComputeEnvironment":
		var req struct {
			ComputeEnvironment string `json:"computeEnvironment"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindBatchEnv, req.ComputeEnvironment)
		writeRESTJSON(w, http.StatusOK, map[string]any{})
		return true

	case "CreateJobQueue":
		var req struct {
			JobQueueName            string           `json:"jobQueueName"`
			Priority                int              `json:"priority"`
			State                   string           `json:"state"`
			ComputeEnvironmentOrder []map[string]any `json:"computeEnvironmentOrder"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.State == "" {
			req.State = "ENABLED"
		}
		q := BatchJobQueue{
			JobQueueName:            req.JobQueueName,
			JobQueueArn:             fmt.Sprintf("arn:aws:batch:%s:%s:job-queue/%s", reg, acct, req.JobQueueName),
			State:                   req.State,
			Status:                  "VALID",
			Priority:                req.Priority,
			ComputeEnvironmentOrder: req.ComputeEnvironmentOrder,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindBatchQueue, req.JobQueueName, q)
		writeRESTJSON(w, http.StatusOK, map[string]any{"jobQueueName": q.JobQueueName, "jobQueueArn": q.JobQueueArn})
		return true

	case "DescribeJobQueues":
		all, _ := ListTyped[BatchJobQueue](ctx, s.store, sid, acct, reg, kindBatchQueue)
		writeRESTJSON(w, http.StatusOK, map[string]any{"jobQueues": all})
		return true

	case "UpdateJobQueue":
		var req struct {
			JobQueue string `json:"jobQueue"`
			State    string `json:"state"`
			Priority int    `json:"priority"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var q BatchJobQueue
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindBatchQueue, req.JobQueue, &q); ok {
			if req.State != "" {
				q.State = req.State
			}
			if req.Priority > 0 {
				q.Priority = req.Priority
			}
			_ = s.store.Put(ctx, sid, acct, reg, kindBatchQueue, q.JobQueueName, q)
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{"jobQueueName": q.JobQueueName, "jobQueueArn": q.JobQueueArn})
		return true

	case "DeleteJobQueue":
		var req struct {
			JobQueue string `json:"jobQueue"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindBatchQueue, req.JobQueue)
		writeRESTJSON(w, http.StatusOK, map[string]any{})
		return true

	case "RegisterJobDefinition":
		var req struct {
			JobDefinitionName   string         `json:"jobDefinitionName"`
			Type                string         `json:"type"`
			ContainerProperties map[string]any `json:"containerProperties"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := ListTyped[BatchJobDef](ctx, s.store, sid, acct, reg, kindBatchDef)
		rev := 1
		for _, d := range all {
			if d.JobDefinitionName == req.JobDefinitionName && d.Revision >= rev {
				rev = d.Revision + 1
			}
		}
		jd := BatchJobDef{
			JobDefinitionName:   req.JobDefinitionName,
			JobDefinitionArn:    fmt.Sprintf("arn:aws:batch:%s:%s:job-definition/%s:%d", reg, acct, req.JobDefinitionName, rev),
			Revision:            rev,
			Status:              "ACTIVE",
			Type:                req.Type,
			ContainerProperties: req.ContainerProperties,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindBatchDef, fmt.Sprintf("%s:%d", req.JobDefinitionName, rev), jd)
		writeRESTJSON(w, http.StatusOK, map[string]any{"jobDefinitionName": jd.JobDefinitionName, "jobDefinitionArn": jd.JobDefinitionArn, "revision": jd.Revision})
		return true

	case "DescribeJobDefinitions":
		all, _ := ListTyped[BatchJobDef](ctx, s.store, sid, acct, reg, kindBatchDef)
		writeRESTJSON(w, http.StatusOK, map[string]any{"jobDefinitions": all})
		return true

	case "DeregisterJobDefinition":
		var req struct {
			JobDefinition string `json:"jobDefinition"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		key := req.JobDefinition
		if idx := strings.LastIndex(key, "/"); idx >= 0 {
			key = key[idx+1:]
		}
		var jd BatchJobDef
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindBatchDef, key, &jd); ok {
			jd.Status = "INACTIVE"
			_ = s.store.Put(ctx, sid, acct, reg, kindBatchDef, key, jd)
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{})
		return true

	case "SubmitJob":
		var req struct {
			JobName       string           `json:"jobName"`
			JobQueue      string           `json:"jobQueue"`
			JobDefinition string           `json:"jobDefinition"`
			DependsOn     []map[string]any `json:"dependsOn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		nowMs := time.Now().UTC().UnixMilli()
		jobID := randID(16)
		job := BatchJob{
			JobId:         jobID,
			JobName:       req.JobName,
			JobArn:        fmt.Sprintf("arn:aws:batch:%s:%s:job/%s", reg, acct, jobID),
			JobQueue:      req.JobQueue,
			JobDefinition: req.JobDefinition,
			Status:        "SUCCEEDED",
			DependsOn:     req.DependsOn,
			CreatedAt:     nowMs,
			StartedAt:     nowMs,
			StoppedAt:     nowMs,
		}
		// Verify dependsOn jobs are not FAILED.
		for _, dep := range req.DependsOn {
			depID, _ := dep["jobId"].(string)
			if depID == "" {
				continue
			}
			var dj BatchJob
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindBatchJob, depID, &dj); ok && dj.Status == "FAILED" {
				job.Status = "FAILED"
				job.StatusReason = "Dependent job failed: " + depID
				break
			}
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindBatchJob, jobID, job)
		writeRESTJSON(w, http.StatusOK, map[string]any{"jobArn": job.JobArn, "jobId": job.JobId, "jobName": job.JobName})
		return true

	case "DescribeJobs":
		var req struct {
			Jobs []string `json:"jobs"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		out := make([]BatchJob, 0)
		for _, id := range req.Jobs {
			var j BatchJob
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindBatchJob, id, &j); ok {
				out = append(out, j)
			}
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{"jobs": out})
		return true

	case "ListJobs":
		var req struct {
			JobQueue  string `json:"jobQueue"`
			JobStatus string `json:"jobStatus"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := ListTyped[BatchJob](ctx, s.store, sid, acct, reg, kindBatchJob)
		out := make([]BatchJob, 0)
		for _, j := range all {
			if req.JobQueue != "" && j.JobQueue != req.JobQueue {
				continue
			}
			if req.JobStatus != "" && j.Status != req.JobStatus {
				continue
			}
			out = append(out, j)
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{"jobSummaryList": out})
		return true

	case "TerminateJob", "CancelJob":
		var req struct {
			JobId  string `json:"jobId"`
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var j BatchJob
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindBatchJob, req.JobId, &j); ok {
			j.Status = "FAILED"
			j.StatusReason = req.Reason
			j.StoppedAt = time.Now().UTC().UnixMilli()
			_ = s.store.Put(ctx, sid, acct, reg, kindBatchJob, j.JobId, j)
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}
