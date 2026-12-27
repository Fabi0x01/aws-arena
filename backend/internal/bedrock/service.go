package bedrock

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindGuardrail = "bedrock_guardrail"
	kindLogging   = "bedrock_logging"
)

// LogSinkFunc writes a structured invocation log event to CloudWatch Logs.
type LogSinkFunc func(ctx context.Context, sid, acct, reg, group, stream, msg string)

// FoundationModel represents an Amazon Bedrock foundation model summary.
type FoundationModel struct {
	ModelID                    string   `json:"modelId"`
	ModelArn                   string   `json:"modelArn"`
	ModelName                  string   `json:"modelName"`
	ProviderName               string   `json:"providerName"`
	InputModalities            []string `json:"inputModalities"`
	OutputModalities           []string `json:"outputModalities"`
	ResponseStreamingSupported bool     `json:"responseStreamingSupported"`
	CustomizationsSupported    []string `json:"customizationsSupported"`
	InferenceTypesSupported    []string `json:"inferenceTypesSupported"`
	ModelLifecycle             struct {
		Status string `json:"status"`
	} `json:"modelLifecycle"`
}

// Guardrail stores a Bedrock guardrail definition and version state.
type Guardrail struct {
	ID                               string                     `json:"guardrailId"`
	Arn                              string                     `json:"guardrailArn"`
	Name                             string                     `json:"name"`
	Description                      string                     `json:"description,omitempty"`
	Status                           string                     `json:"status"`
	Version                          string                     `json:"version"`
	BlockedInputMessaging            string                     `json:"blockedInputMessaging"`
	BlockedOutputsMessaging          string                     `json:"blockedOutputsMessaging"`
	WordPolicyConfig                 *WordPolicyConfig          `json:"wordPolicyConfig,omitempty"`
	TopicPolicyConfig                *TopicPolicyConfig         `json:"topicPolicyConfig,omitempty"`
	SensitiveInformationPolicyConfig *SensitiveInfoPolicyConfig `json:"sensitiveInformationPolicyConfig,omitempty"`
	CreatedAt                        string                     `json:"createdAt"`
	UpdatedAt                        string                     `json:"updatedAt"`
}

// InferenceProfile represents a cross-region Bedrock inference profile.
type InferenceProfile struct {
	InferenceProfileID   string           `json:"inferenceProfileId"`
	InferenceProfileName string           `json:"inferenceProfileName"`
	InferenceProfileArn  string           `json:"inferenceProfileArn"`
	Description          string           `json:"description,omitempty"`
	Status               string           `json:"status"`
	Type                 string           `json:"type"`
	Models               []map[string]any `json:"models"`
}

// LoggingConfig stores ModelInvocationLoggingConfiguration.
type LoggingConfig struct {
	CloudWatchConfig         map[string]any `json:"cloudWatchConfig,omitempty"`
	S3Config                 map[string]any `json:"s3Config,omitempty"`
	TextDataDeliveryEnabled  bool           `json:"textDataDeliveryEnabled,omitempty"`
	ImageDataDeliveryEnabled bool           `json:"imageDataDeliveryEnabled,omitempty"`
}

// Service implements Amazon Bedrock control-plane and Bedrock Runtime data-plane ops.
type Service struct {
	db      *db.Store
	httpCli *http.Client
	mu      sync.RWMutex
	logSink LogSinkFunc
}

func NewService(d *db.Store) *Service {
	return &Service{
		db:      d,
		httpCli: &http.Client{Timeout: 60 * time.Second},
	}
}

func (s *Service) SetLogSink(fn LogSinkFunc) {
	s.mu.Lock()
	s.logSink = fn
	s.mu.Unlock()
}

func (s *Service) put(ctx context.Context, sid, acct, reg, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = s.db.DB().ExecContext(ctx, `
		INSERT INTO dataplane_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET
			data_json=excluded.data_json,
			updated_at=excluded.updated_at`,
		sid, acct, reg, kind, id, string(raw), now,
	)
	return err
}

func (s *Service) get(ctx context.Context, sid, acct, reg, kind, id string, out any) (bool, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT data_json FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), out)
}

