package cicd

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
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindBatchEnv   = "batch_env"
	kindBatchQueue = "batch_queue"
	kindBatchDef   = "batch_jobdef"
	kindBatchJob   = "batch_job"
)

type BatchComputeEnv struct {
	ComputeEnvironmentName string         `json:"computeEnvironmentName"`
	ComputeEnvironmentArn  string         `json:"computeEnvironmentArn"`
	Type                   string         `json:"type"`
	State                  string         `json:"state"`
	Status                 string         `json:"status"`
	ServiceRole            string         `json:"serviceRole,omitempty"`
	ComputeResources       map[string]any `json:"computeResources,omitempty"`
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
	JobId           string           `json:"jobId"`
	JobName         string           `json:"jobName"`
	JobArn          string           `json:"jobArn"`
	JobQueue        string           `json:"jobQueue"`
	JobDefinition   string           `json:"jobDefinition"`
	Status          string           `json:"status"` // SUBMITTED, RUNNABLE, STARTING, RUNNING, SUCCEEDED, FAILED
	StatusReason    string           `json:"statusReason,omitempty"`
	DependsOn       []map[string]any `json:"dependsOn,omitempty"`
	Container       map[string]any   `json:"container,omitempty"`
	ArrayProperties map[string]any   `json:"arrayProperties,omitempty"`
	Attempts        []map[string]any `json:"attempts,omitempty"`
	CreatedAt       int64            `json:"createdAt"`
	StartedAt       int64            `json:"startedAt,omitempty"`
	StoppedAt       int64            `json:"stoppedAt,omitempty"`
	LogOutput       string           `json:"_logOutput,omitempty"`
	ContainerID     string           `json:"_containerId,omitempty"`
}

type BatchRoleAssumer func(ctx context.Context, sid, acct, roleARN, sessionName string) (*sts.CallerIdentity, error)

type BatchService struct {
	store       *Store
	docker      dockerctl.Client
	ec2Store    *ec2cp.Store
	logSink     LogSinkFunc
	ecrAuthFn   func(sid, acct, reg string) string
	roleAssumer BatchRoleAssumer

	mu      sync.Mutex
	cancels map[string]context.CancelFunc
	jobs    map[string]string // session|jobId -> containerID
}

func NewBatchService(store *Store, docker dockerctl.Client) *BatchService {
	return &BatchService{
		store:   store,
		docker:  docker,
		cancels: make(map[string]context.CancelFunc),
		jobs:    make(map[string]string),
	}
}

func (s *BatchService) SetEC2Store(es *ec2cp.Store) {
	s.mu.Lock()
	s.ec2Store = es
	s.mu.Unlock()
}

func (s *BatchService) SetLogSink(fn LogSinkFunc) {
	s.mu.Lock()
	s.logSink = fn
	s.mu.Unlock()
}

func (s *BatchService) SetECRAuthFunc(fn func(sid, acct, reg string) string) {
	s.mu.Lock()
	s.ecrAuthFn = fn
	s.mu.Unlock()
}

func (s *BatchService) SetRoleAssumer(fn BatchRoleAssumer) {
	s.mu.Lock()
	s.roleAssumer = fn
	s.mu.Unlock()
}

func (s *BatchService) StopSession(ctx context.Context, sid string) error {
	s.mu.Lock()
	prefix := sid + "|"
	var cancels []context.CancelFunc
	var cids []string
	for k, fn := range s.cancels {
		if strings.HasPrefix(k, prefix) {
			cancels = append(cancels, fn)
			delete(s.cancels, k)
		}
	}
	for k, cid := range s.jobs {
		if strings.HasPrefix(k, prefix) {
			if cid != "" {
				cids = append(cids, cid)
			}
			delete(s.jobs, k)
		}
	}
	s.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
	if s.docker != nil {
		for _, cid := range cids {
			_ = s.docker.StopRemoveContainer(ctx, cid)
		}
	}
	return nil
}

func (s *BatchService) resolveQueue(ctx context.Context, sid, acct, reg, ref string) (BatchJobQueue, bool) {
	var q BatchJobQueue
	if ok, _ := s.store.Get(ctx, sid, acct, reg, kindBatchQueue, ref, &q); ok {
		return q, true
	}
	all, _ := ListTyped[BatchJobQueue](ctx, s.store, sid, acct, reg, kindBatchQueue)
	for _, cur := range all {
		if cur.JobQueueName == ref || cur.JobQueueArn == ref {
			return cur, true
		}
	}
	return BatchJobQueue{}, false
}

