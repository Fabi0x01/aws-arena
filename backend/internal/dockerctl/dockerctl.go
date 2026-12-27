package dockerctl

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"sort"
	"strings"
)

// ContainerSpec describes a container launched by AWS Arena.
type ContainerSpec struct {
	Name         string
	Image        string
	Entrypoint   []string
	Cmd          []string
	Env          []string
	Labels       map[string]string
	Network      string
	NetworkMode  string
	IP           string
	DNS          []string
	CapDrop      []string
	CapAdd       []string
	SecurityOpt  []string
	ReadOnly     bool
	Tmpfs        map[string]string
	Binds        []string
	CPUs         float64
	MemoryBytes  int64
	PidsLimit    int64
	ExtraHosts   []string
	Sysctls      map[string]string
	PortBindings map[string]string // containerPort (e.g. "5432/tcp") -> hostAddr ("127.0.0.1:15432")
}

// ContainerInfo describes runtime state and metadata returned by InspectContainer.
type ContainerInfo struct {
	ID       string
	Name     string
	Image    string
	Running  bool
	Paused   bool
	ExitCode int
	Labels   map[string]string
	Env      []string
	Networks map[string]string // network name -> IPv4 address
}

// LabeledResource pairs a Docker resource ID/name with its labels.
type LabeledResource struct {
	ID     string
	Labels map[string]string
}

// Client abstracts Docker Engine operations for testability.
type Client interface {
	RunContainer(ctx context.Context, spec ContainerSpec) (string, error)
	StopContainer(ctx context.Context, idOrName string) error
	StartContainer(ctx context.Context, idOrName string) error
	RestartContainer(ctx context.Context, idOrName string) error
	PauseContainer(ctx context.Context, idOrName string) error
	UnpauseContainer(ctx context.Context, idOrName string) error
	InspectContainer(ctx context.Context, idOrName string) (*ContainerInfo, error)
	StopRemoveContainer(ctx context.Context, idOrName string) error
	CommitContainer(ctx context.Context, idOrName, repoTag string, labels map[string]string) (string, error)
	RemoveImage(ctx context.Context, idOrTag string, force bool) error
	ListImagesByLabel(ctx context.Context, key, val string) ([]string, error)
	ListImagesByLabelWithLabels(ctx context.Context, key, val string) ([]LabeledResource, error)
	EnsureNetwork(ctx context.Context, name, subnet string, internal bool, labels map[string]string) (string, error)
	InspectNetworkSubnet(ctx context.Context, nameOrID string) (string, error)
	RemoveNetwork(ctx context.Context, idOrName string) error
	ConnectNetwork(ctx context.Context, netID, containerID, ip string) error
	DisconnectNetwork(ctx context.Context, netID, containerID string) error
	EnsureVolume(ctx context.Context, name string, labels map[string]string) error
	RemoveVolume(ctx context.Context, name string) error
	CopyVolume(ctx context.Context, sessionID, srcVol, dstVol, helperImage string) error
	Exec(ctx context.Context, containerID string, cmd []string) (stdout, stderr string, code int, err error)
	ExecInteractive(ctx context.Context, containerID string, cmd, env []string, rows, cols int) (PTYSession, error)
	ResizeExec(ctx context.Context, execID string, rows, cols int) error
	ListByLabel(ctx context.Context, key, val string) (containers, networks, volumes []string, err error)
	ListResourcesByLabel(ctx context.Context, key, val string) (containers, networks, volumes []LabeledResource, err error)
	HostBridgeCIDRs(ctx context.Context) ([]string, error)
	ContainerPID(ctx context.Context, idOrName string) (int, error)
	CopyFromContainer(ctx context.Context, idOrName, path string) ([]byte, error)
	CopyToContainer(ctx context.Context, idOrName, dstDir string, tarStream []byte) error
	ContainerIP(ctx context.Context, idOrName string) (string, error)
	WaitContainer(ctx context.Context, idOrName string) (int, error)
	PullImage(ctx context.Context, imageRef string, registryAuthB64 string) error
	ImageExists(ctx context.Context, imageRef string) bool
	ContainerLogs(ctx context.Context, idOrName string, tail int) (string, error)
	ContainerRunning(ctx context.Context, idOrName string) (running bool, exitCode int, err error)
}

