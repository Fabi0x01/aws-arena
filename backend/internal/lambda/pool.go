package lambda

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	maxUnzipBytes = 50 << 20 // 50 MB zip-bomb cap
	defaultImage  = "aws-arena/lambda-runtime:local"
	defaultIdle   = 5 * time.Minute
)

type warmEntry struct {
	key         string
	sessionID   string
	containerID string
	vpcID       string
	ip          string
	lastUsed    time.Time
}

type Pool struct {
	docker      dockerctl.Client
	ec2Store    *ec2cp.Store
	rec         *reconciler.Reconciler
	stsSvc      *sts.Service
	runtimeImg  string
	mgmtNetwork string
	idleTTL     time.Duration
	httpClient  *http.Client

	mu         sync.RWMutex
	entries    map[string]*warmEntry
	stopped    map[string]bool
	startingMu sync.Mutex
	starting   map[string]*sync.Mutex
}

func NewPool(docker dockerctl.Client, ec2Store *ec2cp.Store, rec *reconciler.Reconciler, stsSvc *sts.Service, runtimeImg string) *Pool {
	if runtimeImg == "" {
		runtimeImg = defaultImage
	}
	return &Pool{
		docker:      docker,
		ec2Store:    ec2Store,
		rec:         rec,
		stsSvc:      stsSvc,
		runtimeImg:  runtimeImg,
		mgmtNetwork: "aws-arena-mgmt",
		idleTTL:     defaultIdle,
		httpClient:  &http.Client{Timeout: 60 * time.Second},
		entries:     make(map[string]*warmEntry),
		stopped:     make(map[string]bool),
		starting:    make(map[string]*sync.Mutex),
	}
}

func (p *Pool) keyLock(k string) *sync.Mutex {
	p.startingMu.Lock()
	defer p.startingMu.Unlock()
	lk, ok := p.starting[k]
	if !ok {
		lk = &sync.Mutex{}
		p.starting[k] = lk
	}
	return lk
}

func (p *Pool) isStopped(sessionID string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.stopped[sessionID]
}

