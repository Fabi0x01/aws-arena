package arena

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/registry"
	"gopkg.in/yaml.v3"
)

type StoredCustomScenario struct {
	ID             string           `json:"id"`
	Source         string           `json:"source"`
	YAMLText       string           `json:"yaml_text"`
	Envelope       ScenarioEnvelope `json:"envelope"`
	ProveOutStatus string           `json:"proveout_status"`
	ProveOutReport *ProveOutReport  `json:"proveout_report,omitempty"`
	CreatedAt      string           `json:"created_at"`
	UpdatedAt      string           `json:"updated_at"`
}

type CustomScenarioStore struct {
	db *db.Store
}

func NewCustomScenarioStore(d *db.Store) *CustomScenarioStore {
	return &CustomScenarioStore{db: d}
}

func (s *CustomScenarioStore) List(ctx context.Context) ([]StoredCustomScenario, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.DB().QueryContext(ctx,
		`SELECT id, source, yaml_text, envelope_json, proveout_status, proveout_report_json, created_at, updated_at
		 FROM custom_scenarios ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoredCustomScenario
	for rows.Next() {
		var rec StoredCustomScenario
		var envJSON, repJSON string
		if err := rows.Scan(&rec.ID, &rec.Source, &rec.YAMLText, &envJSON, &rec.ProveOutStatus, &repJSON, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(envJSON), &rec.Envelope)
		rec.Envelope.Source = rec.Source
		rec.Envelope.ProveOutStatus = rec.ProveOutStatus
		if repJSON != "" {
			var rep ProveOutReport
			if json.Unmarshal([]byte(repJSON), &rep) == nil {
				rec.ProveOutReport = &rep
			}
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *CustomScenarioStore) Get(ctx context.Context, id string) (*StoredCustomScenario, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	var rec StoredCustomScenario
	var envJSON, repJSON string
	err := s.db.DB().QueryRowContext(ctx,
		`SELECT id, source, yaml_text, envelope_json, proveout_status, proveout_report_json, created_at, updated_at
		 FROM custom_scenarios WHERE id=?`, id,
	).Scan(&rec.ID, &rec.Source, &rec.YAMLText, &envJSON, &rec.ProveOutStatus, &repJSON, &rec.CreatedAt, &rec.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(envJSON), &rec.Envelope)
	rec.Envelope.Source = rec.Source
	rec.Envelope.ProveOutStatus = rec.ProveOutStatus
	if repJSON != "" {
		var rep ProveOutReport
		if json.Unmarshal([]byte(repJSON), &rep) == nil {
			rec.ProveOutReport = &rep
		}
	}
	return &rec, nil
}

func (s *CustomScenarioStore) Save(ctx context.Context, source, yamlText string, env ScenarioEnvelope, rep *ProveOutReport) error {
	if source == "" {
		source = "custom"
	}
	env.Source = source
	status := "unverified"
	repJSON := ""
	if rep != nil {
		if rep.Passed {
			status = "passed"
		} else {
			status = "failed"
		}
		b, _ := json.Marshal(rep)
		repJSON = string(b)
	}
	env.ProveOutStatus = status
	envJSON, err := json.Marshal(env)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = s.db.DB().ExecContext(ctx,
		`INSERT INTO custom_scenarios (id, source, yaml_text, envelope_json, proveout_status, proveout_report_json, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   source=excluded.source,
		   yaml_text=excluded.yaml_text,
		   envelope_json=excluded.envelope_json,
		   proveout_status=excluded.proveout_status,
		   proveout_report_json=excluded.proveout_report_json,
		   updated_at=excluded.updated_at`,
		env.ID, source, yamlText, string(envJSON), status, repJSON, now, now,
	)
	return err
}

func (s *CustomScenarioStore) Delete(ctx context.Context, id string) error {
	res, err := s.db.DB().ExecContext(ctx, `DELETE FROM custom_scenarios WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("custom scenario not found: %s", id)
	}
	return nil
}

type StudioGenerateRequest struct {
	Provider      string   `json:"provider"` // offline-template | gemini | openai | anthropic | openai-compatible
	APIKey        string   `json:"api_key,omitempty"`
	Model         string   `json:"model,omitempty"`
	BaseURL       string   `json:"base_url,omitempty"`
	Prompt        string   `json:"prompt"`
	Domain        string   `json:"domain,omitempty"`
	Difficulty    string   `json:"difficulty,omitempty"`
	CertTracks    []string `json:"cert_tracks,omitempty"`
	AutoProveOut  bool     `json:"auto_prove_out,omitempty"`
}

type StudioGenerateResponse struct {
	YAMLText string           `json:"yaml_text"`
	Envelope ScenarioEnvelope `json:"envelope"`
	Attempts int              `json:"attempts"`
	Errors   []string         `json:"validation_errors,omitempty"`
	ProveOut *ProveOutReport  `json:"proveout_report,omitempty"`
}

type LLMProvider interface {
	Generate(ctx context.Context, systemPrompt, userPrompt string) (string, error)
}

func ValidateLLMBaseURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid base_url: must be http(s) URL")
	}
	host := u.Hostname()
	port := u.Port()
	if host == "169.254.169.254" || strings.EqualFold(host, "metadata.google.internal") {
		return fmt.Errorf("forbidden base_url host %q", host)
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLinkLocalUnicast() {
		return fmt.Errorf("forbidden link-local base_url %q", host)
	}
	if port == "4566" || port == "4568" || port == "4569" || port == "8080" {
		return fmt.Errorf("forbidden base_url port %s (control-plane port)", port)
	}
	return nil
}

