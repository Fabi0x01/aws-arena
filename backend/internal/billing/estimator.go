package billing

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

const (
	NATGatewayHourlyRate  = 0.045
	EIPHourlyRate         = 0.005
	TGWHourlyRate         = 0.05
	VPCEHourlyRate        = 0.01
	ELBHourlyRate         = 0.0225
	EKSHourlyRate         = 0.10
	RDSHourlyRate         = 0.06
	ElastiCacheHourlyRate = 0.034
	RedshiftHourlyRate    = 0.25
	ECSTaskVCPUHourlyRate = 0.04048
	ECSTaskMemGBHourRate  = 0.004445
)

var ec2HourlyRates = map[string]float64{
	"t2.nano":   0.0058,
	"t2.micro":  0.0116,
	"t2.small":  0.0230,
	"t2.medium": 0.0464,
	"t2.large":  0.0928,
	"t3.nano":   0.0052,
	"t3.micro":  0.0104,
	"t3.small":  0.0208,
	"t3.medium": 0.0416,
	"t3.large":  0.0832,
	"t3.xlarge": 0.1664,
	"m5.large":  0.0960,
	"m5.xlarge": 0.1920,
	"c5.large":  0.0850,
	"c5.xlarge": 0.1700,
	"r5.large":  0.1260,
}

func EC2HourlyRate(instanceType string) float64 {
	if r, ok := ec2HourlyRates[strings.ToLower(strings.TrimSpace(instanceType))]; ok {
		return r
	}
	return 0.0300
}

func EBSMonthlyRatePerGB(volumeType string) float64 {
	switch strings.ToLower(strings.TrimSpace(volumeType)) {
	case "gp2":
		return 0.10
	case "io1", "io2":
		return 0.125
	case "st1":
		return 0.045
	case "sc1":
		return 0.015
	default:
		return 0.08
	}
}

func RoundUSD(v float64) float64 {
	return math.Round(v*100) / 100
}

// Estimator computes live deterministic AWS cost line items from SQLite control-plane state.
type Estimator struct {
	db      *db.Store
	extraFn func(ctx context.Context, sid string) []LineItem
}

func NewEstimator(d *db.Store) *Estimator {
	return &Estimator{db: d}
}

// WithExtraItems lets callers inject emulator-backed line items (e.g., RDS/ElastiCache).
func (e *Estimator) WithExtraItems(fn func(ctx context.Context, sid string) []LineItem) *Estimator {
	e.extraFn = fn
	return e
}

func parseTagsAny(v any) map[string]string {
	out := map[string]string{}
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if s, ok := val.(string); ok {
				out[k] = s
			}
		}
	case map[string]string:
		for k, val := range t {
			out[k] = val
		}
	case []any:
		for _, item := range t {
			if m, ok := item.(map[string]any); ok {
				k, _ := m["Key"].(string)
				if k == "" {
					k, _ = m["key"].(string)
				}
				val, _ := m["Value"].(string)
				if val == "" {
					val, _ = m["value"].(string)
				}
				if k != "" {
					out[k] = val
				}
			}
		}
	}
	return out
}

func MonthClock(now time.Time) (hoursElapsed, hoursInMonth, fraction float64) {
	now = now.UTC()
	daysInMonth := time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
	daysElapsed := now.Day()
	if daysElapsed < 1 {
		daysElapsed = 1
	}
	if daysElapsed > daysInMonth {
		daysElapsed = daysInMonth
	}
	hoursElapsed = float64(daysElapsed * 24)
	hoursInMonth = float64(daysInMonth * 24)
	fraction = hoursElapsed / hoursInMonth
	return
}

// EstimateSession returns priced line items and aggregated CostSummary for all resources in sid.
func (e *Estimator) EstimateSession(ctx context.Context, sid string) ([]LineItem, CostSummary) {
	return e.EstimateFiltered(ctx, sid, "", "")
}

