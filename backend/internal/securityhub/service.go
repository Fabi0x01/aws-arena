package securityhub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type Service struct {
	db         *db.Store
	store      *Store
	iamStore   *iam.Store
	eval       *iam.Evaluator
	extraCheck func(context.Context, string, string, string) (bool, []Finding)
}

func NewService(d *db.Store, iamStore *iam.Store, eval *iam.Evaluator) *Service {
	return &Service{
		db:       d,
		store:    NewStore(d),
		iamStore: iamStore,
		eval:     eval,
	}
}

func (s *Service) SetExtraCheck(fn func(context.Context, string, string, string) (bool, []Finding)) {
	s.extraCheck = fn
}

func (s *Service) Store() *Store { return s.store }

type stringFilter struct {
	Value      string `json:"Value"`
	Comparison string `json:"Comparison"`
}

func matchStrFilters(filters []stringFilter, val string) bool {
	if len(filters) == 0 {
		return true
	}
	for _, fl := range filters {
		cmp := strings.ToUpper(strings.TrimSpace(fl.Comparison))
		switch cmp {
		case "", "EQUALS":
			if strings.EqualFold(val, fl.Value) {
				return true
			}
		case "NOT_EQUALS":
			if !strings.EqualFold(val, fl.Value) {
				return true
			}
		case "PREFIX":
			if strings.HasPrefix(strings.ToLower(val), strings.ToLower(fl.Value)) {
				return true
			}
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Service) isEnabled(ctx context.Context, sid, acct, reg string) (*HubState, bool) {
	var hs HubState
	ok, err := s.store.Get(ctx, sid, acct, reg, "hub", "state", &hs)
	if err != nil || !ok || !hs.Enabled {
		return nil, false
	}
	return &hs, true
}

func (s *Service) requireEnabled(w http.ResponseWriter, ctx context.Context, sid, acct, reg string) (*HubState, bool) {
	hs, ok := s.isEnabled(ctx, sid, acct, reg)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"Code":    "InvalidAccessException",
			"Message": "Account " + acct + " is not subscribed to AWS Security Hub",
		})
		return nil, false
	}
	return hs, true
}

func (s *Service) controlStatuses(ctx context.Context, sid, acct, reg string) map[string]ControlState {
	out := map[string]ControlState{}
	for _, c := range BuiltInControls() {
		std := "aws-foundational-security-best-practices/v/1.0.0"
		if c.Standard == "cis" {
			std = "cis-aws-foundations-benchmark/v/1.4.0"
		}
		out[c.ID] = ControlState{
			StandardsControlArn: fmt.Sprintf("arn:aws:securityhub:%s:%s:control/%s/%s", reg, acct, std, c.ID),
			ControlId:           c.ID,
			Title:               c.Title,
			Description:         c.Description,
			ControlStatus:       "ENABLED",
			SeverityRating:      c.Severity,
		}
	}
	if rows, err := s.store.List(ctx, sid, acct, reg, "control"); err == nil {
		for _, raw := range rows {
			var cs ControlState
			if json.Unmarshal(raw, &cs) == nil && cs.ControlId != "" {
				out[cs.ControlId] = cs
			}
		}
	}
	return out
}