func (s *Service) del(ctx context.Context, sid, acct, reg, kind, id string) error {
	_, err := s.db.DB().ExecContext(ctx, `
		DELETE FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id,
	)
	return err
}

func (s *Service) listGuardrails(ctx context.Context, sid, acct, reg string) ([]Guardrail, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx, `
		SELECT data_json FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=?
		ORDER BY id`, sid, acct, reg, kindGuardrail)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Guardrail, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var g Guardrail
		if json.Unmarshal([]byte(raw), &g) == nil {
			out = append(out, g)
		}
	}
	return out, rows.Err()
}

func (s *Service) findGuardrail(ctx context.Context, sid, acct, reg, idOrARN, version string) (*Guardrail, bool) {
	if strings.TrimSpace(idOrARN) == "" {
		return nil, false
	}
	if version == "" {
		version = "DRAFT"
	}
	// Exact key match (id@version)
	var g Guardrail
	if ok, _ := s.get(ctx, sid, acct, reg, kindGuardrail, idOrARN+"@"+version, &g); ok {
		return &g, true
	}
	// Match by id or ARN
	all, _ := s.listGuardrails(ctx, sid, acct, reg)
	for i := range all {
		cur := &all[i]
		if cur.ID == idOrARN || cur.Arn == idOrARN || cur.Name == idOrARN {
			if cur.Version == version || version == "DRAFT" {
				return cur, true
			}
		}
	}
	for i := range all {
		cur := &all[i]
		if cur.ID == idOrARN || cur.Arn == idOrARN {
			return cur, true
		}
	}
	return nil, false
}

func defaultCatalog(reg string) []FoundationModel {
	if reg == "" {
		reg = "us-east-1"
	}
	defs := []struct {
		id, name, provider string
		inMod, outMod      []string
		stream             bool
	}{
		{"anthropic.claude-3-7-sonnet-20250219-v1:0", "Claude 3.7 Sonnet", "Anthropic", []string{"TEXT", "IMAGE"}, []string{"TEXT"}, true},
		{"anthropic.claude-3-5-sonnet-20241022-v2:0", "Claude 3.5 Sonnet v2", "Anthropic", []string{"TEXT", "IMAGE"}, []string{"TEXT"}, true},
		{"anthropic.claude-3-5-haiku-20241022-v1:0", "Claude 3.5 Haiku", "Anthropic", []string{"TEXT"}, []string{"TEXT"}, true},
		{"amazon.nova-pro-v1:0", "Nova Pro", "Amazon", []string{"TEXT", "IMAGE", "VIDEO"}, []string{"TEXT"}, true},
		{"amazon.nova-lite-v1:0", "Nova Lite", "Amazon", []string{"TEXT", "IMAGE", "VIDEO"}, []string{"TEXT"}, true},
		{"amazon.nova-micro-v1:0", "Nova Micro", "Amazon", []string{"TEXT"}, []string{"TEXT"}, true},
		{"amazon.titan-text-express-v1", "Titan Text G1 - Express", "Amazon", []string{"TEXT"}, []string{"TEXT"}, true},
		{"amazon.titan-embed-text-v2:0", "Titan Text Embeddings V2", "Amazon", []string{"TEXT"}, []string{"EMBEDDING"}, false},
		{"meta.llama3-3-70b-instruct-v1:0", "Llama 3.3 70B Instruct", "Meta", []string{"TEXT"}, []string{"TEXT"}, true},
		{"mistral.mistral-large-2407-v1:0", "Mistral Large 2", "Mistral AI", []string{"TEXT"}, []string{"TEXT"}, true},
		{"cohere.command-r-plus-v1:0", "Command R+", "Cohere", []string{"TEXT"}, []string{"TEXT"}, true},
	}
	out := make([]FoundationModel, 0, len(defs))
	for _, d := range defs {
		fm := FoundationModel{
			ModelID:                    d.id,
			ModelArn:                   fmt.Sprintf("arn:aws:bedrock:%s::foundation-model/%s", reg, d.id),
			ModelName:                  d.name,
			ProviderName:               d.provider,
			InputModalities:            d.inMod,
			OutputModalities:           d.outMod,
			ResponseStreamingSupported: d.stream,
			CustomizationsSupported:    []string{},
			InferenceTypesSupported:    []string{"ON_DEMAND"},
		}
		fm.ModelLifecycle.Status = "ACTIVE"
		out = append(out, fm)
	}
	return out
}

func defaultInferenceProfiles(acct, reg string) []InferenceProfile {
	if reg == "" {
		reg = "us-east-1"
	}
	prefix := "us"
	if strings.HasPrefix(reg, "eu-") {
		prefix = "eu"
	} else if strings.HasPrefix(reg, "ap-") {
		prefix = "apac"
	}
	defs := []struct {
		suffix, name, baseModel string
	}{
		{"anthropic.claude-3-7-sonnet-20250219-v1:0", strings.ToUpper(prefix) + " Claude 3.7 Sonnet", "anthropic.claude-3-7-sonnet-20250219-v1:0"},
		{"anthropic.claude-3-5-sonnet-20241022-v2:0", strings.ToUpper(prefix) + " Claude 3.5 Sonnet v2", "anthropic.claude-3-5-sonnet-20241022-v2:0"},
		{"amazon.nova-pro-v1:0", strings.ToUpper(prefix) + " Amazon Nova Pro", "amazon.nova-pro-v1:0"},
		{"meta.llama3-3-70b-instruct-v1:0", strings.ToUpper(prefix) + " Meta Llama 3.3 70B Instruct", "meta.llama3-3-70b-instruct-v1:0"},
	}
	out := make([]InferenceProfile, 0, len(defs))
	for _, d := range defs {
		id := prefix + "." + d.suffix
		out = append(out, InferenceProfile{
			InferenceProfileID:   id,
			InferenceProfileName: d.name,
			InferenceProfileArn:  fmt.Sprintf("arn:aws:bedrock:%s:%s:inference-profile/%s", reg, acct, id),
			Description:          "Cross-region system-defined inference profile",
			Status:               "ACTIVE",
			Type:                 "SYSTEM_DEFINED",
			Models: []map[string]any{
				{"modelArn": fmt.Sprintf("arn:aws:bedrock:%s::foundation-model/%s", reg, d.baseModel)},
			},
		})
	}
	return out
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.db == nil {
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
	case "ListFoundationModels":
		models := defaultCatalog(reg)
		providerFilter := strings.TrimSpace(r.URL.Query().Get("byProvider"))
		outModFilter := strings.TrimSpace(r.URL.Query().Get("byOutputModality"))
		filtered := make([]FoundationModel, 0, len(models))
		for _, m := range models {
			if providerFilter != "" && !strings.EqualFold(m.ProviderName, providerFilter) {
				continue
			}
			if outModFilter != "" {
				found := false
				for _, om := range m.OutputModalities {
					if strings.EqualFold(om, outModFilter) {
						found = true
						break
					}
				}
				if !found {
					continue
				}
			}
			filtered = append(filtered, m)
		}
		writeJSON(w, http.StatusOK, map[string]any{"modelSummaries": filtered})
		return true

	case "GetFoundationModel":
		id := pathAfter(r.URL.EscapedPath(), "/foundation-models/")
		for _, m := range defaultCatalog(reg) {
			if m.ModelID == id || m.ModelArn == id {
				writeJSON(w, http.StatusOK, map[string]any{"modelDetails": m})
				return true
			}
		}
		writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Foundation model not found: "+id)
		return true

	case "ListInferenceProfiles":
		writeJSON(w, http.StatusOK, map[string]any{"inferenceProfileSummaries": defaultInferenceProfiles(acct, reg)})
		return true

	case "GetInferenceProfile":
		id := pathAfter(r.URL.EscapedPath(), "/inference-profiles/")
		for _, ip := range defaultInferenceProfiles(acct, reg) {
			if ip.InferenceProfileID == id || ip.InferenceProfileArn == id {
				writeJSON(w, http.StatusOK, ip)
				return true
			}
		}
		writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Inference profile not found: "+id)
		return true

	case "CreateGuardrail":
		var req struct {
			Name                             string                     `json:"name"`
			Description                      string                     `json:"description"`
			BlockedInputMessaging            string                     `json:"blockedInputMessaging"`
			BlockedOutputsMessaging          string                     `json:"blockedOutputsMessaging"`
			WordPolicyConfig                 *WordPolicyConfig          `json:"wordPolicyConfig"`
			TopicPolicyConfig                *TopicPolicyConfig         `json:"topicPolicyConfig"`
			SensitiveInformationPolicyConfig *SensitiveInfoPolicyConfig `json:"sensitiveInformationPolicyConfig"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || strings.TrimSpace(req.Name) == "" {
			writeErr(w, http.StatusBadRequest, "ValidationException", "name is required")
			return true
		}
		now := time.Now().UTC().Format(time.RFC3339)
		id := randID(6)
		g := Guardrail{
			ID:                               id,
			Arn:                              fmt.Sprintf("arn:aws:bedrock:%s:%s:guardrail/%s", reg, acct, id),
			Name:                             strings.TrimSpace(req.Name),
			Description:                      req.Description,
			Status:                           "READY",
			Version:                          "DRAFT",
			BlockedInputMessaging:            firstNonEmpty(req.BlockedInputMessaging, "Blocked by guardrail."),
			BlockedOutputsMessaging:          firstNonEmpty(req.BlockedOutputsMessaging, "Blocked by guardrail."),
			WordPolicyConfig:                 req.WordPolicyConfig,
			TopicPolicyConfig:                req.TopicPolicyConfig,
			SensitiveInformationPolicyConfig: req.SensitiveInformationPolicyConfig,
			CreatedAt:                        now,
			UpdatedAt:                        now,
		}
		_ = s.put(ctx, sid, acct, reg, kindGuardrail, id+"@DRAFT", g)
		writeJSON(w, http.StatusOK, map[string]any{
			"guardrailId":  g.ID,
			"guardrailArn": g.Arn,
			"version":      g.Version,
			"createdAt":    g.CreatedAt,
		})
		return true

	case "ListGuardrails":
		all, _ := s.listGuardrails(ctx, sid, acct, reg)
		summaries := make([]map[string]any, 0, len(all))
		for _, g := range all {
			summaries = append(summaries, map[string]any{
				"id":          g.ID,
				"guardrailId": g.ID,
				"arn":         g.Arn,
				"name":        g.Name,
				"description": g.Description,
				"status":      g.Status,
				"version":     g.Version,
				"createdAt":   g.CreatedAt,
				"updatedAt":   g.UpdatedAt,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"guardrails": summaries})
		return true

	case "GetGuardrail":
		id := pathAfter(r.URL.EscapedPath(), "/guardrails/")
		ver := r.URL.Query().Get("guardrailVersion")
		g, ok := s.findGuardrail(ctx, sid, acct, reg, id, ver)
		if !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Guardrail not found: "+id)
			return true
		}
		writeJSON(w, http.StatusOK, g)
		return true

	case "UpdateGuardrail":
		id := pathAfter(r.URL.EscapedPath(), "/guardrails/")
		g, ok := s.findGuardrail(ctx, sid, acct, reg, id, "DRAFT")
		if !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Guardrail not found: "+id)
			return true
		}
		var req struct {
			Name                             string                     `json:"name"`
			Description                      *string                    `json:"description"`
			BlockedInputMessaging            *string                    `json:"blockedInputMessaging"`
			BlockedOutputsMessaging          *string                    `json:"blockedOutputsMessaging"`
			WordPolicyConfig                 *WordPolicyConfig          `json:"wordPolicyConfig"`
			TopicPolicyConfig                *TopicPolicyConfig         `json:"topicPolicyConfig"`
			SensitiveInformationPolicyConfig *SensitiveInfoPolicyConfig `json:"sensitiveInformationPolicyConfig"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if strings.TrimSpace(req.Name) != "" {
			g.Name = strings.TrimSpace(req.Name)
		}
		if req.Description != nil {
			g.Description = *req.Description
		}
		if req.BlockedInputMessaging != nil {
			g.BlockedInputMessaging = *req.BlockedInputMessaging
		}
		if req.BlockedOutputsMessaging != nil {
			g.BlockedOutputsMessaging = *req.BlockedOutputsMessaging
		}
		if req.WordPolicyConfig != nil {
			g.WordPolicyConfig = req.WordPolicyConfig
		}
		if req.TopicPolicyConfig != nil {
			g.TopicPolicyConfig = req.TopicPolicyConfig
		}
		if req.SensitiveInformationPolicyConfig != nil {
			g.SensitiveInformationPolicyConfig = req.SensitiveInformationPolicyConfig
		}
		g.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		_ = s.put(ctx, sid, acct, reg, kindGuardrail, g.ID+"@DRAFT", g)
		writeJSON(w, http.StatusOK, map[string]any{
			"guardrailId":  g.ID,
			"guardrailArn": g.Arn,
			"version":      g.Version,
			"updatedAt":    g.UpdatedAt,
		})
		return true

	case "CreateGuardrailVersion":
		id := pathAfter(r.URL.EscapedPath(), "/guardrails/")
		g, ok := s.findGuardrail(ctx, sid, acct, reg, id, "DRAFT")
		if !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Guardrail not found: "+id)
			return true
		}
		all, _ := s.listGuardrails(ctx, sid, acct, reg)
		next := 1
		for _, cur := range all {
			if cur.ID == g.ID && cur.Version != "DRAFT" {
				var v int
				if _, err := fmt.Sscanf(cur.Version, "%d", &v); err == nil && v >= next {
					next = v + 1
				}
			}
		}
		verStr := fmt.Sprintf("%d", next)
		cp := *g
		cp.Version = verStr
		cp.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		_ = s.put(ctx, sid, acct, reg, kindGuardrail, cp.ID+"@"+verStr, cp)
		writeJSON(w, http.StatusOK, map[string]any{"guardrailId": cp.ID, "version": verStr})
		return true

	case "DeleteGuardrail":
		id := pathAfter(r.URL.EscapedPath(), "/guardrails/")
		ver := r.URL.Query().Get("guardrailVersion")
		if ver != "" {
			_ = s.del(ctx, sid, acct, reg, kindGuardrail, id+"@"+ver)
		} else {
			all, _ := s.listGuardrails(ctx, sid, acct, reg)
			for _, g := range all {
				if g.ID == id || g.Arn == id {
					_ = s.del(ctx, sid, acct, reg, kindGuardrail, g.ID+"@"+g.Version)
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ApplyGuardrail":
		rest := strings.TrimPrefix(r.URL.EscapedPath(), "/guardrail/")
		parts := strings.Split(rest, "/")
		grID, grVer := "", "DRAFT"
		if len(parts) >= 3 {
			grID = unescape(parts[0])
			grVer = unescape(parts[2])
		}
		g, ok := s.findGuardrail(ctx, sid, acct, reg, grID, grVer)
		if !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Guardrail not found: "+grID)
			return true
		}
		var req struct {
			Source  string `json:"source"`
			Content []struct {
				Text *struct {
					Text string `json:"text"`
				} `json:"text"`
			} `json:"content"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.Source == "" {
			req.Source = "INPUT"
		}
		var texts []string
		for _, c := range req.Content {
			if c.Text != nil {
				texts = append(texts, c.Text.Text)
			}
		}
		combined := strings.Join(texts, "\n")
		eval := EvaluateGuardrail(g, req.Source, combined)
		writeJSON(w, http.StatusOK, map[string]any{
			"action":      eval.Action,
			"outputs":     []map[string]any{{"text": eval.OutputText}},
			"assessments": eval.Assessments,
			"usage": map[string]any{
				"topicPolicyUnits":                1,
				"contentPolicyUnits":              1,
				"wordPolicyUnits":                 1,
				"sensitiveInformationPolicyUnits": 1,
			},
		})
		return true

	case "PutModelInvocationLoggingConfiguration":
		var req struct {
			LoggingConfig LoggingConfig `json:"loggingConfig"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "ValidationException", err.Error())
			return true
		}
		_ = s.put(ctx, sid, acct, reg, kindLogging, "default", req.LoggingConfig)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "GetModelInvocationLoggingConfiguration":
		var cfg LoggingConfig
		if ok, _ := s.get(ctx, sid, acct, reg, kindLogging, "default", &cfg); !ok {
			writeJSON(w, http.StatusOK, map[string]any{})
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"loggingConfig": cfg})
		return true

	case "DeleteModelInvocationLoggingConfiguration":
		_ = s.del(ctx, sid, acct, reg, kindLogging, "default")
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "CountTokens":
		modelID := modelIDFromPath(r.URL.EscapedPath())
		var raw map[string]any
		_ = json.Unmarshal(p.RawBody, &raw)
		text := extractAllText(raw)
		writeJSON(w, http.StatusOK, map[string]any{
			"inputTokens": estimateTokens(text),
			"modelId":     modelID,
		})
		return true

	case "Converse", "ConverseStream":
		return s.handleConverse(w, r, p, sid, acct, reg, p.Operation == "ConverseStream")

	case "InvokeModel", "InvokeModelWithResponseStream":
		return s.handleInvokeModel(w, r, p, sid, acct, reg)
	}
	return false
}

type converseRequest struct {
	System []struct {
		Text string `json:"text"`
	} `json:"system"`
	Messages []struct {
		Role    string `json:"role"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	} `json:"messages"`
	InferenceConfig *struct {
		MaxTokens   int     `json:"maxTokens"`
		Temperature float64 `json:"temperature"`
		TopP        float64 `json:"topP"`
	} `json:"inferenceConfig"`
	GuardrailConfig *struct {
		GuardrailIdentifier string `json:"guardrailIdentifier"`
		GuardrailVersion    string `json:"guardrailVersion"`
		Trace               string `json:"trace"`
	} `json:"guardrailConfig"`
}

func (s *Service) handleConverse(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, sid, acct, reg string, streaming bool) bool {
	ctx := r.Context()
	modelID := modelIDFromPath(r.URL.EscapedPath())
	var req converseRequest
	if err := json.Unmarshal(p.RawBody, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "ValidationException", "invalid JSON body")
		return true
	}

	var sysParts []string
	for _, sys := range req.System {
		if sys.Text != "" {
			sysParts = append(sysParts, sys.Text)
		}
	}
	systemPrompt := strings.Join(sysParts, "\n")

	var lastUser string
	var inputAll []string
	if systemPrompt != "" {
		inputAll = append(inputAll, systemPrompt)
	}
	type msgPair struct{ Role, Content string }
	msgs := make([]msgPair, 0, len(req.Messages))
	for _, m := range req.Messages {
		var parts []string
		for _, c := range m.Content {
			if c.Text != "" {
				parts = append(parts, c.Text)
			}
		}
		joined := strings.Join(parts, "\n")
		inputAll = append(inputAll, joined)
		msgs = append(msgs, msgPair{Role: m.Role, Content: joined})
		if strings.EqualFold(m.Role, "user") {
			lastUser = joined
		}
	}

	var activeGR *Guardrail
	var grAssessments []map[string]any
	guardrailIntervened := false
	if req.GuardrailConfig != nil && req.GuardrailConfig.GuardrailIdentifier != "" {
		if g, ok := s.findGuardrail(ctx, sid, acct, reg, req.GuardrailConfig.GuardrailIdentifier, req.GuardrailConfig.GuardrailVersion); ok {
			activeGR = g
			inEval := EvaluateGuardrail(g, "INPUT", lastUser)
			if len(inEval.Assessments) > 0 {
				grAssessments = append(grAssessments, inEval.Assessments...)
			}
			if inEval.Blocked {
				guardrailIntervened = true
				inTok := estimateTokens(strings.Join(inputAll, " "))
				outTok := estimateTokens(inEval.OutputText)
				resp := map[string]any{
					"output": map[string]any{
						"message": map[string]any{
							"role":    "assistant",
							"content": []map[string]any{{"text": inEval.OutputText}},
						},
					},
					"stopReason": "guardrail_intervened",
					"usage": map[string]any{
						"inputTokens":  inTok,
						"outputTokens": outTok,
						"totalTokens":  inTok + outTok,
					},
					"metrics": map[string]any{"latencyMs": 12},
					"trace":   map[string]any{"guardrail": map[string]any{"inputAssessment": grAssessments}},
				}
				s.emitInvocationLog(ctx, sid, acct, reg, modelID, "Converse", lastUser, inEval.OutputText, inTok, outTok, true)
				writeJSON(w, http.StatusOK, resp)
				return true
			}
			if inEval.Action == "GUARDRAIL_INTERVENED" && len(msgs) > 0 {
				guardrailIntervened = true
				// Redact anonymized PII before sending to upstream LLM.
				for i := len(msgs) - 1; i >= 0; i-- {
					if strings.EqualFold(msgs[i].Role, "user") {
						msgs[i].Content = inEval.OutputText
						lastUser = inEval.OutputText
						break
					}
				}
			}
		}
	}

	start := time.Now()
	var reply string
	var inTok, outTok int
	stopReason := "end_turn"
	backendMode := "local"

	if proxyURL := strings.TrimSpace(os.Getenv("ARENA_BEDROCK_PROXY_URL")); proxyURL != "" && strings.EqualFold(strings.TrimSpace(os.Getenv("ARENA_BEDROCK_BACKEND")), "proxy") {
		proxyMsgs := make([]map[string]string, 0, len(msgs)+1)
		if systemPrompt != "" {
			proxyMsgs = append(proxyMsgs, map[string]string{"role": "system", "content": systemPrompt})
		}
		for _, m := range msgs {
			proxyMsgs = append(proxyMsgs, map[string]string{"role": m.Role, "content": m.Content})
		}
		proxyModel := firstNonEmpty(strings.TrimSpace(os.Getenv("ARENA_BEDROCK_PROXY_MODEL")), modelID)
		payload := map[string]any{
			"model":    proxyModel,
			"messages": proxyMsgs,
		}
		if req.InferenceConfig != nil {
			if req.InferenceConfig.MaxTokens > 0 {
				payload["max_tokens"] = req.InferenceConfig.MaxTokens
			}
			if req.InferenceConfig.Temperature > 0 {
				payload["temperature"] = req.InferenceConfig.Temperature
			}
			if req.InferenceConfig.TopP > 0 {
				payload["top_p"] = req.InferenceConfig.TopP
			}
		}
		pReply, pIn, pOut, pStop, err := s.callOpenAIProxy(ctx, proxyURL, strings.TrimSpace(os.Getenv("ARENA_BEDROCK_PROXY_API_KEY")), payload)
		if err != nil {
			writeErr(w, http.StatusBadGateway, "ServiceUnavailableException", "Bedrock proxy error: "+err.Error())
			return true
		}
		reply, inTok, outTok, stopReason = pReply, pIn, pOut, pStop
		backendMode = "proxy"
	} else {
		reply = generateLocalResponse(modelID, systemPrompt, lastUser, req.InferenceConfig)
		inTok = estimateTokens(strings.Join(inputAll, " "))
		outTok = estimateTokens(reply)
	}

	if activeGR != nil {
		outEval := EvaluateGuardrail(activeGR, "OUTPUT", reply)
		if len(outEval.Assessments) > 0 {
			grAssessments = append(grAssessments, outEval.Assessments...)
		}
		if outEval.Action == "GUARDRAIL_INTERVENED" {
			guardrailIntervened = true
			reply = outEval.OutputText
			if outEval.Blocked {
				stopReason = "guardrail_intervened"
			}
		}
	}

	latency := time.Since(start).Milliseconds()
	if latency < 1 {
		latency = 1
	}
	s.emitInvocationLog(ctx, sid, acct, reg, modelID, "Converse", lastUser, reply, inTok, outTok, guardrailIntervened)

	if streaming {
		if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "application/vnd.amazon.eventstream") {
			w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
			w.WriteHeader(http.StatusOK)
			writeAWSEventStreamFrame(w, "messageStart", map[string]any{"role": "assistant"})
			writeAWSEventStreamFrame(w, "contentBlockDelta", map[string]any{"contentBlockIndex": 0, "delta": map[string]any{"text": reply}})
			writeAWSEventStreamFrame(w, "messageStop", map[string]any{"stopReason": stopReason})
			writeAWSEventStreamFrame(w, "metadata", map[string]any{"usage": map[string]any{"inputTokens": inTok, "outputTokens": outTok, "totalTokens": inTok + outTok}, "metrics": map[string]any{"latencyMs": latency}})
			return true
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"stream": []map[string]any{
				{"messageStart": map[string]any{"role": "assistant"}},
				{"contentBlockDelta": map[string]any{"contentBlockIndex": 0, "delta": map[string]any{"text": reply}}},
				{"messageStop": map[string]any{"stopReason": stopReason}},
				{"metadata": map[string]any{"usage": map[string]any{"inputTokens": inTok, "outputTokens": outTok, "totalTokens": inTok + outTok}, "metrics": map[string]any{"latencyMs": latency}}},
			},
			"_backend": backendMode,
		})
		return true
	}

	resp := map[string]any{
		"output": map[string]any{
			"message": map[string]any{
				"role":    "assistant",
				"content": []map[string]any{{"text": reply}},
			},
		},
		"stopReason": stopReason,
		"usage": map[string]any{
			"inputTokens":  inTok,
			"outputTokens": outTok,
			"totalTokens":  inTok + outTok,
		},
		"metrics":  map[string]any{"latencyMs": latency},
		"_backend": backendMode,
	}
	if len(grAssessments) > 0 {
		resp["trace"] = map[string]any{"guardrail": map[string]any{"assessments": grAssessments}}
	}
	writeJSON(w, http.StatusOK, resp)
	return true
}

