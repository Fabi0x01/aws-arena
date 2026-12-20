package iam

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

func (s *Store) RecordAccessKey(ctx context.Context, sessionID, userARN, accessKeyID string) error {
	p, err := s.GetPrincipal(ctx, sessionID, userARN)
	if err != nil || p == nil {
		return fmt.Errorf("user not found: %s", userARN)
	}
	p.AccessKeys = append(p.AccessKeys, AccessKeyMeta{
		AccessKeyID: accessKeyID,
		Status:      "Active",
		CreatedAt:   nowStr(),
	})
	return s.savePrincipal(ctx, sessionID, *p)
}

func (s *Store) UpdateAccessKeyStatus(ctx context.Context, sessionID, userARN, accessKeyID, status string) error {
	p, err := s.GetPrincipal(ctx, sessionID, userARN)
	if err != nil || p == nil {
		return fmt.Errorf("user not found: %s", userARN)
	}
	found := false
	for i := range p.AccessKeys {
		if p.AccessKeys[i].AccessKeyID == accessKeyID {
			p.AccessKeys[i].Status = status
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("access key not found: %s", accessKeyID)
	}
	return s.savePrincipal(ctx, sessionID, *p)
}

func (s *Store) RemoveAccessKey(ctx context.Context, sessionID, userARN, accessKeyID string) error {
	p, err := s.GetPrincipal(ctx, sessionID, userARN)
	if err != nil || p == nil {
		return fmt.Errorf("user not found: %s", userARN)
	}
	kept := make([]AccessKeyMeta, 0, len(p.AccessKeys))
	found := false
	for _, k := range p.AccessKeys {
		if k.AccessKeyID == accessKeyID {
			found = true
			continue
		}
		kept = append(kept, k)
	}
	if !found {
		return fmt.Errorf("access key not found: %s", accessKeyID)
	}
	p.AccessKeys = kept
	return s.savePrincipal(ctx, sessionID, *p)
}

func (s *Store) TagPrincipal(ctx context.Context, sessionID, arn string, tags map[string]string) error {
	p, err := s.GetPrincipal(ctx, sessionID, arn)
	if err != nil || p == nil {
		return fmt.Errorf("principal not found: %s", arn)
	}
	if p.Tags == nil {
		p.Tags = map[string]string{}
	}
	for k, v := range tags {
		p.Tags[k] = v
	}
	return s.savePrincipal(ctx, sessionID, *p)
}

func (s *Store) UntagPrincipal(ctx context.Context, sessionID, arn string, keys []string) error {
	p, err := s.GetPrincipal(ctx, sessionID, arn)
	if err != nil || p == nil {
		return fmt.Errorf("principal not found: %s", arn)
	}
	if p.Tags != nil {
		for _, k := range keys {
			delete(p.Tags, k)
		}
	}
	return s.savePrincipal(ctx, sessionID, *p)
}

func (s *Store) ensureV1PolicyVersion(ctx context.Context, sessionID, policyARN string) (*ManagedPolicy, error) {
	pol, err := s.GetPolicy(ctx, sessionID, policyARN)
	if err != nil || pol == nil {
		return nil, err
	}
	var cnt int
	_ = s.db.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM iam_policy_versions WHERE session_id=? AND policy_arn=?`, sessionID, policyARN).Scan(&cnt)
	if cnt == 0 {
		raw, _ := json.Marshal(pol.Document)
		_, _ = s.db.DB().ExecContext(ctx,
			`INSERT OR IGNORE INTO iam_policy_versions (session_id, policy_arn, version_id, document_json, is_default, created_at)
			 VALUES (?, ?, 'v1', ?, 1, ?)`, sessionID, policyARN, string(raw), nowStr())
	}
	return pol, nil
}

func (s *Store) ListPolicyVersions(ctx context.Context, sessionID, policyARN string) ([]PolicyVersion, error) {
	if IsAWSManagedPolicyARN(policyARN) {
		mp, ok := LookupAWSManagedPolicy(policyARN)
		if !ok {
			return nil, nil
		}
		return []PolicyVersion{{VersionID: "v1", Document: mp.Document, IsDefault: true, CreatedAt: "2020-01-01T00:00:00Z"}}, nil
	}
	pol, err := s.ensureV1PolicyVersion(ctx, sessionID, policyARN)
	if err != nil {
		return nil, err
	}
	if pol == nil {
		return nil, nil
	}
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT version_id, document_json, is_default, created_at FROM iam_policy_versions WHERE session_id=? AND policy_arn=?`,
		sessionID, policyARN)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PolicyVersion
	for rows.Next() {
		var vid, raw, created string
		var isDef int
		if err := rows.Scan(&vid, &raw, &isDef, &created); err != nil {
			return nil, err
		}
		var doc PolicyDoc
		_ = json.Unmarshal([]byte(raw), &doc)
		out = append(out, PolicyVersion{VersionID: vid, Document: doc, IsDefault: isDef == 1, CreatedAt: created})
	}
	sort.Slice(out, func(i, j int) bool {
		ni, _ := strconv.Atoi(strings.TrimPrefix(out[i].VersionID, "v"))
		nj, _ := strconv.Atoi(strings.TrimPrefix(out[j].VersionID, "v"))
		return ni > nj
	})
	return out, rows.Err()
}

