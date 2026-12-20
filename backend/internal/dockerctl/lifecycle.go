package dockerctl

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// DefaultCopyHelperImage is the locally built Alpine image used for air-gapped volume copies.
const DefaultCopyHelperImage = "aws-arena/vpc-router:local"

// splitRepoTag splits a Docker image reference into repository and tag on the last ':' after the last '/'.
func splitRepoTag(repoTag string) (repo, tag string) {
	if repoTag == "" {
		return "", ""
	}
	lastSlash := strings.LastIndexByte(repoTag, '/')
	lastColon := strings.LastIndexByte(repoTag, ':')
	if lastColon > lastSlash {
		return repoTag[:lastColon], repoTag[lastColon+1:]
	}
	return repoTag, ""
}

func (c *MobyClient) StopContainer(ctx context.Context, idOrName string) error {
	code, raw, err := c.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(idOrName)+"/stop?t=5", nil, nil)
	if err != nil {
		return err
	}
	if code == http.StatusNotModified || code == http.StatusNotFound || (code >= 200 && code < 300) {
		return nil
	}
	return fmt.Errorf("stop container %s (%d): %s", idOrName, code, string(raw))
}

func (c *MobyClient) StartContainer(ctx context.Context, idOrName string) error {
	code, raw, err := c.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(idOrName)+"/start", nil, nil)
	if err != nil {
		return err
	}
	if code == http.StatusNotModified || (code >= 200 && code < 300) {
		return nil
	}
	return fmt.Errorf("start container %s (%d): %s", idOrName, code, string(raw))
}

func (c *MobyClient) RestartContainer(ctx context.Context, idOrName string) error {
	code, raw, err := c.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(idOrName)+"/restart?t=5", nil, nil)
	if err != nil {
		return err
	}
	if code >= 200 && code < 300 {
		return nil
	}
	return fmt.Errorf("restart container %s (%d): %s", idOrName, code, string(raw))
}

func (c *MobyClient) PauseContainer(ctx context.Context, idOrName string) error {
	code, raw, err := c.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(idOrName)+"/pause", nil, nil)
	if err != nil {
		return err
	}
	if code == http.StatusNotModified || code == http.StatusNotFound || (code >= 200 && code < 300) {
		return nil
	}
	lowerRaw := strings.ToLower(string(raw))
	if strings.Contains(lowerRaw, "already paused") {
		return nil
	}
	if code == http.StatusConflict && strings.Contains(lowerRaw, "is not running") {
		return nil
	}
	return fmt.Errorf("pause container %s (%d): %s", idOrName, code, string(raw))
}

func (c *MobyClient) UnpauseContainer(ctx context.Context, idOrName string) error {
	code, raw, err := c.doJSON(ctx, http.MethodPost, "/containers/"+url.PathEscape(idOrName)+"/unpause", nil, nil)
	if err != nil {
		return err
	}
	if code == http.StatusNotFound {
		return fmt.Errorf("container not found (404): %s", idOrName)
	}
	if code == http.StatusNotModified || (code >= 200 && code < 300) {
		return nil
	}
	if strings.Contains(strings.ToLower(string(raw)), "is not paused") {
		return nil
	}
	return fmt.Errorf("unpause container %s (%d): %s", idOrName, code, string(raw))
}

func (c *MobyClient) InspectContainer(ctx context.Context, idOrName string) (*ContainerInfo, error) {
	var rawInfo struct {
		ID    string `json:"Id"`
		Name  string `json:"Name"`
		State struct {
			Running  bool `json:"Running"`
			Paused   bool `json:"Paused"`
			ExitCode int  `json:"ExitCode"`
		} `json:"State"`
		Config struct {
			Image  string            `json:"Image"`
			Labels map[string]string `json:"Labels"`
			Env    []string          `json:"Env"`
		} `json:"Config"`
		NetworkSettings struct {
			Networks map[string]struct {
				IPAddress string `json:"IPAddress"`
			} `json:"Networks"`
		} `json:"NetworkSettings"`
	}
	code, raw, err := c.doJSON(ctx, http.MethodGet, "/containers/"+url.PathEscape(idOrName)+"/json", nil, &rawInfo)
	if err != nil {
		return nil, err
	}
	if code == http.StatusNotFound {
		return nil, fmt.Errorf("container not found (404): %s", idOrName)
	}
	if code < 200 || code >= 300 {
		return nil, fmt.Errorf("inspect container %s (%d): %s", idOrName, code, string(raw))
	}
	nets := make(map[string]string, len(rawInfo.NetworkSettings.Networks))
	for k, v := range rawInfo.NetworkSettings.Networks {
		nets[k] = v.IPAddress
	}
	lbls := make(map[string]string, len(rawInfo.Config.Labels))
	for k, v := range rawInfo.Config.Labels {
		lbls[k] = v
	}
	return &ContainerInfo{
		ID:       rawInfo.ID,
		Name:     strings.TrimPrefix(rawInfo.Name, "/"),
		Image:    rawInfo.Config.Image,
		Running:  rawInfo.State.Running,
		Paused:   rawInfo.State.Paused,
		ExitCode: rawInfo.State.ExitCode,
		Labels:   lbls,
		Env:      append([]string(nil), rawInfo.Config.Env...),
		Networks: nets,
	}, nil
}