// MobyClient talks to the Docker Engine API over /var/run/docker.sock.
type MobyClient struct {
	socket string
	http   *http.Client
}

// NewMobyClient connects to DOCKER_HOST (unix://...) or /var/run/docker.sock.
func NewMobyClient() (*MobyClient, error) {
	sock := "/var/run/docker.sock"
	if dh := strings.TrimSpace(os.Getenv("DOCKER_HOST")); dh != "" {
		if !strings.HasPrefix(dh, "unix://") {
			return nil, fmt.Errorf("unsupported DOCKER_HOST %q: only unix:// sockets are supported", dh)
		}
		sock = strings.TrimPrefix(dh, "unix://")
		if sock == "" {
			return nil, fmt.Errorf("invalid DOCKER_HOST %q: empty unix socket path", dh)
		}
	}
	dialer := &net.Dialer{}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", sock)
		},
	}
	return &MobyClient{
		socket: sock,
		http:   &http.Client{Transport: tr},
	}, nil
}

func (c *MobyClient) doJSON(ctx context.Context, method, path string, body any, out any) (int, []byte, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, r)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if out != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, raw, err
		}
	}
	return resp.StatusCode, raw, nil
}

func (c *MobyClient) RunContainer(ctx context.Context, spec ContainerSpec) (string, error) {
	hostCfg := map[string]any{
		"CapDrop":        spec.CapDrop,
		"CapAdd":         spec.CapAdd,
		"SecurityOpt":    spec.SecurityOpt,
		"ReadonlyRootfs": spec.ReadOnly,
		"Tmpfs":          spec.Tmpfs,
		"Binds":          spec.Binds,
		"ExtraHosts":     spec.ExtraHosts,
	}
	if spec.NetworkMode != "" {
		hostCfg["NetworkMode"] = spec.NetworkMode
	}
	if len(spec.DNS) > 0 {
		hostCfg["Dns"] = spec.DNS
	}
	if len(spec.Sysctls) > 0 {
		hostCfg["Sysctls"] = spec.Sysctls
	}
	if spec.CPUs > 0 {
		hostCfg["NanoCpus"] = int64(spec.CPUs * 1e9)
	}
	if spec.MemoryBytes > 0 {
		hostCfg["Memory"] = spec.MemoryBytes
	}
	if spec.PidsLimit > 0 {
		hostCfg["PidsLimit"] = spec.PidsLimit
	}
	var exposed map[string]struct{}
	if len(spec.PortBindings) > 0 {
		pb := make(map[string][]map[string]string, len(spec.PortBindings))
		exposed = make(map[string]struct{}, len(spec.PortBindings))
		for cPort, hSpec := range spec.PortBindings {
			exposed[cPort] = struct{}{}
			hostIP, hostPort, ok := strings.Cut(hSpec, ":")
			if !ok {
				hostIP, hostPort = "127.0.0.1", hSpec
			}
			pb[cPort] = []map[string]string{{"HostIp": hostIP, "HostPort": hostPort}}
		}
		hostCfg["PortBindings"] = pb
	}

	payload := map[string]any{
		"Image":      spec.Image,
		"Cmd":        spec.Cmd,
		"Env":        spec.Env,
		"Labels":     spec.Labels,
		"HostConfig": hostCfg,
	}
	if len(spec.Entrypoint) > 0 {
		payload["Entrypoint"] = spec.Entrypoint
	}
	if len(exposed) > 0 {
		payload["ExposedPorts"] = exposed
	}
	if spec.Network != "" && spec.NetworkMode == "" {
		epCfg := map[string]any{}
		if spec.IP != "" {
			epCfg["IPAMConfig"] = map[string]any{"IPv4Address": spec.IP}
		}
		payload["NetworkingConfig"] = map[string]any{
			"EndpointsConfig": map[string]any{
				spec.Network: epCfg,
			},
		}
	}

	path := "/containers/create"
	if spec.Name != "" {
		path += "?name=" + url.QueryEscape(spec.Name)
	}
	var created struct {
		ID string `json:"Id"`
	}
	code, raw, err := c.doJSON(ctx, http.MethodPost, path, payload, &created)
	if err != nil {
		return "", fmt.Errorf("create container: %w", err)
	}
	if code < 200 || code >= 300 {
		return "", fmt.Errorf("create container (%d): %s", code, string(raw))
	}

	code, raw, err = c.doJSON(ctx, http.MethodPost, "/containers/"+created.ID+"/start", nil, nil)
	if err != nil {
		return "", fmt.Errorf("start container: %w", err)
	}
	if code < 200 || code >= 300 {
		_, _, _ = c.doJSON(ctx, http.MethodDelete, "/containers/"+created.ID+"?force=true", nil, nil)
		return "", fmt.Errorf("start container (%d): %s", code, string(raw))
	}
	return created.ID, nil
}

