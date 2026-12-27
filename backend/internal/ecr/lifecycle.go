package ecr

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type lifecyclePolicyDoc struct {
	Rules []lifecycleRule `json:"rules"`
}

type lifecycleRule struct {
	RulePriority int                `json:"rulePriority"`
	Description  string             `json:"description,omitempty"`
	Selection    lifecycleSelection `json:"selection"`
	Action       lifecycleAction    `json:"action"`
}

type lifecycleSelection struct {
	TagStatus     string   `json:"tagStatus"` // tagged, untagged, any
	TagPrefixList []string `json:"tagPrefixList,omitempty"`
	CountType     string   `json:"countType"` // imageCountMoreThan, sinceImagePushed
	CountUnit     string   `json:"countUnit,omitempty"`
	CountNumber   int      `json:"countNumber"`
}

type lifecycleAction struct {
	Type string `json:"type"` // expire
}

type LifecyclePreviewResult struct {
	ImageTags           []string        `json:"imageTags,omitempty"`
	ImageDigest         string          `json:"imageDigest"`
	ImagePushedAt       float64         `json:"imagePushedAt"`
	Action              lifecycleAction `json:"action"`
	AppliedRulePriority int             `json:"appliedRulePriority"`
}

// EvaluateLifecyclePolicy evaluates a repository's lifecycle policy JSON against its images
// and returns the images that would be expired, sorted by rule priority.
func EvaluateLifecyclePolicy(policyText string, images []ImageRecord, now time.Time) ([]LifecyclePreviewResult, error) {
	var doc lifecyclePolicyDoc
	if err := json.Unmarshal([]byte(policyText), &doc); err != nil {
		return nil, err
	}
	rules := append([]lifecycleRule(nil), doc.Rules...)
	sort.Slice(rules, func(i, j int) bool { return rules[i].RulePriority < rules[j].RulePriority })

	// Work on newest-first slice.
	imgs := append([]ImageRecord(nil), images...)
	sort.Slice(imgs, func(i, j int) bool { return imgs[i].ImagePushedAt > imgs[j].ImagePushedAt })

	expired := map[string]bool{}
	var results []LifecyclePreviewResult

	matchesSelection := func(img ImageRecord, sel lifecycleSelection) bool {
		switch strings.ToLower(sel.TagStatus) {
		case "untagged":
			return len(img.ImageTags) == 0
		case "tagged":
			if len(img.ImageTags) == 0 {
				return false
			}
			if len(sel.TagPrefixList) == 0 {
				return true
			}
			for _, t := range img.ImageTags {
				for _, pfx := range sel.TagPrefixList {
					if strings.HasPrefix(t, pfx) {
						return true
					}
				}
			}
			return false
		case "any":
			return true
		default:
			return false
		}
	}

	for _, rule := range rules {
		if !strings.EqualFold(rule.Action.Type, "expire") {
			continue
		}
		var matched []ImageRecord
		for _, img := range imgs {
			if expired[img.ImageDigest] {
				continue
			}
			if matchesSelection(img, rule.Selection) {
				matched = append(matched, img)
			}
		}
		switch rule.Selection.CountType {
		case "imageCountMoreThan":
			if len(matched) > rule.Selection.CountNumber {
				for _, img := range matched[rule.Selection.CountNumber:] {
					expired[img.ImageDigest] = true
					results = append(results, LifecyclePreviewResult{
						ImageTags:           img.ImageTags,
						ImageDigest:         img.ImageDigest,
						ImagePushedAt:       img.ImagePushedAt,
						Action:              rule.Action,
						AppliedRulePriority: rule.RulePriority,
					})
				}
			}
		case "sinceImagePushed":
			cutoff := now.Add(-time.Duration(rule.Selection.CountNumber) * 24 * time.Hour)
			for _, img := range matched {
				pushed := time.Unix(int64(img.ImagePushedAt), 0).UTC()
				if pushed.Before(cutoff) {
					expired[img.ImageDigest] = true
					results = append(results, LifecyclePreviewResult{
						ImageTags:           img.ImageTags,
						ImageDigest:         img.ImageDigest,
						ImagePushedAt:       img.ImagePushedAt,
						Action:              rule.Action,
						AppliedRulePriority: rule.RulePriority,
					})
				}
			}
		}
	}
	return results, nil
}

