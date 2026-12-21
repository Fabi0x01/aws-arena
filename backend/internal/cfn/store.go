package cfn

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

var (
	ErrStackNotFound     = errors.New("stack not found")
	ErrChangeSetNotFound = errors.New("change set not found")
)

type StackParam struct {
	ParameterKey   string `json:"ParameterKey"`
	ParameterValue string `json:"ParameterValue"`
}

type StackOutput struct {
	OutputKey   string `json:"OutputKey"`
	OutputValue string `json:"OutputValue"`
	Description string `json:"Description,omitempty"`
	ExportName  string `json:"ExportName,omitempty"`
}

type StackTag struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

type ResourceDrift struct {
	StackId                  string `json:"StackId"`
	LogicalResourceId        string `json:"LogicalResourceId"`
	PhysicalResourceId       string `json:"PhysicalResourceId"`
	ResourceType             string `json:"ResourceType"`
	ExpectedProperties       string `json:"ExpectedProperties"`
	ActualProperties         string `json:"ActualProperties"`
	StackResourceDriftStatus string `json:"StackResourceDriftStatus"` // IN_SYNC | MODIFIED | DELETED
}

type Stack struct {
	StackId                     string          `json:"StackId"`
	StackName                   string          `json:"StackName"`
	StackStatus                 string          `json:"StackStatus"`
	StackStatusReason           string          `json:"StackStatusReason,omitempty"`
	Description                 string          `json:"Description,omitempty"`
	CreationTime                string          `json:"CreationTime"`
	LastUpdatedTime             string          `json:"LastUpdatedTime,omitempty"`
	RoleARN                     string          `json:"RoleARN,omitempty"`
	Capabilities                []string        `json:"Capabilities,omitempty"`
	Parameters                  []StackParam    `json:"Parameters,omitempty"`
	Outputs                     []StackOutput   `json:"Outputs,omitempty"`
	Tags                        []StackTag      `json:"Tags,omitempty"`
	EnableTerminationProtection bool            `json:"EnableTerminationProtection,omitempty"`
	StackPolicyBody             string          `json:"StackPolicyBody,omitempty"`
	DriftStatus                 string          `json:"DriftStatus,omitempty"`
	DriftDetectionID            string          `json:"DriftDetectionID,omitempty"`
	Drifts                      []ResourceDrift `json:"Drifts,omitempty"`
	TemplateBody                string          `json:"-"`

	SessionID string `json:"-"`
	AccountID string `json:"-"`
	Region    string `json:"-"`
}

type StackResource struct {
	StackId              string         `json:"StackId"`
	StackName            string         `json:"StackName"`
	LogicalResourceId    string         `json:"LogicalResourceId"`
	PhysicalResourceId   string         `json:"PhysicalResourceId"`
	ResourceType         string         `json:"ResourceType"`
	ResourceStatus       string         `json:"ResourceStatus"`
	ResourceStatusReason string         `json:"ResourceStatusReason,omitempty"`
	Timestamp            string         `json:"Timestamp"`
	Attrs                map[string]any `json:"Attrs,omitempty"`
	Props                map[string]any `json:"Props,omitempty"`
}

type StackEvent struct {
	EventId              string `json:"EventId"`
	StackId              string `json:"StackId"`
	StackName            string `json:"StackName"`
	LogicalResourceId    string `json:"LogicalResourceId"`
	PhysicalResourceId   string `json:"PhysicalResourceId,omitempty"`
	ResourceType         string `json:"ResourceType"`
	ResourceStatus       string `json:"ResourceStatus"`
	ResourceStatusReason string `json:"ResourceStatusReason,omitempty"`
	Timestamp            string `json:"Timestamp"`
	Seq                  int64  `json:"Seq"`
}

type ResourceChange struct {
	Action             string `json:"Action"` // Add | Modify | Remove
	LogicalResourceId  string `json:"LogicalResourceId"`
	PhysicalResourceId string `json:"PhysicalResourceId,omitempty"`
	ResourceType       string `json:"ResourceType"`
	Replacement        string `json:"Replacement,omitempty"`
}