func (c *MobyClient) StopRemoveContainer(ctx context.Context, idOrName string) error {
	_, _, _ = c.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(idOrName)+"/stop?t=2", nil, nil)
	code, raw, err := c.doJSON(ctx, http.MethodDelete, "/containers/"+url.PathEscape(idOrName)+"?force=true&v=true", nil, nil)
	if err != nil {
		return err
	}
	if code == http.StatusNotFound || (code >= 200 && code < 300) {
		return nil
	}
	return fmt.Errorf("remove container %s (%d): %s", idOrName, code, string(raw))
}

func subnetBridgeGateway(cidr string) string {
	p, err := netip.ParsePrefix(cidr)
	if err != nil || !p.Addr().Is4() || p.Bits() < 1 || p.Bits() > 30 {
		return ""
	}
	masked := p.Masked().Addr().As4()
	hostBits := uint32(32 - p.Bits())
	base := uint32(masked[0])<<24 | uint32(masked[1])<<16 | uint32(masked[2])<<8 | uint32(masked[3])
	gw := base | ((uint32(1) << hostBits) - 2) // highest usable host IP (broadcast - 1), avoids .1 router & .2 DNS
	return netip.AddrFrom4([4]byte{byte(gw >> 24), byte(gw >> 16), byte(gw >> 8), byte(gw)}).String()
}

func (c *MobyClient) EnsureNetwork(ctx context.Context, name, subnet string, internal bool, labels map[string]string) (string, error) {
	var existing struct {
		ID string `json:"Id"`
	}
	if code, _, err := c.doJSON(ctx, http.MethodGet, "/networks/"+url.PathEscape(name), nil, &existing); err == nil && code == http.StatusOK {
		return existing.ID, nil
	}
	payload := map[string]any{
		"Name":     name,
		"Driver":   "bridge",
		"Internal": internal,
		"Labels":   labels,
	}
	if subnet != "" {
		cfg := map[string]any{"Subnet": subnet}
		if gw := subnetBridgeGateway(subnet); gw != "" {
			cfg["Gateway"] = gw
		}
		payload["IPAM"] = map[string]any{
			"Config": []map[string]any{cfg},
		}
	}
	var created struct {
		ID string `json:"Id"`
	}
	code, raw, err := c.doJSON(ctx, http.MethodPost, "/networks/create", payload, &created)
	if err != nil {
		return "", err
	}
	if code < 200 || code >= 300 {
		return "", fmt.Errorf("create network %s (%d): %s", name, code, string(raw))
	}
	return created.ID, nil
}

func (c *MobyClient) RemoveNetwork(ctx context.Context, idOrName string) error {
	code, raw, err := c.doJSON(ctx, http.MethodDelete, "/networks/"+url.PathEscape(idOrName), nil, nil)
	if err != nil {
		return err
	}
	if code == http.StatusNotFound || (code >= 200 && code < 300) {
		return nil
	}
	return fmt.Errorf("remove network %s (%d): %s", idOrName, code, string(raw))
}

