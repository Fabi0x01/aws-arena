package ecr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

type Store struct {
	db *db.Store
}

func NewStore(d *db.Store) *Store {
	return &Store{db: d}
}

func (s *Store) PutRepo(ctx context.Context, sid string, r Repository) error {
	raw, err := json.Marshal(fromRepository(r))
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = s.db.DB().ExecContext(ctx, `
		INSERT INTO ecr_repositories (session_id, account_id, region, name, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, name) DO UPDATE SET
			data_json=excluded.data_json,
			updated_at=excluded.updated_at`,
		sid, r.AccountID, r.Region, r.RepositoryName, string(raw), now,
	)
	return err
}

func (s *Store) GetRepo(ctx context.Context, sid, acct, reg, name string) (Repository, bool, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT data_json FROM ecr_repositories
		WHERE session_id=? AND account_id=? AND region=? AND name=?`,
		sid, acct, reg, name,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Repository{}, false, nil
	}
	if err != nil {
		return Repository{}, false, err
	}
	var pr persistedRepository
	if err := json.Unmarshal([]byte(raw), &pr); err != nil {
		return Repository{}, false, err
	}
	return pr.toRepository(acct, reg), true, nil
}

func (s *Store) GetRepoByARN(ctx context.Context, sid, acct, reg, arn string) (Repository, bool, error) {
	repos, err := s.ListRepos(ctx, sid, acct, reg)
	if err != nil {
		return Repository{}, false, err
	}
	for _, r := range repos {
		if r.RepositoryArn == arn {
			return r, true, nil
		}
	}
	return Repository{}, false, nil
}

// FindRepoByAccountAndName locates a repository preferring preferredRegion, falling back cleanly if unique.
func (s *Store) FindRepoByAccountAndName(ctx context.Context, sid, acct, preferredRegion, name string) (Repository, bool, error) {
	if preferredRegion != "" {
		if r, ok, err := s.GetRepo(ctx, sid, acct, preferredRegion, name); err != nil || ok {
			return r, ok, err
		}
	}
	var raw, reg string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT region, data_json FROM ecr_repositories
		WHERE session_id=? AND account_id=? AND name=?
		ORDER BY updated_at DESC LIMIT 1`,
		sid, acct, name,
	).Scan(&reg, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Repository{}, false, nil
	}
	if err != nil {
		return Repository{}, false, err
	}
	var pr persistedRepository
	if err := json.Unmarshal([]byte(raw), &pr); err != nil {
		return Repository{}, false, err
	}
	return pr.toRepository(acct, reg), true, nil
}

func (s *Store) ListRepos(ctx context.Context, sid, acct, reg string) ([]Repository, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if reg != "" {
		rows, err = s.db.ReadDB().QueryContext(ctx, `
			SELECT region, data_json FROM ecr_repositories
			WHERE session_id=? AND account_id=? AND region=?
			ORDER BY name`, sid, acct, reg)
	} else {
		rows, err = s.db.ReadDB().QueryContext(ctx, `
			SELECT region, data_json FROM ecr_repositories
			WHERE session_id=? AND account_id=?
			ORDER BY name`, sid, acct)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Repository, 0)
	for rows.Next() {
		var rReg, raw string
		if err := rows.Scan(&rReg, &raw); err != nil {
			return nil, err
		}
		var pr persistedRepository
		if json.Unmarshal([]byte(raw), &pr) == nil {
			out = append(out, pr.toRepository(acct, rReg))
		}
	}
	return out, rows.Err()
}

func (s *Store) DeleteRepo(ctx context.Context, sid, acct, reg, name string) error {
	_, err := s.db.DB().ExecContext(ctx, `
		DELETE FROM ecr_images WHERE session_id=? AND account_id=? AND region=? AND repo_name=?`,
		sid, acct, reg, name)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx, `
		DELETE FROM ecr_repositories WHERE session_id=? AND account_id=? AND region=? AND name=?`,
		sid, acct, reg, name)
	return err
}

