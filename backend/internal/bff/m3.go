package bff

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/lambda"
	"github.com/Fabi0x01/aws-arena/backend/internal/terminal"
)

const (
	maxLambdaZipFiles = 200
	maxLambdaZipBytes = 4 * 1024 * 1024 // 4 MiB
)

func validateLambdaZipPath(p string) error {
	if p == "" || strings.TrimSpace(p) == "" {
		return errors.New("file path must not be empty")
	}
	if strings.HasPrefix(p, "/") {
		return errors.New("file path must not start with /")
	}
	if strings.Contains(p, "\\") {
		return errors.New("file path must not contain backslashes")
	}
	if strings.ContainsRune(p, 0) {
		return errors.New("file path must not contain null bytes")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return errors.New("invalid file path segment in " + p)
		}
	}
	return nil
}

func zipMergedFiles(existingZip []byte, updates map[string]string, deleted []string) (string, error) {
	deletedSet := make(map[string]struct{}, len(deleted))
	for _, p := range deleted {
		if err := validateLambdaZipPath(p); err != nil {
			return "", err
		}
		deletedSet[p] = struct{}{}
	}
	for k := range updates {
		if err := validateLambdaZipPath(k); err != nil {
			return "", err
		}
	}

	merged := make(map[string][]byte, len(updates))
	if len(existingZip) > 0 {
		zr, err := zip.NewReader(bytes.NewReader(existingZip), int64(len(existingZip)))
		if err != nil {
			return "", err
		}
		var existingTotal int64
		for _, zf := range zr.File {
			if zf.FileInfo().IsDir() {
				continue
			}
			if _, skip := deletedSet[zf.Name]; skip {
				continue
			}
			if _, overwritten := updates[zf.Name]; overwritten {
				continue
			}
			rc, err := zf.Open()
			if err != nil {
				return "", err
			}
			remaining := int64(maxLambdaZipBytes) - existingTotal
			if remaining < 0 {
				_ = rc.Close()
				return "", errors.New("total file size exceeds 4 MiB limit")
			}
			data, err := io.ReadAll(io.LimitReader(rc, remaining+1))
			_ = rc.Close()
			if err != nil {
				return "", err
			}
			if int64(len(data)) > remaining {
				return "", errors.New("total file size exceeds 4 MiB limit")
			}
			existingTotal += int64(len(data))
			merged[zf.Name] = data
		}
	}

	for k, v := range updates {
		merged[k] = []byte(v)
	}

	if len(merged) == 0 {
		return "", errors.New("files map must not be empty")
	}
	if len(merged) > maxLambdaZipFiles {
		return "", errors.New("too many files (max 200)")
	}
	keys := make([]string, 0, len(merged))
	totalBytes := 0
	for k, v := range merged {
		if err := validateLambdaZipPath(k); err != nil {
			return "", err
		}
		totalBytes += len(v)
		if totalBytes > maxLambdaZipBytes {
			return "", errors.New("total file size exceeds 4 MiB limit")
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, k := range keys {
		hdr := &zip.FileHeader{
			Name:     k,
			Method:   zip.Deflate,
			Modified: time.Time{},
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return "", err
		}
		if _, err := w.Write(merged[k]); err != nil {
			return "", err
		}
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

func zipFiles(files map[string]string) (string, error) {
	return zipMergedFiles(nil, files, nil)
}

func decodeLogResultHeader(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return raw
	}
	return string(decoded)
}

func zipSingleFile(filename, content string) (string, error) {
	return zipFiles(map[string]string{filename: content})
}

func defaultFilenameForRuntime(rt string) string {
	r := strings.ToLower(rt)
	if strings.HasPrefix(r, "node") {
		return "index.mjs"
	}
	if strings.HasPrefix(r, "provided") {
		return "bootstrap"
	}
	return "index.py"
}

func (h *Handler) registerM3Routes() {
	// --- Lambda ---
	h.mux.HandleFunc("GET /api/console/lambda/functions", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		errs := map[string]string{}
		fns := []lambda.FunctionConfig{}
		esms := []lambda.EventSourceMapping{}
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{"functions": fns, "event_sources": esms, "errors": errs})
			return
		}
		reg := h.resolveRegion(r, sess)
		if code, body := h.callGateway(r.Context(), caller, reg, "lambda", http.MethodGet, "/2015-03-31/functions", nil, nil); code < 400 {
			var parsed struct {
				Functions []lambda.FunctionConfig `json:"Functions"`
			}
			if json.Unmarshal([]byte(body), &parsed) == nil && parsed.Functions != nil {
				fns = parsed.Functions
			}
		} else {
			errs["functions"] = body
		}
		if code, body := h.callGateway(r.Context(), caller, reg, "lambda", http.MethodGet, "/2015-03-31/event-source-mappings/", nil, nil); code < 400 {
			var parsed struct {
				EventSourceMappings []lambda.EventSourceMapping `json:"EventSourceMappings"`
			}
			if json.Unmarshal([]byte(body), &parsed) == nil && parsed.EventSourceMappings != nil {
				esms = filterRegionSlice(parsed.EventSourceMappings, reg, func(x lambda.EventSourceMapping) string { return x.Region })
			}
		} else {
			errs["event_sources"] = body
		}
		writeJSON(w, http.StatusOK, map[string]any{"functions": fns, "event_sources": esms, "errors": errs})
	})

	h.mux.HandleFunc("POST /api/console/lambda/functions", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		var req struct {
			FunctionName     string            `json:"function_name"`
			Runtime          string            `json:"runtime"`
			Handler          string            `json:"handler"`
			Role             string            `json:"role"`
			CodeText         string            `json:"code_text"`
			ZipBase64        string            `json:"zip_base64"`
			Env              map[string]string `json:"env"`
			SubnetIDs        []string          `json:"subnet_ids"`
			SecurityGroupIDs []string          `json:"security_group_ids"`
			Timeout          int               `json:"timeout"`
			MemorySize       int               `json:"memory_size"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if req.FunctionName == "" || req.Role == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "function_name and role are required"})
			return
		}
		zipB64 := req.ZipBase64
		if zipB64 == "" && req.CodeText != "" {
			z, err := zipSingleFile(defaultFilenameForRuntime(req.Runtime), req.CodeText)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			zipB64 = z
		}
		payload := map[string]any{
			"FunctionName": req.FunctionName,
			"Runtime":      req.Runtime,
			"Handler":      req.Handler,
			"Role":         req.Role,
			"Code":         map[string]any{"ZipFile": zipB64},
		}
		if req.Timeout > 0 {
			payload["Timeout"] = req.Timeout
		}
		if req.MemorySize >= 128 {
			payload["MemorySize"] = req.MemorySize
		}
		if len(req.Env) > 0 {
			payload["Environment"] = map[string]any{"Variables": req.Env}
		}
		if len(req.SubnetIDs) > 0 || len(req.SecurityGroupIDs) > 0 {
			payload["VpcConfig"] = map[string]any{
				"SubnetIds":        req.SubnetIDs,
				"SecurityGroupIds": req.SecurityGroupIDs,
			}
		}
		raw, _ := json.Marshal(payload)
		code, respBody := h.callGateway(r.Context(), caller, h.resolveRegion(r, sess), "lambda", http.MethodPost, "/2015-03-31/functions",
			map[string]string{"Content-Type": "application/json"}, raw)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": respBody})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(respBody))
	})

	h.mux.HandleFunc("POST /api/console/lambda/functions/{name}/invoke", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		name := r.PathValue("name")
		var req struct {
			Payload   string `json:"payload"`
			Qualifier string `json:"qualifier"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if strings.TrimSpace(req.Payload) == "" {
			req.Payload = "{}"
		}
		invPath := "/2015-03-31/functions/" + url.PathEscape(name) + "/invocations"
		if q := strings.TrimSpace(req.Qualifier); q != "" {
			invPath += "?Qualifier=" + url.QueryEscape(q)
		}
		code, respHdr, respBody := h.callGatewayWithHeaders(r.Context(), caller, h.resolveRegion(r, sess), "lambda", http.MethodPost,
			invPath,
			map[string]string{"Content-Type": "application/json", "X-Amz-Log-Type": "Tail"},
			[]byte(req.Payload))
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": respBody})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status_code":    code,
			"payload":        respBody,
			"function_error": respHdr.Get("X-Amz-Function-Error"),
			"log_result":     decodeLogResultHeader(respHdr.Get("X-Amz-Log-Result")),
		})
	})

	h.mux.HandleFunc("POST /api/console/lambda/functions/{name}/delete", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		name := r.PathValue("name")
		code, respBody := h.callGateway(r.Context(), caller, h.resolveRegion(r, sess), "lambda", http.MethodDelete,
			"/2015-03-31/functions/"+url.PathEscape(name), nil, nil)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": respBody})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	})

	h.mux.HandleFunc("GET /api/console/lambda/functions/{name}/detail", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		acct := h.activeAccountID(r, sess)
		name := r.PathValue("name")
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		code, respBody := h.callGateway(r.Context(), caller, h.resolveRegion(r, sess), "lambda", http.MethodGet,
			"/2015-03-31/functions/"+url.PathEscape(name), nil, nil)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": respBody})
			return
		}
		var detail map[string]any
		_ = json.Unmarshal([]byte(respBody), &detail)
		pCode, pBody := h.callGateway(r.Context(), caller, h.resolveRegion(r, sess), "lambda", http.MethodGet,
			"/2015-03-31/functions/"+url.PathEscape(name)+"/policy", nil, nil)
		var policyStr string
		if pCode < 400 {
			var pr struct {
				Policy string `json:"Policy"`
			}
			if json.Unmarshal([]byte(pBody), &pr) == nil {
				policyStr = pr.Policy
			}
		}
		codeFiles := map[string]string{}
		codeFilesTruncated := false
		if h.deps.Lambda != nil {
			if _, zipBytes, err := h.deps.Lambda.Store().GetFunction(r.Context(), sess.ID, acct, h.resolveRegion(r, sess), name); err == nil && len(zipBytes) > 0 {
				if zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes))); err == nil {
					const maxTotalBytes = 2 * 1024 * 1024
					const maxFiles = 50
					const maxSingleFile = 256 * 1024
					totalBytes := 0
					fileCount := 0
					for _, zf := range zr.File {
						if zf.FileInfo().IsDir() {
							continue
						}
						if fileCount >= maxFiles || totalBytes >= maxTotalBytes {
							codeFilesTruncated = true
							break
						}
						if zf.UncompressedSize64 > maxSingleFile {
							codeFilesTruncated = true
							continue
						}
						rc, err := zf.Open()
						if err != nil {
							codeFilesTruncated = true
							continue
						}
						remaining := maxTotalBytes - totalBytes
						if remaining > maxSingleFile {
							remaining = maxSingleFile
						}
						data, err := io.ReadAll(io.LimitReader(rc, int64(remaining)+1))
						_ = rc.Close()
						if err != nil {
							codeFilesTruncated = true
							continue
						}
						if len(data) > remaining {
							codeFilesTruncated = true
							continue
						}
						if !utf8.Valid(data) {
							codeFilesTruncated = true
							continue
						}
						totalBytes += len(data)
						fileCount++
						codeFiles[zf.Name] = string(data)
					}
				}
			}
		}
		reg := h.resolveRegion(r, sess)
		versions := []any{}
		if vCode, vBody := h.callGateway(r.Context(), caller, reg, "lambda", http.MethodGet,
			"/2015-03-31/functions/"+url.PathEscape(name)+"/versions", nil, nil); vCode < 400 {
			var vr struct {
				Versions []any `json:"Versions"`
			}
			if json.Unmarshal([]byte(vBody), &vr) == nil && vr.Versions != nil {
				versions = vr.Versions
			}
		}
		aliases := []any{}
		if aCode, aBody := h.callGateway(r.Context(), caller, reg, "lambda", http.MethodGet,
			"/2015-03-31/functions/"+url.PathEscape(name)+"/aliases", nil, nil); aCode < 400 {
			var ar struct {
				Aliases []any `json:"Aliases"`
			}
			if json.Unmarshal([]byte(aBody), &ar) == nil && ar.Aliases != nil {
				aliases = ar.Aliases
			}
		}
		var fnURL any
		if uCode, uBody := h.callGateway(r.Context(), caller, reg, "lambda", http.MethodGet,
			"/2021-10-31/functions/"+url.PathEscape(name)+"/url", nil, nil); uCode < 400 {
			var ur map[string]any
			if json.Unmarshal([]byte(uBody), &ur) == nil {
				fnURL = ur
			}
		}
		var concurrency any
		if cCode, cBody := h.callGateway(r.Context(), caller, reg, "lambda", http.MethodGet,
			"/2017-10-31/functions/"+url.PathEscape(name)+"/concurrency", nil, nil); cCode < 400 {
			var cr map[string]any
			if json.Unmarshal([]byte(cBody), &cr) == nil {
				concurrency = cr
			}
		}
		tags := map[string]string{}
		if cfg, ok := detail["Configuration"].(map[string]any); ok {
			if fnARN, ok := cfg["FunctionArn"].(string); ok && fnARN != "" {
				if tCode, tBody := h.callGateway(r.Context(), caller, reg, "lambda", http.MethodGet,
					"/2017-03-31/tags/"+url.PathEscape(fnARN), nil, nil); tCode < 400 {
					var tr struct {
						Tags map[string]string `json:"Tags"`
					}
					if json.Unmarshal([]byte(tBody), &tr) == nil && tr.Tags != nil {
						tags = tr.Tags
					}
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"detail":               detail,
			"policy":               policyStr,
			"code_files":           codeFiles,
			"code_files_truncated": codeFilesTruncated,
			"versions":             versions,
			"aliases":              aliases,
			"function_url":         fnURL,
			"concurrency":          concurrency,
			"tags":                 tags,
		})
	})

	h.mux.HandleFunc("POST /api/console/lambda/functions/{name}/code", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		name := r.PathValue("name")
		var req struct {
			Files        map[string]string `json:"files"`
			DeletedFiles []string          `json:"deleted_files"`
			ReplaceAll   bool              `json:"replace_all"`
			CodeText     string            `json:"code_text"`
			Filename     string            `json:"filename"`
			Runtime      string            `json:"runtime"`
			ZipBase64    string            `json:"zip_base64"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		acct := h.activeAccountID(r, sess)
		reg := h.resolveRegion(r, sess)
		zipB64 := req.ZipBase64
		if zipB64 == "" {
			var z string
			var err error
			if req.Files != nil || len(req.DeletedFiles) > 0 {
				var existingZip []byte
				if !req.ReplaceAll {
					gCode, gBody := h.callGateway(r.Context(), caller, reg, "lambda", http.MethodGet,
						"/2015-03-31/functions/"+url.PathEscape(name), nil, nil)
					if gCode >= 400 && gCode != http.StatusNotFound {
						writeJSON(w, gCode, map[string]string{"error": gBody})
						return
					}
					if gCode < 400 && h.deps.Lambda != nil {
						if _, zb, gerr := h.deps.Lambda.Store().GetFunction(r.Context(), sess.ID, acct, reg, name); gerr == nil {
							existingZip = zb
						} else if !errors.Is(gerr, sql.ErrNoRows) {
							writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load existing function code: " + gerr.Error()})
							return
						}
					}
				}
				z, err = zipMergedFiles(existingZip, req.Files, req.DeletedFiles)
			} else {
				fname := req.Filename
				if fname == "" {
					fname = defaultFilenameForRuntime(req.Runtime)
				}
				z, err = zipSingleFile(fname, req.CodeText)
			}
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			zipB64 = z
		}
		raw, _ := json.Marshal(map[string]string{"ZipFile": zipB64})
		code, respBody := h.callGateway(r.Context(), caller, reg, "lambda", http.MethodPut,
			"/2015-03-31/functions/"+url.PathEscape(name)+"/code",
			map[string]string{"Content-Type": "application/json"}, raw)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": respBody})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(respBody))
	})

	// --- ELBv2 ---
	h.mux.HandleFunc("GET /api/console/elbv2/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		reg := h.resolveRegion(r, sess)
		errs := map[string]string{}
		type tgView struct {
			elbv2.TargetGroup
			Health []elbv2.TargetHealthDesc `json:"health"`
		}
		lbs := []elbv2.LoadBalancer{}
		tgViews := []tgView{}
		listeners := []elbv2.Listener{}
		rules := []elbv2.Rule{}
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"load_balancers": lbs,
				"target_groups":  tgViews,
				"listeners":      listeners,
				"rules":          rules,
				"errors":         errs,
			})
			return
		}
		ctx := r.Context()
		if code, body := h.elbCall(ctx, caller, reg, "DescribeLoadBalancers"); code < 400 {
			lbs = parseELBLoadBalancers(body, reg)
			for i := range lbs {
				if aCode, aBody := h.elbCallForm(ctx, caller, reg, "DescribeLoadBalancerAttributes", url.Values{"LoadBalancerArn": {lbs[i].ARN}}); aCode < 400 {
					lbs[i].Attributes = parseELBAttributes(aBody)
				} else if aCode != http.StatusNotFound && !isAWSErrorCode(aBody, "LoadBalancerNotFound") {
					if _, exists := errs["load_balancer_attributes"]; !exists {
						errs["load_balancer_attributes"] = aBody
					}
				}
			}
		} else {
			errs["load_balancers"] = body
		}
		if code, body := h.elbCall(ctx, caller, reg, "DescribeTargetGroups"); code < 400 {
			tgs := parseELBTargetGroups(body, reg)
			tgViews = make([]tgView, 0, len(tgs))
			for _, tg := range tgs {
				if aCode, aBody := h.elbCallForm(ctx, caller, reg, "DescribeTargetGroupAttributes", url.Values{"TargetGroupArn": {tg.ARN}}); aCode < 400 {
					tg.Attributes = parseELBAttributes(aBody)
				} else if aCode != http.StatusNotFound && !isAWSErrorCode(aBody, "TargetGroupNotFound") {
					if _, exists := errs["target_group_attributes"]; !exists {
						errs["target_group_attributes"] = aBody
					}
				}
				health := []elbv2.TargetHealthDesc{}
				if hCode, hBody := h.elbCallForm(ctx, caller, reg, "DescribeTargetHealth", url.Values{"TargetGroupArn": {tg.ARN}}); hCode < 400 {
					health = parseELBTargetHealth(hBody)
				} else if _, exists := errs["target_health"]; !exists {
					errs["target_health"] = hBody
				}
				tgViews = append(tgViews, tgView{
					TargetGroup: tg,
					Health:      health,
				})
			}
		} else {
			errs["target_groups"] = body
		}
		var tagARNs []string
		for _, lb := range lbs {
			if lb.ARN != "" {
				tagARNs = append(tagARNs, lb.ARN)
			}
		}
		for _, tgv := range tgViews {
			if tgv.ARN != "" {
				tagARNs = append(tagARNs, tgv.ARN)
			}
		}
		tagMap := map[string]map[string]string{}
		for _, batch := range chunkStrings(tagARNs, 20) {
			params := url.Values{}
			for i, arn := range batch {
				params.Set("ResourceArns.member."+itoa(i+1), arn)
			}
			if tCode, tBody := h.elbCallForm(ctx, caller, reg, "DescribeTags", params); tCode < 400 {
				for arn, tm := range parseELBTags(tBody) {
					tagMap[arn] = tm
				}
			} else if tCode != http.StatusNotFound && !isAWSErrorCode(tBody, "LoadBalancerNotFound") {
				if _, exists := errs["tags"]; !exists {
					errs["tags"] = tBody
				}
			}
		}
		for i := range lbs {
			if tm, ok := tagMap[lbs[i].ARN]; ok {
				lbs[i].Tags = tm
			}
		}
		for i := range tgViews {
			if tm, ok := tagMap[tgViews[i].ARN]; ok {
				tgViews[i].Tags = tm
			}
		}
		if code, body := h.elbCall(ctx, caller, reg, "DescribeListeners"); code < 400 {
			listeners = parseELBListeners(body, reg)
			for _, ls := range listeners {
				if rCode, rBody := h.elbCallForm(ctx, caller, reg, "DescribeRules", url.Values{"ListenerArn": {ls.ARN}}); rCode < 400 {
					rules = append(rules, parseELBRules(rBody, ls.ARN, reg)...)
				} else if _, exists := errs["rules"]; !exists {
					errs["rules"] = rBody
				}
			}
		} else {
			errs["listeners"] = body
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"load_balancers": lbs,
			"target_groups":  tgViews,
			"listeners":      listeners,
			"rules":          rules,
			"errors":         errs,
		})
	})

	h.mux.HandleFunc("POST /api/console/elbv2/load-balancers", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		var req struct {
			Name             string   `json:"name"`
			Type             string   `json:"type"`
			Scheme           string   `json:"scheme"`
			SubnetIDs        []string `json:"subnet_ids"`
			SecurityGroupIDs []string `json:"security_group_ids"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		form := url.Values{
			"Action": {"CreateLoadBalancer"},
			"Name":   {req.Name},
			"Type":   {req.Type},
			"Scheme": {req.Scheme},
		}
		for i, sid := range req.SubnetIDs {
			form.Set("Subnets.member."+itoa(i+1), sid)
		}
		for i, sg := range req.SecurityGroupIDs {
			form.Set("SecurityGroups.member."+itoa(i+1), sg)
		}
		code, respBody := h.callGateway(r.Context(), caller, h.resolveRegion(r, sess), "elasticloadbalancing", http.MethodPost, "/",
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": respBody})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"xml": respBody})
	})

	// --- Edge (API Gateway v1/v2, Cognito, CloudFront) ---
	h.mux.HandleFunc("GET /api/console/edge/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		errs := map[string]string{}
		out := map[string]any{
			"rest_apis":     []any{},
			"http_apis":     []any{},
			"user_pools":    []any{},
			"distributions": []any{},
			"errors":        errs,
		}
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		reg := h.resolveRegion(r, sess)

		if code, body := h.callGateway(r.Context(), caller, reg, "apigateway", http.MethodGet, "/restapis", nil, nil); code < 400 {
			var parsed struct {
				Item  []any `json:"item"`
				Items []any `json:"items"`
			}
			if json.Unmarshal([]byte(body), &parsed) == nil {
				if parsed.Item != nil {
					out["rest_apis"] = parsed.Item
				} else if parsed.Items != nil {
					out["rest_apis"] = parsed.Items
				}
			}
		} else {
			errs["apigateway"] = body
		}

		if code, body := h.callGateway(r.Context(), caller, reg, "apigateway", http.MethodGet, "/v2/apis", nil, nil); code < 400 {
			var parsed struct {
				Items []any `json:"items"`
			}
			if json.Unmarshal([]byte(body), &parsed) == nil && parsed.Items != nil {
				out["http_apis"] = parsed.Items
			}
		} else {
			errs["apigatewayv2"] = body
		}

		if code, body := h.callGateway(r.Context(), caller, reg, "cognito-idp", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "AWSCognitoIdentityProviderService.ListUserPools", "Content-Type": "application/x-amz-json-1.1"},
			[]byte(`{"MaxResults":60}`)); code < 400 {
			var parsed struct {
				UserPools []any `json:"UserPools"`
			}
			if json.Unmarshal([]byte(body), &parsed) == nil && parsed.UserPools != nil {
				out["user_pools"] = parsed.UserPools
			}
		} else {
			errs["cognito-idp"] = body
		}

		if code, body := h.callGateway(r.Context(), caller, primaryRegion(sess), "cloudfront", http.MethodGet, "/2020-05-31/distribution", nil, nil); code < 400 {
			out["distributions_xml"] = body
			out["distributions"] = parseDistributionSummaries(body)
		} else {
			errs["cloudfront"] = body
		}
		writeJSON(w, http.StatusOK, out)
	})

	// --- Data & Integration ---
	h.mux.HandleFunc("GET /api/console/data/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		acct := h.activeAccountID(r, sess)
		errs := map[string]string{}
		out := map[string]any{
			"tables":         []string{},
			"queues":         []string{},
			"topics":         []string{},
			"buses":          []any{},
			"state_machines": []any{},
			"streams":        []string{},
			"db_instances":   []any{},
			"cache_clusters": []any{},
			"tcp_proxies":    []any{},
			"errors":         errs,
		}
		reg := h.resolveRegion(r, sess)
		if h.deps.TCPProxies != nil {
			if proxies, err := h.deps.TCPProxies.List(r.Context(), sess.ID, acct); err == nil && proxies != nil {
				out["tcp_proxies"] = filterRegionSlice(proxies, reg, func(x elbv2.TCPProxyRecord) string { return x.Region })
			}
		}
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}

		if code, body := h.callGateway(r.Context(), caller, reg, "dynamodb", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "DynamoDB_20120810.ListTables", "Content-Type": "application/x-amz-json-1.0"}, []byte("{}")); code < 400 {
			var p struct {
				TableNames []string `json:"TableNames"`
			}
			if json.Unmarshal([]byte(body), &p) == nil && p.TableNames != nil {
				out["tables"] = p.TableNames
			}
		} else {
			errs["dynamodb"] = body
		}
		if code, body := h.callGateway(r.Context(), caller, reg, "sqs", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "AmazonSQS.ListQueues", "Content-Type": "application/x-amz-json-1.0"}, []byte("{}")); code < 400 {
			var p struct {
				QueueUrls []string `json:"QueueUrls"`
			}
			if json.Unmarshal([]byte(body), &p) == nil && p.QueueUrls != nil {
				out["queues"] = p.QueueUrls
			}
		} else {
			errs["sqs"] = body
		}
		if code, body := h.callGateway(r.Context(), caller, reg, "sns", http.MethodPost, "/",
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte("Action=ListTopics")); code < 400 {
			out["topics"] = extractAllXMLValues(body, "TopicArn")
		} else {
			errs["sns"] = body
		}
		if code, body := h.callGateway(r.Context(), caller, reg, "events", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "AWSEvents.ListEventBuses", "Content-Type": "application/x-amz-json-1.1"}, []byte("{}")); code < 400 {
			var p struct {
				EventBuses []any `json:"EventBuses"`
			}
			if json.Unmarshal([]byte(body), &p) == nil && p.EventBuses != nil {
				out["buses"] = p.EventBuses
			}
		} else {
			errs["events"] = body
		}
		if code, body := h.callGateway(r.Context(), caller, reg, "states", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "AWSStepFunctions.ListStateMachines", "Content-Type": "application/x-amz-json-1.0"}, []byte("{}")); code < 400 {
			var p struct {
				StateMachines []any `json:"stateMachines"`
			}
			if json.Unmarshal([]byte(body), &p) == nil && p.StateMachines != nil {
				out["state_machines"] = p.StateMachines
			}
		} else {
			errs["states"] = body
		}
		if code, body := h.callGateway(r.Context(), caller, reg, "kinesis", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "Kinesis_20131202.ListStreams", "Content-Type": "application/x-amz-json-1.1"}, []byte("{}")); code < 400 {
			var p struct {
				StreamNames []string `json:"StreamNames"`
			}
			if json.Unmarshal([]byte(body), &p) == nil && p.StreamNames != nil {
				out["streams"] = p.StreamNames
			}
		} else {
			errs["kinesis"] = body
		}
		if code, body := h.callGateway(r.Context(), caller, reg, "rds", http.MethodPost, "/",
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte("Action=DescribeDBInstances")); code < 400 {
			out["db_instances"] = parseXMLBlocks(body, "DBInstance", []string{"DBInstanceIdentifier", "Engine", "EngineVersion", "DBInstanceStatus", "MasterUsername", "PubliclyAccessible", "Address", "Port", "LocalPort"})
		} else {
			errs["rds"] = body
		}
		if code, body := h.callGateway(r.Context(), caller, reg, "elasticache", http.MethodPost, "/",
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte("Action=DescribeCacheClusters&ShowCacheNodeInfo=true")); code < 400 {
			out["cache_clusters"] = parseXMLBlocks(body, "CacheCluster", []string{"CacheClusterId", "Engine", "CacheClusterStatus", "Address", "Port"})
		} else {
			errs["elasticache"] = body
		}
		writeJSON(w, http.StatusOK, out)
	})

	h.mux.HandleFunc("POST /api/console/data/tcp-proxy/attach", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		acct := h.activeAccountID(r, sess)
		reg := h.resolveRegion(r, sess)
		if h.deps.TCPProxies == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "tcp proxy manager unavailable"})
			return
		}
		var req struct {
			Kind             string   `json:"kind"`
			ResourceID       string   `json:"resource_id"`
			SubnetID         string   `json:"subnet_id"`
			SecurityGroupIDs []string `json:"security_group_ids"`
			ListenPort       int      `json:"listen_port"`
			UpstreamAddr     string   `json:"upstream_addr"`
			HostPort         int      `json:"host_port"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		extra := url.Values{}
		if strings.TrimSpace(req.SubnetID) != "" {
			extra.Set("SubnetId.1", strings.TrimSpace(req.SubnetID))
		}
		if code, body := h.ec2Call(r.Context(), caller, reg, "DescribeSubnets", extra); code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		switch strings.ToLower(strings.TrimSpace(req.Kind)) {
		case "rds":
			form := url.Values{"Action": {"DescribeDBInstances"}}
			if strings.TrimSpace(req.ResourceID) != "" {
				form.Set("DBInstanceIdentifier", strings.TrimSpace(req.ResourceID))
			}
			if code, body := h.callGateway(r.Context(), caller, reg, "rds", http.MethodPost, "/", gwFormHeaders(), []byte(form.Encode())); code >= 400 {
				writeJSON(w, code, map[string]string{"error": body})
				return
			}
		case "elasticache":
			form := url.Values{"Action": {"DescribeCacheClusters"}, "ShowCacheNodeInfo": {"true"}}
			if strings.TrimSpace(req.ResourceID) != "" {
				form.Set("CacheClusterId", strings.TrimSpace(req.ResourceID))
			}
			if code, body := h.callGateway(r.Context(), caller, reg, "elasticache", http.MethodPost, "/", gwFormHeaders(), []byte(form.Encode())); code >= 400 {
				writeJSON(w, code, map[string]string{"error": body})
				return
			}
		}
		rec, err := h.deps.TCPProxies.Attach(r.Context(), sess.ID, acct, reg, req.Kind, req.ResourceID, req.SubnetID, req.SecurityGroupIDs, req.ListenPort, req.UpstreamAddr, req.HostPort)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, rec)
	})

	h.mux.HandleFunc("POST /api/console/data/tcp-proxy/host-port", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		acct := h.activeAccountID(r, sess)
		reg := h.resolveRegion(r, sess)
		if h.deps.TCPProxies == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "tcp proxy manager unavailable"})
			return
		}
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		if code, body := h.ec2Call(r.Context(), caller, reg, "DescribeSubnets", nil); code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var req struct {
			ID       string `json:"id"`
			HostPort int    `json:"host_port"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		rec, err := h.deps.TCPProxies.SetHostPort(r.Context(), sess.ID, acct, req.ID, req.HostPort)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, rec)
	})

	// --- Ops & Security (SSM, Secrets Manager, Parameter Store, Logs, Metrics, CloudTrail) ---
	h.mux.HandleFunc("GET /api/console/ops/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		caller := h.resolveCaller(r, sess.ID)
		acct := h.activeAccountID(r, sess)
		errs := map[string]string{}

		type instView struct {
			ID        string `json:"id"`
			State     string `json:"state"`
			PrivateIP string `json:"private_ip"`
			SubnetID  string `json:"subnet_id"`
			SSMReady  bool   `json:"ssm_ready"`
			SSMReason string `json:"ssm_reason"`
		}
		reg := h.resolveRegion(r, sess)
		instViews := make([]instView, 0)
		out := map[string]any{
			"secrets":      []any{},
			"parameters":   []any{},
			"log_groups":   []any{},
			"metrics":      []any{},
			"audit_events": []any{},
			"instances":    instViews,
			"errors":       errs,
		}
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}

		if code, body := h.ec2Call(r.Context(), caller, reg, "DescribeInstances", nil); code < 400 {
			insts := parseEC2Instances(body, acct, reg)
			instViews = make([]instView, 0, len(insts))
			for _, inst := range insts {
				ready := false
				reason := "SSM readiness checker unavailable"
				if h.deps.Terminal != nil {
					st, msg := h.deps.Terminal.CheckSSMReadiness(r.Context(), sess.ID, acct, inst.ID)
					ready = st == http.StatusOK
					reason = msg
				}
				instViews = append(instViews, instView{
					ID: inst.ID, State: inst.State, PrivateIP: inst.PrivateIP, SubnetID: inst.SubnetID,
					SSMReady: ready, SSMReason: reason,
				})
			}
			out["instances"] = instViews
		} else {
			errs["ec2"] = body
		}

		svcF := r.URL.Query().Get("service")
		actF := r.URL.Query().Get("action")
		ctPayload := map[string]any{"MaxResults": 50}
		var attrs []map[string]string
		if svcF != "" {
			attrs = append(attrs, map[string]string{"AttributeKey": "EventSource", "AttributeValue": svcF})
		}
		if actF != "" {
			attrs = append(attrs, map[string]string{"AttributeKey": "EventName", "AttributeValue": actF})
		}
		if len(attrs) > 0 {
			ctPayload["LookupAttributes"] = attrs
		}
		ctRaw, _ := json.Marshal(ctPayload)
		if code, body := h.callGateway(r.Context(), caller, reg, "cloudtrail", http.MethodPost, "/", gwJSONHeaders(ctEventsTarget), ctRaw); code < 400 {
			if h.deps.CloudTrail != nil {
				if evs, err := h.deps.CloudTrail.QueryAuditEvents(r.Context(), sess.ID, acct, svcF, actF, "", 50); err == nil {
					out["audit_events"] = evs
				}
			}
		} else {
			errs["cloudtrail"] = body
		}

		if code, body := h.callGateway(r.Context(), caller, reg, "secretsmanager", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "secretsmanager.ListSecrets", "Content-Type": "application/x-amz-json-1.1"}, []byte("{}")); code < 400 {
			var p struct {
				SecretList []any `json:"SecretList"`
			}
			if json.Unmarshal([]byte(body), &p) == nil && p.SecretList != nil {
				out["secrets"] = p.SecretList
			}
		} else {
			errs["secretsmanager"] = body
		}
		if code, body := h.callGateway(r.Context(), caller, reg, "ssm", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "AmazonSSM.DescribeParameters", "Content-Type": "application/x-amz-json-1.1"}, []byte("{}")); code < 400 {
			var p struct {
				Parameters []any `json:"Parameters"`
			}
			if json.Unmarshal([]byte(body), &p) == nil && p.Parameters != nil {
				out["parameters"] = p.Parameters
			}
		} else {
			errs["ssm"] = body
		}
		if code, body := h.callGateway(r.Context(), caller, reg, "logs", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "Logs_20140328.DescribeLogGroups", "Content-Type": "application/x-amz-json-1.1"}, []byte("{}")); code < 400 {
			var p struct {
				LogGroups []any `json:"logGroups"`
			}
			if json.Unmarshal([]byte(body), &p) == nil && p.LogGroups != nil {
				out["log_groups"] = p.LogGroups
			}
		} else {
			errs["logs"] = body
		}
		if code, body := h.callGateway(r.Context(), caller, reg, "monitoring", http.MethodPost, "/",
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte("Action=ListMetrics")); code < 400 {
			out["metrics"] = parseListMetricsXML(body)
		} else {
			errs["cloudwatch"] = body
		}
		writeJSON(w, http.StatusOK, out)
	})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func findOpenTag(s, tag string) (start, end int) {
	needle := "<" + tag
	offset := 0
	for {
		idx := strings.Index(s[offset:], needle)
		if idx < 0 {
			return -1, -1
		}
		abs := offset + idx
		after := abs + len(needle)
		if after < len(s) {
			ch := s[after]
			if ch == '>' {
				return abs, after + 1
			}
			if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
				gt := strings.IndexByte(s[after:], '>')
				if gt < 0 {
					return -1, -1
				}
				// Skip self-closing tags like <member attr="x"/>
				if gt > 0 && s[after+gt-1] == '/' {
					offset = after + gt + 1
					continue
				}
				return abs, after + gt + 1
			}
		}
		offset = after
	}
}