func (c *MobyClient) ConnectNetwork(ctx context.Context, netID, containerID, ip string) error {
	ep := map[string]any{}
	if ip != "" {
		ep["IPAMConfig"] = map[string]any{"IPv4Address": ip}
	}
	payload := map[string]any{
		"Container":      containerID,
		"EndpointConfig": ep,
	}
	code, raw, err := c.doJSON(ctx, http.MethodPost, "/networks/"+url.PathEscape(netID)+"/connect", payload, nil)
	if err != nil {
		return err
	}
	if code >= 200 && code < 300 || strings.Contains(string(raw), "already exists") {
		return nil
	}
	return fmt.Errorf("connect network (%d): %s", code, string(raw))
}

func (c *MobyClient) DisconnectNetwork(ctx context.Context, netID, containerID string) error {
	payload := map[string]any{"Container": containerID, "Force": true}
	code, raw, err := c.doJSON(ctx, http.MethodPost, "/networks/"+url.PathEscape(netID)+"/disconnect", payload, nil)
	if err != nil {
		return err
	}
	if code == http.StatusNotFound || (code >= 200 && code < 300) {
		return nil
	}
	return fmt.Errorf("disconnect network (%d): %s", code, string(raw))
}

func (c *MobyClient) EnsureVolume(ctx context.Context, name string, labels map[string]string) error {
	payload := map[string]any{"Name": name, "Labels": labels}
	code, raw, err := c.doJSON(ctx, http.MethodPost, "/volumes/create", payload, nil)
	if err != nil {
		return err
	}
	if code < 200 || code >= 300 {
		return fmt.Errorf("create volume %s (%d): %s", name, code, string(raw))
	}
	return nil
}

func (c *MobyClient) RemoveVolume(ctx context.Context, name string) error {
	code, raw, err := c.doJSON(ctx, http.MethodDelete, "/volumes/"+url.PathEscape(name)+"?force=true", nil, nil)
	if err != nil {
		return err
	}
	if code == http.StatusNotFound || (code >= 200 && code < 300) {
		return nil
	}
	return fmt.Errorf("remove volume %s (%d): %s", name, code, string(raw))
}

func (c *MobyClient) Exec(ctx context.Context, containerID string, cmd []string) (string, string, int, error) {
	payload := map[string]any{
		"AttachStdout": true,
		"AttachStderr": true,
		"Cmd":          cmd,
	}
	var created struct {
		ID string `json:"Id"`
	}
	code, raw, err := c.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(containerID)+"/exec", payload, &created)
	if err != nil {
		return "", "", -1, err
	}
	if code < 200 || code >= 300 {
		return "", "", -1, fmt.Errorf("exec create (%d): %s", code, string(raw))
	}
	code, stream, err := c.doJSON(ctx, http.MethodPost, "/exec/"+created.ID+"/start", map[string]any{"Detach": false, "Tty": false}, nil)
	if err != nil {
		return "", "", -1, err
	}
	if code < 200 || code >= 300 {
		return "", "", -1, fmt.Errorf("exec start (%d): %s", code, string(stream))
	}
	stdout, stderr := demuxDockerStream(stream)
	var inspect struct {
		ExitCode int `json:"ExitCode"`
	}
	code, raw, err = c.doJSON(ctx, http.MethodGet, "/exec/"+created.ID+"/json", nil, &inspect)
	if err != nil {
		return stdout, stderr, -1, err
	}
	if code < 200 || code >= 300 {
		return stdout, stderr, -1, fmt.Errorf("exec inspect (%d): %s", code, string(raw))
	}
	return stdout, stderr, inspect.ExitCode, nil
}

func demuxDockerStream(raw []byte) (string, string) {
	var outBuf, errBuf bytes.Buffer
	i := 0
	for i+8 <= len(raw) {
		streamType := raw[i]
		size := int(raw[i+4])<<24 | int(raw[i+5])<<16 | int(raw[i+6])<<8 | int(raw[i+7])
		i += 8
		if i+size > len(raw) {
			break
		}
		switch streamType {
		case 1:
			outBuf.Write(raw[i : i+size])
		case 2:
			errBuf.Write(raw[i : i+size])
		}
		i += size
	}
	if outBuf.Len() == 0 && errBuf.Len() == 0 && len(raw) > 0 {
		return string(raw), ""
	}
	return outBuf.String(), errBuf.String()
}

