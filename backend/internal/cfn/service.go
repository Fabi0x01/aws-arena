package cfn

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const cfnXMLNS = "http://cloudformation.amazonaws.com/doc/2010-05-15/"

type AccountCallerProvider func(ctx context.Context, sid, acct string) (*sts.CallerIdentity, error)

// Service implements Go-authoritative AWS CloudFormation (Query XML).
type Service struct {
	store               *Store
	gw                  *gateway.Gateway
	stsSvc              *sts.Service
	callerProvider      func(sid string) *sts.CallerIdentity
	assumeAccountCaller AccountCallerProvider
	customProvisioner   ProvisionerFunc
	deleteHook          func(ctx context.Context, caller *sts.CallerIdentity, reg string, res *StackResource)
}

func NewService(d *db.Store, gw *gateway.Gateway, stsSvc *sts.Service, callerProvider func(sid string) *sts.CallerIdentity, assume AccountCallerProvider) *Service {
	return &Service{
		store:               NewStore(d),
		gw:                  gw,
		stsSvc:              stsSvc,
		callerProvider:      callerProvider,
		assumeAccountCaller: assume,
	}
}

func shortID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func uuidLike() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func parseForm(r *http.Request, body []byte) url.Values {
	vals := url.Values{}
	if parsed, err := url.ParseQuery(string(body)); err == nil {
		for k, vs := range parsed {
			vals[k] = append(vals[k], vs...)
		}
	}
	for k, vs := range r.URL.Query() {
		if _, exists := vals[k]; !exists {
			vals[k] = append(vals[k], vs...)
		}
	}
	return vals
}

func parseParams(vals url.Values) []StackParam {
	keys := map[string]string{}
	pvals := map[string]string{}
	for k, vs := range vals {
		if len(vs) == 0 || !strings.HasPrefix(k, "Parameters.member.") {
			continue
		}
		rest := strings.TrimPrefix(k, "Parameters.member.")
		parts := strings.Split(rest, ".")
		if len(parts) != 2 {
			continue
		}
		if parts[1] == "ParameterKey" {
			keys[parts[0]] = vs[0]
		} else if parts[1] == "ParameterValue" {
			pvals[parts[0]] = vs[0]
		}
	}
	var out []StackParam
	for idx, pk := range keys {
		out = append(out, StackParam{ParameterKey: pk, ParameterValue: pvals[idx]})
	}
	return out
}

func parseList(vals url.Values, prefix string) []string {
	var out []string
	for k, vs := range vals {
		if strings.HasPrefix(k, prefix) && len(vs) > 0 && vs[0] != "" {
			out = append(out, vs[0])
		}
	}
	return out
}

func parseTags(vals url.Values) []StackTag {
	keys := map[string]string{}
	tvals := map[string]string{}
	for k, vs := range vals {
		if len(vs) == 0 || !strings.HasPrefix(k, "Tags.member.") {
			continue
		}
		rest := strings.TrimPrefix(k, "Tags.member.")
		parts := strings.Split(rest, ".")
		if len(parts) != 2 {
			continue
		}
		if parts[1] == "Key" {
			keys[parts[0]] = vs[0]
		} else if parts[1] == "Value" {
			tvals[parts[0]] = vs[0]
		}
	}
	var out []StackTag
	for idx, tk := range keys {
		out = append(out, StackTag{Key: tk, Value: tvals[idx]})
	}
	return out
}

