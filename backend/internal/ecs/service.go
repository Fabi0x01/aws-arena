package ecs

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecr"
	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type CloudMapRegistrar interface {
	RegisterInstanceInternal(ctx context.Context, sid, acct, reg, serviceRef, instanceID string, attrs map[string]string) error
	DeregisterInstanceInternal(ctx context.Context, sid, acct, reg, serviceRef, instanceID string) error
}

type LogSinkFunc func(ctx context.Context, sid, acct, reg, logGroup, logStream, message string)
type SCPLookupFunc func(ctx context.Context, sessionID, accountID string) (mgmtAcct string, levels [][]iam.PolicyDoc, err error)

type taskCredEntry struct {
	SessionID  string
	TaskARN    string
	TaskIP     string
	RoleARN    string
	Creds      *sts.CallerIdentity
	Expiration string
	ExpiresAt  time.Time
}

type taskMetaEntry struct {
	SessionID        string
	TaskARN          string
	TaskIP           string
	Cluster          string
	Family           string
	Revision         int
	AvailabilityZone string
	LaunchType       string
	DockerID         string
	ContainerName    string
	Image            string
	Labels           map[string]string
	Containers       []TaskContainer
}

type Service struct {
	store         *Store
	docker        dockerctl.Client
	ec2Store      *ec2cp.Store
	rec           *reconciler.Reconciler
	stsSvc        *sts.Service
	iamStore      *iam.Store
	eval          *iam.Evaluator
	ecr           *ecr.Service
	elbv2         *elbv2.Service
	activeSession func() string

	mu            sync.RWMutex
	gw            *gateway.Gateway
	tunnelTokenFn func(sessionID string) string
	stopped       map[string]bool
	airGapped     bool
	logSink       LogSinkFunc
	scpLookup     SCPLookupFunc
	cloudMap      CloudMapRegistrar
	onStateChange func(sessionID, accountID, region, op string)
	reconciler    map[string]context.CancelFunc
	nudgeCh       map[string]chan struct{}
	shippers      map[string]context.CancelFunc
	recLocks      map[string]*sync.Mutex

	tdMu          sync.Mutex
	ipMu          sync.Mutex
	credsMu       sync.RWMutex
	taskCreds     map[string]taskCredEntry
	taskCredToken map[string]string
	taskMeta      map[string]taskMetaEntry
	taskMetaToken map[string]string

	restartMu    sync.Mutex
	restartTimes map[string][]time.Time
}

func NewService(store *Store, docker dockerctl.Client, ec2Store *ec2cp.Store, rec *reconciler.Reconciler, stsSvc *sts.Service, iamStore *iam.Store, eval *iam.Evaluator, ecrSvc *ecr.Service, elbv2Svc *elbv2.Service) *Service {
	return &Service{
		store:         store,
		docker:        docker,
		ec2Store:      ec2Store,
		rec:           rec,
		stsSvc:        stsSvc,
		iamStore:      iamStore,
		eval:          eval,
		ecr:           ecrSvc,
		elbv2:         elbv2Svc,
		stopped:       make(map[string]bool),
		reconciler:    make(map[string]context.CancelFunc),
		nudgeCh:       make(map[string]chan struct{}),
		shippers:      make(map[string]context.CancelFunc),
		recLocks:      make(map[string]*sync.Mutex),
		taskCreds:     make(map[string]taskCredEntry),
		taskCredToken: make(map[string]string),
		taskMeta:      make(map[string]taskMetaEntry),
		taskMetaToken: make(map[string]string),
		restartTimes:  make(map[string][]time.Time),
	}
}

func (s *Service) SetCloudMap(cm CloudMapRegistrar) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cloudMap = cm
}

func (s *Service) SetGateway(gw *gateway.Gateway) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gw = gw
}

func (s *Service) getGateway() *gateway.Gateway {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.gw
}

func (s *Service) SetTunnelTokenFunc(fn func(sessionID string) string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tunnelTokenFn = fn
}

func (s *Service) getTunnelTokenFunc() func(sessionID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.tunnelTokenFn
}

func (s *Service) SetActiveSessionFunc(fn func() string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activeSession = fn
}

// SetOnStateChange registers an optional callback invoked outside locks when ECS tasks/services change state.
func (s *Service) SetOnStateChange(fn func(sessionID, accountID, region, op string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onStateChange = fn
}

func (s *Service) notifyStateChange(sid, acct, reg, op string) {
	s.mu.RLock()
	fn := s.onStateChange
	s.mu.RUnlock()
	if fn != nil {
		fn(sid, acct, reg, op)
	}
}

func (s *Service) sessionRecLock(sid string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	lk, ok := s.recLocks[sid]
	if !ok {
		lk = &sync.Mutex{}
		s.recLocks[sid] = lk
	}
	return lk
}

func (s *Service) dropCredToken(taskARN, tok string) {
	s.credsMu.Lock()
	defer s.credsMu.Unlock()
	if tok == "" {
		tok = s.taskCredToken[taskARN]
	}
	if tok != "" {
		delete(s.taskCreds, tok)
	}
	delete(s.taskCredToken, taskARN)
	if mtok := s.taskMetaToken[taskARN]; mtok != "" {
		delete(s.taskMeta, mtok)
		delete(s.taskMetaToken, taskARN)
	}
}

func (s *Service) dropMetaToken(taskARN, tok string) {
	s.credsMu.Lock()
	defer s.credsMu.Unlock()
	if tok == "" {
		tok = s.taskMetaToken[taskARN]
	}
	if tok != "" {
		delete(s.taskMeta, tok)
	}
	delete(s.taskMetaToken, taskARN)
}

func (s *Service) Store() *Store { return s.store }

func (s *Service) SetAirGapped(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.airGapped = v
}

func (s *Service) isAirGapped() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.airGapped
}

func (s *Service) SetLogSink(fn LogSinkFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logSink = fn
}

func (s *Service) getLogSink() LogSinkFunc {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.logSink
}

func (s *Service) SetSCPLookup(fn SCPLookupFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scpLookup = fn
}

func (s *Service) getSCPLookup() SCPLookupFunc {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.scpLookup
}

func (s *Service) isStopped(sid string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.stopped[sid]
}

// RunTaskRequest describes a task launch request triggered by an internal bridge
// (such as EventBridge or EventBridge Scheduler).
type RunTaskRequest struct {
	Cluster              string               `json:"cluster"`
	TaskDefinition       string               `json:"taskDefinition"`
	Count                int                  `json:"count"`
	Group                string               `json:"group"`
	NetworkConfiguration NetworkConfiguration `json:"networkConfiguration"`
}

// RunTaskFromBridge resolves the cluster and task definition and launches up to Count tasks.
func (s *Service) RunTaskFromBridge(ctx context.Context, sid, acct, reg string, req RunTaskRequest) ([]Task, error) {
	if s.isStopped(sid) {
		return nil, fmt.Errorf("session stopped: %s", sid)
	}
	cl, ok, _ := s.resolveCluster(ctx, sid, acct, reg, req.Cluster)
	if !ok {
		return nil, fmt.Errorf("ClusterNotFoundException: cluster not found: %s", req.Cluster)
	}
	td, ok, _ := s.resolveTaskDef(ctx, sid, acct, reg, req.TaskDefinition)
	if !ok {
		return nil, fmt.Errorf("TaskDefinition not found: %s", req.TaskDefinition)
	}
	count := req.Count
	if count <= 0 {
		count = 1
	}
	if count > 10 {
		count = 10
	}
	tasks := make([]Task, 0, count)
	var firstErr error
	for i := 0; i < count; i++ {
		t, err := s.launchTask(ctx, sid, acct, reg, cl, td, req.NetworkConfiguration, "", nil, req.Group, false)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		tasks = append(tasks, t)
	}
	if len(tasks) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return tasks, nil
}

// StartSession launches the background ECS service reconciler loop for sid.
func (s *Service) StartSession(sid string) {
	lk := s.sessionRecLock(sid)
	lk.Lock()
	defer lk.Unlock()
	s.startSessionLocked(sid, true)
}

func (s *Service) startSessionLocked(sid string, clearStopped bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if clearStopped {
		delete(s.stopped, sid)
	} else if s.stopped[sid] {
		return
	}
	if _, exists := s.reconciler[sid]; exists {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan struct{}, 1)
	s.reconciler[sid] = cancel
	s.nudgeCh[sid] = ch
	go func() {
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.ReconcileServicesOnce(ctx, sid)
			case <-ch:
				s.ReconcileServicesOnce(ctx, sid)
			}
		}
	}()
}

func (s *Service) nudge(sid string) {
	s.mu.RLock()
	ch := s.nudgeCh[sid]
	s.mu.RUnlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *Service) clearSessionTokens(sid string) {
	s.credsMu.Lock()
	for k, v := range s.taskCreds {
		if v.SessionID == sid {
			delete(s.taskCredToken, v.TaskARN)
			delete(s.taskCreds, k)
		}
	}
	for k, v := range s.taskMeta {
		if v.SessionID == sid {
			delete(s.taskMetaToken, v.TaskARN)
			delete(s.taskMeta, k)
		}
	}
	s.credsMu.Unlock()
}

