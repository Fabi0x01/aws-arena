package servicecatalog

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindPortfolio      = "sc_portfolio"
	kindProduct        = "sc_product"
	kindArtifact       = "sc_artifact"
	kindAssocProd      = "sc_assoc_prod"
	kindAssocPrincipal = "sc_assoc_principal"
	kindConstraint     = "sc_constraint"
	kindProvisioned    = "sc_provisioned"
	kindRecord         = "sc_record"
)

type Portfolio struct {
	Id           string  `json:"Id"`
	ARN          string  `json:"ARN"`
	DisplayName  string  `json:"DisplayName"`
	Description  string  `json:"Description,omitempty"`
	ProviderName string  `json:"ProviderName"`
	CreatedTime  float64 `json:"CreatedTime"`
}

type Product struct {
	ProductId           string  `json:"ProductId"`
	ProductARN          string  `json:"ProductARN"`
	Name                string  `json:"Name"`
	Owner               string  `json:"Owner"`
	ShortDescription    string  `json:"ShortDescription,omitempty"`
	Type                string  `json:"Type"`
	CreatedTime         float64 `json:"CreatedTime"`
	DefaultArtifactId   string  `json:"DefaultArtifactId,omitempty"`
	DefaultTemplateBody string  `json:"_templateBody,omitempty"`
	DefaultTemplateURL  string  `json:"_templateUrl,omitempty"`
}

type Artifact struct {
	Id           string  `json:"Id"`
	ProductId    string  `json:"ProductId"`
	Name         string  `json:"Name"`
	Description  string  `json:"Description,omitempty"`
	Type         string  `json:"Type"`
	CreatedTime  float64 `json:"CreatedTime"`
	Active       bool    `json:"Active"`
	TemplateBody string  `json:"_templateBody,omitempty"`
	TemplateURL  string  `json:"_templateUrl,omitempty"`
}

type AssocProduct struct {
	PortfolioId string `json:"PortfolioId"`
	ProductId   string `json:"ProductId"`
}

type AssocPrincipal struct {
	PortfolioId   string `json:"PortfolioId"`
	PrincipalARN  string `json:"PrincipalARN"`
	PrincipalType string `json:"PrincipalType"`
}

type Constraint struct {
	ConstraintId string `json:"ConstraintId"`
	PortfolioId  string `json:"PortfolioId"`
	ProductId    string `json:"ProductId"`
	Type         string `json:"Type"`
	Parameters   string `json:"Parameters"`
	Description  string `json:"Description,omitempty"`
}

type ProvisionedProduct struct {
	Id                     string  `json:"Id"`
	Arn                    string  `json:"Arn"`
	Name                   string  `json:"Name"`
	ProductId              string  `json:"ProductId"`
	ProductName            string  `json:"ProductName,omitempty"`
	ProvisioningArtifactId string  `json:"ProvisioningArtifactId,omitempty"`
	Status                 string  `json:"Status"`
	StatusMessage          string  `json:"StatusMessage,omitempty"`
	Type                   string  `json:"Type"`
	CreatedTime            float64 `json:"CreatedTime"`
	LastRecordId           string  `json:"LastRecordId,omitempty"`
	StackName              string  `json:"_stackName,omitempty"`
	StackId                string  `json:"_stackId,omitempty"`
}

type RecordOutput struct {
	OutputKey   string `json:"OutputKey"`
	OutputValue string `json:"OutputValue"`
	Description string `json:"Description,omitempty"`
}

type Record struct {
	RecordId               string         `json:"RecordId"`
	ProvisionedProductId   string         `json:"ProvisionedProductId"`
	ProvisionedProductName string         `json:"ProvisionedProductName"`
	ProductId              string         `json:"ProductId"`
	ProvisioningArtifactId string         `json:"ProvisioningArtifactId,omitempty"`
	RecordType             string         `json:"RecordType"`
	Status                 string         `json:"Status"`
	CreatedTime            float64        `json:"CreatedTime"`
	UpdatedTime            float64        `json:"UpdatedTime"`
	RecordOutputs          []RecordOutput `json:"RecordOutputs,omitempty"`
	RecordErrors           []string       `json:"RecordErrors,omitempty"`
}

