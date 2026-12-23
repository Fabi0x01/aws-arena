package controltower

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

var (
	ErrControlNotFound = errors.New("ResourceNotFoundException: control identifier not in catalog")
	ErrLZNotFound      = errors.New("ResourceNotFoundException: landing zone not found")
	ErrInvalidTarget   = errors.New("ValidationException: missing targetIdentifier or controlIdentifier")
	awsRegionRe        = regexp.MustCompile(`^[a-z]{2}(?:-[a-z]+)+-\d+$`)
)

type Service struct {
	db             *db.Store
	orgs           *orgs.Service
	ec2Store       *ec2cp.Store
	iamStore       *iam.Store
	onWarm         func(ctx context.Context, sessionID, accountID, region string)
	onBaselineHook func(ctx context.Context, sessionID, acct, baselineName, ouID string)
}

func NewService(d *db.Store, orgsSvc *orgs.Service, ec2Store *ec2cp.Store) *Service {
	return &Service{db: d, orgs: orgsSvc, ec2Store: ec2Store}
}

func (s *Service) SetIAMStore(st *iam.Store) {
	s.iamStore = st
}

func (s *Service) SetAccountWarmHook(fn func(ctx context.Context, sessionID, accountID, region string)) {
	s.onWarm = fn
}

func (s *Service) SetBaselineHook(fn func(ctx context.Context, sessionID, acct, baselineName, ouID string)) {
	s.onBaselineHook = fn
}

func randID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func parseTargetOUID(target string) string {
	if strings.HasPrefix(target, "arn:") {
		parts := strings.Split(target, "/")
		return parts[len(parts)-1]
	}
	return target
}

func controlStateID(controlID, ouID string) string {
	parts := strings.Split(controlID, "/")
	return parts[len(parts)-1] + "@" + ouID
}

func (s *Service) putState(ctx context.Context, sessionID, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx,
		`INSERT INTO ct_state (session_id, kind, id, data_json, updated_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, kind, id) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sessionID, kind, id, string(raw), time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

func (s *Service) GetLandingZone(ctx context.Context, sessionID string) (*LandingZone, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM ct_state WHERE session_id=? AND kind='landing_zone' LIMIT 1`, sessionID,
	).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var lz LandingZone
	if err := json.Unmarshal([]byte(raw), &lz); err != nil {
		return nil, err
	}
	return &lz, nil
}

func (s *Service) requireMgmt(ctx context.Context, sessionID, callerAcct string) error {
	org, err := s.orgs.Store().GetOrganization(ctx, sessionID)
	if err != nil {
		return err
	}
	if org != nil && callerAcct != org.MasterAccountID {
		return orgs.ErrMgmtAccountOnly
	}
	return nil
}

