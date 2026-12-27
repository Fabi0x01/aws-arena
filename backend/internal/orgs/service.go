package orgs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

var (
	ErrAlreadyInOrg        = errors.New("AlreadyInOrganizationException: organization already exists")
	ErrNotInOrg            = errors.New("AWSOrganizationsNotInUseException: no organization exists in this session")
	ErrMgmtAccountOnly     = errors.New("AccessDeniedException: operation must be called from the management account")
	ErrInvalidPolicyDoc    = errors.New("MalformedPolicyDocumentException: invalid SCP JSON document")
	ErrEntityNotFound      = errors.New("TargetNotFoundException: organization entity not found")
	ErrAwsManagedPolicy    = errors.New("PolicyChangesNotPermittedException: AWS-managed policy cannot be modified or deleted")
	ErrOUNotEmpty          = errors.New("OrganizationalUnitNotEmptyException: OU still contains accounts or child OUs")
	ErrInvalidParameters   = errors.New("InvalidInputException: missing required parameter")
	ErrConstraintViolation = errors.New("ConstraintViolationException: cannot detach the last SCP from a target")
	ErrPolicyInUse         = errors.New("PolicyInUseException: policy is still attached to one or more targets")
)

// AccountCreatedHook seeds cross-account roles (e.g. OrganizationAccountAccessRole) when a member account is created.
type AccountCreatedHook func(ctx context.Context, sessionID, mgmtAccountID, newAccountID, roleName string) error

type Service struct {
	store     *Store
	eval      *iam.Evaluator
	onCreated AccountCreatedHook
}

func NewService(store *Store, eval *iam.Evaluator) *Service {
	return &Service{store: store, eval: eval}
}

func (s *Service) Store() *Store { return s.store }

func (s *Service) SetAccountCreatedHook(fn AccountCreatedHook) {
	s.onCreated = fn
}

func (s *Service) invalidate(sessionID string) {
	if s.eval != nil {
		s.eval.Invalidate(sessionID)
	}
}