func BuildStudioSystemPrompt(reg *registry.Registry) string {
	var b strings.Builder
	b.WriteString("You are the AWS Arena Scenario Author. Return ONLY valid YAML for a single ScenarioEnvelope (no markdown fences, no commentary).\n")
	b.WriteString("Required fields: id (slug), title, domain, difficulty (easy|medium|hard), summary, cert_tracks, estimated_minutes, regions: [us-east-1], starting_principal: arn:aws:iam::111111111111:role/ArenaAdmin, briefing, hints, setup_steps, solution_steps, checks.\n")
	b.WriteString("Supported check types: aws_resource_assert, iam_simulate_call, vpc_probe, ec2_exec_assert, lambda_invoke_assert, kms_crypto_assert, dns_resolve_assert.\n")
	b.WriteString("Supported aws_resource_assert kinds: sg (expect=ingress_tcp_80 or port/protocol/source_sg_id), nacl (expect=egress_ephemeral), vpce (service, route_table_id), vpc_peering (status, vpc_id), route (vpc_id/route_table_id, destination_cidr, target_prefix), ebs_attached (volume_id/instance_id), alb_target_health (target_group_name), alb_rule (listener_arn/path_pattern), lambda_event_source (function_name), ssm_ready (instance_id), ssm_parameter (name), log_group (name), cloudtrail_audit (service, action), secret (name), s3_bucket (name), dynamodb_table (name), sqs_queue (name), sns_subscription (topic_arn/protocol), kinesis_stream (name), cognito_client (user_pool_id), org_account (name), org_account_ou (account_name, parent_ou_name), org_scp (name), ct_control (control_id), ct_compliance (control_id), ecr:repository (name), ecs:service (cluster, service), eks:access_entry (cluster, principal_arn, policy_arn).\n")
	if reg != nil {
		b.WriteString("Supported AWS operations (ONLY use these):\n")
		for _, svc := range reg.Services() {
			ops := make([]string, 0, len(svc.Operations))
			for _, op := range svc.Operations {
				ops = append(ops, op.Name)
			}
			fmt.Fprintf(&b, "- %s: %s\n", svc.ID, strings.Join(ops, ", "))
		}
	}
	return b.String()
}

func stripYAMLCodeFences(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "```") {
		if idx := strings.IndexByte(s, '\n'); idx >= 0 {
			s = s[idx+1:]
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
	}
	return strings.TrimSpace(s)
}

