package wafassoc

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const assocKind = "waf_assoc"

type Association struct {
	ResourceARN string `json:"resource_arn"`
	WebACLARN   string `json:"web_acl_arn"`
	AccountID   string `json:"account_id"`
	Region      string `json:"region"`
}

type Service struct {
	ec2Store *ec2cp.Store
}

func NewService(ec2Store *ec2cp.Store) *Service {
	return &Service{ec2Store: ec2Store}
}

func arnAccount(arn string) string {
	parts := strings.Split(arn, ":")
	if len(parts) >= 5 {
		return parts[4]
	}
	return ""
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func assocID(region, resourceARN string) string {
	return region + "|" + resourceARN
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if s.ec2Store == nil || caller == nil || p == nil {
		return false
	}
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region

	switch p.Operation {
	case "AssociateWebACL":
		var req struct {
			WebACLArn   string `json:"WebACLArn"`
			ResourceArn string `json:"ResourceArn"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || req.WebACLArn == "" || req.ResourceArn == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"__type": "WAFInvalidParameterException", "message": "WebACLArn and ResourceArn are required"})
			return true
		}
		if a := arnAccount(req.WebACLArn); a != "" && a != acct {
			writeJSON(w, http.StatusForbidden, map[string]string{"__type": "WAFInvalidParameterException", "message": "cross-account WebACLArn denied"})
			return true
		}
		if a := arnAccount(req.ResourceArn); a != "" && a != acct {
			writeJSON(w, http.StatusForbidden, map[string]string{"__type": "WAFInvalidParameterException", "message": "cross-account ResourceArn denied"})
			return true
		}
		rec := Association{ResourceARN: req.ResourceArn, WebACLARN: req.WebACLArn, AccountID: acct, Region: reg}
		if err := s.ec2Store.Put(ctx, sid, acct, reg, assocKind, assocID(reg, req.ResourceArn), rec); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"__type": "WAFInternalErrorException", "message": err.Error()})
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DisassociateWebACL":
		var req struct {
			ResourceArn string `json:"ResourceArn"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || req.ResourceArn == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"__type": "WAFInvalidParameterException", "message": "ResourceArn is required"})
			return true
		}
		var existing Association
		if ok, _ := s.ec2Store.Get(ctx, sid, assocKind, assocID(reg, req.ResourceArn), &existing); ok && existing.AccountID != acct {
			writeJSON(w, http.StatusForbidden, map[string]string{"__type": "WAFInvalidParameterException", "message": "cross-account ResourceArn denied"})
			return true
		}
		_ = s.ec2Store.Delete(ctx, sid, assocKind, assocID(reg, req.ResourceArn))
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListResourcesForWebACL":
		var req struct {
			WebACLArn string `json:"WebACLArn"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || req.WebACLArn == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"__type": "WAFInvalidParameterException", "message": "WebACLArn is required"})
			return true
		}
		all, _ := ec2cp.ListTypedByAccount[Association](ctx, s.ec2Store, sid, acct, assocKind)
		res := make([]string, 0)
		for _, a := range all {
			if a.Region == reg && a.WebACLARN == req.WebACLArn {
				res = append(res, a.ResourceARN)
			}
		}
		sort.Strings(res)
		writeJSON(w, http.StatusOK, map[string]any{"ResourceArns": res})
		return true

	case "GetWebACLForResource":
		var req struct {
			ResourceArn string `json:"ResourceArn"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || req.ResourceArn == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"__type": "WAFInvalidParameterException", "message": "ResourceArn is required"})
			return true
		}
		var existing Association
		ok, _ := s.ec2Store.Get(ctx, sid, assocKind, assocID(reg, req.ResourceArn), &existing)
		if !ok || existing.AccountID != acct {
			writeJSON(w, http.StatusOK, map[string]any{})
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"WebACL": map[string]any{"ARN": existing.WebACLARN}})
		return true
	}
	return false
}

// ListAll returns all associations for debugging/testing.
func (s *Service) ListAll(ctx context.Context, sid, acct string) ([]Association, error) {
	return ec2cp.ListTypedByAccount[Association](ctx, s.ec2Store, sid, acct, assocKind)
}
