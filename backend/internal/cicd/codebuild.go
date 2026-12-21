package cicd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindCBProject = "cb_project"
	kindCBBuild   = "cb_build"
)

type Buildspec struct {
	Version string `yaml:"version"`
	Env     struct {
		Variables map[string]string `yaml:"variables"`
	} `yaml:"env"`
	Phases map[string]struct {
		Commands []string `yaml:"commands"`
	} `yaml:"phases"`
	Artifacts struct {
		Files []string `yaml:"files"`
	} `yaml:"artifacts"`
}

func ParseBuildspec(raw string) (*Buildspec, error) {
	var bs Buildspec
	if err := yaml.Unmarshal([]byte(raw), &bs); err != nil {
		return nil, err
	}
	return &bs, nil
}

type CBProject struct {
	Name         string            `json:"name"`
	Arn          string            `json:"arn"`
	Description  string            `json:"description,omitempty"`
	Source       map[string]any    `json:"source,omitempty"`
	Artifacts    map[string]any    `json:"artifacts,omitempty"`
	Environment  map[string]any    `json:"environment,omitempty"`
	ServiceRole  string            `json:"serviceRole,omitempty"`
	Created      float64           `json:"created"`
	LastModified float64           `json:"lastModified"`
	Tags         map[string]string `json:"-"`
}

type CBBuild struct {
	Id              string           `json:"id"`
	Arn             string           `json:"arn"`
	ProjectName     string           `json:"projectName"`
	BuildStatus     string           `json:"buildStatus"` // IN_PROGRESS, SUCCEEDED, FAILED, STOPPED
	CurrentPhase    string           `json:"currentPhase"`
	BuildComplete   bool             `json:"buildComplete"`
	StartTime       float64          `json:"startTime"`
	EndTime         float64          `json:"endTime,omitempty"`
	Logs            map[string]any   `json:"logs,omitempty"`
	Phases          []map[string]any `json:"phases,omitempty"`
	BuildspecInline string           `json:"_buildspec,omitempty"`
	LogOutput       string           `json:"_logOutput,omitempty"`
}

type LogSinkFunc func(ctx context.Context, sid, acct, reg, group, stream, msg string)

type CodeBuildService struct {
	store   *Store
	docker  dockerctl.Client
	mu      sync.RWMutex
	logSink LogSinkFunc
	cancels map[string]context.CancelFunc
}

func NewCodeBuildService(store *Store, docker dockerctl.Client) *CodeBuildService {
	return &CodeBuildService{
		store:   store,
		docker:  docker,
		cancels: make(map[string]context.CancelFunc),
	}
}

func (s *CodeBuildService) SetLogSink(fn LogSinkFunc) {
	s.mu.Lock()
	s.logSink = fn
	s.mu.Unlock()
}

