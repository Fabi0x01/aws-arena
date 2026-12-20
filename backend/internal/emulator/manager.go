package emulator

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
)

var (
	caPaths = []string{
		"/home/emulator/.aws/emulator/9297/ca.pem",
		"/home/emulator/.aws/emulator/ca.pem",
	}
	credsPaths = []string{
		"/home/emulator/.aws/emulator/9297/emulator_credentials",
		"/home/emulator/.aws/emulator/emulator_credentials",
	}
)

// Instance describes one running aws/aws-emulator container managed by AWS Arena.
type Instance struct {
	AccountID       string
	Region          string
	ContainerID     string
	BaseURL         string
	AccessKeyID     string
	SecretAccessKey string
	CAPEM           []byte
}

// Manager manages hardened aws/aws-emulator sidecar containers.
type Manager struct {
	docker     dockerctl.Client
	image      string
	network    string
	mu         sync.RWMutex
	instances  map[string]*Instance // key: sessionID|accountID|region
	stopped    map[string]bool      // stopped session IDs to block late Ensure/Start
	startingMu sync.Mutex
	starting   map[string]*sync.Mutex
}

func NewManager(d dockerctl.Client, image string) *Manager {
	return &Manager{
		docker:    d,
		image:     image,
		network:   "aws-arena-mgmt",
		instances: make(map[string]*Instance),
		stopped:   make(map[string]bool),
		starting:  make(map[string]*sync.Mutex),
	}
}

func (m *Manager) isStopped(sessionID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.stopped[sessionID]
}

func (m *Manager) keyLock(key string) *sync.Mutex {
	m.startingMu.Lock()
	defer m.startingMu.Unlock()
	l, ok := m.starting[key]
	if !ok {
		l = &sync.Mutex{}
		m.starting[key] = l
	}
	return l
}

// Ensure returns the running emulator for (sessionID, accountID, region), lazily starting
// exactly one hardened container per key even under concurrent calls.
func (m *Manager) Ensure(ctx context.Context, sessionID, accountID, region string) (*Instance, error) {
	if inst, ok := m.Get(sessionID, accountID, region); ok {
		return inst, nil
	}
	key := instanceKey(sessionID, accountID, region)
	lk := m.keyLock(key)
	lk.Lock()
	defer lk.Unlock()
	if inst, ok := m.Get(sessionID, accountID, region); ok {
		return inst, nil
	}
	return m.Start(ctx, sessionID, accountID, region)
}

func (m *Manager) SetNetwork(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.network = name
}

func instanceKey(sessionID, accountID, region string) string {
	return sessionID + "|" + accountID + "|" + region
}

// Start launches a hardened aws/aws-emulator container for (sessionID, accountID, region).
func (m *Manager) Start(ctx context.Context, sessionID, accountID, region string) (*Instance, error) {
	if m.isStopped(sessionID) {
		return nil, fmt.Errorf("session %s stopped", sessionID)
	}
	name := fmt.Sprintf("aws-arena-emu-%s-%s-%s", sessionID, accountID, region)
	spec := dockerctl.ContainerSpec{
		Name:    name,
		Image:   m.image,
		Network: m.network,
		Env: []string{
			"EMULATOR_TELEMETRY=off",
			"EMULATOR_BIND_ADDRESS=0.0.0.0",
			"HOME=/home/emulator",
		},
		Labels: map[string]string{
			"aws-arena.session": sessionID,
			"aws-arena.role":    "emulator",
			"aws-arena.account": accountID,
			"aws-arena.region":  region,
		},
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
		ReadOnly:    true,
		Tmpfs: map[string]string{
			"/home/emulator": "rw,uid=1000,gid=1000",
			"/tmp":           "rw",
		},
	}

	cid, err := m.docker.RunContainer(ctx, spec)
	if err != nil {
		return nil, fmt.Errorf("start emulator container: %w", err)
	}

	ca, creds, err := m.waitForBootstrapFiles(ctx, cid)
	if err != nil {
		_ = m.docker.StopRemoveContainer(ctx, cid)
		return nil, err
	}
	ak, sk := parseCredentialsINI(creds)
	if ak == "" || sk == "" {
		_ = m.docker.StopRemoveContainer(ctx, cid)
		return nil, fmt.Errorf("emulator credentials missing access key or secret key")
	}

	ip, err := m.docker.ContainerIP(ctx, cid)
	if err != nil || ip == "" {
		ip = name
	}

	inst := &Instance{
		AccountID:       accountID,
		Region:          region,
		ContainerID:     cid,
		BaseURL:         "https://" + ip + ":9297",
		AccessKeyID:     ak,
		SecretAccessKey: sk,
		CAPEM:           ca,
	}

	m.mu.Lock()
	if m.stopped[sessionID] {
		m.mu.Unlock()
		_ = m.docker.StopRemoveContainer(context.Background(), cid)
		return nil, fmt.Errorf("session %s stopped", sessionID)
	}
	m.instances[instanceKey(sessionID, accountID, region)] = inst
	m.mu.Unlock()
	return inst, nil
}

