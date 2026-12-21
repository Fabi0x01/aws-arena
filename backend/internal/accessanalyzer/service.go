package accessanalyzer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindAnalyzer = "aa_analyzer"
	kindFinding  = "aa_finding"
)

type Analyzer struct {
	Arn            string            `json:"arn"`
	Name           string            `json:"name"`
	Type           string            `json:"type"`
	Status         string            `json:"status"`
	CreatedAt      string            `json:"createdAt"`
	LastResource   string            `json:"lastResourceAnalyzed,omitempty"`
	LastAnalyzedAt string            `json:"lastResourceAnalyzedAt,omitempty"`
	Tags           map[string]string `json:"tags,omitempty"`
}

type Finding struct {
	Id             string            `json:"id"`
	AnalyzerArn    string            `json:"_analyzerArn"`
	Principal      map[string]string `json:"principal"`
	Action         []string          `json:"action"`
	Resource       string            `json:"resource"`
	ResourceType   string            `json:"resourceType"`
	ResourceOwner  string            `json:"resourceOwnerAccount"`
	Condition      map[string]string `json:"condition,omitempty"`
	IsPublic       bool              `json:"isPublic"`
	Status         string            `json:"status"` // ACTIVE, ARCHIVED, RESOLVED
	CreatedAt      string            `json:"createdAt"`
	AnalyzedAt     string            `json:"analyzedAt"`
	UpdatedAt      string            `json:"updatedAt"`
	Error          string            `json:"error,omitempty"`
	Sources        []map[string]any  `json:"sources,omitempty"`
}

type PolicyFinding struct {
	FindingType    string `json:"findingType"`
	IssueCode      string `json:"issueCode"`
	FindingDetails string `json:"findingDetails"`
	LearnMoreLink  string `json:"learnMoreLink,omitempty"`
}

type Service struct {
	db        *db.Store
	iamStore  *iam.Store
	orgsStore *orgs.Store
}

func NewService(d *db.Store, iamStore *iam.Store, orgsStore *orgs.Store) *Service {
	return &Service{db: d, iamStore: iamStore, orgsStore: orgsStore}
}

func (s *Service) put(ctx context.Context, sid, acct, reg, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx, `
		INSERT INTO dataplane_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sid, acct, reg, kind, id, string(raw), time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Service) get(ctx context.Context, sid, acct, reg, kind, id string, out any) bool {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT data_json FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id).Scan(&raw)
	if err != nil || errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return json.Unmarshal([]byte(raw), out) == nil
}

func (s *Service) del(ctx context.Context, sid, acct, reg, kind, id string) {
	_, _ = s.db.DB().ExecContext(ctx, `
		DELETE FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id)
}

func listTyped[T any](ctx context.Context, s *Service, sid, acct, reg, kind string) []T {
	rows, err := s.db.ReadDB().QueryContext(ctx, `
		SELECT data_json FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? ORDER BY id`,
		sid, acct, reg, kind)
	if err != nil {
		return []T{}
	}
	defer rows.Close()
	out := make([]T, 0)
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var v T
			if json.Unmarshal([]byte(raw), &v) == nil {
				out = append(out, v)
			}
		}
	}
	return out
}

func (s *Service) trustedAccounts(ctx context.Context, sid, acct, analyzerType string) map[string]bool {
	trusted := map[string]bool{acct: true}
	if strings.EqualFold(analyzerType, "ORGANIZATION") && s.orgsStore != nil {
		if accts, err := s.orgsStore.ListAllAccounts(ctx, sid); err == nil {
			for _, a := range accts {
				if a.Status == "" || strings.EqualFold(a.Status, "ACTIVE") {
					trusted[a.ID] = true
				}
			}
		}
	}
	return trusted
}

