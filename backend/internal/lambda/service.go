package lambda

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type LogSink func(ctx context.Context, sessionID, accountID, region, logGroup, message string)
type TraceSink func(ctx context.Context, sessionID, accountID, region, segmentJSON string)

type Service struct {
	store           *Store
	pool            *Pool
	iamStore        *iam.Store
	eval            *iam.Evaluator
	ec2Store        *ec2cp.Store
	gw              *gateway.Gateway
	stsSvc          *sts.Service
	poller          *Poller
	logSink         LogSink
	traceSink       TraceSink
	concMu          sync.Mutex
	inFlight        map[string]int
	asyncMu         sync.Mutex
	sessionCtxs     map[string]context.Context
	sessionKills    map[string]context.CancelFunc
	sessionWGs      map[string]*sync.WaitGroup
	stoppedSessions map[string]bool
	asyncRetryDelay time.Duration
}

func NewService(store *Store, pool *Pool, iamStore *iam.Store, eval *iam.Evaluator, ec2Store *ec2cp.Store) *Service {
	svc := &Service{
		store:    store,
		pool:     pool,
		iamStore: iamStore,
		eval:     eval,
		ec2Store: ec2Store,
		inFlight: make(map[string]int),
	}
	if pool != nil {
		pool.SetLayerLoader(svc.loadFunctionLayers)
	}
	return svc
}

func roleBelongsToAccount(roleARN, acct string) bool {
	parts := strings.Split(roleARN, ":")
	return len(parts) >= 6 && parts[0] == "arn" && parts[2] == "iam" && parts[4] == acct && strings.HasPrefix(parts[5], "role/")
}

func eventSourceBelongsToAccount(arn, acct string) bool {
	parts := strings.Split(arn, ":")
	if len(parts) < 6 || parts[0] != "arn" || parts[4] != acct {
		return false
	}
	return parts[2] == "sqs" || parts[2] == "kinesis" || parts[2] == "dynamodb"
}

func (s *Service) Store() *Store             { return s.store }
func (s *Service) Pool() *Pool               { return s.pool }
func (s *Service) SetLogSink(fn LogSink)     { s.logSink = fn }
func (s *Service) SetTraceSink(fn TraceSink) { s.traceSink = fn }
func (s *Service) SetPoller(p *Poller)       { s.poller = p }

func parseEFSFileSystemARN(rawARN, acct, reg string) (string, error) {
	parts := strings.Split(strings.TrimSpace(rawARN), ":")
	if len(parts) != 6 || parts[0] != "arn" || (parts[1] != "aws" && parts[1] != "aws-cn" && parts[1] != "aws-us-gov") || parts[2] != "elasticfilesystem" {
		return "", fmt.Errorf("InvalidParameterValueException: invalid EFS ARN: %s", rawARN)
	}
	if parts[4] != acct || parts[3] != reg {
		return "", fmt.Errorf("InvalidParameterValueException: EFS ARN must belong to account %s and region %s", acct, reg)
	}
	if !strings.HasPrefix(parts[5], "file-system/") {
		return "", fmt.Errorf("InvalidParameterValueException: EFS ARN must reference a file-system resource: %s", rawARN)
	}
	fsID := strings.TrimPrefix(parts[5], "file-system/")
	if !strings.HasPrefix(fsID, "fs-") || ec2cp.ValidateSafeID(fsID) != nil {
		return "", fmt.Errorf("InvalidParameterValueException: invalid EFS file system ID: %s", fsID)
	}
	return fsID, nil
}

func validateLocalMountPath(raw string) (string, error) {
	if raw == "" || !strings.HasPrefix(raw, "/mnt/") {
		return "", fmt.Errorf("InvalidParameterValueException: LocalMountPath must start with /mnt/")
	}
	if strings.ContainsAny(raw, "\\:\x00") {
		return "", fmt.Errorf("InvalidParameterValueException: LocalMountPath contains invalid characters")
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return "", fmt.Errorf("InvalidParameterValueException: LocalMountPath must not contain '..'")
		}
	}
	cleaned := path.Clean(raw)
	if !strings.HasPrefix(cleaned, "/mnt/") || len(cleaned) <= len("/mnt/") {
		return "", fmt.Errorf("InvalidParameterValueException: LocalMountPath must be a subdirectory under /mnt/")
	}
	return cleaned, nil
}