func generateOfflineTemplate(req StudioGenerateRequest) string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	suffix := hex.EncodeToString(b)
	dom := strings.ToLower(strings.TrimSpace(req.Domain))
	diff := strings.TrimSpace(req.Difficulty)
	if diff == "" {
		diff = "medium"
	}
	tracks := req.CertTracks
	if len(tracks) == 0 {
		tracks = []string{"SAA-C03"}
	}
	title := strings.TrimSpace(req.Prompt)
	if len(title) > 72 {
		title = title[:72]
	}
	if title == "" {
		title = "Generated Troubleshooting Lab"
	}

	var env ScenarioEnvelope
	switch {
	case strings.Contains(dom, "iam") || strings.Contains(dom, "security") || strings.Contains(strings.ToLower(req.Prompt), "iam"):
		env = ScenarioEnvelope{
			ID:                "ai-iam-" + suffix,
			Title:             title,
			Domain:            "Security",
			Difficulty:        diff,
			Summary:           "Auto-generated IAM least-privilege troubleshooting lab removing an explicit deny blocking S3 reads.",
			CertTracks:        tracks,
			EstimatedMinutes:  15,
			Regions:           []string{"us-east-1"},
			StartingPrincipal: "arn:aws:iam::111111111111:role/ArenaAdmin",
			Briefing:          "Prompt: " + title + "\n\nRole `AppReaderRole` has an inline explicit Deny on `s3:GetObject`. Fix the IAM policy so reads succeed.",
			Hints:             []string{"Inspect inline policies attached to AppReaderRole.", "Delete or replace the explicit Deny policy."},
			SetupSteps: []ActionStep{
				{ID: "role", Type: "aws.call", Service: "iam", Action: "CreateRole", Params: map[string]any{"RoleName": "AppReaderRole", "AssumeRolePolicyDocument": `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"*"},"Action":"sts:AssumeRole"}]}`}},
				{ID: "allow", Type: "aws.call", Service: "iam", Action: "PutRolePolicy", Params: map[string]any{"RoleName": "AppReaderRole", "PolicyName": "AllowS3", "PolicyDocument": `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"*"}]}`}},
				{ID: "deny", Type: "aws.call", Service: "iam", Action: "PutRolePolicy", Params: map[string]any{"RoleName": "AppReaderRole", "PolicyName": "BrokenDeny", "PolicyDocument": `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Action":"s3:GetObject","Resource":"*"}]}`}},
			},
			SolutionSteps: []ActionStep{
				{ID: "fix", Type: "aws.call", Service: "iam", Action: "DeleteRolePolicy", Params: map[string]any{"RoleName": "AppReaderRole", "PolicyName": "BrokenDeny"}},
			},
			Checks: []CheckSpec{
				{ID: "sim_get", Label: "AppReaderRole can call s3:GetObject", Type: "iam_simulate_call", Params: map[string]any{"principal_arn": "arn:aws:iam::111111111111:role/AppReaderRole", "action": "s3:GetObject", "resource": "arn:aws:s3:::demo-bucket/*"}},
			},
		}
	case strings.Contains(dom, "serverless") || strings.Contains(strings.ToLower(req.Prompt), "dynamodb") || strings.Contains(strings.ToLower(req.Prompt), "sqs"):
		env = ScenarioEnvelope{
			ID:                "ai-serverless-" + suffix,
			Title:             title,
			Domain:            "Serverless",
			Difficulty:        diff,
			Summary:           "Auto-generated private VPC Gateway Endpoint lab restoring DynamoDB access from an isolated subnet.",
			CertTracks:        tracks,
			EstimatedMinutes:  15,
			Regions:           []string{"us-east-1"},
			StartingPrincipal: "arn:aws:iam::111111111111:role/ArenaAdmin",
			Briefing:          "Prompt: " + title + "\n\nAn isolated private subnet needs a Gateway VPC Endpoint for DynamoDB attached to its route table.",
			Hints:             []string{"Find the VPC and main route table.", "Create a Gateway VPC Endpoint for com.amazonaws.us-east-1.dynamodb."},
			SetupSteps: []ActionStep{
				{ID: "vpc", Type: "aws.call", Service: "ec2", Action: "CreateVpc", Params: map[string]any{"CidrBlock": "10.88.0.0/16"}, Save: map[string]string{"vpc_id": "VpcId"}},
				{ID: "sub", Type: "aws.call", Service: "ec2", Action: "CreateSubnet", Params: map[string]any{"VpcId": "{{vpc_id}}", "CidrBlock": "10.88.1.0/24"}},
				{ID: "rtb", Type: "aws.call", Service: "ec2", Action: "CreateRouteTable", Params: map[string]any{"VpcId": "{{vpc_id}}"}, Save: map[string]string{"rtb_id": "RouteTableId"}},
			},
			SolutionSteps: []ActionStep{
				{ID: "vpce", Type: "aws.call", Service: "ec2", Action: "CreateVpcEndpoint", Params: map[string]any{"VpcId": "{{vpc_id}}", "ServiceName": "com.amazonaws.us-east-1.dynamodb", "VpcEndpointType": "Gateway", "RouteTableId.1": "{{rtb_id}}"}},
			},
			Checks: []CheckSpec{
				{ID: "ddb_vpce", Label: "Gateway VPC Endpoint for DynamoDB attached to route table", Type: "aws_resource_assert", Params: map[string]any{"kind": "vpce", "service": "com.amazonaws.us-east-1.dynamodb", "route_table_id": "{{rtb_id}}"}},
			},
		}
	default:
		env = ScenarioEnvelope{
			ID:                "ai-vpc-" + suffix,
			Title:             title,
			Domain:            "Networking",
			Difficulty:        diff,
			Summary:           "Auto-generated VPC Security Group lab restoring inbound HTTP/80 access.",
			CertTracks:        tracks,
			EstimatedMinutes:  15,
			Regions:           []string{"us-east-1"},
			StartingPrincipal: "arn:aws:iam::111111111111:role/ArenaAdmin",
			Briefing:          "Prompt: " + title + "\n\nSecurity group `ai-web-sg` blocks inbound TCP/80 traffic. Authorize inbound TCP/80 to restore connectivity.",
			Hints:             []string{"Inspect security group ai-web-sg.", "Authorize inbound TCP port 80 from 0.0.0.0/0."},
			SetupSteps: []ActionStep{
				{ID: "vpc", Type: "aws.call", Service: "ec2", Action: "CreateVpc", Params: map[string]any{"CidrBlock": "10.89.0.0/16"}, Save: map[string]string{"vpc_id": "VpcId"}},
				{ID: "sub", Type: "aws.call", Service: "ec2", Action: "CreateSubnet", Params: map[string]any{"VpcId": "{{vpc_id}}", "CidrBlock": "10.89.1.0/24"}},
				{ID: "sg", Type: "aws.call", Service: "ec2", Action: "CreateSecurityGroup", Params: map[string]any{"VpcId": "{{vpc_id}}", "GroupName": "ai-web-sg", "GroupDescription": "AI generated web SG"}, Save: map[string]string{"sg_id": "GroupId"}},
			},
			SolutionSteps: []ActionStep{
				{ID: "allow80", Type: "aws.call", Service: "ec2", Action: "AuthorizeSecurityGroupIngress", Params: map[string]any{"GroupId": "{{sg_id}}", "IpProtocol": "tcp", "FromPort": "80", "ToPort": "80", "CidrIp": "0.0.0.0/0"}},
			},
			Checks: []CheckSpec{
				{ID: "sg80", Label: "Security Group ai-web-sg allows inbound TCP/80", Type: "aws_resource_assert", Params: map[string]any{"kind": "sg", "id": "{{sg_id}}", "expect": "ingress_tcp_80"}},
			},
		}
	}
	raw, _ := yaml.Marshal(env)
	return string(raw)
}

