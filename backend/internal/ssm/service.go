package ssm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const maxOutputBytes = 64 * 1024

type ReadinessFunc func(ctx context.Context, sid, acct, instanceID string) (int, string)

type CommandInvocation struct {
	CommandID             string `json:"CommandId"`
	InstanceID            string `json:"InstanceId"`
	DocumentName          string `json:"DocumentName"`
	Status                string `json:"Status"` // Success | Failed
	ResponseCode          int    `json:"ResponseCode"`
	StandardOutputContent string `json:"StandardOutputContent"`
	StandardErrorContent  string `json:"StandardErrorContent"`
	ExecutionElapsedTime  string `json:"ExecutionElapsedTime"`
}

type Command struct {
	CommandID          string              `json:"CommandId"`
	AccountID          string              `json:"AccountId"`
	Region             string              `json:"Region"`
	DocumentName       string              `json:"DocumentName"`
	Comment            string              `json:"Comment,omitempty"`
	InstanceIDs        []string            `json:"InstanceIds"`
	Commands           []string            `json:"Commands"`
	Status             string              `json:"Status"` // Success | Failed
	RequestedDateTime  float64             `json:"RequestedDateTime"`
	CommandInvocations []CommandInvocation `json:"CommandInvocations"`
}

type Service struct {
	db        *db.Store
	docker    dockerctl.Client
	ec2Store  *ec2cp.Store
	readiness ReadinessFunc
}

func NewService(d *db.Store, docker dockerctl.Client, ec2Store *ec2cp.Store, readiness ReadinessFunc) *Service {
	return &Service{db: d, docker: docker, ec2Store: ec2Store, readiness: readiness}
}

func newCmdID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("cmd-%s", hex.EncodeToString(b))
}

func truncate(s string) string {
	if len(s) > maxOutputBytes {
		return s[:maxOutputBytes] + "\n...[truncated]"
	}
	return s
}

func (s *Service) saveCommand(ctx context.Context, sid string, c Command) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx,
		`INSERT INTO ssm_commands (session_id, account_id, region, command_id, data_json, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, command_id) DO UPDATE SET data_json=excluded.data_json`,
		sid, c.AccountID, c.Region, c.CommandID, string(raw), time.Now().UTC().Format(time.RFC3339Nano),
	)
	return err
}