func efsMountTargetExists(ctx context.Context, ec2Store *ec2cp.Store, sid, acct, reg, fsID string) bool {
	if ec2Store == nil || !strings.HasPrefix(fsID, "fs-") || ec2cp.ValidateSafeID(fsID) != nil {
		return false
	}
	type efsMT struct {
		FileSystemId string `json:"FileSystemId"`
		OwnerId      string `json:"OwnerId"`
		Region       string `json:"_region"`
	}
	mts, err := ec2cp.ListTypedByAccount[efsMT](ctx, ec2Store, sid, acct, "efs_mount_target")
	if err != nil {
		return false
	}
	for _, mt := range mts {
		if mt.FileSystemId == fsID && mt.OwnerId == acct && mt.Region == reg {
			return true
		}
	}
	return false
}

func (s *Service) parseAndValidateFileSystemConfigs(ctx context.Context, sid, acct, reg string, raw any) ([]FileSystemConfig, error) {
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("InvalidParameterValueException: FileSystemConfigs must be a list")
	}
	out := make([]FileSystemConfig, 0, len(list))
	seenPaths := make(map[string]bool, len(list))
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("InvalidParameterValueException: invalid FileSystemConfigs entry")
		}
		arn, _ := m["Arn"].(string)
		mountRaw, _ := m["LocalMountPath"].(string)
		fsID, err := parseEFSFileSystemARN(arn, acct, reg)
		if err != nil {
			return nil, err
		}
		mountPath, err := validateLocalMountPath(mountRaw)
		if err != nil {
			return nil, err
		}
		if seenPaths[mountPath] {
			return nil, fmt.Errorf("InvalidParameterValueException: duplicate LocalMountPath: %s", mountPath)
		}
		seenPaths[mountPath] = true
		if s.ec2Store != nil && !efsMountTargetExists(ctx, s.ec2Store, sid, acct, reg, fsID) {
			return nil, fmt.Errorf("InvalidParameterValueException: EFS file system %s has no mount target in account %s region %s", fsID, acct, reg)
		}
		out = append(out, FileSystemConfig{
			Arn:            strings.TrimSpace(arn),
			LocalMountPath: mountPath,
		})
	}
	return out, nil
}

func (s *Service) CreateFunction(ctx context.Context, sid, acct, reg string, req map[string]any) (*FunctionConfig, error) {
	return s.CreateFunctionWithCaller(ctx, sid, acct, reg, req, nil)
}

