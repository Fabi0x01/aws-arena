package appconfig

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/extraservices"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindApp      = "appconfig_app"
	kindEnv      = "appconfig_env"
	kindProfile  = "appconfig_profile"
	kindVersion  = "appconfig_hosted_version"
	kindStrategy = "appconfig_strategy"
	kindDeploy   = "appconfig_deployment"
	kindSession  = "appconfig_data_session"
)

type Application struct {
	ID          string `json:"Id"`
	Name        string `json:"Name"`
	Description string `json:"Description,omitempty"`
}

type Environment struct {
	ID            string `json:"Id"`
	ApplicationID string `json:"ApplicationId"`
	Name          string `json:"Name"`
	Description   string `json:"Description,omitempty"`
	State         string `json:"State"`
}

type ConfigurationProfile struct {
	ID            string `json:"Id"`
	ApplicationID string `json:"ApplicationId"`
	Name          string `json:"Name"`
	Description   string `json:"Description,omitempty"`
	LocationURI   string `json:"LocationUri"`
	Type          string `json:"Type"`
}

type HostedVersion struct {
	ApplicationID          string `json:"ApplicationId"`
	ConfigurationProfileID string `json:"ConfigurationProfileId"`
	VersionNumber          int    `json:"VersionNumber"`
	Description            string `json:"Description,omitempty"`
	ContentType            string `json:"ContentType"`
	Content                string `json:"_content"`
	CreatedAt              string `json:"CreatedAt"`
}

type DeploymentStrategy struct {
	ID                           string  `json:"Id"`
	Name                         string  `json:"Name"`
	Description                  string  `json:"Description,omitempty"`
	DeploymentDurationInMinutes  int     `json:"DeploymentDurationInMinutes"`
	GrowthFactor                 float64 `json:"GrowthFactor"`
	GrowthType                   string  `json:"GrowthType"`
	FinalBakeTimeInMinutes       int     `json:"FinalBakeTimeInMinutes"`
	ReplicateTo                  string  `json:"ReplicateTo"`
}

type Deployment struct {
	ApplicationID          string  `json:"ApplicationId"`
	EnvironmentID          string  `json:"EnvironmentId"`
	DeploymentStrategyID   string  `json:"DeploymentStrategyId"`
	ConfigurationProfileID string  `json:"ConfigurationProfileId"`
	ConfigurationVersion   string  `json:"ConfigurationVersion"`
	ConfigurationName      string  `json:"ConfigurationName,omitempty"`
	PreviousVersion        string  `json:"_previousVersion,omitempty"`
	DeploymentNumber       int     `json:"DeploymentNumber"`
	State                  string  `json:"State"`
	PercentageComplete     float64 `json:"PercentageComplete"`
	Description            string  `json:"Description,omitempty"`
	StartedAt              string  `json:"StartedAt"`
	CompletedAt            string  `json:"CompletedAt,omitempty"`
}

type DataSession struct {
	Token           string `json:"token"`
	ApplicationID   string `json:"appId"`
	EnvironmentID   string `json:"envId"`
	ProfileID       string `json:"profileId"`
	LastSentVersion string `json:"lastSentVersion,omitempty"`
}

type Service struct {
	store *extraservices.Store
}

func NewService(d *db.Store) *Service {
	return &Service{store: extraservices.NewStore(d)}
}

func shortID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, errType, msg string) {
	w.Header().Set("x-amzn-ErrorType", errType)
	writeJSON(w, code, map[string]string{"Message": msg})
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.store == nil {
		return false
	}
	if p.Service == "appconfigdata" {
		return s.handleData(w, r, p, caller)
	}
	if p.Service != "appconfig" {
		return false
	}
	return s.handleControl(w, r, p, caller)
}

