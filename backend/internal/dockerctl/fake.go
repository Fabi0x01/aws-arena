package dockerctl

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
)

// FakeInteractiveExec records an ExecInteractive invocation on FakeClient.
type FakeInteractiveExec struct {
	ContainerID string
	Cmd         []string
	Env         []string
	Rows        int
	Cols        int
	ExecID      string
}

// FakeResize records a ResizeExec / PTYSession.Resize invocation.
type FakeResize struct {
	ExecID string
	Rows   int
	Cols   int
}

type condBuffer struct {
	mu     sync.Mutex
	cond   *sync.Cond
	buf    bytes.Buffer
	closed bool
}

func newCondBuffer() *condBuffer {
	cb := &condBuffer{}
	cb.cond = sync.NewCond(&cb.mu)
	return cb
}

func (b *condBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0, io.ErrClosedPipe
	}
	n, err := b.buf.Write(p)
	b.cond.Broadcast()
	return n, err
}

func (b *condBuffer) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for b.buf.Len() == 0 && !b.closed {
		b.cond.Wait()
	}
	if b.buf.Len() > 0 {
		return b.buf.Read(p)
	}
	return 0, io.EOF
}

func (b *condBuffer) Close() {
	b.mu.Lock()
	b.closed = true
	b.cond.Broadcast()
	b.mu.Unlock()
}

// FakePTYSession is an in-memory, race-free PTYSession for unit tests.
type FakePTYSession struct {
	id        string
	in        *condBuffer
	out       *condBuffer
	done      chan struct{}
	closeOnce sync.Once

	mu       sync.Mutex
	client   *FakeClient
	exitCode int
	resizes  []FakeResize
}

// NewFakePTYSession constructs an in-memory FakePTYSession.
func NewFakePTYSession(id string) *FakePTYSession {
	return &FakePTYSession{
		id:   id,
		in:   newCondBuffer(),
		out:  newCondBuffer(),
		done: make(chan struct{}),
	}
}

func (s *FakePTYSession) ID() string { return s.id }

func (s *FakePTYSession) Read(p []byte) (int, error)  { return s.out.Read(p) }
func (s *FakePTYSession) Write(p []byte) (int, error) { return s.in.Write(p) }

// ReadInput reads bytes written by the PTY client (simulating shell stdin).
func (s *FakePTYSession) ReadInput(p []byte) (int, error) { return s.in.Read(p) }

// WriteOutput writes bytes to be read by the PTY client (simulating shell stdout).
func (s *FakePTYSession) WriteOutput(p []byte) (int, error) { return s.out.Write(p) }

func (s *FakePTYSession) Resize(_ context.Context, rows, cols int) error {
	if rows < 1 {
		rows = 1
	}
	if cols < 1 {
		cols = 1
	}
	rec := FakeResize{ExecID: s.id, Rows: rows, Cols: cols}
	s.mu.Lock()
	s.resizes = append(s.resizes, rec)
	cli := s.client
	s.mu.Unlock()
	if cli != nil {
		cli.mu.Lock()
		cli.Resizes = append(cli.Resizes, rec)
		cli.mu.Unlock()
	}
	return nil
}

// Resizes returns a snapshot of resize events recorded on this session.
func (s *FakePTYSession) Resizes() []FakeResize {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]FakeResize(nil), s.resizes...)
}

// Exit sets the exit code and closes the session.
func (s *FakePTYSession) Exit(code int) {
	s.mu.Lock()
	s.exitCode = code
	s.mu.Unlock()
	_ = s.Close()
}

func (s *FakePTYSession) Wait(ctx context.Context) (int, error) {
	select {
	case <-s.done:
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.exitCode, nil
	case <-ctx.Done():
		return -1, ctx.Err()
	}
}

func (s *FakePTYSession) Close() error {
	s.closeOnce.Do(func() {
		s.in.Close()
		s.out.Close()
		close(s.done)
	})
	return nil
}