func (s *Store) PutImage(ctx context.Context, sid, acct, reg, repoName, digest, tag, mediaType string, sizeBytes int64, pushedAt float64) error {
	// If moving a tag, remove prior tag pointer pointing to a different digest.
	if tag != "" {
		_, _ = s.db.DB().ExecContext(ctx, `
			DELETE FROM ecr_images
			WHERE session_id=? AND account_id=? AND region=? AND repo_name=? AND tag=? AND digest<>?`,
			sid, acct, reg, repoName, tag, digest)
	}
	rec := ImageRecord{
		RegistryId:             acct,
		RepositoryName:         repoName,
		ImageDigest:            digest,
		ImageSizeInBytes:       sizeBytes,
		ImagePushedAt:          pushedAt,
		ImageManifestMediaType: mediaType,
	}
	if tag != "" {
		rec.ImageTags = []string{tag}
	}
	raw, _ := json.Marshal(rec)
	pushedStr := time.Unix(int64(pushedAt), 0).UTC().Format(time.RFC3339Nano)
	_, err := s.db.DB().ExecContext(ctx, `
		INSERT INTO ecr_images (session_id, account_id, region, repo_name, digest, tag, media_type, size_bytes, pushed_at, data_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, repo_name, digest, tag) DO UPDATE SET
			media_type=excluded.media_type,
			size_bytes=excluded.size_bytes,
			pushed_at=excluded.pushed_at,
			data_json=excluded.data_json`,
		sid, acct, reg, repoName, digest, tag, mediaType, sizeBytes, pushedStr, string(raw),
	)
	return err
}

func (s *Store) LookupImageDigestByTag(ctx context.Context, sid, acct, reg, repoName, tag string) (digest string, mediaType string, found bool, err error) {
	err = s.db.ReadDB().QueryRowContext(ctx, `
		SELECT digest, media_type FROM ecr_images
		WHERE session_id=? AND account_id=? AND region=? AND repo_name=? AND tag=?
		LIMIT 1`, sid, acct, reg, repoName, tag,
	).Scan(&digest, &mediaType)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return digest, mediaType, true, nil
}

func (s *Store) LookupImageByDigest(ctx context.Context, sid, acct, reg, repoName, digest string) (mediaType string, found bool, err error) {
	err = s.db.ReadDB().QueryRowContext(ctx, `
		SELECT media_type FROM ecr_images
		WHERE session_id=? AND account_id=? AND region=? AND repo_name=? AND digest=?
		LIMIT 1`, sid, acct, reg, repoName, digest,
	).Scan(&mediaType)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return mediaType, true, nil
}

func (s *Store) ListImageIdentifiers(ctx context.Context, sid, acct, reg, repoName string) ([]ImageIdentifier, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx, `
		SELECT digest, tag FROM ecr_images
		WHERE session_id=? AND account_id=? AND region=? AND repo_name=?
		ORDER BY pushed_at DESC`, sid, acct, reg, repoName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ImageIdentifier, 0)
	for rows.Next() {
		var d, t string
		if err := rows.Scan(&d, &t); err != nil {
			return nil, err
		}
		out = append(out, ImageIdentifier{ImageDigest: d, ImageTag: t})
	}
	return out, rows.Err()
}

func (s *Store) ListTagsForDigest(ctx context.Context, sid, acct, reg, repoName, digest string) ([]string, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx, `
		SELECT tag FROM ecr_images
		WHERE session_id=? AND account_id=? AND region=? AND repo_name=? AND digest=? AND tag<>''
		ORDER BY tag ASC`, sid, acct, reg, repoName, digest)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tags []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		tags = append(tags, t)
	}
	return tags, rows.Err()
}

func (s *Store) ListImagesGrouped(ctx context.Context, sid, acct, reg, repoName string) ([]ImageRecord, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx, `
		SELECT digest, tag, media_type, size_bytes, data_json FROM ecr_images
		WHERE session_id=? AND account_id=? AND region=? AND repo_name=?
		ORDER BY pushed_at DESC`, sid, acct, reg, repoName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byDigest := map[string]*ImageRecord{}
	for rows.Next() {
		var d, t, mt, raw string
		var sz int64
		if err := rows.Scan(&d, &t, &mt, &sz, &raw); err != nil {
			return nil, err
		}
		var pr persistedImageRecord
		_ = json.Unmarshal([]byte(raw), &pr)
		parsed := pr.toImageRecord()
		rec, exists := byDigest[d]
		if !exists {
			parsed.RegistryId = acct
			parsed.RepositoryName = repoName
			parsed.ImageDigest = d
			parsed.ImageManifestMediaType = mt
			parsed.ImageSizeInBytes = sz
			parsed.ImageTags = nil
			rec = &parsed
			byDigest[d] = rec
		} else if rec.ImageScanStatus == nil && parsed.ImageScanStatus != nil {
			rec.ImageScanStatus = parsed.ImageScanStatus
			rec.ImageScanFindingsSummary = parsed.ImageScanFindingsSummary
			rec.ScanFindings = parsed.ScanFindings
		}
		if t != "" {
			rec.ImageTags = append(rec.ImageTags, t)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]ImageRecord, 0, len(byDigest))
	for _, rec := range byDigest {
		sort.Strings(rec.ImageTags)
		out = append(out, *rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ImagePushedAt > out[j].ImagePushedAt })
	return out, nil
}