// GCUnreferencedBlobs removes manifest and blob files on disk that are no longer referenced
// by any image in any repository for (sid, acct). Returns the count of deleted files.
func (s *Service) GCUnreferencedBlobs(ctx context.Context, sid, acct string) (int, error) {
	repos, err := s.store.ListRepos(ctx, sid, acct, "")
	if err != nil {
		return 0, err
	}
	keepManifests := map[string]bool{}
	keepBlobs := map[string]bool{}
	for _, repo := range repos {
		imgs, _ := s.store.ListImagesGrouped(ctx, sid, acct, repo.Region, repo.RepositoryName)
		for _, img := range imgs {
			hexDigest := strings.TrimPrefix(img.ImageDigest, "sha256:")
			keepManifests[hexDigest] = true
			if raw, _, rErr := s.readManifestFile(sid, acct, img.ImageDigest); rErr == nil {
				var m struct {
					Config struct {
						Digest string `json:"digest"`
					} `json:"config"`
					Layers []struct {
						Digest string `json:"digest"`
					} `json:"layers"`
				}
				if json.Unmarshal(raw, &m) == nil {
					if m.Config.Digest != "" {
						keepBlobs[strings.TrimPrefix(m.Config.Digest, "sha256:")] = true
					}
					for _, l := range m.Layers {
						if l.Digest != "" {
							keepBlobs[strings.TrimPrefix(l.Digest, "sha256:")] = true
						}
					}
				}
			}
		}
	}
	deleted := 0
	blobsDir := filepath.Join(s.dataDir, sid, acct, "blobs")
	if entries, err := os.ReadDir(blobsDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && !keepBlobs[e.Name()] {
				if os.Remove(filepath.Join(blobsDir, e.Name())) == nil {
					deleted++
				}
			}
		}
	}
	manifestsDir := filepath.Join(s.dataDir, sid, acct, "manifests")
	if entries, err := os.ReadDir(manifestsDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			base := strings.TrimSuffix(e.Name(), ".mediatype")
			if !keepManifests[base] {
				if os.Remove(filepath.Join(manifestsDir, e.Name())) == nil {
					deleted++
				}
			}
		}
	}
	return deleted, nil
}

// ApplyLifecyclePolicies evaluates and executes lifecycle expiration rules across all
// repositories in (sid, acct, reg), deleting expired image digests and then garbage-collecting
// unreferenced manifests and blobs from disk.
func (s *Service) ApplyLifecyclePolicies(ctx context.Context, sid, acct, reg string) (expiredCount int, gcFiles int, err error) {
	repos, err := s.store.ListRepos(ctx, sid, acct, reg)
	if err != nil {
		return 0, 0, err
	}
	now := time.Now().UTC()
	for _, repo := range repos {
		if strings.TrimSpace(repo.LifecyclePolicyText) == "" {
			continue
		}
		imgs, lErr := s.store.ListImagesGrouped(ctx, sid, acct, repo.Region, repo.RepositoryName)
		if lErr != nil {
			continue
		}
		expired, eErr := EvaluateLifecyclePolicy(repo.LifecyclePolicyText, imgs, now)
		if eErr != nil {
			continue
		}
		for _, item := range expired {
			if ok, _ := s.store.DeleteImageDigest(ctx, sid, acct, repo.Region, repo.RepositoryName, item.ImageDigest); ok {
				expiredCount++
			}
		}
	}
	gcFiles, err = s.GCUnreferencedBlobs(ctx, sid, acct)
	return expiredCount, gcFiles, err
}
