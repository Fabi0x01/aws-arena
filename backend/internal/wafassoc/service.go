package wafassoc

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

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
	fetcher  WAFDataFetcher
	cacheTTL time.Duration

	cacheMu  sync.RWMutex
	aclCache map[string]cachedACL

	rateMu        sync.Mutex
	rateWindows   map[string]rateBucket
	rateLastSweep time.Time

	regexMu    sync.RWMutex
	regexCache map[string]cachedRegex

	sampleMu sync.Mutex
	samples  map[string][]SampledHTTPRequest
}

func NewService(ec2Store *ec2cp.Store) *Service {
	return &Service{
		ec2Store:    ec2Store,
		cacheTTL:    5 * time.Second,
		aclCache:    make(map[string]cachedACL),
		rateWindows: make(map[string]rateBucket),
		regexCache:  make(map[string]cachedRegex),
		samples:     make(map[string][]SampledHTTPRequest),
	}
}

func parseARNAccountRegion(arn string) (acct, reg string, ok bool) {
	if !strings.HasPrefix(arn, "arn:") {
		return "", "", false
	}
	parts := strings.Split(arn, ":")
	if len(parts) < 6 {
		return "", "", false
	}
	service := parts[2]
	reg = parts[3]
	acct = parts[4]
	if acct == "" && service == "apigateway" && reg != "" {
		res := strings.Join(parts[5:], ":")
		if strings.HasPrefix(res, "/restapis/") || strings.HasPrefix(res, "/apis/") {
			return "", reg, true
		}
		return "", "", false
	}
	if len(acct) != 12 {
		return "", "", false
	}
	for _, ch := range acct {
		if ch < '0' || ch > '9' {
			return "", "", false
		}
	}
	return acct, reg, true
}

func validateOwnedARN(arn, wantAcct, wantReg string) (int, string) {
	acct, reg, ok := parseARNAccountRegion(arn)
	if !ok {
		return http.StatusBadRequest, "invalid ARN: " + arn
	}
	isAPIGWEmptyAcct := acct == "" && strings.HasPrefix(arn, "arn:aws:apigateway:")
	if !isAPIGWEmptyAcct && acct != wantAcct {
		return http.StatusForbidden, "cross-account ARN denied"
	}
	if reg == "" {
		if wantReg != "us-east-1" {
			return http.StatusBadRequest, "global ARN requires us-east-1 region"
		}
	} else if reg != wantReg {
		return http.StatusBadRequest, "ARN region mismatch: " + arn
	}
	return 0, ""
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func assocID(accountID, region, resourceARN string) string {
	return accountID + "|" + region + "|" + resourceARN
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
		if code, msg := validateOwnedARN(req.WebACLArn, acct, reg); code != 0 {
			writeJSON(w, code, map[string]string{"__type": "WAFInvalidParameterException", "message": msg})
			return true
		}
		if code, msg := validateOwnedARN(req.ResourceArn, acct, reg); code != 0 {
			writeJSON(w, code, map[string]string{"__type": "WAFInvalidParameterException", "message": msg})
			return true
		}
		id := assocID(acct, reg, req.ResourceArn)
		var existing Association
		if ok, _ := s.ec2Store.Get(ctx, sid, assocKind, id, &existing); ok && existing.AccountID != "" && existing.AccountID != acct {
			writeJSON(w, http.StatusForbidden, map[string]string{"__type": "WAFInvalidParameterException", "message": "cross-account ResourceArn denied"})
			return true
		}
		rec := Association{ResourceARN: req.ResourceArn, WebACLARN: req.WebACLArn, AccountID: acct, Region: reg}
		if err := s.ec2Store.Put(ctx, sid, acct, reg, assocKind, id, rec); err != nil {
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
		if code, msg := validateOwnedARN(req.ResourceArn, acct, reg); code != 0 {
			writeJSON(w, code, map[string]string{"__type": "WAFInvalidParameterException", "message": msg})
			return true
		}
		id := assocID(acct, reg, req.ResourceArn)
		var existing Association
		if ok, _ := s.ec2Store.Get(ctx, sid, assocKind, id, &existing); ok && existing.AccountID != acct {
			writeJSON(w, http.StatusForbidden, map[string]string{"__type": "WAFInvalidParameterException", "message": "cross-account ResourceArn denied"})
			return true
		}
		if err := s.ec2Store.Delete(ctx, sid, assocKind, id); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"__type": "WAFInternalErrorException", "message": err.Error()})
			return true
		}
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
		all, err := ec2cp.ListTypedByAccount[Association](ctx, s.ec2Store, sid, acct, assocKind)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"__type": "WAFInternalErrorException", "message": err.Error()})
			return true
		}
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
		if code, msg := validateOwnedARN(req.ResourceArn, acct, reg); code != 0 {
			writeJSON(w, code, map[string]string{"__type": "WAFInvalidParameterException", "message": msg})
			return true
		}
		var existing Association
		ok, _ := s.ec2Store.Get(ctx, sid, assocKind, assocID(acct, reg, req.ResourceArn), &existing)
		if !ok || existing.AccountID != acct {
			writeJSON(w, http.StatusOK, map[string]any{})
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"WebACL": map[string]any{"ARN": existing.WebACLARN}})
		return true

	case "GetSampledRequests":
		var req struct {
			WebAclArn  string `json:"WebAclArn"`
			MaxItems   int    `json:"MaxItems"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		list := s.getSampledRequests(sid, req.WebAclArn, req.MaxItems)
		now := float64(time.Now().UTC().Unix())
		writeJSON(w, http.StatusOK, map[string]any{
			"SampledRequests": list,
			"PopulationSize":  len(list),
			"TimeWindow":      map[string]float64{"StartTime": now - 3600, "EndTime": now},
		})
		return true
	}
	return false
}

// ListAll returns all associations for debugging/testing.
func (s *Service) ListAll(ctx context.Context, sid, acct string) ([]Association, error) {
	return ec2cp.ListTypedByAccount[Association](ctx, s.ec2Store, sid, acct, assocKind)
}
