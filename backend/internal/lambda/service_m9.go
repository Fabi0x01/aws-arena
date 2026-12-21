package lambda

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func extractLambdaARNAccountRegion(arn string) (acct, reg string, ok bool) {
	parts := strings.Split(arn, ":")
	if len(parts) < 6 || parts[0] != "arn" || parts[2] != "lambda" {
		return "", "", false
	}
	return parts[4], parts[3], true
}

func (s *Service) resolveQualifiedFunction(ctx context.Context, sid, acct, reg, name, qualifier string) (*FunctionConfig, []byte, error) {
	qualifier = strings.TrimSpace(qualifier)
	if qualifier == "" || qualifier == "$LATEST" {
		return s.store.GetFunction(ctx, sid, acct, reg, name)
	}
	if a, _ := s.store.GetAlias(ctx, sid, acct, reg, name, qualifier); a != nil {
		qualifier = pickWeightedAliasVersion(a)
		if qualifier == "" || qualifier == "$LATEST" {
			return s.store.GetFunction(ctx, sid, acct, reg, name)
		}
	}
	ver, err := strconv.Atoi(qualifier)
	if err != nil {
		return nil, nil, nil
	}
	return s.store.GetVersion(ctx, sid, acct, reg, name, ver)
}

func (s *Service) handleM9Op(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity, sid, acct, reg string, writeJSON func(int, any), writeErr func(int, string, string)) bool {
	ctx := r.Context()

	fnNameFromPrefix := func(prefix string) string {
		path := r.URL.Path
		var rest string
		if idx := strings.Index(path, "/functions/"); idx >= 0 {
			rest = path[idx+len("/functions/"):]
		} else {
			rest = strings.TrimPrefix(path, prefix)
		}
		name := strings.Split(rest, "/")[0]
		if unesc, err := url.PathUnescape(name); err == nil {
			name = unesc
		}
		return name
	}
	layerNameAndVer := func() (string, int) {
		rest := strings.TrimPrefix(r.URL.Path, "/2018-10-31/layers/")
		segs := strings.Split(rest, "/")
		lName := segs[0]
		if unesc, err := url.PathUnescape(lName); err == nil {
			lName = unesc
		}
		ver := 0
		if len(segs) >= 3 && segs[1] == "versions" {
			ver, _ = strconv.Atoi(segs[2])
		}
		return lName, ver
	}
	aliasNameFromPath := func(fnName string) string {
		segs := strings.Split(strings.TrimPrefix(r.URL.Path, "/2015-03-31/functions/"), "/")
		if len(segs) >= 3 && segs[1] == "aliases" {
			if unesc, err := url.PathUnescape(segs[2]); err == nil {
				return unesc
			}
			return segs[2]
		}
		_ = fnName
		return ""
	}
	tagARNFromPath := func() string {
		raw := strings.TrimPrefix(r.URL.EscapedPath(), "/2017-03-31/tags/")
		if unesc, err := url.PathUnescape(raw); err == nil {
			return unesc
		}
		return raw
	}

	switch p.Operation {
	case "PublishVersion":
		name := fnNameFromPrefix("/2015-03-31/functions/")
		fn, zipBytes, _ := s.store.GetFunction(ctx, sid, acct, reg, name)
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+name)
			return true
		}
		var req struct {
			Description string `json:"Description"`
		}
		if len(p.RawBody) > 0 {
			_ = json.Unmarshal(p.RawBody, &req)
		}
		cp := *fn
		if req.Description != "" {
			cp.Description = req.Description
		}
		pub, err := s.store.PublishVersion(ctx, sid, acct, reg, name, cp, zipBytes)
		if err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		writeJSON(http.StatusCreated, pub)
		return true

	case "ListVersionsByFunction":
		name := fnNameFromPrefix("/2015-03-31/functions/")
		fn, _, _ := s.store.GetFunction(ctx, sid, acct, reg, name)
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+name)
			return true
		}
		vers, err := s.store.ListVersions(ctx, sid, acct, reg, name)
		if err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		out := make([]FunctionConfig, 0, len(vers)+1)
		out = append(out, *fn)
		out = append(out, vers...)
		writeJSON(http.StatusOK, map[string]any{"Versions": out})
		return true

	case "CreateAlias":
		name := fnNameFromPrefix("/2015-03-31/functions/")
		fn, _, fnErr := s.store.GetFunction(ctx, sid, acct, reg, name)
		if fnErr != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", fnErr.Error())
			return true
		}
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+name)
			return true
		}
		var req struct {
			Name            string              `json:"Name"`
			FunctionVersion string              `json:"FunctionVersion"`
			Description     string              `json:"Description"`
			RoutingConfig   *AliasRoutingConfig `json:"RoutingConfig"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || req.Name == "" || req.FunctionVersion == "" {
			writeErr(http.StatusBadRequest, "InvalidParameterValueException", "Name and FunctionVersion are required")
			return true
		}
		if req.FunctionVersion != "$LATEST" {
			ver, err := strconv.Atoi(req.FunctionVersion)
			if err != nil || ver <= 0 {
				writeErr(http.StatusBadRequest, "InvalidParameterValueException", "FunctionVersion must be $LATEST or a numeric version (aliases cannot point to other aliases)")
				return true
			}
			target, _, tErr := s.store.GetVersion(ctx, sid, acct, reg, name, ver)
			if tErr != nil {
				writeErr(http.StatusInternalServerError, "ServiceException", tErr.Error())
				return true
			}
			if target == nil {
				writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function version not found: "+req.FunctionVersion)
				return true
			}
		}
		existing, exErr := s.store.GetAlias(ctx, sid, acct, reg, name, req.Name)
		if exErr != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", exErr.Error())
			return true
		}
		if existing != nil {
			writeErr(http.StatusConflict, "ResourceConflictException", "Alias already exists: "+req.Name)
			return true
		}
		alias := AliasConfig{
			AliasArn:        fmt.Sprintf("arn:aws:lambda:%s:%s:function:%s:%s", reg, acct, name, req.Name),
			Name:            req.Name,
			FunctionVersion: req.FunctionVersion,
			Description:     req.Description,
			RevisionId:      "rev-" + shortRand(4),
			RoutingConfig:   req.RoutingConfig,
		}
		if err := s.store.PutAlias(ctx, sid, acct, reg, name, alias); err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		writeJSON(http.StatusCreated, alias)
		return true

	case "GetAlias":
		name := fnNameFromPrefix("/2015-03-31/functions/")
		aName := aliasNameFromPath(name)
		a, _ := s.store.GetAlias(ctx, sid, acct, reg, name, aName)
		if a == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Alias not found: "+aName)
			return true
		}
		writeJSON(http.StatusOK, a)
		return true

	case "ListAliases":
		name := fnNameFromPrefix("/2015-03-31/functions/")
		fn, _, _ := s.store.GetFunction(ctx, sid, acct, reg, name)
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+name)
			return true
		}
		list, err := s.store.ListAliases(ctx, sid, acct, reg, name)
		if err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		writeJSON(http.StatusOK, map[string]any{"Aliases": list})
		return true

	case "UpdateAlias":
		name := fnNameFromPrefix("/2015-03-31/functions/")
		aName := aliasNameFromPath(name)
		a, aErr := s.store.GetAlias(ctx, sid, acct, reg, name, aName)
		if aErr != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", aErr.Error())
			return true
		}
		if a == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Alias not found: "+aName)
			return true
		}
		var req struct {
			FunctionVersion string              `json:"FunctionVersion"`
			Description     *string             `json:"Description"`
			RoutingConfig   *AliasRoutingConfig `json:"RoutingConfig"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeErr(http.StatusBadRequest, "InvalidParameterValueException", err.Error())
			return true
		}
		if req.FunctionVersion != "" {
			if req.FunctionVersion != "$LATEST" {
				ver, err := strconv.Atoi(req.FunctionVersion)
				if err != nil || ver <= 0 {
					writeErr(http.StatusBadRequest, "InvalidParameterValueException", "FunctionVersion must be $LATEST or a numeric version (aliases cannot point to other aliases)")
					return true
				}
				target, _, tErr := s.store.GetVersion(ctx, sid, acct, reg, name, ver)
				if tErr != nil {
					writeErr(http.StatusInternalServerError, "ServiceException", tErr.Error())
					return true
				}
				if target == nil {
					writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function version not found: "+req.FunctionVersion)
					return true
				}
			}
			a.FunctionVersion = req.FunctionVersion
		}
		if req.Description != nil {
			a.Description = *req.Description
		}
		if req.RoutingConfig != nil {
			a.RoutingConfig = req.RoutingConfig
		}
		a.RevisionId = "rev-" + shortRand(4)
		if err := s.store.PutAlias(ctx, sid, acct, reg, name, *a); err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		writeJSON(http.StatusOK, a)
		return true

	case "DeleteAlias":
		name := fnNameFromPrefix("/2015-03-31/functions/")
		aName := aliasNameFromPath(name)
		if err := s.store.DeleteAlias(ctx, sid, acct, reg, name, aName); err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		w.WriteHeader(http.StatusNoContent)
		return true

	case "CreateFunctionUrlConfig":
		name := fnNameFromPrefix("/2021-10-31/functions/")
		fn, _, _ := s.store.GetFunction(ctx, sid, acct, reg, name)
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+name)
			return true
		}
		if existing, _ := s.store.GetFunctionUrl(ctx, sid, acct, reg, name); existing != nil {
			writeErr(http.StatusConflict, "ResourceConflictException", "FunctionUrlConfig already exists for "+name)
			return true
		}
		var req struct {
			AuthType string           `json:"AuthType"`
			Cors     *FunctionUrlCors `json:"Cors"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeErr(http.StatusBadRequest, "InvalidParameterValueException", err.Error())
			return true
		}
		auth := strings.ToUpper(strings.TrimSpace(req.AuthType))
		if auth == "" {
			auth = "NONE"
		}
		if auth != "NONE" && auth != "AWS_IAM" {
			writeErr(http.StatusBadRequest, "InvalidParameterValueException", "AuthType must be NONE or AWS_IAM")
			return true
		}
		urlID := "fn" + strings.ToLower(shortRand(6))
		now := time.Now().UTC().Format(time.RFC3339)
		cfg := FunctionUrlConfig{
			FunctionUrl:      fmt.Sprintf("http://%s.lambda-url.ingress.localhost:8080/", urlID),
			FunctionArn:      fn.FunctionArn,
			FunctionName:     name,
			AccountID:        acct,
			Region:           reg,
			URLID:            urlID,
			AuthType:         auth,
			Cors:             req.Cors,
			CreationTime:     now,
			LastModifiedTime: now,
		}
		if err := s.store.PutFunctionUrl(ctx, sid, acct, reg, name, cfg); err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		writeJSON(http.StatusCreated, cfg)
		return true

	case "GetFunctionUrlConfig":
		name := fnNameFromPrefix("/2021-10-31/functions/")
		cfg, _ := s.store.GetFunctionUrl(ctx, sid, acct, reg, name)
		if cfg == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function URL config not found for "+name)
			return true
		}
		writeJSON(http.StatusOK, cfg)
		return true

	case "UpdateFunctionUrlConfig":
		name := fnNameFromPrefix("/2021-10-31/functions/")
		cfg, _ := s.store.GetFunctionUrl(ctx, sid, acct, reg, name)
		if cfg == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function URL config not found for "+name)
			return true
		}
		var req struct {
			AuthType string           `json:"AuthType"`
			Cors     *FunctionUrlCors `json:"Cors"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeErr(http.StatusBadRequest, "InvalidParameterValueException", err.Error())
			return true
		}
		if req.AuthType != "" {
			auth := strings.ToUpper(strings.TrimSpace(req.AuthType))
			if auth != "NONE" && auth != "AWS_IAM" {
				writeErr(http.StatusBadRequest, "InvalidParameterValueException", "AuthType must be NONE or AWS_IAM")
				return true
			}
			cfg.AuthType = auth
		}
		if req.Cors != nil {
			cfg.Cors = req.Cors
		}
		cfg.LastModifiedTime = time.Now().UTC().Format(time.RFC3339)
		if err := s.store.PutFunctionUrl(ctx, sid, acct, reg, name, *cfg); err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		writeJSON(http.StatusOK, cfg)
		return true

	case "DeleteFunctionUrlConfig":
		name := fnNameFromPrefix("/2021-10-31/functions/")
		if err := s.store.DeleteFunctionUrl(ctx, sid, acct, reg, name); err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		w.WriteHeader(http.StatusNoContent)
		return true

	case "ListFunctionUrlConfigs":
		name := fnNameFromPrefix("/2021-10-31/functions/")
		list := []FunctionUrlConfig{}
		if cfg, _ := s.store.GetFunctionUrl(ctx, sid, acct, reg, name); cfg != nil {
			list = append(list, *cfg)
		}
		writeJSON(http.StatusOK, map[string]any{"FunctionUrlConfigs": list})
		return true

	case "PutFunctionConcurrency":
		name := fnNameFromPrefix("/2017-10-31/functions/")
		fn, zipBytes, _ := s.store.GetFunction(ctx, sid, acct, reg, name)
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+name)
			return true
		}
		var req struct {
			ReservedConcurrentExecutions *int `json:"ReservedConcurrentExecutions"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || req.ReservedConcurrentExecutions == nil || *req.ReservedConcurrentExecutions < 0 {
			writeErr(http.StatusBadRequest, "InvalidParameterValueException", "ReservedConcurrentExecutions must be >= 0")
			return true
		}
		val := *req.ReservedConcurrentExecutions
		fn.ReservedConcurrentExecutions = &val
		if err := s.store.PutFunction(ctx, sid, acct, reg, *fn, zipBytes); err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		writeJSON(http.StatusOK, map[string]any{"ReservedConcurrentExecutions": val})
		return true

	case "GetFunctionConcurrency":
		name := fnNameFromPrefix("/2017-10-31/functions/")
		fn, _, _ := s.store.GetFunction(ctx, sid, acct, reg, name)
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+name)
			return true
		}
		out := map[string]any{}
		if fn.ReservedConcurrentExecutions != nil {
			out["ReservedConcurrentExecutions"] = *fn.ReservedConcurrentExecutions
		}
		writeJSON(http.StatusOK, out)
		return true

	case "DeleteFunctionConcurrency":
		name := fnNameFromPrefix("/2017-10-31/functions/")
		fn, zipBytes, _ := s.store.GetFunction(ctx, sid, acct, reg, name)
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+name)
			return true
		}
		fn.ReservedConcurrentExecutions = nil
		if err := s.store.PutFunction(ctx, sid, acct, reg, *fn, zipBytes); err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		w.WriteHeader(http.StatusNoContent)
		return true

	case "PublishLayerVersion":
		lName, _ := layerNameAndVer()
		var req struct {
			Description        string   `json:"Description"`
			CompatibleRuntimes []string `json:"CompatibleRuntimes"`
			Content            struct {
				ZipFile         string `json:"ZipFile"`
				S3Bucket        string `json:"S3Bucket"`
				S3Key           string `json:"S3Key"`
				S3ObjectVersion string `json:"S3ObjectVersion"`
			} `json:"Content"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeErr(http.StatusBadRequest, "InvalidParameterValueException", err.Error())
			return true
		}
		var zipBytes []byte
		if req.Content.ZipFile != "" {
			var err error
			zipBytes, err = base64.StdEncoding.DecodeString(req.Content.ZipFile)
			if err != nil {
				writeErr(http.StatusBadRequest, "InvalidParameterValueException", "invalid base64 ZipFile")
				return true
			}
			if _, err := zipToTar(zipBytes); err != nil {
				writeErr(http.StatusBadRequest, "InvalidParameterValueException", err.Error())
				return true
			}
		} else if req.Content.S3Bucket != "" {
			fetched, err := s.fetchS3Zip(ctx, caller, reg, req.Content.S3Bucket, req.Content.S3Key, req.Content.S3ObjectVersion)
			if err != nil {
				writeErr(http.StatusBadRequest, "InvalidParameterValueException", err.Error())
				return true
			}
			zipBytes = fetched
		}
		sum := sha256.Sum256(zipBytes)
		lv, err := s.store.PublishLayerVersion(ctx, sid, acct, reg, lName, LayerVersion{
			Description:        req.Description,
			CompatibleRuntimes: req.CompatibleRuntimes,
			CodeSize:           int64(len(zipBytes)),
			CodeSha256:         base64.StdEncoding.EncodeToString(sum[:]),
		}, zipBytes)
		if err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		writeJSON(http.StatusCreated, map[string]any{
			"LayerArn":           lv.LayerArn,
			"LayerVersionArn":    lv.LayerVersionArn,
			"Description":        lv.Description,
			"CreatedDate":        lv.CreatedDate,
			"Version":            lv.Version,
			"CompatibleRuntimes": lv.CompatibleRuntimes,
			"Content": map[string]any{
				"CodeSize":   lv.CodeSize,
				"CodeSha256": lv.CodeSha256,
			},
		})
		return true

	case "ListLayers":
		list, err := s.store.ListLayers(ctx, sid, acct, reg)
		if err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		layers := make([]map[string]any, 0, len(list))
		for _, lv := range list {
			layers = append(layers, map[string]any{
				"LayerName":              lv.LayerName,
				"LayerArn":               lv.LayerArn,
				"LatestMatchingVersion": map[string]any{
					"LayerVersionArn":    lv.LayerVersionArn,
					"Version":            lv.Version,
					"Description":        lv.Description,
					"CreatedDate":        lv.CreatedDate,
					"CompatibleRuntimes": lv.CompatibleRuntimes,
				},
			})
		}
		writeJSON(http.StatusOK, map[string]any{"Layers": layers})
		return true

	case "ListLayerVersions":
		lName, _ := layerNameAndVer()
		list, err := s.store.ListLayerVersions(ctx, sid, acct, reg, lName)
		if err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		writeJSON(http.StatusOK, map[string]any{"LayerVersions": list})
		return true

	case "GetLayerVersion":
		lName, ver := layerNameAndVer()
		lv, _ := s.store.GetLayerVersion(ctx, sid, acct, reg, lName, ver)
		if lv == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", fmt.Sprintf("Layer %s:%d not found", lName, ver))
			return true
		}
		writeJSON(http.StatusOK, map[string]any{
			"LayerArn":           lv.LayerArn,
			"LayerVersionArn":    lv.LayerVersionArn,
			"Description":        lv.Description,
			"CreatedDate":        lv.CreatedDate,
			"Version":            lv.Version,
			"CompatibleRuntimes": lv.CompatibleRuntimes,
			"Content": map[string]any{
				"CodeSize":   lv.CodeSize,
				"CodeSha256": lv.CodeSha256,
			},
		})
		return true

	case "DeleteLayerVersion":
		lName, ver := layerNameAndVer()
		if err := s.store.DeleteLayerVersion(ctx, sid, acct, reg, lName, ver); err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		w.WriteHeader(http.StatusNoContent)
		return true

	case "PutFunctionEventInvokeConfig", "UpdateFunctionEventInvokeConfig":
		name := fnNameFromPrefix("/2019-09-25/functions/")
		qualifier := strings.TrimSpace(r.URL.Query().Get("Qualifier"))
		if qualifier == "" {
			qualifier = "$LATEST"
		}
		fn, _, _ := s.resolveQualifiedFunction(ctx, sid, acct, reg, name, qualifier)
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+name)
			return true
		}
		var req EventInvokeConfig
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeErr(http.StatusBadRequest, "InvalidParameterValueException", err.Error())
			return true
		}
		if p.Operation == "UpdateFunctionEventInvokeConfig" {
			if existing, _ := s.store.GetEventInvokeConfig(ctx, sid, acct, reg, name, qualifier); existing != nil {
				if req.MaximumRetryAttempts == nil {
					req.MaximumRetryAttempts = existing.MaximumRetryAttempts
				}
				if req.MaximumEventAgeInSeconds == nil {
					req.MaximumEventAgeInSeconds = existing.MaximumEventAgeInSeconds
				}
				if req.DestinationConfig == nil {
					req.DestinationConfig = existing.DestinationConfig
				}
			}
		}
		if req.MaximumRetryAttempts != nil && (*req.MaximumRetryAttempts < 0 || *req.MaximumRetryAttempts > 2) {
			writeErr(http.StatusBadRequest, "InvalidParameterValueException", "MaximumRetryAttempts must be between 0 and 2")
			return true
		}
		if req.MaximumEventAgeInSeconds != nil && (*req.MaximumEventAgeInSeconds < 60 || *req.MaximumEventAgeInSeconds > 21600) {
			writeErr(http.StatusBadRequest, "InvalidParameterValueException", "MaximumEventAgeInSeconds must be between 60 and 21600")
			return true
		}
		if req.DestinationConfig != nil {
			if req.DestinationConfig.OnSuccess != nil && req.DestinationConfig.OnSuccess.Destination != "" {
				if !validateDestinationARN(req.DestinationConfig.OnSuccess.Destination, acct, reg) {
					writeErr(http.StatusBadRequest, "InvalidParameterValueException", "OnSuccess Destination must be a same-account/region SQS, SNS, Lambda, or EventBridge ARN")
					return true
				}
			}
			if req.DestinationConfig.OnFailure != nil && req.DestinationConfig.OnFailure.Destination != "" {
				if !validateDestinationARN(req.DestinationConfig.OnFailure.Destination, acct, reg) {
					writeErr(http.StatusBadRequest, "InvalidParameterValueException", "OnFailure Destination must be a same-account/region SQS, SNS, Lambda, or EventBridge ARN")
					return true
				}
			}
		}
		req.FunctionArn = fn.FunctionArn
		req.LastModified = time.Now().UTC().Format(time.RFC3339)
		if err := s.store.PutEventInvokeConfig(ctx, sid, acct, reg, name, qualifier, req); err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		writeJSON(http.StatusOK, req)
		return true

	case "GetFunctionEventInvokeConfig":
		name := fnNameFromPrefix("/2019-09-25/functions/")
		qualifier := strings.TrimSpace(r.URL.Query().Get("Qualifier"))
		if qualifier == "" {
			qualifier = "$LATEST"
		}
		cfg, _ := s.store.GetEventInvokeConfig(ctx, sid, acct, reg, name, qualifier)
		if cfg == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "The function "+name+" doesn't have an EventInvokeConfig")
			return true
		}
		writeJSON(http.StatusOK, cfg)
		return true

	case "DeleteFunctionEventInvokeConfig":
		name := fnNameFromPrefix("/2019-09-25/functions/")
		qualifier := strings.TrimSpace(r.URL.Query().Get("Qualifier"))
		if qualifier == "" {
			qualifier = "$LATEST"
		}
		if err := s.store.DeleteEventInvokeConfig(ctx, sid, acct, reg, name, qualifier); err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		w.WriteHeader(http.StatusNoContent)
		return true

	case "ListFunctionEventInvokeConfigs":
		name := fnNameFromPrefix("/2019-09-25/functions/")
		list, err := s.store.ListEventInvokeConfigs(ctx, sid, acct, reg, name)
		if err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		writeJSON(http.StatusOK, map[string]any{"FunctionEventInvokeConfigs": list})
		return true

	case "TagResource":
		resARN := tagARNFromPath()
		a, rgn, ok := extractLambdaARNAccountRegion(resARN)
		if !ok || a != acct || (reg != "" && rgn != reg) {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Resource not found: "+resARN)
			return true
		}
		if strings.Contains(resARN, ":function:") {
			fnName := strings.Split(strings.SplitN(resARN, ":function:", 2)[1], ":")[0]
			fn, _, fnErr := s.store.GetFunction(ctx, sid, acct, rgn, fnName)
			if fnErr != nil {
				writeErr(http.StatusInternalServerError, "ServiceException", fnErr.Error())
				return true
			}
			if fn == nil {
				writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+fnName)
				return true
			}
		}
		var req struct {
			Tags map[string]string `json:"Tags"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeErr(http.StatusBadRequest, "InvalidParameterValueException", err.Error())
			return true
		}
		if err := s.store.PutTags(ctx, sid, resARN, req.Tags); err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		w.WriteHeader(http.StatusNoContent)
		return true

	case "UntagResource":
		resARN := tagARNFromPath()
		a, rgn, ok := extractLambdaARNAccountRegion(resARN)
		if !ok || a != acct || (reg != "" && rgn != reg) {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Resource not found: "+resARN)
			return true
		}
		if strings.Contains(resARN, ":function:") {
			fnName := strings.Split(strings.SplitN(resARN, ":function:", 2)[1], ":")[0]
			fn, _, fnErr := s.store.GetFunction(ctx, sid, acct, rgn, fnName)
			if fnErr != nil {
				writeErr(http.StatusInternalServerError, "ServiceException", fnErr.Error())
				return true
			}
			if fn == nil {
				writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+fnName)
				return true
			}
		}
		keys := r.URL.Query()["tagKeys"]
		if err := s.store.DeleteTags(ctx, sid, resARN, keys); err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		w.WriteHeader(http.StatusNoContent)
		return true

	case "ListTags":
		resARN := tagARNFromPath()
		a, rgn, ok := extractLambdaARNAccountRegion(resARN)
		if !ok || a != acct || (reg != "" && rgn != reg) {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Resource not found: "+resARN)
			return true
		}
		if strings.Contains(resARN, ":function:") {
			fnName := strings.Split(strings.SplitN(resARN, ":function:", 2)[1], ":")[0]
			fn, _, fnErr := s.store.GetFunction(ctx, sid, acct, rgn, fnName)
			if fnErr != nil {
				writeErr(http.StatusInternalServerError, "ServiceException", fnErr.Error())
				return true
			}
			if fn == nil {
				writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+fnName)
				return true
			}
		}
		tags, err := s.store.ListTags(ctx, sid, resARN)
		if err != nil {
			writeErr(http.StatusInternalServerError, "ServiceException", err.Error())
			return true
		}
		writeJSON(http.StatusOK, map[string]any{"Tags": tags})
		return true
	}
	return false
}