func (s *Service) seedStrategies(ctx context.Context, sid, acct, reg string) []DeploymentStrategy {
	existing, _ := extraservices.ListTyped[DeploymentStrategy](ctx, s.store, sid, acct, reg, kindStrategy)
	if len(existing) > 0 {
		return existing
	}
	builtIn := []DeploymentStrategy{
		{
			ID:                          "AppConfig.AllAtOnce",
			Name:                        "AppConfig.AllAtOnce",
			Description:                 "Instant deployment without baking time.",
			DeploymentDurationInMinutes: 0,
			GrowthFactor:                100,
			GrowthType:                  "LINEAR",
			FinalBakeTimeInMinutes:      0,
			ReplicateTo:                 "NONE",
		},
		{
			ID:                          "AppConfig.Linear50PercentEvery30Seconds",
			Name:                        "AppConfig.Linear50PercentEvery30Seconds",
			Description:                 "Linear 50% every 30 seconds.",
			DeploymentDurationInMinutes: 1,
			GrowthFactor:                50,
			GrowthType:                  "LINEAR",
			FinalBakeTimeInMinutes:      0,
			ReplicateTo:                 "NONE",
		},
	}
	for _, st := range builtIn {
		_ = s.store.Put(ctx, sid, acct, reg, kindStrategy, st.ID, st)
	}
	return builtIn
}