// EstimateFiltered computes costs optionally restricted to accountID and/or region.
func (e *Estimator) EstimateFiltered(ctx context.Context, sid, accountID, region string) ([]LineItem, CostSummary) {
	hoursElapsed, hoursInMonth, frac := MonthClock(time.Now().UTC())
	items := make([]LineItem, 0)

	if e != nil && e.db != nil {
		// EC2 resources (instance, volume, natgw, eip, tgw, vpce)
		q := `SELECT account_id, region, kind, id, data_json FROM ec2_resources WHERE session_id=? AND kind IN ('instance','volume','natgw','eip','tgw','vpce')`
		args := []any{sid}
		if accountID != "" {
			q += ` AND account_id=?`
			args = append(args, accountID)
		}
		if region != "" {
			q += ` AND region=?`
			args = append(args, region)
		}
		if rows, err := e.db.ReadDB().QueryContext(ctx, q, args...); err == nil {
			for rows.Next() {
				var acct, reg, kind, id, raw string
				if rows.Scan(&acct, &reg, &kind, &id, &raw) != nil {
					continue
				}
				var m map[string]any
				if json.Unmarshal([]byte(raw), &m) != nil {
					continue
				}
				tags := parseTagsAny(m["Tags"])
				if len(tags) == 0 {
					tags = parseTagsAny(m["tags"])
				}
				switch kind {
				case "instance":
					state := extractStringState(firstNonNil(m["state"], m["State"]))
					if strings.EqualFold(state, "terminated") || strings.EqualFold(state, "stopped") {
						continue
					}
					it := firstString(m, "instance_type", "InstanceType")
					rate := EC2HourlyRate(it)
					items = append(items, LineItem{
						Service: "EC2", AccountID: acct, Region: reg, ResourceID: id,
						CurrentUSD: rate * hoursElapsed, MonthlyUSD: rate * hoursInMonth,
						UsageQty: hoursElapsed, UsageUnit: "Hrs", Tags: tags,
					})
				case "volume":
					state := firstString(m, "state", "State")
					if strings.EqualFold(state, "deleted") {
						continue
					}
					sizeGB := toFloat(firstNonNil(m["size_gb"], m["Size"], m["SizeGB"]))
					if sizeGB <= 0 {
						continue
					}
					vType := firstString(m, "volume_type", "VolumeType")
					monthly := sizeGB * EBSMonthlyRatePerGB(vType)
					items = append(items, LineItem{
						Service: "EC2", AccountID: acct, Region: reg, ResourceID: id,
						CurrentUSD: monthly * frac, MonthlyUSD: monthly,
						UsageQty: sizeGB, UsageUnit: "GB-Mo", Tags: tags,
					})
				case "natgw":
					state := firstString(m, "state", "State")
					if strings.EqualFold(state, "deleted") {
						continue
					}
					items = append(items, LineItem{
						Service: "VPC", AccountID: acct, Region: reg, ResourceID: id,
						CurrentUSD: NATGatewayHourlyRate * hoursElapsed, MonthlyUSD: NATGatewayHourlyRate * hoursInMonth,
						UsageQty: hoursElapsed, UsageUnit: "Hrs", Tags: tags,
					})
				case "eip":
					items = append(items, LineItem{
						Service: "VPC", AccountID: acct, Region: reg, ResourceID: id,
						CurrentUSD: EIPHourlyRate * hoursElapsed, MonthlyUSD: EIPHourlyRate * hoursInMonth,
						UsageQty: hoursElapsed, UsageUnit: "Hrs", Tags: tags,
					})
				case "tgw":
					state := firstString(m, "state", "State")
					if strings.EqualFold(state, "deleted") {
						continue
					}
					items = append(items, LineItem{
						Service: "VPC", AccountID: acct, Region: reg, ResourceID: id,
						CurrentUSD: TGWHourlyRate * hoursElapsed, MonthlyUSD: TGWHourlyRate * hoursInMonth,
						UsageQty: hoursElapsed, UsageUnit: "Hrs", Tags: tags,
					})
				case "vpce":
					state := firstString(m, "state", "State")
					if strings.EqualFold(state, "deleted") {
						continue
					}
					epType := firstString(m, "type", "VpcEndpointType")
					if strings.EqualFold(epType, "Gateway") {
						continue
					}
					items = append(items, LineItem{
						Service: "VPC", AccountID: acct, Region: reg, ResourceID: id,
						CurrentUSD: VPCEHourlyRate * hoursElapsed, MonthlyUSD: VPCEHourlyRate * hoursInMonth,
						UsageQty: hoursElapsed, UsageUnit: "Hrs", Tags: tags,
					})
				}
			}
			rows.Close()
		}

		// ELBv2 Load Balancers
		qELB := `SELECT account_id, region, id, data_json FROM elbv2_resources WHERE session_id=? AND kind='lb'`
		argsELB := []any{sid}
		if accountID != "" {
			qELB += ` AND account_id=?`
			argsELB = append(argsELB, accountID)
		}
		if region != "" {
			qELB += ` AND region=?`
			argsELB = append(argsELB, region)
		}
		if rows, err := e.db.ReadDB().QueryContext(ctx, qELB, argsELB...); err == nil {
			for rows.Next() {
				var acct, reg, id, raw string
				if rows.Scan(&acct, &reg, &id, &raw) != nil {
					continue
				}
				var m map[string]any
				if json.Unmarshal([]byte(raw), &m) != nil {
					continue
				}
				state := extractStringState(firstNonNil(m["state"], m["State"]))
				if strings.EqualFold(state, "deleted") {
					continue
				}
				items = append(items, LineItem{
					Service: "ELB", AccountID: acct, Region: reg, ResourceID: id,
					CurrentUSD: ELBHourlyRate * hoursElapsed, MonthlyUSD: ELBHourlyRate * hoursInMonth,
					UsageQty: hoursElapsed, UsageUnit: "Hrs", Tags: parseTagsAny(firstNonNil(m["tags"], m["Tags"])),
				})
			}
			rows.Close()
		}

		// ECS Running Tasks
		qECS := `SELECT account_id, region, id, data_json FROM ecs_resources WHERE session_id=? AND kind='task'`
		argsECS := []any{sid}
		if accountID != "" {
			qECS += ` AND account_id=?`
			argsECS = append(argsECS, accountID)
		}
		if region != "" {
			qECS += ` AND region=?`
			argsECS = append(argsECS, region)
		}
		if rows, err := e.db.ReadDB().QueryContext(ctx, qECS, argsECS...); err == nil {
			for rows.Next() {
				var acct, reg, id, raw string
				if rows.Scan(&acct, &reg, &id, &raw) != nil {
					continue
				}
				var m map[string]any
				if json.Unmarshal([]byte(raw), &m) != nil {
					continue
				}
				status, _ := m["LastStatus"].(string)
				if status == "" {
					status, _ = m["lastStatus"].(string)
				}
				if status != "" && !strings.EqualFold(status, "RUNNING") && !strings.EqualFold(status, "PROVISIONING") {
					continue
				}
				cpu := toFloat(m["Cpu"])
				if cpu <= 0 {
					cpu = 256
				}
				mem := toFloat(m["Memory"])
				if mem <= 0 {
					mem = 512
				}
				rate := (cpu/1024.0)*ECSTaskVCPUHourlyRate + (mem/1024.0)*ECSTaskMemGBHourRate
				items = append(items, LineItem{
					Service: "ECS", AccountID: acct, Region: reg, ResourceID: id,
					CurrentUSD: rate * hoursElapsed, MonthlyUSD: rate * hoursInMonth,
					UsageQty: hoursElapsed, UsageUnit: "Hrs", Tags: parseTagsAny(firstNonNil(m["tags"], m["Tags"])),
				})
			}
			rows.Close()
		}

		// EKS Clusters ($0.10/hr control plane)
		qEKS := `SELECT account_id, region, id, data_json FROM eks_resources WHERE session_id=? AND kind='cluster'`
		argsEKS := []any{sid}
		if accountID != "" {
			qEKS += ` AND account_id=?`
			argsEKS = append(argsEKS, accountID)
		}
		if region != "" {
			qEKS += ` AND region=?`
			argsEKS = append(argsEKS, region)
		}
		if rows, err := e.db.ReadDB().QueryContext(ctx, qEKS, argsEKS...); err == nil {
			for rows.Next() {
				var acct, reg, id, raw string
				if rows.Scan(&acct, &reg, &id, &raw) != nil {
					continue
				}
				var m map[string]any
				if json.Unmarshal([]byte(raw), &m) != nil {
					continue
				}
				items = append(items, LineItem{
					Service: "EKS", AccountID: acct, Region: reg, ResourceID: id,
					CurrentUSD: EKSHourlyRate * hoursElapsed, MonthlyUSD: EKSHourlyRate * hoursInMonth,
					UsageQty: hoursElapsed, UsageUnit: "Hrs", Tags: parseTagsAny(m["Tags"]),
				})
			}
			rows.Close()
		}

		// Lambda functions (baseline active memory reservation estimate)
		qLam := `SELECT account_id, region, name, data_json FROM lambda_functions WHERE session_id=?`
		argsLam := []any{sid}
		if accountID != "" {
			qLam += ` AND account_id=?`
			argsLam = append(argsLam, accountID)
		}
		if region != "" {
			qLam += ` AND region=?`
			argsLam = append(argsLam, region)
		}
		if rows, err := e.db.ReadDB().QueryContext(ctx, qLam, argsLam...); err == nil {
			for rows.Next() {
				var acct, reg, name, raw string
				if rows.Scan(&acct, &reg, &name, &raw) != nil {
					continue
				}
				var m map[string]any
				_ = json.Unmarshal([]byte(raw), &m)
				memMB := toFloat(m["MemorySize"])
				if memMB <= 0 {
					memMB = 128
				}
				monthly := math.Max(0.05, (memMB/1024.0)*0.20)
				items = append(items, LineItem{
					Service: "Lambda", AccountID: acct, Region: reg, ResourceID: name,
					CurrentUSD: monthly * frac, MonthlyUSD: monthly,
					UsageQty: 1, UsageUnit: "Requests",
				})
			}
			rows.Close()
		}

		// RDS instances (Go-authoritative rds_resources)
		if rows, err := e.db.ReadDB().QueryContext(ctx, `SELECT account_id, region, id, data_json FROM rds_resources WHERE session_id=? AND kind='instance'`, sid); err == nil {
			for rows.Next() {
				var acct, reg, id, raw string
				if rows.Scan(&acct, &reg, &id, &raw) != nil {
					continue
				}
				if (accountID != "" && acct != accountID) || (region != "" && reg != region) {
					continue
				}
				var m struct {
					Status string `json:"db_instance_status"`
				}
				_ = json.Unmarshal([]byte(raw), &m)
				if m.Status == "stopped" {
					continue
				}
				monthly := RoundUSD(RDSHourlyRate * 730)
				items = append(items, LineItem{
					Service: "RDS", AccountID: acct, Region: reg, ResourceID: id,
					CurrentUSD: RoundUSD(monthly * frac), MonthlyUSD: monthly,
					UsageQty: RoundUSD(730 * frac), UsageUnit: "Hrs",
				})
			}
			rows.Close()
		}

		// ElastiCache clusters (Go-authoritative elasticache_resources)
		if rows, err := e.db.ReadDB().QueryContext(ctx, `SELECT account_id, region, id, data_json FROM elasticache_resources WHERE session_id=? AND kind='cluster'`, sid); err == nil {
			for rows.Next() {
				var acct, reg, id, raw string
				if rows.Scan(&acct, &reg, &id, &raw) != nil {
					continue
				}
				if (accountID != "" && acct != accountID) || (region != "" && reg != region) {
					continue
				}
				var m struct {
					NumNodes int `json:"num_cache_nodes"`
				}
				_ = json.Unmarshal([]byte(raw), &m)
				if m.NumNodes <= 0 {
					m.NumNodes = 1
				}
				monthly := RoundUSD(ElastiCacheHourlyRate * 730 * float64(m.NumNodes))
				items = append(items, LineItem{
					Service: "ElastiCache", AccountID: acct, Region: reg, ResourceID: id,
					CurrentUSD: RoundUSD(monthly * frac), MonthlyUSD: monthly,
					UsageQty: RoundUSD(730 * float64(m.NumNodes) * frac), UsageUnit: "Hrs",
				})
			}
			rows.Close()
		}

		// Redshift clusters (Go-authoritative redshift_resources)
		if rows, err := e.db.ReadDB().QueryContext(ctx, `SELECT account_id, region, id, data_json FROM redshift_resources WHERE session_id=? AND kind='cluster'`, sid); err == nil {
			for rows.Next() {
				var acct, reg, id, raw string
				if rows.Scan(&acct, &reg, &id, &raw) != nil {
					continue
				}
				if (accountID != "" && acct != accountID) || (region != "" && reg != region) {
					continue
				}
				var m struct {
					Status        string `json:"cluster_status"`
					NumberOfNodes int    `json:"number_of_nodes"`
				}
				_ = json.Unmarshal([]byte(raw), &m)
				if m.Status == "paused" {
					continue
				}
				if m.NumberOfNodes <= 0 {
					m.NumberOfNodes = 1
				}
				monthly := RoundUSD(RedshiftHourlyRate * 730 * float64(m.NumberOfNodes))
				items = append(items, LineItem{
					Service: "Redshift", AccountID: acct, Region: reg, ResourceID: id,
					CurrentUSD: RoundUSD(monthly * frac), MonthlyUSD: monthly,
					UsageQty: RoundUSD(730 * float64(m.NumberOfNodes) * frac), UsageUnit: "Hrs",
				})
			}
			rows.Close()
		}
	}

	if e != nil && e.extraFn != nil {
		for _, it := range e.extraFn(ctx, sid) {
			if accountID != "" && it.AccountID != "" && it.AccountID != accountID {
				continue
			}
			if region != "" && it.Region != "" && it.Region != region {
				continue
			}
			items = append(items, it)
		}
	}

	return items, summarizeItems(items)
}

