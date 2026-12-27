package ram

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
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type Service struct {
	store     *Store
	orgsStore *orgs.Store
}

func NewService(d *db.Store, orgsStore *orgs.Store) *Service {
	return &Service{store: NewStore(d), orgsStore: orgsStore}
}

func (s *Service) Store() *Store                    { return s.store }
func (s *Service) Resolver() ec2cp.RAMShareResolver { return &resolver{svc: s} }

type resolver struct {
	svc *Service
}

func (r *resolver) principalMatches(ctx context.Context, sid, principal, callerAcct string) bool {
	principal = strings.TrimSpace(principal)
	if principal == "" {
		return false
	}
	if principal == callerAcct || strings.HasSuffix(principal, ":account/"+callerAcct) {
		return true
	}
	if r.svc.orgsStore == nil {
		return false
	}
	// Organization ARN: arn:aws:organizations::<mgmt>:organization/o-xxx
	if strings.Contains(principal, ":organization/") {
		org, err := r.svc.orgsStore.GetOrganization(ctx, sid)
		if err != nil || org == nil {
			return false
		}
		if org.Arn == principal || strings.HasSuffix(principal, "/"+org.ID) {
			accts, _ := r.svc.orgsStore.ListAllAccounts(ctx, sid)
			for _, a := range accts {
				if a.ID == callerAcct {
					return true
				}
			}
		}
		return false
	}
	// OU ARN: arn:aws:organizations::<mgmt>:ou/o-xxx/ou-xxx
	if strings.Contains(principal, ":ou/") {
		parts := strings.Split(principal, "/")
		ouID := parts[len(parts)-1]
		accts, err := r.svc.orgsStore.ListAccountsUnderTarget(ctx, sid, ouID)
		if err == nil {
			for _, a := range accts {
				if a.ID == callerAcct {
					return true
				}
			}
		}
		return false
	}
	// Root ARN: arn:aws:organizations::<mgmt>:root/o-xxx/r-xxx
	if strings.Contains(principal, ":root/") {
		parts := strings.Split(principal, "/")
		rootID := parts[len(parts)-1]
		accts, err := r.svc.orgsStore.ListAccountsUnderTarget(ctx, sid, rootID)
		if err == nil {
			for _, a := range accts {
				if a.ID == callerAcct {
					return true
				}
			}
		}
		return false
	}
	return false
}

func (r *resolver) IsSharedWith(ctx context.Context, sid, resourceARN, callerAcct string) bool {
	if resourceARN == "" || callerAcct == "" {
		return false
	}
	resAssocs, err := r.svc.store.ListAssociations(ctx, sid, "", "RESOURCE")
	if err != nil {
		return false
	}
	for _, ra := range resAssocs {
		if ra.AssociatedEntity != resourceARN || ra.Status != "ASSOCIATED" {
			continue
		}
		rs, _ := r.svc.store.GetShare(ctx, sid, ra.ResourceShareArn)
		if rs == nil || rs.Status != "ACTIVE" {
			continue
		}
		prinAssocs, _ := r.svc.store.ListAssociations(ctx, sid, ra.ResourceShareArn, "PRINCIPAL")
		for _, pa := range prinAssocs {
			if pa.Status == "ASSOCIATED" && r.principalMatches(ctx, sid, pa.AssociatedEntity, callerAcct) {
				return true
			}
		}
	}
	return false
}