type httpLLMProvider struct {
	kind    string
	apiKey  string
	model   string
	baseURL string
	client  *http.Client
}

func (p *httpLLMProvider) Generate(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
	if p.apiKey == "" && p.kind != "openai-compatible" {
		return "", fmt.Errorf("api_key is required for provider %s", p.kind)
	}
	switch p.kind {
	case "gemini":
		model := p.model
		if model == "" {
			model = "gemini-2.5-flash"
		}
		endpoint := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent?key=%s", url.PathEscape(model), url.QueryEscape(p.apiKey))
		body, _ := json.Marshal(map[string]any{
			"systemInstruction": map[string]any{"parts": []map[string]string{{"text": systemPrompt}}},
			"contents":          []map[string]any{{"role": "user", "parts": []map[string]string{{"text": userPrompt}}}},
		})
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		return doLLMRequest(p.client, req, func(raw []byte) (string, error) {
			var out struct {
				Candidates []struct {
					Content struct {
						Parts []struct{ Text string `json:"text"` } `json:"parts"`
					} `json:"content"`
				} `json:"candidates"`
			}
			if err := json.Unmarshal(raw, &out); err != nil || len(out.Candidates) == 0 || len(out.Candidates[0].Content.Parts) == 0 {
				return "", fmt.Errorf("unexpected Gemini response")
			}
			return out.Candidates[0].Content.Parts[0].Text, nil
		})
	case "anthropic":
		model := p.model
		if model == "" {
			model = "claude-3-5-sonnet-latest"
		}
		body, _ := json.Marshal(map[string]any{
			"model":      model,
			"max_tokens": 4096,
			"system":     systemPrompt,
			"messages":   []map[string]string{{"role": "user", "content": userPrompt}},
		})
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.anthropic.com/v1/messages", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-key", p.apiKey)
		req.Header.Set("anthropic-version", "2023-06-01")
		return doLLMRequest(p.client, req, func(raw []byte) (string, error) {
			var out struct {
				Content []struct{ Text string `json:"text"` } `json:"content"`
			}
			if err := json.Unmarshal(raw, &out); err != nil || len(out.Content) == 0 {
				return "", fmt.Errorf("unexpected Anthropic response")
			}
			return out.Content[0].Text, nil
		})
	default: // openai | openai-compatible
		base := "https://api.openai.com/v1"
		if p.kind == "openai-compatible" && strings.TrimSpace(p.baseURL) != "" {
			if err := ValidateLLMBaseURL(p.baseURL); err != nil {
				return "", err
			}
			base = strings.TrimRight(p.baseURL, "/")
		}
		model := p.model
		if model == "" {
			model = "gpt-4o-mini"
		}
		body, _ := json.Marshal(map[string]any{
			"model": model,
			"messages": []map[string]string{
				{"role": "system", "content": systemPrompt},
				{"role": "user", "content": userPrompt},
			},
		})
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat/completions", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if p.apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+p.apiKey)
		}
		return doLLMRequest(p.client, req, func(raw []byte) (string, error) {
			var out struct {
				Choices []struct {
					Message struct{ Content string `json:"content"` } `json:"message"`
				} `json:"choices"`
			}
			if err := json.Unmarshal(raw, &out); err != nil || len(out.Choices) == 0 {
				return "", fmt.Errorf("unexpected OpenAI-compatible response")
			}
			return out.Choices[0].Message.Content, nil
		})
	}
}

