package billing

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindCURReport    = "cur_report"
	kindBudgetAction = "budget_action"
)

// ReportDefinition models an AWS Cost and Usage Report (CUR) definition.
type ReportDefinition struct {
	ReportName                 string   `json:"ReportName"`
	TimeUnit                   string   `json:"TimeUnit"`
	Format                     string   `json:"Format"`
	Compression                string   `json:"Compression"`
	AdditionalSchemaElements   []string `json:"AdditionalSchemaElements,omitempty"`
	S3Bucket                   string   `json:"S3Bucket"`
	S3Prefix                   string   `json:"S3Prefix"`
	S3Region                   string   `json:"S3Region"`
	AdditionalArtifacts        []string `json:"AdditionalArtifacts,omitempty"`
	RefreshClosedReports       bool     `json:"RefreshClosedReports,omitempty"`
	ReportVersioning           string   `json:"ReportVersioning,omitempty"`
	BillingViewArn             string   `json:"BillingViewArn,omitempty"`
}

// BudgetAction models an AWS Budgets action persisted in extra_services_resources.
type BudgetAction struct {
	ActionId            string            `json:"ActionId"`
	BudgetName          string            `json:"BudgetName"`
	NotificationType    string            `json:"NotificationType"`
	ActionType          string            `json:"ActionType"`
	ActionThreshold     map[string]any    `json:"ActionThreshold,omitempty"`
	Definition          map[string]any    `json:"Definition,omitempty"`
	ExecutionRoleArn    string            `json:"ExecutionRoleArn,omitempty"`
	ApprovalModel       string            `json:"ApprovalModel,omitempty"`
	Subscribers         []Subscriber      `json:"Subscribers,omitempty"`
	Status              string            `json:"Status"`
	LastExecutionResult string            `json:"LastExecutionResult,omitempty"`
}

// SetGateway attaches the internal AWS gateway so CUR delivery and cross-service calls work natively.
func (s *Service) SetGateway(gw http.Handler, seedCaller func(sid string) *sts.CallerIdentity) {
	s.mu.Lock()
	s.gw = gw
	s.seedCaller = seedCaller
	s.mu.Unlock()
}

// SetAlertDispatcher attaches a callback invoked when a budget notification threshold is breached.
func (s *Service) SetAlertDispatcher(fn func(ctx context.Context, sid, acct, reg, subType, addr, subject, body string)) {
	s.mu.Lock()
	s.alertDispatcher = fn
	s.mu.Unlock()
}

func (s *Service) putExtra(ctx context.Context, sid, acct, reg, kind, id string, val any) error {
	if s.store == nil || s.store.db == nil {
		return nil
	}
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.store.db.WriteDB().ExecContext(ctx, `
		INSERT INTO extra_services_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET
			data_json=excluded.data_json,
			updated_at=excluded.updated_at`,
		sid, acct, reg, kind, id, string(raw), nowStr(),
	)
	return err
}

func (s *Service) getExtra(ctx context.Context, sid, acct, reg, kind, id string, out any) (bool, error) {
	if s.store == nil || s.store.db == nil {
		return false, nil
	}
	var raw string
	err := s.store.db.ReadDB().QueryRowContext(ctx, `
		SELECT data_json FROM extra_services_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), out)
}

func (s *Service) deleteExtra(ctx context.Context, sid, acct, reg, kind, id string) error {
	if s.store == nil || s.store.db == nil {
		return nil
	}
	_, err := s.store.db.WriteDB().ExecContext(ctx, `
		DELETE FROM extra_services_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id,
	)
	return err
}