// FakeCommit records a CommitContainer call on FakeClient.
type FakeCommit struct {
	Container string
	RepoTag   string
	Labels    map[string]string
	ImageID   string
}

// FakeVolumeCopy records a CopyVolume call on FakeClient.
type FakeVolumeCopy struct {
	SessionID   string
	SrcVol      string
	DstVol      string
	HelperImage string
}

// FakeClient is an in-memory Client for unit tests.
type FakeClient struct {
	mu                sync.Mutex
	Containers        map[string]ContainerSpec
	Networks          map[string]FakeNetwork
	Volumes           map[string]map[string]string
	Files             map[string][]byte // key: containerID + ":" + path
	ExecFn            func(ctx context.Context, containerID string, cmd []string) (string, string, int, error)
	ExecInteractiveFn func(ctx context.Context, containerID string, cmd, env []string, rows, cols int) (PTYSession, error)
	InteractiveExecs  []FakeInteractiveExec
	Resizes           []FakeResize
	BridgeCIDRs       []string
	Removed           []string
	Stopped           []string
	Started           []string
	Restarted         []string
	PausedCalls       []string
	UnpausedCalls     []string
	Commits           []FakeCommit
	RemovedImages     []string
	VolumeCopies      []FakeVolumeCopy
	CopyVolumeFn      func(ctx context.Context, sessionID, srcVol, dstVol, helperImage string) error
	Waited            []string
	WaitFn            func(ctx context.Context, idOrName string) (int, error)
	Images            map[string]bool
	ImageLabels       map[string]map[string]string
	Logs              map[string]string
	Running           map[string]bool
	Paused            map[string]bool
	ExitCodes         map[string]int
	PullFn            func(ctx context.Context, imageRef, registryAuthB64 string) error
	Seq               int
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
		Containers:  make(map[string]ContainerSpec),
		Networks:    make(map[string]FakeNetwork),
		Volumes:     make(map[string]map[string]string),
		Files:       make(map[string][]byte),
		Images:      make(map[string]bool),
		ImageLabels: make(map[string]map[string]string),
		Logs:        make(map[string]string),
		Running:     make(map[string]bool),
		Paused:      make(map[string]bool),
		ExitCodes:   make(map[string]int),
	}
}

// IsFakeClient marks FakeClient (and wrappers embedding it) so emulator.Manager
// skips real network health polling unless a custom HealthCheck hook is set.
func (f *FakeClient) IsFakeClient() bool { return true }

func (f *FakeClient) RunContainer(_ context.Context, spec ContainerSpec) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Seq++
	id := spec.Name
	if id == "" {
		id = fmt.Sprintf("ctr-%d", f.Seq)
	}
	if spec.Entrypoint != nil {
		spec.Entrypoint = append([]string(nil), spec.Entrypoint...)
	}
	f.Containers[id] = spec
	f.Running[id] = true
	return id, nil
}

func (f *FakeClient) StopContainer(_ context.Context, idOrName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Containers[idOrName]; ok {
		f.Running[idOrName] = false
		f.Stopped = append(f.Stopped, idOrName)
	}
	return nil
}

func (f *FakeClient) StartContainer(_ context.Context, idOrName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Containers[idOrName]; !ok {
		return fmt.Errorf("container not found (404): %s", idOrName)
	}
	f.Running[idOrName] = true
	f.Started = append(f.Started, idOrName)
	return nil
}

func (f *FakeClient) RestartContainer(_ context.Context, idOrName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Containers[idOrName]; !ok {
		return fmt.Errorf("container not found (404): %s", idOrName)
	}
	f.Running[idOrName] = true
	if f.Paused != nil {
		delete(f.Paused, idOrName)
	}
	f.Restarted = append(f.Restarted, idOrName)
	return nil
}

func (f *FakeClient) PauseContainer(_ context.Context, idOrName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Containers[idOrName]; !ok {
		return nil
	}
	running := true
	if r, has := f.Running[idOrName]; has {
		running = r
	}
	if !running {
		return fmt.Errorf("container %s is not running", idOrName)
	}
	if f.Paused == nil {
		f.Paused = make(map[string]bool)
	}
	f.Paused[idOrName] = true
	f.PausedCalls = append(f.PausedCalls, idOrName)
	return nil
}