func (r *resolver) SharedResourceARNs(ctx context.Context, sid, callerAcct, region, resourceType string) []string {
	if callerAcct == "" {
		return nil
	}
	shares, err := r.svc.store.ListShares(ctx, sid, "", region)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, rs := range shares {
		if rs.Status != "ACTIVE" {
			continue
		}
		prinAssocs, _ := r.svc.store.ListAssociations(ctx, sid, rs.ResourceShareArn, "PRINCIPAL")
		matched := false
		for _, pa := range prinAssocs {
			if pa.Status == "ASSOCIATED" && r.principalMatches(ctx, sid, pa.AssociatedEntity, callerAcct) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		resAssocs, _ := r.svc.store.ListAssociations(ctx, sid, rs.ResourceShareArn, "RESOURCE")
		for _, ra := range resAssocs {
			if ra.Status != "ASSOCIATED" {
				continue
			}
			if resourceType != "" && !strings.Contains(ra.AssociatedEntity, ":"+resourceType+"/") {
				continue
			}
			if !seen[ra.AssociatedEntity] {
				seen[ra.AssociatedEntity] = true
				out = append(out, ra.AssociatedEntity)
			}
		}
	}
	return out
}

func newShareID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func resourceTypeFromARN(arn string) string {
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) < 6 {
		return ""
	}
	res := parts[5]
	if idx := strings.Index(res, "/"); idx > 0 {
		return parts[2] + ":" + res[:idx]
	}
	return parts[2]
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Service) canViewShare(ctx context.Context, sid string, rs *ResourceShare, callerAcct string) bool {
	if rs == nil {
		return false
	}
	if rs.OwningAccountId == callerAcct {
		return true
	}
	r := &resolver{svc: s}
	prinAssocs, _ := s.store.ListAssociations(ctx, sid, rs.ResourceShareArn, "PRINCIPAL")
	for _, pa := range prinAssocs {
		if pa.Status == "ASSOCIATED" && r.principalMatches(ctx, sid, pa.AssociatedEntity, callerAcct) {
			return true
		}
	}
	return false
}