func (s *Service) scanAnalyzer(ctx context.Context, sid, acct, reg string, a *Analyzer) []Finding {
	now := time.Now().UTC().Format(time.RFC3339)
	trusted := s.trustedAccounts(ctx, sid, acct, a.Type)
	existing := listTyped[Finding](ctx, s, sid, acct, reg, kindFinding)
	prevMap := map[string]Finding{}
	for _, f := range existing {
		if f.AnalyzerArn == a.Arn {
			prevMap[f.Id] = f
		}
	}

	seen := map[string]bool{}
	inspectPolicy := func(resourceARN, resourceType string, doc iam.PolicyDoc) {
		for _, st := range doc.Statement {
			if !strings.EqualFold(st.Effect, "Allow") {
				continue
			}
			extPrincipals := extractExternalPrincipals(st.Principal, trusted)
			for _, ep := range extPrincipals {
				fid := findingID(a.Arn, resourceARN, ep.key, ep.val)
				seen[fid] = true
				status := "ACTIVE"
				created := now
				if prev, ok := prevMap[fid]; ok {
					created = prev.CreatedAt
					if prev.Status == "ARCHIVED" {
						status = "ARCHIVED"
					}
				}
				actions := []string(st.Action)
				if len(actions) == 0 {
					actions = []string{"*"}
				}
				f := Finding{
					Id:            fid,
					AnalyzerArn:   a.Arn,
					Principal:     map[string]string{ep.key: ep.val},
					Action:        actions,
					Resource:      resourceARN,
					ResourceType:  resourceType,
					ResourceOwner: acct,
					IsPublic:      ep.isPublic,
					Status:        status,
					CreatedAt:     created,
					AnalyzedAt:    now,
					UpdatedAt:     now,
					Sources:       []map[string]any{{"type": "POLICY"}},
				}
				_ = s.put(ctx, sid, acct, reg, kindFinding, fid, f)
				a.LastResource = resourceARN
			}
		}
	}

	if s.iamStore != nil {
		if roles, err := s.iamStore.ListPrincipalsByAccount(ctx, sid, acct, "role"); err == nil {
			for _, role := range roles {
				if role.TrustPolicy != nil {
					inspectPolicy(role.ARN, "AWS::IAM::Role", *role.TrustPolicy)
				}
			}
		}
		if resPols, err := s.iamStore.ListResourcePolicies(ctx, sid); err == nil {
			for resARN, doc := range resPols {
				inspectPolicy(resARN, inferResourceType(resARN), doc)
			}
		}
	}

	// Mark remediated findings as RESOLVED
	for fid, prev := range prevMap {
		if !seen[fid] && prev.Status == "ACTIVE" {
			prev.Status = "RESOLVED"
			prev.UpdatedAt = now
			prev.AnalyzedAt = now
			_ = s.put(ctx, sid, acct, reg, kindFinding, fid, prev)
		}
	}

	a.LastAnalyzedAt = now
	_ = s.put(ctx, sid, acct, reg, kindAnalyzer, a.Name, *a)

	all := listTyped[Finding](ctx, s, sid, acct, reg, kindFinding)
	out := make([]Finding, 0)
	for _, f := range all {
		if f.AnalyzerArn == a.Arn {
			out = append(out, f)
		}
	}
	return out
}

type extPrincipal struct {
	key      string
	val      string
	isPublic bool
}

func extractExternalPrincipals(p any, trusted map[string]bool) []extPrincipal {
	var out []extPrincipal
	checkAWS := func(val string) {
		v := strings.TrimSpace(val)
		if v == "*" {
			out = append(out, extPrincipal{key: "AWS", val: "*", isPublic: true})
			return
		}
		acct := extractAccountID(v)
		if acct != "" && !trusted[acct] {
			out = append(out, extPrincipal{key: "AWS", val: v, isPublic: false})
		}
	}
	switch x := p.(type) {
	case string:
		if strings.TrimSpace(x) == "*" {
			out = append(out, extPrincipal{key: "AWS", val: "*", isPublic: true})
		}
	case map[string]any:
		if awsP, ok := x["AWS"]; ok {
			switch a := awsP.(type) {
			case string:
				checkAWS(a)
			case []any:
				for _, it := range a {
					if s, ok := it.(string); ok {
						checkAWS(s)
					}
				}
			}
		}
		if fed, ok := x["Federated"]; ok {
			if s, ok := fed.(string); ok && strings.TrimSpace(s) == "*" {
				out = append(out, extPrincipal{key: "Federated", val: "*", isPublic: true})
			}
		}
	}
	return out
}

