package emulator

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
)

const (
	// FlociPort is the default HTTP port exposed by floci/floci.
	FlociPort = "4566"
	// FlociDuckPort is the default HTTP port exposed by floci/floci-duck.
	FlociDuckPort = "3000"
	// DefaultAccountID is used when callers do not pass a 12-digit AWS account ID.
	DefaultAccountID = "111111111111"
	// DefaultRegion is used when callers do not pass a region.
	DefaultRegion = "us-east-1"
	// DefaultFlociSecret is the non-empty secret key used for internal Floci signing.
	DefaultFlociSecret = "floci"
	// flociUID matches the unprivileged `floci` user inside floci/floci:2.7.0.
	flociUID = "1001"
)

// Instance describes a logical view of the session's Floci container bound to (AccountID, Region).
type Instance struct {
	AccountID       string
	Region          string
	ContainerID     string
	BaseURL         string
	AccessKeyID     string
	SecretAccessKey string
	CAPEM           []byte
}

type sessionRuntime struct {
	sessionID       string
	containerID     string
	duckContainerID string
	duckToken       string
	baseURL         string
	defaultAccount  string
	defaultRegion   string
	persistent      bool
	volumeName      string
}

type fakeClientMarker interface {
	IsFakeClient() bool
}

func isFakeDocker(d dockerctl.Client) bool {
	if d == nil {
		return false
	}
	fc, ok := d.(fakeClientMarker)
	return ok && fc.IsFakeClient()
}