func listExtras[T any](ctx context.Context, s *Service, sid, acct, reg, kind string) []T {
	if s.store == nil || s.store.db == nil {
		return []T{}
	}
	rows, err := s.store.db.ReadDB().QueryContext(ctx, `
		SELECT data_json FROM extra_services_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=?
		ORDER BY id`,
		sid, acct, reg, kind,
	)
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

func skuAttributes(sku PricingSKU) map[string]string {
	attrs := map[string]string{
		"servicecode":     sku.ServiceCode,
		"location":        sku.Location,
		"regionCode":      sku.Region,
		"usagetype":       sku.UsageType,
		"operatingSystem": "Linux",
	}
	if sku.InstanceType != "" {
		attrs["instanceType"] = sku.InstanceType
	}
	if sku.VolumeApiName != "" {
		attrs["volumeApiName"] = sku.VolumeApiName
	}
	if sku.FreeTierEligible {
		attrs["freeTierEligible"] = "true"
	}
	return attrs
}

func formatPriceListJSON(sku PricingSKU) string {
	offerTermCode := sku.SKU + ".JRTCKXETXF"
	rateCode := offerTermCode + ".6YS6EN2CT7"
	doc := map[string]any{
		"product": map[string]any{
			"sku":           sku.SKU,
			"productFamily": sku.ProductFamily,
			"attributes":    skuAttributes(sku),
		},
		"serviceCode": sku.ServiceCode,
		"terms": map[string]any{
			"OnDemand": map[string]any{
				offerTermCode: map[string]any{
					"offerTermCode": offerTermCode,
					"sku":           sku.SKU,
					"priceDimensions": map[string]any{
						rateCode: map[string]any{
							"rateCode":    rateCode,
							"description": sku.Description,
							"unit":        sku.Unit,
							"pricePerUnit": map[string]string{
								"USD": fmt.Sprintf("%.6f", sku.PricePerUnitUSD),
							},
						},
					},
				},
			},
		},
	}
	b, _ := json.Marshal(doc)
	return string(b)
}

func (s *Service) handlePricing(w http.ResponseWriter, pr *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
	catalog := DefaultPricingCatalog()
	standardAttrs := []string{"instanceType", "location", "regionCode", "volumeApiName", "usagetype", "operatingSystem"}

	switch pr.Operation {
	case "DescribeServices":
		var req struct {
			ServiceCode string `json:"ServiceCode"`
			MaxResults  int    `json:"MaxResults"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		seen := map[string]bool{}
		codes := make([]string, 0)
		for _, sku := range catalog {
			if req.ServiceCode != "" && !strings.EqualFold(sku.ServiceCode, req.ServiceCode) {
				continue
			}
			if !seen[sku.ServiceCode] {
				seen[sku.ServiceCode] = true
				codes = append(codes, sku.ServiceCode)
			}
		}
		sort.Strings(codes)
		if req.MaxResults > 0 && len(codes) > req.MaxResults {
			codes = codes[:req.MaxResults]
		}
		svcs := make([]map[string]any, 0, len(codes))
		for _, code := range codes {
			svcs = append(svcs, map[string]any{
				"ServiceCode":    code,
				"AttributeNames": standardAttrs,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"Services":      svcs,
			"FormatVersion": "aws_v1",
		})
		return true

	case "GetAttributeValues":
		var req struct {
			ServiceCode   string `json:"ServiceCode"`
			AttributeName string `json:"AttributeName"`
			MaxResults    int    `json:"MaxResults"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		seen := map[string]bool{}
		vals := make([]string, 0)
		for _, sku := range catalog {
			if req.ServiceCode != "" && !strings.EqualFold(sku.ServiceCode, req.ServiceCode) {
				continue
			}
			attrs := skuAttributes(sku)
			for k, v := range attrs {
				if strings.EqualFold(k, req.AttributeName) && v != "" && !seen[v] {
					seen[v] = true
					vals = append(vals, v)
				}
			}
		}
		sort.Strings(vals)
		if req.MaxResults > 0 && len(vals) > req.MaxResults {
			vals = vals[:req.MaxResults]
		}
		out := make([]map[string]string, 0, len(vals))
		for _, v := range vals {
			out = append(out, map[string]string{"Value": v})
		}
		writeJSON(w, http.StatusOK, map[string]any{"AttributeValues": out})
		return true

	case "GetProducts":
		var req struct {
			ServiceCode string `json:"ServiceCode"`
			Filters     []struct {
				Type  string `json:"Type"`
				Field string `json:"Field"`
				Value string `json:"Value"`
			} `json:"Filters"`
			MaxResults int `json:"MaxResults"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		priceList := make([]string, 0)
		for _, sku := range catalog {
			if req.ServiceCode != "" && !strings.EqualFold(sku.ServiceCode, req.ServiceCode) {
				continue
			}
			attrs := skuAttributes(sku)
			matched := true
			for _, f := range req.Filters {
				if f.Field == "" {
					continue
				}
				actual := ""
				for k, v := range attrs {
					if strings.EqualFold(k, f.Field) {
						actual = v
						break
					}
				}
				if !strings.EqualFold(actual, f.Value) {
					matched = false
					break
				}
			}
			if !matched {
				continue
			}
			priceList = append(priceList, formatPriceListJSON(sku))
			if req.MaxResults > 0 && len(priceList) >= req.MaxResults {
				break
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"FormatVersion": "aws_v1",
			"PriceList":     priceList,
		})
		return true

	default:
		writeErr(w, http.StatusBadRequest, "UnsupportedOperation", "unsupported Pricing operation: "+pr.Operation)
		return true
	}
}

func (s *Service) handleCUR(w http.ResponseWriter, pr *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := context.Background()
	const curRegion = "us-east-1"

	switch pr.Operation {
	case "PutReportDefinition":
		var req struct {
			ReportDefinition ReportDefinition `json:"ReportDefinition"`
		}
		if err := json.Unmarshal(pr.RawBody, &req); err != nil || strings.TrimSpace(req.ReportDefinition.ReportName) == "" {
			writeErr(w, http.StatusBadRequest, "ValidationException", "ReportDefinition.ReportName is required")
			return true
		}
		def := req.ReportDefinition
		def.ReportName = strings.TrimSpace(def.ReportName)
		if def.TimeUnit == "" {
			def.TimeUnit = "HOURLY"
		}
		if def.Format == "" {
			def.Format = "textORcsv"
		}
		if def.Compression == "" {
			def.Compression = "GZIP"
		}
		if def.S3Region == "" {
			def.S3Region = curRegion
		}
		if err := s.putExtra(ctx, caller.SessionID, caller.AccountID, curRegion, kindCURReport, def.ReportName, def); err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalErrorException", err.Error())
			return true
		}
		_, _, _ = s.DeliverCURReport(ctx, caller.SessionID, caller.AccountID, def)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DescribeReportDefinitions":
		defs := listExtras[ReportDefinition](ctx, s, caller.SessionID, caller.AccountID, curRegion, kindCURReport)
		writeJSON(w, http.StatusOK, map[string]any{"ReportDefinitions": defs})
		return true

	case "ModifyReportDefinition":
		var req struct {
			ReportName       string           `json:"ReportName"`
			ReportDefinition ReportDefinition `json:"ReportDefinition"`
		}
		if err := json.Unmarshal(pr.RawBody, &req); err != nil || strings.TrimSpace(req.ReportName) == "" {
			writeErr(w, http.StatusBadRequest, "ValidationException", "ReportName is required")
			return true
		}
		name := strings.TrimSpace(req.ReportName)
		var existing ReportDefinition
		if ok, _ := s.getExtra(ctx, caller.SessionID, caller.AccountID, curRegion, kindCURReport, name, &existing); !ok {
			writeErr(w, http.StatusBadRequest, "ValidationException", "Report definition not found: "+name)
			return true
		}
		def := req.ReportDefinition
		def.ReportName = name
		if def.TimeUnit == "" {
			def.TimeUnit = existing.TimeUnit
		}
		if def.Format == "" {
			def.Format = existing.Format
		}
		if def.Compression == "" {
			def.Compression = existing.Compression
		}
		if def.S3Bucket == "" {
			def.S3Bucket = existing.S3Bucket
		}
		if def.S3Prefix == "" {
			def.S3Prefix = existing.S3Prefix
		}
		if def.S3Region == "" {
			def.S3Region = existing.S3Region
		}
		if err := s.putExtra(ctx, caller.SessionID, caller.AccountID, curRegion, kindCURReport, name, def); err != nil {
			writeErr(w, http.StatusInternalServerError, "InternalErrorException", err.Error())
			return true
		}
		_, _, _ = s.DeliverCURReport(ctx, caller.SessionID, caller.AccountID, def)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DeleteReportDefinition":
		var req struct {
			ReportName string `json:"ReportName"`
		}
		_ = json.Unmarshal(pr.RawBody, &req)
		name := strings.TrimSpace(req.ReportName)
		_ = s.deleteExtra(ctx, caller.SessionID, caller.AccountID, curRegion, kindCURReport, name)
		writeJSON(w, http.StatusOK, map[string]any{"ResponseMessage": "Successfully deleted report definition: " + name})
		return true

	default:
		writeErr(w, http.StatusBadRequest, "UnsupportedOperation", "unsupported CUR operation: "+pr.Operation)
		return true
	}
}

// DeliverCURReport generates a real AWS CUR CSV (optionally gzipped) and Manifest.json
// from live Estimator line items and uploads both to S3 via the internal gateway when configured.
func (s *Service) DeliverCURReport(ctx context.Context, sid, acct string, def ReportDefinition) (csvKey, manifestKey string, err error) {
	if def.S3Bucket == "" {
		return "", "", nil
	}
	now := time.Now().UTC()
	periodStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	periodEnd := periodStart.AddDate(0, 1, 0)
	periodSlug := periodStart.Format("20060102") + "-" + periodEnd.Format("20060102")

	var items []LineItem
	if s.mgmtAccountFn != nil && s.mgmtAccountFn(ctx, sid) == acct {
		items, _ = s.est.EstimateSession(ctx, sid)
	} else {
		items, _ = s.est.EstimateFiltered(ctx, sid, acct, "")
	}

	var csvBuf bytes.Buffer
	csvBuf.WriteString("identity/LineItemId,bill/PayerAccountId,lineItem/UsageAccountId,lineItem/ProductCode,lineItem/UsageType,lineItem/ResourceId,lineItem/UsageAmount,lineItem/UnblendedRate,lineItem/UnblendedCost,product/region\n")
	for i, it := range items {
		rate := 0.0
		if it.UsageQty > 0 {
			rate = it.CurrentUSD / it.UsageQty
		}
		ut := it.UsageType
		if ut == "" {
			ut = it.Region + "-" + it.UsageUnit
		}
		fmt.Fprintf(&csvBuf, "li-%06d,%s,%s,Amazon%s,%s,%s,%.4f,%.6f,%.4f,%s\n",
			i+1, acct, it.AccountID, it.Service, ut, it.ResourceID, it.UsageQty, rate, it.CurrentUSD, it.Region)
	}

	payload := csvBuf.Bytes()
	ext := ".csv"
	contentType := "text/csv"
	if strings.EqualFold(def.Compression, "GZIP") {
		var gz bytes.Buffer
		gw := gzip.NewWriter(&gz)
		_, _ = gw.Write(payload)
		_ = gw.Close()
		payload = gz.Bytes()
		ext = ".csv.gz"
		contentType = "application/gzip"
	}

	prefix := strings.Trim(def.S3Prefix, "/")
	base := def.ReportName + "/" + periodSlug
	if prefix != "" {
		base = prefix + "/" + base
	}
	csvKey = base + "/" + def.ReportName + "-00001" + ext
	manifestKey = base + "/" + def.ReportName + "-Manifest.json"

	manifest := map[string]any{
		"assemblyId": periodStart.Format("20060102T150405Z"),
		"account":    acct,
		"columns": []map[string]string{
			{"category": "identity", "name": "LineItemId"},
			{"category": "bill", "name": "PayerAccountId"},
			{"category": "lineItem", "name": "UsageAccountId"},
			{"category": "lineItem", "name": "ProductCode"},
			{"category": "lineItem", "name": "UsageType"},
			{"category": "lineItem", "name": "ResourceId"},
			{"category": "lineItem", "name": "UsageAmount"},
			{"category": "lineItem", "name": "UnblendedRate"},
			{"category": "lineItem", "name": "UnblendedCost"},
			{"category": "product", "name": "region"},
		},
		"charset":     "UTF-8",
		"compression": def.Compression,
		"contentType": contentType,
		"reportId":    def.ReportName,
		"reportName":  def.ReportName,
		"billingPeriod": map[string]string{
			"start": periodStart.Format("20060102T150405.000Z"),
			"end":   periodEnd.Format("20060102T150405.000Z"),
		},
		"bucket":     def.S3Bucket,
		"reportKeys": []string{csvKey},
	}
	manifestBytes, _ := json.MarshalIndent(manifest, "", "  ")

	s.mu.Lock()
	gwHandler := s.gw
	sc := s.seedCaller
	s.mu.Unlock()
	if gwHandler == nil || sc == nil {
		return csvKey, manifestKey, nil
	}
	caller := sc(sid)
	if caller == nil {
		return csvKey, manifestKey, nil
	}
	reg := def.S3Region
	if reg == "" {
		reg = "us-east-1"
	}
	putS3 := func(key string, body []byte, ct string) error {
		escaped := escapeS3Key(key)
		req := httptest.NewRequest(http.MethodPut, "/"+url.PathEscape(def.S3Bucket)+"/"+escaped, bytes.NewReader(body))
		req = req.WithContext(gateway.WithInternalCall(ctx))
		req.Header.Set("Content-Type", ct)
		if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
			req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
		}
		gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, reg, "s3", time.Now().UTC())
		rr := httptest.NewRecorder()
		gwHandler.ServeHTTP(rr, req)
		if rr.Code >= 400 {
			return fmt.Errorf("S3 PUT %s/%s failed (%d)", def.S3Bucket, key, rr.Code)
		}
		return nil
	}
	if err := putS3(csvKey, payload, contentType); err != nil {
		return csvKey, manifestKey, err
	}
	if err := putS3(manifestKey, manifestBytes, "application/json"); err != nil {
		return csvKey, manifestKey, err
	}
	return csvKey, manifestKey, nil
}

func escapeS3Key(key string) string {
	parts := strings.Split(strings.TrimPrefix(key, "/"), "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}