func (m *Manager) Get(sessionID, accountID, region string) (*Instance, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inst, ok := m.instances[instanceKey(sessionID, accountID, region)]
	return inst, ok
}

func (m *Manager) readFileAny(ctx context.Context, containerID string, paths []string) ([]byte, error) {
	var lastErr error
	for _, p := range paths {
		if b, err := m.docker.CopyFromContainer(ctx, containerID, p); err == nil && len(b) > 0 {
			return b, nil
		} else if err != nil {
			lastErr = err
		}
		// Docker /archive cannot read files inside --tmpfs mounts; fall back to exec cat.
		if stdout, stderr, code, err := m.docker.Exec(ctx, containerID, []string{"cat", p}); err == nil && code == 0 && len(stdout) > 0 {
			return []byte(stdout), nil
		} else if err != nil {
			lastErr = err
		} else if stderr != "" {
			lastErr = fmt.Errorf("cat %s (%d): %s", p, code, strings.TrimSpace(stderr))
		}
	}
	return nil, lastErr
}

func (m *Manager) waitForBootstrapFiles(ctx context.Context, containerID string) ([]byte, []byte, error) {
	deadline := time.Now().Add(20 * time.Second)
	for {
		ca, caErr := m.readFileAny(ctx, containerID, caPaths)
		creds, crErr := m.readFileAny(ctx, containerID, credsPaths)
		if caErr == nil && crErr == nil && len(ca) > 0 && len(creds) > 0 {
			return ca, creds, nil
		}
		if time.Now().After(deadline) {
			return nil, nil, fmt.Errorf("timed out waiting for emulator bootstrap files: ca=%v creds=%v", caErr, crErr)
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func parseCredentialsINI(raw []byte) (string, string) {
	var ak, sk string
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "[") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "aws_access_key_id":
			ak = strings.TrimSpace(v)
		case "aws_secret_access_key":
			sk = strings.TrimSpace(v)
		}
	}
	return ak, sk
}

// ClearStopped allows new Ensure/Start calls for sessionID after a pause or prior stop.
func (m *Manager) ClearStopped(sessionID string) {
	m.mu.Lock()
	delete(m.stopped, sessionID)
	m.mu.Unlock()
}