func (s *Store) DeleteImageTag(ctx context.Context, sid, acct, reg, repoName, tag string) (deletedDigest string, ok bool, err error) {
	err = s.db.ReadDB().QueryRowContext(ctx, `
		SELECT digest FROM ecr_images
		WHERE session_id=? AND account_id=? AND region=? AND repo_name=? AND tag=? LIMIT 1`,
		sid, acct, reg, repoName, tag,
	).Scan(&deletedDigest)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	_, err = s.db.DB().ExecContext(ctx, `
		DELETE FROM ecr_images
		WHERE session_id=? AND account_id=? AND region=? AND repo_name=? AND tag=?`,
		sid, acct, reg, repoName, tag)
	return deletedDigest, err == nil, err
}

func (s *Store) DeleteImageDigest(ctx context.Context, sid, acct, reg, repoName, digest string) (deleted bool, err error) {
	res, err := s.db.DB().ExecContext(ctx, `
		DELETE FROM ecr_images
		WHERE session_id=? AND account_id=? AND region=? AND repo_name=? AND digest=?`,
		sid, acct, reg, repoName, digest)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) UpdateImageScan(ctx context.Context, sid, acct, reg, repoName, digest string, status ImageScanStatus, findings ImageScanFindings) error {
	rows, err := s.db.ReadDB().QueryContext(ctx, `
		SELECT tag, data_json FROM ecr_images
		WHERE session_id=? AND account_id=? AND region=? AND repo_name=? AND digest=?`,
		sid, acct, reg, repoName, digest)
	if err != nil {
		return err
	}
	type row struct {
		tag string
		raw string
	}
	var items []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.tag, &r.raw); err != nil {
			rows.Close()
			return err
		}
		items = append(items, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	summary := &ImageScanFindingsSummary{
		ImageScanCompletedAt:         findings.ImageScanCompletedAt,
		VulnerabilitySourceUpdatedAt: findings.VulnerabilitySourceUpdatedAt,
		FindingSeverityCounts:        findings.FindingSeverityCounts,
	}
	for _, it := range items {
		var pr persistedImageRecord
		if err := json.Unmarshal([]byte(it.raw), &pr); err != nil {
			return fmt.Errorf("corrupt image record for %s@%s: %w", repoName, digest, err)
		}
		rec := pr.toImageRecord()
		stCopy := status
		fnCopy := findings
		rec.ImageScanStatus = &stCopy
		rec.ImageScanFindingsSummary = summary
		rec.ScanFindings = &fnCopy
		updated, err := json.Marshal(fromImageRecord(rec))
		if err != nil {
			return err
		}
		if _, err := s.db.DB().ExecContext(ctx, `
			UPDATE ecr_images SET data_json=?
			WHERE session_id=? AND account_id=? AND region=? AND repo_name=? AND digest=? AND tag=?`,
			string(updated), sid, acct, reg, repoName, digest, it.tag); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) GetImageScan(ctx context.Context, sid, acct, reg, repoName, digest string) (*ImageScanStatus, *ImageScanFindings, bool, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT data_json FROM ecr_images
		WHERE session_id=? AND account_id=? AND region=? AND repo_name=? AND digest=?
		ORDER BY CASE WHEN data_json LIKE '%"imageScanStatus":%' THEN 0 ELSE 1 END, pushed_at DESC
		LIMIT 1`, sid, acct, reg, repoName, digest).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	var pr persistedImageRecord
	if err := json.Unmarshal([]byte(raw), &pr); err != nil {
		return nil, nil, false, err
	}
	rec := pr.toImageRecord()
	return rec.ImageScanStatus, rec.ScanFindings, true, nil
}

func (s *Store) CountImages(ctx context.Context, sid, acct, reg, repoName string) (int, error) {
	var n int
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT COUNT(*) FROM ecr_images
		WHERE session_id=? AND account_id=? AND region=? AND repo_name=?`,
		sid, acct, reg, repoName,
	).Scan(&n)
	return n, err
}
