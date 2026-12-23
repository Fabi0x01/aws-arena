package orgs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

const (
	FullAWSAccessPolicyID    = "p-FullAWSAccess"
	FullAWSAccessPolicyName  = "FullAWSAccess"
	FullAWSAccessContent     = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"*","Resource":"*"}]}`
	RCPFullAWSAccessPolicyID = "p-FullRCPAccess"
	RCPFullAWSAccessName     = "RCPFullAWSAccess"
	RCPFullAWSAccessContent  = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"*","Resource":"*"}]}`
)

type Store struct {
	db *db.Store
}

func NewStore(d *db.Store) *Store {
	return &Store{db: d}
}

func nowStr() string { return time.Now().UTC().Format(time.RFC3339) }

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Store) putEntity(ctx context.Context, sessionID, kind, id, parentID string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx,
		`INSERT INTO org_entities (session_id, kind, id, parent_id, data_json, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, kind, id) DO UPDATE SET parent_id=excluded.parent_id, data_json=excluded.data_json`,
		sessionID, kind, id, parentID, string(raw), nowStr(),
	)
	return err
}

func (s *Store) getEntity(ctx context.Context, sessionID, kind, id string, out any) (bool, string, error) {
	var raw, parentID string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json, parent_id FROM org_entities WHERE session_id=? AND kind=? AND id=?`,
		sessionID, kind, id,
	).Scan(&raw, &parentID)
	if err == sql.ErrNoRows {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	return true, parentID, json.Unmarshal([]byte(raw), out)
}

func (s *Store) deleteEntity(ctx context.Context, sessionID, kind, id string) error {
	_, err := s.db.DB().ExecContext(ctx, `DELETE FROM org_entities WHERE session_id=? AND kind=? AND id=?`, sessionID, kind, id)
	return err
}

func listEntities[T any](ctx context.Context, s *Store, sessionID, kind, parentFilter string) ([]struct {
	val      T
	parentID string
}, error) {
	q := `SELECT data_json, parent_id FROM org_entities WHERE session_id=? AND kind=?`
	args := []any{sessionID, kind}
	if parentFilter != "" {
		q += ` AND parent_id=?`
		args = append(args, parentFilter)
	}
	q += ` ORDER BY id`
	rows, err := s.db.ReadDB().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []struct {
		val      T
		parentID string
	}
	for rows.Next() {
		var raw, parentID string
		if err := rows.Scan(&raw, &parentID); err != nil {
			return nil, err
		}
		var v T
		if err := json.Unmarshal([]byte(raw), &v); err == nil {
			out = append(out, struct {
				val      T
				parentID string
			}{val: v, parentID: parentID})
		}
	}
	return out, rows.Err()
}

func (s *Store) GetOrganization(ctx context.Context, sessionID string) (*Organization, error) {
	items, err := listEntities[Organization](ctx, s, sessionID, "org", "")
	if err != nil || len(items) == 0 {
		return nil, err
	}
	cp := items[0].val
	return &cp, nil
}

func (s *Store) GetRoot(ctx context.Context, sessionID string) (*Root, error) {
	items, err := listEntities[Root](ctx, s, sessionID, "root", "")
	if err != nil || len(items) == 0 {
		return nil, err
	}
	cp := items[0].val
	return &cp, nil
}

func (s *Store) ListRoots(ctx context.Context, sessionID string) ([]Root, error) {
	items, err := listEntities[Root](ctx, s, sessionID, "root", "")
	if err != nil {
		return nil, err
	}
	out := make([]Root, 0, len(items))
	for _, it := range items {
		out = append(out, it.val)
	}
	return out, nil
}

func (s *Store) GetOU(ctx context.Context, sessionID, ouID string) (*OrganizationalUnit, error) {
	var ou OrganizationalUnit
	ok, parentID, err := s.getEntity(ctx, sessionID, "ou", ouID, &ou)
	if err != nil || !ok {
		return nil, err
	}
	ou.ParentID = parentID
	return &ou, nil
}

func (s *Store) ListOUs(ctx context.Context, sessionID, parentID string) ([]OrganizationalUnit, error) {
	items, err := listEntities[OrganizationalUnit](ctx, s, sessionID, "ou", parentID)
	if err != nil {
		return nil, err
	}
	out := make([]OrganizationalUnit, 0, len(items))
	for _, it := range items {
		v := it.val
		v.ParentID = it.parentID
		out = append(out, v)
	}
	return out, nil
}

func (s *Store) GetAccount(ctx context.Context, sessionID, accountID string) (*Account, error) {
	var a Account
	ok, parentID, err := s.getEntity(ctx, sessionID, "account", accountID, &a)
	if err != nil || !ok {
		return nil, err
	}
	a.ParentID = parentID
	return &a, nil
}

func (s *Store) AccountExists(ctx context.Context, sessionID, accountID string) bool {
	a, err := s.GetAccount(ctx, sessionID, accountID)
	return err == nil && a != nil
}

// AccountActive returns true only if the account exists and is not SUSPENDED.
func (s *Store) AccountActive(ctx context.Context, sessionID, accountID string) bool {
	a, err := s.GetAccount(ctx, sessionID, accountID)
	return err == nil && a != nil && !strings.EqualFold(a.Status, "SUSPENDED")
}

func (s *Store) ListAllAccounts(ctx context.Context, sessionID string) ([]Account, error) {
	return s.ListAccountsForParent(ctx, sessionID, "")
}

func (s *Store) ListAccountsForParent(ctx context.Context, sessionID, parentID string) ([]Account, error) {
	items, err := listEntities[Account](ctx, s, sessionID, "account", parentID)
	if err != nil {
		return nil, err
	}
	out := make([]Account, 0, len(items))
	for _, it := range items {
		v := it.val
		v.ParentID = it.parentID
		out = append(out, v)
	}
	return out, nil
}

// ListAccountsUnderTarget recursively returns all accounts attached to targetID (Root, OU, or Account).
func (s *Store) ListAccountsUnderTarget(ctx context.Context, sessionID, targetID string) ([]Account, error) {
	if strings.HasPrefix(targetID, "arn:") {
		parts := strings.Split(targetID, "/")
		targetID = parts[len(parts)-1]
	}
	if acc, err := s.GetAccount(ctx, sessionID, targetID); err == nil && acc != nil {
		return []Account{*acc}, nil
	}
	direct, err := s.ListAccountsForParent(ctx, sessionID, targetID)
	if err != nil {
		return nil, err
	}
	out := append([]Account(nil), direct...)
	childOUs, err := s.ListOUs(ctx, sessionID, targetID)
	if err != nil {
		return nil, err
	}
	for _, ou := range childOUs {
		sub, err := s.ListAccountsUnderTarget(ctx, sessionID, ou.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, sub...)
	}
	return out, nil
}

func (s *Store) NextAccountID(ctx context.Context, sessionID string) string {
	accts, _ := s.ListAllAccounts(ctx, sessionID)
	used := map[string]bool{}
	for _, a := range accts {
		used[a.ID] = true
	}
	for _, cand := range []string{"222222222222", "333333333333", "444444444444", "555555555555", "666666666666", "777777777777", "888888888888", "999999999999"} {
		if !used[cand] {
			return cand
		}
	}
	for {
		n, _ := rand.Int(rand.Reader, big.NewInt(899999999999))
		cand := fmt.Sprintf("%012d", 100000000000+n.Int64())
		if !used[cand] {
			return cand
		}
	}
}

func (s *Store) PutPolicy(ctx context.Context, sessionID string, pol Policy) error {
	raw, err := json.Marshal(pol)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx,
		`INSERT INTO org_policies (session_id, id, name, policy_type, data_json, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, id) DO UPDATE SET name=excluded.name, data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sessionID, pol.PolicySummary.ID, pol.PolicySummary.Name, pol.PolicySummary.Type, string(raw), nowStr(),
	)
	return err
}