type ChangeSet struct {
	ChangeSetId     string           `json:"ChangeSetId"`
	ChangeSetName   string           `json:"ChangeSetName"`
	StackId         string           `json:"StackId"`
	StackName       string           `json:"StackName"`
	Status          string           `json:"Status"`
	StatusReason    string           `json:"StatusReason,omitempty"`
	ExecutionStatus string           `json:"ExecutionStatus"`
	Description     string           `json:"Description,omitempty"`
	CreationTime    string           `json:"CreationTime"`
	Parameters      []StackParam     `json:"Parameters,omitempty"`
	Capabilities    []string         `json:"Capabilities,omitempty"`
	Changes         []ResourceChange `json:"Changes,omitempty"`
	ChangeSetType   string           `json:"ChangeSetType,omitempty"`
	TemplateBody    string           `json:"-"`
}

type Store struct {
	db *db.Store
}

func NewStore(d *db.Store) *Store { return &Store{db: d} }

func (s *Store) PutStack(ctx context.Context, st *Stack) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = s.db.WriteDB().ExecContext(ctx, `
		INSERT INTO cfn_stacks (session_id, account_id, region, stack_id, stack_name, status, data_json, template_body, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, stack_id) DO UPDATE SET
			status=excluded.status, data_json=excluded.data_json, template_body=excluded.template_body, updated_at=excluded.updated_at
	`, st.SessionID, st.AccountID, st.Region, st.StackId, st.StackName, st.StackStatus, string(raw), st.TemplateBody, st.CreationTime, now)
	return err
}

func (s *Store) GetStack(ctx context.Context, sid, acct, reg, nameOrID string) (*Stack, error) {
	var stackAcct, stackReg, raw, tpl string
	var err error
	if len(nameOrID) > 4 && nameOrID[:4] == "arn:" {
		err = s.db.ReadDB().QueryRowContext(ctx,
			`SELECT account_id, region, data_json, template_body FROM cfn_stacks WHERE session_id=? AND stack_id=?`,
			sid, nameOrID,
		).Scan(&stackAcct, &stackReg, &raw, &tpl)
	} else {
		err = s.db.ReadDB().QueryRowContext(ctx,
			`SELECT account_id, region, data_json, template_body FROM cfn_stacks WHERE session_id=? AND account_id=? AND region=? AND stack_name=? AND status != 'DELETE_COMPLETE' ORDER BY created_at DESC LIMIT 1`,
			sid, acct, reg, nameOrID,
		).Scan(&stackAcct, &stackReg, &raw, &tpl)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrStackNotFound
	}
	if err != nil {
		return nil, err
	}
	var st Stack
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return nil, err
	}
	st.TemplateBody = tpl
	st.SessionID, st.AccountID, st.Region = sid, stackAcct, stackReg
	return &st, nil
}

func (s *Store) ListStacks(ctx context.Context, sid, acct, reg string, includeDeleted bool) ([]*Stack, error) {
	q := `SELECT data_json, template_body FROM cfn_stacks WHERE session_id=? AND account_id=? AND region=?`
	if !includeDeleted {
		q += ` AND status != 'DELETE_COMPLETE'`
	}
	q += ` ORDER BY created_at DESC`
	rows, err := s.db.ReadDB().QueryContext(ctx, q, sid, acct, reg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Stack
	for rows.Next() {
		var raw, tpl string
		if err := rows.Scan(&raw, &tpl); err != nil {
			return nil, err
		}
		var st Stack
		if json.Unmarshal([]byte(raw), &st) != nil {
			continue
		}
		st.TemplateBody = tpl
		st.SessionID, st.AccountID, st.Region = sid, acct, reg
		out = append(out, &st)
	}
	return out, rows.Err()
}

func (s *Store) PutResource(ctx context.Context, sid string, res *StackResource) error {
	raw, _ := json.Marshal(res)
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.WriteDB().ExecContext(ctx, `
		INSERT INTO cfn_stack_resources (session_id, stack_id, logical_id, physical_id, resource_type, status, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, stack_id, logical_id) DO UPDATE SET
			physical_id=excluded.physical_id, resource_type=excluded.resource_type, status=excluded.status, data_json=excluded.data_json, updated_at=excluded.updated_at
	`, sid, res.StackId, res.LogicalResourceId, res.PhysicalResourceId, res.ResourceType, res.ResourceStatus, string(raw), now)
	return err
}

func (s *Store) DeleteResource(ctx context.Context, sid, stackID, logicalID string) error {
	_, err := s.db.WriteDB().ExecContext(ctx, `DELETE FROM cfn_stack_resources WHERE session_id=? AND stack_id=? AND logical_id=?`, sid, stackID, logicalID)
	return err
}

func (s *Store) ListResources(ctx context.Context, sid, stackID string) ([]*StackResource, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM cfn_stack_resources WHERE session_id=? AND stack_id=? ORDER BY logical_id`,
		sid, stackID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*StackResource
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var r StackResource
		if json.Unmarshal([]byte(raw), &r) != nil {
			continue
		}
		out = append(out, &r)
	}
	return out, rows.Err()
}

func (s *Store) AppendEvent(ctx context.Context, sid string, ev *StackEvent) error {
	var maxSeq sql.NullInt64
	_ = s.db.ReadDB().QueryRowContext(ctx,
		`SELECT MAX(seq) FROM cfn_stack_events WHERE session_id=? AND stack_id=?`,
		sid, ev.StackId,
	).Scan(&maxSeq)
	ev.Seq = maxSeq.Int64 + 1
	raw, _ := json.Marshal(ev)
	_, err := s.db.WriteDB().ExecContext(ctx, `
		INSERT INTO cfn_stack_events (session_id, stack_id, event_id, seq, data_json, timestamp)
		VALUES (?, ?, ?, ?, ?, ?)
	`, sid, ev.StackId, ev.EventId, ev.Seq, string(raw), ev.Timestamp)
	return err
}

func (s *Store) ListEvents(ctx context.Context, sid, stackID string) ([]*StackEvent, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM cfn_stack_events WHERE session_id=? AND stack_id=? ORDER BY seq DESC`,
		sid, stackID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*StackEvent
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var e StackEvent
		if json.Unmarshal([]byte(raw), &e) != nil {
			continue
		}
		out = append(out, &e)
	}
	return out, rows.Err()
}