func (s *Service) allFindings(ctx context.Context, sid, acct, reg string) []Finding {
	ctrls := s.controlStatuses(ctx, sid, acct, reg)
	enabledStds := map[string]bool{}
	if rows, err := s.store.List(ctx, sid, acct, reg, "standard"); err == nil {
		for _, row := range rows {
			var sub StandardSubscription
			if json.Unmarshal(row, &sub) == nil && strings.EqualFold(sub.StandardsStatus, "READY") {
				if sub.StandardsArn == FSBPStandardARN {
					enabledStds["fsbp"] = true
				} else if sub.StandardsArn == CISStandardARN {
					enabledStds["cis"] = true
				}
			}
		}
	}
	ctrlStd := map[string]string{}
	for _, c := range BuiltInControls() {
		ctrlStd[c.ID] = c.Standard
	}
	raw := evaluateLiveControls(ctx, s.db, s.iamStore, s.eval, sid, acct, reg, s.extraCheck)

	overrides := map[string]struct {
		Workflow Workflow `json:"Workflow"`
		Note     *Note    `json:"Note,omitempty"`
	}{}
	if rows, err := s.store.List(ctx, sid, acct, reg, "override"); err == nil {
		for _, r := range rows {
			var m struct {
				ID       string   `json:"Id"`
				Workflow Workflow `json:"Workflow"`
				Note     *Note    `json:"Note,omitempty"`
			}
			if json.Unmarshal(r, &m) == nil && m.ID != "" {
				overrides[m.ID] = struct {
					Workflow Workflow `json:"Workflow"`
					Note     *Note    `json:"Note,omitempty"`
				}{Workflow: m.Workflow, Note: m.Note}
			}
		}
	}

	out := make([]Finding, 0, len(raw))
	for _, f := range raw {
		if std, ok := ctrlStd[f.GeneratorId]; ok && !enabledStds[std] {
			continue
		}
		if cs, ok := ctrls[f.GeneratorId]; ok && strings.EqualFold(cs.ControlStatus, "DISABLED") {
			continue
		}
		if ov, ok := overrides[f.ID]; ok {
			if ov.Workflow.Status != "" {
				f.Workflow = ov.Workflow
			}
			if ov.Note != nil {
				f.Note = ov.Note
			}
		}
		out = append(out, f)
	}

	if imported, err := s.store.List(ctx, sid, acct, reg, "imported"); err == nil {
		for _, r := range imported {
			var f Finding
			if json.Unmarshal(r, &f) == nil {
				if ov, ok := overrides[f.ID]; ok {
					if ov.Workflow.Status != "" {
						f.Workflow = ov.Workflow
					}
					if ov.Note != nil {
						f.Note = ov.Note
					}
				}
				out = append(out, f)
			}
		}
	}
	return out
}

// Summary powers the Console Home Security widget when Security Hub is enabled.
func (s *Service) Summary(ctx context.Context, sid, acct, reg string) (scorePercent, failedControls, totalControls, highFindings, criticalFindings int, enabled bool) {
	if _, ok := s.isEnabled(ctx, sid, acct, reg); !ok {
		return 100, 0, 0, 0, 0, false
	}
	findings := s.allFindings(ctx, sid, acct, reg)
	failedSet := map[string]bool{}
	seenCtrls := map[string]bool{}
	for _, f := range findings {
		if strings.EqualFold(f.Workflow.Status, "SUPPRESSED") || strings.EqualFold(f.Workflow.Status, "RESOLVED") {
			continue
		}
		seenCtrls[f.GeneratorId] = true
		if strings.EqualFold(f.Compliance.Status, "FAILED") {
			failedSet[f.GeneratorId] = true
			switch strings.ToUpper(f.Severity.Label) {
			case "CRITICAL":
				criticalFindings++
			case "HIGH":
				highFindings++
			}
		}
	}
	totalControls = len(seenCtrls)
	failedControls = len(failedSet)
	if totalControls > 0 {
		passed := totalControls - failedControls
		if passed < 0 {
			passed = 0
		}
		scorePercent = (passed * 100) / totalControls
	} else {
		scorePercent = 100
	}
	return scorePercent, failedControls, totalControls, highFindings, criticalFindings, true
}