func (s *Service) handleInvokeModel(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, sid, acct, reg string) bool {
	ctx := r.Context()
	modelID := modelIDFromPath(r.URL.EscapedPath())
	var body map[string]any
	_ = json.Unmarshal(p.RawBody, &body)
	prompt := extractAllText(body)
	if strings.Contains(modelID, "embed") {
		vec := make([]float64, 16)
		for i := range vec {
			vec[i] = float64((len(prompt)+i*7)%100) / 100.0
		}
		out := map[string]any{"embedding": vec, "inputTextTokenCount": estimateTokens(prompt)}
		s.emitInvocationLog(ctx, sid, acct, reg, modelID, "InvokeModel", prompt, "[embedding]", estimateTokens(prompt), 0, false)
		writeJSON(w, http.StatusOK, out)
		return true
	}
	reply := ""
	inTok := estimateTokens(prompt)
	outTok := 0
	if proxyURL := strings.TrimSpace(os.Getenv("ARENA_BEDROCK_PROXY_URL")); proxyURL != "" && strings.EqualFold(strings.TrimSpace(os.Getenv("ARENA_BEDROCK_BACKEND")), "proxy") {
		proxyModel := firstNonEmpty(strings.TrimSpace(os.Getenv("ARENA_BEDROCK_PROXY_MODEL")), modelID)
		pPayload := map[string]any{
			"model":    proxyModel,
			"messages": []map[string]string{{"role": "user", "content": prompt}},
		}
		if pReply, pIn, pOut, _, err := s.callOpenAIProxy(ctx, proxyURL, strings.TrimSpace(os.Getenv("ARENA_BEDROCK_PROXY_API_KEY")), pPayload); err == nil {
			reply, inTok, outTok = pReply, pIn, pOut
		} else {
			writeErr(w, http.StatusBadGateway, "ServiceUnavailableException", "Bedrock proxy error: "+err.Error())
			return true
		}
	} else {
		reply = generateLocalResponse(modelID, "", prompt, nil)
		outTok = estimateTokens(reply)
	}
	s.emitInvocationLog(ctx, sid, acct, reg, modelID, "InvokeModel", prompt, reply, inTok, outTok, false)
	var outObj map[string]any
	if strings.HasPrefix(modelID, "anthropic.") {
		outObj = map[string]any{
			"id":          "msg_" + randID(8),
			"type":        "message",
			"role":        "assistant",
			"model":       modelID,
			"content":     []map[string]any{{"type": "text", "text": reply}},
			"stop_reason": "end_turn",
			"usage":       map[string]any{"input_tokens": inTok, "output_tokens": outTok},
		}
	} else {
		outObj = map[string]any{
			"inputTextTokenCount": inTok,
			"results":             []map[string]any{{"tokenCount": outTok, "outputText": reply, "completionReason": "FINISH"}},
		}
	}
	if p.Operation == "InvokeModelWithResponseStream" && strings.Contains(strings.ToLower(r.Header.Get("Accept")), "application/vnd.amazon.eventstream") {
		rawOut, _ := json.Marshal(outObj)
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.WriteHeader(http.StatusOK)
		writeAWSEventStreamFrame(w, "chunk", map[string]any{"bytes": rawOut})
		return true
	}
	writeJSON(w, http.StatusOK, outObj)
	return true
}

