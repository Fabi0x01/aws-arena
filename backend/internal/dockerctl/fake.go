package dockerctl

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// FakeClient is an in-memory Client for unit tests.
type FakeClient struct {
	mu          sync.Mutex
	Containers  map[string]ContainerSpec
	Networks    map[string]FakeNetwork
	Volumes     map[string]map[string]string
	Files       map[string][]byte // key: containerID + ":" + path
	ExecFn      func(ctx context.Context, containerID string, cmd []string) (string, string, int, error)
	BridgeCIDRs []string
	Removed     []string
	Waited      []string
	WaitFn      func(ctx context.Context, idOrName string) (int, error)
	Images      map[string]bool
	Logs        map[string]string
	Running     map[string]bool
	ExitCodes   map[string]int
	PullFn      func(ctx context.Context, imageRef, registryAuthB64 string) error
	Seq         int
}

type FakeNetwork struct {
	Name       string
	Subnet     string
	Internal   bool
	Labels     map[string]string
	Containers map[string]string // containerID -> IP
}

func NewFakeClient() *FakeClient {
	return &FakeClient{
		Containers: make(map[string]ContainerSpec),
		Networks:   make(map[string]FakeNetwork),
		Volumes:    make(map[string]map[string]string),
		Files:      make(map[string][]byte),
		Images:     make(map[string]bool),
		Logs:       make(map[string]string),
		Running:    make(map[string]bool),
		ExitCodes:  make(map[string]int),
	}
}

func (f *FakeClient) RunContainer(_ context.Context, spec ContainerSpec) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Seq++
	id := spec.Name
	if id == "" {
		id = fmt.Sprintf("ctr-%d", f.Seq)
	}
	f.Containers[id] = spec
	return id, nil
}

func (f *FakeClient) StopRemoveContainer(_ context.Context, idOrName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Containers[idOrName]; ok {
		delete(f.Containers, idOrName)
		f.Removed = append(f.Removed, "container:"+idOrName)
	}
	return nil
}

func (f *FakeClient) EnsureNetwork(_ context.Context, name, subnet string, internal bool, labels map[string]string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Networks[name]; !ok {
		f.Networks[name] = FakeNetwork{
			Name:       name,
			Subnet:     subnet,
			Internal:   internal,
			Labels:     labels,
			Containers: make(map[string]string),
		}
	}
	return name, nil
}

func (f *FakeClient) RemoveNetwork(_ context.Context, idOrName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Networks[idOrName]; ok {
		delete(f.Networks, idOrName)
		f.Removed = append(f.Removed, "network:"+idOrName)
	}
	return nil
}

func (f *FakeClient) ConnectNetwork(_ context.Context, netID, containerID, ip string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.Networks[netID]
	if !ok {
		return fmt.Errorf("network not found: %s", netID)
	}
	n.Containers[containerID] = ip
	f.Networks[netID] = n
	return nil
}

func (f *FakeClient) DisconnectNetwork(_ context.Context, netID, containerID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n, ok := f.Networks[netID]; ok {
		delete(n.Containers, containerID)
		f.Networks[netID] = n
	}
	return nil
}

func (f *FakeClient) EnsureVolume(_ context.Context, name string, labels map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Volumes[name] = labels
	return nil
}

func (f *FakeClient) RemoveVolume(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Volumes[name]; ok {
		delete(f.Volumes, name)
		f.Removed = append(f.Removed, "volume:"+name)
	}
	return nil
}

func (f *FakeClient) Exec(ctx context.Context, containerID string, cmd []string) (string, string, int, error) {
	if f.ExecFn != nil {
		return f.ExecFn(ctx, containerID, cmd)
	}
	return "", "", 0, nil
}

func (f *FakeClient) ListByLabel(_ context.Context, key, val string) ([]string, []string, []string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	match := func(labels map[string]string) bool {
		v, ok := labels[key]
		if !ok {
			return false
		}
		return val == "" || v == val
	}
	var ctrs, nets, vols []string
	for id, spec := range f.Containers {
		if match(spec.Labels) {
			ctrs = append(ctrs, id)
		}
	}
	for id, n := range f.Networks {
		if match(n.Labels) {
			nets = append(nets, id)
		}
	}
	for id, labels := range f.Volumes {
		if match(labels) {
			vols = append(vols, id)
		}
	}
	return ctrs, nets, vols, nil
}

func (f *FakeClient) HostBridgeCIDRs(_ context.Context) ([]string, error) {
	return append([]string(nil), f.BridgeCIDRs...), nil
}

func (f *FakeClient) ContainerPID(_ context.Context, idOrName string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Containers[idOrName]; !ok {
		return 0, fmt.Errorf("container not found: %s", idOrName)
	}
	return 1234, nil
}

func (f *FakeClient) CopyFromContainer(_ context.Context, idOrName, path string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if b, ok := f.Files[idOrName+":"+path]; ok {
		return append([]byte(nil), b...), nil
	}
	// Match any suffix for convenience in tests using generated names.
	for k, b := range f.Files {
		if strings.HasSuffix(k, ":"+path) {
			return append([]byte(nil), b...), nil
		}
	}
	return nil, fmt.Errorf("file not found: %s:%s", idOrName, path)
}

func (f *FakeClient) CopyToContainer(_ context.Context, idOrName, dstDir string, tarStream []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Files[idOrName+":"+dstDir] = append([]byte(nil), tarStream...)
	return nil
}

func (f *FakeClient) ContainerIP(_ context.Context, idOrName string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if spec, ok := f.Containers[idOrName]; ok && spec.IP != "" {
		return spec.IP, nil
	}
	return "172.20.0.10", nil
}

func (f *FakeClient) WaitContainer(ctx context.Context, idOrName string) (int, error) {
	f.mu.Lock()
	f.Waited = append(f.Waited, idOrName)
	fn := f.WaitFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, idOrName)
	}
	return 0, nil
}

func (f *FakeClient) PullImage(ctx context.Context, imageRef, registryAuthB64 string) error {
	f.mu.Lock()
	fn := f.PullFn
	f.mu.Unlock()
	if fn != nil {
		if err := fn(ctx, imageRef, registryAuthB64); err != nil {
			return err
		}
	}
	f.mu.Lock()
	if f.Images == nil {
		f.Images = make(map[string]bool)
	}
	f.Images[imageRef] = true
	f.mu.Unlock()
	return nil
}

func (f *FakeClient) ImageExists(_ context.Context, imageRef string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Images[imageRef]
}

func (f *FakeClient) ContainerLogs(_ context.Context, idOrName string, _ int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Logs[idOrName], nil
}

func (f *FakeClient) ContainerRunning(_ context.Context, idOrName string) (bool, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, exists := f.Containers[idOrName]; !exists {
		return false, -1, nil
	}
	if r, ok := f.Running[idOrName]; ok {
		return r, f.ExitCodes[idOrName], nil
	}
	return true, 0, nil
}