func extractAccountID(principal string) string {
	if len(principal) == 12 && isDigits(principal) {
		return principal
	}
	if strings.HasPrefix(principal, "arn:aws") {
		parts := strings.Split(principal, ":")
		if len(parts) >= 5 && len(parts[4]) == 12 && isDigits(parts[4]) {
			return parts[4]
		}
	}
	return ""
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return len(s) > 0
}

func inferResourceType(arn string) string {
	switch {
	case strings.HasPrefix(arn, "arn:aws:s3:"):
		return "AWS::S3::Bucket"
	case strings.HasPrefix(arn, "arn:aws:kms:"):
		return "AWS::KMS::Key"
	case strings.HasPrefix(arn, "arn:aws:sqs:"):
		return "AWS::SQS::Queue"
	case strings.HasPrefix(arn, "arn:aws:sns:"):
		return "AWS::SNS::Topic"
	case strings.HasPrefix(arn, "arn:aws:secretsmanager:"):
		return "AWS::SecretsManager::Secret"
	case strings.HasPrefix(arn, "arn:aws:lambda:"):
		return "AWS::Lambda::Function"
	case strings.HasPrefix(arn, "arn:aws:ecr:"):
		return "AWS::ECR::Repository"
	default:
		return "AWS::IAM::Role"
	}
}

func findingID(analyzerArn, resource, key, val string) string {
	sum := sha256.Sum256([]byte(analyzerArn + "|" + resource + "|" + key + "|" + val))
	return hex.EncodeToString(sum[:8])
}