// PauseSession blocks new emulator launches for sessionID and pauses all tracked emulator
// containers without removing them, preserving in-memory state and tmpfs bootstrap files.
func (m *Manager) PauseSession(ctx context.Context, sessionID string) error {
	prefix := sessionID + "|"

	m.mu.Lock()
	m.stopped[sessionID] = true
	var toPause []*Instance
	for k, inst := range m.instances {
		if strings.HasPrefix(k, prefix) {
			toPause = append(toPause, inst)
			delete(m.instances, k)
		}
	}
	m.mu.Unlock()

	// Drain any in-flight Ensure calls for this session.
	m.startingMu.Lock()
	var locks []*sync.Mutex
	for k, lk := range m.starting {
		if strings.HasPrefix(k, prefix) {
			locks = append(locks, lk)
		}
	}
	m.startingMu.Unlock()
	for _, lk := range locks {
		lk.Lock()
		lk.Unlock()
	}

	m.mu.Lock()
	for k, inst := range m.instances {
		if strings.HasPrefix(k, prefix) {
			toPause = append(toPause, inst)
			delete(m.instances, k)
		}
	}
	m.mu.Unlock()

	var firstErr error
	for _, inst := range toPause {
		if err := m.docker.PauseContainer(ctx, inst.ContainerID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ResumeOrReattachSession clears the stopped guard for sessionID and reattaches to any existing
// emulator containers labeled with aws-arena.session=<sessionID> and aws-arena.role=emulator.
// Paused containers are unpaused in place; running containers are re-read; exited/dead containers
// are removed and cleanly recreated (returning recreated=true).
func (m *Manager) ResumeOrReattachSession(ctx context.Context, sessionID string) (recreated bool, err error) {
	m.ClearStopped(sessionID)

	ctrs, _, _, err := m.docker.ListResourcesByLabel(ctx, "aws-arena.session", sessionID)
	if err != nil {
		return false, err
	}
	for _, ctr := range ctrs {
		if ctr.Labels["aws-arena.role"] != "emulator" {
			continue
		}
		acct := ctr.Labels["aws-arena.account"]
		reg := ctr.Labels["aws-arena.region"]
		if acct == "" || reg == "" {
			continue
		}
		didRecreate, rErr := m.reattachContainer(ctx, sessionID, acct, reg, ctr.ID)
		if didRecreate {
			recreated = true
		}
		if rErr != nil {
			return recreated, rErr
		}
	}
	return recreated, nil
}

func (m *Manager) reattachContainer(ctx context.Context, sessionID, acct, reg, ctrID string) (recreated bool, err error) {
	key := instanceKey(sessionID, acct, reg)
	lk := m.keyLock(key)
	lk.Lock()
	defer lk.Unlock()

	if m.isStopped(sessionID) {
		return false, fmt.Errorf("session %s stopped", sessionID)
	}
	info, iErr := m.docker.InspectContainer(ctx, ctrID)
	if iErr != nil {
		if _, sErr := m.Start(ctx, sessionID, acct, reg); sErr != nil {
			return false, sErr
		}
		return true, nil
	}
	if info.Paused {
		if m.isStopped(sessionID) {
			return false, fmt.Errorf("session %s stopped", sessionID)
		}
		if uErr := m.docker.UnpauseContainer(ctx, ctrID); uErr != nil {
			return false, uErr
		}
	} else if !info.Running {
		if m.isStopped(sessionID) {
			return false, fmt.Errorf("session %s stopped", sessionID)
		}
		_ = m.docker.StopRemoveContainer(ctx, ctrID)
		if _, sErr := m.Start(ctx, sessionID, acct, reg); sErr != nil {
			return false, sErr
		}
		return true, nil
	}

	ca, creds, wErr := m.waitForBootstrapFiles(ctx, ctrID)
	if wErr != nil {
		return false, wErr
	}
	ak, sk := parseCredentialsINI(creds)
	if ak == "" || sk == "" {
		return false, fmt.Errorf("emulator credentials missing access key or secret key for %s", ctrID)
	}
	ip, ipErr := m.docker.ContainerIP(ctx, ctrID)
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
			ip = ctrID
		}
	}
	inst := &Instance{
		AccountID:       acct,
		Region:          reg,
		ContainerID:     ctrID,
		BaseURL:         "https://" + ip + ":9297",
		AccessKeyID:     ak,
		SecretAccessKey: sk,
		CAPEM:           ca,
	}
	m.mu.Lock()
	if m.stopped[sessionID] {
		m.mu.Unlock()
		return false, fmt.Errorf("session %s stopped", sessionID)
	}
	m.instances[key] = inst
	m.mu.Unlock()
	return false, nil
}

// StopSession stops and removes all emulator instances for sessionID and blocks late Ensure/Start races.
func (m *Manager) StopSession(ctx context.Context, sessionID string) error {
	prefix := sessionID + "|"

	m.mu.Lock()
	m.stopped[sessionID] = true
	var toStop []*Instance
	for k, inst := range m.instances {
		if strings.HasPrefix(k, prefix) {
			toStop = append(toStop, inst)
			delete(m.instances, k)
		}
	}
	m.mu.Unlock()

	// Drain any in-flight Ensure calls for this session and prune their mutexes.
	m.startingMu.Lock()
	var locks []*sync.Mutex
	for k, lk := range m.starting {
		if strings.HasPrefix(k, prefix) {
			locks = append(locks, lk)
			delete(m.starting, k)
		}
	}
	m.startingMu.Unlock()
	for _, lk := range locks {
		lk.Lock()
		lk.Unlock()
	}

	m.mu.Lock()
	for k, inst := range m.instances {
		if strings.HasPrefix(k, prefix) {
			toStop = append(toStop, inst)
			delete(m.instances, k)
		}
	}
	m.mu.Unlock()

	var firstErr error
	for _, inst := range toStop {
		if err := m.docker.StopRemoveContainer(ctx, inst.ContainerID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
