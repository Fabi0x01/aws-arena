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

type Document struct {
	Name            string            `json:"Name"`
	Content         string            `json:"Content"`
	DocumentType    string            `json:"DocumentType"`
	DocumentFormat  string            `json:"DocumentFormat"`
	DocumentVersion string            `json:"DocumentVersion"`
	Owner           string            `json:"Owner"`
	Status          string            `json:"Status"`
	CreatedDate     float64           `json:"CreatedDate"`
	Tags            map[string]string `json:"Tags,omitempty"`
}

func builtInDocuments() []Document {
	now := float64(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).Unix())
	return []Document{
		{Name: "AWS-RunShellScript", DocumentType: "Command", DocumentFormat: "JSON", DocumentVersion: "1", Owner: "Amazon", Status: "Active", CreatedDate: now},
		{Name: "AWS-RunPowerShellScript", DocumentType: "Command", DocumentFormat: "JSON", DocumentVersion: "1", Owner: "Amazon", Status: "Active", CreatedDate: now},
		{Name: "AWS-ConfigureAWSPackage", DocumentType: "Command", DocumentFormat: "JSON", DocumentVersion: "1", Owner: "Amazon", Status: "Active", CreatedDate: now},
	}
}

func (s *Service) saveDocument(ctx context.Context, sid, acct, reg string, doc Document) error {
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx,
		`INSERT INTO ssm_documents (session_id, account_id, region, name, data_json, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, account_id, region, name) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sid, acct, reg, doc.Name, string(raw), time.Now().UTC().Format(time.RFC3339Nano),
	)
	return err
}

func (s *Service) getDocument(ctx context.Context, sid, acct, reg, name string) (*Document, error) {
	for _, b := range builtInDocuments() {
		if b.Name == name {
			cp := b
			return &cp, nil
		}
	}
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM ssm_documents WHERE session_id=? AND account_id=? AND region=? AND name=?`,
		sid, acct, reg, name,
	).Scan(&raw)
	if err != nil {
		return nil, err
	}
	var d Document
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		return nil, err
	}
	return &d, nil
}