func (f *FakeClient) UnpauseContainer(_ context.Context, idOrName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Containers[idOrName]; !ok {
		return fmt.Errorf("container not found (404): %s", idOrName)
	}
	if f.Paused != nil {
		delete(f.Paused, idOrName)
	}
	f.UnpausedCalls = append(f.UnpausedCalls, idOrName)
	return nil
}

func (f *FakeClient) InspectContainer(_ context.Context, idOrName string) (*ContainerInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	spec, ok := f.Containers[idOrName]
	if !ok {
		return nil, fmt.Errorf("container not found (404): %s", idOrName)
	}
	running := true
	if r, has := f.Running[idOrName]; has {
		running = r
	}
	paused := false
	if f.Paused != nil {
		paused = f.Paused[idOrName]
	}
	nets := make(map[string]string)
	if spec.Network != "" {
		nets[spec.Network] = spec.IP
	}
	for netName, n := range f.Networks {
		if ip, connected := n.Containers[idOrName]; connected {
			nets[netName] = ip
		}
	}
	return &ContainerInfo{
		ID:       idOrName,
		Name:     spec.Name,
		Image:    spec.Image,
		Running:  running,
		Paused:   paused,
		ExitCode: f.ExitCodes[idOrName],
		Labels:   cloneLabels(spec.Labels),
		Env:      append([]string(nil), spec.Env...),
		Networks: nets,
	}, nil
}

func (f *FakeClient) ListResourcesByLabel(_ context.Context, key, val string) ([]LabeledResource, []LabeledResource, []LabeledResource, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	match := func(labels map[string]string) bool {
		v, ok := labels[key]
		if !ok {
			return false
		}
		return val == "" || v == val
	}
	var ctrs, nets, vols []LabeledResource
	for id, spec := range f.Containers {
		if match(spec.Labels) {
			ctrs = append(ctrs, LabeledResource{ID: id, Labels: cloneLabels(spec.Labels)})
		}
	}
	for id, n := range f.Networks {
		if match(n.Labels) {
			nets = append(nets, LabeledResource{ID: id, Labels: cloneLabels(n.Labels)})
		}
	}
	for id, labels := range f.Volumes {
		if match(labels) {
			vols = append(vols, LabeledResource{ID: id, Labels: cloneLabels(labels)})
		}
	}
	return ctrs, nets, vols, nil
}

func (f *FakeClient) ListImagesByLabelWithLabels(_ context.Context, key, val string) ([]LabeledResource, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []LabeledResource
	for id, labels := range f.ImageLabels {
		v, ok := labels[key]
		if !ok {
			continue
		}
		if val == "" || v == val {
			out = append(out, LabeledResource{ID: id, Labels: cloneLabels(labels)})
		}
	}
	return out, nil
}

func (f *FakeClient) InspectNetworkSubnet(_ context.Context, nameOrID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n, ok := f.Networks[nameOrID]; ok {
		return n.Subnet, nil
	}
	return "", nil
}

func (f *FakeClient) StopRemoveContainer(_ context.Context, idOrName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Containers[idOrName]; ok {
		delete(f.Containers, idOrName)
		delete(f.Running, idOrName)
		if f.Paused != nil {
			delete(f.Paused, idOrName)
		}
		f.Removed = append(f.Removed, "container:"+idOrName)
	}
	return nil
}