func (s *Service) CreateLandingZone(ctx context.Context, sessionID, callerAcct string, regions []string) (*LandingZone, string, error) {
	if err := s.requireMgmt(ctx, sessionID, callerAcct); err != nil {
		return nil, "", err
	}
	if existing, _ := s.GetLandingZone(ctx, sessionID); existing != nil {
		return existing, "op-" + randID(6), nil
	}
	if len(regions) == 0 {
		regions = []string{"us-east-1"}
	}
	org, err := s.orgs.Store().GetOrganization(ctx, sessionID)
	if err != nil {
		return nil, "", err
	}
	if org == nil {
		org, err = s.orgs.CreateOrganization(ctx, sessionID, callerAcct, "ALL")
		if err != nil {
			return nil, "", err
		}
	}
	root, err := s.orgs.Store().GetRoot(ctx, sessionID)
	if err != nil || root == nil {
		return nil, "", errors.New("root not found")
	}

	secOU, err := s.orgs.CreateOrganizationalUnit(ctx, sessionID, callerAcct, root.ID, "Security")
	if err != nil {
		return nil, "", err
	}
	sandboxOU, err := s.orgs.CreateOrganizationalUnit(ctx, sessionID, callerAcct, root.ID, "Sandbox")
	if err != nil {
		return nil, "", err
	}
	_, logAcct, err := s.orgs.CreateAccount(ctx, sessionID, callerAcct, "Log Archive", "log-archive@arena.local", "OrganizationAccountAccessRole")
	if err != nil {
		return nil, "", err
	}
	if err := s.orgs.MoveAccount(ctx, sessionID, callerAcct, logAcct.ID, secOU.ID); err != nil {
		return nil, "", err
	}
	_, auditAcct, err := s.orgs.CreateAccount(ctx, sessionID, callerAcct, "Audit", "audit@arena.local", "OrganizationAccountAccessRole")
	if err != nil {
		return nil, "", err
	}
	if err := s.orgs.MoveAccount(ctx, sessionID, callerAcct, auditAcct.ID, secOU.ID); err != nil {
		return nil, "", err
	}

	lz := LandingZone{
		Arn:          fmt.Sprintf("arn:aws:controltower:%s:%s:landingzone/%s", regions[0], org.MasterAccountID, randID(6)),
		Version:      "3.3",
		Status:       "ACTIVE",
		RootID:       root.ID,
		SecurityOU:   secOU.ID,
		SandboxOU:    sandboxOU.ID,
		CoreAccounts: []string{logAcct.ID, auditAcct.ID},
		Regions:      regions,
		UpdatedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	if err := s.putState(ctx, sessionID, "landing_zone", "default", lz); err != nil {
		return nil, "", err
	}
	return &lz, "op-" + randID(6), nil
}

func (s *Service) DeleteLandingZone(ctx context.Context, sessionID, callerAcct string) (string, error) {
	if err := s.requireMgmt(ctx, sessionID, callerAcct); err != nil {
		return "", err
	}
	ecs, err := s.ListEnabledControls(ctx, sessionID)
	if err != nil {
		return "", err
	}
	for _, ec := range ecs {
		if _, err := s.DisableControl(ctx, sessionID, callerAcct, ec.ControlIdentifier, ec.TargetOUID); err != nil {
			return "", err
		}
	}
	_, err = s.db.DB().ExecContext(ctx, `DELETE FROM ct_state WHERE session_id=?`, sessionID)
	return "op-" + randID(6), err
}

func regionDenySCPDoc(regions []string) string {
	doc := map[string]any{
		"Version": "2012-10-17",
		"Statement": []map[string]any{{
			"Sid":       "GRRegionDeny",
			"Effect":    "Deny",
			"NotAction": []string{"iam:*", "sts:*", "organizations:*", "controltower:*", "s3:ListAllMyBuckets"},
			"Resource":  "*",
			"Condition": map[string]any{
				"StringNotEquals": map[string]any{
					"aws:RequestedRegion": regions,
				},
			},
		}},
	}
	b, _ := json.Marshal(doc)
	return string(b)
}

func (s *Service) EnableControl(ctx context.Context, sessionID, callerAcct, controlID, targetIdentifier string) (*EnabledControl, string, error) {
	if err := s.requireMgmt(ctx, sessionID, callerAcct); err != nil {
		return nil, "", err
	}
	if controlID == "" || targetIdentifier == "" {
		return nil, "", ErrInvalidTarget
	}
	def, ok := FindControl(controlID)
	if !ok {
		return nil, "", ErrControlNotFound
	}
	ouID := parseTargetOUID(targetIdentifier)
	stateID := controlStateID(controlID, ouID)

	// Return existing if already enabled.
	if existing, _ := s.ListEnabledControls(ctx, sessionID); len(existing) > 0 {
		for _, ec := range existing {
			if ec.ControlIdentifier == controlID && ec.TargetOUID == ouID {
				cp := ec
				return &cp, "op-" + randID(6), nil
			}
		}
	}

	lzRegions := []string{"us-east-1"}
	if lz, _ := s.GetLandingZone(ctx, sessionID); lz != nil && len(lz.Regions) > 0 {
		lzRegions = lz.Regions
	}

	policyID := ""
	if def.Behavior == "PREVENTIVE" && def.SCPDocument != "" {
		scpDoc := def.SCPDocument
		if controlID == ControlRegionDeny {
			scpDoc = regionDenySCPDoc(lzRegions)
		}
		short := strings.Split(controlID, "/")
		polName := fmt.Sprintf("CT-%s-%s", short[len(short)-1], ouID)
		pol, err := s.orgs.CreatePolicy(ctx, sessionID, callerAcct, polName, def.Description, "SERVICE_CONTROL_POLICY", scpDoc)
		if err != nil {
			return nil, "", err
		}
		if err := s.orgs.AttachPolicy(ctx, sessionID, callerAcct, pol.PolicySummary.ID, ouID); err != nil {
			_ = s.orgs.DeletePolicy(ctx, sessionID, callerAcct, pol.PolicySummary.ID)
			return nil, "", err
		}
		policyID = pol.PolicySummary.ID
	}

	ec := EnabledControl{
		Arn:               fmt.Sprintf("arn:aws:controltower:%s:%s:enabledcontrol/%s", lzRegions[0], callerAcct, stateID),
		ControlIdentifier: controlID,
		TargetIdentifier:  targetIdentifier,
		TargetOUID:        ouID,
		Behavior:          def.Behavior,
		PolicyID:          policyID,
		Status:            "SUCCEEDED",
		EnabledAt:         time.Now().UTC().Format(time.RFC3339),
	}
	if err := s.putState(ctx, sessionID, "enabled_control", stateID, ec); err != nil {
		if policyID != "" {
			_ = s.orgs.DetachPolicy(ctx, sessionID, callerAcct, policyID, ouID)
			_ = s.orgs.DeletePolicy(ctx, sessionID, callerAcct, policyID)
		}
		return nil, "", err
	}
	opID := s.recordOperation(ctx, sessionID, "ENABLE_CONTROL", "SUCCEEDED", "")
	return &ec, opID, nil
}

func (s *Service) DisableControl(ctx context.Context, sessionID, callerAcct, controlID, targetIdentifier string) (string, error) {
	if err := s.requireMgmt(ctx, sessionID, callerAcct); err != nil {
		return "", err
	}
	ouID := parseTargetOUID(targetIdentifier)
	stateID := controlStateID(controlID, ouID)

	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM ct_state WHERE session_id=? AND kind='enabled_control' AND id=?`, sessionID, stateID,
	).Scan(&raw)
	if err == nil {
		var ec EnabledControl
		if json.Unmarshal([]byte(raw), &ec) == nil && ec.PolicyID != "" {
			if err := s.orgs.DetachPolicy(ctx, sessionID, callerAcct, ec.PolicyID, ec.TargetOUID); err != nil && !errors.Is(err, orgs.ErrEntityNotFound) {
				return "", err
			}
			if err := s.orgs.DeletePolicy(ctx, sessionID, callerAcct, ec.PolicyID); err != nil && !errors.Is(err, orgs.ErrEntityNotFound) {
				return "", err
			}
		}
	}
	_, err = s.db.DB().ExecContext(ctx,
		`DELETE FROM ct_state WHERE session_id=? AND kind='enabled_control' AND id=?`, sessionID, stateID,
	)
	opID := s.recordOperation(ctx, sessionID, "DISABLE_CONTROL", "SUCCEEDED", "")
	return opID, err
}

func (s *Service) recordOperation(ctx context.Context, sessionID, opType, status, msg string) string {
	opID := "op-" + randID(6)
	now := time.Now().UTC().Format(time.RFC3339)
	op := ControlOperation{
		OperationIdentifier: opID,
		OperationType:       opType,
		Status:              status,
		StartTime:           now,
		EndTime:             now,
		StatusMessage:       msg,
	}
	_ = s.putState(ctx, sessionID, "control_operation", opID, op)
	return opID
}

func (s *Service) GetControlOperation(ctx context.Context, sessionID, opID string) (*ControlOperation, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM ct_state WHERE session_id=? AND kind='control_operation' AND id=?`,
		sessionID, opID,
	).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var op ControlOperation
	if err := json.Unmarshal([]byte(raw), &op); err != nil {
		return nil, err
	}
	return &op, nil
}