func (s *Store) GetPolicyVersion(ctx context.Context, sessionID, policyARN, versionID string) (*PolicyVersion, error) {
	versions, err := s.ListPolicyVersions(ctx, sessionID, policyARN)
	if err != nil {
		return nil, err
	}
	for i := range versions {
		if versions[i].VersionID == versionID {
			return &versions[i], nil
		}
	}
	return nil, nil
}

func (s *Store) CreatePolicyVersion(ctx context.Context, sessionID, policyARN string, doc PolicyDoc, setAsDefault bool) (*PolicyVersion, error) {
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var polDoc string
	if err := tx.QueryRowContext(ctx, `SELECT document_json FROM iam_policies WHERE session_id=? AND arn=?`, sessionID, policyARN).Scan(&polDoc); err != nil {
		return nil, fmt.Errorf("NoSuchEntity: policy not found: %s", policyARN)
	}
	rows, err := tx.QueryContext(ctx, `SELECT version_id FROM iam_policy_versions WHERE session_id=? AND policy_arn=?`, sessionID, policyARN)
	if err != nil {
		return nil, err
	}
	var vids []string
	for rows.Next() {
		var vid string
		if err := rows.Scan(&vid); err != nil {
			_ = rows.Close()
			return nil, err
		}
		vids = append(vids, vid)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(vids) == 0 {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO iam_policy_versions (session_id, policy_arn, version_id, document_json, is_default, created_at)
			 VALUES (?, ?, 'v1', ?, 1, ?)`, sessionID, policyARN, polDoc, nowStr()); err != nil {
			return nil, err
		}
		vids = []string{"v1"}
	}
	if len(vids) >= 5 {
		return nil, fmt.Errorf("LimitExceeded: cannot exceed quota for PolicyVersionsPerPolicy (5)")
	}
	maxN := 1
	for _, vid := range vids {
		if n, err := strconv.Atoi(strings.TrimPrefix(vid, "v")); err == nil && n > maxN {
			maxN = n
		}
	}
	newVID := fmt.Sprintf("v%d", maxN+1)
	isDef := 0
	if setAsDefault {
		isDef = 1
		if _, err := tx.ExecContext(ctx, `UPDATE iam_policy_versions SET is_default=0 WHERE session_id=? AND policy_arn=?`, sessionID, policyARN); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE iam_policies SET document_json=? WHERE session_id=? AND arn=?`, string(raw), sessionID, policyARN); err != nil {
			return nil, err
		}
	}
	created := nowStr()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO iam_policy_versions (session_id, policy_arn, version_id, document_json, is_default, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`, sessionID, policyARN, newVID, string(raw), isDef, created); err != nil {
		return nil, fmt.Errorf("Conflict: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &PolicyVersion{VersionID: newVID, Document: doc, IsDefault: setAsDefault, CreatedAt: created}, nil
}

func (s *Store) SetDefaultPolicyVersion(ctx context.Context, sessionID, policyARN, versionID string) error {
	if _, err := s.ensureV1PolicyVersion(ctx, sessionID, policyARN); err != nil {
		return err
	}
	tx, err := s.db.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var raw string
	if err := tx.QueryRowContext(ctx,
		`SELECT document_json FROM iam_policy_versions WHERE session_id=? AND policy_arn=? AND version_id=?`,
		sessionID, policyARN, versionID).Scan(&raw); err != nil {
		return fmt.Errorf("NoSuchEntity: policy version %s not found", versionID)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE iam_policy_versions SET is_default=0 WHERE session_id=? AND policy_arn=?`, sessionID, policyARN); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE iam_policy_versions SET is_default=1 WHERE session_id=? AND policy_arn=? AND version_id=?`, sessionID, policyARN, versionID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("NoSuchEntity: policy version %s not found", versionID)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE iam_policies SET document_json=? WHERE session_id=? AND arn=?`, raw, sessionID, policyARN); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeletePolicyVersion(ctx context.Context, sessionID, policyARN, versionID string) error {
	if _, err := s.ensureV1PolicyVersion(ctx, sessionID, policyARN); err != nil {
		return err
	}
	tx, err := s.db.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var isDef int
	if err := tx.QueryRowContext(ctx,
		`SELECT is_default FROM iam_policy_versions WHERE session_id=? AND policy_arn=? AND version_id=?`,
		sessionID, policyARN, versionID).Scan(&isDef); err != nil {
		return fmt.Errorf("NoSuchEntity: policy version %s not found", versionID)
	}
	if isDef == 1 {
		return fmt.Errorf("DeleteConflict: cannot delete the default policy version %s", versionID)
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM iam_policy_versions WHERE session_id=? AND policy_arn=? AND version_id=? AND is_default=0`, sessionID, policyARN, versionID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("DeleteConflict: cannot delete the default policy version %s", versionID)
	}
	return tx.Commit()
}

func (s *Store) ListEntitiesForPolicy(ctx context.Context, sessionID, accountID, policyARN string) (users, groups, roles []Principal, err error) {
	all, err := s.ListPrincipalsByAccount(ctx, sessionID, accountID, "")
	if err != nil {
		return nil, nil, nil, err
	}
	for _, p := range all {
		matched := false
		for _, a := range p.AttachedPolicies {
			if a == policyARN {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		switch p.Kind {
		case "user":
			users = append(users, p)
		case "group":
			groups = append(groups, p)
		case "role":
			roles = append(roles, p)
		}
	}
	return users, groups, roles, nil
}

func NormalizeOIDCURL(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fmt.Errorf("invalid OIDC provider URL: %s", rawURL)
	}
	return u.Host + strings.TrimRight(u.Path, "/"), nil
}

func (s *Store) CreateOIDCProvider(ctx context.Context, sessionID, accountID, rawURL string, clientIDs, thumbprints []string) (string, error) {
	hostPath, err := NormalizeOIDCURL(rawURL)
	if err != nil {
		return "", err
	}
	arn := fmt.Sprintf("arn:aws:iam::%s:oidc-provider/%s", accountID, hostPath)
	existing, _ := s.GetPrincipal(ctx, sessionID, arn)
	if existing != nil {
		return "", fmt.Errorf("EntityAlreadyExists: OIDC provider %s already exists", arn)
	}
	err = s.savePrincipal(ctx, sessionID, Principal{
		ARN:       arn,
		AccountID: accountID,
		Kind:      "oidc-provider",
		Name:      hostPath,
		OIDC: &OIDCProviderData{
			URL:            strings.TrimRight(strings.TrimSpace(rawURL), "/"),
			ClientIDList:   clientIDs,
			ThumbprintList: thumbprints,
			CreatedAt:      nowStr(),
		},
	})
	return arn, err
}

// SetOIDCPublicKeyPEM stores a PEM-encoded RSA public key on an OIDC provider for RS256 JWT verification.
func (s *Store) SetOIDCPublicKeyPEM(ctx context.Context, sessionID, oidcARN, pemStr string) error {
	p, err := s.GetPrincipal(ctx, sessionID, oidcARN)
	if err != nil || p == nil || p.OIDC == nil {
		return fmt.Errorf("OIDC provider not found: %s", oidcARN)
	}
	p.OIDC.PublicKeyPEM = pemStr
	return s.savePrincipal(ctx, sessionID, *p)
}

func (s *Store) AccountSummary(ctx context.Context, sessionID, accountID string) map[string]int {
	users, _ := s.ListPrincipalsByAccount(ctx, sessionID, accountID, "user")
	groups, _ := s.ListPrincipalsByAccount(ctx, sessionID, accountID, "group")
	roles, _ := s.ListPrincipalsByAccount(ctx, sessionID, accountID, "role")
	oidcs, _ := s.ListPrincipalsByAccount(ctx, sessionID, accountID, "oidc-provider")
	pols, _ := s.ListPoliciesByAccount(ctx, sessionID, accountID)
	var attached, keys int
	for _, u := range users {
		attached += len(u.AttachedPolicies)
		keys += len(u.AccessKeys)
	}
	for _, g := range groups {
		attached += len(g.AttachedPolicies)
	}
	for _, r := range roles {
		attached += len(r.AttachedPolicies)
	}
	return map[string]int{
		"Users":                    len(users),
		"Groups":                   len(groups),
		"Roles":                    len(roles),
		"Policies":                 len(pols),
		"AttachedPoliciesPerUser":  attached,
		"AccessKeysPerUserQuota":   2,
		"AccountAccessKeysPresent": keys,
		"Providers":                len(oidcs),
	}
}

func (s *Store) deletePolicyVersions(ctx context.Context, sessionID, policyARN string) {
	_, _ = s.db.DB().ExecContext(ctx, `DELETE FROM iam_policy_versions WHERE session_id=? AND policy_arn=?`, sessionID, policyARN)
}