func (s *Service) listDocuments(ctx context.Context, sid, acct, reg string) []Document {
	out := builtInDocuments()
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM ssm_documents WHERE session_id=? AND account_id=? AND region=? ORDER BY name`,
		sid, acct, reg,
	)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var d Document
			if json.Unmarshal([]byte(raw), &d) == nil {
				out = append(out, d)
			}
		}
	}
	return out
}

func extractRunShellCommandsFromDoc(content string) []string {
	var parsed struct {
		MainSteps []struct {
			Action string `json:"action"`
			Inputs struct {
				RunCommand []string `json:"runCommand"`
			} `json:"inputs"`
		} `json:"mainSteps"`
	}
	if json.Unmarshal([]byte(content), &parsed) == nil {
		var out []string
		for _, st := range parsed.MainSteps {
			if strings.EqualFold(st.Action, "aws:runShellScript") {
				out = append(out, st.Inputs.RunCommand...)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// HandleAWS intercepts Run Command, Documents, and Fleet Inventory operations;
// Parameter Store falls through (returns false) to Floci.
func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	switch p.Operation {
	case "SendCommand", "GetCommandInvocation", "ListCommands", "ListCommandInvocations",
		"CreateDocument", "GetDocument", "DescribeDocument", "ListDocuments", "UpdateDocument", "DeleteDocument",
		"DescribeInstanceInformation":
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
		var docCmds []string
		if docName != "AWS-RunShellScript" {
			doc, err := s.getDocument(ctx, sid, acct, reg, docName)
			if err != nil || doc == nil {
				writeSSMJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidDocument", "message": "document not found: " + docName})
				return true
			}
			docCmds = extractRunShellCommandsFromDoc(doc.Content)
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
		cmds := append([]string(nil), docCmds...)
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
			writeSSMJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidParameters", "message": "Parameters.commands or document runCommand is required"})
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

	case "CreateDocument":
		name := strings.TrimSpace(str("Name"))
		content := str("Content")
		if name == "" || content == "" {
			writeSSMJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidDocumentContent", "message": "Name and Content are required"})
			return true
		}
		docType := str("DocumentType")
		if docType == "" {
			docType = "Command"
		}
		docFmt := str("DocumentFormat")
		if docFmt == "" {
			docFmt = "JSON"
		}
		doc := Document{
			Name:            name,
			Content:         content,
			DocumentType:    docType,
			DocumentFormat:  docFmt,
			DocumentVersion: "1",
			Owner:           acct,
			Status:          "Active",
			CreatedDate:     float64(time.Now().UTC().Unix()),
		}
		if err := s.saveDocument(ctx, sid, acct, reg, doc); err != nil {
			writeSSMJSON(w, http.StatusInternalServerError, map[string]string{"__type": "InternalServerError", "message": err.Error()})
			return true
		}
		writeSSMJSON(w, http.StatusOK, map[string]any{"DocumentDescription": doc})
		return true

	case "GetDocument":
		name := strings.TrimSpace(str("Name"))
		doc, err := s.getDocument(ctx, sid, acct, reg, name)
		if err != nil || doc == nil {
			writeSSMJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidDocument", "message": "document not found: " + name})
			return true
		}
		writeSSMJSON(w, http.StatusOK, map[string]any{
			"Name":            doc.Name,
			"DocumentVersion": doc.DocumentVersion,
			"Content":         doc.Content,
			"DocumentType":    doc.DocumentType,
			"DocumentFormat":  doc.DocumentFormat,
			"Status":          doc.Status,
		})
		return true

	case "DescribeDocument":
		name := strings.TrimSpace(str("Name"))
		doc, err := s.getDocument(ctx, sid, acct, reg, name)
		if err != nil || doc == nil {
			writeSSMJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidDocument", "message": "document not found: " + name})
			return true
		}
		writeSSMJSON(w, http.StatusOK, map[string]any{"Document": doc})
		return true

	case "ListDocuments":
		docs := s.listDocuments(ctx, sid, acct, reg)
		ids := make([]map[string]any, 0, len(docs))
		for _, d := range docs {
			ids = append(ids, map[string]any{
				"Name":            d.Name,
				"Owner":           d.Owner,
				"DocumentType":    d.DocumentType,
				"DocumentFormat":  d.DocumentFormat,
				"DocumentVersion": d.DocumentVersion,
			})
		}
		writeSSMJSON(w, http.StatusOK, map[string]any{"DocumentIdentifiers": ids})
		return true

	case "UpdateDocument":
		name := strings.TrimSpace(str("Name"))
		doc, err := s.getDocument(ctx, sid, acct, reg, name)
		if err != nil || doc == nil || doc.Owner == "Amazon" {
			writeSSMJSON(w, http.StatusBadRequest, map[string]string{"__type": "InvalidDocument", "message": "custom document not found: " + name})
			return true
		}
		if c := str("Content"); c != "" {
			doc.Content = c
		}
		ver := 1
		_, _ = fmt.Sscanf(doc.DocumentVersion, "%d", &ver)
		doc.DocumentVersion = fmt.Sprintf("%d", ver+1)
		_ = s.saveDocument(ctx, sid, acct, reg, *doc)
		writeSSMJSON(w, http.StatusOK, map[string]any{"DocumentDescription": doc})
		return true

	case "DeleteDocument":
		name := strings.TrimSpace(str("Name"))
		_, _ = s.db.DB().ExecContext(ctx,
			`DELETE FROM ssm_documents WHERE session_id=? AND account_id=? AND region=? AND name=?`,
			sid, acct, reg, name,
		)
		writeSSMJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DescribeInstanceInformation":
		insts, _ := ec2cp.ListTypedByAccount[ec2cp.Instance](ctx, s.ec2Store, sid, acct, "instance")
		out := make([]map[string]any, 0, len(insts))
		for _, inst := range insts {
			if (reg != "" && inst.Region != reg) || inst.State == "terminated" {
				continue
			}
			ping := "ConnectionLost"
			if inst.State == "running" {
				if s.readiness == nil {
					ping = "Online"
				} else if st, _ := s.readiness(ctx, sid, acct, inst.ID); st == http.StatusOK {
					ping = "Online"
				}
			}
			out = append(out, map[string]any{
				"InstanceId":   inst.ID,
				"PingStatus":   ping,
				"PlatformType": "Linux",
				"IPAddress":    inst.PrivateIP,
				"ComputerName": inst.ID,
				"ResourceType": "EC2Instance",
			})
		}
		writeSSMJSON(w, http.StatusOK, map[string]any{"InstanceInformationList": out})
		return true
	}
	return false
}