func (c *MobyClient) ListResourcesByLabel(ctx context.Context, key, val string) ([]LabeledResource, []LabeledResource, []LabeledResource, error) {
	labelExpr := key
	if val != "" {
		labelExpr = key + "=" + val
	}
	filters, _ := json.Marshal(map[string][]string{"label": {labelExpr}})
	q := "?all=1&filters=" + url.QueryEscape(string(filters))

	var ctrs []struct {
		ID     string            `json:"Id"`
		Labels map[string]string `json:"Labels"`
	}
	if code, raw, err := c.doJSON(ctx, http.MethodGet, "/containers/json"+q, nil, &ctrs); err != nil {
		return nil, nil, nil, err
	} else if code < 200 || code >= 300 {
		return nil, nil, nil, fmt.Errorf("list containers (%d): %s", code, string(raw))
	}
	outCtrs := make([]LabeledResource, 0, len(ctrs))
	for _, x := range ctrs {
		outCtrs = append(outCtrs, LabeledResource{ID: x.ID, Labels: cloneLabels(x.Labels)})
	}

	var nets []struct {
		ID     string            `json:"Id"`
		Labels map[string]string `json:"Labels"`
	}
	if code, raw, err := c.doJSON(ctx, http.MethodGet, "/networks?filters="+url.QueryEscape(string(filters)), nil, &nets); err != nil {
		return nil, nil, nil, err
	} else if code < 200 || code >= 300 {
		return nil, nil, nil, fmt.Errorf("list networks (%d): %s", code, string(raw))
	}
	outNets := make([]LabeledResource, 0, len(nets))
	for _, x := range nets {
		outNets = append(outNets, LabeledResource{ID: x.ID, Labels: cloneLabels(x.Labels)})
	}

	var vols struct {
		Volumes []struct {
			Name   string            `json:"Name"`
			Labels map[string]string `json:"Labels"`
		} `json:"Volumes"`
	}
	if code, raw, err := c.doJSON(ctx, http.MethodGet, "/volumes?filters="+url.QueryEscape(string(filters)), nil, &vols); err != nil {
		return nil, nil, nil, err
	} else if code < 200 || code >= 300 {
		return nil, nil, nil, fmt.Errorf("list volumes (%d): %s", code, string(raw))
	}
	outVols := make([]LabeledResource, 0, len(vols.Volumes))
	for _, x := range vols.Volumes {
		outVols = append(outVols, LabeledResource{ID: x.Name, Labels: cloneLabels(x.Labels)})
	}
	return outCtrs, outNets, outVols, nil
}

func (c *MobyClient) ListImagesByLabelWithLabels(ctx context.Context, key, val string) ([]LabeledResource, error) {
	labelExpr := key
	if val != "" {
		labelExpr = key + "=" + val
	}
	filters, _ := json.Marshal(map[string][]string{"label": {labelExpr}})
	var imgs []struct {
		ID     string            `json:"Id"`
		Labels map[string]string `json:"Labels"`
	}
	code, raw, err := c.doJSON(ctx, http.MethodGet, "/images/json?filters="+url.QueryEscape(string(filters)), nil, &imgs)
	if err != nil {
		return nil, err
	}
	if code < 200 || code >= 300 {
		return nil, fmt.Errorf("list images (%d): %s", code, string(raw))
	}
	out := make([]LabeledResource, 0, len(imgs))
	for _, img := range imgs {
		if img.ID != "" {
			out = append(out, LabeledResource{ID: img.ID, Labels: cloneLabels(img.Labels)})
		}
	}
	return out, nil
}

func (c *MobyClient) InspectNetworkSubnet(ctx context.Context, nameOrID string) (string, error) {
	var info struct {
		IPAM struct {
			Config []struct {
				Subnet string `json:"Subnet"`
			} `json:"Config"`
		} `json:"IPAM"`
	}
	code, raw, err := c.doJSON(ctx, http.MethodGet, "/networks/"+url.PathEscape(nameOrID), nil, &info)
	if err != nil {
		return "", err
	}
	if code == http.StatusNotFound {
		return "", nil
	}
	if code < 200 || code >= 300 {
		return "", fmt.Errorf("inspect network %s (%d): %s", nameOrID, code, string(raw))
	}
	for _, cfg := range info.IPAM.Config {
		if cfg.Subnet != "" && !strings.Contains(cfg.Subnet, ":") {
			return cfg.Subnet, nil
		}
	}
	return "", nil
}