func (s *Service) enableDefaultStandards(ctx context.Context, sid, acct, reg string) {
	for _, std := range []struct {
		arn  string
		slug string
	}{
		{FSBPStandardARN, "aws-foundational-security-best-practices/v/1.0.0"},
		{CISStandardARN, "cis-aws-foundations-benchmark/v/1.4.0"},
	} {
		sub := StandardSubscription{
			StandardsSubscriptionArn: fmt.Sprintf("arn:aws:securityhub:%s:%s:subscription/%s", reg, acct, std.slug),
			StandardsArn:             std.arn,
			StandardsStatus:          "READY",
		}
		_ = s.store.Put(ctx, sid, acct, reg, "standard", sub.StandardsSubscriptionArn, sub)
	}
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, pr *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || pr == nil || pr.Service != "securityhub" {
		return false
	}
	ctx := context.Background()
	reg := pr.Region
	if reg == "" {
		reg = "us-east-1"
	}
	path := r.URL.EscapedPath()
	if path == "" {
		path = r.URL.Path
	}
	if idx := strings.Index(path, "?"); idx >= 0 {
		path = path[:idx]
	}

	switch {
	case r.Method == http.MethodPost && path == "/accounts":
		var req struct {
			EnableDefaultStandards *bool `json:"EnableDefaultStandards"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		hs := HubState{
			Enabled:      true,
			SubscribedAt: nowStr(),
			HubArn:       fmt.Sprintf("arn:aws:securityhub:%s:%s:hub/default", reg, caller.AccountID),
		}
		_ = s.store.Put(ctx, caller.SessionID, caller.AccountID, reg, "hub", "state", hs)
		if req.EnableDefaultStandards == nil || *req.EnableDefaultStandards {
			s.enableDefaultStandards(ctx, caller.SessionID, caller.AccountID, reg)
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case r.Method == http.MethodDelete && path == "/accounts":
		_ = s.store.Put(ctx, caller.SessionID, caller.AccountID, reg, "hub", "state", HubState{Enabled: false})
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case r.Method == http.MethodGet && path == "/accounts":
		hs, ok := s.requireEnabled(w, ctx, caller.SessionID, caller.AccountID, reg)
		if !ok {
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"HubArn":                  hs.HubArn,
			"SubscribedAt":            hs.SubscribedAt,
			"AutoEnableControls":      true,
			"ControlFindingGenerator": "SECURITY_CONTROL",
		})
		return true

	case r.Method == http.MethodGet && path == "/standards":
		writeJSON(w, http.StatusOK, map[string]any{
			"Standards": []map[string]string{
				{"StandardsArn": FSBPStandardARN, "Name": "AWS Foundational Security Best Practices v1.0.0"},
				{"StandardsArn": CISStandardARN, "Name": "CIS AWS Foundations Benchmark v1.4.0"},
			},
		})
		return true

	case (r.Method == http.MethodPost && path == "/standards/get") || (r.Method == http.MethodGet && path == "/standards/subscriptions"):
		if _, ok := s.requireEnabled(w, ctx, caller.SessionID, caller.AccountID, reg); !ok {
			return true
		}
		rows, _ := s.store.List(ctx, caller.SessionID, caller.AccountID, reg, "standard")
		subs := make([]StandardSubscription, 0, len(rows))
		for _, row := range rows {
			var sub StandardSubscription
			if json.Unmarshal(row, &sub) == nil {
				subs = append(subs, sub)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"StandardsSubscriptions": subs})
		return true

	case r.Method == http.MethodPost && path == "/standards/register":
		if _, ok := s.requireEnabled(w, ctx, caller.SessionID, caller.AccountID, reg); !ok {
			return true
		}
		var req struct {
			StandardsSubscriptionRequests []struct {
				StandardsArn string `json:"StandardsArn"`
			} `json:"StandardsSubscriptionRequests"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		out := make([]StandardSubscription, 0)
		for _, sr := range req.StandardsSubscriptionRequests {
			slug := sr.StandardsArn
			if idx := strings.Index(slug, "ruleset/"); idx >= 0 {
				slug = slug[idx+len("ruleset/"):]
			}
			sub := StandardSubscription{
				StandardsSubscriptionArn: fmt.Sprintf("arn:aws:securityhub:%s:%s:subscription/%s", reg, caller.AccountID, slug),
				StandardsArn:             sr.StandardsArn,
				StandardsStatus:          "READY",
			}
			_ = s.store.Put(ctx, caller.SessionID, caller.AccountID, reg, "standard", sub.StandardsSubscriptionArn, sub)
			out = append(out, sub)
		}
		writeJSON(w, http.StatusOK, map[string]any{"StandardsSubscriptions": out})
		return true

	case r.Method == http.MethodPost && path == "/standards/deregister":
		if _, ok := s.requireEnabled(w, ctx, caller.SessionID, caller.AccountID, reg); !ok {
			return true
		}
		var req struct {
			StandardsSubscriptionArns []string `json:"StandardsSubscriptionArns"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		out := make([]StandardSubscription, 0)
		for _, arn := range req.StandardsSubscriptionArns {
			_ = s.store.Delete(ctx, caller.SessionID, caller.AccountID, reg, "standard", arn)
			out = append(out, StandardSubscription{StandardsSubscriptionArn: arn, StandardsStatus: "INCOMPLETE"})
		}
		writeJSON(w, http.StatusOK, map[string]any{"StandardsSubscriptions": out})
		return true

	case (r.Method == http.MethodPost || r.Method == http.MethodGet) && strings.HasPrefix(path, "/standards/controls/"):
		if _, ok := s.requireEnabled(w, ctx, caller.SessionID, caller.AccountID, reg); !ok {
			return true
		}
		ctrls := s.controlStatuses(ctx, caller.SessionID, caller.AccountID, reg)
		out := make([]ControlState, 0, len(ctrls))
		for _, c := range BuiltInControls() {
			out = append(out, ctrls[c.ID])
		}
		writeJSON(w, http.StatusOK, map[string]any{"Controls": out})
		return true

	case r.Method == http.MethodPatch && strings.HasPrefix(path, "/standards/control/"):
		if _, ok := s.requireEnabled(w, ctx, caller.SessionID, caller.AccountID, reg); !ok {
			return true
		}
		rawARN := strings.TrimPrefix(path, "/standards/control/")
		ctrlARN, _ := url.PathUnescape(rawARN)
		ctrlID := ctrlARN
		if idx := strings.LastIndex(ctrlARN, "/"); idx >= 0 {
			ctrlID = ctrlARN[idx+1:]
		}
		var req struct {
			ControlStatus  string `json:"ControlStatus"`
			DisabledReason string `json:"DisabledReason"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		ctrls := s.controlStatuses(ctx, caller.SessionID, caller.AccountID, reg)
		cs, ok := ctrls[ctrlID]
		if !ok {
			cs = ControlState{StandardsControlArn: ctrlARN, ControlId: ctrlID, Title: ctrlID, SeverityRating: "MEDIUM"}
		}
		if req.ControlStatus != "" {
			cs.ControlStatus = strings.ToUpper(req.ControlStatus)
		}
		cs.DisabledReason = req.DisabledReason
		_ = s.store.Put(ctx, caller.SessionID, caller.AccountID, reg, "control", ctrlID, cs)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case r.Method == http.MethodPost && path == "/findings":
		if _, ok := s.requireEnabled(w, ctx, caller.SessionID, caller.AccountID, reg); !ok {
			return true
		}
		var req struct {
			Filters struct {
				SeverityLabel    []stringFilter `json:"SeverityLabel"`
				ComplianceStatus []stringFilter `json:"ComplianceStatus"`
				WorkflowStatus   []stringFilter `json:"WorkflowStatus"`
				GeneratorId      []stringFilter `json:"GeneratorId"`
				ResourceType     []stringFilter `json:"ResourceType"`
				ResourceId       []stringFilter `json:"ResourceId"`
				RecordState      []stringFilter `json:"RecordState"`
			} `json:"Filters"`
			MaxResults int `json:"MaxResults"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		all := s.allFindings(ctx, caller.SessionID, caller.AccountID, reg)
		findings := make([]Finding, 0, len(all))
		for _, f := range all {
			if !matchStrFilters(req.Filters.SeverityLabel, f.Severity.Label) ||
				!matchStrFilters(req.Filters.ComplianceStatus, f.Compliance.Status) ||
				!matchStrFilters(req.Filters.WorkflowStatus, f.Workflow.Status) ||
				!matchStrFilters(req.Filters.GeneratorId, f.GeneratorId) ||
				!matchStrFilters(req.Filters.RecordState, f.RecordState) {
				continue
			}
			if len(req.Filters.ResourceType) > 0 {
				okRes := false
				for _, res := range f.Resources {
					if matchStrFilters(req.Filters.ResourceType, res.Type) {
						okRes = true
						break
					}
				}
				if !okRes {
					continue
				}
			}
			if len(req.Filters.ResourceId) > 0 {
				okRes := false
				for _, res := range f.Resources {
					if matchStrFilters(req.Filters.ResourceId, res.ID) {
						okRes = true
						break
					}
				}
				if !okRes {
					continue
				}
			}
			findings = append(findings, f)
			if req.MaxResults > 0 && len(findings) >= req.MaxResults {
				break
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"Findings": findings})
		return true

	case r.Method == http.MethodPatch && path == "/findings/batchupdate":
		if _, ok := s.requireEnabled(w, ctx, caller.SessionID, caller.AccountID, reg); !ok {
			return true
		}
		var req struct {
			FindingIdentifiers []struct {
				ID         string `json:"Id"`
				ProductArn string `json:"ProductArn"`
			} `json:"FindingIdentifiers"`
			Workflow *Workflow `json:"Workflow"`
			Note     *Note     `json:"Note"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		processed := make([]map[string]string, 0, len(req.FindingIdentifiers))
		for _, fi := range req.FindingIdentifiers {
			ov := map[string]any{"Id": fi.ID}
			var existing map[string]any
			if ok, _ := s.store.Get(ctx, caller.SessionID, caller.AccountID, reg, "override", fi.ID, &existing); ok && existing != nil {
				ov = existing
				ov["Id"] = fi.ID
			}
			if req.Workflow != nil {
				ov["Workflow"] = req.Workflow
			}
			if req.Note != nil {
				n := *req.Note
				if n.UpdatedAt == "" {
					n.UpdatedAt = nowStr()
				}
				ov["Note"] = n
			}
			_ = s.store.Put(ctx, caller.SessionID, caller.AccountID, reg, "override", fi.ID, ov)
			processed = append(processed, map[string]string{"Id": fi.ID, "ProductArn": fi.ProductArn})
		}
		writeJSON(w, http.StatusOK, map[string]any{"ProcessedFindings": processed, "UnprocessedFindings": []any{}})
		return true

	case r.Method == http.MethodPost && path == "/findings/import":
		if _, ok := s.requireEnabled(w, ctx, caller.SessionID, caller.AccountID, reg); !ok {
			return true
		}
		var req struct {
			Findings []Finding `json:"Findings"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		for _, f := range req.Findings {
			if f.Workflow.Status == "" {
				f.Workflow.Status = "NEW"
			}
			if f.AwsAccountId == "" {
				f.AwsAccountId = caller.AccountID
			}
			if f.Region == "" {
				f.Region = reg
			}
			_ = s.store.Put(ctx, caller.SessionID, caller.AccountID, reg, "imported", f.ID, f)
		}
		writeJSON(w, http.StatusOK, map[string]any{"FailedCount": 0, "SuccessCount": len(req.Findings), "FailedFindings": []any{}})
		return true

	case r.Method == http.MethodPost && path == "/insights/get":
		if _, ok := s.requireEnabled(w, ctx, caller.SessionID, caller.AccountID, reg); !ok {
			return true
		}
		findings := s.allFindings(ctx, caller.SessionID, caller.AccountID, reg)
		bySev := map[string]int{}
		for _, f := range findings {
			if strings.EqualFold(f.Compliance.Status, "FAILED") {
				bySev[strings.ToUpper(f.Severity.Label)]++
			}
		}
		insights := []map[string]any{
			{
				"InsightArn":        fmt.Sprintf("arn:aws:securityhub:%s:%s:insight/default/severity", reg, caller.AccountID),
				"Name":              "Failed findings by severity",
				"GroupByAttribute":  "SeverityLabel",
				"ResultValuesCount": bySev,
			},
		}
		if raws, err := s.store.List(ctx, caller.SessionID, caller.AccountID, reg, "insight"); err == nil {
			for _, raw := range raws {
				var ins map[string]any
				if json.Unmarshal(raw, &ins) == nil {
					insights = append(insights, ins)
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"Insights": insights})
		return true

	case r.Method == http.MethodPost && path == "/insights":
		if _, ok := s.requireEnabled(w, ctx, caller.SessionID, caller.AccountID, reg); !ok {
			return true
		}
		var req struct {
			Name             string         `json:"Name"`
			Filters          map[string]any `json:"Filters"`
			GroupByAttribute string         `json:"GroupByAttribute"`
		}
		if err := json.Unmarshal(pr.RawBody, &req); err != nil || req.Name == "" || req.GroupByAttribute == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"Message": "Name and GroupByAttribute are required"})
			return true
		}
		id := fmt.Sprintf("ins-%d", time.Now().UnixNano())
		arn := fmt.Sprintf("arn:aws:securityhub:%s:%s:insight/%s/custom/%s", reg, caller.AccountID, caller.AccountID, id)
		ins := map[string]any{
			"InsightArn":       arn,
			"Name":             req.Name,
			"Filters":          req.Filters,
			"GroupByAttribute": req.GroupByAttribute,
		}
		_ = s.store.Put(ctx, caller.SessionID, caller.AccountID, reg, "insight", arn, ins)
		writeJSON(w, http.StatusOK, map[string]any{"InsightArn": arn})
		return true

	case r.Method == http.MethodGet && strings.HasPrefix(path, "/insights/results/"):
		if _, ok := s.requireEnabled(w, ctx, caller.SessionID, caller.AccountID, reg); !ok {
			return true
		}
		arn := strings.TrimPrefix(path, "/insights/results/")
		var ins map[string]any
		if ok, _ := s.store.Get(ctx, caller.SessionID, caller.AccountID, reg, "insight", arn, &ins); !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"Message": "Insight not found"})
			return true
		}
		groupBy, _ := ins["GroupByAttribute"].(string)
		counts := map[string]int{}
		for _, f := range s.allFindings(ctx, caller.SessionID, caller.AccountID, reg) {
			key := ""
			switch groupBy {
			case "SeverityLabel":
				key = f.Severity.Label
			case "ComplianceStatus":
				key = f.Compliance.Status
			case "WorkflowStatus":
				key = f.Workflow.Status
			case "GeneratorId":
				key = f.GeneratorId
			case "ResourceType":
				if len(f.Resources) > 0 {
					key = f.Resources[0].Type
				}
			default:
				key = f.Region
			}
			if key == "" {
				key = "UNKNOWN"
			}
			counts[key]++
		}
		vals := make([]map[string]any, 0, len(counts))
		for k, c := range counts {
			vals = append(vals, map[string]any{"GroupByAttributeValue": k, "Count": c})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"InsightResults": map[string]any{
				"InsightArn":       arn,
				"GroupByAttribute": groupBy,
				"ResultValues":     vals,
			},
		})
		return true

	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/insights/"):
		arn := strings.TrimPrefix(path, "/insights/")
		_ = s.store.Delete(ctx, caller.SessionID, caller.AccountID, reg, "insight", arn)
		writeJSON(w, http.StatusOK, map[string]any{"InsightArn": arn})
		return true

	case r.Method == http.MethodPost && path == "/actionTargets":
		if _, ok := s.requireEnabled(w, ctx, caller.SessionID, caller.AccountID, reg); !ok {
			return true
		}
		var req struct {
			Name        string `json:"Name"`
			Description string `json:"Description"`
			Id          string `json:"Id"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		if req.Id == "" {
			req.Id = req.Name
		}
		arn := fmt.Sprintf("arn:aws:securityhub:%s:%s:action/custom/%s", reg, caller.AccountID, req.Id)
		at := map[string]string{"ActionTargetArn": arn, "Name": req.Name, "Description": req.Description}
		_ = s.store.Put(ctx, caller.SessionID, caller.AccountID, reg, "action_target", arn, at)
		writeJSON(w, http.StatusOK, map[string]any{"ActionTargetArn": arn})
		return true

	case r.Method == http.MethodPost && path == "/actionTargets/get":
		raws, _ := s.store.List(ctx, caller.SessionID, caller.AccountID, reg, "action_target")
		list := make([]map[string]string, 0, len(raws))
		for _, raw := range raws {
			var at map[string]string
			if json.Unmarshal(raw, &at) == nil {
				list = append(list, at)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ActionTargets": list})
		return true

	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/actionTargets/"):
		arn := strings.TrimPrefix(path, "/actionTargets/")
		_ = s.store.Delete(ctx, caller.SessionID, caller.AccountID, reg, "action_target", arn)
		writeJSON(w, http.StatusOK, map[string]any{"ActionTargetArn": arn})
		return true
	}

	writeJSON(w, http.StatusBadRequest, map[string]string{"Message": "unsupported securityhub route: " + r.Method + " " + path})
	return true
}