func writeAWSEventStreamFrame(w io.Writer, eventType string, payload any) {
	body, _ := json.Marshal(payload)
	var hdrs bytes.Buffer
	writeHdr := func(k, v string) {
		hdrs.WriteByte(byte(len(k)))
		hdrs.WriteString(k)
		hdrs.WriteByte(7) // string value type
		var l [2]byte
		binary.BigEndian.PutUint16(l[:], uint16(len(v)))
		hdrs.Write(l[:])
		hdrs.WriteString(v)
	}
	writeHdr(":message-type", "event")
	writeHdr(":event-type", eventType)
	writeHdr(":content-type", "application/json")

	hdrBytes := hdrs.Bytes()
	totalLen := uint32(12 + len(hdrBytes) + len(body) + 4)
	var prelude [8]byte
	binary.BigEndian.PutUint32(prelude[0:4], totalLen)
	binary.BigEndian.PutUint32(prelude[4:8], uint32(len(hdrBytes)))
	preludeCRC := crc32.ChecksumIEEE(prelude[:])

	var frame bytes.Buffer
	frame.Write(prelude[:])
	_ = binary.Write(&frame, binary.BigEndian, preludeCRC)
	frame.Write(hdrBytes)
	frame.Write(body)
	msgCRC := crc32.ChecksumIEEE(frame.Bytes())
	_ = binary.Write(&frame, binary.BigEndian, msgCRC)
	_, _ = w.Write(frame.Bytes())
}