func summarizeItems(items []LineItem) CostSummary {
	curBySvc := map[string]float64{}
	monBySvc := map[string]float64{}
	for _, it := range items {
		curBySvc[it.Service] += it.CurrentUSD
		monBySvc[it.Service] += it.MonthlyUSD
	}
	summary := CostSummary{
		ByService: make([]ServiceCost, 0, len(curBySvc)),
	}
	var totalCur, totalMon float64
	for svc, cur := range curBySvc {
		usd := RoundUSD(cur)
		mon := RoundUSD(monBySvc[svc])
		if usd <= 0 && mon <= 0 {
			continue
		}
		summary.ByService = append(summary.ByService, ServiceCost{Service: svc, USD: usd})
		totalCur += usd
		totalMon += mon
	}
	sort.Slice(summary.ByService, func(i, j int) bool {
		if summary.ByService[i].USD != summary.ByService[j].USD {
			return summary.ByService[i].USD > summary.ByService[j].USD
		}
		return summary.ByService[i].Service < summary.ByService[j].Service
	})
	summary.CurrentMonthUSD = RoundUSD(totalCur)
	summary.ForecastedUSD = RoundUSD(totalMon)
	if summary.ForecastedUSD < summary.CurrentMonthUSD {
		summary.ForecastedUSD = summary.CurrentMonthUSD
	}
	return summary
}

func firstNonNil(vals ...any) any {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func extractStringState(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case map[string]any:
		if nm, ok := s["Name"].(string); ok {
			return nm
		}
		if cd, ok := s["Code"].(string); ok {
			return cd
		}
	}
	return ""
}

func toFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f
	}
	return 0
}