func (c *MobyClient) ListByLabel(ctx context.Context, key, val string) ([]string, []string, []string, error) {
	labelExpr := key
	if val != "" {
		labelExpr = key + "=" + val
	}
	filters, _ := json.Marshal(map[string][]string{"label": {labelExpr}})
	q := "?all=true&filters=" + url.QueryEscape(string(filters))

	var ctrs []struct {
		ID string `json:"Id"`
	}
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/containers/json"+q, nil, &ctrs); err != nil {
		return nil, nil, nil, err
	}
	cids := make([]string, 0, len(ctrs))
	for _, x := range ctrs {
		cids = append(cids, x.ID)
	}

	var nets []struct {
		ID string `json:"Id"`
	}
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/networks?filters="+url.QueryEscape(string(filters)), nil, &nets); err != nil {
		return nil, nil, nil, err
	}
	nids := make([]string, 0, len(nets))
	for _, x := range nets {
		nids = append(nids, x.ID)
	}

	var vols struct {
		Volumes []struct {
			Name string `json:"Name"`
		} `json:"Volumes"`
	}
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/volumes?filters="+url.QueryEscape(string(filters)), nil, &vols); err != nil {
		return nil, nil, nil, err
	}
	vnames := make([]string, 0, len(vols.Volumes))
	for _, x := range vols.Volumes {
		vnames = append(vnames, x.Name)
	}
	return cids, nids, vnames, nil
}

func (c *MobyClient) HostBridgeCIDRs(ctx context.Context) ([]string, error) {
	var nets []struct {
		Labels map[string]string `json:"Labels"`
		IPAM   struct {
			Config []struct {
				Subnet string `json:"Subnet"`
			} `json:"Config"`
		} `json:"IPAM"`
	}
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/networks", nil, &nets); err != nil {
		return nil, err
	}
	var cidrs []string
	for _, n := range nets {
		if _, isSession := n.Labels["aws-arena.session"]; isSession {
			continue
		}
		for _, cfg := range n.IPAM.Config {
			if cfg.Subnet != "" {
				cidrs = append(cidrs, cfg.Subnet)
			}
		}
	}
	return cidrs, nil
}

func (c *MobyClient) ContainerPID(ctx context.Context, idOrName string) (int, error) {
	var info struct {
		State struct {
			Pid int `json:"Pid"`
		} `json:"State"`
	}
	code, raw, err := c.doJSON(ctx, http.MethodGet, "/containers/"+url.PathEscape(idOrName)+"/json", nil, &info)
	if err != nil {
		return 0, err
	}
	if code != http.StatusOK {
		return 0, fmt.Errorf("inspect container (%d): %s", code, string(raw))
	}
	return info.State.Pid, nil
}

func (c *MobyClient) CopyToContainer(ctx context.Context, idOrName, dstDir string, tarStream []byte) error {
	p := "/containers/" + url.PathEscape(idOrName) + "/archive?path=" + url.QueryEscape(dstDir)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, "http://docker"+p, bytes.NewReader(tarStream))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("copy to container %s:%s (%d): %s", idOrName, dstDir, resp.StatusCode, string(raw))
	}
	return nil
}

func (c *MobyClient) ContainerIP(ctx context.Context, idOrName string) (string, error) {
	var info struct {
		NetworkSettings struct {
			IPAddress string `json:"IPAddress"`
			Networks  map[string]struct {
				IPAddress string `json:"IPAddress"`
			} `json:"Networks"`
		} `json:"NetworkSettings"`
	}
	code, raw, err := c.doJSON(ctx, http.MethodGet, "/containers/"+url.PathEscape(idOrName)+"/json", nil, &info)
	if err != nil {
		return "", err
	}
	if code != http.StatusOK {
		return "", fmt.Errorf("inspect container (%d): %s", code, string(raw))
	}
	if info.NetworkSettings.IPAddress != "" {
		return info.NetworkSettings.IPAddress, nil
	}
	netKeys := make([]string, 0, len(info.NetworkSettings.Networks))
	for k := range info.NetworkSettings.Networks {
		netKeys = append(netKeys, k)
	}
	sort.Strings(netKeys)
	for _, k := range netKeys {
		if ip := info.NetworkSettings.Networks[k].IPAddress; ip != "" {
			return ip, nil
		}
	}
	return "", fmt.Errorf("no IP found for container %s", idOrName)
}