func (s *Service) ListEnabledBaselines(ctx context.Context, sessionID string) ([]EnabledBaseline, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM ct_state WHERE session_id=? AND kind='enabled_baseline' ORDER BY id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]EnabledBaseline, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var eb EnabledBaseline
		if json.Unmarshal([]byte(raw), &eb) == nil {
			out = append(out, eb)
		}
	}
	return out, rows.Err()
}

func (s *Service) EnableBaseline(ctx context.Context, sessionID, callerAcct, reg, baselineID, version, targetIdentifier string) (*EnabledBaseline, string, error) {
	if err := s.requireMgmt(ctx, sessionID, callerAcct); err != nil {
		return nil, "", err
	}
	if baselineID == "" || targetIdentifier == "" {
		return nil, "", errors.New("ValidationException: baselineIdentifier and targetIdentifier are required")
	}
	if reg == "" {
		reg = "us-east-1"
	}
	def, ok := FindBaseline(reg, baselineID)
	if !ok {
		return nil, "", fmt.Errorf("ResourceNotFoundException: baseline not found: %s", baselineID)
	}
	if version == "" {
		version = "4.0"
	}
	ouID := parseTargetOUID(targetIdentifier)
	stateID := def.Name + "@" + ouID
	policyID := ""
	var enabledCtrls []string
	switch def.Name {
	case "AWSControlTowerBaseline":
		scpDoc := `{"Version":"2012-10-17","Statement":[{"Sid":"CTBaselineGovernance","Effect":"Deny","Action":["cloudtrail:StopLogging","cloudtrail:DeleteTrail","config:StopConfigurationRecorder","config:DeleteDeliveryChannel"],"Resource":"*"}]}`
		polName := "CT-Baseline-Governance-" + ouID
		if pol, pErr := s.orgs.CreatePolicy(ctx, sessionID, callerAcct, polName, "Control Tower baseline protection for CloudTrail and Config", "SERVICE_CONTROL_POLICY", scpDoc); pErr == nil && pol != nil {
			if aErr := s.orgs.AttachPolicy(ctx, sessionID, callerAcct, pol.PolicySummary.ID, ouID); aErr == nil {
				policyID = pol.PolicySummary.ID
			} else {
				_ = s.orgs.DeletePolicy(ctx, sessionID, callerAcct, pol.PolicySummary.ID)
			}
		}
		for _, ctrlID := range []string{ControlDetectPublicSGSSH, ControlDetectUnencryptEBS} {
			if _, _, cErr := s.EnableControl(ctx, sessionID, callerAcct, ctrlID, targetIdentifier); cErr == nil {
				enabledCtrls = append(enabledCtrls, ctrlID)
			}
		}
	case "IdentityCenterBaseline":
		if s.onBaselineHook != nil {
			s.onBaselineHook(ctx, sessionID, callerAcct, def.Name, ouID)
		}
	}
	eb := EnabledBaseline{
		Arn:                fmt.Sprintf("arn:aws:controltower:%s:%s:enabledbaseline/%s", reg, callerAcct, stateID),
		BaselineIdentifier: def.Arn,
		BaselineVersion:    version,
		TargetIdentifier:   targetIdentifier,
		TargetOUID:         ouID,
		PolicyID:           policyID,
		EnabledControls:    enabledCtrls,
		Status:             "SUCCEEDED",
		EnabledAt:          time.Now().UTC().Format(time.RFC3339),
	}
	if err := s.putState(ctx, sessionID, "enabled_baseline", stateID, eb); err != nil {
		return nil, "", err
	}
	opID := s.recordOperation(ctx, sessionID, "ENABLE_BASELINE", "SUCCEEDED", "")
	return &eb, opID, nil
}