func (s *Service) getCommand(ctx context.Context, sid, acct, reg, cmdID string) (*Command, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM ssm_commands WHERE session_id=? AND account_id=? AND region=? AND command_id=?`,
		sid, acct, reg, cmdID,
	).Scan(&raw)
	if err != nil {
		return nil, err
	}
	var c Command
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *Service) ListCommands(ctx context.Context, sid, acct, reg string) ([]Command, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM ssm_commands WHERE session_id=? AND account_id=? AND region=? ORDER BY created_at DESC LIMIT 50`,
		sid, acct, reg,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Command{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		var c Command
		if json.Unmarshal([]byte(raw), &c) == nil {
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

func writeSSMJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// HandleAWS intercepts ONLY Run Command operations; Parameter Store falls through (returns false) to aws-emulator.
func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	switch p.Operation {
	case "SendCommand", "GetCommandInvocation", "ListCommands", "ListCommandInvocations":
	default:
		return false
	}
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	var body map[string]any
	if len(p.RawBody) > 0 {
		_ = json.Unmarshal(p.RawBody, &body)
	}
	str := func(k string) string {
		v, _ := body[k].(string)
		return v
	}

	switch p.Operation {
	case "SendCommand":
		docName := str("DocumentName")
		if docName == "" {
			docName = "AWS-RunShellScript"
		}
		if docName != "AWS-RunShellScript" {
			writeSSMJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidDocument", "message": "only AWS-RunShellScript is supported locally"})
			return true
		}
		var instIDs []string
		seenInst := map[string]bool{}
		if arr, ok := body["InstanceIds"].([]any); ok {
			for _, it := range arr {
				if id, ok := it.(string); ok && id != "" && !seenInst[id] {
					seenInst[id] = true
					instIDs = append(instIDs, id)
				}
			}
		}
		if len(instIDs) == 0 {
			writeSSMJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidInstanceId", "message": "InstanceIds is required"})
			return true
		}
		var cmds []string
		if params, ok := body["Parameters"].(map[string]any); ok {
			if arr, ok := params["commands"].([]any); ok {
				for _, it := range arr {
					if line, ok := it.(string); ok {
						cmds = append(cmds, line)
					}
				}
			}
		}
		if len(cmds) == 0 {
			writeSSMJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidParameters", "message": "Parameters.commands is required"})
			return true
		}

		// Validate all target instances belong to (session, account, region) before executing.
		instObjs := make([]ec2cp.Instance, 0, len(instIDs))
		for _, id := range instIDs {
			var inst ec2cp.Instance
			found, err := s.ec2Store.Get(ctx, sid, "instance", id, &inst)
			if err != nil || !found || inst.AccountID != acct || (reg != "" && inst.Region != reg) {
				writeSSMJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidInstanceId", "message": "instance not found: " + id})
				return true
			}
			instObjs = append(instObjs, inst)
		}

		cmdID := newCmdID()
		script := strings.Join(cmds, "\n")
		overall := "Success"
		invs := make([]CommandInvocation, 0, len(instObjs))
		for _, inst := range instObjs {
			inv := CommandInvocation{
				CommandID:    cmdID,
				InstanceID:   inst.ID,
				DocumentName: docName,
				Status:       "Success",
			}
			start := time.Now()
			if s.readiness != nil {
				if st, reason := s.readiness(ctx, sid, acct, inst.ID); st != http.StatusOK {
					inv.Status = "Failed"
					inv.ResponseCode = st
					inv.StandardErrorContent = reason
					overall = "Failed"
					inv.ExecutionElapsedTime = time.Since(start).Round(time.Millisecond).String()
					invs = append(invs, inv)
					continue
				}
			}
			if inst.State != "running" || inst.ContainerID == "" || s.docker == nil {
				inv.Status = "Failed"
				inv.ResponseCode = 1
				inv.StandardErrorContent = "instance container is not running"
				overall = "Failed"
				inv.ExecutionElapsedTime = time.Since(start).Round(time.Millisecond).String()
				invs = append(invs, inv)
				continue
			}
			execCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			stdout, stderr, code, execErr := s.docker.Exec(execCtx, inst.ContainerID, []string{"sh", "-c", script})
			cancel()
			inv.StandardOutputContent = truncate(stdout)
			inv.StandardErrorContent = truncate(stderr)
			inv.ResponseCode = code
			if execErr != nil || code != 0 {
				inv.Status = "Failed"
				if execErr != nil && inv.StandardErrorContent == "" {
					inv.StandardErrorContent = execErr.Error()
				}
				overall = "Failed"
			}
			inv.ExecutionElapsedTime = time.Since(start).Round(time.Millisecond).String()
			invs = append(invs, inv)
		}

		c := Command{
			CommandID:          cmdID,
			AccountID:          acct,
			Region:             reg,
			DocumentName:       docName,
			Comment:            str("Comment"),
			InstanceIDs:        instIDs,
			Commands:           cmds,
			Status:             overall,
			RequestedDateTime:  float64(time.Now().UTC().Unix()),
			CommandInvocations: invs,
		}
		if err := s.saveCommand(ctx, sid, c); err != nil {
			writeSSMJSON(w, http.StatusInternalServerError, map[string]string{"__type": "InternalServerError", "message": err.Error()})
			return true
		}
		writeSSMJSON(w, http.StatusOK, map[string]any{"Command": c})
		return true

	case "GetCommandInvocation":
		cmdID := str("CommandId")
		instID := str("InstanceId")
		c, err := s.getCommand(ctx, sid, acct, reg, cmdID)
		if err != nil || c == nil {
			writeSSMJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvocationDoesNotExist", "message": "command not found"})
			return true
		}
		for _, inv := range c.CommandInvocations {
			if inv.InstanceID == instID {
				writeSSMJSON(w, http.StatusOK, inv)
				return true
			}
		}
		writeSSMJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvocationDoesNotExist", "message": "invocation not found"})
		return true

	case "ListCommands":
		cmdID := str("CommandId")
		if cmdID != "" {
			if c, err := s.getCommand(ctx, sid, acct, reg, cmdID); err == nil && c != nil {
				writeSSMJSON(w, http.StatusOK, map[string]any{"Commands": []Command{*c}})
				return true
			}
			writeSSMJSON(w, http.StatusOK, map[string]any{"Commands": []Command{}})
			return true
		}
		list, _ := s.ListCommands(ctx, sid, acct, reg)
		writeSSMJSON(w, http.StatusOK, map[string]any{"Commands": list})
		return true

	case "ListCommandInvocations":
		cmdID := str("CommandId")
		instID := str("InstanceId")
		var invs []CommandInvocation
		list, _ := s.ListCommands(ctx, sid, acct, reg)
		for _, c := range list {
			if cmdID != "" && c.CommandID != cmdID {
				continue
			}
			for _, inv := range c.CommandInvocations {
				if instID != "" && inv.InstanceID != instID {
					continue
				}
				invs = append(invs, inv)
			}
		}
		if invs == nil {
			invs = []CommandInvocation{}
		}
		writeSSMJSON(w, http.StatusOK, map[string]any{"CommandInvocations": invs})
		return true
	}
	return false
}