func is12DigitAccount(s string) bool {
	if len(s) != 12 {
		return false
	}
	for i := 0; i < 12; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func normalizeAccount(acct string) string {
	acct = strings.TrimSpace(acct)
	if is12DigitAccount(acct) {
		return acct
	}
	return DefaultAccountID
}

func normalizeRegion(reg string) string {
	reg = strings.TrimSpace(reg)
	if reg == "" {
		return DefaultRegion
	}
	return reg
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func (rt *sessionRuntime) instanceFor(accountID, region string) *Instance {
	acct := accountID
	if !is12DigitAccount(acct) {
		acct = rt.defaultAccount
	}
	if !is12DigitAccount(acct) {
		acct = DefaultAccountID
	}
	reg := normalizeRegion(region)
	if region == "" {
		reg = rt.defaultRegion
	}
	return &Instance{
		AccountID:       acct,
		Region:          reg,
		ContainerID:     rt.containerID,
		BaseURL:         rt.baseURL,
		AccessKeyID:     acct,
		SecretAccessKey: DefaultFlociSecret,
		CAPEM:           nil,
	}
}

// Manager manages hardened floci/floci containers (one container per session with native
// 12-digit multi-account and multi-region isolation) plus an optional floci-duck sidecar for Athena.
type Manager struct {
	docker      dockerctl.Client
	image       string
	duckImage   string
	network     string
	healthCheck func(ctx context.Context, baseURL string) error
	httpClient  *http.Client

	mu         sync.RWMutex
	containers map[string]*sessionRuntime // key: sessionID
	stopped    map[string]bool            // stopped/paused session IDs to block late Ensure/Start
	startingMu sync.Mutex
	starting   map[string]*sync.Mutex
}

func NewManager(d dockerctl.Client, image string) *Manager {
	return &Manager{
		docker:     d,
		image:      image,
		network:    "aws-arena-mgmt",
		httpClient: &http.Client{Timeout: 2 * time.Second},
		containers: make(map[string]*sessionRuntime),
		stopped:    make(map[string]bool),
		starting:   make(map[string]*sync.Mutex),
	}
}

func (m *Manager) SetNetwork(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.network = name
}

// SetDuckImage configures the optional floci/floci-duck image used for real Athena SQL execution.
func (m *Manager) SetDuckImage(image string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.duckImage = strings.TrimSpace(image)
}

// SetHealthCheck overrides the default HTTP /_floci/health probe (used by unit tests).
func (m *Manager) SetHealthCheck(fn func(ctx context.Context, baseURL string) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.healthCheck = fn
}

func (m *Manager) isStopped(sessionID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.stopped[sessionID]
}

func (m *Manager) keyLock(sessionID string) *sync.Mutex {
	m.startingMu.Lock()
	defer m.startingMu.Unlock()
	l, ok := m.starting[sessionID]
	if !ok {
		l = &sync.Mutex{}
		m.starting[sessionID] = l
	}
	return l
}

func (m *Manager) getConfig() (image, duckImage, network string, hc func(context.Context, string) error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.image, m.duckImage, m.network, m.healthCheck
}

// Ensure returns a Floci Instance bound to (accountID, region), lazily starting
// exactly one hardened Floci container per sessionID even under concurrent calls.
func (m *Manager) Ensure(ctx context.Context, sessionID, accountID, region string) (*Instance, error) {
	if inst, ok := m.Get(sessionID, accountID, region); ok {
		return inst, nil
	}
	lk := m.keyLock(sessionID)
	lk.Lock()
	defer lk.Unlock()
	if inst, ok := m.Get(sessionID, accountID, region); ok {
		return inst, nil
	}
	return m.startLocked(ctx, sessionID, accountID, region, false, false)
}

// Start launches an ephemeral hardened floci/floci container for sessionID.
func (m *Manager) Start(ctx context.Context, sessionID, accountID, region string) (*Instance, error) {
	return m.StartWithOptions(ctx, sessionID, accountID, region, false)
}

// StartWithOptions launches a hardened floci/floci container for sessionID. When persistent is true,
// a session-labeled Docker volume is mounted at /app/data with FLOCI_STORAGE_MODE=persistent.
func (m *Manager) StartWithOptions(ctx context.Context, sessionID, accountID, region string, persistent bool) (*Instance, error) {
	if inst, ok := m.Get(sessionID, accountID, region); ok {
		return inst, nil
	}
	lk := m.keyLock(sessionID)
	lk.Lock()
	defer lk.Unlock()
	if inst, ok := m.Get(sessionID, accountID, region); ok {
		return inst, nil
	}
	return m.startLocked(ctx, sessionID, accountID, region, persistent, false)
}

func (m *Manager) startLocked(ctx context.Context, sessionID, accountID, region string, persistent, keepVolumeOnFail bool) (*Instance, error) {
	if m.isStopped(sessionID) {
		return nil, fmt.Errorf("session %s stopped", sessionID)
	}
	acct := normalizeAccount(accountID)
	reg := normalizeRegion(region)
	image, duckImage, network, _ := m.getConfig()

	enableDuck := duckImage != "" && !isFakeDocker(m.docker) && m.docker.ImageExists(ctx, duckImage)
	duckName := fmt.Sprintf("aws-arena-duck-%s", sessionID)
	duckToken := ""
	duckCID := ""
	if enableDuck {
		duckToken = randomHex(16)
	}

	var volName string
	createdVol := false
	cleanupFail := func(flociCID string) {
		bg := context.Background()
		if duckCID != "" {
			_ = m.docker.StopRemoveContainer(bg, duckCID)
		}
		if flociCID != "" {
			_ = m.docker.StopRemoveContainer(bg, flociCID)
		}
		if createdVol && volName != "" && !keepVolumeOnFail {
			_ = m.docker.RemoveVolume(bg, volName)
		}
	}

	storageMode := "memory"
	persistentStr := "false"
	if persistent {
		storageMode = "persistent"
		persistentStr = "true"
		volName = fmt.Sprintf("aws-arena-floci-%s", sessionID)
		if err := m.docker.EnsureVolume(ctx, volName, map[string]string{
			"aws-arena.session": sessionID,
			"aws-arena.role":    "emulator-data",
		}); err != nil {
			cleanupFail("")
			return nil, fmt.Errorf("ensure floci volume: %w", err)
		}
		createdVol = true
	}

	env := []string{
		"FLOCI_PORT=" + FlociPort,
		"FLOCI_BASE_URL=http://127.0.0.1:" + FlociPort,
		"FLOCI_DEFAULT_ACCOUNT_ID=" + acct,
		"FLOCI_DEFAULT_REGION=" + reg,
		"FLOCI_STORAGE_MODE=" + storageMode,
		"FLOCI_STORAGE_PERSISTENT_PATH=/app/data",
		"FLOCI_SECURITY_ALLOW_UNSAFE_NETWORK_EXPOSURE=true",
		"FLOCI_SERVICES_IAM_ENFORCEMENT_ENABLED=false",
		"FLOCI_AUTH_VALIDATE_SIGNATURES=false",
		"FLOCI_SERVICES_FIREHOSE_FLUSH_RECORD_COUNT=1",
	}
	if enableDuck {
		// Resolve floci-duck by Docker container name so Floci can start first and we can pass
		// Floci's IP via --add-host localhost.floci.io:<flociIP> without altering SQS QueueUrls.
		env = append(env,
			"FLOCI_SERVICES_DUCK_URL=http://"+duckName+":"+FlociDuckPort,
			"FLOCI_SERVICES_DUCK_TOKEN="+duckToken,
			"FLOCI_SERVICES_ATHENA_MOCK=false",
		)
	} else {
		env = append(env, "FLOCI_SERVICES_ATHENA_MOCK=true")
	}
	for _, mapping := range [][2]string{
		{"ARENA_BEDROCK_BACKEND", "FLOCI_SERVICES_BEDROCK_RUNTIME_BACKEND"},
		{"ARENA_BEDROCK_PROXY_URL", "FLOCI_SERVICES_BEDROCK_RUNTIME_PROXY_URL"},
		{"ARENA_BEDROCK_PROXY_API_KEY", "FLOCI_SERVICES_BEDROCK_RUNTIME_PROXY_API_KEY"},
		{"ARENA_BEDROCK_PROXY_MODEL", "FLOCI_SERVICES_BEDROCK_RUNTIME_PROXY_MODEL"},
	} {
		if v := strings.TrimSpace(os.Getenv(mapping[0])); v != "" {
			env = append(env, mapping[1]+"="+v)
		}
	}

	name := fmt.Sprintf("aws-arena-floci-%s", sessionID)
	spec := dockerctl.ContainerSpec{
		Name:    name,
		Image:   image,
		Network: network,
		Env:     env,
		Labels: map[string]string{
			"aws-arena.session":    sessionID,
			"aws-arena.role":       "emulator",
			"aws-arena.engine":     "floci",
			"aws-arena.account":    acct,
			"aws-arena.region":     reg,
			"aws-arena.persistent": persistentStr,
		},
		SecurityOpt: []string{"no-new-privileges"},
		ReadOnly:    true,
	}
	if persistent {
		// Default docker-entrypoint.sh runs chown on /app/data and chroot/gosu to uid 1001.
		spec.CapDrop = []string{"ALL"}
		spec.CapAdd = []string{"SETUID", "SETGID", "CHOWN", "DAC_OVERRIDE", "SYS_CHROOT"}
		spec.Tmpfs = map[string]string{"/tmp": "rw"}
		spec.Binds = []string{volName + ":/app/data"}
	} else {
		// Ephemeral mode skips entrypoint directly into the native binary with strict --cap-drop ALL.
		spec.Entrypoint = []string{"/app/application"}
		spec.Cmd = []string{"-Dquarkus.http.host=0.0.0.0", "-Dfloci.security.allow-unsafe-network-exposure=true"}
		spec.CapDrop = []string{"ALL"}
		spec.Tmpfs = map[string]string{
			"/tmp":      "rw",
			"/app/data": "rw,mode=1777",
		}
	}

	cid, err := m.docker.RunContainer(ctx, spec)
	if err != nil {
		cleanupFail("")
		return nil, fmt.Errorf("start floci container: %w", err)
	}

	ip, err := m.docker.ContainerIP(ctx, cid)
	if err != nil || ip == "" {
		ip = name
	}
	baseURL := "http://" + ip + ":" + FlociPort

	if err := m.waitForHealth(ctx, baseURL); err != nil {
		cleanupFail(cid)
		return nil, err
	}

	if enableDuck {
		var extraHosts []string
		if net.ParseIP(ip) != nil {
			extraHosts = []string{"localhost.floci.io:" + ip}
		}
		dSpec := dockerctl.ContainerSpec{
			Name:    duckName,
			Image:   duckImage,
			Network: network,
			Env: []string{
				"FLOCI_DUCK_TOKEN=" + duckToken,
			},
			Labels: map[string]string{
				"aws-arena.session": sessionID,
				"aws-arena.role":    "athena-duck",
			},
			CapDrop:     []string{"ALL"},
			SecurityOpt: []string{"no-new-privileges"},
			ReadOnly:    true,
			ExtraHosts:  extraHosts,
			Tmpfs: map[string]string{
				"/tmp":          "rw",
				"/root/.duckdb": "rw,exec",
			},
		}
		if dcid, dErr := m.docker.RunContainer(ctx, dSpec); dErr == nil {
			dip, dipErr := m.docker.ContainerIP(ctx, dcid)
			if dipErr != nil || dip == "" {
				dip = duckName
			}
			dBase := "http://" + dip + ":" + FlociDuckPort
			if wErr := m.waitForHTTPURL(ctx, dBase+"/health", 25*time.Second); wErr == nil {
				duckCID = dcid
			} else {
				log.Printf("floci-duck sidecar for session %s failed health check (%v)", sessionID, wErr)
				_ = m.docker.StopRemoveContainer(context.Background(), dcid)
			}
		} else {
			log.Printf("floci-duck sidecar launch failed for session %s (%v)", sessionID, dErr)
		}
	}

	rt := &sessionRuntime{
		sessionID:       sessionID,
		containerID:     cid,
		duckContainerID: duckCID,
		duckToken:       duckToken,
		baseURL:         baseURL,
		defaultAccount:  acct,
		defaultRegion:   reg,
		persistent:      persistent,
		volumeName:      volName,
	}

	m.mu.Lock()
	if m.stopped[sessionID] {
		m.mu.Unlock()
		cleanupFail(cid)
		return nil, fmt.Errorf("session %s stopped", sessionID)
	}
	m.containers[sessionID] = rt
	m.mu.Unlock()

	return rt.instanceFor(acct, reg), nil
}

func (m *Manager) Get(sessionID, accountID, region string) (*Instance, bool) {
	m.mu.RLock()
	rt, ok := m.containers[sessionID]
	m.mu.RUnlock()
	if !ok || rt == nil {
		return nil, false
	}
	return rt.instanceFor(accountID, region), true
}

// SetBaseURL overrides the running Floci BaseURL for sessionID (used in unit tests with httptest.Server).
func (m *Manager) SetBaseURL(sessionID, baseURL string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rt, ok := m.containers[sessionID]; ok && rt != nil {
		rt.baseURL = strings.TrimRight(baseURL, "/")
	}
}

func (m *Manager) waitForHealth(ctx context.Context, baseURL string) error {
	_, _, _, hc := m.getConfig()
	if hc != nil {
		deadline := time.Now().Add(20 * time.Second)
		for {
			err := hc(ctx, baseURL)
			if err == nil {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("timed out waiting for floci health at %s: %w", baseURL, err)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	if isFakeDocker(m.docker) {
		return nil
	}
	return m.waitForHTTPURL(ctx, strings.TrimRight(baseURL, "/")+"/_floci/health", 20*time.Second)
}

func (m *Manager) waitForHTTPURL(ctx context.Context, targetURL string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return err
		}
		resp, err := m.httpClient.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for %s: %v", targetURL, lastErr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// ClearStopped allows new Ensure/Start calls for sessionID after a pause or prior stop.
func (m *Manager) ClearStopped(sessionID string) {
	m.mu.Lock()
	delete(m.stopped, sessionID)
	m.mu.Unlock()
}

// PauseSession blocks new emulator launches for sessionID and pauses the session's Floci
// (and optional floci-duck) container without removing them or any persistent volume.
func (m *Manager) PauseSession(ctx context.Context, sessionID string) error {
	m.mu.Lock()
	m.stopped[sessionID] = true
	rt := m.containers[sessionID]
	delete(m.containers, sessionID)
	m.mu.Unlock()

	// Drain any in-flight Ensure/Start for this session.
	m.startingMu.Lock()
	lk := m.starting[sessionID]
	m.startingMu.Unlock()
	if lk != nil {
		lk.Lock()
		lk.Unlock()
	}

	m.mu.Lock()
	if rt == nil {
		rt = m.containers[sessionID]
	}
	delete(m.containers, sessionID)
	m.mu.Unlock()

	if rt == nil {
		return nil
	}
	var firstErr error
	if rt.containerID != "" {
		if err := m.docker.PauseContainer(ctx, rt.containerID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if rt.duckContainerID != "" {
		if err := m.docker.PauseContainer(ctx, rt.duckContainerID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

const maxFlociTarballBytes = 32 << 20 // 32 MiB

// ExportDataTarball copies /app/data from the session's Floci container as a gzipped tarball.
func (m *Manager) ExportDataTarball(ctx context.Context, sessionID string) ([]byte, error) {
	m.mu.RLock()
	rt := m.containers[sessionID]
	m.mu.RUnlock()
	if rt == nil || rt.containerID == "" || m.docker == nil {
		return nil, nil
	}
	rawTar, err := m.docker.CopyFromContainer(ctx, rt.containerID, "/app/data")
	if err != nil {
		return nil, err
	}
	if len(rawTar) == 0 {
		return nil, nil
	}
	if len(rawTar) > maxFlociTarballBytes {
		return nil, fmt.Errorf("floci data tarball exceeds max size (%d bytes)", maxFlociTarballBytes)
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(rawTar); err != nil {
		_ = gw.Close()
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ImportDataTarball validates a gzipped tarball against path traversal / symlink escapes
// and extracts it into /app inside the session's Floci container.
func (m *Manager) ImportDataTarball(ctx context.Context, sessionID string, tarGZ []byte) error {
	m.mu.RLock()
	rt := m.containers[sessionID]
	m.mu.RUnlock()
	if rt == nil || rt.containerID == "" || m.docker == nil {
		return fmt.Errorf("no running floci container for session %s", sessionID)
	}
	gr, err := gzip.NewReader(bytes.NewReader(tarGZ))
	if err != nil {
		return fmt.Errorf("invalid floci tarball gzip: %w", err)
	}
	rawTar, err := io.ReadAll(io.LimitReader(gr, maxFlociTarballBytes+1))
	_ = gr.Close()
	if err != nil {
		return fmt.Errorf("read floci tarball gzip: %w", err)
	}
	if len(rawTar) > maxFlociTarballBytes {
		return fmt.Errorf("floci tarball exceeds max uncompressed size of %d bytes", maxFlociTarballBytes)
	}

	// Strictly validate every tar entry against path traversal and escaping links.
	tr := tar.NewReader(bytes.NewReader(rawTar))
	for {
		hdr, rErr := tr.Next()
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return fmt.Errorf("invalid floci tar header: %w", rErr)
		}
		clean := path.Clean(hdr.Name)
		if strings.HasPrefix(hdr.Name, "/") || clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("unsafe tar entry path: %q", hdr.Name)
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			return fmt.Errorf("disallowed link entry in floci tarball: %q", hdr.Name)
		}
	}
	return m.docker.CopyToContainer(ctx, rt.containerID, "/app", rawTar)
}

// ResumeOrReattachSession clears the stopped guard for sessionID and reattaches to existing
// Floci (and optional floci-duck) containers labeled aws-arena.session=<sessionID>.
// Paused containers are unpaused in place; running containers are health-checked; exited/dead
// containers are removed and cleanly recreated (reattaching the persistent volume when
// aws-arena.persistent=true), returning recreated=true.
func (m *Manager) ResumeOrReattachSession(ctx context.Context, sessionID string) (recreated bool, err error) {
	m.ClearStopped(sessionID)

	lk := m.keyLock(sessionID)
	lk.Lock()
	defer lk.Unlock()

	if m.isStopped(sessionID) {
		return false, fmt.Errorf("session %s stopped", sessionID)
	}

	ctrs, _, _, err := m.docker.ListResourcesByLabel(ctx, "aws-arena.session", sessionID)
	if err != nil {
		return false, err
	}
	var emuCtr, duckCtr *dockerctl.LabeledResource
	for i := range ctrs {
		switch ctrs[i].Labels["aws-arena.role"] {
		case "emulator":
			c := ctrs[i]
			emuCtr = &c
		case "athena-duck":
			c := ctrs[i]
			duckCtr = &c
		}
	}
	if emuCtr == nil {
		return false, nil
	}

	acct := normalizeAccount(emuCtr.Labels["aws-arena.account"])
	reg := normalizeRegion(emuCtr.Labels["aws-arena.region"])
	persistent := emuCtr.Labels["aws-arena.persistent"] == "true"

	recreateAll := func() (bool, error) {
		if emuCtr != nil {
			_ = m.docker.StopRemoveContainer(ctx, emuCtr.ID)
		}
		if duckCtr != nil {
			_ = m.docker.StopRemoveContainer(ctx, duckCtr.ID)
		}
		if _, sErr := m.startLocked(ctx, sessionID, acct, reg, persistent, true); sErr != nil {
			return false, sErr
		}
		return true, nil
	}

	info, iErr := m.docker.InspectContainer(ctx, emuCtr.ID)
	if iErr != nil {
		return recreateAll()
	}
	if info.Paused {
		if uErr := m.docker.UnpauseContainer(ctx, emuCtr.ID); uErr != nil {
			return recreateAll()
		}
	} else if !info.Running {
		return recreateAll()
	}

	duckCID := ""
	if duckCtr != nil {
		if dInfo, dErr := m.docker.InspectContainer(ctx, duckCtr.ID); dErr == nil {
			if dInfo.Paused {
				if uErr := m.docker.UnpauseContainer(ctx, duckCtr.ID); uErr == nil {
					duckCID = duckCtr.ID
				}
			} else if dInfo.Running {
				duckCID = duckCtr.ID
			}
		}
	}

	ip, ipErr := m.docker.ContainerIP(ctx, emuCtr.ID)
	if ipErr != nil || ip == "" {
		for _, nip := range info.Networks {
			if nip != "" {
				ip = nip
				break
			}
		}
	}
	if ip == "" {
		if info.Name != "" {
			ip = info.Name
		} else {
			ip = emuCtr.ID
		}
	}
	baseURL := "http://" + ip + ":" + FlociPort
	if wErr := m.waitForHealth(ctx, baseURL); wErr != nil {
		return recreateAll()
	}

	// Recover dead/missing floci-duck sidecar if image is available locally.
	_, duckImage, network, _ := m.getConfig()
	if duckCID == "" && duckImage != "" && !isFakeDocker(m.docker) && m.docker.ImageExists(ctx, duckImage) {
		duckName := fmt.Sprintf("aws-arena-duck-%s", sessionID)
		if duckCtr != nil {
			_ = m.docker.StopRemoveContainer(ctx, duckCtr.ID)
		}
		var extraHosts []string
		if net.ParseIP(ip) != nil {
			extraHosts = []string{"localhost.floci.io:" + ip}
		}
		dSpec := dockerctl.ContainerSpec{
			Name:    duckName,
			Image:   duckImage,
			Network: network,
			Env:     []string{"FLOCI_DUCK_TOKEN=" + randomHex(16)},
			Labels: map[string]string{
				"aws-arena.session": sessionID,
				"aws-arena.role":    "athena-duck",
			},
			CapDrop:     []string{"ALL"},
			SecurityOpt: []string{"no-new-privileges"},
			ReadOnly:    true,
			ExtraHosts:  extraHosts,
			Tmpfs: map[string]string{
				"/tmp":          "rw",
				"/root/.duckdb": "rw,exec",
			},
		}
		if dcid, dErr := m.docker.RunContainer(ctx, dSpec); dErr == nil {
			dip, dipErr := m.docker.ContainerIP(ctx, dcid)
			if dipErr != nil || dip == "" {
				dip = duckName
			}
			if wErr := m.waitForHTTPURL(ctx, "http://"+dip+":"+FlociDuckPort+"/health", 25*time.Second); wErr == nil {
				duckCID = dcid
			} else {
				log.Printf("floci-duck recovery health check failed for session %s (%v)", sessionID, wErr)
				_ = m.docker.StopRemoveContainer(context.Background(), dcid)
			}
		} else {
			log.Printf("floci-duck recovery launch failed for session %s (%v)", sessionID, dErr)
		}
	}

	volName := ""
	if persistent {
		volName = fmt.Sprintf("aws-arena-floci-%s", sessionID)
	}
	rt := &sessionRuntime{
		sessionID:       sessionID,
		containerID:     emuCtr.ID,
		duckContainerID: duckCID,
		baseURL:         baseURL,
		defaultAccount:  acct,
		defaultRegion:   reg,
		persistent:      persistent,
		volumeName:      volName,
	}

	m.mu.Lock()
	if m.stopped[sessionID] {
		m.mu.Unlock()
		return false, fmt.Errorf("session %s stopped", sessionID)
	}
	m.containers[sessionID] = rt
	m.mu.Unlock()
	return false, nil
}

// StopSession stops and removes the Floci container, optional floci-duck sidecar,
// and persistent Floci data volume for sessionID, blocking late Ensure/Start races.
func (m *Manager) StopSession(ctx context.Context, sessionID string) error {
	m.mu.Lock()
	m.stopped[sessionID] = true
	rt := m.containers[sessionID]
	delete(m.containers, sessionID)
	m.mu.Unlock()

	// Drain any in-flight Ensure/Start for this session and prune its mutex.
	m.startingMu.Lock()
	lk := m.starting[sessionID]
	delete(m.starting, sessionID)
	m.startingMu.Unlock()
	if lk != nil {
		lk.Lock()
		lk.Unlock()
	}

	m.mu.Lock()
	if rt == nil {
		rt = m.containers[sessionID]
	}
	delete(m.containers, sessionID)
	m.mu.Unlock()

	var firstErr error
	if rt != nil {
		if rt.containerID != "" {
			if err := m.docker.StopRemoveContainer(ctx, rt.containerID); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if rt.duckContainerID != "" {
			if err := m.docker.StopRemoveContainer(ctx, rt.duckContainerID); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if rt.volumeName != "" {
			if err := m.docker.RemoveVolume(ctx, rt.volumeName); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}