func validatePolicyDoc(rawDoc string) []PolicyFinding {
	findings := make([]PolicyFinding, 0)
	if strings.TrimSpace(rawDoc) == "" {
		return append(findings, PolicyFinding{FindingType: "ERROR", IssueCode: "EMPTY_POLICY", FindingDetails: "Policy document is empty."})
	}
	var rawMap map[string]any
	if err := json.Unmarshal([]byte(rawDoc), &rawMap); err != nil {
		return append(findings, PolicyFinding{FindingType: "ERROR", IssueCode: "INVALID_JSON", FindingDetails: "Policy document is not valid JSON: " + err.Error()})
	}
	var doc iam.PolicyDoc
	if err := json.Unmarshal([]byte(rawDoc), &doc); err != nil {
		return append(findings, PolicyFinding{FindingType: "ERROR", IssueCode: "INVALID_STRUCTURE", FindingDetails: err.Error()})
	}
	if doc.Version == "" {
		findings = append(findings, PolicyFinding{FindingType: "WARNING", IssueCode: "MISSING_VERSION", FindingDetails: "Policy is missing a Version element. Specify \"2012-10-17\"."})
	} else if doc.Version != "2012-10-17" {
		findings = append(findings, PolicyFinding{FindingType: "WARNING", IssueCode: "LEGACY_VERSION", FindingDetails: "Consider upgrading Version to \"2012-10-17\"."})
	}
	if len(doc.Statement) == 0 {
		findings = append(findings, PolicyFinding{FindingType: "ERROR", IssueCode: "MISSING_STATEMENT", FindingDetails: "Policy must contain at least one Statement."})
		return findings
	}
	for i, st := range doc.Statement {
		if st.Effect != "Allow" && st.Effect != "Deny" {
			findings = append(findings, PolicyFinding{FindingType: "ERROR", IssueCode: "INVALID_EFFECT", FindingDetails: fmt.Sprintf("Statement[%d] has invalid Effect %q (must be Allow or Deny).", i, st.Effect)})
		}
		if len(st.Action) == 0 && len(st.NotAction) == 0 {
			findings = append(findings, PolicyFinding{FindingType: "ERROR", IssueCode: "MISSING_ACTION", FindingDetails: fmt.Sprintf("Statement[%d] is missing Action or NotAction.", i)})
		}
		if st.Effect == "Allow" {
			hasStarAct := containsStr(st.Action, "*")
			hasStarRes := containsStr(st.Resource, "*")
			if hasStarAct && hasStarRes {
				findings = append(findings, PolicyFinding{FindingType: "SECURITY_WARNING", IssueCode: "PASS_ADMIN_WILDCARD", FindingDetails: fmt.Sprintf("Statement[%d] grants Action:* on Resource:* (full administrator access).", i)})
			}
			for _, act := range st.Action {
				if strings.EqualFold(act, "iam:PassRole") && hasStarRes {
					findings = append(findings, PolicyFinding{FindingType: "SECURITY_WARNING", IssueCode: "PASS_ROLE_WITH_STAR_IN_RESOURCE", FindingDetails: fmt.Sprintf("Statement[%d] allows iam:PassRole on all resources (*).", i)})
				}
			}
			if st.Principal != nil && len(extractExternalPrincipals(st.Principal, map[string]bool{})) > 0 {
				for _, ep := range extractExternalPrincipals(st.Principal, map[string]bool{}) {
					if ep.isPublic && len(st.Condition) == 0 {
						findings = append(findings, PolicyFinding{FindingType: "SECURITY_WARNING", IssueCode: "PUBLIC_PRINCIPAL", FindingDetails: fmt.Sprintf("Statement[%d] allows Principal \"*\" without a Condition restricting access.", i)})
					}
				}
			}
		}
		if st.Sid == "" {
			findings = append(findings, PolicyFinding{FindingType: "SUGGESTION", IssueCode: "MISSING_SID", FindingDetails: fmt.Sprintf("Statement[%d] has no Sid identifier.", i)})
		}
	}
	return findings
}