type CallerFunc func(sid string) *sts.CallerIdentity

type Service struct {
	db         *db.Store
	mu         sync.RWMutex
	gw         http.Handler
	seedCaller CallerFunc
}

func NewService(d *db.Store) *Service { return &Service{db: d} }

func (s *Service) SetGateway(gw http.Handler, seedCaller CallerFunc) {
	s.mu.Lock()
	s.gw = gw
	s.seedCaller = seedCaller
	s.mu.Unlock()
}

func (s *Service) callCFN(ctx context.Context, sid, reg string, vals url.Values) (int, []byte, error) {
	s.mu.RLock()
	gw := s.gw
	sc := s.seedCaller
	s.mu.RUnlock()
	if gw == nil || sc == nil {
		return 0, nil, errors.New("gateway not configured")
	}
	caller := sc(sid)
	if caller == nil {
		return 0, nil, errors.New("caller not found")
	}
	vals.Set("Version", "2010-05-15")
	body := []byte(vals.Encode())
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	req = req.WithContext(ctx)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, reg, "cloudformation", time.Now().UTC())
	rr := httptest.NewRecorder()
	gw.ServeHTTP(rr, req)
	return rr.Code, rr.Body.Bytes(), nil
}

func (s *Service) put(ctx context.Context, sid, acct, reg, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx, `
		INSERT INTO dataplane_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sid, acct, reg, kind, id, string(raw), time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Service) get(ctx context.Context, sid, acct, reg, kind, id string, out any) bool {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT data_json FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id).Scan(&raw)
	if err != nil || errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return json.Unmarshal([]byte(raw), out) == nil
}

func (s *Service) del(ctx context.Context, sid, acct, reg, kind, id string) {
	_, _ = s.db.DB().ExecContext(ctx, `
		DELETE FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id)
}