func (s *Service) handleControl(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	ctx, sid, acct, reg := r.Context(), c.SessionID, c.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")

	switch p.Operation {
	case "ListApplications":
		items, _ := extraservices.ListTyped[Application](ctx, s.store, sid, acct, reg, kindApp)
		writeJSON(w, http.StatusOK, map[string]any{"Items": items})
		return true

	case "CreateApplication":
		var req struct {
			Name        string `json:"Name"`
			Description string `json:"Description"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if strings.TrimSpace(req.Name) == "" {
			writeErr(w, http.StatusBadRequest, "BadRequestException", "Name is required")
			return true
		}
		app := Application{ID: shortID(4), Name: strings.TrimSpace(req.Name), Description: req.Description}
		_ = s.store.Put(ctx, sid, acct, reg, kindApp, app.ID, app)
		writeJSON(w, http.StatusCreated, app)
		return true

	case "GetApplication":
		if len(parts) < 2 {
			writeErr(w, http.StatusBadRequest, "BadRequestException", "app id missing")
			return true
		}
		var app Application
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindApp, parts[1], &app); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Application not found")
			return true
		}
		writeJSON(w, http.StatusOK, app)
		return true

	case "UpdateApplication":
		var app Application
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindApp, parts[1], &app); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Application not found")
			return true
		}
		var req struct {
			Name        string `json:"Name"`
			Description string `json:"Description"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.Name != "" {
			app.Name = req.Name
		}
		if req.Description != "" {
			app.Description = req.Description
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindApp, app.ID, app)
		writeJSON(w, http.StatusOK, app)
		return true

	case "DeleteApplication":
		_ = s.store.Delete(ctx, sid, acct, reg, kindApp, parts[1])
		w.WriteHeader(http.StatusNoContent)
		return true

	case "ListEnvironments":
		appID := parts[1]
		all, _ := extraservices.ListTyped[Environment](ctx, s.store, sid, acct, reg, kindEnv)
		out := make([]Environment, 0)
		for _, e := range all {
			if e.ApplicationID == appID {
				out = append(out, e)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"Items": out})
		return true

	case "CreateEnvironment":
		appID := parts[1]
		var req struct {
			Name        string `json:"Name"`
			Description string `json:"Description"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if strings.TrimSpace(req.Name) == "" {
			writeErr(w, http.StatusBadRequest, "BadRequestException", "Name is required")
			return true
		}
		env := Environment{ID: shortID(4), ApplicationID: appID, Name: strings.TrimSpace(req.Name), Description: req.Description, State: "READY_FOR_DEPLOYMENT"}
		_ = s.store.Put(ctx, sid, acct, reg, kindEnv, appID+"|"+env.ID, env)
		writeJSON(w, http.StatusCreated, env)
		return true

	case "GetEnvironment":
		var env Environment
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindEnv, parts[1]+"|"+parts[3], &env); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Environment not found")
			return true
		}
		writeJSON(w, http.StatusOK, env)
		return true

	case "UpdateEnvironment":
		var env Environment
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindEnv, parts[1]+"|"+parts[3], &env); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Environment not found")
			return true
		}
		var req struct {
			Name        string `json:"Name"`
			Description string `json:"Description"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.Name != "" {
			env.Name = req.Name
		}
		if req.Description != "" {
			env.Description = req.Description
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindEnv, parts[1]+"|"+parts[3], env)
		writeJSON(w, http.StatusOK, env)
		return true

	case "DeleteEnvironment":
		_ = s.store.Delete(ctx, sid, acct, reg, kindEnv, parts[1]+"|"+parts[3])
		w.WriteHeader(http.StatusNoContent)
		return true

	case "ListConfigurationProfiles":
		appID := parts[1]
		all, _ := extraservices.ListTyped[ConfigurationProfile](ctx, s.store, sid, acct, reg, kindProfile)
		out := make([]ConfigurationProfile, 0)
		for _, pr := range all {
			if pr.ApplicationID == appID {
				out = append(out, pr)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"Items": out})
		return true

	case "CreateConfigurationProfile":
		appID := parts[1]
		var req struct {
			Name        string `json:"Name"`
			Description string `json:"Description"`
			LocationURI string `json:"LocationUri"`
			Type        string `json:"Type"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if strings.TrimSpace(req.Name) == "" {
			writeErr(w, http.StatusBadRequest, "BadRequestException", "Name is required")
			return true
		}
		loc := req.LocationURI
		if loc == "" {
			loc = "hosted"
		}
		tp := req.Type
		if tp == "" {
			tp = "AWS.Freeform"
		}
		pr := ConfigurationProfile{ID: shortID(4), ApplicationID: appID, Name: strings.TrimSpace(req.Name), Description: req.Description, LocationURI: loc, Type: tp}
		_ = s.store.Put(ctx, sid, acct, reg, kindProfile, appID+"|"+pr.ID, pr)
		writeJSON(w, http.StatusCreated, pr)
		return true

	case "GetConfigurationProfile":
		var pr ConfigurationProfile
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindProfile, parts[1]+"|"+parts[3], &pr); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Configuration profile not found")
			return true
		}
		writeJSON(w, http.StatusOK, pr)
		return true

	case "UpdateConfigurationProfile":
		var pr ConfigurationProfile
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindProfile, parts[1]+"|"+parts[3], &pr); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Configuration profile not found")
			return true
		}
		var req struct {
			Name        string `json:"Name"`
			Description string `json:"Description"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.Name != "" {
			pr.Name = req.Name
		}
		if req.Description != "" {
			pr.Description = req.Description
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindProfile, parts[1]+"|"+parts[3], pr)
		writeJSON(w, http.StatusOK, pr)
		return true

	case "DeleteConfigurationProfile":
		_ = s.store.Delete(ctx, sid, acct, reg, kindProfile, parts[1]+"|"+parts[3])
		w.WriteHeader(http.StatusNoContent)
		return true

	case "ListHostedConfigurationVersions":
		appID, profID := parts[1], parts[3]
		all, _ := extraservices.ListTyped[HostedVersion](ctx, s.store, sid, acct, reg, kindVersion)
		out := make([]map[string]any, 0)
		for _, v := range all {
			if v.ApplicationID == appID && v.ConfigurationProfileID == profID {
				out = append(out, map[string]any{
					"ApplicationId":          v.ApplicationID,
					"ConfigurationProfileId": v.ConfigurationProfileID,
					"VersionNumber":          v.VersionNumber,
					"Description":            v.Description,
					"ContentType":            v.ContentType,
				})
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i]["VersionNumber"].(int) > out[j]["VersionNumber"].(int) })
		writeJSON(w, http.StatusOK, map[string]any{"Items": out})
		return true

	case "CreateHostedConfigurationVersion":
		appID, profID := parts[1], parts[3]
		var pr ConfigurationProfile
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindProfile, appID+"|"+profID, &pr); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Configuration profile not found")
			return true
		}
		ct := r.Header.Get("Content-Type")
		if ct == "" {
			ct = "application/json"
		}
		if (strings.Contains(strings.ToLower(ct), "json") || pr.Type == "AWS.AppConfig.FeatureFlags") && len(p.RawBody) > 0 {
			var js any
			if err := json.Unmarshal(p.RawBody, &js); err != nil {
				writeErr(w, http.StatusBadRequest, "BadRequestException", "Invalid JSON configuration content: "+err.Error())
				return true
			}
		}
		all, _ := extraservices.ListTyped[HostedVersion](ctx, s.store, sid, acct, reg, kindVersion)
		nextVer := 1
		for _, v := range all {
			if v.ApplicationID == appID && v.ConfigurationProfileID == profID && v.VersionNumber >= nextVer {
				nextVer = v.VersionNumber + 1
			}
		}
		hv := HostedVersion{
			ApplicationID:          appID,
			ConfigurationProfileID: profID,
			VersionNumber:          nextVer,
			Description:            r.Header.Get("Description"),
			ContentType:            ct,
			Content:                string(p.RawBody),
			CreatedAt:              time.Now().UTC().Format(time.RFC3339),
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindVersion, fmt.Sprintf("%s|%s|%d", appID, profID, nextVer), hv)
		w.Header().Set("Application-Id", appID)
		w.Header().Set("Configuration-Profile-Id", profID)
		w.Header().Set("Version-Number", strconv.Itoa(nextVer))
		w.Header().Set("Content-Type", ct)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write(p.RawBody)
		return true

	case "GetHostedConfigurationVersion":
		appID, profID, ver := parts[1], parts[3], parts[5]
		var hv HostedVersion
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindVersion, fmt.Sprintf("%s|%s|%s", appID, profID, ver), &hv); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Hosted configuration version not found")
			return true
		}
		w.Header().Set("Application-Id", hv.ApplicationID)
		w.Header().Set("Configuration-Profile-Id", hv.ConfigurationProfileID)
		w.Header().Set("Version-Number", strconv.Itoa(hv.VersionNumber))
		w.Header().Set("Content-Type", hv.ContentType)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(hv.Content))
		return true

	case "DeleteHostedConfigurationVersion":
		_ = s.store.Delete(ctx, sid, acct, reg, kindVersion, fmt.Sprintf("%s|%s|%s", parts[1], parts[3], parts[5]))
		w.WriteHeader(http.StatusNoContent)
		return true

	case "ListDeploymentStrategies":
		items := s.seedStrategies(ctx, sid, acct, reg)
		writeJSON(w, http.StatusOK, map[string]any{"Items": items})
		return true

	case "CreateDeploymentStrategy":
		var req DeploymentStrategy
		_ = json.Unmarshal(p.RawBody, &req)
		if req.Name == "" {
			writeErr(w, http.StatusBadRequest, "BadRequestException", "Name is required")
			return true
		}
		req.ID = shortID(4)
		if req.GrowthType == "" {
			req.GrowthType = "LINEAR"
		}
		if req.ReplicateTo == "" {
			req.ReplicateTo = "NONE"
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindStrategy, req.ID, req)
		writeJSON(w, http.StatusCreated, req)
		return true

	case "GetDeploymentStrategy":
		s.seedStrategies(ctx, sid, acct, reg)
		var st DeploymentStrategy
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindStrategy, parts[1], &st); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Strategy not found")
			return true
		}
		writeJSON(w, http.StatusOK, st)
		return true

	case "UpdateDeploymentStrategy":
		var st DeploymentStrategy
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindStrategy, parts[1], &st); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Strategy not found")
			return true
		}
		var req struct {
			Description                 *string  `json:"Description"`
			DeploymentDurationInMinutes *int     `json:"DeploymentDurationInMinutes"`
			GrowthFactor                *float64 `json:"GrowthFactor"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.Description != nil {
			st.Description = *req.Description
		}
		if req.DeploymentDurationInMinutes != nil {
			st.DeploymentDurationInMinutes = *req.DeploymentDurationInMinutes
		}
		if req.GrowthFactor != nil {
			st.GrowthFactor = *req.GrowthFactor
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindStrategy, st.ID, st)
		writeJSON(w, http.StatusOK, st)
		return true

	case "DeleteDeploymentStrategy":
		_ = s.store.Delete(ctx, sid, acct, reg, kindStrategy, parts[1])
		w.WriteHeader(http.StatusNoContent)
		return true

	case "ListDeployments":
		appID, envID := parts[1], parts[3]
		all, _ := extraservices.ListTyped[Deployment](ctx, s.store, sid, acct, reg, kindDeploy)
		out := make([]Deployment, 0)
		for _, d := range all {
			if d.ApplicationID == appID && d.EnvironmentID == envID {
				out = append(out, d)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].DeploymentNumber > out[j].DeploymentNumber })
		writeJSON(w, http.StatusOK, map[string]any{"Items": out})
		return true

	case "StartDeployment":
		appID, envID := parts[1], parts[3]
		var req struct {
			DeploymentStrategyID   string `json:"DeploymentStrategyId"`
			ConfigurationProfileID string `json:"ConfigurationProfileId"`
			ConfigurationVersion   string `json:"ConfigurationVersion"`
			Description            string `json:"Description"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.ConfigurationProfileID == "" || req.ConfigurationVersion == "" {
			writeErr(w, http.StatusBadRequest, "BadRequestException", "ConfigurationProfileId and ConfigurationVersion are required")
			return true
		}
		var hv HostedVersion
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindVersion, fmt.Sprintf("%s|%s|%s", appID, req.ConfigurationProfileID, req.ConfigurationVersion), &hv); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Configuration version not found")
			return true
		}
		all, _ := extraservices.ListTyped[Deployment](ctx, s.store, sid, acct, reg, kindDeploy)
		nextNum := 1
		prevVer := ""
		for _, d := range all {
			if d.ApplicationID == appID && d.EnvironmentID == envID {
				if d.DeploymentNumber >= nextNum {
					nextNum = d.DeploymentNumber + 1
				}
				if d.ConfigurationProfileID == req.ConfigurationProfileID && d.State == "COMPLETE" {
					prevVer = d.ConfigurationVersion
				}
			}
		}
		strat := req.DeploymentStrategyID
		if strat == "" {
			strat = "AppConfig.AllAtOnce"
		}
		now := time.Now().UTC().Format(time.RFC3339)
		var pr ConfigurationProfile
		_, _ = s.store.Get(ctx, sid, acct, reg, kindProfile, appID+"|"+req.ConfigurationProfileID, &pr)
		dep := Deployment{
			ApplicationID:          appID,
			EnvironmentID:          envID,
			DeploymentStrategyID:   strat,
			ConfigurationProfileID: req.ConfigurationProfileID,
			ConfigurationVersion:   req.ConfigurationVersion,
			ConfigurationName:      pr.Name,
			PreviousVersion:        prevVer,
			DeploymentNumber:       nextNum,
			State:                  "COMPLETE",
			PercentageComplete:     100,
			Description:            req.Description,
			StartedAt:              now,
			CompletedAt:            now,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindDeploy, fmt.Sprintf("%s|%s|%d", appID, envID, nextNum), dep)
		writeJSON(w, http.StatusCreated, dep)
		return true

	case "GetDeployment":
		var dep Deployment
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDeploy, fmt.Sprintf("%s|%s|%s", parts[1], parts[3], parts[5]), &dep); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Deployment not found")
			return true
		}
		writeJSON(w, http.StatusOK, dep)
		return true

	case "StopDeployment":
		key := fmt.Sprintf("%s|%s|%s", parts[1], parts[3], parts[5])
		var dep Deployment
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindDeploy, key, &dep); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Deployment not found")
			return true
		}
		dep.State = "ROLLED_BACK"
		dep.CompletedAt = time.Now().UTC().Format(time.RFC3339)
		_ = s.store.Put(ctx, sid, acct, reg, kindDeploy, key, dep)
		writeJSON(w, http.StatusOK, dep)
		return true
	}
	return false
}

