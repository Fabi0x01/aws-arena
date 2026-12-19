package arena

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
)

func NewAPIHandler(sm *SessionManager, scenarios []ScenarioEnvelope, runner *Runner) http.Handler {
	mux := http.NewServeMux()
	byID := make(map[string]ScenarioEnvelope, len(scenarios))
	for _, sc := range scenarios {
		byID[sc.ID] = sc
	}

	mux.HandleFunc("GET /api/arena/scenarios", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"scenarios": scenarios})
	})

	mux.HandleFunc("GET /api/arena/sessions/current", func(w http.ResponseWriter, _ *http.Request) {
		sess := sm.Active()
		if sess == nil {
			writeJSON(w, http.StatusOK, map[string]any{"session": nil})
			return
		}
		var sc *ScenarioEnvelope
		if s, ok := byID[sess.ScenarioID]; ok {
			cp := s
			sc = &cp
		}
		cliEnv := fmt.Sprintf("export AWS_ENDPOINT_URL=%s AWS_DEFAULT_REGION=%s", sess.GatewayURL, sess.Regions[0])
		if runner != nil && runner.OnSessionStarted != nil {
			cliEnv = runner.OnSessionStarted(sess)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"session":  sess,
			"scenario": sc,
			"cli_env":  cliEnv,
		})
	})

	mux.HandleFunc("POST /api/arena/sessions", func(w http.ResponseWriter, r *http.Request) {
		var req StartSessionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if req.ScenarioID != "" {
			if sc, ok := byID[req.ScenarioID]; ok {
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
		if req.ScenarioID != "" && runner != nil && runner.Exec != nil {
			if sc, ok := byID[req.ScenarioID]; ok && len(sc.SetupSteps) > 0 {
				vars, runErr := RunSteps(r.Context(), sc.SetupSteps, runner.Exec)
				runner.SetVars(vars)
				if runErr != nil {
					log.Printf("scenario %s setup error: %v", req.ScenarioID, runErr)
					_ = sm.StopSession(r.Context())
					writeJSON(w, http.StatusInternalServerError, map[string]string{"error": runErr.Error()})
					return
				}
			}
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"session": sess,
			"cli_env": cliEnv,
		})
	})

	mux.HandleFunc("DELETE /api/arena/sessions/current", func(w http.ResponseWriter, r *http.Request) {
		if err := sm.StopSession(r.Context()); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "stopped"})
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
			case ev := <-ch:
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
		sc, ok := byID[sess.ScenarioID]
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
		checks := make([]CheckSpec, len(sc.Checks))
		for i, c := range sc.Checks {
			c.Params = substituteMap(c.Params, vars)
			checks[i] = c
		}
		results := EvaluateChecks(r.Context(), checks, deps)
		allPassed := len(results) > 0
		for _, res := range results {
			if res.Status != "PASS" {
				allPassed = false
				break
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": results, "all_passed": allPassed})
	})

	mux.HandleFunc("GET /api/arena/sessions/current/hints/", func(w http.ResponseWriter, r *http.Request) {
		sess := sm.Active()
		if sess == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "no active session"})
			return
		}
		sc, ok := byID[sess.ScenarioID]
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

	return mux
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