func resourceOwnerFromARN(arn string) string {
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) < 5 {
		return ""
	}
	return parts[4]
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, pr *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || pr == nil || pr.Service != "ram" {
		return false
	}
	ctx := context.Background()
	reg := pr.Region
	if reg == "" {
		reg = "us-east-1"
	}
	path := strings.ToLower(r.URL.Path)
	if idx := strings.Index(path, "?"); idx >= 0 {
		path = path[:idx]
	}

	switch {
	case r.Method == http.MethodPost && path == "/createresourceshare":
		var req struct {
			Name                    string            `json:"name"`
			ResourceArns            []string          `json:"resourceArns"`
			Principals              []string          `json:"principals"`
			AllowExternalPrincipals *bool             `json:"allowExternalPrincipals"`
			Tags                    []json.RawMessage `json:"tags"`
		}
		if err := json.Unmarshal(pr.RawBody, &req); err != nil || req.Name == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"message": "name is required"})
			return true
		}
		for _, resARN := range req.ResourceArns {
			if owner := resourceOwnerFromARN(resARN); owner != "" && owner != caller.AccountID {
				writeJSON(w, http.StatusForbidden, map[string]string{"message": "OperationNotPermittedException: caller does not own resource " + resARN})
				return true
			}
		}
		now := float64(time.Now().UTC().Unix())
		allowExt := true
		if req.AllowExternalPrincipals != nil {
			allowExt = *req.AllowExternalPrincipals
		}
		arn := fmt.Sprintf("arn:aws:ram:%s:%s:resource-share/%s", reg, caller.AccountID, newShareID())
		rs := ResourceShare{
			ResourceShareArn:        arn,
			Name:                    req.Name,
			OwningAccountId:         caller.AccountID,
			AllowExternalPrincipals: allowExt,
			Status:                  "ACTIVE",
			CreationTime:            now,
			LastUpdatedTime:         now,
			FeatureSet:              "STANDARD",
		}
		if err := s.store.PutShare(ctx, caller.SessionID, caller.AccountID, reg, rs); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"message": err.Error()})
			return true
		}
		for _, resARN := range req.ResourceArns {
			_ = s.store.PutAssociation(ctx, caller.SessionID, arn, "RESOURCE", resARN, resourceTypeFromARN(resARN))
		}
		for _, p := range req.Principals {
			if !allowExt && s.isExternalPrincipal(ctx, caller.SessionID, caller.AccountID, p) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"message": "InvalidParameterException: external principal " + p + " is not allowed when allowExternalPrincipals is false"})
				return true
			}
		}
		for _, p := range req.Principals {
			if s.isExternalPrincipal(ctx, caller.SessionID, caller.AccountID, p) {
				_ = s.store.PutAssociationWithStatus(ctx, caller.SessionID, arn, "PRINCIPAL", p, "", "ASSOCIATING")
				invARN := fmt.Sprintf("arn:aws:ram:%s:%s:resource-share-invitation/%s", reg, caller.AccountID, newShareID())
				inv := ResourceShareInvitation{
					ResourceShareInvitationArn: invARN,
					ResourceShareName:          rs.Name,
					ResourceShareArn:           arn,
					SenderAccountId:            caller.AccountID,
					ReceiverAccountId:          p,
					InvitationTimestamp:        now,
					Status:                     "PENDING",
				}
				_ = s.store.PutInvitation(ctx, caller.SessionID, caller.AccountID, reg, inv)
			} else {
				_ = s.store.PutAssociation(ctx, caller.SessionID, arn, "PRINCIPAL", p, "")
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"resourceShare": rs})
		return true

	case r.Method == http.MethodPost && path == "/getresourceshares":
		var req struct {
			ResourceOwner     string   `json:"resourceOwner"`
			ResourceShareArns []string `json:"resourceShareArns"`
			Name              string   `json:"name"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		ownerAcct := caller.AccountID
		if strings.EqualFold(req.ResourceOwner, "OTHER-ACCOUNTS") {
			ownerAcct = ""
		}
		all, _ := s.store.ListShares(ctx, caller.SessionID, ownerAcct, reg)
		out := make([]ResourceShare, 0)
		res := &resolver{svc: s}
		for _, rs := range all {
			if strings.EqualFold(req.ResourceOwner, "OTHER-ACCOUNTS") {
				if rs.OwningAccountId == caller.AccountID {
					continue
				}
				prinAssocs, _ := s.store.ListAssociations(ctx, caller.SessionID, rs.ResourceShareArn, "PRINCIPAL")
				matched := false
				for _, pa := range prinAssocs {
					if pa.Status == "ASSOCIATED" && res.principalMatches(ctx, caller.SessionID, pa.AssociatedEntity, caller.AccountID) {
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
			}
			if req.Name != "" && rs.Name != req.Name {
				continue
			}
			if len(req.ResourceShareArns) > 0 {
				match := false
				for _, want := range req.ResourceShareArns {
					if rs.ResourceShareArn == want {
						match = true
						break
					}
				}
				if !match {
					continue
				}
			}
			out = append(out, rs)
		}
		writeJSON(w, http.StatusOK, map[string]any{"resourceShares": out})
		return true

	case r.Method == http.MethodPost && path == "/updateresourceshare":
		var req struct {
			ResourceShareArn        string `json:"resourceShareArn"`
			Name                    string `json:"name"`
			AllowExternalPrincipals *bool  `json:"allowExternalPrincipals"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		rs, _ := s.store.GetShare(ctx, caller.SessionID, req.ResourceShareArn)
		if rs == nil || rs.OwningAccountId != caller.AccountID {
			writeJSON(w, http.StatusBadRequest, map[string]string{"message": "UnknownResourceException: resource share not found or not owned by caller"})
			return true
		}
		if req.Name != "" {
			rs.Name = req.Name
		}
		if req.AllowExternalPrincipals != nil {
			rs.AllowExternalPrincipals = *req.AllowExternalPrincipals
		}
		rs.LastUpdatedTime = float64(time.Now().UTC().Unix())
		_ = s.store.PutShare(ctx, caller.SessionID, rs.OwningAccountId, reg, *rs)
		writeJSON(w, http.StatusOK, map[string]any{"resourceShare": rs})
		return true

	case r.Method == http.MethodDelete && path == "/deleteresourceshare":
		shareARN := r.URL.Query().Get("resourceShareArn")
		if shareARN == "" {
			var req struct {
				ResourceShareArn string `json:"resourceShareArn"`
			}
			_ = json.Unmarshal(pr.RawBody, &req)
			shareARN = req.ResourceShareArn
		}
		rs, _ := s.store.GetShare(ctx, caller.SessionID, shareARN)
		if rs == nil || rs.OwningAccountId != caller.AccountID {
			writeJSON(w, http.StatusForbidden, map[string]string{"message": "UnknownResourceException: resource share not found or not owned by caller"})
			return true
		}
		_ = s.store.DeleteShare(ctx, caller.SessionID, shareARN)
		writeJSON(w, http.StatusOK, map[string]any{"returnValue": true})
		return true

	case r.Method == http.MethodPost && path == "/associateresourceshare":
		var req struct {
			ResourceShareArn string   `json:"resourceShareArn"`
			ResourceArns     []string `json:"resourceArns"`
			Principals       []string `json:"principals"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		rs, _ := s.store.GetShare(ctx, caller.SessionID, req.ResourceShareArn)
		if rs == nil || rs.OwningAccountId != caller.AccountID {
			writeJSON(w, http.StatusForbidden, map[string]string{"message": "UnknownResourceException: resource share not found or not owned by caller"})
			return true
		}
		for _, resARN := range req.ResourceArns {
			if owner := resourceOwnerFromARN(resARN); owner != "" && owner != caller.AccountID {
				writeJSON(w, http.StatusForbidden, map[string]string{"message": "OperationNotPermittedException: caller does not own resource " + resARN})
				return true
			}
		}
		for _, p := range req.Principals {
			if !rs.AllowExternalPrincipals && s.isExternalPrincipal(ctx, caller.SessionID, caller.AccountID, p) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"message": "InvalidParameterException: external principal " + p + " is not allowed when allowExternalPrincipals is false"})
				return true
			}
		}
		assocs := make([]Association, 0)
		for _, resARN := range req.ResourceArns {
			_ = s.store.PutAssociation(ctx, caller.SessionID, req.ResourceShareArn, "RESOURCE", resARN, resourceTypeFromARN(resARN))
			assocs = append(assocs, Association{ResourceShareArn: req.ResourceShareArn, AssociatedEntity: resARN, AssociationType: "RESOURCE", Status: "ASSOCIATED"})
		}
		for _, p := range req.Principals {
			if s.isExternalPrincipal(ctx, caller.SessionID, caller.AccountID, p) {
				_ = s.store.PutAssociationWithStatus(ctx, caller.SessionID, req.ResourceShareArn, "PRINCIPAL", p, "", "ASSOCIATING")
				invARN := fmt.Sprintf("arn:aws:ram:%s:%s:resource-share-invitation/%s", reg, caller.AccountID, newShareID())
				inv := ResourceShareInvitation{
					ResourceShareInvitationArn: invARN,
					ResourceShareName:          rs.Name,
					ResourceShareArn:           req.ResourceShareArn,
					SenderAccountId:            caller.AccountID,
					ReceiverAccountId:          p,
					InvitationTimestamp:        float64(time.Now().UTC().Unix()),
					Status:                     "PENDING",
				}
				_ = s.store.PutInvitation(ctx, caller.SessionID, caller.AccountID, reg, inv)
				assocs = append(assocs, Association{ResourceShareArn: req.ResourceShareArn, AssociatedEntity: p, AssociationType: "PRINCIPAL", Status: "ASSOCIATING"})
			} else {
				_ = s.store.PutAssociation(ctx, caller.SessionID, req.ResourceShareArn, "PRINCIPAL", p, "")
				assocs = append(assocs, Association{ResourceShareArn: req.ResourceShareArn, AssociatedEntity: p, AssociationType: "PRINCIPAL", Status: "ASSOCIATED"})
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"resourceShareAssociations": assocs})
		return true

	case r.Method == http.MethodPost && path == "/disassociateresourceshare":
		var req struct {
			ResourceShareArn string   `json:"resourceShareArn"`
			ResourceArns     []string `json:"resourceArns"`
			Principals       []string `json:"principals"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		rs, _ := s.store.GetShare(ctx, caller.SessionID, req.ResourceShareArn)
		if rs == nil || rs.OwningAccountId != caller.AccountID {
			writeJSON(w, http.StatusForbidden, map[string]string{"message": "UnknownResourceException: resource share not found or not owned by caller"})
			return true
		}
		for _, resARN := range req.ResourceArns {
			if owner := resourceOwnerFromARN(resARN); owner != "" && owner != caller.AccountID {
				writeJSON(w, http.StatusForbidden, map[string]string{"message": "OperationNotPermittedException: caller does not own resource " + resARN})
				return true
			}
		}
		for _, p := range req.Principals {
			if !rs.AllowExternalPrincipals && s.isExternalPrincipal(ctx, caller.SessionID, caller.AccountID, p) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"message": "InvalidParameterException: external principal " + p + " is not allowed when allowExternalPrincipals is false"})
				return true
			}
		}
		assocs := make([]Association, 0)
		for _, resARN := range req.ResourceArns {
			_ = s.store.DeleteAssociation(ctx, caller.SessionID, req.ResourceShareArn, "RESOURCE", resARN)
			assocs = append(assocs, Association{ResourceShareArn: req.ResourceShareArn, AssociatedEntity: resARN, AssociationType: "RESOURCE", Status: "DISASSOCIATED"})
		}
		for _, p := range req.Principals {
			_ = s.store.DeleteAssociation(ctx, caller.SessionID, req.ResourceShareArn, "PRINCIPAL", p)
			assocs = append(assocs, Association{ResourceShareArn: req.ResourceShareArn, AssociatedEntity: p, AssociationType: "PRINCIPAL", Status: "DISASSOCIATED"})
		}
		writeJSON(w, http.StatusOK, map[string]any{"resourceShareAssociations": assocs})
		return true

	case r.Method == http.MethodPost && path == "/getresourceshareassociations":
		var req struct {
			AssociationType   string   `json:"associationType"`
			ResourceShareArns []string `json:"resourceShareArns"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		var rawOut []Association
		if len(req.ResourceShareArns) > 0 {
			for _, sa := range req.ResourceShareArns {
				list, _ := s.store.ListAssociations(ctx, caller.SessionID, sa, req.AssociationType)
				rawOut = append(rawOut, list...)
			}
		} else {
			rawOut, _ = s.store.ListAssociations(ctx, caller.SessionID, "", req.AssociationType)
		}
		out := make([]Association, 0, len(rawOut))
		shareCache := map[string]bool{}
		for _, a := range rawOut {
			vis, ok := shareCache[a.ResourceShareArn]
			if !ok {
				rs, _ := s.store.GetShare(ctx, caller.SessionID, a.ResourceShareArn)
				vis = s.canViewShare(ctx, caller.SessionID, rs, caller.AccountID)
				shareCache[a.ResourceShareArn] = vis
			}
			if vis {
				out = append(out, a)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"resourceShareAssociations": out})
		return true

	case r.Method == http.MethodPost && path == "/listresources":
		var req struct {
			ResourceType string `json:"resourceType"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		assocs, _ := s.store.ListAssociations(ctx, caller.SessionID, "", "RESOURCE")
		resources := make([]map[string]any, 0)
		shareCache := map[string]bool{}
		for _, a := range assocs {
			if req.ResourceType != "" && !strings.EqualFold(a.ResourceType, req.ResourceType) {
				continue
			}
			vis, ok := shareCache[a.ResourceShareArn]
			if !ok {
				rs, _ := s.store.GetShare(ctx, caller.SessionID, a.ResourceShareArn)
				vis = s.canViewShare(ctx, caller.SessionID, rs, caller.AccountID)
				shareCache[a.ResourceShareArn] = vis
			}
			if !vis {
				continue
			}
			resources = append(resources, map[string]any{
				"arn":              a.AssociatedEntity,
				"type":             a.ResourceType,
				"resourceShareArn": a.ResourceShareArn,
				"status":           "AVAILABLE",
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"resources": resources})
		return true

	case r.Method == http.MethodPost && path == "/listprincipals":
		assocs, _ := s.store.ListAssociations(ctx, caller.SessionID, "", "PRINCIPAL")
		principals := make([]map[string]any, 0)
		shareCache := map[string]bool{}
		for _, a := range assocs {
			vis, ok := shareCache[a.ResourceShareArn]
			if !ok {
				rs, _ := s.store.GetShare(ctx, caller.SessionID, a.ResourceShareArn)
				vis = s.canViewShare(ctx, caller.SessionID, rs, caller.AccountID)
				shareCache[a.ResourceShareArn] = vis
			}
			if !vis {
				continue
			}
			principals = append(principals, map[string]any{
				"id":               a.AssociatedEntity,
				"resourceShareArn": a.ResourceShareArn,
				"external":         !strings.Contains(a.AssociatedEntity, ":organizations:"),
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"principals": principals})
		return true

	case r.Method == http.MethodPost && path == "/enablesharingwithawsorganization":
		writeJSON(w, http.StatusOK, map[string]any{"returnValue": true})
		return true

	case r.Method == http.MethodPost && path == "/getresourceshareinvitations":
		var req struct {
			ResourceShareInvitationArns []string `json:"resourceShareInvitationArns"`
			ResourceShareArns           []string `json:"resourceShareArns"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		all, _ := s.store.ListInvitations(ctx, caller.SessionID)
		out := make([]ResourceShareInvitation, 0)
		for _, inv := range all {
			if inv.SenderAccountId != caller.AccountID && inv.ReceiverAccountId != caller.AccountID {
				continue
			}
			if len(req.ResourceShareInvitationArns) > 0 {
				matched := false
				for _, want := range req.ResourceShareInvitationArns {
					if inv.ResourceShareInvitationArn == want {
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
			}
			if len(req.ResourceShareArns) > 0 {
				matched := false
				for _, want := range req.ResourceShareArns {
					if inv.ResourceShareArn == want {
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
			}
			out = append(out, inv)
		}
		writeJSON(w, http.StatusOK, map[string]any{"resourceShareInvitations": out})
		return true

	case r.Method == http.MethodPost && path == "/acceptresourceshareinvitation":
		var req struct {
			ResourceShareInvitationArn string `json:"resourceShareInvitationArn"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		inv, senderAcct, invReg, _ := s.store.GetInvitation(ctx, caller.SessionID, req.ResourceShareInvitationArn)
		if inv == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "UnknownResourceException: invitation not found"})
			return true
		}
		if inv.ReceiverAccountId != caller.AccountID {
			writeJSON(w, http.StatusForbidden, map[string]string{"message": "OperationNotPermittedException: only receiver account can accept invitation"})
			return true
		}
		inv.Status = "ACCEPTED"
		_ = s.store.PutInvitation(ctx, caller.SessionID, senderAcct, invReg, *inv)
		_ = s.store.PutAssociationWithStatus(ctx, caller.SessionID, inv.ResourceShareArn, "PRINCIPAL", inv.ReceiverAccountId, "", "ASSOCIATED")
		writeJSON(w, http.StatusOK, map[string]any{"resourceShareInvitation": inv})
		return true

	case r.Method == http.MethodPost && path == "/rejectresourceshareinvitation":
		var req struct {
			ResourceShareInvitationArn string `json:"resourceShareInvitationArn"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		inv, senderAcct, invReg, _ := s.store.GetInvitation(ctx, caller.SessionID, req.ResourceShareInvitationArn)
		if inv == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "UnknownResourceException: invitation not found"})
			return true
		}
		if inv.ReceiverAccountId != caller.AccountID {
			writeJSON(w, http.StatusForbidden, map[string]string{"message": "OperationNotPermittedException: only receiver account can reject invitation"})
			return true
		}
		inv.Status = "REJECTED"
		_ = s.store.PutInvitation(ctx, caller.SessionID, senderAcct, invReg, *inv)
		_ = s.store.PutAssociationWithStatus(ctx, caller.SessionID, inv.ResourceShareArn, "PRINCIPAL", inv.ReceiverAccountId, "", "FAILED")
		writeJSON(w, http.StatusOK, map[string]any{"resourceShareInvitation": inv})
		return true

	case r.Method == http.MethodPost && path == "/getresourcepolicies":
		var req struct {
			ResourceArns []string `json:"resourceArns"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		pols := make([]string, 0)
		for _, arn := range req.ResourceArns {
			if owner := resourceOwnerFromARN(arn); owner == "" || owner == caller.AccountID {
				doc, _ := json.Marshal(map[string]any{
					"Version": "2012-10-17",
					"Statement": []map[string]any{{
						"Effect":   "Allow",
						"Action":   "*",
						"Resource": arn,
					}},
				})
				pols = append(pols, string(doc))
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"policies": pols})
		return true
	}

	writeJSON(w, http.StatusBadRequest, map[string]string{"message": "unsupported RAM route: " + r.Method + " " + path})
	return true
}

func (s *Service) isExternalPrincipal(ctx context.Context, sid, callerAcct, principal string) bool {
	p := strings.TrimSpace(principal)
	if p == "" || p == callerAcct || strings.HasSuffix(p, ":account/"+callerAcct) {
		return false
	}
	if strings.Contains(p, ":organization/") || strings.Contains(p, ":ou/") || strings.Contains(p, ":root/") {
		return false
	}
	if s.orgsStore == nil {
		return true
	}
	accts, err := s.orgsStore.ListAllAccounts(ctx, sid)
	if err != nil || len(accts) == 0 {
		return true
	}
	for _, a := range accts {
		if a.ID == p || strings.HasSuffix(p, ":account/"+a.ID) {
			return false
		}
	}
	return true
}