func (s *Service) callOpenAIProxy(ctx context.Context, baseURL, apiKey string, payload map[string]any) (string, int, int, string, error) {
	endpoint := strings.TrimRight(baseURL, "/")
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint += "/v1/chat/completions"
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", 0, 0, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return "", 0, 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := s.httpCli.Do(req)
	if err != nil {
		return "", 0, 0, "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", 0, 0, "", err
	}
	if resp.StatusCode >= 300 {
		return "", 0, 0, "", fmt.Errorf("upstream status %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", 0, 0, "", err
	}
	text := ""
	stop := "end_turn"
	if len(out.Choices) > 0 {
		text = out.Choices[0].Message.Content
		if out.Choices[0].FinishReason == "length" {
			stop = "max_tokens"
		}
	}
	inTok, outTok := out.Usage.PromptTokens, out.Usage.CompletionTokens
	if outTok == 0 {
		outTok = estimateTokens(text)
	}
	return text, inTok, outTok, stop, nil
}

func (s *Service) emitInvocationLog(ctx context.Context, sid, acct, reg, modelID, op, input, output string, inTok, outTok int, intervened bool) {
	s.mu.RLock()
	sink := s.logSink
	s.mu.RUnlock()
	if sink == nil {
		return
	}
	var cfg LoggingConfig
	if ok, _ := s.get(ctx, sid, acct, reg, kindLogging, "default", &cfg); !ok || cfg.CloudWatchConfig == nil {
		return
	}
	group, _ := cfg.CloudWatchConfig["logGroupName"].(string)
	if strings.TrimSpace(group) == "" {
		return
	}
	rec := map[string]any{
		"timestamp":           time.Now().UTC().Format(time.RFC3339),
		"accountId":           acct,
		"region":              reg,
		"modelId":             modelID,
		"operation":           op,
		"guardrailIntervened": intervened,
		"inputTokenCount":     inTok,
		"outputTokenCount":    outTok,
	}
	if cfg.TextDataDeliveryEnabled {
		rec["input"] = input
		rec["output"] = output
	}
	line, _ := json.Marshal(rec)
	stream := "aws/bedrock/modelinvocations/" + time.Now().UTC().Format("2006/01/02")
	go sink(context.WithoutCancel(ctx), sid, acct, reg, group, stream, string(line))
}

func generateLocalResponse(modelID, system, prompt string, cfg *struct {
	MaxTokens   int     `json:"maxTokens"`
	Temperature float64 `json:"temperature"`
	TopP        float64 `json:"topP"`
}) string {
	trimmed := strings.TrimSpace(prompt)
	var b strings.Builder
	b.WriteString(fmt.Sprintf("[%s — local runtime] ", modelID))
	if trimmed == "" {
		b.WriteString("Provide a prompt to receive a response. Configure ARENA_BEDROCK_BACKEND=proxy and ARENA_BEDROCK_PROXY_URL for live LLM responses (Ollama, OpenAI, vLLM, LiteLLM).")
		return b.String()
	}
	if system != "" {
		b.WriteString(fmt.Sprintf("(system context applied) "))
	}
	b.WriteString(fmt.Sprintf("Received %d-word prompt: %q. ", len(strings.Fields(trimmed)), truncate(trimmed, 180)))
	b.WriteString("To connect a live model backend, set ARENA_BEDROCK_BACKEND=proxy and ARENA_BEDROCK_PROXY_URL (OpenAI-compatible endpoint).")
	out := b.String()
	if cfg != nil && cfg.MaxTokens > 0 {
		words := strings.Fields(out)
		maxWords := max(1, cfg.MaxTokens)
		if len(words) > maxWords {
			out = strings.Join(words[:maxWords], " ")
		}
	}
	return out
}

func estimateTokens(s string) int {
	w := len(strings.Fields(s))
	if w == 0 {
		return 0
	}
	return (w*4 + 2) / 3
}

func extractAllText(v any) string {
	var parts []string
	var walk func(x any)
	walk = func(x any) {
		switch t := x.(type) {
		case string:
			parts = append(parts, t)
		case []any:
			for _, e := range t {
				walk(e)
			}
		case map[string]any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(v)
	return strings.Join(parts, " ")
}

func modelIDFromPath(escaped string) string {
	rest := strings.TrimPrefix(escaped, "/model/")
	if idx := strings.LastIndexByte(rest, '/'); idx > 0 {
		rest = rest[:idx]
	}
	return unescape(rest)
}

func pathAfter(escaped, marker string) string {
	idx := strings.Index(escaped, marker)
	if idx < 0 {
		return ""
	}
	rest := escaped[idx+len(marker):]
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		rest = rest[:slash]
	}
	return unescape(rest)
}

func unescape(s string) string {
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func randID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("X-Amzn-Errortype", code)
	writeJSON(w, status, map[string]string{"message": msg})
}
