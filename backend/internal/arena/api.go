package arena

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/localguard"
	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
	"github.com/Fabi0x01/aws-arena/backend/internal/study"
	"gopkg.in/yaml.v3"
)

type APIOptions struct {
	Registry    *registry.Registry
	CustomStore *CustomScenarioStore
	Progress    *ProgressStore
	Study       *study.Service
	LLMFactory  func(StudioGenerateRequest) (LLMProvider, error)
	CLIEnv      func(*Session) string
}

func NewAPIHandler(sm *SessionManager, scenarios []ScenarioEnvelope, runner *Runner) http.Handler {
	return NewAPIHandlerWithOptions(sm, scenarios, runner, APIOptions{})
}

func NewAPIHandlerWithOptions(sm *SessionManager, scenarios []ScenarioEnvelope, runner *Runner, opts APIOptions) http.Handler {
	mux := http.NewServeMux()
	curatedByID := make(map[string]ScenarioEnvelope, len(scenarios))
	for i := range scenarios {
		NormalizeScenarioDefaults(&scenarios[i], "curated")
		curatedByID[scenarios[i].ID] = scenarios[i]
	}

	resolveScenario := func(r *http.Request, id string) (ScenarioEnvelope, bool) {
		if sc, ok := curatedByID[id]; ok {
			return sc, true
		}
		if opts.CustomStore != nil {
			if rec, err := opts.CustomStore.Get(r.Context(), id); err == nil && rec != nil {
				return rec.Envelope, true
			}
		}
		return ScenarioEnvelope{}, false
	}

	allScenarios := func(r *http.Request) []ScenarioEnvelope {
		out := make([]ScenarioEnvelope, len(scenarios))
		copy(out, scenarios)
		if opts.CustomStore != nil {
			if custom, err := opts.CustomStore.List(r.Context()); err == nil {
				for _, rec := range custom {
					out = append(out, rec.Envelope)
				}
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		return out
	}

	mux.HandleFunc("GET /api/arena/scenarios", func(w http.ResponseWriter, r *http.Request) {
		list := allScenarios(r)
		solvedIDs := []string{}
		if opts.Progress != nil {
			if prog, err := opts.Progress.Summary(r.Context()); err == nil {
				for id, p := range prog {
					if p.Solved {
						solvedIDs = append(solvedIDs, id)
					}
				}
				sort.Strings(solvedIDs)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"scenarios": list, "solved_ids": solvedIDs})
	})

	mux.HandleFunc("GET /api/arena/registry", func(w http.ResponseWriter, _ *http.Request) {
		type svcSummary struct {
			ID          string   `json:"id"`
			DisplayName string   `json:"display_name"`
			Protocol    string   `json:"protocol"`
			Tier        string   `json:"tier"`
			Operations  []string `json:"operations"`
		}
		var out []svcSummary
		if opts.Registry != nil {
			for _, svc := range opts.Registry.Services() {
				ops := make([]string, 0, len(svc.Operations))
				for _, op := range svc.Operations {
					ops = append(ops, op.Name)
				}
				out = append(out, svcSummary{
					ID: svc.ID, DisplayName: svc.DisplayName, Protocol: svc.Protocol, Tier: string(svc.Tier), Operations: ops,
				})
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"services":         out,
			"terraform_binary": DetectTerraformBin(),
		})
	})

	mux.HandleFunc("GET /api/arena/progress", func(w http.ResponseWriter, r *http.Request) {
		prog := map[string]ScenarioProgress{}
		if opts.Progress != nil {
			if p, err := opts.Progress.Summary(r.Context()); err == nil {
				prog = p
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"progress": prog})
	})

	resolveCLIEnv := func(sess *Session) string {
		if opts.CLIEnv != nil {
			return opts.CLIEnv(sess)
		}
		if runner != nil && runner.OnSessionStarted != nil {
			return runner.OnSessionStarted(sess)
		}
		reg := ""
		if len(sess.Regions) > 0 {
			reg = sess.Regions[0]
		}
		return fmt.Sprintf("export AWS_ENDPOINT_URL=%s AWS_DEFAULT_REGION=%s", sess.GatewayURL, reg)
	}

	mux.HandleFunc("GET /api/arena/sessions/current", func(w http.ResponseWriter, r *http.Request) {
		sess := sm.Active()
		if sess == nil {
			writeJSON(w, http.StatusOK, map[string]any{"session": nil})
			return
		}
		var sc *ScenarioEnvelope
		if s, ok := resolveScenario(r, sess.ScenarioID); ok {
			cp := s
			sc = &cp
		}
		cliEnv := resolveCLIEnv(sess)
		writeJSON(w, http.StatusOK, map[string]any{
			"session":  sess,
			"scenario": sc,
			"cli_env":  cliEnv,
		})
	})

	mux.HandleFunc("GET /api/arena/sessions/persistent", func(w http.ResponseWriter, r *http.Request) {
		list, err := sm.ListPersistentSessions(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"sessions": list})
	})

	mux.HandleFunc("POST /api/arena/sessions", func(w http.ResponseWriter, r *http.Request) {
		var req StartSessionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		var foundSc *ScenarioEnvelope
		if req.ScenarioID != "" {
			if sc, ok := resolveScenario(r, req.ScenarioID); ok {
				cp := sc
				foundSc = &cp
				if len(req.Regions) == 0 {
					req.Regions = sc.Regions
				}
				if req.StartingPrincipalARN == "" {
					req.StartingPrincipalARN = sc.StartingPrincipal
				}
				if !req.AirGapped {
					req.AirGapped = sc.AirGapped
				}
			}
		}
		if IsProveOutRunning() {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "cannot start session while Live Prove-Out is running"})
			return
		}
		sess, err := sm.StartSession(r.Context(), req)
		if errors.Is(err, ErrSessionActive) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		cliEnv := fmt.Sprintf("export AWS_ENDPOINT_URL=%s AWS_DEFAULT_REGION=%s", sess.GatewayURL, sess.Regions[0])
		if runner != nil && runner.OnSessionStarted != nil {
			cliEnv = runner.OnSessionStarted(sess)
		}
		if foundSc != nil && runner != nil {
			var vars map[string]string
			var runErr error
			if foundSc.SetupDriver == "terraform" {
				ak, sk := parseCLIEnvCreds(cliEnv)
				vars, runErr = RunTerraformSetup(r.Context(), foundSc.TerraformHCL, sess.GatewayURL, sess.Regions[0], ak, sk)
			} else if runner.Exec != nil && len(foundSc.SetupSteps) > 0 {
				vars, runErr = RunSteps(r.Context(), foundSc.SetupSteps, runner.Exec)
			}
			runner.SetVars(vars)
			if runErr != nil {
				log.Printf("scenario %s setup error: %v", req.ScenarioID, runErr)
				cleanCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()
				_ = sm.StopSessionIfID(cleanCtx, sess.ID)
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": runErr.Error()})
				return
			}
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"session": sess,
			"cli_env": cliEnv,
		})
	})

	mux.HandleFunc("DELETE /api/arena/sessions/current", func(w http.ResponseWriter, r *http.Request) {
		allowPersistent := r.URL.Query().Get("force") == "true"
		if err := sm.StopSessionChecked(r.Context(), allowPersistent); err != nil {
			if errors.Is(err, ErrNotPersistent) {
				writeJSON(w, http.StatusConflict, map[string]string{
					"error": "active session is persistent; pause it or destroy via /api/arena/sessions/{id} (or pass ?force=true)",
				})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "stopped"})
	})

	mux.HandleFunc("POST /api/arena/sessions/current/pause", func(w http.ResponseWriter, r *http.Request) {
		sess, err := sm.PauseActiveSession(r.Context())
		if errors.Is(err, ErrNoActiveSession) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		if errors.Is(err, ErrNotPersistent) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"session": sess})
	})

	mux.HandleFunc("POST /api/arena/sessions/{id}/resume", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		if id == "" || id == "current" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid session id"})
			return
		}
		var req struct {
			Replace bool `json:"replace"`
		}
		if r.Body != nil {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
		}
		if IsProveOutRunning() {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "cannot resume session while Live Prove-Out is running"})
			return
		}
		sess, warnings, err := sm.ResumeSession(r.Context(), id, req.Replace)
		if errors.Is(err, ErrSessionNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		if errors.Is(err, ErrNotPersistent) || errors.Is(err, ErrSessionNotPaused) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if errors.Is(err, ErrSessionActive) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"session":  sess,
			"cli_env":  resolveCLIEnv(sess),
			"warnings": warnings,
		})
	})

	mux.HandleFunc("DELETE /api/arena/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		if id == "" || id == "current" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid session id"})
			return
		}
		if err := sm.DestroySavedSession(r.Context(), id); err != nil {
			if errors.Is(err, ErrSessionNotFound) {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "destroyed"})
	})

	mux.HandleFunc("GET /api/arena/sessions/{id}/snapshots", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		list, err := sm.ListSnapshots(r.Context(), id)
		if errors.Is(err, ErrSessionNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"snapshots": list})
	})

	mux.HandleFunc("POST /api/arena/sessions/{id}/snapshots", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		var req struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		meta, err := sm.CreateSnapshot(r.Context(), id, req.Name, req.Description)
		if errors.Is(err, ErrSessionNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		if errors.Is(err, ErrNotPersistent) || errors.Is(err, ErrInvalidSnapshot) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"snapshot": meta})
	})

	mux.HandleFunc("POST /api/arena/sessions/{id}/snapshots/{snapId}/restore", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		snapID := strings.TrimSpace(r.PathValue("snapId"))
		res, err := sm.RestoreSnapshot(r.Context(), id, snapID)
		if errors.Is(err, ErrSessionNotFound) || errors.Is(err, ErrSnapshotNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		if errors.Is(err, ErrNotPersistent) || errors.Is(err, ErrInvalidSnapshot) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("DELETE /api/arena/sessions/{id}/snapshots/{snapId}", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		snapID := strings.TrimSpace(r.PathValue("snapId"))
		err := sm.DeleteSnapshot(r.Context(), id, snapID)
		if errors.Is(err, ErrSnapshotNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	})

	mux.HandleFunc("GET /api/arena/sessions/events", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		ch, unsub := sm.Subscribe()
		defer unsub()
		for {
			select {
			case <-r.Context().Done():
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				b, _ := json.Marshal(ev)
				_, _ = fmt.Fprintf(w, "data: %s\n\n", string(b))
				flusher.Flush()
			}
		}
	})

	mux.HandleFunc("POST /api/arena/sessions/current/check", func(w http.ResponseWriter, r *http.Request) {
		sess := sm.Active()
		if sess == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "no active session"})
			return
		}
		sc, ok := resolveScenario(r, sess.ScenarioID)
		if !ok {
			writeJSON(w, http.StatusOK, map[string]any{"results": []CheckResult{}, "all_passed": true})
			return
		}
		var deps CheckDeps
		var vars map[string]string
		if runner != nil {
			deps = runner.Deps
			vars = runner.GetVars()
		}
		checks := substituteCheckSpecs(sc.Checks, vars)
		results := EvaluateChecks(r.Context(), checks, deps)
		allPassed := allChecksPassed(results)
		if opts.Progress != nil {
			_ = opts.Progress.RecordCheck(r.Context(), sess.ID, sc.ID, results, allPassed)
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": results, "all_passed": allPassed})
	})

	mux.HandleFunc("GET /api/arena/sessions/current/hints/", func(w http.ResponseWriter, r *http.Request) {
		sess := sm.Active()
		if sess == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "no active session"})
			return
		}
		sc, ok := resolveScenario(r, sess.ScenarioID)
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "scenario not found"})
			return
		}
		idxStr := strings.TrimPrefix(r.URL.Path, "/api/arena/sessions/current/hints/")
		idx, err := strconv.Atoi(idxStr)
		if err != nil || idx < 0 || idx >= len(sc.Hints) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "hint not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"index": idx, "hint": sc.Hints[idx], "total": len(sc.Hints)})
	})

	// --- AI Scenario Studio & Live Prove-Out ---
	mux.HandleFunc("POST /api/arena/studio/generate", func(w http.ResponseWriter, r *http.Request) {
		var req StudioGenerateRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		factory := opts.LLMFactory
		if factory == nil {
			factory = NewLLMProvider
		}
		provider, err := factory(req)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		resp, err := GenerateAndValidateScenario(r.Context(), provider, opts.Registry, sm, runner, req)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})

	mux.HandleFunc("POST /api/arena/studio/proveout", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			YAMLText string `json:"yaml_text"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		env, err := ParseScenarioYAML([]byte(req.YAMLText), "custom")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, ProveOutReport{ValidStatic: false, ValidationErrors: []string{err.Error()}, Error: err.Error()})
			return
		}
		rep := ProveOutScenario(r.Context(), sm, runner, opts.Registry, env)
		recordProveOutCache(req.YAMLText, rep)
		status := http.StatusOK
		if rep.Error == ErrSessionActive.Error() {
			status = http.StatusConflict
		}
		writeJSON(w, status, rep)
	})

	mux.HandleFunc("POST /api/arena/studio/scenarios", func(w http.ResponseWriter, r *http.Request) {
		if opts.CustomStore == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "custom scenario store unavailable"})
			return
		}
		var req struct {
			YAMLText string          `json:"yaml_text"`
			Source   string          `json:"source,omitempty"`
			ProveOut *ProveOutReport `json:"proveout_report,omitempty"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		src := req.Source
		if src != "ai-studio" && src != "custom" {
			src = "custom"
		}
		env, err := ParseScenarioYAML([]byte(req.YAMLText), src)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if _, isCurated := curatedByID[env.ID]; isCurated {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "cannot overwrite curated scenario " + env.ID})
			return
		}
		if errs := ValidateScenarioEnvelope(env, opts.Registry); len(errs) > 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": strings.Join(errs, "; "), "validation_errors": errs})
			return
		}
		// Never blindly trust client-supplied proveout_report; bind only to server-verified SHA-256 of yaml_text.
		var serverRep *ProveOutReport
		if cached, ok := lookupProveOutCache(req.YAMLText); ok {
			serverRep = cached
		}
		if err := opts.CustomStore.Save(r.Context(), src, req.YAMLText, env, serverRep); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"scenario": env})
	})

	mux.HandleFunc("DELETE /api/arena/studio/scenarios/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if _, isCurated := curatedByID[id]; isCurated {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "cannot delete curated scenario"})
			return
		}
		if opts.CustomStore == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "custom scenario store unavailable"})
			return
		}
		if err := opts.CustomStore.Delete(r.Context(), id); err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	})

	// --- Scenario Pack Import / Export ---
	mux.HandleFunc("GET /api/arena/packs/export", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		format := strings.ToLower(strings.TrimSpace(q.Get("format")))
		if format == "" {
			format = "json"
		}
		if format != "json" && format != "yaml" && format != "yml" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "format must be json or yaml"})
			return
		}
		scope := strings.ToLower(strings.TrimSpace(q.Get("scope")))
		if scope == "" {
			scope = "custom"
		}
		if scope != "custom" && scope != "curated" && scope != "all" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "scope must be custom, curated, or all"})
			return
		}
		track := strings.TrimSpace(q.Get("track"))
		var ids []string
		if rawIDs := strings.TrimSpace(q.Get("ids")); rawIDs != "" {
			ids = strings.Split(rawIDs, ",")
		}
		var customEnvs []ScenarioEnvelope
		if opts.CustomStore != nil && (scope == "custom" || scope == "all") {
			recs, err := opts.CustomStore.List(r.Context())
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed loading custom scenarios: " + err.Error()})
				return
			}
			for _, rec := range recs {
				env := rec.Envelope
				env.RawYAML = rec.YAMLText
				customEnvs = append(customEnvs, env)
			}
		}
		pack := BuildScenarioPack(scenarios, customEnvs, scope, track, ids)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if format == "yaml" || format == "yml" {
			b, err := yaml.Marshal(pack)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			w.Header().Set("Content-Type", "application/x-yaml; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="aws-arena-pack.yaml"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(b)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="aws-arena-pack.json"`)
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(pack)
	})

	mux.HandleFunc("POST /api/arena/packs/import", func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
		if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "pack payload exceeds 4 MiB limit"})
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "request body unreadable: " + err.Error()})
			return
		}
		var rawObj map[string]json.RawMessage
		var pack ScenarioPack
		overwrite := false
		dryRun := false
		ct := strings.ToLower(r.Header.Get("Content-Type"))
		trimmed := strings.TrimSpace(string(rawBody))
		if strings.HasPrefix(trimmed, "{") && json.Unmarshal(rawBody, &rawObj) == nil {
			_, hasContent := rawObj["content"]
			_, hasScenarios := rawObj["scenarios"]
			if hasContent && !hasScenarios {
				var envelopeReq struct {
					Format    string `json:"format"`
					Content   string `json:"content"`
					Overwrite bool   `json:"overwrite"`
					DryRun    bool   `json:"dry_run"`
				}
				if err := json.Unmarshal(rawBody, &envelopeReq); err != nil {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid import envelope JSON: " + err.Error()})
					return
				}
				if strings.TrimSpace(envelopeReq.Content) == "" {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "pack content is empty"})
					return
				}
				overwrite = envelopeReq.Overwrite
				dryRun = envelopeReq.DryRun
				pack, err = ParseScenarioPack([]byte(envelopeReq.Content), envelopeReq.Format)
			} else {
				pack, err = ParseScenarioPack(rawBody, "json")
			}
		} else {
			hint := ""
			if strings.Contains(ct, "yaml") {
				hint = "yaml"
			} else if strings.Contains(ct, "json") {
				hint = "json"
			}
			pack, err = ParseScenarioPack(rawBody, hint)
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if !dryRun && opts.CustomStore == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "custom scenario store unavailable"})
			return
		}
		res, err := ImportScenarioPack(r.Context(), pack, PackImportOptions{
			Registry:    opts.Registry,
			CuratedByID: curatedByID,
			CustomStore: opts.CustomStore,
			Overwrite:   overwrite,
			DryRun:      dryRun,
		})
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		status := http.StatusCreated
		switch {
		case dryRun:
			status = http.StatusOK
		case len(res.Imported) > 0 && len(res.Errors) > 0:
			status = http.StatusMultiStatus
		case len(res.Imported) > 0:
			status = http.StatusCreated
		case len(res.Errors) > 0:
			status = http.StatusBadRequest
		case len(res.Skipped) > 0:
			status = http.StatusConflict
		}
		writeJSON(w, status, res)
	})

	if opts.Study != nil {
		opts.Study.RegisterRoutes(mux)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !localguard.CheckPortalAPI(w, r) {
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