func (s *CodeBuildService) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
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
	case "CreateProject":
		var req struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			Source      map[string]any `json:"source"`
			Artifacts   map[string]any `json:"artifacts"`
			Environment map[string]any `json:"environment"`
			ServiceRole string         `json:"serviceRole"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || strings.TrimSpace(req.Name) == "" {
			writeJSON11Err(w, http.StatusBadRequest, "InvalidInputException", "name is required")
			return true
		}
		now := float64(time.Now().UTC().Unix())
		proj := CBProject{
			Name:         req.Name,
			Arn:          fmt.Sprintf("arn:aws:codebuild:%s:%s:project/%s", reg, acct, req.Name),
			Description:  req.Description,
			Source:       req.Source,
			Artifacts:    req.Artifacts,
			Environment:  req.Environment,
			ServiceRole:  req.ServiceRole,
			Created:      now,
			LastModified: now,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindCBProject, req.Name, proj)
		writeJSON11(w, http.StatusOK, map[string]any{"project": proj})
		return true

	case "BatchGetProjects":
		var req struct {
			Names []string `json:"names"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		found := make([]CBProject, 0)
		missing := make([]string, 0)
		for _, n := range req.Names {
			var proj CBProject
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCBProject, n, &proj); ok {
				found = append(found, proj)
			} else {
				missing = append(missing, n)
			}
		}
		writeJSON11(w, http.StatusOK, map[string]any{"projects": found, "projectsNotFound": missing})
		return true

	case "ListProjects":
		projs, _ := ListTyped[CBProject](ctx, s.store, sid, acct, reg, kindCBProject)
		names := make([]string, 0, len(projs))
		for _, pr := range projs {
			names = append(names, pr.Name)
		}
		writeJSON11(w, http.StatusOK, map[string]any{"projects": names})
		return true

	case "UpdateProject":
		var req struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			Source      map[string]any `json:"source"`
			Artifacts   map[string]any `json:"artifacts"`
			Environment map[string]any `json:"environment"`
			ServiceRole string         `json:"serviceRole"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var proj CBProject
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCBProject, req.Name, &proj); !ok {
			writeJSON11Err(w, http.StatusBadRequest, "ResourceNotFoundException", "Project not found: "+req.Name)
			return true
		}
		if req.Description != "" {
			proj.Description = req.Description
		}
		if req.Source != nil {
			proj.Source = req.Source
		}
		if req.Artifacts != nil {
			proj.Artifacts = req.Artifacts
		}
		if req.Environment != nil {
			proj.Environment = req.Environment
		}
		if req.ServiceRole != "" {
			proj.ServiceRole = req.ServiceRole
		}
		proj.LastModified = float64(time.Now().UTC().Unix())
		_ = s.store.Put(ctx, sid, acct, reg, kindCBProject, proj.Name, proj)
		writeJSON11(w, http.StatusOK, map[string]any{"project": proj})
		return true

	case "DeleteProject":
		var req struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.store.Delete(ctx, sid, acct, reg, kindCBProject, req.Name)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "StartBuild":
		var req struct {
			ProjectName       string `json:"projectName"`
			BuildspecOverride string `json:"buildspecOverride"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		b, err := s.StartBuildSyncOrAsync(ctx, sid, acct, reg, req.ProjectName, req.BuildspecOverride, false)
		if err != nil {
			writeJSON11Err(w, http.StatusBadRequest, "ResourceNotFoundException", err.Error())
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{"build": b})
		return true

	case "BatchGetBuilds":
		var req struct {
			Ids []string `json:"ids"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		found := make([]CBBuild, 0)
		missing := make([]string, 0)
		for _, id := range req.Ids {
			var b CBBuild
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCBBuild, id, &b); ok {
				found = append(found, b)
			} else {
				missing = append(missing, id)
			}
		}
		writeJSON11(w, http.StatusOK, map[string]any{"builds": found, "buildsNotFound": missing})
		return true

	case "ListBuilds":
		builds, _ := ListTyped[CBBuild](ctx, s.store, sid, acct, reg, kindCBBuild)
		ids := make([]string, 0, len(builds))
		for _, b := range builds {
			ids = append(ids, b.Id)
		}
		writeJSON11(w, http.StatusOK, map[string]any{"ids": ids})
		return true

	case "ListBuildsForProject":
		var req struct {
			ProjectName string `json:"projectName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		builds, _ := ListTyped[CBBuild](ctx, s.store, sid, acct, reg, kindCBBuild)
		ids := make([]string, 0)
		for _, b := range builds {
			if b.ProjectName == req.ProjectName {
				ids = append(ids, b.Id)
			}
		}
		writeJSON11(w, http.StatusOK, map[string]any{"ids": ids})
		return true

	case "StopBuild":
		var req struct {
			Id string `json:"id"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.mu.Lock()
		if cancel, ok := s.cancels[req.Id]; ok {
			cancel()
			delete(s.cancels, req.Id)
		}
		s.mu.Unlock()
		var b CBBuild
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCBBuild, req.Id, &b); !ok {
			writeJSON11Err(w, http.StatusBadRequest, "ResourceNotFoundException", "Build not found")
			return true
		}
		if !b.BuildComplete {
			b.BuildStatus = "STOPPED"
			b.BuildComplete = true
			b.EndTime = float64(time.Now().UTC().Unix())
			_ = s.store.Put(ctx, sid, acct, reg, kindCBBuild, b.Id, b)
		}
		writeJSON11(w, http.StatusOK, map[string]any{"build": b})
		return true
	}
	return false
}

// StartBuildSyncOrAsync creates and runs a CodeBuild execution. When sync is true, it waits until completion.
func (s *CodeBuildService) StartBuildSyncOrAsync(ctx context.Context, sid, acct, reg, projectName, specOverride string, syncRun bool) (CBBuild, error) {
	var proj CBProject
	if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCBProject, projectName, &proj); !ok {
		return CBBuild{}, fmt.Errorf("project not found: %s", projectName)
	}
	id := projectName + ":" + randID(8)
	spec := specOverride
	if spec == "" && proj.Source != nil {
		if raw, ok := proj.Source["buildspec"].(string); ok {
			spec = raw
		}
	}
	logGroup := "/aws/codebuild/" + projectName
	logStream := strings.ReplaceAll(id, ":", "/")
	b := CBBuild{
		Id:              id,
		Arn:             fmt.Sprintf("arn:aws:codebuild:%s:%s:build/%s", reg, acct, id),
		ProjectName:     projectName,
		BuildStatus:     "IN_PROGRESS",
		CurrentPhase:    "SUBMITTED",
		StartTime:       float64(time.Now().UTC().Unix()),
		Logs:            map[string]any{"groupName": logGroup, "streamName": logStream},
		BuildspecInline: spec,
	}
	_ = s.store.Put(ctx, sid, acct, reg, kindCBBuild, id, b)

	run := func() CBBuild {
		runCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		s.mu.Lock()
		s.cancels[id] = cancel
		sink := s.logSink
		s.mu.Unlock()
		defer func() {
			cancel()
			s.mu.Lock()
			delete(s.cancels, id)
			s.mu.Unlock()
		}()

		status := "SUCCEEDED"
		var phases []map[string]any
		var logBuf strings.Builder

		if strings.TrimSpace(spec) != "" {
			bs, err := ParseBuildspec(spec)
			if err != nil {
				status = "FAILED"
				logBuf.WriteString("buildspec parse error: " + err.Error() + "\n")
			} else {
				workDir, _ := os.MkdirTemp("", "arena-cb-*")
				defer os.RemoveAll(workDir)
				phaseOrder := []string{"install", "pre_build", "build", "post_build"}
				for _, ph := range phaseOrder {
					pDef, exists := bs.Phases[ph]
					if !exists || len(pDef.Commands) == 0 {
						continue
					}
					phStatus := "SUCCEEDED"
					script := strings.Join(pDef.Commands, "\n")
					if s.docker != nil && proj.Environment != nil {
						if img, ok := proj.Environment["image"].(string); ok && img != "" && !strings.HasPrefix(img, "aws/codebuild/") {
							var pErr error
							if !s.docker.ImageExists(runCtx, img) {
								pullCtx, cancel := context.WithTimeout(context.WithoutCancel(runCtx), 5*time.Minute)
								pErr = s.docker.PullImage(pullCtx, img, "")
								cancel()
							}
							if pErr != nil {
								phStatus = "FAILED"
								logBuf.WriteString("docker pull error: " + pErr.Error() + "\n")
							} else {
								cid, rErr := s.docker.RunContainer(runCtx, dockerctl.ContainerSpec{
									Name:  "aws-arena-cb-" + randID(6),
									Image: img,
									Cmd:   []string{"sh", "-c", script},
									Binds: []string{workDir + ":/src"},
									Labels: map[string]string{
										"aws-arena.session": sid,
										"aws-arena.role":    "codebuild",
									},
								})
								if rErr != nil {
									phStatus = "FAILED"
									logBuf.WriteString("docker run error: " + rErr.Error() + "\n")
								} else {
									time.Sleep(300 * time.Millisecond)
									out, _ := s.docker.ContainerLogs(runCtx, cid, 200)
									logBuf.WriteString(out + "\n")
									_ = s.docker.StopRemoveContainer(context.Background(), cid)
								}
							}
						} else {
							phStatus, logBuf = runLocalPhase(runCtx, workDir, bs.Env.Variables, script, logBuf)
						}
					} else {
						phStatus, logBuf = runLocalPhase(runCtx, workDir, bs.Env.Variables, script, logBuf)
					}
					phases = append(phases, map[string]any{"phaseType": strings.ToUpper(ph), "phaseStatus": phStatus})
					if phStatus != "SUCCEEDED" {
						status = "FAILED"
						break
					}
				}
			}
		}

		b.BuildStatus = status
		b.CurrentPhase = "COMPLETED"
		b.BuildComplete = true
		b.EndTime = float64(time.Now().UTC().Unix())
		b.Phases = phases
		b.LogOutput = logBuf.String()
		_ = s.store.Put(context.Background(), sid, acct, reg, kindCBBuild, id, b)
		if sink != nil && b.LogOutput != "" {
			sink(context.Background(), sid, acct, reg, logGroup, logStream, b.LogOutput)
		}
		return b
	}

	if syncRun {
		return run(), nil
	}
	go func() { _ = run() }()
	return b, nil
}

func runLocalPhase(ctx context.Context, workDir string, envVars map[string]string, script string, logBuf strings.Builder) (string, strings.Builder) {
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	cmd.Dir = filepath.Clean(workDir)
	env := os.Environ()
	for k, v := range envVars {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	logBuf.Write(out)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		logBuf.WriteByte('\n')
	}
	if err != nil {
		logBuf.WriteString("phase failed: " + err.Error() + "\n")
		return "FAILED", logBuf
	}
	return "SUCCEEDED", logBuf
}