func listTyped[T any](ctx context.Context, s *Service, sid, acct, reg, kind string) []T {
	rows, err := s.db.ReadDB().QueryContext(ctx, `
		SELECT data_json FROM dataplane_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? ORDER BY id`,
		sid, acct, reg, kind)
	if err != nil {
		return []T{}
	}
	defer rows.Close()
	out := make([]T, 0)
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var v T
			if json.Unmarshal([]byte(raw), &v) == nil {
				out = append(out, v)
			}
		}
	}
	return out
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.db == nil {
		return false
	}
	ctx, sid, acct, reg := r.Context(), caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	now := float64(time.Now().UTC().Unix())

	switch p.Operation {
	case "CreatePortfolio":
		var req struct {
			DisplayName  string `json:"DisplayName"`
			Description  string `json:"Description"`
			ProviderName string `json:"ProviderName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.DisplayName == "" {
			writeErr(w, 400, "InvalidParametersException", "DisplayName is required")
			return true
		}
		id := "port-" + randID(6)
		pf := Portfolio{
			Id:           id,
			ARN:          fmt.Sprintf("arn:aws:catalog:%s:%s:portfolio/%s", reg, acct, id),
			DisplayName:  req.DisplayName,
			Description:  req.Description,
			ProviderName: req.ProviderName,
			CreatedTime:  now,
		}
		_ = s.put(ctx, sid, acct, reg, kindPortfolio, id, pf)
		writeJSON(w, 200, map[string]any{"PortfolioDetail": pf, "Tags": []any{}})
		return true

	case "ListPortfolios":
		writeJSON(w, 200, map[string]any{"PortfolioDetails": listTyped[Portfolio](ctx, s, sid, acct, reg, kindPortfolio)})
		return true

	case "DescribePortfolio":
		var req struct {
			Id string `json:"Id"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var pf Portfolio
		if !s.get(ctx, sid, acct, reg, kindPortfolio, req.Id, &pf) {
			writeErr(w, 404, "ResourceNotFoundException", "Portfolio not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"PortfolioDetail": pf, "Tags": []any{}, "TagOptions": []any{}})
		return true

	case "DeletePortfolio":
		var req struct {
			Id string `json:"Id"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, reg, kindPortfolio, req.Id)
		writeJSON(w, 200, map[string]any{})
		return true

	case "CreateProduct":
		var req struct {
			Name                           string `json:"Name"`
			Owner                          string `json:"Owner"`
			Description                    string `json:"Description"`
			ProductType                    string `json:"ProductType"`
			ProvisioningArtifactParameters struct {
				Name        string            `json:"Name"`
				Description string            `json:"Description"`
				Type        string            `json:"Type"`
				Info        map[string]string `json:"Info"`
			} `json:"ProvisioningArtifactParameters"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if req.Name == "" {
			writeErr(w, 400, "InvalidParametersException", "Name is required")
			return true
		}
		if req.ProductType == "" {
			req.ProductType = "CLOUD_FORMATION_TEMPLATE"
		}
		prodID := "prod-" + randID(6)
		artID := "pa-" + randID(6)
		tplBody := req.ProvisioningArtifactParameters.Info["TemplateBody"]
		tplURL := req.ProvisioningArtifactParameters.Info["LoadTemplateFromURL"]
		artName := req.ProvisioningArtifactParameters.Name
		if artName == "" {
			artName = "v1.0"
		}
		art := Artifact{
			Id:           artID,
			ProductId:    prodID,
			Name:         artName,
			Description:  req.ProvisioningArtifactParameters.Description,
			Type:         req.ProductType,
			CreatedTime:  now,
			Active:       true,
			TemplateBody: tplBody,
			TemplateURL:  tplURL,
		}
		prod := Product{
			ProductId:           prodID,
			ProductARN:          fmt.Sprintf("arn:aws:catalog:%s:%s:product/%s", reg, acct, prodID),
			Name:                req.Name,
			Owner:               req.Owner,
			ShortDescription:    req.Description,
			Type:                req.ProductType,
			CreatedTime:         now,
			DefaultArtifactId:   artID,
			DefaultTemplateBody: tplBody,
			DefaultTemplateURL:  tplURL,
		}
		_ = s.put(ctx, sid, acct, reg, kindProduct, prodID, prod)
		_ = s.put(ctx, sid, acct, reg, kindArtifact, artID, art)
		writeJSON(w, 200, map[string]any{
			"ProductViewDetail": map[string]any{
				"ProductViewSummary": map[string]any{
					"ProductId":        prod.ProductId,
					"Name":             prod.Name,
					"Owner":            prod.Owner,
					"ShortDescription": prod.ShortDescription,
					"Type":             prod.Type,
				},
				"ProductARN":  prod.ProductARN,
				"CreatedTime": prod.CreatedTime,
				"Status":      "CREATED",
			},
			"ProvisioningArtifactDetail": art,
		})
		return true

	case "CreateProvisioningArtifact":
		var req struct {
			ProductId  string `json:"ProductId"`
			Parameters struct {
				Name        string            `json:"Name"`
				Description string            `json:"Description"`
				Type        string            `json:"Type"`
				Info        map[string]string `json:"Info"`
			} `json:"Parameters"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var prod Product
		if !s.get(ctx, sid, acct, reg, kindProduct, req.ProductId, &prod) {
			writeErr(w, 404, "ResourceNotFoundException", "Product not found")
			return true
		}
		artID := "pa-" + randID(6)
		art := Artifact{
			Id:           artID,
			ProductId:    req.ProductId,
			Name:         req.Parameters.Name,
			Description:  req.Parameters.Description,
			Type:         "CLOUD_FORMATION_TEMPLATE",
			CreatedTime:  now,
			Active:       true,
			TemplateBody: req.Parameters.Info["TemplateBody"],
			TemplateURL:  req.Parameters.Info["LoadTemplateFromURL"],
		}
		_ = s.put(ctx, sid, acct, reg, kindArtifact, artID, art)
		if prod.DefaultArtifactId == "" {
			prod.DefaultArtifactId = artID
			_ = s.put(ctx, sid, acct, reg, kindProduct, prod.ProductId, prod)
		}
		writeJSON(w, 200, map[string]any{"ProvisioningArtifactDetail": art, "Status": "CREATED"})
		return true

	case "SearchProductsAsAdmin":
		prods := listTyped[Product](ctx, s, sid, acct, reg, kindProduct)
		details := make([]map[string]any, 0, len(prods))
		for _, prod := range prods {
			details = append(details, map[string]any{
				"ProductViewSummary": map[string]any{
					"ProductId":        prod.ProductId,
					"Name":             prod.Name,
					"Owner":            prod.Owner,
					"ShortDescription": prod.ShortDescription,
					"Type":             prod.Type,
				},
				"ProductARN":  prod.ProductARN,
				"CreatedTime": prod.CreatedTime,
				"Status":      "CREATED",
			})
		}
		writeJSON(w, 200, map[string]any{"ProductViewDetails": details})
		return true

	case "DescribeProductAsAdmin":
		var req struct {
			Id string `json:"Id"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var prod Product
		if !s.get(ctx, sid, acct, reg, kindProduct, req.Id, &prod) {
			writeErr(w, 404, "ResourceNotFoundException", "Product not found")
			return true
		}
		arts := listTyped[Artifact](ctx, s, sid, acct, reg, kindArtifact)
		var paList []Artifact
		for _, a := range arts {
			if a.ProductId == prod.ProductId {
				paList = append(paList, a)
			}
		}
		writeJSON(w, 200, map[string]any{
			"ProductViewDetail": map[string]any{
				"ProductViewSummary": map[string]any{
					"ProductId":        prod.ProductId,
					"Name":             prod.Name,
					"Owner":            prod.Owner,
					"ShortDescription": prod.ShortDescription,
					"Type":             prod.Type,
				},
				"ProductARN":  prod.ProductARN,
				"CreatedTime": prod.CreatedTime,
				"Status":      "CREATED",
			},
			"ProvisioningArtifactSummaries": paList,
		})
		return true

	case "DeleteProduct":
		var req struct {
			Id string `json:"Id"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, reg, kindProduct, req.Id)
		writeJSON(w, 200, map[string]any{})
		return true

	case "AssociateProductWithPortfolio":
		var req AssocProduct
		_ = json.Unmarshal(p.RawBody, &req)
		_ = s.put(ctx, sid, acct, reg, kindAssocProd, req.PortfolioId+":"+req.ProductId, req)
		writeJSON(w, 200, map[string]any{})
		return true

	case "DisassociateProductFromPortfolio":
		var req AssocProduct
		_ = json.Unmarshal(p.RawBody, &req)
		s.del(ctx, sid, acct, reg, kindAssocProd, req.PortfolioId+":"+req.ProductId)
		writeJSON(w, 200, map[string]any{})
		return true

	case "ListPortfoliosForProduct":
		var req struct {
			ProductId string `json:"ProductId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		assocs := listTyped[AssocProduct](ctx, s, sid, acct, reg, kindAssocProd)
		var out []Portfolio
		for _, a := range assocs {
			if a.ProductId == req.ProductId {
				var pf Portfolio
				if s.get(ctx, sid, acct, reg, kindPortfolio, a.PortfolioId, &pf) {
					out = append(out, pf)
				}
			}
		}
		writeJSON(w, 200, map[string]any{"PortfolioDetails": out})
		return true

	case "AssociatePrincipalWithPortfolio":
		var req AssocPrincipal
		_ = json.Unmarshal(p.RawBody, &req)
		if req.PrincipalType == "" {
			req.PrincipalType = "IAM"
		}
		_ = s.put(ctx, sid, acct, reg, kindAssocPrincipal, req.PortfolioId+":"+req.PrincipalARN, req)
		writeJSON(w, 200, map[string]any{})
		return true

	case "CreateConstraint":
		var req Constraint
		_ = json.Unmarshal(p.RawBody, &req)
		req.ConstraintId = "cons-" + randID(6)
		_ = s.put(ctx, sid, acct, reg, kindConstraint, req.ConstraintId, req)
		writeJSON(w, 200, map[string]any{"ConstraintDetail": req, "ConstraintParameters": req.Parameters, "Status": "AVAILABLE"})
		return true

	case "ListConstraintsForPortfolio":
		var req struct {
			PortfolioId string `json:"PortfolioId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all := listTyped[Constraint](ctx, s, sid, acct, reg, kindConstraint)
		out := make([]Constraint, 0)
		for _, c := range all {
			if req.PortfolioId == "" || c.PortfolioId == req.PortfolioId {
				out = append(out, c)
			}
		}
		writeJSON(w, 200, map[string]any{"ConstraintDetails": out})
		return true

	case "ProvisionProduct":
		var req struct {
			ProductId              string `json:"ProductId"`
			ProvisioningArtifactId string `json:"ProvisioningArtifactId"`
			ProvisionedProductName string `json:"ProvisionedProductName"`
			ProvisioningParameters []struct {
				Key   string `json:"Key"`
				Value string `json:"Value"`
			} `json:"ProvisioningParameters"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var prod Product
		if !s.get(ctx, sid, acct, reg, kindProduct, req.ProductId, &prod) {
			writeErr(w, 404, "ResourceNotFoundException", "Product not found: "+req.ProductId)
			return true
		}
		tplBody := prod.DefaultTemplateBody
		tplURL := prod.DefaultTemplateURL
		artID := req.ProvisioningArtifactId
		if artID == "" {
			artID = prod.DefaultArtifactId
		}
		if artID != "" {
			var art Artifact
			if s.get(ctx, sid, acct, reg, kindArtifact, artID, &art) {
				if art.TemplateBody != "" {
					tplBody = art.TemplateBody
				}
				if art.TemplateURL != "" {
					tplURL = art.TemplateURL
				}
			}
		}
		if strings.TrimSpace(tplBody) == "" && strings.TrimSpace(tplURL) == "" {
			tplBody = `{"AWSTemplateFormatVersion":"2010-09-09","Description":"Service Catalog product","Outputs":{"ProductId":{"Value":"` + prod.ProductId + `"}}}`
		}
		ppID := "pp-" + randID(6)
		recID := "rec-" + randID(6)
		stackName := "SC-" + acct + "-" + ppID
		status := "AVAILABLE"
		statusMsg := ""
		stackID := ""
		var recErrs []string

		vals := url.Values{"Action": {"CreateStack"}, "StackName": {stackName}}
		if strings.TrimSpace(tplBody) != "" {
			vals.Set("TemplateBody", tplBody)
		} else {
			vals.Set("TemplateURL", tplURL)
		}
		for i, param := range req.ProvisioningParameters {
			vals.Set(fmt.Sprintf("Parameters.member.%d.ParameterKey", i+1), param.Key)
			vals.Set(fmt.Sprintf("Parameters.member.%d.ParameterValue", i+1), param.Value)
		}
		if code, body, err := s.callCFN(ctx, sid, reg, vals); err == nil {
			if code >= 400 {
				status = "ERROR"
				statusMsg = string(body)
				recErrs = append(recErrs, statusMsg)
			} else {
				var csResp struct {
					StackId string `xml:"CreateStackResult>StackId"`
				}
				_ = xml.Unmarshal(body, &csResp)
				stackID = csResp.StackId
			}
		}

		pp := ProvisionedProduct{
			Id:                     ppID,
			Arn:                    fmt.Sprintf("arn:aws:servicecatalog:%s:%s:stack/%s/%s", reg, acct, req.ProvisionedProductName, ppID),
			Name:                   req.ProvisionedProductName,
			ProductId:              prod.ProductId,
			ProductName:            prod.Name,
			ProvisioningArtifactId: artID,
			Status:                 status,
			StatusMessage:          statusMsg,
			Type:                   "CFN_STACK",
			CreatedTime:            now,
			LastRecordId:           recID,
			StackName:              stackName,
			StackId:                stackID,
		}
		rec := Record{
			RecordId:               recID,
			ProvisionedProductId:   ppID,
			ProvisionedProductName: req.ProvisionedProductName,
			ProductId:              prod.ProductId,
			ProvisioningArtifactId: artID,
			RecordType:             "PROVISION_PRODUCT",
			Status:                 map[bool]string{true: "SUCCEEDED", false: "FAILED"}[status == "AVAILABLE"],
			CreatedTime:            now,
			UpdatedTime:            now,
			RecordErrors:           recErrs,
		}
		_ = s.put(ctx, sid, acct, reg, kindProvisioned, ppID, pp)
		_ = s.put(ctx, sid, acct, reg, kindRecord, recID, rec)
		writeJSON(w, 200, map[string]any{"RecordDetail": rec})
		return true

	case "SearchProvisionedProducts":
		all := listTyped[ProvisionedProduct](ctx, s, sid, acct, reg, kindProvisioned)
		writeJSON(w, 200, map[string]any{"ProvisionedProducts": all, "TotalResultsCount": len(all)})
		return true

	case "DescribeProvisionedProduct":
		var req struct {
			Id   string `json:"Id"`
			Name string `json:"Name"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		pp := s.findProvisioned(ctx, sid, acct, reg, req.Id, req.Name)
		if pp == nil {
			writeErr(w, 404, "ResourceNotFoundException", "Provisioned product not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"ProvisionedProductDetail": pp})
		return true

	case "GetProvisionedProductOutputs":
		var req struct {
			ProvisionedProductId   string `json:"ProvisionedProductId"`
			ProvisionedProductName string `json:"ProvisionedProductName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		pp := s.findProvisioned(ctx, sid, acct, reg, req.ProvisionedProductId, req.ProvisionedProductName)
		if pp == nil {
			writeErr(w, 404, "ResourceNotFoundException", "Provisioned product not found")
			return true
		}
		outputs := make([]RecordOutput, 0)
		if pp.StackName != "" {
			if code, body, err := s.callCFN(ctx, sid, reg, url.Values{"Action": {"DescribeStacks"}, "StackName": {pp.StackName}}); err == nil && code < 400 {
				var dsResp struct {
					Stacks []struct {
						Outputs []RecordOutput `xml:"Outputs>member"`
					} `xml:"DescribeStacksResult>Stacks>member"`
				}
				if xml.Unmarshal(body, &dsResp) == nil && len(dsResp.Stacks) > 0 {
					outputs = append(outputs, dsResp.Stacks[0].Outputs...)
				}
			}
		}
		writeJSON(w, 200, map[string]any{"Outputs": outputs})
		return true

	case "DescribeRecord":
		var req struct {
			Id string `json:"Id"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var rec Record
		if !s.get(ctx, sid, acct, reg, kindRecord, req.Id, &rec) {
			writeErr(w, 404, "ResourceNotFoundException", "Record not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"RecordDetail": rec, "RecordOutputs": rec.RecordOutputs})
		return true

	case "TerminateProvisionedProduct":
		var req struct {
			ProvisionedProductId   string `json:"ProvisionedProductId"`
			ProvisionedProductName string `json:"ProvisionedProductName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		pp := s.findProvisioned(ctx, sid, acct, reg, req.ProvisionedProductId, req.ProvisionedProductName)
		if pp == nil {
			writeErr(w, 404, "ResourceNotFoundException", "Provisioned product not found")
			return true
		}
		if pp.StackName != "" {
			_, _, _ = s.callCFN(ctx, sid, reg, url.Values{"Action": {"DeleteStack"}, "StackName": {pp.StackName}})
		}
		s.del(ctx, sid, acct, reg, kindProvisioned, pp.Id)
		recID := "rec-" + randID(6)
		rec := Record{
			RecordId:               recID,
			ProvisionedProductId:   pp.Id,
			ProvisionedProductName: pp.Name,
			ProductId:              pp.ProductId,
			RecordType:             "TERMINATE_PROVISIONED_PRODUCT",
			Status:                 "SUCCEEDED",
			CreatedTime:            now,
			UpdatedTime:            now,
		}
		_ = s.put(ctx, sid, acct, reg, kindRecord, recID, rec)
		writeJSON(w, 200, map[string]any{"RecordDetail": rec})
		return true
	}
	return false
}

func (s *Service) findProvisioned(ctx context.Context, sid, acct, reg, id, name string) *ProvisionedProduct {
	if id != "" {
		var pp ProvisionedProduct
		if s.get(ctx, sid, acct, reg, kindProvisioned, id, &pp) {
			return &pp
		}
	}
	if name != "" {
		for _, pp := range listTyped[ProvisionedProduct](ctx, s, sid, acct, reg, kindProvisioned) {
			if pp.Name == name {
				cp := pp
				return &cp
			}
		}
	}
	return nil
}

func randID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"__type": code, "message": msg})
}