func (s *Service) requireMgmt(ctx context.Context, sessionID, callerAccountID string) (*Organization, error) {
	org, err := s.store.GetOrganization(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if org == nil {
		return nil, ErrNotInOrg
	}
	if callerAccountID != org.MasterAccountID {
		return nil, ErrMgmtAccountOnly
	}
	return org, nil
}

func (s *Service) CreateOrganization(ctx context.Context, sessionID, mgmtAccountID, featureSet string) (*Organization, error) {
	if existing, _ := s.store.GetOrganization(ctx, sessionID); existing != nil {
		return nil, ErrAlreadyInOrg
	}
	if featureSet == "" {
		featureSet = "ALL"
	}
	orgID := "o-" + randHex(5)
	rootID := "r-" + randHex(4)
	email := fmt.Sprintf("mgmt+%s@arena.local", mgmtAccountID)
	org := Organization{
		ID:                 orgID,
		Arn:                fmt.Sprintf("arn:aws:organizations::%s:organization/%s", mgmtAccountID, orgID),
		FeatureSet:         featureSet,
		MasterAccountArn:   fmt.Sprintf("arn:aws:organizations::%s:account/%s/%s", mgmtAccountID, orgID, mgmtAccountID),
		MasterAccountID:    mgmtAccountID,
		MasterAccountEmail: email,
		AvailablePolicyTypes: []PolicyType{
			{Type: "SERVICE_CONTROL_POLICY", Status: "ENABLED"},
		},
	}
	if err := s.store.putEntity(ctx, sessionID, "org", orgID, "", org); err != nil {
		return nil, err
	}
	root := Root{
		ID:   rootID,
		Arn:  fmt.Sprintf("arn:aws:organizations::%s:root/%s/%s", mgmtAccountID, orgID, rootID),
		Name: "Root",
		PolicyTypes: []PolicyType{
			{Type: "SERVICE_CONTROL_POLICY", Status: "ENABLED"},
		},
	}
	if err := s.store.putEntity(ctx, sessionID, "root", rootID, "", root); err != nil {
		return nil, err
	}
	mgmtAcct := Account{
		ID:              mgmtAccountID,
		Arn:             org.MasterAccountArn,
		Email:           email,
		Name:            "Management",
		Status:          "ACTIVE",
		JoinedMethod:    "INVITED",
		JoinedTimestamp: float64(time.Now().Unix()),
		ParentID:        rootID,
	}
	if err := s.store.putEntity(ctx, sessionID, "account", mgmtAccountID, rootID, mgmtAcct); err != nil {
		return nil, err
	}
	full := Policy{
		PolicySummary: PolicySummary{
			ID:          FullAWSAccessPolicyID,
			Arn:         fmt.Sprintf("arn:aws:organizations::%s:policy/%s/service_control_policy/%s", mgmtAccountID, orgID, FullAWSAccessPolicyID),
			Name:        FullAWSAccessPolicyName,
			Description: "Allows access to every operation",
			Type:        "SERVICE_CONTROL_POLICY",
			AwsManaged:  true,
		},
		Content: FullAWSAccessContent,
	}
	if err := s.store.PutPolicy(ctx, sessionID, full); err != nil {
		return nil, err
	}
	if err := s.store.AttachPolicy(ctx, sessionID, FullAWSAccessPolicyID, rootID); err != nil {
		return nil, err
	}
	if s.eval != nil {
		s.eval.SetManagementAccountID(mgmtAccountID)
		s.eval.Invalidate(sessionID)
	}
	return &org, nil
}

func (s *Service) CreateOrganizationalUnit(ctx context.Context, sessionID, callerAcct, parentID, name string) (*OrganizationalUnit, error) {
	org, err := s.requireMgmt(ctx, sessionID, callerAcct)
	if err != nil {
		return nil, err
	}
	if parentID == "" || name == "" {
		return nil, ErrInvalidParameters
	}
	ouID := "ou-" + strings.TrimPrefix(parentID, "r-")[:min(4, len(strings.TrimPrefix(parentID, "r-")))] + "-" + randHex(4)
	ou := OrganizationalUnit{
		ID:       ouID,
		Arn:      fmt.Sprintf("arn:aws:organizations::%s:ou/%s/%s", org.MasterAccountID, org.ID, ouID),
		Name:     name,
		ParentID: parentID,
	}
	if err := s.store.putEntity(ctx, sessionID, "ou", ouID, parentID, ou); err != nil {
		return nil, err
	}
	// Attach AWS-managed FullAWSAccess to new OU by default, matching AWS Organizations behavior.
	_ = s.store.AttachPolicy(ctx, sessionID, FullAWSAccessPolicyID, ouID)
	if s.isPolicyTypeEnabled(ctx, sessionID, "RESOURCE_CONTROL_POLICY") {
		s.ensureRCPFullAccess(ctx, sessionID, org)
		_ = s.store.AttachPolicy(ctx, sessionID, RCPFullAWSAccessPolicyID, ouID)
	}
	s.invalidate(sessionID)
	return &ou, nil
}

func (s *Service) DeleteOrganizationalUnit(ctx context.Context, sessionID, callerAcct, ouID string) error {
	if _, err := s.requireMgmt(ctx, sessionID, callerAcct); err != nil {
		return err
	}
	accts, _ := s.store.ListAccountsForParent(ctx, sessionID, ouID)
	childOUs, _ := s.store.ListOUs(ctx, sessionID, ouID)
	if len(accts) > 0 || len(childOUs) > 0 {
		return ErrOUNotEmpty
	}
	_ = s.store.DetachPolicy(ctx, sessionID, FullAWSAccessPolicyID, ouID)
	err := s.store.deleteEntity(ctx, sessionID, "ou", ouID)
	s.invalidate(sessionID)
	return err
}

func (s *Service) CreateAccount(ctx context.Context, sessionID, callerAcct, accountName, email, roleName string) (*CreateAccountStatus, *Account, error) {
	org, err := s.requireMgmt(ctx, sessionID, callerAcct)
	if err != nil {
		return nil, nil, err
	}
	if accountName == "" || email == "" {
		return nil, nil, ErrInvalidParameters
	}
	if roleName == "" {
		roleName = "OrganizationAccountAccessRole"
	}
	root, err := s.store.GetRoot(ctx, sessionID)
	if err != nil || root == nil {
		return nil, nil, ErrNotInOrg
	}
	newID := s.store.NextAccountID(ctx, sessionID)
	now := float64(time.Now().Unix())
	acct := Account{
		ID:              newID,
		Arn:             fmt.Sprintf("arn:aws:organizations::%s:account/%s/%s", org.MasterAccountID, org.ID, newID),
		Email:           email,
		Name:            accountName,
		Status:          "ACTIVE",
		JoinedMethod:    "CREATED",
		JoinedTimestamp: now,
		ParentID:        root.ID,
	}
	if err := s.store.putEntity(ctx, sessionID, "account", newID, root.ID, acct); err != nil {
		return nil, nil, err
	}
	_ = s.store.AttachPolicy(ctx, sessionID, FullAWSAccessPolicyID, newID)
	if s.isPolicyTypeEnabled(ctx, sessionID, "RESOURCE_CONTROL_POLICY") {
		s.ensureRCPFullAccess(ctx, sessionID, org)
		_ = s.store.AttachPolicy(ctx, sessionID, RCPFullAWSAccessPolicyID, newID)
	}

	if s.onCreated != nil {
		if err := s.onCreated(ctx, sessionID, org.MasterAccountID, newID, roleName); err != nil {
			return nil, nil, err
		}
	}

	reqID := "car-" + randHex(8)
	status := CreateAccountStatus{
		ID:                 reqID,
		AccountName:        accountName,
		State:              "SUCCEEDED",
		AccountID:          newID,
		RequestedTimestamp: now,
		CompletedTimestamp: now,
	}
	_ = s.store.putEntity(ctx, sessionID, "create_req", reqID, "", status)
	s.invalidate(sessionID)
	return &status, &acct, nil
}

func (s *Service) MoveAccount(ctx context.Context, sessionID, callerAcct, accountID, destParentID string) error {
	if _, err := s.requireMgmt(ctx, sessionID, callerAcct); err != nil {
		return err
	}
	acct, err := s.store.GetAccount(ctx, sessionID, accountID)
	if err != nil || acct == nil {
		return ErrEntityNotFound
	}
	if destParentID == "" {
		return ErrInvalidParameters
	}
	if !strings.HasPrefix(destParentID, "r-") {
		ou, err := s.store.GetOU(ctx, sessionID, destParentID)
		if err != nil || ou == nil {
			return ErrEntityNotFound
		}
	}
	acct.ParentID = destParentID
	if err := s.store.putEntity(ctx, sessionID, "account", acct.ID, destParentID, *acct); err != nil {
		return err
	}
	s.invalidate(sessionID)
	return nil
}

func (s *Service) CreatePolicy(ctx context.Context, sessionID, callerAcct, name, description, policyType, content string) (*Policy, error) {
	org, err := s.requireMgmt(ctx, sessionID, callerAcct)
	if err != nil {
		return nil, err
	}
	if name == "" || content == "" {
		return nil, ErrInvalidParameters
	}
	if policyType == "" {
		policyType = "SERVICE_CONTROL_POLICY"
	}
	var doc iam.PolicyDoc
	if err := json.Unmarshal([]byte(content), &doc); err != nil || len(doc.Statement) == 0 {
		return nil, ErrInvalidPolicyDoc
	}
	polID := "p-" + randHex(4)
	typeSlug := strings.ToLower(policyType)
	pol := Policy{
		PolicySummary: PolicySummary{
			ID:          polID,
			Arn:         fmt.Sprintf("arn:aws:organizations::%s:policy/%s/%s/%s", org.MasterAccountID, org.ID, typeSlug, polID),
			Name:        name,
			Description: description,
			Type:        policyType,
			AwsManaged:  false,
		},
		Content: content,
	}
	if err := s.store.PutPolicy(ctx, sessionID, pol); err != nil {
		return nil, err
	}
	s.invalidate(sessionID)
	return &pol, nil
}

func (s *Service) UpdatePolicy(ctx context.Context, sessionID, callerAcct, policyID, name, description, content string) (*Policy, error) {
	if _, err := s.requireMgmt(ctx, sessionID, callerAcct); err != nil {
		return nil, err
	}
	pol, err := s.store.GetPolicy(ctx, sessionID, policyID)
	if err != nil || pol == nil {
		return nil, ErrEntityNotFound
	}
	if pol.PolicySummary.AwsManaged {
		return nil, ErrAwsManagedPolicy
	}
	if name != "" {
		pol.PolicySummary.Name = name
	}
	if description != "" {
		pol.PolicySummary.Description = description
	}
	if content != "" {
		var doc iam.PolicyDoc
		if err := json.Unmarshal([]byte(content), &doc); err != nil || len(doc.Statement) == 0 {
			return nil, ErrInvalidPolicyDoc
		}
		pol.Content = content
	}
	if err := s.store.PutPolicy(ctx, sessionID, *pol); err != nil {
		return nil, err
	}
	s.invalidate(sessionID)
	return pol, nil
}

func (s *Service) DeletePolicy(ctx context.Context, sessionID, callerAcct, policyID string) error {
	if _, err := s.requireMgmt(ctx, sessionID, callerAcct); err != nil {
		return err
	}
	pol, err := s.store.GetPolicy(ctx, sessionID, policyID)
	if err != nil || pol == nil {
		return ErrEntityNotFound
	}
	if pol.PolicySummary.AwsManaged {
		return ErrAwsManagedPolicy
	}
	targets, err := s.store.ListTargetIDsForPolicy(ctx, sessionID, policyID)
	if err != nil {
		return err
	}
	if len(targets) > 0 {
		return ErrPolicyInUse
	}
	err = s.store.DeletePolicy(ctx, sessionID, policyID)
	s.invalidate(sessionID)
	return err
}

func (s *Service) AttachPolicy(ctx context.Context, sessionID, callerAcct, policyID, targetID string) error {
	if _, err := s.requireMgmt(ctx, sessionID, callerAcct); err != nil {
		return err
	}
	pol, err := s.store.GetPolicy(ctx, sessionID, policyID)
	if err != nil || pol == nil {
		return ErrEntityNotFound
	}
	if targetID == "" {
		return ErrInvalidParameters
	}
	if err := s.store.AttachPolicy(ctx, sessionID, policyID, targetID); err != nil {
		return err
	}
	s.invalidate(sessionID)
	return nil
}

func (s *Service) DetachPolicy(ctx context.Context, sessionID, callerAcct, policyID, targetID string) error {
	if _, err := s.requireMgmt(ctx, sessionID, callerAcct); err != nil {
		return err
	}
	pol, err := s.store.GetPolicy(ctx, sessionID, policyID)
	if err != nil || pol == nil {
		return ErrEntityNotFound
	}
	if pol.PolicySummary.Type == "SERVICE_CONTROL_POLICY" {
		pids, err := s.store.ListPolicyIDsForTarget(ctx, sessionID, targetID)
		if err != nil {
			return err
		}
		scpCount := 0
		attached := false
		for _, pid := range pids {
			if pid == policyID {
				attached = true
			}
			if p, err := s.store.GetPolicy(ctx, sessionID, pid); err == nil && p != nil && p.PolicySummary.Type == "SERVICE_CONTROL_POLICY" {
				scpCount++
			}
		}
		if attached && scpCount <= 1 {
			return ErrConstraintViolation
		}
	}
	if err := s.store.DetachPolicy(ctx, sessionID, policyID, targetID); err != nil {
		return err
	}
	s.invalidate(sessionID)
	return nil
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

	writeErr := func(err error) {
		code := http.StatusBadRequest
		errType := "InvalidInputException"
		switch {
		case errors.Is(err, ErrMgmtAccountOnly):
			code = http.StatusForbidden
			errType = "AccessDeniedException"
		case errors.Is(err, ErrAlreadyInOrg):
			errType = "AlreadyInOrganizationException"
		case errors.Is(err, ErrNotInOrg):
			errType = "AWSOrganizationsNotInUseException"
		case errors.Is(err, ErrInvalidPolicyDoc):
			errType = "MalformedPolicyDocumentException"
		case errors.Is(err, ErrEntityNotFound):
			errType = "TargetNotFoundException"
		case errors.Is(err, ErrAwsManagedPolicy):
			errType = "PolicyChangesNotPermittedException"
		case errors.Is(err, ErrOUNotEmpty):
			errType = "OrganizationalUnitNotEmptyException"
		case errors.Is(err, ErrConstraintViolation):
			errType = "ConstraintViolationException"
		case errors.Is(err, ErrPolicyInUse):
			errType = "PolicyInUseException"
		}
		msg := err.Error()
		if _, rest, ok := strings.Cut(msg, ": "); ok {
			msg = rest
		}
		writeOrgsJSON(w, code, map[string]string{"__type": errType, "message": msg})
	}

	switch p.Operation {
	case "CreateOrganization":
		org, err := s.CreateOrganization(ctx, sid, acct, str("FeatureSet"))
		if err != nil {
			writeErr(err)
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{"Organization": org})
		return true

	case "DescribeOrganization":
		org, err := s.store.GetOrganization(ctx, sid)
		if err != nil || org == nil {
			writeErr(ErrNotInOrg)
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{"Organization": org})
		return true

	case "ListRoots":
		roots, _ := s.store.ListRoots(ctx, sid)
		writeOrgsJSON(w, http.StatusOK, map[string]any{"Roots": roots})
		return true

	case "CreateOrganizationalUnit":
		ou, err := s.CreateOrganizationalUnit(ctx, sid, acct, str("ParentId"), str("Name"))
		if err != nil {
			writeErr(err)
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{"OrganizationalUnit": ou})
		return true

	case "DescribeOrganizationalUnit":
		ou, err := s.store.GetOU(ctx, sid, str("OrganizationalUnitId"))
		if err != nil || ou == nil {
			writeErr(ErrEntityNotFound)
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{"OrganizationalUnit": ou})
		return true

	case "ListOrganizationalUnitsForParent":
		ous, _ := s.store.ListOUs(ctx, sid, str("ParentId"))
		writeOrgsJSON(w, http.StatusOK, map[string]any{"OrganizationalUnits": ous})
		return true

	case "DeleteOrganizationalUnit":
		if err := s.DeleteOrganizationalUnit(ctx, sid, acct, str("OrganizationalUnitId")); err != nil {
			writeErr(err)
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{})
		return true

	case "CreateAccount":
		st, _, err := s.CreateAccount(ctx, sid, acct, str("AccountName"), str("Email"), str("RoleName"))
		if err != nil {
			writeErr(err)
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{"CreateAccountStatus": st})
		return true

	case "DescribeCreateAccountStatus":
		var st CreateAccountStatus
		ok, _, _ := s.store.getEntity(ctx, sid, "create_req", str("CreateAccountRequestId"), &st)
		if !ok {
			writeErr(ErrEntityNotFound)
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{"CreateAccountStatus": st})
		return true

	case "ListAccounts":
		accts, _ := s.store.ListAllAccounts(ctx, sid)
		writeOrgsJSON(w, http.StatusOK, map[string]any{"Accounts": accts})
		return true

	case "ListAccountsForParent":
		accts, _ := s.store.ListAccountsForParent(ctx, sid, str("ParentId"))
		writeOrgsJSON(w, http.StatusOK, map[string]any{"Accounts": accts})
		return true

	case "DescribeAccount":
		a, err := s.store.GetAccount(ctx, sid, str("AccountId"))
		if err != nil || a == nil {
			writeErr(ErrEntityNotFound)
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{"Account": a})
		return true

	case "MoveAccount":
		if err := s.MoveAccount(ctx, sid, acct, str("AccountId"), str("DestinationParentId")); err != nil {
			writeErr(err)
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{})
		return true

	case "EnablePolicyType":
		if _, err := s.requireMgmt(ctx, sid, acct); err != nil {
			writeErr(err)
			return true
		}
		root, err := s.store.GetRoot(ctx, sid)
		if err != nil || root == nil || root.ID != str("RootId") {
			writeErr(ErrEntityNotFound)
			return true
		}
		pt := strings.TrimSpace(str("PolicyType"))
		if pt == "" {
			writeErr(ErrInvalidParameters)
			return true
		}
		exists := false
		for _, cur := range root.PolicyTypes {
			if cur.Type == pt {
				exists = true
				break
			}
		}
		if !exists {
			root.PolicyTypes = append(root.PolicyTypes, PolicyType{Type: pt, Status: "ENABLED"})
			if err := s.store.putEntity(ctx, sid, "root", root.ID, "", root); err != nil {
				writeOrgsJSON(w, http.StatusInternalServerError, map[string]string{"__type": "ServiceException", "message": err.Error()})
				return true
			}
			if pt == "RESOURCE_CONTROL_POLICY" {
				if org, _ := s.store.GetOrganization(ctx, sid); org != nil {
					s.ensureRCPFullAccess(ctx, sid, org)
					_ = s.store.AttachPolicy(ctx, sid, RCPFullAWSAccessPolicyID, root.ID)
					if ous, err := s.store.ListAllOUs(ctx, sid); err == nil {
						for _, ou := range ous {
							_ = s.store.AttachPolicy(ctx, sid, RCPFullAWSAccessPolicyID, ou.ID)
						}
					}
					if accts, err := s.store.ListAllAccounts(ctx, sid); err == nil {
						for _, a := range accts {
							if a.ID != org.MasterAccountID {
								_ = s.store.AttachPolicy(ctx, sid, RCPFullAWSAccessPolicyID, a.ID)
							}
						}
					}
				}
			}
			s.invalidate(sid)
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{"Root": root})
		return true

	case "CreatePolicy":
		pol, err := s.CreatePolicy(ctx, sid, acct, str("Name"), str("Description"), str("Type"), str("Content"))
		if err != nil {
			writeErr(err)
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{"Policy": pol})
		return true

	case "DescribePolicy":
		pol, err := s.store.GetPolicy(ctx, sid, str("PolicyId"))
		if err != nil || pol == nil {
			writeErr(ErrEntityNotFound)
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{"Policy": pol})
		return true

	case "UpdatePolicy":
		pol, err := s.UpdatePolicy(ctx, sid, acct, str("PolicyId"), str("Name"), str("Description"), str("Content"))
		if err != nil {
			writeErr(err)
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{"Policy": pol})
		return true

	case "DeletePolicy":
		if err := s.DeletePolicy(ctx, sid, acct, str("PolicyId")); err != nil {
			writeErr(err)
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListPolicies":
		pols, _ := s.store.ListPolicies(ctx, sid, str("Filter"))
		summaries := make([]PolicySummary, 0, len(pols))
		for _, p := range pols {
			summaries = append(summaries, p.PolicySummary)
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{"Policies": summaries})
		return true

	case "AttachPolicy":
		if err := s.AttachPolicy(ctx, sid, acct, str("PolicyId"), str("TargetId")); err != nil {
			writeErr(err)
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DetachPolicy":
		if err := s.DetachPolicy(ctx, sid, acct, str("PolicyId"), str("TargetId")); err != nil {
			writeErr(err)
			return true
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListPoliciesForTarget":
		pids, _ := s.store.ListPolicyIDsForTarget(ctx, sid, str("TargetId"))
		summaries := make([]PolicySummary, 0, len(pids))
		for _, pid := range pids {
			if pol, err := s.store.GetPolicy(ctx, sid, pid); err == nil && pol != nil {
				if f := str("Filter"); f == "" || pol.PolicySummary.Type == f {
					summaries = append(summaries, pol.PolicySummary)
				}
			}
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{"Policies": summaries})
		return true

	case "ListTargetsForPolicy":
		tids, _ := s.store.ListTargetIDsForPolicy(ctx, sid, str("PolicyId"))
		targets := make([]PolicyTargetSummary, 0, len(tids))
		for _, tid := range tids {
			switch {
			case strings.HasPrefix(tid, "r-"):
				if root, _ := s.store.GetRoot(ctx, sid); root != nil {
					targets = append(targets, PolicyTargetSummary{TargetID: root.ID, Arn: root.Arn, Name: root.Name, Type: "ROOT"})
				}
			case strings.HasPrefix(tid, "ou-"):
				if ou, _ := s.store.GetOU(ctx, sid, tid); ou != nil {
					targets = append(targets, PolicyTargetSummary{TargetID: ou.ID, Arn: ou.Arn, Name: ou.Name, Type: "ORGANIZATIONAL_UNIT"})
				}
			default:
				if a, _ := s.store.GetAccount(ctx, sid, tid); a != nil {
					targets = append(targets, PolicyTargetSummary{TargetID: a.ID, Arn: a.Arn, Name: a.Name, Type: "ACCOUNT"})
				}
			}
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{"Targets": targets})
		return true

	case "ListParents":
		cid := str("ChildId")
		var parents []Parent
		if a, _ := s.store.GetAccount(ctx, sid, cid); a != nil && a.ParentID != "" {
			pt := "ORGANIZATIONAL_UNIT"
			if strings.HasPrefix(a.ParentID, "r-") {
				pt = "ROOT"
			}
			parents = append(parents, Parent{ID: a.ParentID, Type: pt})
		} else if ou, _ := s.store.GetOU(ctx, sid, cid); ou != nil && ou.ParentID != "" {
			pt := "ORGANIZATIONAL_UNIT"
			if strings.HasPrefix(ou.ParentID, "r-") {
				pt = "ROOT"
			}
			parents = append(parents, Parent{ID: ou.ParentID, Type: pt})
		}
		writeOrgsJSON(w, http.StatusOK, map[string]any{"Parents": parents})
		return true
	}
	return s.serveM8Op(w, ctx, sid, acct, p.Operation, body, str)
}

func (s *Service) isPolicyTypeEnabled(ctx context.Context, sessionID, policyType string) bool {
	root, _ := s.store.GetRoot(ctx, sessionID)
	if root == nil {
		return false
	}
	for _, pt := range root.PolicyTypes {
		if pt.Type == policyType && pt.Status == "ENABLED" {
			return true
		}
	}
	return false
}

func (s *Service) ensureRCPFullAccess(ctx context.Context, sessionID string, org *Organization) {
	if existing, _ := s.store.GetPolicy(ctx, sessionID, RCPFullAWSAccessPolicyID); existing != nil {
		return
	}
	pol := Policy{
		PolicySummary: PolicySummary{
			ID:          RCPFullAWSAccessPolicyID,
			Arn:         fmt.Sprintf("arn:aws:organizations::%s:policy/%s/resource_control_policy/%s", org.MasterAccountID, org.ID, RCPFullAWSAccessPolicyID),
			Name:        RCPFullAWSAccessName,
			Description: "Allows access to every resource operation",
			Type:        "RESOURCE_CONTROL_POLICY",
			AwsManaged:  true,
		},
		Content: RCPFullAWSAccessContent,
	}
	_ = s.store.PutPolicy(ctx, sessionID, pol)
}

func writeOrgsJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