func cloneLabels(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	cp := make(map[string]string, len(src))
	for k, v := range src {
		cp[k] = v
	}
	return cp
}

func (c *MobyClient) CommitContainer(ctx context.Context, idOrName, repoTag string, labels map[string]string) (string, error) {
	q := url.Values{}
	q.Set("container", idOrName)
	repo, tag := splitRepoTag(repoTag)
	if repo != "" {
		q.Set("repo", repo)
	}
	if tag != "" {
		q.Set("tag", tag)
	}
	body := map[string]any{}
	if len(labels) > 0 {
		body["Labels"] = labels
	}
	var out struct {
		ID string `json:"Id"`
	}
	code, raw, err := c.doJSON(ctx, http.MethodPost, "/commit?"+q.Encode(), body, &out)
	if err != nil {
		return "", fmt.Errorf("commit container %s: %w", idOrName, err)
	}
	if code < 200 || code >= 300 {
		return "", fmt.Errorf("commit container %s (%d): %s", idOrName, code, string(raw))
	}
	if out.ID != "" {
		return out.ID, nil
	}
	return repoTag, nil
}

func (c *MobyClient) RemoveImage(ctx context.Context, idOrTag string, force bool) error {
	p := "/images/" + url.PathEscape(idOrTag)
	if force {
		p += "?force=true"
	} else {
		p += "?force=false"
	}
	code, raw, err := c.doJSON(ctx, http.MethodDelete, p, nil, nil)
	if err != nil {
		return err
	}
	if code == http.StatusNotFound || (code >= 200 && code < 300) {
		return nil
	}
	return fmt.Errorf("remove image %s (%d): %s", idOrTag, code, string(raw))
}

func (c *MobyClient) ListImagesByLabel(ctx context.Context, key, val string) ([]string, error) {
	labelExpr := key
	if val != "" {
		labelExpr = key + "=" + val
	}
	filters, _ := json.Marshal(map[string][]string{"label": {labelExpr}})
	var imgs []struct {
		ID string `json:"Id"`
	}
	code, raw, err := c.doJSON(ctx, http.MethodGet, "/images/json?filters="+url.QueryEscape(string(filters)), nil, &imgs)
	if err != nil {
		return nil, err
	}
	if code < 200 || code >= 300 {
		return nil, fmt.Errorf("list images (%d): %s", code, string(raw))
	}
	out := make([]string, 0, len(imgs))
	for _, img := range imgs {
		if img.ID != "" {
			out = append(out, img.ID)
		}
	}
	return out, nil
}

func (c *MobyClient) CopyVolume(ctx context.Context, sessionID, srcVol, dstVol, helperImage string) error {
	if helperImage == "" {
		helperImage = DefaultCopyHelperImage
	}
	if err := c.EnsureVolume(ctx, dstVol, map[string]string{
		"aws-arena.session": sessionID,
	}); err != nil {
		return fmt.Errorf("ensure destination volume %s: %w", dstVol, err)
	}
	var nonce [4]byte
	_, _ = rand.Read(nonce[:])
	helperName := fmt.Sprintf("aws-arena-volcopy-%s-%s", sessionID, hex.EncodeToString(nonce[:]))
	cid, err := c.RunContainer(ctx, ContainerSpec{
		Name:        helperName,
		Image:       helperImage,
		Entrypoint:  []string{"sh", "-c"},
		Cmd:         []string{"cp -a /src/. /dst/"},
		NetworkMode: "none",
		Binds: []string{
			srcVol + ":/src:ro",
			dstVol + ":/dst:rw",
		},
		Labels: map[string]string{
			"aws-arena.session": sessionID,
			"aws-arena.role":    "volume-copy",
		},
	})
	if err != nil {
		return fmt.Errorf("run volume copy helper: %w", err)
	}
	defer func() {
		_ = c.StopRemoveContainer(context.Background(), cid)
	}()
	exitCode, err := c.WaitContainer(ctx, cid)
	if err != nil {
		return fmt.Errorf("wait volume copy helper: %w", err)
	}
	if exitCode != 0 {
		logs, _ := c.ContainerLogs(context.Background(), cid, 50)
		return fmt.Errorf("volume copy %s -> %s failed (exit %d): %s", srcVol, dstVol, exitCode, strings.TrimSpace(logs))
	}
	return nil
}