func (s *Service) DisableBaseline(ctx context.Context, sessionID, callerAcct, enabledBaselineARN string) (string, error) {
	if err := s.requireMgmt(ctx, sessionID, callerAcct); err != nil {
		return "", err
	}
	list, err := s.ListEnabledBaselines(ctx, sessionID)
	if err != nil {
		return "", err
	}
	found := false
	for _, eb := range list {
		if eb.Arn == enabledBaselineARN || eb.BaselineIdentifier == enabledBaselineARN {
			if eb.PolicyID != "" {
				if err := s.orgs.DetachPolicy(ctx, sessionID, callerAcct, eb.PolicyID, eb.TargetOUID); err != nil && !errors.Is(err, orgs.ErrEntityNotFound) {
					return "", err
				}
				if err := s.orgs.DeletePolicy(ctx, sessionID, callerAcct, eb.PolicyID); err != nil && !errors.Is(err, orgs.ErrEntityNotFound) {
					return "", err
				}
			}
			for _, ctrlID := range eb.EnabledControls {
				_, _ = s.DisableControl(ctx, sessionID, callerAcct, ctrlID, eb.TargetIdentifier)
			}
			stateID := controlStateID(eb.BaselineIdentifier, eb.TargetOUID)
			_, _ = s.db.DB().ExecContext(ctx, `DELETE FROM ct_state WHERE session_id=? AND kind='enabled_baseline' AND id=?`, sessionID, stateID)
			found = true
		}
	}
	if !found {
		return "", errors.New("ResourceNotFoundException: enabled baseline not found")
	}
	return s.recordOperation(ctx, sessionID, "DISABLE_BASELINE", "SUCCEEDED", ""), nil
}