func containsStr(list []string, target string) bool {
	for _, s := range list {
		if strings.TrimSpace(s) == target {
			return true
		}
	}
	return false
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.db == nil {
		return false
	}
	ctx, sid, acct, reg := r.Context(), caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	cleanPath := strings.TrimSuffix(r.URL.EscapedPath(), "/")

	switch p.Operation {
	case "CreateAnalyzer":
		var req struct {
			AnalyzerName string            `json:"analyzerName"`
			Type         string            `json:"type"`
			Tags         map[string]string `json:"tags"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if strings.TrimSpace(req.AnalyzerName) == "" {
			writeErr(w, 400, "ValidationException", "analyzerName is required")
			return true
		}
		if req.Type == "" {
			req.Type = "ACCOUNT"
		}
		now := time.Now().UTC().Format(time.RFC3339)
		a := Analyzer{
			Arn:       fmt.Sprintf("arn:aws:access-analyzer:%s:%s:analyzer/%s", reg, acct, req.AnalyzerName),
			Name:      req.AnalyzerName,
			Type:      req.Type,
			Status:    "ACTIVE",
			CreatedAt: now,
			Tags:      req.Tags,
		}
		_ = s.put(ctx, sid, acct, reg, kindAnalyzer, a.Name, a)
		s.scanAnalyzer(ctx, sid, acct, reg, &a)
		writeJSON(w, 200, map[string]any{"arn": a.Arn})
		return true

	case "ListAnalyzers":
		writeJSON(w, 200, map[string]any{"analyzers": listTyped[Analyzer](ctx, s, sid, acct, reg, kindAnalyzer)})
		return true

	case "GetAnalyzer":
		name := unesc(strings.TrimPrefix(cleanPath, "/analyzer/"))
		var a Analyzer
		if !s.get(ctx, sid, acct, reg, kindAnalyzer, name, &a) {
			writeErr(w, 404, "ResourceNotFoundException", "Analyzer not found: "+name)
			return true
		}
		writeJSON(w, 200, map[string]any{"analyzer": a})
		return true

	case "DeleteAnalyzer":
		name := unesc(strings.TrimPrefix(cleanPath, "/analyzer/"))
		var a Analyzer
		if s.get(ctx, sid, acct, reg, kindAnalyzer, name, &a) {
			for _, f := range listTyped[Finding](ctx, s, sid, acct, reg, kindFinding) {
				if f.AnalyzerArn == a.Arn {
					s.del(ctx, sid, acct, reg, kindFinding, f.Id)
				}
			}
		}
		s.del(ctx, sid, acct, reg, kindAnalyzer, name)
		writeJSON(w, 200, map[string]any{})
		return true

	case "StartResourceScan":
		var req struct {
			AnalyzerArn string `json:"analyzerArn"`
			ResourceArn string `json:"resourceArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		a := s.findAnalyzerByARN(ctx, sid, acct, reg, req.AnalyzerArn)
		if a == nil {
			writeErr(w, 404, "ResourceNotFoundException", "Analyzer not found")
			return true
		}
		s.scanAnalyzer(ctx, sid, acct, reg, a)
		writeJSON(w, 200, map[string]any{})
		return true

	case "ListFindings":
		var req struct {
			AnalyzerArn string `json:"analyzerArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		a := s.findAnalyzerByARN(ctx, sid, acct, reg, req.AnalyzerArn)
		if a == nil && req.AnalyzerArn != "" {
			writeJSON(w, 200, map[string]any{"findings": []Finding{}})
			return true
		}
		if a != nil {
			findings := s.scanAnalyzer(ctx, sid, acct, reg, a)
			writeJSON(w, 200, map[string]any{"findings": findings})
			return true
		}
		writeJSON(w, 200, map[string]any{"findings": listTyped[Finding](ctx, s, sid, acct, reg, kindFinding)})
		return true

	case "GetFinding":
		id := unesc(strings.TrimPrefix(cleanPath, "/finding/"))
		var f Finding
		if !s.get(ctx, sid, acct, reg, kindFinding, id, &f) {
			writeErr(w, 404, "ResourceNotFoundException", "Finding not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"finding": f})
		return true

	case "UpdateFindings":
		var req struct {
			AnalyzerArn string   `json:"analyzerArn"`
			Ids         []string `json:"ids"`
			Status      string   `json:"status"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.Status != "ACTIVE" && req.Status != "ARCHIVED" {
			writeErr(w, 400, "ValidationException", "status must be ACTIVE or ARCHIVED")
			return true
		}
		now := time.Now().UTC().Format(time.RFC3339)
		for _, id := range req.Ids {
			var f Finding
			if s.get(ctx, sid, acct, reg, kindFinding, id, &f) {
				f.Status = req.Status
				f.UpdatedAt = now
				_ = s.put(ctx, sid, acct, reg, kindFinding, id, f)
			}
		}
		writeJSON(w, 200, map[string]any{})
		return true

	case "ValidatePolicy":
		var req struct {
			PolicyDocument string `json:"policyDocument"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		writeJSON(w, 200, map[string]any{"findings": validatePolicyDoc(req.PolicyDocument)})
		return true
	}
	return false
}

func (s *Service) findAnalyzerByARN(ctx context.Context, sid, acct, reg, arn string) *Analyzer {
	for _, a := range listTyped[Analyzer](ctx, s, sid, acct, reg, kindAnalyzer) {
		if a.Arn == arn || a.Name == arn {
			cp := a
			return &cp
		}
	}
	return nil
}

func unesc(s string) string {
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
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