func extractAllXMLValues(xmlBody, tag string) []string {
	closeTag := "</" + tag + ">"
	out := make([]string, 0)
	rem := xmlBody
	for {
		_, contentStart := findOpenTag(rem, tag)
		if contentStart < 0 {
			break
		}
		rem = rem[contentStart:]
		j := strings.Index(rem, closeTag)
		if j < 0 {
			break
		}
		out = append(out, html.UnescapeString(rem[:j]))
		rem = rem[j+len(closeTag):]
	}
	return out
}

func parseXMLBlocks(xmlBody, blockTag string, fields []string) []map[string]string {
	closeTag := "</" + blockTag + ">"
	out := make([]map[string]string, 0)
	rem := xmlBody
	for {
		_, contentStart := findOpenTag(rem, blockTag)
		if contentStart < 0 {
			break
		}
		rem = rem[contentStart:]
		j := strings.Index(rem, closeTag)
		if j < 0 {
			break
		}
		block := rem[:j]
		rem = rem[j+len(closeTag):]
		item := map[string]string{}
		for _, f := range fields {
			if v := extractXMLValue(block, f); v != "" {
				item[f] = html.UnescapeString(v)
			}
		}
		if len(item) > 0 {
			out = append(out, item)
		}
	}
	return out
}

func parseListMetricsXML(xmlBody string) []map[string]string {
	var parsed struct {
		Metrics []struct {
			Namespace  string `xml:"Namespace"`
			MetricName string `xml:"MetricName"`
		} `xml:"ListMetricsResult>Metrics>member"`
	}
	if err := xml.Unmarshal([]byte(xmlBody), &parsed); err != nil {
		return []map[string]string{}
	}
	out := make([]map[string]string, 0, len(parsed.Metrics))
	for _, m := range parsed.Metrics {
		out = append(out, map[string]string{
			"Namespace":  m.Namespace,
			"MetricName": m.MetricName,
		})
	}
	return out
}

func parseDistributionSummaries(xmlBody string) []map[string]string {
	return parseXMLBlocks(xmlBody, "DistributionSummary", []string{"Id", "ARN", "DomainName", "Status", "Comment"})
}

// Keep unused import check satisfied if terminal is only used through deps field type.
var _ *terminal.Handler