func (s *Service) CreateFunctionWithCaller(ctx context.Context, sid, acct, reg string, req map[string]any, caller *sts.CallerIdentity) (*FunctionConfig, error) {
	str := func(k string) string {
		if v, ok := req[k].(string); ok {
			return v
		}
		return ""
	}
	name := str("FunctionName")
	role := str("Role")
	if name == "" || role == "" {
		return nil, fmt.Errorf("FunctionName and Role are required")
	}
	if !roleBelongsToAccount(role, acct) {
		return nil, fmt.Errorf("InvalidParameterValueException: execution role must belong to account %s", acct)
	}
	if existing, _, _ := s.store.GetFunction(ctx, sid, acct, reg, name); existing != nil {
		return nil, fmt.Errorf("ResourceConflictException: function %s already exists", name)
	}

	pkgType := str("PackageType")
	if pkgType == "" {
		pkgType = "Zip"
	}
	var zipBytes []byte
	var imgURI string
	if code, ok := req["Code"].(map[string]any); ok {
		if z, ok := code["ZipFile"].(string); ok && z != "" {
			var err error
			zipBytes, err = base64.StdEncoding.DecodeString(z)
			if err != nil {
				return nil, fmt.Errorf("invalid base64 ZipFile: %w", err)
			}
			// Validate zip immediately so zip-slip/zip-bomb fails at create time.
			if _, err := zipToTar(zipBytes); err != nil {
				return nil, fmt.Errorf("InvalidParameterValueException: %w", err)
			}
		} else if bucket, ok := code["S3Bucket"].(string); ok && bucket != "" {
			key, _ := code["S3Key"].(string)
			ver, _ := code["S3ObjectVersion"].(string)
			var err error
			zipBytes, err = s.fetchS3Zip(ctx, caller, reg, bucket, key, ver)
			if err != nil {
				return nil, err
			}
		}
		if uri, ok := code["ImageUri"].(string); ok {
			imgURI = uri
		}
	}

	var vpcCfg VpcConfig
	if rawVPC, ok := req["VpcConfig"].(map[string]any); ok {
		if sids, ok := rawVPC["SubnetIds"].([]any); ok {
			for _, x := range sids {
				subID := fmt.Sprint(x)
				if s.ec2Store != nil {
					var sub ec2cp.Subnet
					found, _ := s.ec2Store.Get(ctx, sid, "subnet", subID, &sub)
					if !found || (sub.AccountID != "" && sub.AccountID != acct) {
						return nil, fmt.Errorf("InvalidSubnetIDException: subnet not found: %s", subID)
					}
					vpcCfg.VpcId = sub.VpcID
				}
				vpcCfg.SubnetIds = append(vpcCfg.SubnetIds, subID)
			}
		}
		if gs, ok := rawVPC["SecurityGroupIds"].([]any); ok {
			for _, x := range gs {
				sgID := fmt.Sprint(x)
				if s.ec2Store != nil {
					var sg ec2cp.SecurityGroup
					found, _ := s.ec2Store.Get(ctx, sid, "sg", sgID, &sg)
					if !found || (sg.AccountID != "" && sg.AccountID != acct) {
						return nil, fmt.Errorf("InvalidSecurityGroupIDException: security group not found: %s", sgID)
					}
				}
				vpcCfg.SecurityGroupIds = append(vpcCfg.SecurityGroupIds, sgID)
			}
		}
	}

	var envCfg Environment
	if rawEnv, ok := req["Environment"].(map[string]any); ok {
		if vars, ok := rawEnv["Variables"].(map[string]any); ok {
			envCfg.Variables = make(map[string]string, len(vars))
			for k, v := range vars {
				envCfg.Variables[k] = fmt.Sprint(v)
			}
		}
	}

	var dlqCfg *DeadLetterConfig
	if rawDLQ, ok := req["DeadLetterConfig"].(map[string]any); ok {
		if target, ok := rawDLQ["TargetArn"].(string); ok && strings.TrimSpace(target) != "" {
			target = strings.TrimSpace(target)
			if !validateDLQARN(target, acct, reg) {
				return nil, fmt.Errorf("InvalidParameterValueException: DeadLetterConfig TargetArn must be a same-account/region SQS or SNS ARN")
			}
			dlqCfg = &DeadLetterConfig{TargetArn: target}
		}
	}

	var fsConfigs []FileSystemConfig
	if rawFS, exists := req["FileSystemConfigs"]; exists && rawFS != nil {
		var err error
		fsConfigs, err = s.parseAndValidateFileSystemConfigs(ctx, sid, acct, reg, rawFS)
		if err != nil {
			return nil, err
		}
	}

	var layerRefs []LayerRef
	if rawLayers, ok := req["Layers"].([]any); ok {
		for _, x := range rawLayers {
			if arn := strings.TrimSpace(fmt.Sprint(x)); arn != "" {
				lr := LayerRef{Arn: arn}
				if lv, _, err := s.store.GetLayerVersionByARN(ctx, sid, acct, reg, arn); err == nil && lv != nil {
					lr.CodeSize = lv.CodeSize
				}
				layerRefs = append(layerRefs, lr)
			}
		}
	}

	timeout := 30
	if t, ok := req["Timeout"].(float64); ok && t > 0 {
		timeout = min(int(t), 900)
	}
	mem := 128
	if m, ok := req["MemorySize"].(float64); ok && m >= 128 {
		mem = min(int(m), 10240)
	}
	var tracingCfg *TracingConfig
	if tc, ok := req["TracingConfig"].(map[string]any); ok {
		if mode, ok := tc["Mode"].(string); ok && mode != "" {
			tracingCfg = &TracingConfig{Mode: mode}
		}
	}
	sum := sha256.Sum256(append(zipBytes, []byte(imgURI)...))
	sha := base64.StdEncoding.EncodeToString(sum[:])

	fn := FunctionConfig{
		FunctionName:      name,
		FunctionArn:       fmt.Sprintf("arn:aws:lambda:%s:%s:function:%s", reg, acct, name),
		AccountID:         acct,
		Region:            reg,
		Runtime:           str("Runtime"),
		Role:              role,
		Handler:           str("Handler"),
		Description:       str("Description"),
		PackageType:       pkgType,
		ImageUri:          imgURI,
		Timeout:           timeout,
		MemorySize:        mem,
		CodeSize:          int64(len(zipBytes)),
		CodeSha256:        sha,
		Version:           "$LATEST",
		State:             "Active",
		LastModified:      time.Now().UTC().Format(time.RFC3339),
		Environment:       envCfg,
		VpcConfig:         vpcCfg,
		FileSystemConfigs: fsConfigs,
		DeadLetterConfig:  dlqCfg,
		TracingConfig:     tracingCfg,
		Layers:            layerRefs,
	}
	if err := s.store.PutFunction(ctx, sid, acct, reg, fn, zipBytes); err != nil {
		return nil, err
	}
	if pub, ok := req["Publish"].(bool); ok && pub {
		if verFn, vErr := s.store.PublishVersion(ctx, sid, acct, reg, name, fn, zipBytes); vErr == nil && verFn != nil {
			fn = *verFn
		}
	}
	return &fn, nil
}

