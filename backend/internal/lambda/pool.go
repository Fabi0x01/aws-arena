package lambda

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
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
	maxZipFiles   = 10000
	defaultImage  = "aws-arena/lambda-runtime:local"
	defaultIdle   = 5 * time.Minute
)

type warmEntry struct {
	key            string
	sessionID      string
	containerID    string
	vpcID          string
	subnetID       string
	ip             string
	securityGroups []string
	lastUsed       time.Time
}

type Pool struct {
	docker      dockerctl.Client
	ec2Store    *ec2cp.Store
	rec         *reconciler.Reconciler
	stsSvc      *sts.Service
	layerLoader func(ctx context.Context, sid string, fn FunctionConfig) ([]LayerCode, error)
	ecrAuthFn   func(sid, acct, reg string) string
	runtimeImg  string
	mgmtNetwork string
	idleTTL     time.Duration
	httpClient  *http.Client

	mu         sync.RWMutex
	entries    map[string]*warmEntry
	stopped    map[string]bool
	credCache  map[string]*sts.CallerIdentity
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
		credCache:   make(map[string]*sts.CallerIdentity),
		starting:    make(map[string]*sync.Mutex),
	}
}

// SetECRAuthFunc registers a callback returning base64 Docker registry auth JSON for local ECR pulls.
func (p *Pool) SetECRAuthFunc(fn func(sid, acct, reg string) string) {
	p.mu.Lock()
	p.ecrAuthFn = fn
	p.mu.Unlock()
}

