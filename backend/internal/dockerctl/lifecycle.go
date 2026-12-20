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