// zipToTar safely converts a Lambda deployment zip into a tar stream for Docker CopyToContainer,
// rejecting zip-slip traversal, absolute paths, symlinks escaping root, and >50MB payloads.
func zipToTar(zipBytes []byte) ([]byte, error) {
	if len(zipBytes) == 0 {
		return nil, errors.New("empty deployment package")
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, fmt.Errorf("invalid zip archive: %w", err)
	}
	var out bytes.Buffer
	tw := tar.NewWriter(&out)
	var total int64

	for _, f := range zr.File {
		name := filepath.ToSlash(filepath.Clean(f.Name))
		if name == "." || name == "" {
			continue
		}
		if strings.HasPrefix(name, "/") || strings.HasPrefix(name, "..") || strings.Contains(name, "/../") {
			return nil, fmt.Errorf("zip-slip path rejected: %q", f.Name)
		}
		if f.Mode()&0o170000 == 0o120000 { // symlink
			return nil, fmt.Errorf("symlink entry rejected in zip: %q", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := tw.WriteHeader(&tar.Header{
				Name:     strings.TrimSuffix(name, "/") + "/",
				Mode:     0o755,
				Typeflag: tar.TypeDir,
			}); err != nil {
				return nil, err
			}
			continue
		}
		if total+int64(f.UncompressedSize64) > maxUnzipBytes {
			return nil, errors.New("deployment package exceeds 50MB uncompressed limit")
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		limited := io.LimitReader(rc, maxUnzipBytes-total+1)
		data, err := io.ReadAll(limited)
		_ = rc.Close()
		if err != nil {
			return nil, err
		}
		total += int64(len(data))
		if total > maxUnzipBytes {
			return nil, errors.New("deployment package exceeds 50MB uncompressed limit")
		}
		mode := int64(f.Mode().Perm())
		if mode == 0 {
			mode = 0o644
		}
		if name == "bootstrap" {
			mode = 0o755
		}
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     mode,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func singleFileTar(name string, content []byte) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{
		Name:     name,
		Mode:     0o600,
		Size:     int64(len(content)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		return nil, err
	}
	if _, err := tw.Write(content); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func poolKey(sid, acct, reg, name, sha string) string {
	return sid + "|" + acct + "|" + reg + "|" + name + "|" + sha
}

func shortRand(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (p *Pool) imageFor(fn FunctionConfig) string {
	if fn.PackageType == "Image" && fn.ImageUri != "" {
		return fn.ImageUri
	}
	rt := strings.ToLower(fn.Runtime)
	if strings.HasPrefix(rt, "java") {
		return "public.ecr.aws/lambda/java:21"
	}
	if strings.HasPrefix(rt, "dotnet") {
		return "public.ecr.aws/lambda/dotnet:8"
	}
	return p.runtimeImg
}

func (p *Pool) ensure(ctx context.Context, sid string, fn FunctionConfig, zipBytes []byte) (*warmEntry, error) {
	if p.isStopped(sid) {
		return nil, fmt.Errorf("session %s stopped", sid)
	}
	key := poolKey(sid, fn.AccountID, fn.Region, fn.FunctionName, fn.CodeSha256)
	p.mu.RLock()
	if e, ok := p.entries[key]; ok {
		e.lastUsed = time.Now().UTC()
		p.mu.RUnlock()
		return e, nil
	}
	p.mu.RUnlock()

	lk := p.keyLock(key)
	lk.Lock()
	defer lk.Unlock()
	if p.isStopped(sid) {
		return nil, fmt.Errorf("session %s stopped", sid)
	}
	p.mu.RLock()
	if e, ok := p.entries[key]; ok {
		e.lastUsed = time.Now().UTC()
		p.mu.RUnlock()
		return e, nil
	}
	p.mu.RUnlock()

	var tarCode []byte
	if fn.PackageType != "Image" {
		var err error
		tarCode, err = zipToTar(zipBytes)
		if err != nil {
			return nil, err
		}
	}

	env := []string{
		"AWS_REGION=" + fn.Region,
		"AWS_DEFAULT_REGION=" + fn.Region,
		"AWS_LAMBDA_FUNCTION_NAME=" + fn.FunctionName,
		fmt.Sprintf("AWS_LAMBDA_FUNCTION_MEMORY_SIZE=%d", fn.MemorySize),
		"LAMBDA_RUNTIME=" + fn.Runtime,
		"LAMBDA_HANDLER=" + fn.Handler,
		fmt.Sprintf("LAMBDA_TIMEOUT=%d", fn.Timeout),
		"ARENA_FN_ARN=" + fn.FunctionArn,
	}
	for k, v := range fn.Environment.Variables {
		env = append(env, k+"="+v)
	}

	// Inject temporary STS credentials for the Execution Role (strictly scoped to fn.AccountID).
	if p.stsSvc != nil && fn.Role != "" && roleBelongsToAccount(fn.Role, fn.AccountID) {
		svcCaller := &sts.CallerIdentity{
			SessionID:    sid,
			AccountID:    fn.AccountID,
			PrincipalARN: "lambda.amazonaws.com",
		}
		if creds, err := p.stsSvc.AssumeRoleInternal(ctx, svcCaller, fn.Role, fn.FunctionName, "", "", 3600); err == nil && creds != nil {
			env = append(env,
				"AWS_ACCESS_KEY_ID="+creds.AccessKeyID,
				"AWS_SECRET_ACCESS_KEY="+creds.SecretAccessKey,
				"AWS_SESSION_TOKEN="+creds.SessionToken,
			)
		}
	}

	network := p.mgmtNetwork
	var ip string
	var dns []string
	var vpcID string
	var routerIP string
	if len(fn.VpcConfig.SubnetIds) > 0 && p.ec2Store != nil {
		subID := fn.VpcConfig.SubnetIds[0]
		var sub ec2cp.Subnet
		ok, err := p.ec2Store.Get(ctx, sid, "subnet", subID, &sub)
		if err != nil || !ok || (sub.AccountID != "" && sub.AccountID != fn.AccountID) {
			return nil, fmt.Errorf("subnet not found or unauthorized: %s", subID)
		}
		used := p.ec2Store.UsedSubnetIPs(ctx, sid, subID)
		p.mu.RLock()
		for _, e := range p.entries {
			if e.sessionID == sid && e.vpcID == sub.VpcID && e.ip != "" {
				used[e.ip] = true
			}
		}
		p.mu.RUnlock()
		allocIP, err := ec2cp.AllocateNextIP(sub.CidrBlock, used)
		if err != nil {
			return nil, err
		}
		network = fmt.Sprintf("aws-arena-%s-%s", sid, subID)
		ip = allocIP
		routerIP = sub.RouterIP
		if routerIP != "" {
			dns = []string{routerIP}
			// NO aws-arena-mgmt side-channel for VPC-attached Lambda: must reach vpc-router VPCE listener on :4568.
			env = append(env, "AWS_ENDPOINT_URL=http://"+routerIP+":4568")
		} else {
			if sub.DNSIP != "" {
				dns = []string{sub.DNSIP}
			}
			env = append(env, "AWS_ENDPOINT_URL=http://169.254.169.253:4568")
		}
		vpcID = sub.VpcID
	} else {
		env = append(env, "AWS_ENDPOINT_URL=http://aws-arena-core:4566")
	}

	mem := int64(fn.MemorySize)
	if mem < 128 {
		mem = 128
	}
	name := fmt.Sprintf("aws-arena-lambda-%s-%s", sid, shortRand(4))
	cid, err := p.docker.RunContainer(ctx, dockerctl.ContainerSpec{
		Name:        name,
		Image:       p.imageFor(fn),
		Network:     network,
		IP:          ip,
		DNS:         dns,
		Env:         env,
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
		MemoryBytes: mem * 1024 * 1024,
		PidsLimit:   128,
		Labels: map[string]string{
			"aws-arena.session":  sid,
			"aws-arena.role":     "lambda",
			"aws-arena.account":  fn.AccountID,
			"aws-arena.function": fn.FunctionName,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("start lambda container: %w", err)
	}

	if len(tarCode) > 0 {
		if err := p.docker.CopyToContainer(ctx, cid, "/var/task", tarCode); err != nil {
			_ = p.docker.StopRemoveContainer(context.Background(), cid)
			return nil, fmt.Errorf("upload lambda code: %w", err)
		}
	}

	if ip == "" {
		if cip, err := p.docker.ContainerIP(ctx, cid); err == nil && cip != "" {
			ip = cip
		} else {
			ip = name
		}
	}

	if vpcID != "" && p.rec != nil && len(fn.VpcConfig.SecurityGroupIds) > 0 {
		if err := p.rec.ApplyLambdaSecurityGroups(ctx, sid, fn.AccountID, cid, routerIP, fn.VpcConfig.SecurityGroupIds); err != nil {
			_ = p.docker.StopRemoveContainer(context.Background(), cid)
			return nil, fmt.Errorf("apply lambda security groups: %w", err)
		}
	}

	entry := &warmEntry{
		key:         key,
		sessionID:   sid,
		containerID: cid,
		vpcID:       vpcID,
		ip:          ip,
		lastUsed:    time.Now().UTC(),
	}

	p.mu.Lock()
	if p.stopped[sid] {
		p.mu.Unlock()
		_ = p.docker.StopRemoveContainer(context.Background(), cid)
		return nil, fmt.Errorf("session %s stopped", sid)
	}
	p.entries[key] = entry
	p.mu.Unlock()
	return entry, nil
}

// Invoke dispatches payload to a warm RIE container (via VPC router when VPC-attached).
func (p *Pool) Invoke(ctx context.Context, sid string, fn FunctionConfig, zipBytes, payload []byte) (*InvokeResult, error) {
	entry, err := p.ensure(ctx, sid, fn, zipBytes)
	if err != nil {
		return nil, err
	}
	if len(payload) == 0 {
		payload = []byte("{}")
	}

	if entry.vpcID != "" && p.rec != nil {
		router := p.rec.RouterForVPC(entry.vpcID)
		if router == "" {
			return nil, fmt.Errorf("VPC router not ready for %s", entry.vpcID)
		}
		tmpName := "inv-" + shortRand(4) + ".json"
		tarPayload, err := singleFileTar(tmpName, payload)
		if err != nil {
			return nil, err
		}
		if err := p.docker.CopyToContainer(ctx, router, "/tmp", tarPayload); err != nil {
			return nil, fmt.Errorf("stage payload on router: %w", err)
		}
		tmpPath := "/tmp/" + tmpName
		defer func() {
			_, _, _, _ = p.docker.Exec(context.Background(), router, []string{"rm", "-f", tmpPath})
		}()
		targetURL := fmt.Sprintf("http://%s:8080/2015-03-15/functions/function/invocations", entry.ip)
		deadline := time.Now().Add(8 * time.Second)
		for {
			// Argv-only execution (zero sh -c) to prevent shell injection.
			stdout, stderr, code, execErr := p.docker.Exec(ctx, router, []string{
				"curl", "-sS", "-i", "-m", fmt.Sprintf("%d", max(fn.Timeout, 5)),
				"-X", "POST", "-H", "Content-Type: application/json",
				"--data-binary", "@" + tmpPath, targetURL,
			})
			if execErr == nil && code == 0 {
				return parseCurlHTTPResponse(stdout), nil
			}
			// Retry briefly ONLY on curl exit code 7 (connection refused while lambda-rie binds :8080).
			if code == 7 && time.Now().Before(deadline) {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(150 * time.Millisecond):
				}
				continue
			}
			return nil, fmt.Errorf("vpc lambda invoke failed (code=%d): %s %v", code, stderr, execErr)
		}
	}

	url := fmt.Sprintf("http://%s:8080/2015-03-15/functions/function/invocations", entry.ip)
	// Retry briefly while fresh container binds :8080.
	deadline := time.Now().Add(8 * time.Second)
	var lastErr error
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := p.httpClient.Do(req)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			return &InvokeResult{
				StatusCode:    resp.StatusCode,
				Payload:       body,
				FunctionError: resp.Header.Get("X-Amz-Function-Error"),
				LogTail:       resp.Header.Get("X-Arena-Lambda-Log"),
			}, nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("lambda invoke failed: %w", lastErr)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// parseCurlHTTPResponse extracts HTTP status code, X-Amz-Function-Error,
// X-Arena-Lambda-Log, and body from `curl -i` output, stripping any 100 Continue preamble.
func parseCurlHTTPResponse(raw string) *InvokeResult {
	data := raw
	for {
		sep := "\r\n\r\n"
		idx := strings.Index(data, sep)
		if idx < 0 {
			sep = "\n\n"
			idx = strings.Index(data, sep)
		}
		if idx < 0 {
			return &InvokeResult{StatusCode: http.StatusOK, Payload: []byte(data)}
		}
		head := data[:idx]
		rest := data[idx+len(sep):]
		lines := strings.Split(strings.ReplaceAll(head, "\r\n", "\n"), "\n")
		if len(lines) == 0 || !strings.HasPrefix(lines[0], "HTTP/") {
			return &InvokeResult{StatusCode: http.StatusOK, Payload: []byte(data)}
		}
		status := http.StatusOK
		fields := strings.Fields(lines[0])
		if len(fields) >= 2 {
			if n, err := strconv.Atoi(fields[1]); err == nil {
				status = n
			}
		}
		if status == http.StatusContinue {
			data = rest
			continue
		}
		res := &InvokeResult{StatusCode: status, Payload: []byte(rest)}
		for _, line := range lines[1:] {
			k, v, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "x-amz-function-error":
				res.FunctionError = strings.TrimSpace(v)
			case "x-arena-lambda-log":
				res.LogTail = strings.TrimSpace(v)
			}
		}
		return res
	}
}

// InvalidateFunction stops and removes any cached warm container for the named function,
// draining any in-flight ensure calls for matching keys.
func (p *Pool) InvalidateFunction(ctx context.Context, sid, acct, reg, name string) {
	prefix := sid + "|" + acct + "|" + reg + "|" + name + "|"
	p.startingMu.Lock()
	var locks []*sync.Mutex
	for k, lk := range p.starting {
		if strings.HasPrefix(k, prefix) {
			locks = append(locks, lk)
		}
	}
	p.startingMu.Unlock()
	for _, lk := range locks {
		lk.Lock()
		defer lk.Unlock()
	}

	p.mu.Lock()
	var stale []*warmEntry
	for k, e := range p.entries {
		if strings.HasPrefix(k, prefix) {
			stale = append(stale, e)
			delete(p.entries, k)
		}
	}
	p.mu.Unlock()
	for _, e := range stale {
		_ = p.docker.StopRemoveContainer(ctx, e.containerID)
	}
}

// EvictIdle stops and removes containers idle longer than idleTTL.
func (p *Pool) EvictIdle(ctx context.Context) int {
	cutoff := time.Now().UTC().Add(-p.idleTTL)
	p.mu.Lock()
	var stale []*warmEntry
	for k, e := range p.entries {
		if e.lastUsed.Before(cutoff) {
			stale = append(stale, e)
			delete(p.entries, k)
		}
	}
	p.mu.Unlock()
	for _, e := range stale {
		_ = p.docker.StopRemoveContainer(ctx, e.containerID)
	}
	return len(stale)
}

// StopSession stops and removes all warm Lambda containers for sessionID and blocks late ensure races.
func (p *Pool) StopSession(ctx context.Context, sessionID string) error {
	prefix := sessionID + "|"
	p.mu.Lock()
	p.stopped[sessionID] = true
	var toStop []*warmEntry
	for k, e := range p.entries {
		if strings.HasPrefix(k, prefix) {
			toStop = append(toStop, e)
			delete(p.entries, k)
		}
	}
	p.mu.Unlock()

	p.startingMu.Lock()
	var locks []*sync.Mutex
	for k, lk := range p.starting {
		if strings.HasPrefix(k, prefix) {
			locks = append(locks, lk)
			delete(p.starting, k)
		}
	}
	p.startingMu.Unlock()
	for _, lk := range locks {
		lk.Lock()
		lk.Unlock()
	}

	p.mu.Lock()
	for k, e := range p.entries {
		if strings.HasPrefix(k, prefix) {
			toStop = append(toStop, e)
			delete(p.entries, k)
		}
	}
	p.mu.Unlock()

	var firstErr error
	for _, e := range toStop {
		if err := p.docker.StopRemoveContainer(ctx, e.containerID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