func doLLMRequest(client *http.Client, req *http.Request, parse func([]byte) (string, error)) (string, error) {
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("LLM provider returned HTTP %d", resp.StatusCode)
	}
	return parse(raw)
}

func NewLLMProvider(req StudioGenerateRequest) (LLMProvider, error) {
	switch strings.ToLower(strings.TrimSpace(req.Provider)) {
	case "", "offline-template":
		return &offlineProvider{req: req}, nil
	case "gemini", "openai", "anthropic", "openai-compatible":
		if req.Provider == "openai-compatible" && req.BaseURL != "" {
			if err := ValidateLLMBaseURL(req.BaseURL); err != nil {
				return nil, err
			}
		}
		return &httpLLMProvider{
			kind:    strings.ToLower(strings.TrimSpace(req.Provider)),
			apiKey:  req.APIKey,
			model:   req.Model,
			baseURL: req.BaseURL,
		}, nil
	default:
		return nil, fmt.Errorf("unsupported provider %q", req.Provider)
	}
}

type offlineProvider struct{ req StudioGenerateRequest }

func (o *offlineProvider) Generate(_ context.Context, _, _ string) (string, error) {
	return generateOfflineTemplate(o.req), nil
}

// GenerateAndValidateScenario runs the LLM provider with up to 2 auto-repair retries
// when static validation or Live Prove-Out fails.
func GenerateAndValidateScenario(ctx context.Context, provider LLMProvider, reg *registry.Registry, sm *SessionManager, runner *Runner, req StudioGenerateRequest) (StudioGenerateResponse, error) {
	sys := BuildStudioSystemPrompt(reg)
	user := fmt.Sprintf("Domain: %s\nDifficulty: %s\nCert tracks: %s\nGoal: %s\n",
		req.Domain, req.Difficulty, strings.Join(req.CertTracks, ", "), req.Prompt)

	var out StudioGenerateResponse
	for attempt := 1; attempt <= 3; attempt++ {
		out.Attempts = attempt
		text, err := provider.Generate(ctx, sys, user)
		if err != nil {
			return out, err
		}
		cleaned := stripYAMLCodeFences(text)
		out.YAMLText = cleaned
		env, err := ParseScenarioYAML([]byte(cleaned), "ai-studio")
		if err != nil {
			out.Errors = []string{err.Error()}
			user += "\nPrevious YAML failed to parse: " + err.Error() + "\nReturn corrected YAML only.\n"
			continue
		}
		errs := ValidateScenarioEnvelope(env, reg)
		out.Envelope = env
		out.Errors = errs
		if len(errs) > 0 {
			user += "\nPrevious YAML failed validation: " + strings.Join(errs, "; ") + "\nReturn corrected YAML only.\n"
			continue
		}
		if req.AutoProveOut && sm != nil && runner != nil {
			rep := ProveOutScenario(ctx, sm, runner, reg, env)
			out.ProveOut = &rep
			if !rep.Passed && rep.Error != ErrSessionActive.Error() {
				user += "\nPrevious YAML failed Live Prove-Out: " + rep.Error + "\nReturn corrected YAML only.\n"
				continue
			}
		}
		return out, nil
	}
	return out, nil
}