func (s *Store) GetPolicy(ctx context.Context, sessionID, policyID string) (*Policy, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM org_policies WHERE session_id=? AND id=?`, sessionID, policyID,
	).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var pol Policy
	if err := json.Unmarshal([]byte(raw), &pol); err != nil {
		return nil, err
	}
	return &pol, nil
}

func (s *Store) DeletePolicy(ctx context.Context, sessionID, policyID string) error {
	_, _ = s.db.DB().ExecContext(ctx, `DELETE FROM org_policy_attachments WHERE session_id=? AND policy_id=?`, sessionID, policyID)
	_, err := s.db.DB().ExecContext(ctx, `DELETE FROM org_policies WHERE session_id=? AND id=?`, sessionID, policyID)
	return err
}

func (s *Store) ListPolicies(ctx context.Context, sessionID, policyType string) ([]Policy, error) {
	q := `SELECT data_json FROM org_policies WHERE session_id=?`
	args := []any{sessionID}
	if policyType != "" {
		q += ` AND policy_type=?`
		args = append(args, policyType)
	}
	q += ` ORDER BY id`
	rows, err := s.db.ReadDB().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Policy
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var pol Policy
		if err := json.Unmarshal([]byte(raw), &pol); err == nil {
			out = append(out, pol)
		}
	}
	return out, rows.Err()
}

func (s *Store) AttachPolicy(ctx context.Context, sessionID, policyID, targetID string) error {
	_, err := s.db.DB().ExecContext(ctx,
		`INSERT OR IGNORE INTO org_policy_attachments (session_id, policy_id, target_id) VALUES (?, ?, ?)`,
		sessionID, policyID, targetID,
	)
	return err
}

func (s *Store) DetachPolicy(ctx context.Context, sessionID, policyID, targetID string) error {
	_, err := s.db.DB().ExecContext(ctx,
		`DELETE FROM org_policy_attachments WHERE session_id=? AND policy_id=? AND target_id=?`,
		sessionID, policyID, targetID,
	)
	return err
}

func (s *Store) ListAttachments(ctx context.Context, sessionID string) ([]Attachment, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT policy_id, target_id FROM org_policy_attachments WHERE session_id=? ORDER BY policy_id, target_id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Attachment
	for rows.Next() {
		var a Attachment
		if err := rows.Scan(&a.PolicyID, &a.TargetID); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) ListPolicyIDsForTarget(ctx context.Context, sessionID, targetID string) ([]string, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT policy_id FROM org_policy_attachments WHERE session_id=? AND target_id=? ORDER BY policy_id`, sessionID, targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var pid string
		if err := rows.Scan(&pid); err != nil {
			return nil, err
		}
		out = append(out, pid)
	}
	return out, rows.Err()
}