func xmlEsc(s string) string {
	var b bytesBuf
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

type bytesBuf = strings.Builder

func writeCFNXML(w http.ResponseWriter, code int, op, inner string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(code)
	_, _ = fmt.Fprintf(w, `<%sResponse xmlns="%s"><%sResult>%s</%sResult><ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata></%sResponse>`, op, cfnXMLNS, op, inner, op, uuidLike(), op)
}

func writeCFNErr(w http.ResponseWriter, code int, errCode, msg string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(code)
	_, _ = fmt.Fprintf(w, `<ErrorResponse xmlns="%s"><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error><RequestId>%s</RequestId></ErrorResponse>`, cfnXMLNS, xmlEsc(errCode), xmlEsc(msg), uuidLike())
}

func (s *Service) collectExports(ctx context.Context, sid, acct, reg string) map[string]string {
	out := map[string]string{}
	stacks, err := s.store.ListStacks(ctx, sid, acct, reg, false)
	if err != nil {
		return out
	}
	for _, st := range stacks {
		for _, o := range st.Outputs {
			if o.ExportName != "" {
				out[o.ExportName] = o.OutputValue
			}
		}
	}
	return out
}

func (s *Service) resolveCallerForStack(ctx context.Context, caller *sts.CallerIdentity, roleARN string) *sts.CallerIdentity {
	if roleARN != "" && s.stsSvc != nil {
		if assumed, err := s.stsSvc.AssumeRoleInternal(ctx, caller, roleARN, "cfn-stack", "", "", 900); err == nil && assumed != nil {
			return assumed
		}
	}
	return caller
}

func (s *Service) resolveTemplateBody(ctx context.Context, caller *sts.CallerIdentity, reg, body, tplURL string) (string, error) {
	if strings.TrimSpace(body) != "" {
		return body, nil
	}
	tplURL = strings.TrimSpace(tplURL)
	if tplURL == "" {
		return "", nil
	}
	var bucket, key string
	switch {
	case strings.HasPrefix(tplURL, "s3://"):
		rest := strings.TrimPrefix(tplURL, "s3://")
		bucket, key, _ = strings.Cut(rest, "/")
	default:
		u, err := url.Parse(tplURL)
		if err != nil {
			return "", fmt.Errorf("invalid TemplateURL: %w", err)
		}
		host := strings.ToLower(u.Hostname())
		if idx := strings.Index(host, ".s3"); idx > 0 {
			bucket = u.Hostname()[:idx]
			key = strings.TrimPrefix(u.Path, "/")
		} else {
			path := strings.TrimPrefix(u.Path, "/")
			bucket, key, _ = strings.Cut(path, "/")
		}
	}
	if bucket == "" || key == "" {
		return "", fmt.Errorf("unable to parse S3 bucket/key from TemplateURL %q", tplURL)
	}
	code, respBody, err := s.callGW(ctx, caller, reg, "s3", http.MethodGet, "/"+url.PathEscape(bucket)+"/"+key, nil, nil)
	if err != nil || code >= 400 {
		return "", fmt.Errorf("failed to fetch TemplateURL %s (status %d): %v", tplURL, code, err)
	}
	return string(respBody), nil
}

func canonicalJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func reverseTopoResources(tplBody string, resources []*StackResource) []*StackResource {
	byID := make(map[string]*StackResource, len(resources))
	for _, r := range resources {
		byID[r.LogicalResourceId] = r
	}
	out := make([]*StackResource, 0, len(resources))
	seen := make(map[string]bool, len(resources))
	if tpl, err := ParseTemplate(tplBody); err == nil {
		if order, err := topoSort(tpl.Resources); err == nil {
			for i := len(order) - 1; i >= 0; i-- {
				lid := order[i]
				if r, ok := byID[lid]; ok {
					out = append(out, r)
					seen[lid] = true
				}
			}
		}
	}
	for i := len(resources) - 1; i >= 0; i-- {
		r := resources[i]
		if !seen[r.LogicalResourceId] {
			out = append(out, r)
		}
	}
	return out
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
	vals := parseForm(r, parsed.RawBody)

	switch parsed.Operation {
	case "ValidateTemplate":
		tplBody, rerr := s.resolveTemplateBody(ctx, caller, reg, vals.Get("TemplateBody"), vals.Get("TemplateURL"))
		if rerr != nil {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", rerr.Error())
			return true
		}
		tpl, err := ParseTemplate(tplBody)
		if err != nil {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", err.Error())
			return true
		}
		var paramsXML strings.Builder
		for name, p := range tpl.Parameters {
			def := ""
			if p.Default != nil {
				def = fmt.Sprint(p.Default)
			}
			fmt.Fprintf(&paramsXML, `<member><ParameterKey>%s</ParameterKey><DefaultValue>%s</DefaultValue><Description>%s</Description><NoEcho>%v</NoEcho></member>`, xmlEsc(name), xmlEsc(def), xmlEsc(p.Description), p.NoEcho)
		}
		writeCFNXML(w, http.StatusOK, "ValidateTemplate", fmt.Sprintf(`<Parameters>%s</Parameters><Description>%s</Description>`, paramsXML.String(), xmlEsc(tpl.Description)))
		return true

	case "CreateStack":
		name := strings.TrimSpace(vals.Get("StackName"))
		tplBody, rerr := s.resolveTemplateBody(ctx, caller, reg, vals.Get("TemplateBody"), vals.Get("TemplateURL"))
		if rerr != nil {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", rerr.Error())
			return true
		}
		if name == "" || tplBody == "" {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", "StackName and TemplateBody or TemplateURL are required")
			return true
		}
		if _, err := s.store.GetStack(ctx, sid, acct, reg, name); err == nil {
			writeCFNErr(w, http.StatusBadRequest, "AlreadyExistsException", "Stack ["+name+"] already exists")
			return true
		}
		tpl, err := ParseTemplate(tplBody)
		if err != nil {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", err.Error())
			return true
		}
		now := time.Now().UTC().Format(time.RFC3339)
		stackID := fmt.Sprintf("arn:aws:cloudformation:%s:%s:stack/%s/%s", reg, acct, name, uuidLike())
		st := &Stack{
			StackId:      stackID,
			StackName:    name,
			StackStatus:  "CREATE_IN_PROGRESS",
			Description:  tpl.Description,
			CreationTime: now,
			RoleARN:      vals.Get("RoleARN"),
			Capabilities: parseList(vals, "Capabilities.member."),
			Parameters:   parseParams(vals),
			Tags:         parseTags(vals),
			TemplateBody: tplBody,
			SessionID:    sid,
			AccountID:    acct,
			Region:       reg,
		}
		if err := s.store.PutStack(ctx, st); err != nil {
			writeCFNErr(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		_ = s.store.AppendEvent(ctx, sid, &StackEvent{
			EventId:            uuidLike(),
			StackId:            stackID,
			StackName:          name,
			LogicalResourceId:  name,
			PhysicalResourceId: stackID,
			ResourceType:       "AWS::CloudFormation::Stack",
			ResourceStatus:     "CREATE_IN_PROGRESS",
			Timestamp:          now,
		})
		s.executeCreateOrUpdate(ctx, caller, st, tpl, false)
		writeCFNXML(w, http.StatusOK, "CreateStack", fmt.Sprintf(`<StackId>%s</StackId>`, xmlEsc(stackID)))
		return true

	case "UpdateStack":
		name := strings.TrimSpace(vals.Get("StackName"))
		st, err := s.store.GetStack(ctx, sid, acct, reg, name)
		if errors.Is(err, ErrStackNotFound) {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", "Stack ["+name+"] does not exist")
			return true
		}
		tplBody, rerr := s.resolveTemplateBody(ctx, caller, reg, vals.Get("TemplateBody"), vals.Get("TemplateURL"))
		if rerr != nil {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", rerr.Error())
			return true
		}
		if tplBody == "" {
			tplBody = st.TemplateBody
		}
		tpl, err := ParseTemplate(tplBody)
		if err != nil {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", err.Error())
			return true
		}
		if p := parseParams(vals); len(p) > 0 {
			st.Parameters = p
		}
		st.TemplateBody = tplBody
		st.Description = tpl.Description
		st.LastUpdatedTime = time.Now().UTC().Format(time.RFC3339)
		st.StackStatus = "UPDATE_IN_PROGRESS"
		_ = s.store.PutStack(ctx, st)
		s.executeCreateOrUpdate(ctx, caller, st, tpl, true)
		writeCFNXML(w, http.StatusOK, "UpdateStack", fmt.Sprintf(`<StackId>%s</StackId>`, xmlEsc(st.StackId)))
		return true

	case "DeleteStack":
		name := strings.TrimSpace(vals.Get("StackName"))
		st, err := s.store.GetStack(ctx, sid, acct, reg, name)
		if errors.Is(err, ErrStackNotFound) {
			writeCFNXML(w, http.StatusOK, "DeleteStack", "")
			return true
		}
		if st.EnableTerminationProtection {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", fmt.Sprintf("Stack [%s] cannot be deleted while TerminationProtection is enabled", st.StackName))
			return true
		}
		effCaller := s.resolveCallerForStack(ctx, caller, st.RoleARN)
		resources, _ := s.store.ListResources(ctx, sid, st.StackId)
		delOrder := reverseTopoResources(st.TemplateBody, resources)
		for _, rItem := range delOrder {
			s.deleteResource(ctx, effCaller, reg, rItem)
			_ = s.store.AppendEvent(ctx, sid, &StackEvent{
				EventId:            uuidLike(),
				StackId:            st.StackId,
				StackName:          st.StackName,
				LogicalResourceId:  rItem.LogicalResourceId,
				PhysicalResourceId: rItem.PhysicalResourceId,
				ResourceType:       rItem.ResourceType,
				ResourceStatus:     "DELETE_COMPLETE",
				Timestamp:          time.Now().UTC().Format(time.RFC3339),
			})
			_ = s.store.DeleteResource(ctx, sid, st.StackId, rItem.LogicalResourceId)
		}
		st.StackStatus = "DELETE_COMPLETE"
		st.LastUpdatedTime = time.Now().UTC().Format(time.RFC3339)
		_ = s.store.PutStack(ctx, st)
		_ = s.store.AppendEvent(ctx, sid, &StackEvent{
			EventId:            uuidLike(),
			StackId:            st.StackId,
			StackName:          st.StackName,
			LogicalResourceId:  st.StackName,
			PhysicalResourceId: st.StackId,
			ResourceType:       "AWS::CloudFormation::Stack",
			ResourceStatus:     "DELETE_COMPLETE",
			Timestamp:          st.LastUpdatedTime,
		})
		writeCFNXML(w, http.StatusOK, "DeleteStack", "")
		return true

	case "DescribeStacks":
		name := strings.TrimSpace(vals.Get("StackName"))
		var stacks []*Stack
		if name != "" {
			st, err := s.store.GetStack(ctx, sid, acct, reg, name)
			if errors.Is(err, ErrStackNotFound) {
				writeCFNErr(w, http.StatusBadRequest, "ValidationError", "Stack with id "+name+" does not exist")
				return true
			}
			stacks = []*Stack{st}
		} else {
			stacks, _ = s.store.ListStacks(ctx, sid, acct, reg, false)
		}
		var b strings.Builder
		b.WriteString("<Stacks>")
		for _, st := range stacks {
			writeStackMemberXML(&b, st)
		}
		b.WriteString("</Stacks>")
		writeCFNXML(w, http.StatusOK, "DescribeStacks", b.String())
		return true

	case "ListStacks":
		filters := parseList(vals, "StackStatusFilter.member.")
		filterSet := map[string]bool{}
		for _, f := range filters {
			filterSet[f] = true
		}
		stacks, _ := s.store.ListStacks(ctx, sid, acct, reg, true)
		var b strings.Builder
		b.WriteString("<StackSummaries>")
		for _, st := range stacks {
			if len(filterSet) > 0 && !filterSet[st.StackStatus] {
				continue
			}
			fmt.Fprintf(&b, `<member><StackId>%s</StackId><StackName>%s</StackName><StackStatus>%s</StackStatus><StackStatusReason>%s</StackStatusReason><TemplateDescription>%s</TemplateDescription><CreationTime>%s</CreationTime><LastUpdatedTime>%s</LastUpdatedTime></member>`,
				xmlEsc(st.StackId), xmlEsc(st.StackName), xmlEsc(st.StackStatus), xmlEsc(st.StackStatusReason), xmlEsc(st.Description), xmlEsc(st.CreationTime), xmlEsc(st.LastUpdatedTime))
		}
		b.WriteString("</StackSummaries>")
		writeCFNXML(w, http.StatusOK, "ListStacks", b.String())
		return true

	case "DescribeStackResources":
		name := strings.TrimSpace(vals.Get("StackName"))
		st, err := s.store.GetStack(ctx, sid, acct, reg, name)
		if errors.Is(err, ErrStackNotFound) {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", "Stack ["+name+"] does not exist")
			return true
		}
		resources, _ := s.store.ListResources(ctx, sid, st.StackId)
		var b strings.Builder
		b.WriteString("<StackResources>")
		for _, res := range resources {
			fmt.Fprintf(&b, `<member><StackName>%s</StackName><StackId>%s</StackId><LogicalResourceId>%s</LogicalResourceId><PhysicalResourceId>%s</PhysicalResourceId><ResourceType>%s</ResourceType><Timestamp>%s</Timestamp><ResourceStatus>%s</ResourceStatus><ResourceStatusReason>%s</ResourceStatusReason></member>`,
				xmlEsc(res.StackName), xmlEsc(res.StackId), xmlEsc(res.LogicalResourceId), xmlEsc(res.PhysicalResourceId), xmlEsc(res.ResourceType), xmlEsc(res.Timestamp), xmlEsc(res.ResourceStatus), xmlEsc(res.ResourceStatusReason))
		}
		b.WriteString("</StackResources>")
		writeCFNXML(w, http.StatusOK, "DescribeStackResources", b.String())
		return true

	case "DescribeStackResource":
		name := strings.TrimSpace(vals.Get("StackName"))
		logical := strings.TrimSpace(vals.Get("LogicalResourceId"))
		st, err := s.store.GetStack(ctx, sid, acct, reg, name)
		if errors.Is(err, ErrStackNotFound) {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", "Stack ["+name+"] does not exist")
			return true
		}
		resources, _ := s.store.ListResources(ctx, sid, st.StackId)
		for _, res := range resources {
			if res.LogicalResourceId == logical {
				inner := fmt.Sprintf(`<StackResourceDetail><StackName>%s</StackName><StackId>%s</StackId><LogicalResourceId>%s</LogicalResourceId><PhysicalResourceId>%s</PhysicalResourceId><ResourceType>%s</ResourceType><LastUpdatedTimestamp>%s</LastUpdatedTimestamp><ResourceStatus>%s</ResourceStatus></StackResourceDetail>`,
					xmlEsc(res.StackName), xmlEsc(res.StackId), xmlEsc(res.LogicalResourceId), xmlEsc(res.PhysicalResourceId), xmlEsc(res.ResourceType), xmlEsc(res.Timestamp), xmlEsc(res.ResourceStatus))
				writeCFNXML(w, http.StatusOK, "DescribeStackResource", inner)
				return true
			}
		}
		writeCFNErr(w, http.StatusBadRequest, "ValidationError", "Resource "+logical+" does not exist for stack "+name)
		return true

	case "DescribeStackEvents":
		name := strings.TrimSpace(vals.Get("StackName"))
		st, err := s.store.GetStack(ctx, sid, acct, reg, name)
		if errors.Is(err, ErrStackNotFound) {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", "Stack ["+name+"] does not exist")
			return true
		}
		events, _ := s.store.ListEvents(ctx, sid, st.StackId)
		var b strings.Builder
		b.WriteString("<StackEvents>")
		for _, ev := range events {
			fmt.Fprintf(&b, `<member><EventId>%s</EventId><StackId>%s</StackId><StackName>%s</StackName><LogicalResourceId>%s</LogicalResourceId><PhysicalResourceId>%s</PhysicalResourceId><ResourceType>%s</ResourceType><Timestamp>%s</Timestamp><ResourceStatus>%s</ResourceStatus><ResourceStatusReason>%s</ResourceStatusReason></member>`,
				xmlEsc(ev.EventId), xmlEsc(ev.StackId), xmlEsc(ev.StackName), xmlEsc(ev.LogicalResourceId), xmlEsc(ev.PhysicalResourceId), xmlEsc(ev.ResourceType), xmlEsc(ev.Timestamp), xmlEsc(ev.ResourceStatus), xmlEsc(ev.ResourceStatusReason))
		}
		b.WriteString("</StackEvents>")
		writeCFNXML(w, http.StatusOK, "DescribeStackEvents", b.String())
		return true

	case "GetTemplate":
		name := strings.TrimSpace(vals.Get("StackName"))
		st, err := s.store.GetStack(ctx, sid, acct, reg, name)
		if errors.Is(err, ErrStackNotFound) {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", "Stack ["+name+"] does not exist")
			return true
		}
		writeCFNXML(w, http.StatusOK, "GetTemplate", fmt.Sprintf(`<TemplateBody>%s</TemplateBody>`, xmlEsc(st.TemplateBody)))
		return true

	case "ListExports":
		stacks, _ := s.store.ListStacks(ctx, sid, acct, reg, false)
		var b strings.Builder
		b.WriteString("<Exports>")
		for _, st := range stacks {
			for _, o := range st.Outputs {
				if o.ExportName != "" {
					fmt.Fprintf(&b, `<member><ExportingStackId>%s</ExportingStackId><Name>%s</Name><Value>%s</Value></member>`, xmlEsc(st.StackId), xmlEsc(o.ExportName), xmlEsc(o.OutputValue))
				}
			}
		}
		b.WriteString("</Exports>")
		writeCFNXML(w, http.StatusOK, "ListExports", b.String())
		return true

	case "CreateChangeSet":
		stackName := strings.TrimSpace(vals.Get("StackName"))
		csName := strings.TrimSpace(vals.Get("ChangeSetName"))
		tplBody, rerr := s.resolveTemplateBody(ctx, caller, reg, vals.Get("TemplateBody"), vals.Get("TemplateURL"))
		if rerr != nil {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", rerr.Error())
			return true
		}
		csType := strings.ToUpper(strings.TrimSpace(vals.Get("ChangeSetType")))
		if csType == "" {
			csType = "UPDATE"
		}
		tpl, err := ParseTemplate(tplBody)
		if err != nil {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", err.Error())
			return true
		}
		now := time.Now().UTC().Format(time.RFC3339)
		st, err := s.store.GetStack(ctx, sid, acct, reg, stackName)
		if errors.Is(err, ErrStackNotFound) {
			csType = "CREATE"
			stackID := fmt.Sprintf("arn:aws:cloudformation:%s:%s:stack/%s/%s", reg, acct, stackName, uuidLike())
			st = &Stack{
				StackId:      stackID,
				StackName:    stackName,
				StackStatus:  "REVIEW_IN_PROGRESS",
				Description:  tpl.Description,
				CreationTime: now,
				Parameters:   parseParams(vals),
				Capabilities: parseList(vals, "Capabilities.member."),
				TemplateBody: tplBody,
				SessionID:    sid,
				AccountID:    acct,
				Region:       reg,
			}
			_ = s.store.PutStack(ctx, st)
		}
		existingRes, _ := s.store.ListResources(ctx, sid, st.StackId)
		existingMap := map[string]*StackResource{}
		for _, r := range existingRes {
			existingMap[r.LogicalResourceId] = r
		}
		var changes []ResourceChange
		for lid, tr := range tpl.Resources {
			if ex, ok := existingMap[lid]; ok {
				action := "Modify"
				repl := "False"
				if ex.ResourceType != tr.Type {
					repl = "True"
				}
				changes = append(changes, ResourceChange{
					Action:             action,
					LogicalResourceId:  lid,
					PhysicalResourceId: ex.PhysicalResourceId,
					ResourceType:       tr.Type,
					Replacement:        repl,
				})
			} else {
				changes = append(changes, ResourceChange{
					Action:            "Add",
					LogicalResourceId: lid,
					ResourceType:      tr.Type,
				})
			}
		}
		for lid, ex := range existingMap {
			if _, ok := tpl.Resources[lid]; !ok {
				changes = append(changes, ResourceChange{
					Action:             "Remove",
					LogicalResourceId:  lid,
					PhysicalResourceId: ex.PhysicalResourceId,
					ResourceType:       ex.ResourceType,
				})
			}
		}
		csID := fmt.Sprintf("arn:aws:cloudformation:%s:%s:changeSet/%s/%s", reg, acct, csName, uuidLike())
		cs := &ChangeSet{
			ChangeSetId:     csID,
			ChangeSetName:   csName,
			StackId:         st.StackId,
			StackName:       st.StackName,
			Status:          "CREATE_COMPLETE",
			ExecutionStatus: "AVAILABLE",
			Description:     vals.Get("Description"),
			CreationTime:    now,
			Parameters:      parseParams(vals),
			Capabilities:    parseList(vals, "Capabilities.member."),
			Changes:         changes,
			ChangeSetType:   csType,
			TemplateBody:    tplBody,
		}
		_ = s.store.PutChangeSet(ctx, sid, cs)
		writeCFNXML(w, http.StatusOK, "CreateChangeSet", fmt.Sprintf(`<Id>%s</Id><StackId>%s</StackId>`, xmlEsc(csID), xmlEsc(st.StackId)))
		return true

	case "ListChangeSets":
		stackName := strings.TrimSpace(vals.Get("StackName"))
		st, err := s.store.GetStack(ctx, sid, acct, reg, stackName)
		if errors.Is(err, ErrStackNotFound) {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", "Stack ["+stackName+"] does not exist")
			return true
		}
		list, _ := s.store.ListChangeSets(ctx, sid, st.StackId)
		var b strings.Builder
		b.WriteString("<Summaries>")
		for _, cs := range list {
			fmt.Fprintf(&b, `<member><StackId>%s</StackId><StackName>%s</StackName><ChangeSetId>%s</ChangeSetId><ChangeSetName>%s</ChangeSetName><ExecutionStatus>%s</ExecutionStatus><Status>%s</Status><StatusReason>%s</StatusReason><Description>%s</Description><CreationTime>%s</CreationTime></member>`,
				xmlEsc(cs.StackId), xmlEsc(cs.StackName), xmlEsc(cs.ChangeSetId), xmlEsc(cs.ChangeSetName), xmlEsc(cs.ExecutionStatus), xmlEsc(cs.Status), xmlEsc(cs.StatusReason), xmlEsc(cs.Description), xmlEsc(cs.CreationTime))
		}
		b.WriteString("</Summaries>")
		writeCFNXML(w, http.StatusOK, "ListChangeSets", b.String())
		return true

	case "DescribeChangeSet":
		csName := strings.TrimSpace(vals.Get("ChangeSetName"))
		stackName := strings.TrimSpace(vals.Get("StackName"))
		stackID := ""
		if stackName != "" {
			if st, err := s.store.GetStack(ctx, sid, acct, reg, stackName); err == nil {
				stackID = st.StackId
			}
		}
		cs, err := s.store.GetChangeSet(ctx, sid, stackID, csName)
		if errors.Is(err, ErrChangeSetNotFound) {
			writeCFNErr(w, http.StatusBadRequest, "ChangeSetNotFound", "ChangeSet ["+csName+"] does not exist")
			return true
		}
		var changesXML strings.Builder
		changesXML.WriteString("<Changes>")
		for _, ch := range cs.Changes {
			fmt.Fprintf(&changesXML, `<member><Type>Resource</Type><ResourceChange><Action>%s</Action><LogicalResourceId>%s</LogicalResourceId><PhysicalResourceId>%s</PhysicalResourceId><ResourceType>%s</ResourceType><Replacement>%s</Replacement></ResourceChange></member>`,
				xmlEsc(ch.Action), xmlEsc(ch.LogicalResourceId), xmlEsc(ch.PhysicalResourceId), xmlEsc(ch.ResourceType), xmlEsc(ch.Replacement))
		}
		changesXML.WriteString("</Changes>")
		inner := fmt.Sprintf(`<ChangeSetId>%s</ChangeSetId><ChangeSetName>%s</ChangeSetName><StackId>%s</StackId><StackName>%s</StackName><Status>%s</Status><StatusReason>%s</StatusReason><ExecutionStatus>%s</ExecutionStatus><Description>%s</Description><CreationTime>%s</CreationTime>%s`,
			xmlEsc(cs.ChangeSetId), xmlEsc(cs.ChangeSetName), xmlEsc(cs.StackId), xmlEsc(cs.StackName), xmlEsc(cs.Status), xmlEsc(cs.StatusReason), xmlEsc(cs.ExecutionStatus), xmlEsc(cs.Description), xmlEsc(cs.CreationTime), changesXML.String())
		writeCFNXML(w, http.StatusOK, "DescribeChangeSet", inner)
		return true

	case "ExecuteChangeSet":
		csName := strings.TrimSpace(vals.Get("ChangeSetName"))
		stackName := strings.TrimSpace(vals.Get("StackName"))
		stackID := ""
		if stackName != "" {
			if st, err := s.store.GetStack(ctx, sid, acct, reg, stackName); err == nil {
				stackID = st.StackId
			}
		}
		cs, err := s.store.GetChangeSet(ctx, sid, stackID, csName)
		if errors.Is(err, ErrChangeSetNotFound) {
			writeCFNErr(w, http.StatusBadRequest, "ChangeSetNotFound", "ChangeSet ["+csName+"] does not exist")
			return true
		}
		st, err := s.store.GetStack(ctx, sid, acct, reg, cs.StackId)
		if err != nil {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", "Stack not found for change set")
			return true
		}
		tpl, err := ParseTemplate(cs.TemplateBody)
		if err != nil {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", err.Error())
			return true
		}
		if len(cs.Parameters) > 0 {
			st.Parameters = cs.Parameters
		}
		st.TemplateBody = cs.TemplateBody
		st.Description = tpl.Description
		st.LastUpdatedTime = time.Now().UTC().Format(time.RFC3339)
		s.executeCreateOrUpdate(ctx, caller, st, tpl, cs.ChangeSetType != "CREATE")
		cs.ExecutionStatus = "EXECUTE_COMPLETE"
		_ = s.store.PutChangeSet(ctx, sid, cs)
		writeCFNXML(w, http.StatusOK, "ExecuteChangeSet", "")
		return true

	case "DeleteChangeSet":
		csName := strings.TrimSpace(vals.Get("ChangeSetName"))
		stackName := strings.TrimSpace(vals.Get("StackName"))
		stackID := ""
		if stackName != "" {
			if st, err := s.store.GetStack(ctx, sid, acct, reg, stackName); err == nil {
				stackID = st.StackId
			}
		}
		if cs, err := s.store.GetChangeSet(ctx, sid, stackID, csName); err == nil {
			_ = s.store.DeleteChangeSet(ctx, sid, cs.ChangeSetId)
		}
		writeCFNXML(w, http.StatusOK, "DeleteChangeSet", "")
		return true

	case "UpdateTerminationProtection":
		name := strings.TrimSpace(vals.Get("StackName"))
		st, err := s.store.GetStack(ctx, sid, acct, reg, name)
		if err != nil {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", "Stack with id "+name+" does not exist")
			return true
		}
		st.EnableTerminationProtection = strings.EqualFold(vals.Get("EnableTerminationProtection"), "true")
		st.LastUpdatedTime = time.Now().UTC().Format(time.RFC3339)
		_ = s.store.PutStack(ctx, st)
		writeCFNXML(w, http.StatusOK, "UpdateTerminationProtection", fmt.Sprintf(`<StackId>%s</StackId>`, xmlEsc(st.StackId)))
		return true

	case "SetStackPolicy":
		name := strings.TrimSpace(vals.Get("StackName"))
		st, err := s.store.GetStack(ctx, sid, acct, reg, name)
		if err != nil {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", "Stack with id "+name+" does not exist")
			return true
		}
		st.StackPolicyBody = vals.Get("StackPolicyBody")
		_ = s.store.PutStack(ctx, st)
		writeCFNXML(w, http.StatusOK, "SetStackPolicy", "")
		return true

	case "GetStackPolicy":
		name := strings.TrimSpace(vals.Get("StackName"))
		st, err := s.store.GetStack(ctx, sid, acct, reg, name)
		if err != nil {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", "Stack with id "+name+" does not exist")
			return true
		}
		writeCFNXML(w, http.StatusOK, "GetStackPolicy", fmt.Sprintf(`<StackPolicyBody>%s</StackPolicyBody>`, xmlEsc(st.StackPolicyBody)))
		return true

	case "DetectStackDrift":
		name := strings.TrimSpace(vals.Get("StackName"))
		st, err := s.store.GetStack(ctx, sid, acct, reg, name)
		if err != nil {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", "Stack with id "+name+" does not exist")
			return true
		}
		effCaller := s.resolveCallerForStack(ctx, caller, st.RoleARN)
		resources, _ := s.store.ListResources(ctx, sid, st.StackId)
		drifts := make([]ResourceDrift, 0, len(resources))
		overall := "IN_SYNC"
		for _, rItem := range resources {
			expRaw, _ := json.Marshal(rItem.Props)
			status := "IN_SYNC"
			actualRaw := string(expRaw)
			if rItem.ResourceStatus == "DELETE_COMPLETE" || rItem.PhysicalResourceId == "" {
				status = "DELETED"
				actualRaw = "{}"
				overall = "DRIFTED"
			} else if probedStatus, probedActual := s.probeResourceDrift(ctx, effCaller, reg, rItem); probedStatus != "" {
				status = probedStatus
				if probedActual != "" {
					actualRaw = probedActual
				}
				if status != "IN_SYNC" {
					overall = "DRIFTED"
				}
			}
			drifts = append(drifts, ResourceDrift{
				StackId:                  st.StackId,
				LogicalResourceId:        rItem.LogicalResourceId,
				PhysicalResourceId:       rItem.PhysicalResourceId,
				ResourceType:             rItem.ResourceType,
				ExpectedProperties:       string(expRaw),
				ActualProperties:         actualRaw,
				StackResourceDriftStatus: status,
			})
		}
		detID := uuidLike()
		st.DriftDetectionID = detID
		st.DriftStatus = overall
		st.Drifts = drifts
		_ = s.store.PutStack(ctx, st)
		writeCFNXML(w, http.StatusOK, "DetectStackDrift", fmt.Sprintf(`<StackDriftDetectionId>%s</StackDriftDetectionId>`, xmlEsc(detID)))
		return true

	case "DescribeStackDriftDetectionStatus":
		detID := strings.TrimSpace(vals.Get("StackDriftDetectionId"))
		stacks, _ := s.store.ListStacks(ctx, sid, acct, reg, false)
		for _, st := range stacks {
			if st.DriftDetectionID == detID {
				drifted := 0
				for _, d := range st.Drifts {
					if d.StackResourceDriftStatus != "IN_SYNC" {
						drifted++
					}
				}
				status := st.DriftStatus
				if status == "" {
					status = "IN_SYNC"
				}
				writeCFNXML(w, http.StatusOK, "DescribeStackDriftDetectionStatus", fmt.Sprintf(
					`<StackId>%s</StackId><StackDriftDetectionId>%s</StackDriftDetectionId><StackDriftStatus>%s</StackDriftStatus><DetectionStatus>DETECTION_COMPLETE</DetectionStatus><DriftedStackResourceCount>%d</DriftedStackResourceCount>`,
					xmlEsc(st.StackId), xmlEsc(detID), xmlEsc(status), drifted))
				return true
			}
		}
		writeCFNErr(w, http.StatusBadRequest, "ValidationError", "Drift detection id not found: "+detID)
		return true

	case "DescribeStackResourceDrifts":
		name := strings.TrimSpace(vals.Get("StackName"))
		st, err := s.store.GetStack(ctx, sid, acct, reg, name)
		if err != nil {
			writeCFNErr(w, http.StatusBadRequest, "ValidationError", "Stack with id "+name+" does not exist")
			return true
		}
		var b strings.Builder
		b.WriteString("<StackResourceDrifts>")
		for _, d := range st.Drifts {
			fmt.Fprintf(&b, `<member><StackId>%s</StackId><LogicalResourceId>%s</LogicalResourceId><PhysicalResourceId>%s</PhysicalResourceId><ResourceType>%s</ResourceType><ExpectedProperties>%s</ExpectedProperties><ActualProperties>%s</ActualProperties><StackResourceDriftStatus>%s</StackResourceDriftStatus></member>`,
				xmlEsc(d.StackId), xmlEsc(d.LogicalResourceId), xmlEsc(d.PhysicalResourceId), xmlEsc(d.ResourceType), xmlEsc(d.ExpectedProperties), xmlEsc(d.ActualProperties), xmlEsc(d.StackResourceDriftStatus))
		}
		b.WriteString("</StackResourceDrifts>")
		writeCFNXML(w, http.StatusOK, "DescribeStackResourceDrifts", b.String())
		return true
	}
	return false
}

func (s *Service) executeCreateOrUpdate(ctx context.Context, caller *sts.CallerIdentity, st *Stack, tpl *Template, isUpdate bool) {
	sid, acct, reg := st.SessionID, st.AccountID, st.Region
	effCaller := s.resolveCallerForStack(ctx, caller, st.RoleARN)

	paramMap := map[string]any{}
	for k, p := range tpl.Parameters {
		if p.Default != nil {
			paramMap[k] = p.Default
		}
	}
	for _, p := range st.Parameters {
		paramMap[p.ParameterKey] = p.ParameterValue
	}

	existingList, _ := s.store.ListResources(ctx, sid, st.StackId)
	resMap := map[string]*StackResource{}
	for _, r := range existingList {
		resMap[r.LogicalResourceId] = r
	}

	ec := &evalCtx{
		stackID:    st.StackId,
		stackName:  st.StackName,
		accountID:  acct,
		region:     reg,
		params:     paramMap,
		mappings:   tpl.Mappings,
		conditions: map[string]bool{},
		resources:  resMap,
		imports:    s.collectExports(ctx, sid, acct, reg),
	}
	for cname, expr := range tpl.Conditions {
		ec.conditions[cname] = ec.evalCondExpr(expr)
	}

	order, err := topoSort(tpl.Resources)
	if err != nil {
		st.StackStatus = "ROLLBACK_COMPLETE"
		st.StackStatusReason = err.Error()
		_ = s.store.PutStack(ctx, st)
		return
	}

	var createdThisRun []*StackResource
	for _, lid := range order {
		tr := tpl.Resources[lid]
		if tr.Condition != "" && !ec.conditions[tr.Condition] {
			continue
		}
		if isUpdate {
			if existing, exists := resMap[lid]; exists {
				resolvedProps, _ := ec.resolve(tr.Properties).(map[string]any)
				if existing.ResourceType == tr.Type && canonicalJSON(resolvedProps) == canonicalJSON(existing.Props) {
					continue
				}
				_ = s.store.AppendEvent(ctx, sid, &StackEvent{
					EventId:            uuidLike(),
					StackId:            st.StackId,
					StackName:          st.StackName,
					LogicalResourceId:  lid,
					PhysicalResourceId: existing.PhysicalResourceId,
					ResourceType:       tr.Type,
					ResourceStatus:     "UPDATE_IN_PROGRESS",
					Timestamp:          time.Now().UTC().Format(time.RFC3339),
				})
				var physID string
				var attrs map[string]any
				var uerr error
				if existing.ResourceType != tr.Type {
					s.deleteResource(ctx, effCaller, reg, existing)
					physID, attrs, uerr = s.createResource(ctx, effCaller, reg, st.StackName, lid, tr.Type, resolvedProps)
				} else {
					physID, attrs, uerr = s.updateResource(ctx, effCaller, reg, st.StackName, lid, existing, tr.Type, resolvedProps)
				}
				if uerr != nil {
					_ = s.store.AppendEvent(ctx, sid, &StackEvent{
						EventId:              uuidLike(),
						StackId:              st.StackId,
						StackName:            st.StackName,
						LogicalResourceId:    lid,
						PhysicalResourceId:   existing.PhysicalResourceId,
						ResourceType:         tr.Type,
						ResourceStatus:       "UPDATE_FAILED",
						ResourceStatusReason: uerr.Error(),
						Timestamp:            time.Now().UTC().Format(time.RFC3339),
					})
					st.StackStatus = "UPDATE_ROLLBACK_COMPLETE"
					st.StackStatusReason = uerr.Error()
					st.LastUpdatedTime = time.Now().UTC().Format(time.RFC3339)
					_ = s.store.PutStack(ctx, st)
					return
				}
				updated := &StackResource{
					StackId:            st.StackId,
					StackName:          st.StackName,
					LogicalResourceId:  lid,
					PhysicalResourceId: physID,
					ResourceType:       tr.Type,
					ResourceStatus:     "UPDATE_COMPLETE",
					Timestamp:          time.Now().UTC().Format(time.RFC3339),
					Attrs:              attrs,
					Props:              resolvedProps,
				}
				_ = s.store.PutResource(ctx, sid, updated)
				resMap[lid] = updated
				_ = s.store.AppendEvent(ctx, sid, &StackEvent{
					EventId:            uuidLike(),
					StackId:            st.StackId,
					StackName:          st.StackName,
					LogicalResourceId:  lid,
					PhysicalResourceId: physID,
					ResourceType:       tr.Type,
					ResourceStatus:     "UPDATE_COMPLETE",
					Timestamp:          updated.Timestamp,
				})
				continue
			}
		}
		now := time.Now().UTC().Format(time.RFC3339)
		_ = s.store.AppendEvent(ctx, sid, &StackEvent{
			EventId:           uuidLike(),
			StackId:           st.StackId,
			StackName:         st.StackName,
			LogicalResourceId: lid,
			ResourceType:      tr.Type,
			ResourceStatus:    "CREATE_IN_PROGRESS",
			Timestamp:         now,
		})
		resolvedProps, _ := ec.resolve(tr.Properties).(map[string]any)
		physID, attrs, perr := s.createResource(ctx, effCaller, reg, st.StackName, lid, tr.Type, resolvedProps)
		if perr != nil {
			_ = s.store.AppendEvent(ctx, sid, &StackEvent{
				EventId:              uuidLike(),
				StackId:              st.StackId,
				StackName:            st.StackName,
				LogicalResourceId:    lid,
				ResourceType:         tr.Type,
				ResourceStatus:       "CREATE_FAILED",
				ResourceStatusReason: perr.Error(),
				Timestamp:            time.Now().UTC().Format(time.RFC3339),
			})
			// Rollback resources created during this run in reverse order.
			for i := len(createdThisRun) - 1; i >= 0; i-- {
				rItem := createdThisRun[i]
				s.deleteResource(ctx, effCaller, reg, rItem)
				_ = s.store.AppendEvent(ctx, sid, &StackEvent{
					EventId:            uuidLike(),
					StackId:            st.StackId,
					StackName:          st.StackName,
					LogicalResourceId:  rItem.LogicalResourceId,
					PhysicalResourceId: rItem.PhysicalResourceId,
					ResourceType:       rItem.ResourceType,
					ResourceStatus:     "DELETE_COMPLETE",
					Timestamp:          time.Now().UTC().Format(time.RFC3339),
				})
				_ = s.store.DeleteResource(ctx, sid, st.StackId, rItem.LogicalResourceId)
			}
			st.StackStatus = "ROLLBACK_COMPLETE"
			st.StackStatusReason = perr.Error()
			st.LastUpdatedTime = time.Now().UTC().Format(time.RFC3339)
			_ = s.store.PutStack(ctx, st)
			_ = s.store.AppendEvent(ctx, sid, &StackEvent{
				EventId:              uuidLike(),
				StackId:              st.StackId,
				StackName:            st.StackName,
				LogicalResourceId:    st.StackName,
				PhysicalResourceId:   st.StackId,
				ResourceType:         "AWS::CloudFormation::Stack",
				ResourceStatus:       "ROLLBACK_COMPLETE",
				ResourceStatusReason: perr.Error(),
				Timestamp:            st.LastUpdatedTime,
			})
			return
		}
		sr := &StackResource{
			StackId:            st.StackId,
			StackName:          st.StackName,
			LogicalResourceId:  lid,
			PhysicalResourceId: physID,
			ResourceType:       tr.Type,
			ResourceStatus:     "CREATE_COMPLETE",
			Timestamp:          time.Now().UTC().Format(time.RFC3339),
			Attrs:              attrs,
			Props:              resolvedProps,
		}
		_ = s.store.PutResource(ctx, sid, sr)
		resMap[lid] = sr
		createdThisRun = append(createdThisRun, sr)
		_ = s.store.AppendEvent(ctx, sid, &StackEvent{
			EventId:            uuidLike(),
			StackId:            st.StackId,
			StackName:          st.StackName,
			LogicalResourceId:  lid,
			PhysicalResourceId: physID,
			ResourceType:       tr.Type,
			ResourceStatus:     "CREATE_COMPLETE",
			Timestamp:          sr.Timestamp,
		})
	}

	// On update, delete resources removed from template.
	if isUpdate {
		for lid, existing := range existingList {
			_ = lid
			if _, stillPresent := tpl.Resources[existing.LogicalResourceId]; !stillPresent {
				s.deleteResource(ctx, effCaller, reg, existing)
				_ = s.store.DeleteResource(ctx, sid, st.StackId, existing.LogicalResourceId)
				delete(resMap, existing.LogicalResourceId)
			}
		}
	}

	// Compute outputs.
	var outputs []StackOutput
	for okKey, outDef := range tpl.Outputs {
		if outDef.Condition != "" && !ec.conditions[outDef.Condition] {
			continue
		}
		val := fmt.Sprint(ec.resolve(outDef.Value))
		expName := ""
		if outDef.Export.Name != nil {
			expName = fmt.Sprint(ec.resolve(outDef.Export.Name))
		}
		outputs = append(outputs, StackOutput{
			OutputKey:   okKey,
			OutputValue: val,
			Description: outDef.Description,
			ExportName:  expName,
		})
	}
	st.Outputs = outputs
	if isUpdate {
		st.StackStatus = "UPDATE_COMPLETE"
	} else {
		st.StackStatus = "CREATE_COMPLETE"
	}
	st.StackStatusReason = ""
	st.LastUpdatedTime = time.Now().UTC().Format(time.RFC3339)
	_ = s.store.PutStack(ctx, st)
	_ = s.store.AppendEvent(ctx, sid, &StackEvent{
		EventId:            uuidLike(),
		StackId:            st.StackId,
		StackName:          st.StackName,
		LogicalResourceId:  st.StackName,
		PhysicalResourceId: st.StackId,
		ResourceType:       "AWS::CloudFormation::Stack",
		ResourceStatus:     st.StackStatus,
		Timestamp:          st.LastUpdatedTime,
	})
}

func writeStackMemberXML(b *strings.Builder, st *Stack) {
	b.WriteString("<member>")
	fmt.Fprintf(b, `<StackId>%s</StackId><StackName>%s</StackName><StackStatus>%s</StackStatus><StackStatusReason>%s</StackStatusReason><Description>%s</Description><CreationTime>%s</CreationTime><LastUpdatedTime>%s</LastUpdatedTime><RoleARN>%s</RoleARN><EnableTerminationProtection>%t</EnableTerminationProtection>`,
		xmlEsc(st.StackId), xmlEsc(st.StackName), xmlEsc(st.StackStatus), xmlEsc(st.StackStatusReason), xmlEsc(st.Description), xmlEsc(st.CreationTime), xmlEsc(st.LastUpdatedTime), xmlEsc(st.RoleARN), st.EnableTerminationProtection)
	b.WriteString("<Capabilities>")
	for _, c := range st.Capabilities {
		fmt.Fprintf(b, `<member>%s</member>`, xmlEsc(c))
	}
	b.WriteString("</Capabilities><Parameters>")
	for _, p := range st.Parameters {
		fmt.Fprintf(b, `<member><ParameterKey>%s</ParameterKey><ParameterValue>%s</ParameterValue></member>`, xmlEsc(p.ParameterKey), xmlEsc(p.ParameterValue))
	}
	b.WriteString("</Parameters><Outputs>")
	for _, o := range st.Outputs {
		fmt.Fprintf(b, `<member><OutputKey>%s</OutputKey><OutputValue>%s</OutputValue><Description>%s</Description><ExportName>%s</ExportName></member>`, xmlEsc(o.OutputKey), xmlEsc(o.OutputValue), xmlEsc(o.Description), xmlEsc(o.ExportName))
	}
	b.WriteString("</Outputs><Tags>")
	for _, tg := range st.Tags {
		fmt.Fprintf(b, `<member><Key>%s</Key><Value>%s</Value></member>`, xmlEsc(tg.Key), xmlEsc(tg.Value))
	}
	b.WriteString("</Tags></member>")
}