func (s *Store) PutChangeSet(ctx context.Context, sid string, cs *ChangeSet) error {
	raw, _ := json.Marshal(cs)
	_, err := s.db.WriteDB().ExecContext(ctx, `
		INSERT INTO cfn_change_sets (session_id, stack_id, change_set_id, change_set_name, data_json, template_body, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, change_set_id) DO UPDATE SET
			data_json=excluded.data_json, template_body=excluded.template_body
	`, sid, cs.StackId, cs.ChangeSetId, cs.ChangeSetName, string(raw), cs.TemplateBody, cs.CreationTime)
	return err
}

func (s *Store) GetChangeSet(ctx context.Context, sid, stackID, nameOrID string) (*ChangeSet, error) {
	var raw, tpl string
	var err error
	if len(nameOrID) > 4 && nameOrID[:4] == "arn:" {
		err = s.db.ReadDB().QueryRowContext(ctx,
			`SELECT data_json, template_body FROM cfn_change_sets WHERE session_id=? AND change_set_id=?`,
			sid, nameOrID,
		).Scan(&raw, &tpl)
	} else {
		err = s.db.ReadDB().QueryRowContext(ctx,
			`SELECT data_json, template_body FROM cfn_change_sets WHERE session_id=? AND stack_id=? AND change_set_name=?`,
			sid, stackID, nameOrID,
		).Scan(&raw, &tpl)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrChangeSetNotFound
	}
	if err != nil {
		return nil, err
	}
	var cs ChangeSet
	if err := json.Unmarshal([]byte(raw), &cs); err != nil {
		return nil, err
	}
	cs.TemplateBody = tpl
	return &cs, nil
}

func (s *Store) ListChangeSets(ctx context.Context, sid, stackID string) ([]*ChangeSet, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json, template_body FROM cfn_change_sets WHERE session_id=? AND stack_id=? ORDER BY created_at DESC`,
		sid, stackID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ChangeSet
	for rows.Next() {
		var raw, tpl string
		if err := rows.Scan(&raw, &tpl); err != nil {
			return nil, err
		}
		var cs ChangeSet
		if json.Unmarshal([]byte(raw), &cs) != nil {
			continue
		}
		cs.TemplateBody = tpl
		out = append(out, &cs)
	}
	return out, rows.Err()
}

func (s *Store) DeleteChangeSet(ctx context.Context, sid, csID string) error {
	_, err := s.db.WriteDB().ExecContext(ctx, `DELETE FROM cfn_change_sets WHERE session_id=? AND change_set_id=?`, sid, csID)
	return err
}