func (c *MobyClient) WaitContainer(ctx context.Context, idOrName string) (int, error) {
	var out struct {
		StatusCode int `json:"StatusCode"`
	}
	code, raw, err := c.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(idOrName)+"/wait", nil, &out)
	if err != nil {
		return -1, err
	}
	if code < 200 || code >= 300 {
		return -1, fmt.Errorf("wait container %s (%d): %s", idOrName, code, string(raw))
	}
	return out.StatusCode, nil
}

func (c *MobyClient) CopyFromContainer(ctx context.Context, idOrName, path string) ([]byte, error) {
	code, raw, err := c.doJSON(ctx, http.MethodGet, "/containers/"+url.PathEscape(idOrName)+"/archive?path="+url.QueryEscape(path), nil, nil)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("archive %s:%s (%d): %s", idOrName, path, code, string(raw))
	}
	tr := tar.NewReader(bytes.NewReader(raw))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag == tar.TypeReg {
			return io.ReadAll(tr)
		}
	}
	return nil, fmt.Errorf("no regular file found in archive %s:%s", idOrName, path)
}

func (c *MobyClient) PullImage(ctx context.Context, imageRef, registryAuthB64 string) error {
	p := "/images/create?fromImage=" + url.QueryEscape(imageRef)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://docker"+p, nil)
	if err != nil {
		return err
	}
	if registryAuthB64 != "" {
		req.Header.Set("X-Registry-Auth", registryAuthB64)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("pull image %s (%d): %s", imageRef, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	for _, line := range bytes.Split(raw, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var evt struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(line, &evt) == nil && evt.Error != "" {
			return fmt.Errorf("pull image %s: %s", imageRef, evt.Error)
		}
	}
	return nil
}

func (c *MobyClient) ImageExists(ctx context.Context, imageRef string) bool {
	code, _, err := c.doJSON(ctx, http.MethodGet, "/images/"+url.PathEscape(imageRef)+"/json", nil, nil)
	return err == nil && code == http.StatusOK
}

func (c *MobyClient) ContainerLogs(ctx context.Context, idOrName string, tail int) (string, error) {
	if tail <= 0 {
		tail = 200
	}
	p := fmt.Sprintf("/containers/%s/logs?stdout=1&stderr=1&tail=%d", url.PathEscape(idOrName), tail)
	code, raw, err := c.doJSON(ctx, http.MethodGet, p, nil, nil)
	if err != nil {
		return "", err
	}
	if code < 200 || code >= 300 {
		return "", fmt.Errorf("container logs %s (%d): %s", idOrName, code, string(raw))
	}
	stdout, stderr := demuxDockerStream(raw)
	if stderr == "" {
		return stdout, nil
	}
	if stdout == "" {
		return stderr, nil
	}
	return stdout + stderr, nil
}

func (c *MobyClient) ContainerRunning(ctx context.Context, idOrName string) (bool, int, error) {
	var info struct {
		State struct {
			Running  bool `json:"Running"`
			ExitCode int  `json:"ExitCode"`
		} `json:"State"`
	}
	code, raw, err := c.doJSON(ctx, http.MethodGet, "/containers/"+url.PathEscape(idOrName)+"/json", nil, &info)
	if err != nil {
		return false, 0, err
	}
	if code == http.StatusNotFound {
		return false, -1, nil
	}
	if code < 200 || code >= 300 {
		return false, 0, fmt.Errorf("inspect container %s (%d): %s", idOrName, code, string(raw))
	}
	return info.State.Running, info.State.ExitCode, nil
}
