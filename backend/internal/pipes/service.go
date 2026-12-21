package pipes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

// LambdaInvokerSync invokes a Lambda function synchronously and returns the response payload.
type LambdaInvokerSync func(ctx context.Context, sid, acct, reg, fnName string, payload []byte) ([]byte, error)

// AccountCallerProvider resolves credentials for a member account.
type AccountCallerProvider func(ctx context.Context, sid, acct string) (*sts.CallerIdentity, error)

// Service implements Go-authoritative AWS EventBridge Pipes (rest-json).
type Service struct {
	store               *Store
	gw                  *gateway.Gateway
	stsSvc              *sts.Service
	callerProvider      func(sid string) *sts.CallerIdentity
	assumeAccountCaller AccountCallerProvider
	lambdaInvokerSync   LambdaInvokerSync
	pollInterval        time.Duration

	mu       sync.Mutex
	sessions map[string]context.CancelFunc
	shards   map[string]string // key: sid|pipeName|shardId -> NextShardIterator
}

func NewService(d *db.Store, gw *gateway.Gateway, stsSvc *sts.Service, callerProvider func(sid string) *sts.CallerIdentity, assume AccountCallerProvider) *Service {
	return &Service{
		store:               NewStore(d),
		gw:                  gw,
		stsSvc:              stsSvc,
		callerProvider:      callerProvider,
		assumeAccountCaller: assume,
		pollInterval:        1 * time.Second,
		sessions:            make(map[string]context.CancelFunc),
		shards:              make(map[string]string),
	}
}

func (s *Service) SetLambdaInvokerSync(fn LambdaInvokerSync) {
	s.lambdaInvokerSync = fn
}

func (s *Service) SetPollInterval(d time.Duration) {
	if d > 0 {
		s.pollInterval = d
	}
}

func (s *Service) StartSession(sid string) {
	if sid == "" {
		return
	}
	s.mu.Lock()
	if _, ok := s.sessions[sid]; ok {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.sessions[sid] = cancel
	interval := s.pollInterval
	s.mu.Unlock()

	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.PollOnce(ctx, sid)
			}
		}
	}()
}

func (s *Service) PauseSession(sid string) {
	s.mu.Lock()
	if cancel, ok := s.sessions[sid]; ok {
		cancel()
		delete(s.sessions, sid)
	}
	s.mu.Unlock()
}

func (s *Service) StopSession(sid string) {
	s.PauseSession(sid)
	s.mu.Lock()
	prefix := sid + "|"
	for k := range s.shards {
		if strings.HasPrefix(k, prefix) {
			delete(s.shards, k)
		}
	}
	s.mu.Unlock()
}

func writePipesJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writePipesErr(w http.ResponseWriter, code int, errType, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("x-amzn-errortype", errType)
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": msg})
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, parsed *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if parsed == nil || caller == nil {
		return false
	}
	ctx := r.Context()
	sid, acct, reg := caller.SessionID, caller.AccountID, parsed.Region
	if reg == "" {
		reg = "us-east-1"
	}
	path := r.URL.Path

	switch parsed.Operation {
	case "ListPipes":
		pipes, err := s.store.List(ctx, sid, acct, reg)
		if err != nil {
			writePipesErr(w, http.StatusInternalServerError, "InternalException", err.Error())
			return true
		}
		namePrefix := r.URL.Query().Get("NamePrefix")
		desiredFilter := r.URL.Query().Get("DesiredState")
		currentFilter := r.URL.Query().Get("CurrentState")
		out := make([]map[string]any, 0, len(pipes))
		for _, p := range pipes {
			if namePrefix != "" && !strings.HasPrefix(p.Name, namePrefix) {
				continue
			}
			if desiredFilter != "" && p.DesiredState != desiredFilter {
				continue
			}
			if currentFilter != "" && p.CurrentState != currentFilter {
				continue
			}
			out = append(out, map[string]any{
				"Name":             p.Name,
				"Arn":              p.Arn,
				"DesiredState":     p.DesiredState,
				"CurrentState":     p.CurrentState,
				"CreationTime":     p.CreationTime,
				"LastModifiedTime": p.LastModifiedTime,
				"Source":           p.Source,
				"Enrichment":       p.Enrichment,
				"Target":           p.Target,
			})
		}
		writePipesJSON(w, http.StatusOK, map[string]any{"Pipes": out})
		return true

	case "CreatePipe":
		name := strings.TrimPrefix(path, "/v1/pipes/")
		name, _ = url.PathUnescape(name)
		var req struct {
			Description          string            `json:"Description"`
			DesiredState         string            `json:"DesiredState"`
			RoleArn              string            `json:"RoleArn"`
			Source               string            `json:"Source"`
			SourceParameters     map[string]any    `json:"SourceParameters"`
			Enrichment           string            `json:"Enrichment"`
			EnrichmentParameters map[string]any    `json:"EnrichmentParameters"`
			Target               string            `json:"Target"`
			TargetParameters     map[string]any    `json:"TargetParameters"`
			Tags                 map[string]string `json:"Tags"`
		}
		if err := json.Unmarshal(parsed.RawBody, &req); err != nil {
			writePipesErr(w, http.StatusBadRequest, "ValidationException", err.Error())
			return true
		}
		if name == "" || req.Source == "" || req.Target == "" {
			writePipesErr(w, http.StatusBadRequest, "ValidationException", "Name, Source, and Target are required")
			return true
		}
		if _, err := s.store.Get(ctx, sid, acct, reg, name); err == nil {
			writePipesErr(w, http.StatusConflict, "ConflictException", fmt.Sprintf("Pipe %s already exists", name))
			return true
		}
		desired := strings.ToUpper(strings.TrimSpace(req.DesiredState))
		if desired == "" {
			desired = "RUNNING"
		}
		now := float64(time.Now().UTC().UnixNano()) / 1e9
		p := &Pipe{
			Name:                 name,
			Arn:                  fmt.Sprintf("arn:aws:pipes:%s:%s:pipe/%s", reg, acct, name),
			Description:          req.Description,
			DesiredState:         desired,
			CurrentState:         desired,
			RoleArn:              req.RoleArn,
			Source:               req.Source,
			SourceParameters:     req.SourceParameters,
			Enrichment:           req.Enrichment,
			EnrichmentParameters: req.EnrichmentParameters,
			Target:               req.Target,
			TargetParameters:     req.TargetParameters,
			CreationTime:         now,
			LastModifiedTime:     now,
			Tags:                 req.Tags,
			SessionID:            sid,
			AccountID:            acct,
			Region:               reg,
		}
		if err := s.store.Put(ctx, p); err != nil {
			writePipesErr(w, http.StatusInternalServerError, "InternalException", err.Error())
			return true
		}
		writePipesJSON(w, http.StatusOK, map[string]any{
			"Arn":              p.Arn,
			"Name":             p.Name,
			"DesiredState":     p.DesiredState,
			"CurrentState":     p.CurrentState,
			"CreationTime":     p.CreationTime,
			"LastModifiedTime": p.LastModifiedTime,
		})
		return true

	case "DescribePipe":
		name := strings.TrimPrefix(path, "/v1/pipes/")
		name, _ = url.PathUnescape(name)
		p, err := s.store.Get(ctx, sid, acct, reg, name)
		if errors.Is(err, ErrNotFound) {
			writePipesErr(w, http.StatusNotFound, "NotFoundException", fmt.Sprintf("Pipe %s not found", name))
			return true
		}
		if err != nil {
			writePipesErr(w, http.StatusInternalServerError, "InternalException", err.Error())
			return true
		}
		writePipesJSON(w, http.StatusOK, p)
		return true

	case "UpdatePipe":
		name := strings.TrimPrefix(path, "/v1/pipes/")
		name, _ = url.PathUnescape(name)
		p, err := s.store.Get(ctx, sid, acct, reg, name)
		if errors.Is(err, ErrNotFound) {
			writePipesErr(w, http.StatusNotFound, "NotFoundException", fmt.Sprintf("Pipe %s not found", name))
			return true
		}
		if err != nil {
			writePipesErr(w, http.StatusInternalServerError, "InternalException", err.Error())
			return true
		}
		var req struct {
			Description          *string        `json:"Description"`
			DesiredState         *string        `json:"DesiredState"`
			RoleArn              *string        `json:"RoleArn"`
			SourceParameters     map[string]any `json:"SourceParameters"`
			Enrichment           *string        `json:"Enrichment"`
			EnrichmentParameters map[string]any `json:"EnrichmentParameters"`
			Target               *string        `json:"Target"`
			TargetParameters     map[string]any `json:"TargetParameters"`
		}
		if err := json.Unmarshal(parsed.RawBody, &req); err != nil {
			writePipesErr(w, http.StatusBadRequest, "ValidationException", err.Error())
			return true
		}
		if req.Description != nil {
			p.Description = *req.Description
		}
		if req.DesiredState != nil && *req.DesiredState != "" {
			p.DesiredState = strings.ToUpper(*req.DesiredState)
			p.CurrentState = p.DesiredState
		}
		if req.RoleArn != nil {
			p.RoleArn = *req.RoleArn
		}
		if req.SourceParameters != nil {
			p.SourceParameters = req.SourceParameters
		}
		if req.Enrichment != nil {
			p.Enrichment = *req.Enrichment
		}
		if req.EnrichmentParameters != nil {
			p.EnrichmentParameters = req.EnrichmentParameters
		}
		if req.Target != nil && *req.Target != "" {
			p.Target = *req.Target
		}
		if req.TargetParameters != nil {
			p.TargetParameters = req.TargetParameters
		}
		p.LastModifiedTime = float64(time.Now().UTC().UnixNano()) / 1e9
		if err := s.store.Put(ctx, p); err != nil {
			writePipesErr(w, http.StatusInternalServerError, "InternalException", err.Error())
			return true
		}
		writePipesJSON(w, http.StatusOK, map[string]any{
			"Arn":              p.Arn,
			"Name":             p.Name,
			"DesiredState":     p.DesiredState,
			"CurrentState":     p.CurrentState,
			"CreationTime":     p.CreationTime,
			"LastModifiedTime": p.LastModifiedTime,
		})
		return true

	case "DeletePipe":
		name := strings.TrimPrefix(path, "/v1/pipes/")
		name, _ = url.PathUnescape(name)
		p, err := s.store.Get(ctx, sid, acct, reg, name)
		if errors.Is(err, ErrNotFound) {
			writePipesErr(w, http.StatusNotFound, "NotFoundException", fmt.Sprintf("Pipe %s not found", name))
			return true
		}
		if err != nil {
			writePipesErr(w, http.StatusInternalServerError, "InternalException", err.Error())
			return true
		}
		if err := s.store.Delete(ctx, sid, acct, reg, name); err != nil {
			writePipesErr(w, http.StatusInternalServerError, "InternalException", err.Error())
			return true
		}
		writePipesJSON(w, http.StatusOK, map[string]any{
			"Arn":              p.Arn,
			"Name":             p.Name,
			"DesiredState":     "DELETED",
			"CurrentState":     "DELETING",
			"CreationTime":     p.CreationTime,
			"LastModifiedTime": float64(time.Now().UTC().UnixNano()) / 1e9,
		})
		return true

	case "StartPipe", "StopPipe":
		rest := strings.TrimPrefix(path, "/v1/pipes/")
		name, _, _ := strings.Cut(rest, "/")
		name, _ = url.PathUnescape(name)
		p, err := s.store.Get(ctx, sid, acct, reg, name)
		if errors.Is(err, ErrNotFound) {
			writePipesErr(w, http.StatusNotFound, "NotFoundException", fmt.Sprintf("Pipe %s not found", name))
			return true
		}
		if err != nil {
			writePipesErr(w, http.StatusInternalServerError, "InternalException", err.Error())
			return true
		}
		newState := "RUNNING"
		if parsed.Operation == "StopPipe" {
			newState = "STOPPED"
		}
		p.DesiredState = newState
		p.CurrentState = newState
		p.LastModifiedTime = float64(time.Now().UTC().UnixNano()) / 1e9
		if err := s.store.Put(ctx, p); err != nil {
			writePipesErr(w, http.StatusInternalServerError, "InternalException", err.Error())
			return true
		}
		writePipesJSON(w, http.StatusOK, map[string]any{
			"Arn":              p.Arn,
			"Name":             p.Name,
			"DesiredState":     p.DesiredState,
			"CurrentState":     p.CurrentState,
			"CreationTime":     p.CreationTime,
			"LastModifiedTime": p.LastModifiedTime,
		})
		return true

	case "ListTagsForResource":
		resARN, _ := url.PathUnescape(strings.TrimPrefix(path, "/tags/"))
		p, err := s.store.GetByARN(ctx, sid, resARN)
		if err != nil {
			writePipesErr(w, http.StatusNotFound, "NotFoundException", "Resource not found")
			return true
		}
		tags := p.Tags
		if tags == nil {
			tags = map[string]string{}
		}
		writePipesJSON(w, http.StatusOK, map[string]any{"tags": tags})
		return true

	case "TagResource":
		resARN, _ := url.PathUnescape(strings.TrimPrefix(path, "/tags/"))
		p, err := s.store.GetByARN(ctx, sid, resARN)
		if err != nil {
			writePipesErr(w, http.StatusNotFound, "NotFoundException", "Resource not found")
			return true
		}
		var req struct {
			Tags map[string]string `json:"tags"`
		}
		if err := json.Unmarshal(parsed.RawBody, &req); err != nil {
			writePipesErr(w, http.StatusBadRequest, "ValidationException", err.Error())
			return true
		}
		if p.Tags == nil {
			p.Tags = map[string]string{}
		}
		for k, v := range req.Tags {
			p.Tags[k] = v
		}
		_ = s.store.Put(ctx, p)
		writePipesJSON(w, http.StatusOK, map[string]any{})
		return true

	case "UntagResource":
		resARN, _ := url.PathUnescape(strings.TrimPrefix(path, "/tags/"))
		p, err := s.store.GetByARN(ctx, sid, resARN)
		if err != nil {
			writePipesErr(w, http.StatusNotFound, "NotFoundException", "Resource not found")
			return true
		}
		for _, k := range r.URL.Query()["tagKeys"] {
			delete(p.Tags, k)
		}
		_ = s.store.Put(ctx, p)
		writePipesJSON(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}