func (s *Service) resolveAppID(ctx context.Context, sid, acct, reg, ref string) string {
	var app Application
	if ok, _ := s.store.Get(ctx, sid, acct, reg, kindApp, ref, &app); ok {
		return app.ID
	}
	all, _ := extraservices.ListTyped[Application](ctx, s.store, sid, acct, reg, kindApp)
	for _, a := range all {
		if a.Name == ref || a.ID == ref {
			return a.ID
		}
	}
	return ""
}

func (s *Service) resolveEnvID(ctx context.Context, sid, acct, reg, appID, ref string) string {
	var env Environment
	if ok, _ := s.store.Get(ctx, sid, acct, reg, kindEnv, appID+"|"+ref, &env); ok {
		return env.ID
	}
	all, _ := extraservices.ListTyped[Environment](ctx, s.store, sid, acct, reg, kindEnv)
	for _, e := range all {
		if e.ApplicationID == appID && (e.Name == ref || e.ID == ref) {
			return e.ID
		}
	}
	return ""
}

func (s *Service) resolveProfileID(ctx context.Context, sid, acct, reg, appID, ref string) string {
	var pr ConfigurationProfile
	if ok, _ := s.store.Get(ctx, sid, acct, reg, kindProfile, appID+"|"+ref, &pr); ok {
		return pr.ID
	}
	all, _ := extraservices.ListTyped[ConfigurationProfile](ctx, s.store, sid, acct, reg, kindProfile)
	for _, pr := range all {
		if pr.ApplicationID == appID && (pr.Name == ref || pr.ID == ref) {
			return pr.ID
		}
	}
	return ""
}