func (s *Store) ListTargetIDsForPolicy(ctx context.Context, sessionID, policyID string) ([]string, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT target_id FROM org_policy_attachments WHERE session_id=? AND policy_id=? ORDER BY target_id`, sessionID, policyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var tid string
		if err := rows.Scan(&tid); err != nil {
			return nil, err
		}
		out = append(out, tid)
	}
	return out, rows.Err()
}

// ResolveSCPChain returns the Management Account ID and ordered SCP policy levels from Root down to accountID.
// For the Management Account itself (or when no Organization exists), levels is nil.
func (s *Store) ResolveSCPChain(ctx context.Context, sessionID, accountID string) (string, [][]iam.PolicyDoc, error) {
	org, err := s.GetOrganization(ctx, sessionID)
	if err != nil || org == nil {
		return "", nil, err
	}
	if accountID == org.MasterAccountID {
		return org.MasterAccountID, nil, nil
	}
	acct, err := s.GetAccount(ctx, sessionID, accountID)
	if err != nil {
		return org.MasterAccountID, nil, err
	}
	if acct == nil {
		// Fail closed for unknown non-management accounts via a synthetic empty SCP level.
		return org.MasterAccountID, [][]iam.PolicyDoc{{}}, nil
	}
	if root, _ := s.GetRoot(ctx, sessionID); root != nil {
		scpEnabled := false
		for _, pt := range root.PolicyTypes {
			if pt.Type == "SERVICE_CONTROL_POLICY" && pt.Status == "ENABLED" {
				scpEnabled = true
				break
			}
		}
		if !scpEnabled {
			return org.MasterAccountID, nil, nil
		}
	}

	// Build ancestry chain from account -> parent OU(s) -> root, then reverse so Root is index 0.
	chain := []string{acct.ID}
	cur := acct.ParentID
	seen := map[string]bool{acct.ID: true}
	for cur != "" && !seen[cur] {
		seen[cur] = true
		chain = append(chain, cur)
		if strings.HasPrefix(cur, "r-") {
			break
		}
		ou, err := s.GetOU(ctx, sessionID, cur)
		if err != nil || ou == nil {
			break
		}
		cur = ou.ParentID
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}

	var levels [][]iam.PolicyDoc
	for _, targetID := range chain {
		pids, err := s.ListPolicyIDsForTarget(ctx, sessionID, targetID)
		if err != nil {
			return org.MasterAccountID, nil, err
		}
		sort.Strings(pids)
		var docs []iam.PolicyDoc
		for _, pid := range pids {
			pol, err := s.GetPolicy(ctx, sessionID, pid)
			if err != nil || pol == nil || pol.PolicySummary.Type != "SERVICE_CONTROL_POLICY" {
				continue
			}
			var doc iam.PolicyDoc
			if json.Unmarshal([]byte(pol.Content), &doc) == nil {
				docs = append(docs, doc)
			}
		}
		levels = append(levels, docs)
	}
	return org.MasterAccountID, levels, nil
}

// ListAllOUs returns every OU in the session.
func (s *Store) ListAllOUs(ctx context.Context, sessionID string) ([]OrganizationalUnit, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json, parent_id FROM org_entities WHERE session_id=? AND kind='ou' ORDER BY id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]OrganizationalUnit, 0)
	for rows.Next() {
		var raw, pid string
		if err := rows.Scan(&raw, &pid); err != nil {
			return nil, err
		}
		var ou OrganizationalUnit
		if json.Unmarshal([]byte(raw), &ou) == nil {
			ou.ParentID = pid
			out = append(out, ou)
		}
	}
	return out, rows.Err()
}

// ResolveOrgPath returns the canonical AWS Organizations path for accountID ending with '/',
// e.g. "o-abcde/r-1234/ou-1234-5678/". Returns "" if no organization or account is found.
func (s *Store) ResolveOrgPath(ctx context.Context, sessionID, accountID string) string {
	org, err := s.GetOrganization(ctx, sessionID)
	if err != nil || org == nil {
		return ""
	}
	acct, err := s.GetAccount(ctx, sessionID, accountID)
	if err != nil || acct == nil {
		return ""
	}
	var chain []string
	cur := acct.ParentID
	seen := map[string]bool{acct.ID: true}
	for cur != "" && !seen[cur] {
		seen[cur] = true
		chain = append(chain, cur)
		if strings.HasPrefix(cur, "r-") {
			break
		}
		ou, err := s.GetOU(ctx, sessionID, cur)
		if err != nil || ou == nil {
			break
		}
		cur = ou.ParentID
	}
	if len(chain) == 0 {
		if root, _ := s.GetRoot(ctx, sessionID); root != nil {
			chain = []string{root.ID}
		} else {
			return org.ID + "/"
		}
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return org.ID + "/" + strings.Join(chain, "/") + "/"
}

// ResolveRCPChain mirrors ResolveSCPChain for RESOURCE_CONTROL_POLICY documents.
// Returns (mgmtAccountID, nil, nil) for the management account or when RCP is not enabled on Root.
func (s *Store) ResolveRCPChain(ctx context.Context, sessionID, accountID string) (string, [][]iam.PolicyDoc, error) {
	org, err := s.GetOrganization(ctx, sessionID)
	if err != nil || org == nil {
		return "", nil, err
	}
	if accountID == "" || accountID == org.MasterAccountID {
		return org.MasterAccountID, nil, nil
	}
	root, _ := s.GetRoot(ctx, sessionID)
	rcpEnabled := false
	if root != nil {
		for _, pt := range root.PolicyTypes {
			if pt.Type == "RESOURCE_CONTROL_POLICY" && pt.Status == "ENABLED" {
				rcpEnabled = true
				break
			}
		}
	}
	if !rcpEnabled {
		return org.MasterAccountID, nil, nil
	}
	acct, err := s.GetAccount(ctx, sessionID, accountID)
	if err != nil {
		return org.MasterAccountID, nil, err
	}
	if acct == nil {
		return org.MasterAccountID, nil, nil
	}

	chain := []string{acct.ID}
	cur := acct.ParentID
	seen := map[string]bool{acct.ID: true}
	for cur != "" && !seen[cur] {
		seen[cur] = true
		chain = append(chain, cur)
		if strings.HasPrefix(cur, "r-") {
			break
		}
		ou, err := s.GetOU(ctx, sessionID, cur)
		if err != nil || ou == nil {
			break
		}
		cur = ou.ParentID
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}

	var levels [][]iam.PolicyDoc
	for _, targetID := range chain {
		pids, err := s.ListPolicyIDsForTarget(ctx, sessionID, targetID)
		if err != nil {
			return org.MasterAccountID, nil, err
		}
		sort.Strings(pids)
		var docs []iam.PolicyDoc
		for _, pid := range pids {
			pol, err := s.GetPolicy(ctx, sessionID, pid)
			if err != nil || pol == nil || pol.PolicySummary.Type != "RESOURCE_CONTROL_POLICY" {
				continue
			}
			var doc iam.PolicyDoc
			if json.Unmarshal([]byte(pol.Content), &doc) == nil {
				docs = append(docs, doc)
			}
		}
		levels = append(levels, docs)
	}
	return org.MasterAccountID, levels, nil
}