func (f *FakeClient) CommitContainer(_ context.Context, idOrName, repoTag string, labels map[string]string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Containers[idOrName]; !ok {
		return "", fmt.Errorf("container not found (404): %s", idOrName)
	}
	f.Seq++
	imgID := repoTag
	if imgID == "" {
		imgID = fmt.Sprintf("sha256:fake-%d", f.Seq)
	}
	if f.Images == nil {
		f.Images = make(map[string]bool)
	}
	if f.ImageLabels == nil {
		f.ImageLabels = make(map[string]map[string]string)
	}
	lblCopy := make(map[string]string, len(labels))
	for k, v := range labels {
		lblCopy[k] = v
	}
	f.Images[imgID] = true
	f.ImageLabels[imgID] = lblCopy
	f.Commits = append(f.Commits, FakeCommit{
		Container: idOrName,
		RepoTag:   repoTag,
		Labels:    lblCopy,
		ImageID:   imgID,
	})
	return imgID, nil
}

func (f *FakeClient) RemoveImage(_ context.Context, idOrTag string, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Images[idOrTag] || f.ImageLabels[idOrTag] != nil {
		delete(f.Images, idOrTag)
		delete(f.ImageLabels, idOrTag)
		f.RemovedImages = append(f.RemovedImages, idOrTag)
	}
	return nil
}

func (f *FakeClient) ListImagesByLabel(_ context.Context, key, val string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for id, labels := range f.ImageLabels {
		v, ok := labels[key]
		if !ok {
			continue
		}
		if val == "" || v == val {
			out = append(out, id)
		}
	}
	return out, nil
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
	if _, exists := f.Volumes[name]; !exists {
		cp := make(map[string]string, len(labels))
		for k, v := range labels {
			cp[k] = v
		}
		f.Volumes[name] = cp
	}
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

func (f *FakeClient) CopyVolume(ctx context.Context, sessionID, srcVol, dstVol, helperImage string) error {
	if helperImage == "" {
		helperImage = DefaultCopyHelperImage
	}
	f.mu.Lock()
	fn := f.CopyVolumeFn
	f.mu.Unlock()
	if fn != nil {
		if err := fn(ctx, sessionID, srcVol, dstVol, helperImage); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, exists := f.Volumes[dstVol]; !exists {
		f.Volumes[dstVol] = map[string]string{"aws-arena.session": sessionID}
	}
	f.VolumeCopies = append(f.VolumeCopies, FakeVolumeCopy{
		SessionID:   sessionID,
		SrcVol:      srcVol,
		DstVol:      dstVol,
		HelperImage: helperImage,
	})
	return nil
}

func (f *FakeClient) Exec(ctx context.Context, containerID string, cmd []string) (string, string, int, error) {
	if f.ExecFn != nil {
		return f.ExecFn(ctx, containerID, cmd)
	}
	return "", "", 0, nil
}

func (f *FakeClient) ExecInteractive(ctx context.Context, containerID string, cmd, env []string, rows, cols int) (PTYSession, error) {
	f.mu.Lock()
	f.Seq++
	execID := fmt.Sprintf("exec-%d", f.Seq)
	fn := f.ExecInteractiveFn
	rec := FakeInteractiveExec{
		ContainerID: containerID,
		Cmd:         append([]string(nil), cmd...),
		Env:         append([]string(nil), env...),
		Rows:        rows,
		Cols:        cols,
		ExecID:      execID,
	}
	f.InteractiveExecs = append(f.InteractiveExecs, rec)
	f.mu.Unlock()

	if fn != nil {
		sess, err := fn(ctx, containerID, cmd, env, rows, cols)
		if err != nil {
			return nil, err
		}
		if fs, ok := sess.(*FakePTYSession); ok {
			fs.mu.Lock()
			if fs.client == nil {
				fs.client = f
			}
			fs.mu.Unlock()
		}
		return sess, nil
	}
	sess := NewFakePTYSession(execID)
	sess.client = f
	return sess, nil
}

func (f *FakeClient) ResizeExec(_ context.Context, execID string, rows, cols int) error {
	if rows < 1 {
		rows = 1
	}
	if cols < 1 {
		cols = 1
	}
	f.mu.Lock()
	f.Resizes = append(f.Resizes, FakeResize{ExecID: execID, Rows: rows, Cols: cols})
	f.mu.Unlock()
	return nil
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