func (s *Service) ListEnabledControls(ctx context.Context, sessionID string) ([]EnabledControl, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM ct_state WHERE session_id=? AND kind='enabled_control' ORDER BY id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EnabledControl
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var ec EnabledControl
		if json.Unmarshal([]byte(raw), &ec) == nil {
			out = append(out, ec)
		}
	}
	return out, rows.Err()
}

// ProvisionAccount implements Control Tower Account Factory: creates a member account, moves it
// into the governed OU, and optionally warms its Floci account namespace.
func (s *Service) ProvisionAccount(ctx context.Context, sessionID, callerAcct, name, email, ouID, region string) (*orgs.Account, error) {
	if ouID == "" {
		if lz, _ := s.GetLandingZone(ctx, sessionID); lz != nil {
			ouID = lz.SandboxOU
		}
	}
	_, acct, err := s.orgs.CreateAccount(ctx, sessionID, callerAcct, name, email, "OrganizationAccountAccessRole")
	if err != nil {
		return nil, err
	}
	if ouID != "" {
		if err := s.orgs.MoveAccount(ctx, sessionID, callerAcct, acct.ID, ouID); err != nil {
			return nil, err
		}
		acct.ParentID = ouID
	}
	if s.onWarm != nil {
		if region == "" {
			region = "us-east-1"
		}
		s.onWarm(ctx, sessionID, acct.ID, region)
	}
	return acct, nil
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID

	var body map[string]any
	if len(p.RawBody) > 0 {
		_ = json.Unmarshal(p.RawBody, &body)
	}
	str := func(k string) string {
		if v, ok := body[k].(string); ok {
			return v
		}
		return ""
	}

	writeErr := func(status int, code, msg string) {
		writeCTJSON(w, status, map[string]string{"message": msg, "__type": code})
	}

	switch p.Operation {
	case "CreateLandingZone":
		var lzReq struct {
			Regions []string `json:"regions"`
		}
		if len(p.RawBody) > 0 {
			if err := json.Unmarshal(p.RawBody, &lzReq); err != nil {
				writeErr(http.StatusBadRequest, "ValidationException", "invalid JSON request body: "+err.Error())
				return true
			}
		}
		regions := make([]string, 0, len(lzReq.Regions))
		for _, reg := range lzReq.Regions {
			if t := strings.TrimSpace(reg); t != "" {
				if !awsRegionRe.MatchString(t) {
					writeErr(http.StatusBadRequest, "ValidationException", fmt.Sprintf("invalid region %q", t))
					return true
				}
				regions = append(regions, t)
			}
		}
		if len(regions) == 0 && p.Region != "" {
			regions = []string{p.Region}
		}
		lz, opID, err := s.CreateLandingZone(ctx, sid, acct, regions)
		if err != nil {
			if errors.Is(err, orgs.ErrMgmtAccountOnly) {
				writeErr(http.StatusForbidden, "AccessDeniedException", err.Error())
			} else {
				writeErr(http.StatusBadRequest, "ValidationException", err.Error())
			}
			return true
		}
		writeCTJSON(w, http.StatusOK, map[string]any{"arn": lz.Arn, "operationIdentifier": opID})
		return true

	case "GetLandingZone":
		lz, err := s.GetLandingZone(ctx, sid)
		if err != nil || lz == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", ErrLZNotFound.Error())
			return true
		}
		writeCTJSON(w, http.StatusOK, map[string]any{"landingZone": lz})
		return true

	case "ListLandingZones":
		lz, _ := s.GetLandingZone(ctx, sid)
		list := []map[string]any{}
		if lz != nil {
			list = append(list, map[string]any{"arn": lz.Arn})
		}
		writeCTJSON(w, http.StatusOK, map[string]any{"landingZones": list})
		return true

	case "DeleteLandingZone":
		opID, err := s.DeleteLandingZone(ctx, sid, acct)
		if err != nil {
			if errors.Is(err, orgs.ErrMgmtAccountOnly) {
				writeErr(http.StatusForbidden, "AccessDeniedException", err.Error())
			} else {
				writeErr(http.StatusInternalServerError, "InternalServerException", err.Error())
			}
			return true
		}
		writeCTJSON(w, http.StatusOK, map[string]any{"operationIdentifier": opID})
		return true

	case "EnableControl":
		ec, opID, err := s.EnableControl(ctx, sid, acct, str("controlIdentifier"), str("targetIdentifier"))
		if err != nil {
			if errors.Is(err, orgs.ErrMgmtAccountOnly) {
				writeErr(http.StatusForbidden, "AccessDeniedException", err.Error())
			} else {
				writeErr(http.StatusBadRequest, "ValidationException", err.Error())
			}
			return true
		}
		writeCTJSON(w, http.StatusOK, map[string]any{"arn": ec.Arn, "operationIdentifier": opID})
		return true

	case "DisableControl":
		opID, err := s.DisableControl(ctx, sid, acct, str("controlIdentifier"), str("targetIdentifier"))
		if err != nil {
			if errors.Is(err, orgs.ErrMgmtAccountOnly) {
				writeErr(http.StatusForbidden, "AccessDeniedException", err.Error())
			} else {
				writeErr(http.StatusBadRequest, "ValidationException", err.Error())
			}
			return true
		}
		writeCTJSON(w, http.StatusOK, map[string]any{"operationIdentifier": opID})
		return true

	case "ListEnabledControls":
		list, _ := s.ListEnabledControls(ctx, sid)
		if list == nil {
			list = []EnabledControl{}
		}
		writeCTJSON(w, http.StatusOK, map[string]any{"enabledControls": list})
		return true

	case "GetEnabledControl":
		arn := str("enabledControlIdentifier")
		list, _ := s.ListEnabledControls(ctx, sid)
		for _, ec := range list {
			if ec.Arn == arn {
				writeCTJSON(w, http.StatusOK, map[string]any{"enabledControlDetails": ec})
				return true
			}
		}
		writeErr(http.StatusNotFound, "ResourceNotFoundException", "enabled control not found")
		return true

	case "ProvisionAccount":
		a, err := s.ProvisionAccount(ctx, sid, acct, str("AccountName"), str("Email"), str("TargetOUId"), p.Region)
		if err != nil {
			writeErr(http.StatusBadRequest, "ValidationException", err.Error())
			return true
		}
		writeCTJSON(w, http.StatusOK, map[string]any{"Account": a})
		return true

	case "ListComplianceFindings":
		findings, _ := s.EvaluateCompliance(ctx, sid)
		if findings == nil {
			findings = []ComplianceFinding{}
		}
		writeCTJSON(w, http.StatusOK, map[string]any{"findings": findings})
		return true

	case "UpdateLandingZone":
		org, err := s.orgs.Store().GetOrganization(ctx, sid)
		if err != nil || org == nil || org.MasterAccountID != acct {
			writeErr(http.StatusForbidden, "AccessDeniedException", orgs.ErrMgmtAccountOnly.Error())
			return true
		}
		lz, _ := s.GetLandingZone(ctx, sid)
		if lz == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", ErrLZNotFound.Error())
			return true
		}
		lzID := str("landingZoneIdentifier")
		if lzID != "" && lzID != lz.Arn {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", ErrLZNotFound.Error())
			return true
		}
		if v := str("version"); v != "" {
			lz.Version = v
		}
		lz.Status = "ACTIVE"
		lz.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		raw, err := json.Marshal(lz)
		if err != nil {
			writeErr(http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		if _, err := s.db.DB().ExecContext(ctx,
			`UPDATE ct_state SET data_json=?, updated_at=? WHERE session_id=? AND kind='landing_zone' AND id='default'`,
			string(raw), lz.UpdatedAt, sid); err != nil {
			writeErr(http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		writeCTJSON(w, http.StatusOK, map[string]any{"operationIdentifier": "op-" + randID(6), "landingZone": lz})
		return true

	case "ResetLandingZone":
		org, err := s.orgs.Store().GetOrganization(ctx, sid)
		if err != nil || org == nil || org.MasterAccountID != acct {
			writeErr(http.StatusForbidden, "AccessDeniedException", orgs.ErrMgmtAccountOnly.Error())
			return true
		}
		lz, _ := s.GetLandingZone(ctx, sid)
		if lz == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", ErrLZNotFound.Error())
			return true
		}
		lzID := str("landingZoneIdentifier")
		if lzID != "" && lzID != lz.Arn {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", ErrLZNotFound.Error())
			return true
		}
		lz.Status = "ACTIVE"
		lz.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		raw, err := json.Marshal(lz)
		if err != nil {
			writeErr(http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		if _, err := s.db.DB().ExecContext(ctx,
			`UPDATE ct_state SET data_json=?, updated_at=? WHERE session_id=? AND kind='landing_zone' AND id='default'`,
			string(raw), lz.UpdatedAt, sid); err != nil {
			writeErr(http.StatusInternalServerError, "InternalServerException", err.Error())
			return true
		}
		writeCTJSON(w, http.StatusOK, map[string]any{"operationIdentifier": "op-" + randID(6)})
		return true

	case "ListBaselines":
		reg := p.Region
		if reg == "" {
			reg = "us-east-1"
		}
		writeCTJSON(w, http.StatusOK, map[string]any{"baselines": BuiltInBaselines(reg)})
		return true

	case "EnableBaseline":
		eb, opID, err := s.EnableBaseline(ctx, sid, acct, p.Region, str("baselineIdentifier"), str("baselineVersion"), str("targetIdentifier"))
		if err != nil {
			if errors.Is(err, orgs.ErrMgmtAccountOnly) {
				writeErr(http.StatusForbidden, "AccessDeniedException", err.Error())
			} else {
				writeErr(http.StatusBadRequest, "ValidationException", err.Error())
			}
			return true
		}
		writeCTJSON(w, http.StatusOK, map[string]any{"arn": eb.Arn, "operationIdentifier": opID})
		return true

	case "DisableBaseline":
		opID, err := s.DisableBaseline(ctx, sid, acct, str("enabledBaselineIdentifier"))
		if err != nil {
			if errors.Is(err, orgs.ErrMgmtAccountOnly) {
				writeErr(http.StatusForbidden, "AccessDeniedException", err.Error())
			} else {
				writeErr(http.StatusNotFound, "ResourceNotFoundException", err.Error())
			}
			return true
		}
		writeCTJSON(w, http.StatusOK, map[string]any{"operationIdentifier": opID})
		return true

	case "ListEnabledBaselines":
		list, _ := s.ListEnabledBaselines(ctx, sid)
		writeCTJSON(w, http.StatusOK, map[string]any{"enabledBaselines": list})
		return true

	case "GetEnabledBaseline":
		id := str("enabledBaselineIdentifier")
		list, _ := s.ListEnabledBaselines(ctx, sid)
		for _, eb := range list {
			if eb.Arn == id {
				writeCTJSON(w, http.StatusOK, map[string]any{"enabledBaselineDetails": eb})
				return true
			}
		}
		writeErr(http.StatusNotFound, "ResourceNotFoundException", "enabled baseline not found")
		return true

	case "UpdateEnabledBaseline":
		if err := s.requireMgmt(ctx, sid, acct); err != nil {
			writeErr(http.StatusForbidden, "AccessDeniedException", err.Error())
			return true
		}
		id := str("enabledBaselineIdentifier")
		ver := str("baselineVersion")
		list, _ := s.ListEnabledBaselines(ctx, sid)
		for _, eb := range list {
			if eb.Arn == id {
				if ver != "" {
					eb.BaselineVersion = ver
				}
				stateID := controlStateID(eb.BaselineIdentifier, eb.TargetOUID)
				_ = s.putState(ctx, sid, "enabled_baseline", stateID, eb)
				opID := s.recordOperation(ctx, sid, "UPDATE_ENABLED_BASELINE", "SUCCEEDED", "")
				writeCTJSON(w, http.StatusOK, map[string]any{"operationIdentifier": opID})
				return true
			}
		}
		writeErr(http.StatusNotFound, "ResourceNotFoundException", "enabled baseline not found")
		return true

	case "ResetEnabledBaseline":
		if err := s.requireMgmt(ctx, sid, acct); err != nil {
			writeErr(http.StatusForbidden, "AccessDeniedException", err.Error())
			return true
		}
		id := str("enabledBaselineIdentifier")
		list, _ := s.ListEnabledBaselines(ctx, sid)
		for _, eb := range list {
			if eb.Arn == id {
				opID := s.recordOperation(ctx, sid, "RESET_ENABLED_BASELINE", "SUCCEEDED", "")
				writeCTJSON(w, http.StatusOK, map[string]any{"operationIdentifier": opID})
				return true
			}
		}
		writeErr(http.StatusNotFound, "ResourceNotFoundException", "enabled baseline not found")
		return true

	case "GetControlOperation":
		opID := str("operationIdentifier")
		op, err := s.GetControlOperation(ctx, sid, opID)
		if err != nil || op == nil {
			writeErr(http.StatusNotFound, "ResourceNotFoundException", "control operation not found")
			return true
		}
		writeCTJSON(w, http.StatusOK, map[string]any{"controlOperation": op})
		return true

	case "UpdateEnabledControl":
		org, err := s.orgs.Store().GetOrganization(ctx, sid)
		if err != nil || org == nil || org.MasterAccountID != acct {
			writeErr(http.StatusForbidden, "AccessDeniedException", orgs.ErrMgmtAccountOnly.Error())
			return true
		}
		ecARN := str("enabledControlIdentifier")
		list, _ := s.ListEnabledControls(ctx, sid)
		for _, ec := range list {
			if ec.Arn == ecARN {
				writeCTJSON(w, http.StatusOK, map[string]any{"operationIdentifier": "op-" + randID(6)})
				return true
			}
		}
		writeErr(http.StatusNotFound, "ResourceNotFoundException", "enabled control not found")
		return true
	}
	return false
}

func writeCTJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