func (s *Service) latestActiveDeployment(ctx context.Context, sid, acct, reg, appID, envID, profID string) (Deployment, bool) {
	all, _ := extraservices.ListTyped[Deployment](ctx, s.store, sid, acct, reg, kindDeploy)
	var best Deployment
	found := false
	for _, d := range all {
		if d.ApplicationID == appID && d.EnvironmentID == envID && d.ConfigurationProfileID == profID {
			if !found || d.DeploymentNumber > best.DeploymentNumber {
				best = d
				found = true
			}
		}
	}
	if !found {
		return Deployment{}, false
	}
	// If latest deployment was rolled back, fall back to its PreviousVersion.
	if best.State == "ROLLED_BACK" && best.PreviousVersion != "" {
		best.ConfigurationVersion = best.PreviousVersion
	} else if best.State == "ROLLED_BACK" {
		return Deployment{}, false
	}
	return best, true
}

func (s *Service) handleData(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	ctx, sid, acct, reg := r.Context(), c.SessionID, c.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}

	switch p.Operation {
	case "StartConfigurationSession":
		var req struct {
			ApplicationIdentifier          string `json:"ApplicationIdentifier"`
			EnvironmentIdentifier          string `json:"EnvironmentIdentifier"`
			ConfigurationProfileIdentifier string `json:"ConfigurationProfileIdentifier"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		appID := s.resolveAppID(ctx, sid, acct, reg, req.ApplicationIdentifier)
		if appID == "" {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Application not found")
			return true
		}
		envID := s.resolveEnvID(ctx, sid, acct, reg, appID, req.EnvironmentIdentifier)
		if envID == "" {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Environment not found")
			return true
		}
		profID := s.resolveProfileID(ctx, sid, acct, reg, appID, req.ConfigurationProfileIdentifier)
		if profID == "" {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Configuration profile not found")
			return true
		}
		tok := base64.RawURLEncoding.EncodeToString([]byte(shortID(16)))
		sess := DataSession{Token: tok, ApplicationID: appID, EnvironmentID: envID, ProfileID: profID}
		_ = s.store.Put(ctx, sid, acct, reg, kindSession, tok, sess)
		writeJSON(w, http.StatusCreated, map[string]any{"InitialConfigurationToken": tok})
		return true

	case "GetLatestConfiguration":
		tok := r.URL.Query().Get("configuration_token")
		var sess DataSession
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindSession, tok, &sess); !ok {
			writeErr(w, http.StatusBadRequest, "BadRequestException", "Invalid configuration token")
			return true
		}
		nextTok := base64.RawURLEncoding.EncodeToString([]byte(shortID(16)))
		_ = s.store.Delete(ctx, sid, acct, reg, kindSession, tok)

		dep, ok := s.latestActiveDeployment(ctx, sid, acct, reg, sess.ApplicationID, sess.EnvironmentID, sess.ProfileID)
		w.Header().Set("Next-Poll-Configuration-Token", nextTok)
		w.Header().Set("Next-Poll-Interval-In-Seconds", "15")
		if !ok || dep.ConfigurationVersion == sess.LastSentVersion {
			sess.Token = nextTok
			_ = s.store.Put(ctx, sid, acct, reg, kindSession, nextTok, sess)
			w.Header().Set("Content-Type", "application/octet-stream")
			w.WriteHeader(http.StatusOK)
			return true
		}
		var hv HostedVersion
		if found, _ := s.store.Get(ctx, sid, acct, reg, kindVersion, fmt.Sprintf("%s|%s|%s", sess.ApplicationID, sess.ProfileID, dep.ConfigurationVersion), &hv); !found {
			sess.Token = nextTok
			_ = s.store.Put(ctx, sid, acct, reg, kindSession, nextTok, sess)
			w.WriteHeader(http.StatusOK)
			return true
		}
		sess.Token = nextTok
		sess.LastSentVersion = dep.ConfigurationVersion
		_ = s.store.Put(ctx, sid, acct, reg, kindSession, nextTok, sess)
		w.Header().Set("Content-Type", hv.ContentType)
		w.Header().Set("Version-Label", dep.ConfigurationVersion)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(hv.Content))
		return true
	}
	return false
}