func (s *Service) Invoke(ctx context.Context, sid, acct, reg, name string, payload []byte, invType, logType string) (*InvokeResult, error) {
	return s.InvokeQualified(ctx, sid, acct, reg, name, "", payload, invType, logType)
}

func (s *Service) InvokeQualified(ctx context.Context, sid, acct, reg, name, qualifier string, payload []byte, invType, logType string) (*InvokeResult, error) {
	fn, zipBytes, err := s.resolveQualifiedFunction(ctx, sid, acct, reg, name, qualifier)
	if err != nil {
		return nil, err
	}
	if fn == nil {
		return nil, fmt.Errorf("ResourceNotFoundException: function not found: %s", name)
	}
	// Check live function's reserved concurrency (even when invoking a published version/alias).
	var limit *int
	if liveFn, _, _ := s.store.GetFunction(ctx, sid, acct, reg, name); liveFn != nil && liveFn.ReservedConcurrentExecutions != nil {
		limit = liveFn.ReservedConcurrentExecutions
	}
	if fn.ReservedConcurrentExecutions != nil {
		if limit == nil || *fn.ReservedConcurrentExecutions < *limit {
			limit = fn.ReservedConcurrentExecutions
		}
	}
	if invType == "DryRun" {
		if limit != nil && *limit == 0 {
			return nil, fmt.Errorf("TooManyRequestsException: Rate Exceeded (ReservedConcurrentExecutions=0)")
		}
		return &InvokeResult{StatusCode: http.StatusNoContent}, nil
	}
	release, ok := s.acquireConcurrency(sid, acct, reg, name, limit)
	if !ok {
		return nil, fmt.Errorf("TooManyRequestsException: Rate Exceeded (ReservedConcurrentExecutions=%d)", *limit)
	}
	if invType == "Event" {
		sessCtx, wg, active := s.acquireSessionAsync(sid)
		if !active {
			release()
			return nil, fmt.Errorf("ServiceException: session %s stopped", sid)
		}
		fnCopy := *fn
		zipCopy := append([]byte(nil), zipBytes...)
		payloadCopy := append([]byte(nil), payload...)
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.runAsyncInvokeWithCtx(sessCtx, sid, acct, reg, name, qualifier, fnCopy, zipCopy, payloadCopy, release)
		}()
		return &InvokeResult{StatusCode: http.StatusAccepted}, nil
	}
	defer release()
	invokeStart := time.Now().UTC()
	res, err := s.pool.Invoke(ctx, sid, *fn, zipBytes, payload)
	invokeEnd := time.Now().UTC()
	if s.traceSink != nil {
		traceID, _ := GenerateXRayTraceHeader(invokeStart)
		segJSON := BuildXRaySegmentJSON(name, traceID, invokeStart, invokeEnd, err != nil || (res != nil && res.FunctionError != ""))
		s.traceSink(ctx, sid, acct, reg, segJSON)
	}
	if err != nil {
		return nil, err
	}
	if s.logSink != nil {
		msg := "REPORT RequestId: arena Status: OK"
		if res.LogTail != "" {
			if raw, e := base64.StdEncoding.DecodeString(res.LogTail); e == nil && len(raw) > 0 {
				msg = string(raw)
			}
		}
		if sessCtx, wg, active := s.acquireSessionAsync(sid); active {
			wg.Add(1)
			go func() {
				defer wg.Done()
				logCtx, cancel := context.WithTimeout(sessCtx, asyncSideEffectLimit)
				defer cancel()
				s.logSink(logCtx, sid, acct, reg, "/aws/lambda/"+name, msg)
			}()
		}
	}
	if logType != "Tail" {
		res.LogTail = ""
	}
	return res, nil
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region

	writeJSON := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	writeErr := func(code int, errType, msg string) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-amzn-ErrorType", errType)
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"Message": msg, "Type": errType})
	}

	fnNameFromPath := func() string {
		rest := strings.TrimPrefix(r.URL.Path, "/2015-03-31/functions/")
		name := strings.Split(rest, "/")[0]
		if unesc, err := url.PathUnescape(name); err == nil {
			name = unesc
		}
		return name
	}

	if s.handleM9Op(w, r, p, caller, sid, acct, reg, writeJSON, writeErr) {
		return true
	}

	switch p.Operation {
	case "CreateFunction":
		var req map[string]any
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeErr(http.StatusBadRequest, "InvalidParameterValueException", err.Error())
			return true
		}
		fn, err := s.CreateFunctionWithCaller(ctx, sid, acct, reg, req, caller)
		if err != nil {
			code := http.StatusBadRequest
			errType := "InvalidParameterValueException"
			if strings.Contains(err.Error(), "ResourceConflictException") {
				code = http.StatusConflict
				errType = "ResourceConflictException"
			}
			writeErr(code, errType, err.Error())
			return true
		}
		writeJSON(http.StatusCreated, fn)
		return true

	case "ListFunctions":
		fns, _ := s.store.ListFunctions(ctx, sid, acct, reg)
		if fns == nil {
			fns = []FunctionConfig{}
		}
		writeJSON(http.StatusOK, map[string]any{"Functions": fns})
		return true

	case "GetFunction":
		name := fnNameFromPath()
		fn, _, _ := s.resolveQualifiedFunction(ctx, sid, acct, reg, name, r.URL.Query().Get("Qualifier"))
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+name)
			return true
		}
		writeJSON(http.StatusOK, map[string]any{"Configuration": fn, "Code": map[string]string{"RepositoryType": "S3", "Location": ""}})
		return true

	case "GetFunctionConfiguration":
		name := fnNameFromPath()
		fn, _, _ := s.store.GetFunction(ctx, sid, acct, reg, name)
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+name)
			return true
		}
		writeJSON(http.StatusOK, fn)
		return true

	case "UpdateFunctionCode":
		name := fnNameFromPath()
		fn, _, _ := s.store.GetFunction(ctx, sid, acct, reg, name)
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+name)
			return true
		}
		var req struct {
			ZipFile         string `json:"ZipFile"`
			ImageUri        string `json:"ImageUri"`
			S3Bucket        string `json:"S3Bucket"`
			S3Key           string `json:"S3Key"`
			S3ObjectVersion string `json:"S3ObjectVersion"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		_, existingZip, _ := s.store.GetFunction(ctx, sid, acct, reg, name)
		zipBytes := existingZip
		if req.ZipFile != "" {
			var err error
			zipBytes, err = base64.StdEncoding.DecodeString(req.ZipFile)
			if err != nil {
				writeErr(http.StatusBadRequest, "InvalidParameterValueException", err.Error())
				return true
			}
			if _, err := zipToTar(zipBytes); err != nil {
				writeErr(http.StatusBadRequest, "InvalidParameterValueException", err.Error())
				return true
			}
			fn.CodeSize = int64(len(zipBytes))
		} else if req.S3Bucket != "" {
			fetched, err := s.fetchS3Zip(ctx, caller, reg, req.S3Bucket, req.S3Key, req.S3ObjectVersion)
			if err != nil {
				writeErr(http.StatusBadRequest, "InvalidParameterValueException", err.Error())
				return true
			}
			zipBytes = fetched
			fn.CodeSize = int64(len(zipBytes))
		}
		if req.ImageUri != "" {
			fn.ImageUri = req.ImageUri
		}
		sum := sha256.Sum256(append(zipBytes, []byte(fn.ImageUri)...))
		fn.CodeSha256 = base64.StdEncoding.EncodeToString(sum[:])
		fn.LastModified = time.Now().UTC().Format(time.RFC3339)
		_ = s.store.PutFunction(ctx, sid, acct, reg, *fn, zipBytes)
		if s.pool != nil {
			s.pool.InvalidateFunction(ctx, sid, acct, reg, name)
		}
		writeJSON(http.StatusOK, fn)
		return true

	case "UpdateFunctionConfiguration":
		name := fnNameFromPath()
		fn, zipBytes, _ := s.store.GetFunction(ctx, sid, acct, reg, name)
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+name)
			return true
		}
		var req map[string]any
		_ = json.Unmarshal(p.RawBody, &req)
		if h, ok := req["Handler"].(string); ok && h != "" {
			fn.Handler = h
		}
		if role, ok := req["Role"].(string); ok && role != "" {
			if !roleBelongsToAccount(role, acct) {
				writeErr(http.StatusBadRequest, "InvalidParameterValueException", "execution role must belong to account "+acct)
				return true
			}
			fn.Role = role
		}
		if rt, ok := req["Runtime"].(string); ok && rt != "" {
			fn.Runtime = rt
		}
		if t, ok := req["Timeout"].(float64); ok && t > 0 {
			fn.Timeout = min(int(t), 900)
		}
		if m, ok := req["MemorySize"].(float64); ok && m >= 128 {
			fn.MemorySize = min(int(m), 10240)
		}
		if tc, ok := req["TracingConfig"].(map[string]any); ok {
			if mode, ok := tc["Mode"].(string); ok && mode != "" {
				fn.TracingConfig = &TracingConfig{Mode: mode}
			}
		}
		if rawEnv, ok := req["Environment"].(map[string]any); ok {
			if vars, ok := rawEnv["Variables"].(map[string]any); ok {
				fn.Environment.Variables = map[string]string{}
				for k, v := range vars {
					fn.Environment.Variables[k] = fmt.Sprint(v)
				}
			}
		}
		if rawVPC, ok := req["VpcConfig"].(map[string]any); ok {
			newVPC := VpcConfig{}
			if sids, ok := rawVPC["SubnetIds"].([]any); ok {
				for _, x := range sids {
					subID := fmt.Sprint(x)
					if s.ec2Store != nil {
						var sub ec2cp.Subnet
						found, _ := s.ec2Store.Get(ctx, sid, "subnet", subID, &sub)
						if !found || (sub.AccountID != "" && sub.AccountID != acct) {
							writeErr(http.StatusBadRequest, "InvalidSubnetIDException", "subnet not found: "+subID)
							return true
						}
						newVPC.VpcId = sub.VpcID
					}
					newVPC.SubnetIds = append(newVPC.SubnetIds, subID)
				}
			}
			if gs, ok := rawVPC["SecurityGroupIds"].([]any); ok {
				for _, x := range gs {
					sgID := fmt.Sprint(x)
					if s.ec2Store != nil {
						var sg ec2cp.SecurityGroup
						found, _ := s.ec2Store.Get(ctx, sid, "sg", sgID, &sg)
						if !found || (sg.AccountID != "" && sg.AccountID != acct) {
							writeErr(http.StatusBadRequest, "InvalidSecurityGroupIDException", "security group not found: "+sgID)
							return true
						}
					}
					newVPC.SecurityGroupIds = append(newVPC.SecurityGroupIds, sgID)
				}
			}
			fn.VpcConfig = newVPC
		}
		if rawFS, exists := req["FileSystemConfigs"]; exists && rawFS != nil {
			fsConfigs, err := s.parseAndValidateFileSystemConfigs(ctx, sid, acct, reg, rawFS)
			if err != nil {
				writeErr(http.StatusBadRequest, "InvalidParameterValueException", err.Error())
				return true
			}
			fn.FileSystemConfigs = fsConfigs
		}
		if rawDLQ, ok := req["DeadLetterConfig"].(map[string]any); ok {
			if target, ok := rawDLQ["TargetArn"].(string); ok && strings.TrimSpace(target) != "" {
				target = strings.TrimSpace(target)
				if !validateDLQARN(target, acct, reg) {
					writeErr(http.StatusBadRequest, "InvalidParameterValueException", "DeadLetterConfig TargetArn must be a same-account/region SQS or SNS ARN")
					return true
				}
				fn.DeadLetterConfig = &DeadLetterConfig{TargetArn: target}
			} else {
				fn.DeadLetterConfig = nil
			}
		}
		if rawLayers, ok := req["Layers"].([]any); ok {
			layerRefs := make([]LayerRef, 0, len(rawLayers))
			for _, x := range rawLayers {
				if arn := strings.TrimSpace(fmt.Sprint(x)); arn != "" {
					lr := LayerRef{Arn: arn}
					if lv, _, err := s.store.GetLayerVersionByARN(ctx, sid, acct, reg, arn); err == nil && lv != nil {
						lr.CodeSize = lv.CodeSize
					}
					layerRefs = append(layerRefs, lr)
				}
			}
			fn.Layers = layerRefs
		}
		fn.LastModified = time.Now().UTC().Format(time.RFC3339)
		_ = s.store.PutFunction(ctx, sid, acct, reg, *fn, zipBytes)
		if s.pool != nil {
			s.pool.InvalidateFunction(ctx, sid, acct, reg, name)
		}
		writeJSON(http.StatusOK, fn)
		return true

	case "DeleteFunction":
		name := fnNameFromPath()
		fn, _, _ := s.store.GetFunction(ctx, sid, acct, reg, name)
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+name)
			return true
		}
		s.store.deleteFunctionChildren(ctx, sid, acct, reg, name, fn.FunctionArn)
		_ = s.store.DeleteFunction(ctx, sid, acct, reg, name)
		if s.pool != nil {
			s.pool.InvalidateFunction(ctx, sid, acct, reg, name)
		}
		if s.iamStore != nil {
			_ = s.iamStore.DeleteResourcePolicy(ctx, sid, fn.FunctionArn)
			if s.eval != nil {
				s.eval.Invalidate(sid)
			}
		}
		w.WriteHeader(http.StatusNoContent)
		return true

	case "Invoke":
		name := fnNameFromPath()
		invType := r.Header.Get("X-Amz-Invocation-Type")
		if invType == "" {
			invType = "RequestResponse"
		}
		logType := r.Header.Get("X-Amz-Log-Type")
		res, err := s.InvokeQualified(ctx, sid, acct, reg, name, r.URL.Query().Get("Qualifier"), p.RawBody, invType, logType)
		if err != nil {
			code := http.StatusInternalServerError
			errType := "ServiceException"
			if strings.Contains(err.Error(), "ResourceNotFoundException") {
				code = http.StatusNotFound
				errType = "ResourceNotFoundException"
			} else if strings.Contains(err.Error(), "TooManyRequestsException") {
				code = http.StatusTooManyRequests
				errType = "TooManyRequestsException"
			}
			writeErr(code, errType, err.Error())
			return true
		}
		if res.FunctionError != "" {
			w.Header().Set("X-Amz-Function-Error", res.FunctionError)
		}
		if res.LogTail != "" {
			w.Header().Set("X-Amz-Log-Result", res.LogTail)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(res.Payload)
		return true

	case "AddPermission":
		name := fnNameFromPath()
		fn, _, _ := s.store.GetFunction(ctx, sid, acct, reg, name)
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+name)
			return true
		}
		var req struct {
			StatementId   string `json:"StatementId"`
			Action        string `json:"Action"`
			Principal     string `json:"Principal"`
			SourceArn     string `json:"SourceArn"`
			SourceAccount string `json:"SourceAccount"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeErr(http.StatusBadRequest, "InvalidParameterValueException", err.Error())
			return true
		}
		var doc *iam.PolicyDoc
		if s.iamStore != nil {
			doc, _ = s.iamStore.GetResourcePolicy(ctx, sid, fn.FunctionArn)
		}
		if doc == nil {
			doc = &iam.PolicyDoc{Version: "2012-10-17"}
		}
		st := iam.Statement{
			Sid:       req.StatementId,
			Effect:    "Allow",
			Principal: map[string]any{"Service": req.Principal},
			Action:    iam.StringOrSlice{req.Action},
			Resource:  iam.StringOrSlice{fn.FunctionArn},
		}
		if strings.HasPrefix(req.Principal, "arn:") || len(req.Principal) == 12 {
			st.Principal = map[string]any{"AWS": req.Principal}
		}
		cond := map[string]map[string]any{}
		if req.SourceArn != "" {
			cond["ArnLike"] = map[string]any{"AWS:SourceArn": req.SourceArn}
		}
		if req.SourceAccount != "" {
			cond["StringEquals"] = map[string]any{"AWS:SourceAccount": req.SourceAccount}
		}
		if len(cond) > 0 {
			st.Condition = cond
		}
		doc.Statement = append(doc.Statement, st)
		if s.iamStore != nil {
			_ = s.iamStore.SetResourcePolicy(ctx, sid, fn.FunctionArn, *doc)
			if s.eval != nil {
				s.eval.Invalidate(sid)
			}
		}
		stJSON, _ := json.Marshal(st)
		writeJSON(http.StatusCreated, map[string]string{"Statement": string(stJSON)})
		return true

	case "GetPolicy":
		name := fnNameFromPath()
		fn, _, _ := s.store.GetFunction(ctx, sid, acct, reg, name)
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+name)
			return true
		}
		var doc *iam.PolicyDoc
		if s.iamStore != nil {
			doc, _ = s.iamStore.GetResourcePolicy(ctx, sid, fn.FunctionArn)
		}
		if doc == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "The resource you requested does not exist.")
			return true
		}
		raw, _ := json.Marshal(doc)
		writeJSON(http.StatusOK, map[string]string{"Policy": string(raw)})
		return true

	case "RemovePermission":
		name := fnNameFromPath()
		fn, _, _ := s.store.GetFunction(ctx, sid, acct, reg, name)
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+name)
			return true
		}
		sidToDrop := strings.TrimPrefix(r.URL.Path, "/2015-03-31/functions/"+name+"/policy/")
		if s.iamStore != nil {
			if doc, _ := s.iamStore.GetResourcePolicy(ctx, sid, fn.FunctionArn); doc != nil {
				kept := make([]iam.Statement, 0, len(doc.Statement))
				for _, st := range doc.Statement {
					if st.Sid != sidToDrop {
						kept = append(kept, st)
					}
				}
				doc.Statement = kept
				_ = s.iamStore.SetResourcePolicy(ctx, sid, fn.FunctionArn, *doc)
				if s.eval != nil {
					s.eval.Invalidate(sid)
				}
			}
		}
		w.WriteHeader(http.StatusNoContent)
		return true

	case "CreateEventSourceMapping":
		var req struct {
			EventSourceArn            string          `json:"EventSourceArn"`
			FunctionName              string          `json:"FunctionName"`
			BatchSize                 int             `json:"BatchSize"`
			Enabled                   *bool           `json:"Enabled"`
			StartingPosition          string          `json:"StartingPosition"`
			StartingPositionTimestamp *float64        `json:"StartingPositionTimestamp"`
			FilterCriteria            *FilterCriteria `json:"FilterCriteria"`
			FunctionResponseTypes     []string        `json:"FunctionResponseTypes"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil {
			writeErr(http.StatusBadRequest, "InvalidParameterValueException", err.Error())
			return true
		}
		if !eventSourceBelongsToAccount(req.EventSourceArn, acct) {
			writeErr(http.StatusBadRequest, "InvalidParameterValueException", "invalid or cross-account EventSourceArn")
			return true
		}
		fnName := req.FunctionName
		if idx := strings.LastIndex(fnName, ":function:"); idx >= 0 {
			fnName = fnName[idx+len(":function:"):]
		}
		fn, _, _ := s.store.GetFunction(ctx, sid, acct, reg, fnName)
		if fn == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "Function not found: "+fnName)
			return true
		}
		state := "Enabled"
		if req.Enabled != nil && !*req.Enabled {
			state = "Disabled"
		}
		bs := req.BatchSize
		if bs <= 0 {
			bs = 1
		}
		startPos := strings.ToUpper(strings.TrimSpace(req.StartingPosition))
		if startPos == "" && (strings.Contains(req.EventSourceArn, ":kinesis:") || strings.Contains(req.EventSourceArn, ":dynamodb:")) {
			startPos = "TRIM_HORIZON"
		}
		esm := EventSourceMapping{
			UUID:                      "esm-" + shortRand(6),
			AccountID:                 acct,
			Region:                    reg,
			EventSourceArn:            req.EventSourceArn,
			FunctionArn:               fn.FunctionArn,
			FunctionName:              fn.FunctionName,
			BatchSize:                 bs,
			State:                     state,
			StartingPosition:          startPos,
			StartingPositionTimestamp: req.StartingPositionTimestamp,
			FilterCriteria:            req.FilterCriteria,
			FunctionResponseTypes:     req.FunctionResponseTypes,
			LastModified:              time.Now().UTC().Format(time.RFC3339),
		}
		_ = s.store.PutEventSource(ctx, sid, acct, esm)
		writeJSON(http.StatusAccepted, esm)
		return true

	case "ListEventSourceMappings":
		list, _ := s.store.ListEventSources(ctx, sid, acct, reg)
		if list == nil {
			list = []EventSourceMapping{}
		}
		writeJSON(http.StatusOK, map[string]any{"EventSourceMappings": list})
		return true

	case "GetEventSourceMapping":
		id := strings.TrimPrefix(r.URL.Path, "/2015-03-31/event-source-mappings/")
		esm, _ := s.store.GetEventSource(ctx, sid, acct, reg, id)
		if esm == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "EventSourceMapping not found: "+id)
			return true
		}
		writeJSON(http.StatusOK, esm)
		return true

	case "UpdateEventSourceMapping":
		id := strings.TrimPrefix(r.URL.Path, "/2015-03-31/event-source-mappings/")
		esm, _ := s.store.GetEventSource(ctx, sid, acct, reg, id)
		if esm == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "EventSourceMapping not found: "+id)
			return true
		}
		var req struct {
			Enabled               *bool           `json:"Enabled"`
			BatchSize             int             `json:"BatchSize"`
			FilterCriteria        *FilterCriteria `json:"FilterCriteria"`
			FunctionResponseTypes []string        `json:"FunctionResponseTypes"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.Enabled != nil {
			if *req.Enabled {
				esm.State = "Enabled"
			} else {
				esm.State = "Disabled"
			}
		}
		if req.BatchSize > 0 {
			esm.BatchSize = req.BatchSize
		}
		if req.FilterCriteria != nil {
			esm.FilterCriteria = req.FilterCriteria
		}
		if req.FunctionResponseTypes != nil {
			esm.FunctionResponseTypes = req.FunctionResponseTypes
		}
		esm.LastModified = time.Now().UTC().Format(time.RFC3339)
		_ = s.store.PutEventSource(ctx, sid, acct, *esm)
		writeJSON(http.StatusOK, esm)
		return true

	case "DeleteEventSourceMapping":
		id := strings.TrimPrefix(r.URL.Path, "/2015-03-31/event-source-mappings/")
		esm, _ := s.store.GetEventSource(ctx, sid, acct, reg, id)
		if esm == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "EventSourceMapping not found: "+id)
			return true
		}
		_ = s.store.DeleteEventSource(ctx, sid, acct, reg, id)
		if s.poller != nil {
			s.poller.ForgetEventSource(sid, id)
		}
		writeJSON(http.StatusOK, esm)
		return true
	}
	return false
}