func (s *BatchService) resolveJobDef(ctx context.Context, sid, acct, reg, ref string) (BatchJobDef, bool) {
	key := ref
	if idx := strings.LastIndex(key, "/"); idx >= 0 {
		key = key[idx+1:]
	}
	var jd BatchJobDef
	if ok, _ := s.store.Get(ctx, sid, acct, reg, kindBatchDef, key, &jd); ok {
		return jd, true
	}
	all, _ := ListTyped[BatchJobDef](ctx, s.store, sid, acct, reg, kindBatchDef)
	var best BatchJobDef
	found := false
	for _, cur := range all {
		if cur.JobDefinitionArn == ref {
			return cur, true
		}
		if cur.JobDefinitionName == key && cur.Status == "ACTIVE" && (!found || cur.Revision > best.Revision) {
			best = cur
			found = true
		}
	}
	return best, found
}

func (s *BatchService) resolveEnvFromQueue(ctx context.Context, sid, acct, reg string, q BatchJobQueue) (BatchComputeEnv, bool) {
	if len(q.ComputeEnvironmentOrder) == 0 {
		return BatchComputeEnv{}, false
	}
	ref, _ := q.ComputeEnvironmentOrder[0]["computeEnvironment"].(string)
	if ref == "" {
		return BatchComputeEnv{}, false
	}
	var env BatchComputeEnv
	if ok, _ := s.store.Get(ctx, sid, acct, reg, kindBatchEnv, ref, &env); ok {
		return env, true
	}
	all, _ := ListTyped[BatchComputeEnv](ctx, s.store, sid, acct, reg, kindBatchEnv)
	for _, e := range all {
		if e.ComputeEnvironmentName == ref || e.ComputeEnvironmentArn == ref {
			return e, true
		}
	}
	return BatchComputeEnv{}, false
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
			ComputeEnvironmentName string         `json:"computeEnvironmentName"`
			Type                   string         `json:"type"`
			State                  string         `json:"state"`
			ServiceRole            string         `json:"serviceRole"`
			ComputeResources       map[string]any `json:"computeResources"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if strings.TrimSpace(req.ComputeEnvironmentName) == "" {
			writeRESTJSON(w, http.StatusBadRequest, map[string]string{"message": "computeEnvironmentName is required"})
			return true
		}
		if req.State == "" {
			req.State = "ENABLED"
		}
		if req.Type == "" {
			req.Type = "MANAGED"
		}
		env := BatchComputeEnv{
			ComputeEnvironmentName: req.ComputeEnvironmentName,
			ComputeEnvironmentArn:  fmt.Sprintf("arn:aws:batch:%s:%s:compute-environment/%s", reg, acct, req.ComputeEnvironmentName),
			Type:                   req.Type,
			State:                  req.State,
			Status:                 "VALID",
			ServiceRole:            req.ServiceRole,
			ComputeResources:       req.ComputeResources,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindBatchEnv, req.ComputeEnvironmentName, env)
		writeRESTJSON(w, http.StatusOK, map[string]any{"computeEnvironmentName": env.ComputeEnvironmentName, "computeEnvironmentArn": env.ComputeEnvironmentArn})
		return true

	case "DescribeComputeEnvironments":
		var req struct {
			ComputeEnvironments []string `json:"computeEnvironments"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := ListTyped[BatchComputeEnv](ctx, s.store, sid, acct, reg, kindBatchEnv)
		if len(req.ComputeEnvironments) > 0 {
			want := map[string]bool{}
			for _, v := range req.ComputeEnvironments {
				want[v] = true
			}
			filtered := make([]BatchComputeEnv, 0, len(req.ComputeEnvironments))
			for _, e := range all {
				if want[e.ComputeEnvironmentName] || want[e.ComputeEnvironmentArn] {
					filtered = append(filtered, e)
				}
			}
			all = filtered
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{"computeEnvironments": all})
		return true

	case "UpdateComputeEnvironment":
		var req struct {
			ComputeEnvironment string         `json:"computeEnvironment"`
			State              string         `json:"state"`
			ComputeResources   map[string]any `json:"computeResources"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var env BatchComputeEnv
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindBatchEnv, req.ComputeEnvironment, &env); ok {
			if req.State != "" {
				env.State = req.State
			}
			if req.ComputeResources != nil {
				env.ComputeResources = req.ComputeResources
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
		key := req.ComputeEnvironment
		if idx := strings.LastIndex(key, "/"); idx >= 0 {
			key = key[idx+1:]
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindBatchEnv, key)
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
		var req struct {
			JobQueues []string `json:"jobQueues"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := ListTyped[BatchJobQueue](ctx, s.store, sid, acct, reg, kindBatchQueue)
		if len(req.JobQueues) > 0 {
			want := map[string]bool{}
			for _, v := range req.JobQueues {
				want[v] = true
			}
			filtered := make([]BatchJobQueue, 0, len(req.JobQueues))
			for _, q := range all {
				if want[q.JobQueueName] || want[q.JobQueueArn] {
					filtered = append(filtered, q)
				}
			}
			all = filtered
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{"jobQueues": all})
		return true

	case "UpdateJobQueue":
		var req struct {
			JobQueue                string           `json:"jobQueue"`
			State                   string           `json:"state"`
			Priority                int              `json:"priority"`
			ComputeEnvironmentOrder []map[string]any `json:"computeEnvironmentOrder"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if q, ok := s.resolveQueue(ctx, sid, acct, reg, req.JobQueue); ok {
			if req.State != "" {
				q.State = req.State
			}
			if req.Priority > 0 {
				q.Priority = req.Priority
			}
			if req.ComputeEnvironmentOrder != nil {
				q.ComputeEnvironmentOrder = req.ComputeEnvironmentOrder
			}
			_ = s.store.Put(ctx, sid, acct, reg, kindBatchQueue, q.JobQueueName, q)
			writeRESTJSON(w, http.StatusOK, map[string]any{"jobQueueName": q.JobQueueName, "jobQueueArn": q.JobQueueArn})
			return true
		}
		writeRESTJSON(w, http.StatusBadRequest, map[string]string{"message": "JobQueue not found: " + req.JobQueue})
		return true

	case "DeleteJobQueue":
		var req struct {
			JobQueue string `json:"jobQueue"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		key := req.JobQueue
		if idx := strings.LastIndex(key, "/"); idx >= 0 {
			key = key[idx+1:]
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindBatchQueue, key)
		writeRESTJSON(w, http.StatusOK, map[string]any{})
		return true

	case "RegisterJobDefinition":
		var req struct {
			JobDefinitionName   string         `json:"jobDefinitionName"`
			Type                string         `json:"type"`
			ContainerProperties map[string]any `json:"containerProperties"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.Type == "" {
			req.Type = "container"
		}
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
		var req struct {
			JobDefinitions    []string `json:"jobDefinitions"`
			JobDefinitionName string   `json:"jobDefinitionName"`
			Status            string   `json:"status"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := ListTyped[BatchJobDef](ctx, s.store, sid, acct, reg, kindBatchDef)
		if len(req.JobDefinitions) > 0 || req.JobDefinitionName != "" || req.Status != "" {
			want := map[string]bool{}
			for _, v := range req.JobDefinitions {
				want[v] = true
			}
			filtered := make([]BatchJobDef, 0)
			for _, d := range all {
				if len(want) > 0 && !want[d.JobDefinitionArn] && !want[d.JobDefinitionName] && !want[fmt.Sprintf("%s:%d", d.JobDefinitionName, d.Revision)] {
					continue
				}
				if req.JobDefinitionName != "" && d.JobDefinitionName != req.JobDefinitionName {
					continue
				}
				if req.Status != "" && !strings.EqualFold(d.Status, req.Status) {
					continue
				}
				filtered = append(filtered, d)
			}
			all = filtered
		}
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
			JobName            string           `json:"jobName"`
			JobQueue           string           `json:"jobQueue"`
			JobDefinition      string           `json:"jobDefinition"`
			DependsOn          []map[string]any `json:"dependsOn"`
			ContainerOverrides map[string]any   `json:"containerOverrides"`
			ArrayProperties    map[string]any   `json:"arrayProperties"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		q, qOK := s.resolveQueue(ctx, sid, acct, reg, req.JobQueue)
		if !qOK {
			writeRESTJSON(w, http.StatusBadRequest, map[string]string{"message": "JobQueue not found: " + req.JobQueue})
			return true
		}
		if q.State != "" && !strings.EqualFold(q.State, "ENABLED") {
			writeRESTJSON(w, http.StatusBadRequest, map[string]string{"message": "JobQueue is not ENABLED: " + q.JobQueueName})
			return true
		}
		jd, jdOK := s.resolveJobDef(ctx, sid, acct, reg, req.JobDefinition)
		if !jdOK || jd.Status != "ACTIVE" {
			writeRESTJSON(w, http.StatusBadRequest, map[string]string{"message": "ACTIVE JobDefinition not found: " + req.JobDefinition})
			return true
		}

		nowMs := time.Now().UTC().UnixMilli()
		jobID := randID(16)
		logStream := fmt.Sprintf("%s/default/%s", jd.JobDefinitionName, jobID)
		job := BatchJob{
			JobId:           jobID,
			JobName:         req.JobName,
			JobArn:          fmt.Sprintf("arn:aws:batch:%s:%s:job/%s", reg, acct, jobID),
			JobQueue:        q.JobQueueName,
			JobDefinition:   fmt.Sprintf("%s:%d", jd.JobDefinitionName, jd.Revision),
			Status:          "SUBMITTED",
			DependsOn:       req.DependsOn,
			ArrayProperties: req.ArrayProperties,
			Container: map[string]any{
				"logStreamName": logStream,
			},
			CreatedAt: nowMs,
		}

		// Unit-test fast path when docker is nil (no container runtime).
		if s.docker == nil {
			job.Status = "SUCCEEDED"
			job.StartedAt = nowMs
			job.StoppedAt = nowMs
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
		}

		_ = s.store.Put(ctx, sid, acct, reg, kindBatchJob, jobID, job)
		jobCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		s.mu.Lock()
		s.cancels[sid+"|"+jobID] = cancel
		s.mu.Unlock()

		env, _ := s.resolveEnvFromQueue(ctx, sid, acct, reg, q)
		arraySize := intFromAny(req.ArrayProperties["size"], 1)
		if arraySize > 1 {
			go s.runArrayJob(jobCtx, sid, acct, reg, job, jd, env, req.ContainerOverrides, arraySize)
		} else {
			go s.runJobContainer(jobCtx, sid, acct, reg, job, jd, env, req.ContainerOverrides, -1)
		}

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
		s.mu.Lock()
		key := sid + "|" + req.JobId
		cancel := s.cancels[key]
		cid := s.jobs[key]
		delete(s.cancels, key)
		delete(s.jobs, key)
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if cid != "" && s.docker != nil {
			_ = s.docker.StopRemoveContainer(ctx, cid)
		}
		var j BatchJob
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindBatchJob, req.JobId, &j); ok {
			j.Status = "FAILED"
			j.StatusReason = req.Reason
			if j.StatusReason == "" {
				j.StatusReason = "Terminated by user"
			}
			j.StoppedAt = time.Now().UTC().UnixMilli()
			_ = s.store.Put(ctx, sid, acct, reg, kindBatchJob, j.JobId, j)
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}

func (s *BatchService) runArrayJob(ctx context.Context, sid, acct, reg string, parent BatchJob, jd BatchJobDef, env BatchComputeEnv, overrides map[string]any, size int) {
	defer s.cleanupJob(sid, parent.JobId)
	if size > 16 {
		size = 16
	}
	parent.Status = "RUNNING"
	parent.StartedAt = time.Now().UTC().UnixMilli()
	_ = s.store.Put(ctx, sid, acct, reg, kindBatchJob, parent.JobId, parent)

	succeeded, failed := 0, 0
	var combinedLogs strings.Builder
	for i := 0; i < size; i++ {
		if ctx.Err() != nil {
			failed += size - i
			break
		}
		child := parent
		child.JobId = fmt.Sprintf("%s:%d", parent.JobId, i)
		child.JobName = fmt.Sprintf("%s[%d]", parent.JobName, i)
		child.ArrayProperties = map[string]any{"index": i}
		child = s.executeSingleContainer(ctx, sid, acct, reg, child, jd, env, overrides, i)
		if child.Status == "SUCCEEDED" {
			succeeded++
		} else {
			failed++
		}
		if child.LogOutput != "" {
			combinedLogs.WriteString(fmt.Sprintf("=== [%d] ===\n%s\n", i, child.LogOutput))
		}
	}
	parent.StoppedAt = time.Now().UTC().UnixMilli()
	parent.ArrayProperties = map[string]any{
		"size": size,
		"statusSummary": map[string]int{
			"SUBMITTED": 0,
			"PENDING":   0,
			"RUNNABLE":  0,
			"STARTING":  0,
			"RUNNING":   0,
			"SUCCEEDED": succeeded,
			"FAILED":    failed,
		},
	}
	parent.LogOutput = combinedLogs.String()
	if failed > 0 {
		parent.Status = "FAILED"
		parent.StatusReason = fmt.Sprintf("%d of %d array children failed", failed, size)
	} else {
		parent.Status = "SUCCEEDED"
	}
	_ = s.store.Put(ctx, sid, acct, reg, kindBatchJob, parent.JobId, parent)
}

func (s *BatchService) runJobContainer(ctx context.Context, sid, acct, reg string, job BatchJob, jd BatchJobDef, env BatchComputeEnv, overrides map[string]any, arrayIdx int) {
	defer s.cleanupJob(sid, job.JobId)
	// Wait for dependsOn jobs to finish
	for _, dep := range job.DependsOn {
		depID, _ := dep["jobId"].(string)
		if depID == "" {
			continue
		}
		for {
			if ctx.Err() != nil {
				return
			}
			var dj BatchJob
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindBatchJob, depID, &dj); ok {
				if dj.Status == "FAILED" {
					job.Status = "FAILED"
					job.StatusReason = "Dependent job failed: " + depID
					job.StoppedAt = time.Now().UTC().UnixMilli()
					_ = s.store.Put(ctx, sid, acct, reg, kindBatchJob, job.JobId, job)
					return
				}
				if dj.Status == "SUCCEEDED" {
					break
				}
			} else {
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(150 * time.Millisecond):
			}
		}
	}
	s.executeSingleContainer(ctx, sid, acct, reg, job, jd, env, overrides, arrayIdx)
}

func (s *BatchService) executeSingleContainer(ctx context.Context, sid, acct, reg string, job BatchJob, jd BatchJobDef, env BatchComputeEnv, overrides map[string]any, arrayIdx int) BatchJob {
	job.Status = "RUNNABLE"
	_ = s.store.Put(ctx, sid, acct, reg, kindBatchJob, job.JobId, job)

	cp := jd.ContainerProperties
	if cp == nil {
		cp = map[string]any{}
	}
	image, _ := cp["image"].(string)
	if strings.TrimSpace(image) == "" {
		image = "alpine:3.19"
	}
	cmd := stringSliceFromAny(cp["command"])
	if ovCmd := stringSliceFromAny(overrides["command"]); len(ovCmd) > 0 {
		cmd = ovCmd
	}
	envList := []string{
		"AWS_BATCH_JOB_ID=" + job.JobId,
		"AWS_DEFAULT_REGION=" + reg,
		"AWS_REGION=" + reg,
		"AWS_ENDPOINT_URL=http://aws-arena-core:4566",
	}
	if arrayIdx >= 0 {
		envList = append(envList, fmt.Sprintf("AWS_BATCH_JOB_ARRAY_INDEX=%d", arrayIdx))
	}
	envList = append(envList, envSliceFromAny(cp["environment"])...)
	envList = append(envList, envSliceFromAny(overrides["environment"])...)

	s.mu.Lock()
	assumer := s.roleAssumer
	ecrAuth := s.ecrAuthFn
	ec2St := s.ec2Store
	sink := s.logSink
	s.mu.Unlock()

	if roleARN, _ := cp["jobRoleArn"].(string); roleARN != "" && assumer != nil {
		if creds, err := assumer(ctx, sid, acct, roleARN, "batch-"+job.JobId[:min(8, len(job.JobId))]); err == nil && creds != nil {
			envList = append(envList,
				"AWS_ACCESS_KEY_ID="+creds.AccessKeyID,
				"AWS_SECRET_ACCESS_KEY="+creds.SecretAccessKey,
				"AWS_SESSION_TOKEN="+creds.SessionToken,
			)
		}
	}

	memMiB := intFromAny(cp["memory"], 256)
	vcpus := floatFromAny(cp["vcpus"], 1.0)
	if memMiB < 64 {
		memMiB = 256
	}

	// Optional VPC subnet attachment from compute environment
	var netName, dnsIP string
	if env.ComputeResources != nil && ec2St != nil {
		if subnets := stringSliceFromAny(env.ComputeResources["subnets"]); len(subnets) > 0 {
			var sub ec2cp.Subnet
			if ok, _ := ec2St.Get(ctx, sid, "subnet", subnets[0], &sub); ok {
				netName = fmt.Sprintf("aws-arena-%s-%s", sid, sub.ID)
				dnsIP = sub.RouterIP
			}
		}
	}

	job.Status = "STARTING"
	_ = s.store.Put(ctx, sid, acct, reg, kindBatchJob, job.JobId, job)

	if !isFakeBatchDocker(s.docker) && !s.docker.ImageExists(ctx, image) {
		auth := ""
		if (strings.HasPrefix(image, "127.0.0.1:5000/") || strings.HasPrefix(image, "localhost:5000/")) && ecrAuth != nil {
			auth = ecrAuth(sid, acct, reg)
		}
		if err := s.docker.PullImage(ctx, image, auth); err != nil {
			job.Status = "FAILED"
			job.StatusReason = "Image pull failed: " + err.Error()
			job.StoppedAt = time.Now().UTC().UnixMilli()
			_ = s.store.Put(ctx, sid, acct, reg, kindBatchJob, job.JobId, job)
			return job
		}
	}

	spec := dockerctl.ContainerSpec{
		Name:        fmt.Sprintf("aws-arena-batch-%s-%s", sid, strings.ReplaceAll(job.JobId, ":", "-")),
		Image:       image,
		Cmd:         cmd,
		Env:         envList,
		Network:     netName,
		CPUs:        vcpus,
		MemoryBytes: int64(memMiB) << 20,
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges:true"},
		PidsLimit:   256,
		Labels: map[string]string{
			"aws-arena.session":  sid,
			"aws-arena.role":     "batch",
			"aws-arena.batch-id": job.JobId,
		},
	}
	if dnsIP != "" {
		spec.DNS = []string{dnsIP}
	}

	cid, err := s.docker.RunContainer(ctx, spec)
	if err != nil {
		job.Status = "FAILED"
		job.StatusReason = "Container start failed: " + err.Error()
		job.StoppedAt = time.Now().UTC().UnixMilli()
		_ = s.store.Put(ctx, sid, acct, reg, kindBatchJob, job.JobId, job)
		return job
	}

	s.mu.Lock()
	s.jobs[sid+"|"+job.JobId] = cid
	s.mu.Unlock()

	job.Status = "RUNNING"
	job.ContainerID = cid
	job.StartedAt = time.Now().UTC().UnixMilli()
	_ = s.store.Put(ctx, sid, acct, reg, kindBatchJob, job.JobId, job)

	exitCode, waitErr := s.docker.WaitContainer(ctx, cid)
	logs, _ := s.docker.ContainerLogs(context.WithoutCancel(ctx), cid, 500)
	_ = s.docker.StopRemoveContainer(context.WithoutCancel(ctx), cid)

	logStream := fmt.Sprintf("%s/default/%s", jd.JobDefinitionName, job.JobId)
	if sink != nil && strings.TrimSpace(logs) != "" {
		sink(context.WithoutCancel(ctx), sid, acct, reg, "/aws/batch/job", logStream, logs)
	}

	// If job was terminated while running, keep TERMINATED/FAILED state.
	if ctx.Err() != nil {
		return job
	}

	job.StoppedAt = time.Now().UTC().UnixMilli()
	job.LogOutput = logs
	job.ContainerID = ""
	if job.Container == nil {
		job.Container = map[string]any{}
	}
	job.Container["image"] = image
	job.Container["command"] = cmd
	job.Container["exitCode"] = exitCode
	job.Container["logStreamName"] = logStream

	if waitErr != nil {
		job.Status = "FAILED"
		job.StatusReason = "Wait error: " + waitErr.Error()
		job.Container["reason"] = job.StatusReason
	} else if exitCode != 0 {
		job.Status = "FAILED"
		job.StatusReason = fmt.Sprintf("Essential container in task exited with code %d", exitCode)
		job.Container["reason"] = job.StatusReason
	} else {
		job.Status = "SUCCEEDED"
	}
	_ = s.store.Put(context.WithoutCancel(ctx), sid, acct, reg, kindBatchJob, job.JobId, job)
	return job
}

func (s *BatchService) cleanupJob(sid, jobID string) {
	s.mu.Lock()
	key := sid + "|" + jobID
	delete(s.cancels, key)
	delete(s.jobs, key)
	s.mu.Unlock()
}

func isFakeBatchDocker(d dockerctl.Client) bool {
	_, ok := d.(*dockerctl.FakeClient)
	return ok
}

func stringSliceFromAny(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		if ss, ok2 := v.([]string); ok2 {
			return ss
		}
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, e := range arr {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func envSliceFromAny(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, e := range arr {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		k, _ := m["name"].(string)
		val, _ := m["value"].(string)
		if k != "" {
			out = append(out, k+"="+val)
		}
	}
	return out
}

func intFromAny(v any, def int) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	}
	return def
}

func floatFromAny(v any, def float64) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	}
	return def
}