// PauseSession cancels reconciler/log shippers and pauses running ECS task containers for sid
// without removing containers or persisted cred/meta tokens.
func (s *Service) PauseSession(ctx context.Context, sid string) error {
	s.mu.Lock()
	s.stopped[sid] = true
	cancel := s.reconciler[sid]
	delete(s.reconciler, sid)
	delete(s.nudgeCh, sid)
	var shipCancels []context.CancelFunc
	for k, c := range s.shippers {
		if strings.HasPrefix(k, sid+"|") {
			shipCancels = append(shipCancels, c)
			delete(s.shippers, k)
		}
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	for _, c := range shipCancels {
		c()
	}
	s.clearSessionTokens(sid)
	lk := s.sessionRecLock(sid)
	lk.Lock()
	defer lk.Unlock()
	s.clearSessionTokens(sid)

	tasks, _ := s.store.ListTasks(ctx, sid, "")
	var firstErr error
	for _, t := range tasks {
		if t.LastStatus == "STOPPED" {
			continue
		}
		for _, cid := range t.ContainerIDs {
			if err := s.docker.PauseContainer(ctx, cid); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// ResumeSession clears the stopped guard for sid, unpauses/rechecks task containers,
// rehydrates taskMeta and taskCreds for RUNNING tasks, restarts log shippers, and restarts
// the service reconciler loop.
func (s *Service) ResumeSession(ctx context.Context, sid string) error {
	lk := s.sessionRecLock(sid)
	lk.Lock()
	defer lk.Unlock()

	s.mu.Lock()
	delete(s.stopped, sid)
	s.mu.Unlock()

	tasks, _ := s.store.ListTasks(ctx, sid, "")
	var firstErr error
	for i := range tasks {
		if s.isStopped(sid) || ctx.Err() != nil {
			break
		}
		t := &tasks[i]
		if t.LastStatus == "STOPPED" {
			continue
		}
		alive := len(t.ContainerIDs) > 0
		for _, cid := range t.ContainerIDs {
			info, err := s.docker.InspectContainer(ctx, cid)
			if err != nil {
				alive = false
				break
			}
			if info.Paused {
				if uErr := s.docker.UnpauseContainer(ctx, cid); uErr != nil {
					if firstErr == nil {
						firstErr = uErr
					}
					alive = false
					break
				}
			} else if !info.Running {
				alive = false
				break
			}
		}
		if !alive {
			if len(t.ContainerIDs) > 0 || t.LastStatus != "RUNNING" {
				_ = s.stopTaskInternal(ctx, sid, t, "Container missing or exited while session was paused")
			}
			continue
		}

		if s.isStopped(sid) || ctx.Err() != nil {
			break
		}

		// Rehydrate TaskRoleArn credentials first so we skip taskMeta & log shipper if AssumeRole fails.
		var rehydratedCreds *sts.CallerIdentity
		if t.CredToken != "" && t.TaskRoleArn != "" && s.stsSvc != nil {
			taskID := t.TaskArn
			if idx := strings.LastIndex(taskID, "/"); idx >= 0 {
				taskID = taskID[idx+1:]
			}
			svcCaller := &sts.CallerIdentity{
				SessionID:    sid,
				AccountID:    t.AccountID,
				PrincipalARN: "ecs-tasks.amazonaws.com",
			}
			creds, err := s.stsSvc.AssumeRoleInternal(ctx, svcCaller, t.TaskRoleArn, taskID, "", "", 3600)
			if err != nil {
				log.Printf("ecs ResumeSession %s: failed re-assuming taskRoleArn %s for task %s: %v", sid, t.TaskRoleArn, taskID, err)
				if firstErr == nil {
					firstErr = fmt.Errorf("re-assume taskRoleArn %s for task %s: %w", t.TaskRoleArn, taskID, err)
				}
				s.dropMetaToken(t.TaskArn, t.MetaToken)
				continue
			}
			rehydratedCreds = creds
		}

		if s.isStopped(sid) || ctx.Err() != nil {
			break
		}

		// Rehydrate metadata v4 entry.
		if t.MetaToken != "" {
			var td TaskDefinition
			hasTD, _ := s.store.Get(ctx, sid, "taskdef", t.TaskDefinitionArn, &td)
			me := taskMetaEntry{
				SessionID:        sid,
				TaskARN:          t.TaskArn,
				TaskIP:           t.PrivateIP,
				Cluster:          t.ClusterArn,
				AvailabilityZone: t.AvailabilityZone,
				LaunchType:       t.LaunchType,
				Containers:       append([]TaskContainer(nil), t.Containers...),
			}
			if len(t.ContainerIDs) > 0 {
				me.DockerID = t.ContainerIDs[0]
			}
			if len(t.Containers) > 0 {
				me.ContainerName = t.Containers[0].Name
				me.Image = t.Containers[0].Image
			}
			if hasTD {
				me.Family = td.Family
				me.Revision = td.Revision
				me.Labels = map[string]string{
					"com.amazonaws.ecs.cluster":                 t.ClusterArn,
					"com.amazonaws.ecs.task-arn":                t.TaskArn,
					"com.amazonaws.ecs.task-definition-family":  td.Family,
					"com.amazonaws.ecs.task-definition-version": fmt.Sprintf("%d", td.Revision),
				}
			}
			s.credsMu.Lock()
			s.taskMeta[t.MetaToken] = me
			s.taskMetaToken[t.TaskArn] = t.MetaToken
			s.credsMu.Unlock()
		}

		if rehydratedCreds != nil {
			exp := rehydratedCreds.ExpiresAt
			if exp.IsZero() {
				exp = time.Now().UTC().Add(time.Hour)
			}
			s.credsMu.Lock()
			s.taskCreds[t.CredToken] = taskCredEntry{
				SessionID:  sid,
				TaskARN:    t.TaskArn,
				TaskIP:     t.PrivateIP,
				RoleARN:    t.TaskRoleArn,
				Creds:      rehydratedCreds,
				Expiration: exp.Format(time.RFC3339),
				ExpiresAt:  exp,
			}
			s.taskCredToken[t.TaskArn] = t.CredToken
			s.credsMu.Unlock()
		}

		if s.isStopped(sid) || ctx.Err() != nil {
			break
		}
		if t.LogGroup != "" && len(t.ContainerIDs) > 0 && s.getLogSink() != nil {
			s.startLogShipper(sid, *t)
		}
	}

	if s.isStopped(sid) || ctx.Err() != nil {
		return firstErr
	}
	s.startSessionLocked(sid, false)
	return firstErr
}

// StopSession cancels reconciler/log shippers and removes every tracked ECS container for sid.
func (s *Service) StopSession(ctx context.Context, sid string) error {
	s.mu.Lock()
	s.stopped[sid] = true
	cancel := s.reconciler[sid]
	delete(s.reconciler, sid)
	delete(s.nudgeCh, sid)
	var shipCancels []context.CancelFunc
	for k, c := range s.shippers {
		if strings.HasPrefix(k, sid+"|") {
			shipCancels = append(shipCancels, c)
			delete(s.shippers, k)
		}
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	for _, c := range shipCancels {
		c()
	}
	s.clearSessionTokens(sid)
	lk := s.sessionRecLock(sid)
	lk.Lock()
	defer lk.Unlock()
	// Clear again after acquiring recLock so a concurrent UpdateService cannot leak a dead entry.
	s.clearSessionTokens(sid)

	tasks, _ := s.store.ListTasks(ctx, sid, "")
	var firstErr error
	for _, t := range tasks {
		for _, cid := range t.ContainerIDs {
			if err := s.docker.StopRemoveContainer(ctx, cid); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (s *Service) startLogShipper(sid string, task Task) {
	if len(task.ContainerIDs) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	key := sid + "|" + task.TaskArn
	s.mu.Lock()
	if s.stopped[sid] {
		s.mu.Unlock()
		cancel()
		return
	}
	s.shippers[key] = cancel
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.shippers, key)
			s.mu.Unlock()
		}()
		lastSeen := make([]string, len(task.ContainerIDs))
		flush := func() {
			sink := s.getLogSink()
			if sink == nil {
				return
			}
			for i, cid := range task.ContainerIDs {
				raw, err := s.docker.ContainerLogs(ctx, cid, 200)
				if err != nil || raw == "" {
					continue
				}
				chunk := raw
				if lastSeen[i] != "" {
					if idx := strings.LastIndex(raw, lastSeen[i]); idx >= 0 {
						chunk = raw[idx+len(lastSeen[i]):]
					}
				}
				chunk = strings.TrimSpace(chunk)
				if chunk != "" {
					lines := strings.Split(chunk, "\n")
					lastSeen[i] = lines[len(lines)-1]
					stream := task.LogStream
					if i > 0 && i < len(task.Containers) {
						stream = fmt.Sprintf("%s-%s", task.LogStream, task.Containers[i].Name)
					}
					sink(ctx, sid, task.AccountID, task.Region, task.LogGroup, stream, chunk)
				}
			}
		}
		flush()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				flush()
			}
		}
	}()
}

func (s *Service) stopLogShipper(taskARN string) {
	s.mu.Lock()
	for k, c := range s.shippers {
		if strings.HasSuffix(k, "|"+taskARN) {
			c()
			delete(s.shippers, k)
		}
	}
	s.mu.Unlock()
}

// ReconcileServicesOnce reconciles running task counts against DesiredCount for all active services in sid.
func (s *Service) ReconcileServicesOnce(ctx context.Context, sid string) {
	if s.isStopped(sid) || ctx.Err() != nil {
		return
	}
	lk := s.sessionRecLock(sid)
	lk.Lock()
	defer lk.Unlock()
	s.reconcileServicesLocked(ctx, sid)
}

func (s *Service) reconcileServicesLocked(ctx context.Context, sid string) {
	if s.isStopped(sid) || ctx.Err() != nil {
		return
	}
	svcs, _ := ListTyped[ServiceDef](ctx, s.store, sid, "", "service")
	tasks, _ := s.store.ListTasks(ctx, sid, "")
	for _, sv := range svcs {
		if sv.Status != "ACTIVE" {
			continue
		}
		var running []Task
		for i := range tasks {
			t := &tasks[i]
			if t.ClusterArn != sv.ClusterArn || t.ServiceName != sv.ServiceName || t.LastStatus != "RUNNING" {
				continue
			}
			if len(t.ContainerIDs) > 0 {
				exited := false
				exitReason := ""
				var td TaskDefinition
				hasTD := false
				if t.TaskDefinitionArn != "" {
					if resolved, ok, _ := s.resolveTaskDef(ctx, sid, t.AccountID, t.Region, t.TaskDefinitionArn); ok {
						td = resolved
						hasTD = true
					}
				}
				for ci, cid := range t.ContainerIDs {
					essential := true
					if hasTD && ci < len(t.Containers) {
						cName := t.Containers[ci].Name
						for _, cd := range td.ContainerDefinitions {
							if cd.Name == cName {
								essential = isEssentialContainer(cd)
								break
							}
						}
					}
					if !essential {
						continue
					}
					alive, code, err := s.docker.ContainerRunning(ctx, cid)
					if err == nil && !alive {
						exited = true
						exitReason = fmt.Sprintf("Essential container exited (code %d)", code)
						break
					}
				}
				if exited {
					_ = s.stopTaskInternal(ctx, sid, t, exitReason)
					continue
				}
			}
			running = append(running, *t)
		}
		if len(running) > sv.DesiredCount {
			for i := sv.DesiredCount; i < len(running); i++ {
				_ = s.stopTaskInternal(ctx, sid, &running[i], "Scaling activity initiated by deployment")
			}
			var fresh ServiceDef
			if ok, _ := s.store.Get(ctx, sid, "service", sv.ServiceArn, &fresh); ok && fresh.Status == "ACTIVE" {
				appendServiceEvent(&fresh, fmt.Sprintf("(service %s) stopped %d running task(s) to match desiredCount %d.", fresh.ServiceName, len(running)-fresh.DesiredCount, fresh.DesiredCount))
				_ = s.store.Put(ctx, sid, fresh.AccountID, fresh.Region, "service", fresh.ServiceArn, fresh)
			}
		} else if len(running) < sv.DesiredCount {
			cl, ok, _ := s.resolveCluster(ctx, sid, sv.AccountID, sv.Region, sv.ClusterArn)
			if !ok {
				continue
			}
			td, ok, _ := s.resolveTaskDef(ctx, sid, sv.AccountID, sv.Region, sv.TaskDefinition)
			if !ok {
				continue
			}
			need := sv.DesiredCount - len(running)
			started := 0
			var failMsg string
			for i := 0; i < need; i++ {
				if !s.allowRestart(sid + "|" + sv.ServiceArn) {
					break
				}
				if _, err := s.launchTask(ctx, sid, sv.AccountID, sv.Region, cl, td, sv.NetworkConfiguration, sv.ServiceName, sv.LoadBalancers, "service:"+sv.ServiceName, sv.EnableExecuteCommand); err != nil {
					failMsg = fmt.Sprintf("(service %s) failed to start task: %v", sv.ServiceName, err)
					break
				}
				started++
			}
			if started > 0 || failMsg != "" {
				var fresh ServiceDef
				if ok, _ := s.store.Get(ctx, sid, "service", sv.ServiceArn, &fresh); ok && fresh.Status == "ACTIVE" {
					if failMsg != "" {
						// Deduplicate repeated identical failure messages within the latest event to avoid churning out history.
						if len(fresh.Events) == 0 || fresh.Events[0].Message != failMsg {
							appendServiceEvent(&fresh, failMsg)
							_ = s.store.Put(ctx, sid, fresh.AccountID, fresh.Region, "service", fresh.ServiceArn, fresh)
							s.notifyStateChange(sid, fresh.AccountID, fresh.Region, "UpdateService")
						}
					} else if started > 0 {
						appendServiceEvent(&fresh, fmt.Sprintf("(service %s) has started %d task(s).", fresh.ServiceName, started))
						_ = s.store.Put(ctx, sid, fresh.AccountID, fresh.Region, "service", fresh.ServiceArn, fresh)
					}
				}
			}
		}
	}
	// Also transition exited standalone RunTask tasks (no ServiceName) to STOPPED.
	for i := range tasks {
		t := &tasks[i]
		if t.ServiceName != "" || t.LastStatus != "RUNNING" || len(t.ContainerIDs) == 0 {
			continue
		}
		var td TaskDefinition
		hasTD := false
		if t.TaskDefinitionArn != "" {
			if resolved, ok, _ := s.resolveTaskDef(ctx, sid, t.AccountID, t.Region, t.TaskDefinitionArn); ok {
				td = resolved
				hasTD = true
			}
		}
		for ci, cid := range t.ContainerIDs {
			essential := true
			if hasTD && ci < len(t.Containers) {
				cName := t.Containers[ci].Name
				for _, cd := range td.ContainerDefinitions {
					if cd.Name == cName {
						essential = isEssentialContainer(cd)
						break
					}
				}
			}
			if !essential {
				continue
			}
			if alive, code, err := s.docker.ContainerRunning(ctx, cid); err == nil && !alive {
				_ = s.stopTaskInternal(ctx, sid, t, fmt.Sprintf("Essential container exited (code %d)", code))
				break
			}
		}
	}
}

func (s *Service) allowRestart(key string) bool {
	now := time.Now().UTC()
	cutoff := now.Add(-1 * time.Minute)
	s.restartMu.Lock()
	defer s.restartMu.Unlock()
	var kept []time.Time
	for _, ts := range s.restartTimes[key] {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= 4 {
		s.restartTimes[key] = kept
		return false
	}
	s.restartTimes[key] = append(kept, now)
	return true
}

// ResolveIPTarget implements elbv2.IPTargetResolver so ALB/NLB health checks track ECS tasks.
func (s *Service) ResolveIPTarget(ctx context.Context, sid, acctID, vpcID, ip string) (bool, []string, bool) {
	tasks, _ := s.store.ListTasks(ctx, sid, acctID)
	var fallback *Task
	for i := range tasks {
		t := &tasks[i]
		if t.VpcID == vpcID && t.PrivateIP == ip {
			if t.LastStatus == "RUNNING" {
				return true, t.SecurityGroupIDs, true
			}
			if fallback == nil {
				fallback = t
			}
		}
	}
	if fallback != nil {
		return false, fallback.SecurityGroupIDs, true
	}
	return false, nil, false
}

// ActiveSGMembers supplies running ECS task IPs for SG-to-SG nftables sets.
func (s *Service) ActiveSGMembers(ctx context.Context, sid, acctID string) map[string][]string {
	tasks, _ := s.store.ListTasks(ctx, sid, acctID)
	out := map[string][]string{}
	for _, t := range tasks {
		if t.LastStatus != "RUNNING" || t.PrivateIP == "" {
			continue
		}
		for _, sgID := range t.SecurityGroupIDs {
			out[sgID] = append(out[sgID], t.PrivateIP)
		}
	}
	return out
}

// ReconcileTaskSecurityGroups re-applies stateful nftables SG rules on all running VPC-attached ECS tasks.
func (s *Service) ReconcileTaskSecurityGroups(ctx context.Context, sid string) {
	if s.isStopped(sid) || s.rec == nil || s.ec2Store == nil {
		return
	}
	tasks, _ := s.store.ListTasks(ctx, sid, "")
	for _, t := range tasks {
		if t.LastStatus != "RUNNING" || t.VpcID == "" || len(t.SecurityGroupIDs) == 0 || len(t.ContainerIDs) == 0 {
			continue
		}
		var sub ec2cp.Subnet
		if ok, _ := s.ec2Store.Get(ctx, sid, "subnet", t.SubnetID, &sub); !ok {
			continue
		}
		sgs, _ := ec2cp.ListTypedByAccount[ec2cp.SecurityGroup](ctx, s.ec2Store, sid, t.AccountID, "sg")
		allowRouterPorts := computeAllowRouterPorts(sgs, t.SecurityGroupIDs)
		_ = s.rec.ApplyECSTaskSecurityGroups(ctx, sid, t.AccountID, t.ContainerIDs[0], sub.RouterIP, t.SecurityGroupIDs, allowRouterPorts)
	}
}

// GetTaskLogs fetches recent stdout/stderr logs for a task container (used by Console BFF).
func (s *Service) GetTaskLogs(ctx context.Context, sid, acctID, taskIDOrARN string, tail int) (string, error) {
	tasks, err := s.store.ListTasks(ctx, sid, acctID)
	if err != nil {
		return "", err
	}
	for _, t := range tasks {
		if t.TaskArn == taskIDOrARN || strings.HasSuffix(t.TaskArn, "/"+taskIDOrARN) {
			if len(t.ContainerIDs) == 0 {
				return t.StoppedReason, nil
			}
			return s.docker.ContainerLogs(ctx, t.ContainerIDs[0], tail)
		}
	}
	return "", fmt.Errorf("task not found: %s", taskIDOrARN)
}

func (s *Service) verifyMetadataCaller(r *http.Request, sessionID, expectedTaskIP string) (int, string) {
	s.mu.RLock()
	activeFn := s.activeSession
	tokFn := s.tunnelTokenFn
	stopped := s.stopped[sessionID]
	s.mu.RUnlock()
	if stopped {
		return http.StatusNotFound, `{"message":"session stopped"}`
	}
	if activeFn != nil {
		if active := activeFn(); active == "" || active != sessionID {
			return http.StatusNotFound, `{"message":"session inactive"}`
		}
	}
	if realRaw := strings.TrimSpace(r.Header.Get("X-Arena-Real-Source-IP")); realRaw != "" {
		if tokFn == nil {
			return http.StatusForbidden, `{"message":"tunnel authentication unavailable"}`
		}
		expected := tokFn(sessionID)
		got := r.Header.Get("X-Arena-Tunnel-Token")
		if expected == "" || got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
			return http.StatusForbidden, `{"message":"invalid tunnel token"}`
		}
		addr, err := netip.ParseAddr(realRaw)
		if err != nil {
			return http.StatusForbidden, `{"message":"invalid source IP header"}`
		}
		realIP := addr.Unmap().String()
		if expectedTaskIP != "" && realIP != expectedTaskIP {
			return http.StatusForbidden, `{"message":"source IP does not match task"}`
		}
		return 0, ""
	}
	if expectedTaskIP != "" {
		remoteHost, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
		if err != nil {
			remoteHost = strings.TrimSpace(r.RemoteAddr)
		}
		addr, err := netip.ParseAddr(remoteHost)
		if err != nil {
			return http.StatusForbidden, `{"message":"invalid remote address"}`
		}
		if addr.Unmap().String() != expectedTaskIP {
			return http.StatusForbidden, `{"message":"source IP does not match task"}`
		}
	}
	return 0, ""
}

// HandleContainerCredentials serves AWS_CONTAINER_CREDENTIALS_RELATIVE_URI JSON on :4568.
func (s *Service) HandleContainerCredentials(w http.ResponseWriter, r *http.Request) {
	var tok string
	switch {
	case strings.HasPrefix(r.URL.Path, "/v2/credentials/"):
		tok = strings.TrimPrefix(r.URL.Path, "/v2/credentials/")
	case strings.HasPrefix(r.URL.Path, "/internal/ecs/credentials/"):
		tok = strings.TrimPrefix(r.URL.Path, "/internal/ecs/credentials/")
	default:
		http.Error(w, `{"message":"credentials not found"}`, http.StatusNotFound)
		return
	}
	tok = strings.TrimSpace(tok)
	if tok == "" || strings.Contains(tok, "/") {
		http.Error(w, `{"message":"credentials not found"}`, http.StatusNotFound)
		return
	}
	s.credsMu.RLock()
	entry, ok := s.taskCreds[tok]
	s.credsMu.RUnlock()
	if !ok || entry.Creds == nil || (!entry.ExpiresAt.IsZero() && time.Now().UTC().After(entry.ExpiresAt)) {
		http.Error(w, `{"message":"credentials not found or expired"}`, http.StatusNotFound)
		return
	}
	if code, msg := s.verifyMetadataCaller(r, entry.SessionID, entry.TaskIP); code != 0 {
		http.Error(w, msg, code)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"AccessKeyId":     entry.Creds.AccessKeyID,
		"SecretAccessKey": entry.Creds.SecretAccessKey,
		"Token":           entry.Creds.SessionToken,
		"Expiration":      entry.Expiration,
		"RoleArn":         entry.RoleARN,
	})
}

// HandleTaskMetadataV4 serves ECS_CONTAINER_METADATA_URI_V4 (/v4/<token> and /v4/<token>/task) on :4568.
func (s *Service) HandleTaskMetadataV4(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/v4/")
	tok, rest, _ := strings.Cut(trimmed, "/")
	tok = strings.TrimSpace(tok)
	if tok == "" {
		http.Error(w, `{"message":"metadata not found"}`, http.StatusNotFound)
		return
	}
	s.credsMu.RLock()
	entry, ok := s.taskMeta[tok]
	s.credsMu.RUnlock()
	if !ok {
		http.Error(w, `{"message":"metadata not found"}`, http.StatusNotFound)
		return
	}
	if code, msg := s.verifyMetadataCaller(r, entry.SessionID, entry.TaskIP); code != 0 {
		http.Error(w, msg, code)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch strings.TrimRight(rest, "/") {
	case "":
		var nets []map[string]any
		if entry.TaskIP != "" {
			nets = []map[string]any{{
				"NetworkMode":   "awsvpc",
				"IPv4Addresses": []string{entry.TaskIP},
			}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"DockerId":    entry.DockerID,
			"Name":        entry.ContainerName,
			"Image":       entry.Image,
			"Networks":    nets,
			"Labels":      entry.Labels,
			"KnownStatus": "RUNNING",
		})
	case "task":
		ctrs := make([]map[string]any, 0, len(entry.Containers))
		for _, c := range entry.Containers {
			var nets []map[string]any
			if len(c.NetworkInterfaces) > 0 && c.NetworkInterfaces[0].PrivateIpv4Address != "" {
				nets = []map[string]any{{
					"NetworkMode":   "awsvpc",
					"IPv4Addresses": []string{c.NetworkInterfaces[0].PrivateIpv4Address},
				}}
			}
			ctrs = append(ctrs, map[string]any{
				"DockerId":    entry.DockerID,
				"Name":        c.Name,
				"Image":       c.Image,
				"KnownStatus": c.LastStatus,
				"Networks":    nets,
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Cluster":          entry.Cluster,
			"TaskARN":          entry.TaskARN,
			"Family":           entry.Family,
			"Revision":         fmt.Sprintf("%d", entry.Revision),
			"DesiredStatus":    "RUNNING",
			"KnownStatus":      "RUNNING",
			"Containers":       ctrs,
			"AvailabilityZone": entry.AvailabilityZone,
			"LaunchType":       entry.LaunchType,
		})
	default:
		http.Error(w, `{"message":"metadata path not found"}`, http.StatusNotFound)
	}
}

func sameRegion(itemReg, reqReg string) bool {
	return reqReg == "" || itemReg == "" || itemReg == reqReg
}

func (s *Service) resolveCluster(ctx context.Context, sid, acct, reg, nameOrARN string) (Cluster, bool, error) {
	if nameOrARN == "" {
		nameOrARN = "default"
	}
	arn := nameOrARN
	if !strings.HasPrefix(arn, "arn:") {
		arn = fmt.Sprintf("arn:aws:ecs:%s:%s:cluster/%s", reg, acct, nameOrARN)
	}
	var cl Cluster
	ok, err := s.store.Get(ctx, sid, "cluster", arn, &cl)
	if err != nil || !ok || cl.AccountID != acct || !sameRegion(cl.Region, reg) {
		return Cluster{}, false, err
	}
	return cl, true, nil
}

func (s *Service) resolveTaskDef(ctx context.Context, sid, acct, reg, ref string) (TaskDefinition, bool, error) {
	if strings.HasPrefix(ref, "arn:") {
		var td TaskDefinition
		ok, err := s.store.Get(ctx, sid, "taskdef", ref, &td)
		if err != nil || !ok || td.AccountID != acct || !sameRegion(td.Region, reg) {
			return TaskDefinition{}, false, err
		}
		return td, true, nil
	}
	if strings.Contains(ref, ":") {
		arn := fmt.Sprintf("arn:aws:ecs:%s:%s:task-definition/%s", reg, acct, ref)
		var td TaskDefinition
		ok, err := s.store.Get(ctx, sid, "taskdef", arn, &td)
		if err != nil || !ok || td.AccountID != acct || !sameRegion(td.Region, reg) {
			return TaskDefinition{}, false, err
		}
		return td, true, nil
	}
	// Latest active revision for family in region.
	all, err := ListTyped[TaskDefinition](ctx, s.store, sid, acct, "taskdef")
	if err != nil {
		return TaskDefinition{}, false, err
	}
	var best TaskDefinition
	found := false
	for _, td := range all {
		if td.Family == ref && td.Status == "ACTIVE" && sameRegion(td.Region, reg) && (!found || td.Revision > best.Revision) {
			best = td
			found = true
		}
	}
	return best, found, nil
}

func (s *Service) enrichClusterCounts(ctx context.Context, sid, acct string, cl *Cluster) {
	svcs, _ := ListTyped[ServiceDef](ctx, s.store, sid, acct, "service")
	tasks, _ := s.store.ListTasks(ctx, sid, acct)
	activeSvcs, running, pending := 0, 0, 0
	for _, sv := range svcs {
		if sv.ClusterArn == cl.ClusterArn && sv.Status == "ACTIVE" {
			activeSvcs++
		}
	}
	for _, t := range tasks {
		if t.ClusterArn != cl.ClusterArn {
			continue
		}
		switch t.LastStatus {
		case "RUNNING":
			running++
		case "PENDING", "PROVISIONING":
			pending++
		}
	}
	cl.ActiveServicesCount = activeSvcs
	cl.RunningTasksCount = running
	cl.PendingTasksCount = pending
}

func (s *Service) enrichServiceCounts(ctx context.Context, sid, acct string, sv *ServiceDef) {
	tasks, _ := s.store.ListTasks(ctx, sid, acct)
	running, pending := 0, 0
	for _, t := range tasks {
		if t.ClusterArn == sv.ClusterArn && t.ServiceName == sv.ServiceName {
			if t.LastStatus == "RUNNING" {
				running++
			} else if t.LastStatus == "PENDING" || t.LastStatus == "PROVISIONING" {
				pending++
			}
		}
	}
	sv.RunningCount = running
	sv.PendingCount = pending
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region

	switch p.Operation {
	case "CreateCluster":
		var req struct {
			ClusterName string `json:"clusterName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		name := strings.TrimSpace(req.ClusterName)
		if name == "" {
			name = "default"
		}
		arn := fmt.Sprintf("arn:aws:ecs:%s:%s:cluster/%s", reg, acct, name)
		cl := Cluster{
			ClusterArn:  arn,
			ClusterName: name,
			Status:      "ACTIVE",
			AccountID:   acct,
			Region:      reg,
		}
		if err := s.store.Put(ctx, sid, acct, reg, "cluster", arn, cl); err != nil {
			writeECSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		writeECSJSON(w, http.StatusOK, map[string]any{"cluster": cl})
		return true

	case "DescribeClusters":
		var req struct {
			Clusters []string `json:"clusters"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if len(req.Clusters) == 0 {
			all, _ := ListTyped[Cluster](ctx, s.store, sid, acct, "cluster")
			clusters := make([]Cluster, 0, len(all))
			for i := range all {
				if !sameRegion(all[i].Region, reg) {
					continue
				}
				s.enrichClusterCounts(ctx, sid, acct, &all[i])
				clusters = append(clusters, all[i])
			}
			writeECSJSON(w, http.StatusOK, map[string]any{"clusters": clusters, "failures": []any{}})
			return true
		}
		clusters := make([]Cluster, 0)
		failures := make([]map[string]string, 0)
		for _, ref := range req.Clusters {
			cl, ok, _ := s.resolveCluster(ctx, sid, acct, reg, ref)
			if !ok {
				failures = append(failures, map[string]string{"arn": ref, "reason": "MISSING"})
				continue
			}
			s.enrichClusterCounts(ctx, sid, acct, &cl)
			clusters = append(clusters, cl)
		}
		writeECSJSON(w, http.StatusOK, map[string]any{"clusters": clusters, "failures": failures})
		return true

	case "ListClusters":
		all, _ := ListTyped[Cluster](ctx, s.store, sid, acct, "cluster")
		arns := make([]string, 0, len(all))
		for _, cl := range all {
			if !sameRegion(cl.Region, reg) {
				continue
			}
			arns = append(arns, cl.ClusterArn)
		}
		writeECSJSON(w, http.StatusOK, map[string]any{"clusterArns": arns})
		return true

	case "DeleteCluster":
		var req struct {
			Cluster string `json:"cluster"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		cl, ok, _ := s.resolveCluster(ctx, sid, acct, reg, req.Cluster)
		if !ok {
			writeECSError(w, http.StatusBadRequest, "ClusterNotFoundException", "Cluster not found.")
			return true
		}
		s.enrichClusterCounts(ctx, sid, acct, &cl)
		if cl.ActiveServicesCount > 0 {
			writeECSError(w, http.StatusBadRequest, "ClusterContainsServicesException", "Cluster cannot be deleted while active services remain.")
			return true
		}
		if cl.RunningTasksCount > 0 {
			writeECSError(w, http.StatusBadRequest, "ClusterContainsTasksException", "Cluster cannot be deleted while running tasks remain.")
			return true
		}
		_ = s.store.Delete(ctx, sid, "cluster", cl.ClusterArn)
		cl.Status = "INACTIVE"
		writeECSJSON(w, http.StatusOK, map[string]any{"cluster": cl})
		return true

	case "RegisterTaskDefinition":
		var req TaskDefinition
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECSError(w, http.StatusBadRequest, "ClientException", err.Error())
			return true
		}
		if req.Family == "" || len(req.ContainerDefinitions) == 0 {
			writeECSError(w, http.StatusBadRequest, "ClientException", "family and containerDefinitions are required")
			return true
		}
		if req.ExecutionRoleArn != "" {
			if !roleBelongsToAccount(req.ExecutionRoleArn, acct) {
				writeECSError(w, http.StatusBadRequest, "ClientException", "executionRoleArn must belong to account "+acct)
				return true
			}
			if err := s.evalActions(ctx, sid, acct, acct, reg, caller.PrincipalARN, []string{"iam:PassRole"}, req.ExecutionRoleArn); err != nil {
				writeECSError(w, http.StatusForbidden, "AccessDeniedException", err.Error())
				return true
			}
		}
		if req.TaskRoleArn != "" {
			if !roleBelongsToAccount(req.TaskRoleArn, acct) {
				writeECSError(w, http.StatusBadRequest, "ClientException", "taskRoleArn must belong to account "+acct)
				return true
			}
			if err := s.evalActions(ctx, sid, acct, acct, reg, caller.PrincipalARN, []string{"iam:PassRole"}, req.TaskRoleArn); err != nil {
				writeECSError(w, http.StatusForbidden, "AccessDeniedException", err.Error())
				return true
			}
		}
		s.tdMu.Lock()
		defer s.tdMu.Unlock()
		existing, _ := ListTyped[TaskDefinition](ctx, s.store, sid, acct, "taskdef")
		maxRev := 0
		for _, td := range existing {
			if td.Family == req.Family && sameRegion(td.Region, reg) && td.Revision > maxRev {
				maxRev = td.Revision
			}
		}
		req.Revision = maxRev + 1
		req.Status = "ACTIVE"
		if req.NetworkMode == "" {
			req.NetworkMode = "awsvpc"
		}
		if len(req.RequiresCompatibilities) == 0 {
			req.RequiresCompatibilities = []string{"FARGATE"}
		}
		req.TaskDefinitionArn = fmt.Sprintf("arn:aws:ecs:%s:%s:task-definition/%s:%d", reg, acct, req.Family, req.Revision)
		req.AccountID = acct
		req.Region = reg
		if err := s.store.Put(ctx, sid, acct, reg, "taskdef", req.TaskDefinitionArn, req); err != nil {
			writeECSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		writeECSJSON(w, http.StatusOK, map[string]any{"taskDefinition": req})
		return true

	case "DescribeTaskDefinition":
		var req struct {
			TaskDefinition string `json:"taskDefinition"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		td, ok, _ := s.resolveTaskDef(ctx, sid, acct, reg, req.TaskDefinition)
		if !ok {
			writeECSError(w, http.StatusBadRequest, "ClientException", "Unable to describe task definition: "+req.TaskDefinition)
			return true
		}
		writeECSJSON(w, http.StatusOK, map[string]any{"taskDefinition": td})
		return true

	case "ListTaskDefinitions":
		var req struct {
			FamilyPrefix string `json:"familyPrefix"`
			Status       string `json:"status"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := ListTyped[TaskDefinition](ctx, s.store, sid, acct, "taskdef")
		arns := make([]string, 0)
		wantStatus := strings.ToUpper(req.Status)
		if wantStatus == "" {
			wantStatus = "ACTIVE"
		}
		for _, td := range all {
			if !sameRegion(td.Region, reg) {
				continue
			}
			if req.FamilyPrefix != "" && !strings.HasPrefix(td.Family, req.FamilyPrefix) {
				continue
			}
			if wantStatus != "ALL" && td.Status != wantStatus {
				continue
			}
			arns = append(arns, td.TaskDefinitionArn)
		}
		writeECSJSON(w, http.StatusOK, map[string]any{"taskDefinitionArns": arns})
		return true

	case "DeregisterTaskDefinition":
		var req struct {
			TaskDefinition string `json:"taskDefinition"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		td, ok, _ := s.resolveTaskDef(ctx, sid, acct, reg, req.TaskDefinition)
		if !ok {
			writeECSError(w, http.StatusBadRequest, "ClientException", "task definition not found")
			return true
		}
		td.Status = "INACTIVE"
		_ = s.store.Put(ctx, sid, acct, reg, "taskdef", td.TaskDefinitionArn, td)
		writeECSJSON(w, http.StatusOK, map[string]any{"taskDefinition": td})
		return true

	case "CreateService":
		var req struct {
			Cluster              string               `json:"cluster"`
			ServiceName          string               `json:"serviceName"`
			TaskDefinition       string               `json:"taskDefinition"`
			DesiredCount         int                  `json:"desiredCount"`
			LaunchType           string               `json:"launchType"`
			NetworkConfiguration NetworkConfiguration `json:"networkConfiguration"`
			LoadBalancers        []LoadBalancerConfig `json:"loadBalancers"`
			ServiceRegistries    []ServiceRegistry    `json:"serviceRegistries"`
			EnableExecuteCommand bool                 `json:"enableExecuteCommand"`
			Tags                 []Tag                `json:"tags"`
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
		if req.ServiceName == "" || req.TaskDefinition == "" {
			writeECSError(w, http.StatusBadRequest, "InvalidParameterException", "serviceName and taskDefinition are required")
			return true
		}
		td, ok, _ := s.resolveTaskDef(ctx, sid, acct, reg, req.TaskDefinition)
		if !ok {
			writeECSError(w, http.StatusBadRequest, "ClientException", "TaskDefinition not found: "+req.TaskDefinition)
			return true
		}
		if req.DesiredCount < 0 || req.DesiredCount > 10 {
			writeECSError(w, http.StatusBadRequest, "InvalidParameterException", "desiredCount must be between 0 and 10")
			return true
		}
		arn := fmt.Sprintf("arn:aws:ecs:%s:%s:service/%s/%s", reg, acct, cl.ClusterName, req.ServiceName)
		lt := req.LaunchType
		if lt == "" {
			lt = "FARGATE"
		}
		sv := ServiceDef{
			ServiceArn:           arn,
			ServiceName:          req.ServiceName,
			ClusterArn:           cl.ClusterArn,
			TaskDefinition:       td.TaskDefinitionArn,
			DesiredCount:         req.DesiredCount,
			LaunchType:           lt,
			Status:               "ACTIVE",
			NetworkConfiguration: req.NetworkConfiguration,
			LoadBalancers:        req.LoadBalancers,
			ServiceRegistries:    req.ServiceRegistries,
			EnableExecuteCommand: req.EnableExecuteCommand,
			Tags:                 mergeTags(nil, req.Tags, nil),
			CreatedAt:            float64(time.Now().UTC().Unix()),
			AccountID:            acct,
			Region:               reg,
		}
		appendServiceEvent(&sv, fmt.Sprintf("(service %s) created with desiredCount=%d.", sv.ServiceName, sv.DesiredCount))
		if err := s.store.Put(ctx, sid, acct, reg, "service", arn, sv); err != nil {
			writeECSError(w, http.StatusInternalServerError, "ServerException", err.Error())
			return true
		}
		// Immediately launch initial desired tasks so callers observe startup promptly.
		started := 0
		for i := 0; i < sv.DesiredCount; i++ {
			if _, err := s.launchTask(ctx, sid, acct, reg, cl, td, sv.NetworkConfiguration, sv.ServiceName, sv.LoadBalancers, "service:"+sv.ServiceName, sv.EnableExecuteCommand); err == nil {
				started++
			}
		}
		if started > 0 {
			appendServiceEvent(&sv, fmt.Sprintf("(service %s) has started %d task(s).", sv.ServiceName, started))
			_ = s.store.Put(ctx, sid, acct, reg, "service", arn, sv)
		}
		s.enrichServiceCounts(ctx, sid, acct, &sv)
		s.nudge(sid)
		writeECSJSON(w, http.StatusOK, map[string]any{"service": sv})
		return true

	case "UpdateService":
		var req struct {
			Cluster              string                `json:"cluster"`
			Service              string                `json:"service"`
			DesiredCount         *int                  `json:"desiredCount"`
			TaskDefinition       string                `json:"taskDefinition"`
			NetworkConfiguration *NetworkConfiguration `json:"networkConfiguration"`
			LoadBalancers        []LoadBalancerConfig  `json:"loadBalancers"`
			ServiceRegistries    []ServiceRegistry     `json:"serviceRegistries"`
			ForceNewDeployment   bool                  `json:"forceNewDeployment"`
			EnableExecuteCommand *bool                 `json:"enableExecuteCommand"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		cl, ok, _ := s.resolveCluster(ctx, sid, acct, reg, req.Cluster)
		if !ok {
			writeECSError(w, http.StatusBadRequest, "ClusterNotFoundException", "Cluster not found.")
			return true
		}
		arn := req.Service
		if !strings.HasPrefix(arn, "arn:") {
			arn = fmt.Sprintf("arn:aws:ecs:%s:%s:service/%s/%s", reg, acct, cl.ClusterName, req.Service)
		}
		lk := s.sessionRecLock(sid)
		lk.Lock()
		var sv ServiceDef
		ok, _ = s.store.Get(ctx, sid, "service", arn, &sv)
		if !ok || sv.AccountID != acct {
			lk.Unlock()
			writeECSError(w, http.StatusBadRequest, "ServiceNotFoundException", "Service not found.")
			return true
		}
		prevSV := cloneServiceDef(sv)
		oldLoadBalancers := append([]LoadBalancerConfig(nil), sv.LoadBalancers...)
		rolling := req.ForceNewDeployment
		if req.DesiredCount != nil {
			if *req.DesiredCount < 0 || *req.DesiredCount > 10 {
				lk.Unlock()
				writeECSError(w, http.StatusBadRequest, "InvalidParameterException", "desiredCount must be between 0 and 10")
				return true
			}
			sv.DesiredCount = *req.DesiredCount
		}
		if req.TaskDefinition != "" {
			td, ok, _ := s.resolveTaskDef(ctx, sid, acct, reg, req.TaskDefinition)
			if !ok {
				lk.Unlock()
				writeECSError(w, http.StatusBadRequest, "ClientException", "TaskDefinition not found: "+req.TaskDefinition)
				return true
			}
			if td.TaskDefinitionArn != sv.TaskDefinition {
				sv.TaskDefinition = td.TaskDefinitionArn
				rolling = true
			}
		}
		if req.NetworkConfiguration != nil {
			sv.NetworkConfiguration = *req.NetworkConfiguration
			rolling = true
		}
		if req.LoadBalancers != nil {
			sv.LoadBalancers = req.LoadBalancers
			rolling = true
		}
		if req.ServiceRegistries != nil {
			sv.ServiceRegistries = req.ServiceRegistries
		}
		if req.EnableExecuteCommand != nil {
			sv.EnableExecuteCommand = *req.EnableExecuteCommand
		}
		appendServiceEvent(&sv, fmt.Sprintf("(service %s) updated (desiredCount=%d, taskDefinition=%s).", sv.ServiceName, sv.DesiredCount, sv.TaskDefinition))
		_ = s.store.Put(ctx, sid, acct, reg, "service", sv.ServiceArn, sv)
		if rolling && sv.DesiredCount > 0 && sv.Status == "ACTIVE" {
			td, ok, _ := s.resolveTaskDef(ctx, sid, acct, reg, sv.TaskDefinition)
			if ok {
				newLoadBalancers := append([]LoadBalancerConfig(nil), sv.LoadBalancers...)
				existing, _ := s.store.ListTasks(ctx, sid, acct)
				var oldTasks []Task
				for _, t := range existing {
					if t.ClusterArn == sv.ClusterArn && t.ServiceName == sv.ServiceName && t.LastStatus == "RUNNING" {
						oldTasks = append(oldTasks, t)
					}
				}
				var newTasks []Task
				launchFailed := false
				for i := 0; i < sv.DesiredCount; i++ {
					if s.isStopped(sid) || ctx.Err() != nil {
						launchFailed = true
						break
					}
					nt, err := s.launchTask(ctx, sid, sv.AccountID, sv.Region, cl, td, sv.NetworkConfiguration, sv.ServiceName, sv.LoadBalancers, "service:"+sv.ServiceName, sv.EnableExecuteCommand)
					if err != nil {
						launchFailed = true
						break
					}
					if nt.LastStatus != "RUNNING" {
						newTasks = append(newTasks, nt)
						launchFailed = true
						break
					}
					newTasks = append(newTasks, nt)
				}
				if launchFailed {
					for i := range newTasks {
						if newTasks[i].LastStatus != "STOPPED" {
							_ = s.stopTaskInternalWithLBs(ctx, sid, &newTasks[i], "Rolling deployment rolled back", newLoadBalancers)
						}
					}
					sv = prevSV
					appendServiceEvent(&sv, fmt.Sprintf("(service %s) rolling deployment failed; kept existing task(s).", sv.ServiceName))
					_ = s.store.Put(ctx, sid, acct, reg, "service", sv.ServiceArn, sv)
				} else {
					for i := range oldTasks {
						_ = s.stopTaskInternalWithLBs(ctx, sid, &oldTasks[i], "Scaling activity initiated by deployment", oldLoadBalancers)
					}
					appendServiceEvent(&sv, fmt.Sprintf("(service %s) rolling deployment replaced %d task(s) with %d new task(s).", sv.ServiceName, len(oldTasks), len(newTasks)))
					_ = s.store.Put(ctx, sid, acct, reg, "service", sv.ServiceArn, sv)
				}
			}
		} else {
			s.reconcileServicesLocked(ctx, sid)
		}
		lk.Unlock()
		s.enrichServiceCounts(ctx, sid, acct, &sv)
		writeECSJSON(w, http.StatusOK, map[string]any{"service": sv})
		return true

	case "DescribeServices":
		var req struct {
			Cluster  string   `json:"cluster"`
			Services []string `json:"services"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		cl, ok, _ := s.resolveCluster(ctx, sid, acct, reg, req.Cluster)
		if !ok {
			writeECSError(w, http.StatusBadRequest, "ClusterNotFoundException", "Cluster not found.")
			return true
		}
		services := make([]ServiceDef, 0)
		failures := make([]map[string]string, 0)
		for _, ref := range req.Services {
			arn := ref
			if !strings.HasPrefix(arn, "arn:") {
				arn = fmt.Sprintf("arn:aws:ecs:%s:%s:service/%s/%s", reg, acct, cl.ClusterName, ref)
			}
			var sv ServiceDef
			found, _ := s.store.Get(ctx, sid, "service", arn, &sv)
			if !found || sv.AccountID != acct {
				failures = append(failures, map[string]string{"arn": ref, "reason": "MISSING"})
				continue
			}
			s.enrichServiceCounts(ctx, sid, acct, &sv)
			services = append(services, sv)
		}
		writeECSJSON(w, http.StatusOK, map[string]any{"services": services, "failures": failures})
		return true

	case "ListServices":
		var req struct {
			Cluster string `json:"cluster"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		cl, ok, _ := s.resolveCluster(ctx, sid, acct, reg, req.Cluster)
		if !ok {
			writeECSError(w, http.StatusBadRequest, "ClusterNotFoundException", "Cluster not found.")
			return true
		}
		all, _ := ListTyped[ServiceDef](ctx, s.store, sid, acct, "service")
		arns := make([]string, 0)
		for _, sv := range all {
			if sv.ClusterArn == cl.ClusterArn && sv.Status == "ACTIVE" {
				arns = append(arns, sv.ServiceArn)
			}
		}
		writeECSJSON(w, http.StatusOK, map[string]any{"serviceArns": arns})
		return true

	case "DeleteService":
		var req struct {
			Cluster string `json:"cluster"`
			Service string `json:"service"`
			Force   bool   `json:"force"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		cl, ok, _ := s.resolveCluster(ctx, sid, acct, reg, req.Cluster)
		if !ok {
			writeECSError(w, http.StatusBadRequest, "ClusterNotFoundException", "Cluster not found.")
			return true
		}
		arn := req.Service
		if !strings.HasPrefix(arn, "arn:") {
			arn = fmt.Sprintf("arn:aws:ecs:%s:%s:service/%s/%s", reg, acct, cl.ClusterName, req.Service)
		}
		lk := s.sessionRecLock(sid)
		lk.Lock()
		var sv ServiceDef
		found, _ := s.store.Get(ctx, sid, "service", arn, &sv)
		if !found || sv.AccountID != acct {
			lk.Unlock()
			writeECSError(w, http.StatusBadRequest, "ServiceNotFoundException", "Service not found.")
			return true
		}
		if sv.DesiredCount > 0 && !req.Force {
			lk.Unlock()
			writeECSError(w, http.StatusBadRequest, "InvalidParameterException", "Service cannot be deleted unless scaled to 0 or force=true")
			return true
		}
		tasks, _ := s.store.ListTasks(ctx, sid, acct)
		for i := range tasks {
			if tasks[i].ClusterArn == cl.ClusterArn && tasks[i].ServiceName == sv.ServiceName && tasks[i].LastStatus != "STOPPED" {
				_ = s.stopTaskInternal(ctx, sid, &tasks[i], "Service deleted")
			}
		}
		sv.Status = "INACTIVE"
		sv.DesiredCount = 0
		_ = s.store.Delete(ctx, sid, "service", arn)
		lk.Unlock()
		writeECSJSON(w, http.StatusOK, map[string]any{"service": sv})
		return true

	case "RunTask":
		var req struct {
			Cluster              string               `json:"cluster"`
			TaskDefinition       string               `json:"taskDefinition"`
			Count                int                  `json:"count"`
			Group                string               `json:"group"`
			NetworkConfiguration NetworkConfiguration `json:"networkConfiguration"`
			EnableExecuteCommand bool                 `json:"enableExecuteCommand"`
			Tags                 []Tag                `json:"tags"`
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
		td, ok, _ := s.resolveTaskDef(ctx, sid, acct, reg, req.TaskDefinition)
		if !ok {
			writeECSError(w, http.StatusBadRequest, "ClientException", "TaskDefinition not found: "+req.TaskDefinition)
			return true
		}
		count := req.Count
		if count <= 0 {
			count = 1
		}
		if count > 10 {
			writeECSError(w, http.StatusBadRequest, "InvalidParameterException", "count must be between 1 and 10")
			return true
		}
		tasks := make([]Task, 0, count)
		failures := make([]map[string]string, 0)
		for i := 0; i < count; i++ {
			t, err := s.launchTask(ctx, sid, acct, reg, cl, td, req.NetworkConfiguration, "", nil, req.Group, req.EnableExecuteCommand)
			if err != nil {
				failures = append(failures, map[string]string{"reason": err.Error()})
				continue
			}
			if len(req.Tags) > 0 {
				t.Tags = req.Tags
				_ = s.store.PutTask(ctx, sid, t)
			}
			tasks = append(tasks, t)
		}
		writeECSJSON(w, http.StatusOK, map[string]any{"tasks": tasks, "failures": failures})
		return true

	case "StopTask":
		var req struct {
			Cluster string `json:"cluster"`
			Task    string `json:"task"`
			Reason  string `json:"reason"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		tasks, _ := s.store.ListTasks(ctx, sid, acct)
		for i := range tasks {
			t := &tasks[i]
			if !sameRegion(t.Region, reg) {
				continue
			}
			if t.TaskArn == req.Task || strings.HasSuffix(t.TaskArn, "/"+req.Task) {
				reason := req.Reason
				if reason == "" {
					reason = "Task stopped by user"
				}
				_ = s.stopTaskInternal(ctx, sid, t, reason)
				writeECSJSON(w, http.StatusOK, map[string]any{"task": *t})
				return true
			}
		}
		writeECSError(w, http.StatusBadRequest, "InvalidParameterException", "Task not found: "+req.Task)
		return true

	case "DescribeTasks":
		var req struct {
			Cluster string   `json:"cluster"`
			Tasks   []string `json:"tasks"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := s.store.ListTasks(ctx, sid, acct)
		out := make([]Task, 0)
		failures := make([]map[string]string, 0)
		for _, ref := range req.Tasks {
			found := false
			for _, t := range all {
				if !sameRegion(t.Region, reg) {
					continue
				}
				if t.TaskArn == ref || strings.HasSuffix(t.TaskArn, "/"+ref) {
					out = append(out, t)
					found = true
					break
				}
			}
			if !found {
				failures = append(failures, map[string]string{"arn": ref, "reason": "MISSING"})
			}
		}
		writeECSJSON(w, http.StatusOK, map[string]any{"tasks": out, "failures": failures})
		return true

	case "ListTasks":
		var req struct {
			Cluster       string `json:"cluster"`
			ServiceName   string `json:"serviceName"`
			DesiredStatus string `json:"desiredStatus"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var clARN string
		if req.Cluster != "" {
			if cl, ok, _ := s.resolveCluster(ctx, sid, acct, reg, req.Cluster); ok {
				clARN = cl.ClusterArn
			}
		}
		all, _ := s.store.ListTasks(ctx, sid, acct)
		arns := make([]string, 0)
		want := strings.ToUpper(req.DesiredStatus)
		for _, t := range all {
			if !sameRegion(t.Region, reg) {
				continue
			}
			if clARN != "" && t.ClusterArn != clARN {
				continue
			}
			if req.ServiceName != "" && t.ServiceName != req.ServiceName {
				continue
			}
			if want != "" && t.DesiredStatus != want {
				continue
			}
			arns = append(arns, t.TaskArn)
		}
		writeECSJSON(w, http.StatusOK, map[string]any{"taskArns": arns})
		return true

	case "ListTaskDefinitionFamilies":
		var req struct {
			FamilyPrefix string `json:"familyPrefix"`
			Status       string `json:"status"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := ListTyped[TaskDefinition](ctx, s.store, sid, acct, "taskdef")
		seen := map[string]bool{}
		families := make([]string, 0)
		wantStatus := strings.ToUpper(strings.TrimSpace(req.Status))
		for _, td := range all {
			if td.Region != reg {
				continue
			}
			if wantStatus != "" && wantStatus != "ALL" && td.Status != wantStatus {
				continue
			}
			if req.FamilyPrefix != "" && !strings.HasPrefix(td.Family, req.FamilyPrefix) {
				continue
			}
			if !seen[td.Family] {
				seen[td.Family] = true
				families = append(families, td.Family)
			}
		}
		sort.Strings(families)
		writeECSJSON(w, http.StatusOK, map[string]any{"families": families})
		return true

	case "TagResource":
		var req struct {
			ResourceArn string `json:"resourceArn"`
			Tags        []Tag  `json:"tags"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECSError(w, http.StatusBadRequest, "ClientException", err.Error())
			return true
		}
		if err := s.updateResourceTags(ctx, sid, acct, reg, req.ResourceArn, req.Tags, nil); err != nil {
			writeECSError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		writeECSJSON(w, http.StatusOK, map[string]any{})
		return true

	case "UntagResource":
		var req struct {
			ResourceArn string   `json:"resourceArn"`
			TagKeys     []string `json:"tagKeys"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECSError(w, http.StatusBadRequest, "ClientException", err.Error())
			return true
		}
		if err := s.updateResourceTags(ctx, sid, acct, reg, req.ResourceArn, nil, req.TagKeys); err != nil {
			writeECSError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		writeECSJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListTagsForResource":
		var req struct {
			ResourceArn string `json:"resourceArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		tags, err := s.getResourceTags(ctx, sid, acct, reg, req.ResourceArn)
		if err != nil {
			writeECSError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		writeECSJSON(w, http.StatusOK, map[string]any{"tags": tags})
		return true

	case "ExecuteCommand":
		var req struct {
			Cluster     string `json:"cluster"`
			Container   string `json:"container"`
			Command     string `json:"command"`
			Interactive bool   `json:"interactive"`
			Task        string `json:"task"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeECSError(w, http.StatusBadRequest, "ClientException", err.Error())
			return true
		}
		task, err := s.ResolveTaskForExec(ctx, sid, acct, req.Task)
		if err != nil {
			writeECSError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
			return true
		}
		if task.Region != reg {
			writeECSError(w, http.StatusBadRequest, "InvalidParameterException", "Task not found in region "+reg)
			return true
		}
		if req.Cluster != "" {
			cl, ok, _ := s.resolveCluster(ctx, sid, acct, reg, req.Cluster)
			if !ok || task.ClusterArn != cl.ClusterArn {
				writeECSError(w, http.StatusBadRequest, "InvalidParameterException", "Task does not belong to specified cluster")
				return true
			}
		}
		// Re-evaluate ecs:ExecuteCommand against the resolved task ARN so bare task IDs cannot bypass task-ARN-scoped IAM/SCP policies.
		if s.eval != nil && caller != nil {
			var mgmt string
			var levels [][]iam.PolicyDoc
			if scpFn := s.getSCPLookup(); scpFn != nil {
				var scpErr error
				mgmt, levels, scpErr = scpFn(ctx, sid, acct)
				if scpErr != nil {
					writeECSError(w, http.StatusInternalServerError, "ServerException", "failed resolving SCP chain")
					return true
				}
			}
			dec := s.eval.Evaluate(ctx, sid, iam.EvalRequest{
				AccountID:           acct,
				ManagementAccountID: mgmt,
				PrincipalARN:        caller.PrincipalARN,
				ParentPrincipalARN:  caller.ParentPrincipalARN,
				SessionPolicy:       caller.SessionPolicy,
				Action:              "ecs:ExecuteCommand",
				Resource:            task.TaskArn,
				Context:             map[string]string{"aws:RequestedRegion": reg},
				SCPLevels:           levels,
			})
			if !dec.Allowed {
				writeECSError(w, http.StatusForbidden, "AccessDeniedException", "ecs:ExecuteCommand denied: "+dec.Reason)
				return true
			}
		}
		if !task.EnableExecuteCommand {
			writeECSError(w, http.StatusBadRequest, "InvalidParameterException", "The execute command failed because execute command was not enabled when the task was run or the execute command agent isn't running.")
			return true
		}
		if task.LastStatus != "RUNNING" || len(task.ContainerIDs) == 0 {
			writeECSError(w, http.StatusBadRequest, "InvalidParameterException", "Task is not running")
			return true
		}
		if s.docker == nil {
			writeECSError(w, http.StatusServiceUnavailable, "ServerException", "Docker runtime unavailable")
			return true
		}
		if strings.TrimSpace(req.Command) == "" {
			writeECSError(w, http.StatusBadRequest, "InvalidParameterException", "command is required")
			return true
		}
		targetIdx := 0
		if req.Container != "" {
			foundIdx := -1
			for i, c := range task.Containers {
				if c.Name == req.Container {
					foundIdx = i
					break
				}
			}
			if foundIdx < 0 || foundIdx >= len(task.ContainerIDs) {
				writeECSError(w, http.StatusBadRequest, "InvalidParameterException", "Container not found in task: "+req.Container)
				return true
			}
			targetIdx = foundIdx
		}
		execCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		stdout, stderr, _, execErr := s.docker.Exec(execCtx, task.ContainerIDs[targetIdx], []string{"sh", "-c", req.Command})
		cancel()
		output := stdout + stderr
		if execErr != nil && output == "" {
			output = execErr.Error()
		}
		const maxExecOutput = 256 * 1024
		if len(output) > maxExecOutput {
			output = output[:maxExecOutput]
		}
		cArn := ""
		cName := req.Container
		if targetIdx < len(task.Containers) {
			cArn = task.Containers[targetIdx].ContainerArn
			if cName == "" {
				cName = task.Containers[targetIdx].Name
			}
		}
		shortID := task.TaskArn[strings.LastIndex(task.TaskArn, "/")+1:]
		sessID := "ecs-exec-" + randHex(6)
		writeECSJSON(w, http.StatusOK, map[string]any{
			"clusterArn":    task.ClusterArn,
			"containerArn":  cArn,
			"containerName": cName,
			"interactive":   req.Interactive,
			"taskArn":       task.TaskArn,
			"session": map[string]string{
				"sessionId":  sessID,
				"streamUrl":  fmt.Sprintf("ws://%s.console.localhost:8080/ws/terminal/ecs/%s", sid, shortID),
				"tokenValue": randHex(12),
			},
			"output": output,
		})
		return true
	}
	return s.handleCapacityProviders(w, r, p, caller)
}

func cloneServiceDef(sv ServiceDef) ServiceDef {
	cp := sv
	if sv.NetworkConfiguration.AwsvpcConfiguration != nil {
		ac := *sv.NetworkConfiguration.AwsvpcConfiguration
		ac.Subnets = append([]string(nil), ac.Subnets...)
		ac.SecurityGroups = append([]string(nil), ac.SecurityGroups...)
		cp.NetworkConfiguration.AwsvpcConfiguration = &ac
	}
	cp.LoadBalancers = append([]LoadBalancerConfig(nil), sv.LoadBalancers...)
	cp.ServiceRegistries = append([]ServiceRegistry(nil), sv.ServiceRegistries...)
	cp.Events = append([]ServiceEvent(nil), sv.Events...)
	cp.Tags = append([]Tag(nil), sv.Tags...)
	return cp
}

func appendServiceEvent(sv *ServiceDef, msg string) {
	ev := ServiceEvent{
		ID:        "evt-" + randHex(6),
		CreatedAt: float64(time.Now().UTC().Unix()),
		Message:   msg,
	}
	sv.Events = append([]ServiceEvent{ev}, sv.Events...)
	if len(sv.Events) > 50 {
		sv.Events = sv.Events[:50]
	}
}

func (s *Service) ResolveTaskForExec(ctx context.Context, sid, acct, taskIDOrARN string) (*Task, error) {
	tasks, err := s.store.ListTasks(ctx, sid, acct)
	if err != nil {
		return nil, err
	}
	for i := range tasks {
		t := &tasks[i]
		if t.TaskArn == taskIDOrARN || strings.HasSuffix(t.TaskArn, "/"+taskIDOrARN) {
			return t, nil
		}
	}
	return nil, fmt.Errorf("task not found: %s", taskIDOrARN)
}

func mergeTags(existing []Tag, add []Tag, removeKeys []string) []Tag {
	m := map[string]string{}
	for _, t := range existing {
		m[t.Key] = t.Value
	}
	for _, t := range add {
		if t.Key != "" {
			m[t.Key] = t.Value
		}
	}
	for _, k := range removeKeys {
		delete(m, k)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]Tag, 0, len(keys))
	for _, k := range keys {
		out = append(out, Tag{Key: k, Value: m[k]})
	}
	return out
}

func (s *Service) updateResourceTags(ctx context.Context, sid, acct, reg, arn string, add []Tag, removeKeys []string) error {
	var cl Cluster
	if ok, _ := s.store.Get(ctx, sid, "cluster", arn, &cl); ok && cl.AccountID == acct && cl.Region == reg {
		cl.Tags = mergeTags(cl.Tags, add, removeKeys)
		return s.store.Put(ctx, sid, acct, reg, "cluster", arn, cl)
	}
	var sv ServiceDef
	if ok, _ := s.store.Get(ctx, sid, "service", arn, &sv); ok && sv.AccountID == acct && sv.Region == reg {
		sv.Tags = mergeTags(sv.Tags, add, removeKeys)
		return s.store.Put(ctx, sid, acct, reg, "service", arn, sv)
	}
	var td TaskDefinition
	if ok, _ := s.store.Get(ctx, sid, "taskdef", arn, &td); ok && td.AccountID == acct && td.Region == reg {
		td.Tags = mergeTags(td.Tags, add, removeKeys)
		return s.store.Put(ctx, sid, acct, reg, "taskdef", arn, td)
	}
	tasks, _ := s.store.ListTasks(ctx, sid, acct)
	for _, t := range tasks {
		if t.TaskArn == arn && t.Region == reg {
			t.Tags = mergeTags(t.Tags, add, removeKeys)
			return s.store.PutTask(ctx, sid, t)
		}
	}
	return fmt.Errorf("resource not found: %s", arn)
}

func (s *Service) getResourceTags(ctx context.Context, sid, acct, reg, arn string) ([]Tag, error) {
	var cl Cluster
	if ok, _ := s.store.Get(ctx, sid, "cluster", arn, &cl); ok && cl.AccountID == acct && cl.Region == reg {
		if cl.Tags == nil {
			return []Tag{}, nil
		}
		return cl.Tags, nil
	}
	var sv ServiceDef
	if ok, _ := s.store.Get(ctx, sid, "service", arn, &sv); ok && sv.AccountID == acct && sv.Region == reg {
		if sv.Tags == nil {
			return []Tag{}, nil
		}
		return sv.Tags, nil
	}
	var td TaskDefinition
	if ok, _ := s.store.Get(ctx, sid, "taskdef", arn, &td); ok && td.AccountID == acct && td.Region == reg {
		if td.Tags == nil {
			return []Tag{}, nil
		}
		return td.Tags, nil
	}
	tasks, _ := s.store.ListTasks(ctx, sid, acct)
	for _, t := range tasks {
		if t.TaskArn == arn && t.Region == reg {
			if t.Tags == nil {
				return []Tag{}, nil
			}
			return t.Tags, nil
		}
	}
	return nil, fmt.Errorf("resource not found: %s", arn)
}

func writeECSJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeECSError(w http.ResponseWriter, status int, code, msg string) {
	writeECSJSON(w, status, map[string]string{
		"__type":  code,
		"message": msg,
	})
}