// UsedSubnetIPs returns private IPs held by warm VPC-attached Lambda containers in subnetID.
func (p *Pool) UsedSubnetIPs(_ context.Context, sid, subnetID string) []string {
	if subnetID == "" {
		return nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	var out []string
	for _, e := range p.entries {
		if e.sessionID == sid && e.subnetID == subnetID && e.ip != "" {
			out = append(out, e.ip)
		}
	}
	return out
}

// SetLayerLoader registers a callback to load attached Layer archives in order for /opt extraction.
func (p *Pool) SetLayerLoader(fn func(ctx context.Context, sid string, fn FunctionConfig) ([]LayerCode, error)) {
	p.mu.Lock()
	p.layerLoader = fn
	p.mu.Unlock()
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

// zipToTar safely converts a Lambda deployment or layer zip into a tar stream for Docker CopyToContainer,
// rejecting zip-slip traversal, absolute paths, symlinks escaping root, too many entries, and >50MB payloads.
func zipToTar(zipBytes []byte) ([]byte, error) {
	return zipToTarWithLimits(zipBytes, maxUnzipBytes, maxZipFiles)
}

func zipToTarWithLimits(zipBytes []byte, maxBytes int64, maxFiles int) ([]byte, error) {
	if len(zipBytes) == 0 {
		return nil, errors.New("empty deployment package")
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, fmt.Errorf("invalid zip archive: %w", err)
	}
	if maxFiles > 0 && len(zr.File) > maxFiles {
		return nil, fmt.Errorf("zip archive exceeds maximum file count (%d)", maxFiles)
	}
	var out bytes.Buffer
	tw := tar.NewWriter(&out)
	var total int64

	for _, f := range zr.File {
		rawName := strings.ReplaceAll(f.Name, "\\", "/")
		if strings.HasPrefix(rawName, "/") {
			return nil, fmt.Errorf("zip-slip path rejected: %q", f.Name)
		}
		// Reject any Windows drive-letter prefix like C:/foo.
		if len(rawName) >= 2 && rawName[1] == ':' && ((rawName[0] >= 'a' && rawName[0] <= 'z') || (rawName[0] >= 'A' && rawName[0] <= 'Z')) {
			return nil, fmt.Errorf("zip-slip path rejected: %q", f.Name)
		}
		name := path.Clean(rawName)
		if name == "." || name == "" {
			continue
		}
		if strings.HasPrefix(name, "/") || name == ".." || strings.HasPrefix(name, "../") || strings.Contains(name, "/../") {
			return nil, fmt.Errorf("zip-slip path rejected: %q", f.Name)
		}
		if modeType := f.Mode() & os.ModeType; modeType != 0 && modeType != os.ModeDir {
			return nil, fmt.Errorf("unsupported file mode rejected in zip: %q (%v)", f.Name, modeType)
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
		if f.UncompressedSize64 > uint64(maxBytes-total) {
			return nil, fmt.Errorf("deployment package exceeds %d byte uncompressed limit", maxBytes)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		limited := io.LimitReader(rc, maxBytes-total+1)
		data, err := io.ReadAll(limited)
		_ = rc.Close()
		if err != nil {
			return nil, err
		}
		total += int64(len(data))
		if total > maxBytes {
			return nil, fmt.Errorf("deployment package exceeds %d byte uncompressed limit", maxBytes)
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

func buildCurlHeaderFile(headers map[string]string) ([]byte, error) {
	var hdrBuf bytes.Buffer
	for k, v := range headers {
		if v == "" {
			continue
		}
		if strings.ContainsAny(k, "\r\n") || strings.ContainsAny(v, "\r\n") {
			return nil, fmt.Errorf("invalid header containing newline: %q", k)
		}
		hdrBuf.WriteString(k)
		hdrBuf.WriteString(": ")
		hdrBuf.WriteString(v)
		hdrBuf.WriteByte('\n')
	}
	return hdrBuf.Bytes(), nil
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

func escapeKeyPart(s string) string {
	s = strings.ReplaceAll(s, "%", "%25")
	return strings.ReplaceAll(s, "|", "%7C")
}

func poolKey(sid, acct, reg, name, sha string) string {
	return escapeKeyPart(sid) + "|" + escapeKeyPart(acct) + "|" + escapeKeyPart(reg) + "|" + escapeKeyPart(name) + "|" + escapeKeyPart(sha)
}

func poolKeyWithLayers(sid, acct, reg, name, sha string, layers []LayerCode) string {
	base := poolKey(sid, acct, reg, name, sha)
	if len(layers) == 0 {
		return base
	}
	h := sha256.New()
	for _, l := range layers {
		h.Write([]byte(l.Arn))
		h.Write([]byte{0})
		if l.Sha256 != "" {
			h.Write([]byte(l.Sha256))
		} else {
			sum := sha256.Sum256(l.ZipBytes)
			h.Write(sum[:])
		}
		h.Write([]byte{0})
	}
	return base + "|layers:" + hex.EncodeToString(h.Sum(nil)[:16])
}

func (p *Pool) assumeCreds(ctx context.Context, sid string, fn FunctionConfig) *sts.CallerIdentity {
	if p.stsSvc == nil || fn.Role == "" || !roleBelongsToAccount(fn.Role, fn.AccountID) {
		return nil
	}
	ck := sid + "|" + fn.AccountID + "|" + fn.Role
	p.mu.RLock()
	if c, ok := p.credCache[ck]; ok && time.Now().Add(60*time.Second).Before(c.ExpiresAt) {
		p.mu.RUnlock()
		return c
	}
	p.mu.RUnlock()

	svcCaller := &sts.CallerIdentity{
		SessionID:    sid,
		AccountID:    fn.AccountID,
		PrincipalARN: "lambda.amazonaws.com",
	}
	creds, err := p.stsSvc.AssumeRoleInternal(ctx, svcCaller, fn.Role, fn.FunctionName, "", "", 3600)
	if err != nil || creds == nil {
		return nil
	}
	p.mu.Lock()
	if !p.stopped[sid] {
		p.credCache[ck] = creds
	}
	p.mu.Unlock()
	return creds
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
	var layers []LayerCode
	p.mu.RLock()
	loader := p.layerLoader
	p.mu.RUnlock()
	if loader != nil && len(fn.Layers) > 0 {
		var err error
		layers, err = loader(ctx, sid, fn)
		if err != nil {
			return nil, err
		}
	}
	return p.ensureWithLayers(ctx, sid, fn, zipBytes, layers)
}

func poolKeyWithConfig(sid, acct, reg, name, sha string, layers []LayerCode, fsConfigs []FileSystemConfig) string {
	base := poolKeyWithLayers(sid, acct, reg, name, sha, layers)
	if len(fsConfigs) == 0 {
		return base
	}
	h := sha256.New()
	for _, fsc := range fsConfigs {
		h.Write([]byte(fsc.Arn))
		h.Write([]byte{0})
		h.Write([]byte(fsc.LocalMountPath))
		h.Write([]byte{0})
	}
	return base + "|efs:" + hex.EncodeToString(h.Sum(nil)[:8])
}

func (p *Pool) ensureWithLayers(ctx context.Context, sid string, fn FunctionConfig, zipBytes []byte, layers []LayerCode) (*warmEntry, error) {
	if p.isStopped(sid) {
		return nil, fmt.Errorf("session %s stopped", sid)
	}
	key := poolKeyWithConfig(sid, fn.AccountID, fn.Region, fn.FunctionName, fn.CodeSha256, layers, fn.FileSystemConfigs)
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
	// Validate and convert layer archives in order before launching a container.
	var layerTars [][]byte
	for _, l := range layers {
		if len(l.ZipBytes) == 0 {
			continue
		}
		lt, err := zipToTar(l.ZipBytes)
		if err != nil {
			return nil, fmt.Errorf("invalid layer %s: %w", l.Arn, err)
		}
		layerTars = append(layerTars, lt)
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
	if creds := p.assumeCreds(ctx, sid, fn); creds != nil {
		env = append(env,
			"AWS_ACCESS_KEY_ID="+creds.AccessKeyID,
			"AWS_SECRET_ACCESS_KEY="+creds.SecretAccessKey,
			"AWS_SESSION_TOKEN="+creds.SessionToken,
		)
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

	var binds []string
	ensuredVols := map[string]bool{}
	for _, fsc := range fn.FileSystemConfigs {
		fsID, err := parseEFSFileSystemARN(fsc.Arn, fn.AccountID, fn.Region)
		if err != nil {
			return nil, err
		}
		mountPath, err := validateLocalMountPath(fsc.LocalMountPath)
		if err != nil {
			return nil, err
		}
		if p.ec2Store != nil && !efsMountTargetExists(ctx, p.ec2Store, sid, fn.AccountID, fn.Region, fsID) {
			return nil, fmt.Errorf("EFS file system %s not found in account %s region %s", fsID, fn.AccountID, fn.Region)
		}
		volName := fmt.Sprintf("aws-arena-efs-%s-%s", sid, fsID)
		if !ensuredVols[volName] {
			if err := p.docker.EnsureVolume(ctx, volName, map[string]string{
				"aws-arena.session": sid,
				"aws-arena.role":    "efs",
				"aws-arena.efs":     fsID,
			}); err != nil {
				return nil, fmt.Errorf("prepare EFS volume %s: %w", fsID, err)
			}
			ensuredVols[volName] = true
		}
		binds = append(binds, volName+":"+mountPath)
	}

	mem := int64(fn.MemorySize)
	if mem < 128 {
		mem = 128
	}
	img := p.imageFor(fn)
	if !p.docker.ImageExists(ctx, img) {
		auth := ""
		if strings.HasPrefix(img, "127.0.0.1:5000/") || strings.HasPrefix(img, "localhost:5000/") {
			p.mu.RLock()
			authFn := p.ecrAuthFn
			p.mu.RUnlock()
			if authFn != nil {
				auth = authFn(sid, fn.AccountID, fn.Region)
			}
		}
		pullCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		err := p.docker.PullImage(pullCtx, img, auth)
		cancel()
		if err != nil {
			return nil, fmt.Errorf("pull lambda image %s: %w", img, err)
		}
	}
	name := fmt.Sprintf("aws-arena-lambda-%s-%s", sid, shortRand(4))
	cid, err := p.docker.RunContainer(ctx, dockerctl.ContainerSpec{
		Name:        name,
		Image:       img,
		Network:     network,
		IP:          ip,
		DNS:         dns,
		Env:         env,
		Binds:       binds,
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
	for i, lt := range layerTars {
		if err := p.docker.CopyToContainer(ctx, cid, "/opt", lt); err != nil {
			_ = p.docker.StopRemoveContainer(context.Background(), cid)
			return nil, fmt.Errorf("upload lambda layer %d: %w", i+1, err)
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

	sgsCopy := append([]string(nil), fn.VpcConfig.SecurityGroupIds...)
	subID := ""
	if len(fn.VpcConfig.SubnetIds) > 0 {
		subID = fn.VpcConfig.SubnetIds[0]
	}
	entry := &warmEntry{
		key:            key,
		sessionID:      sid,
		containerID:    cid,
		vpcID:          vpcID,
		subnetID:       subID,
		ip:             ip,
		securityGroups: sgsCopy,
		lastUsed:       time.Now().UTC(),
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

// Invoke dispatches payload to a warm RIE container (via VPC router when VPC-attached),
// passing fresh STS credentials per invocation via X-Arena-Aws-* headers.
func (p *Pool) Invoke(ctx context.Context, sid string, fn FunctionConfig, zipBytes, payload []byte) (*InvokeResult, error) {
	var layers []LayerCode
	p.mu.RLock()
	loader := p.layerLoader
	p.mu.RUnlock()
	if loader != nil && len(fn.Layers) > 0 {
		var err error
		layers, err = loader(ctx, sid, fn)
		if err != nil {
			return nil, err
		}
	}
	return p.InvokeWithLayers(ctx, sid, fn, zipBytes, layers, payload)
}

func (p *Pool) InvokeWithLayers(ctx context.Context, sid string, fn FunctionConfig, zipBytes []byte, layers []LayerCode, payload []byte) (*InvokeResult, error) {
	entry, err := p.ensureWithLayers(ctx, sid, fn, zipBytes, layers)
	if err != nil {
		return nil, err
	}
	if len(payload) == 0 {
		payload = []byte("{}")
	}

	reqHeaders := map[string]string{
		"Content-Type":       "application/json",
		"X-Arena-Req-Id":     shortRand(8),
		"X-Arena-Fn-Arn":     fn.FunctionArn,
		"X-Arena-Aws-Region": fn.Region,
	}
	if creds := p.assumeCreds(ctx, sid, fn); creds != nil {
		reqHeaders["X-Arena-Aws-Access-Key-Id"] = creds.AccessKeyID
		reqHeaders["X-Arena-Aws-Secret-Access-Key"] = creds.SecretAccessKey
		reqHeaders["X-Arena-Aws-Session-Token"] = creds.SessionToken
	}

	if entry.vpcID != "" && p.rec != nil {
		router := p.rec.RouterForVPCSession(sid, entry.vpcID)
		if router == "" {
			return nil, fmt.Errorf("VPC router not ready for %s", entry.vpcID)
		}
		hdrBytes, err := buildCurlHeaderFile(reqHeaders)
		if err != nil {
			return nil, err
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
		staged := []string{tmpPath}
		defer func() {
			rmArgs := append([]string{"rm", "-f"}, staged...)
			_, _, _, _ = p.docker.Exec(context.Background(), router, rmArgs)
		}()
		hdrName := "hdr-" + shortRand(4) + ".txt"
		tarHdr, err := singleFileTar(hdrName, hdrBytes)
		if err != nil {
			return nil, err
		}
		if err := p.docker.CopyToContainer(ctx, router, "/tmp", tarHdr); err != nil {
			return nil, fmt.Errorf("stage headers on router: %w", err)
		}
		hdrPath := "/tmp/" + hdrName
		staged = append(staged, hdrPath)
		targetURL := fmt.Sprintf("http://%s:8080/2015-03-15/functions/function/invocations", entry.ip)
		args := []string{"curl", "-sS", "-i", "-m", fmt.Sprintf("%d", max(fn.Timeout, 5)), "-X", "POST", "-H", "@" + hdrPath, "--data-binary", "@" + tmpPath, targetURL}
		deadline := time.Now().Add(8 * time.Second)
		for {
			// Argv-only execution (zero sh -c) to prevent shell injection.
			stdout, stderr, code, execErr := p.docker.Exec(ctx, router, args)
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
		for k, v := range reqHeaders {
			if v != "" {
				req.Header.Set(k, v)
			}
		}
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
	prefix := escapeKeyPart(sid) + "|" + escapeKeyPart(acct) + "|" + escapeKeyPart(reg) + "|" + escapeKeyPart(name) + "|"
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

// ClearStopped clears the stopped guard for sessionID so warm containers can respawn after resume.
func (p *Pool) ClearStopped(sessionID string) {
	p.mu.Lock()
	delete(p.stopped, sessionID)
	p.mu.Unlock()
}

// StopSession stops and removes all warm Lambda containers for sessionID and blocks late ensure races.
func (p *Pool) StopSession(ctx context.Context, sessionID string) error {
	prefix := escapeKeyPart(sessionID) + "|"
	p.mu.Lock()
	p.stopped[sessionID] = true
	var toStop []*warmEntry
	for k, e := range p.entries {
		if strings.HasPrefix(k, prefix) {
			toStop = append(toStop, e)
			delete(p.entries, k)
		}
	}
	for k := range p.credCache {
		if strings.HasPrefix(k, prefix) {
			delete(p.credCache, k)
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
	for k := range p.credCache {
		if strings.HasPrefix(k, prefix) {
			delete(p.credCache, k)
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
