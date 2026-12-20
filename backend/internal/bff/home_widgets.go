package bff

import (
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/cloudtrail"
	"github.com/Fabi0x01/aws-arena/backend/internal/controltower"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
)

const (
	natGatewayHourlyRate  = 0.045
	elbHourlyRate         = 0.0225
	rdsHourlyRate         = 0.06
	elasticacheHourlyRate = 0.034
)

type HomeCostServiceItem struct {
	Service string  `json:"service"`
	USD     float64 `json:"usd"`
}

type HomeCostSummary struct {
	CurrentMonthUSD float64               `json:"current_month_usd"`
	ForecastedUSD   float64               `json:"forecasted_usd"`
	ByService       []HomeCostServiceItem `json:"by_service"`
}

type HomeHealthItem struct {
	ID     string `json:"id,omitempty"`
	Title  string `json:"title,omitempty"`
	Status string `json:"status,omitempty"`
	Detail string `json:"detail,omitempty"`
}

type HomeHealthSummary struct {
	OpenIssues         int              `json:"open_issues"`
	ScheduledChanges   int              `json:"scheduled_changes"`
	OtherNotifications int              `json:"other_notifications"`
	Items              []HomeHealthItem `json:"items"`
}

type HomeSecuritySummary struct {
	ScorePercent     int `json:"score_percent"`
	FailedControls   int `json:"failed_controls"`
	TotalControls    int `json:"total_controls"`
	HighFindings     int `json:"high_findings"`
	CriticalFindings int `json:"critical_findings"`
}

type HomeAlarmsSummary struct {
	Alarm            int `json:"alarm"`
	OK               int `json:"ok"`
	InsufficientData int `json:"insufficient_data"`
}

type HomeDeniedEvent struct {
	ID           int64  `json:"id,omitempty"`
	Service      string `json:"service,omitempty"`
	Action       string `json:"action,omitempty"`
	PrincipalARN string `json:"principal_arn,omitempty"`
	ErrorCode    string `json:"error_code,omitempty"`
	Timestamp    string `json:"timestamp,omitempty"`
}

type HomeWidgetsResponse struct {
	Region       string              `json:"region"`
	Cost         HomeCostSummary     `json:"cost"`
	Health       HomeHealthSummary   `json:"health"`
	Security     HomeSecuritySummary `json:"security"`
	Alarms       HomeAlarmsSummary   `json:"alarms"`
	DeniedEvents []HomeDeniedEvent   `json:"denied_events"`
}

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

func ec2HourlyRate(instanceType string) float64 {
	if r, ok := ec2HourlyRates[strings.ToLower(strings.TrimSpace(instanceType))]; ok {
		return r
	}
	return 0.0300
}

func ebsMonthlyRatePerGB(volumeType string) float64 {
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

func roundUSD(v float64) float64 {
	return math.Round(v*100) / 100
}

func (h *Handler) registerHomeWidgetsRoutes() {
	h.mux.HandleFunc("GET /api/console/home-widgets", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		acct := h.activeAccountID(r, sess)
		reg := h.resolveRegion(r, sess)
		caller := h.resolveCaller(r, sess.ID)
		ctx := r.Context()

		resp := HomeWidgetsResponse{
			Region: reg,
			Cost: HomeCostSummary{
				ByService: []HomeCostServiceItem{},
			},
			Health: HomeHealthSummary{
				Items: []HomeHealthItem{},
			},
			Security: HomeSecuritySummary{
				ScorePercent: 100,
			},
			DeniedEvents: []HomeDeniedEvent{},
		}

		now := time.Now().UTC()
		daysInMonth := time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
		daysElapsed := now.Day()
		if daysElapsed < 1 {
			daysElapsed = 1
		}
		if daysElapsed > daysInMonth {
			daysElapsed = daysInMonth
		}
		hoursElapsed := float64(daysElapsed * 24)
		hoursInMonth := float64(daysInMonth * 24)
		fractionElapsed := hoursElapsed / hoursInMonth

		currentByService := map[string]float64{}
		forecastByService := map[string]float64{}
		addCost := func(service string, cur, forecast float64) {
			if cur <= 0 && forecast <= 0 {
				return
			}
			currentByService[service] += cur
			forecastByService[service] += forecast
		}

		if h.deps.EC2Store != nil {
			vpcs, _ := ec2cp.ListTypedByAccount[ec2cp.VPC](ctx, h.deps.EC2Store, sess.ID, acct, "vpc")
			vpcs = filterRegionSlice(vpcs, reg, func(v ec2cp.VPC) string { return v.Region })
			vpcSet := make(map[string]bool, len(vpcs))
			for _, v := range vpcs {
				vpcSet[v.ID] = true
			}

			insts, _ := ec2cp.ListTypedByAccount[ec2cp.Instance](ctx, h.deps.EC2Store, sess.ID, acct, "instance")
			for _, inst := range filterRegionSlice(insts, reg, func(i ec2cp.Instance) string { return i.Region }) {
				if strings.EqualFold(inst.State, "terminated") || strings.EqualFold(inst.State, "stopped") {
					continue
				}
				rate := ec2HourlyRate(inst.InstanceType)
				addCost("EC2", rate*hoursElapsed, rate*hoursInMonth)
			}

			vols, _ := ec2cp.ListTypedByAccount[ec2cp.Volume](ctx, h.deps.EC2Store, sess.ID, acct, "volume")
			for _, vol := range filterRegionSlice(vols, reg, func(v ec2cp.Volume) string { return v.Region }) {
				if strings.EqualFold(vol.State, "deleted") || vol.SizeGB <= 0 {
					continue
				}
				monthly := float64(vol.SizeGB) * ebsMonthlyRatePerGB(vol.VolumeType)
				addCost("EC2", monthly*fractionElapsed, monthly)
			}

			nats, _ := ec2cp.ListTypedByAccount[ec2cp.NatGateway](ctx, h.deps.EC2Store, sess.ID, acct, "nat")
			for _, nat := range nats {
				if strings.EqualFold(nat.State, "deleted") {
					continue
				}
				if nat.Region != "" {
					if !inRegion(nat.Region, reg) {
						continue
					}
				} else if nat.VpcID != "" && !vpcSet[nat.VpcID] {
					continue
				}
				addCost("VPC", natGatewayHourlyRate*hoursElapsed, natGatewayHourlyRate*hoursInMonth)
			}
		}

		if h.deps.ELBv2 != nil {
			lbs, _ := elbv2.ListByAccount[elbv2.LoadBalancer](ctx, h.deps.ELBv2.Store(), sess.ID, acct, "lb")
			for _, lb := range filterRegionSlice(lbs, reg, func(x elbv2.LoadBalancer) string { return x.Region }) {
				if strings.EqualFold(lb.State, "deleted") {
					continue
				}
				addCost("ELB", elbHourlyRate*hoursElapsed, elbHourlyRate*hoursInMonth)
			}
		}

		if h.deps.Gateway != nil && caller != nil {
			if code, body := h.callGateway(ctx, caller, reg, "rds", http.MethodPost, "/",
				map[string]string{"Content-Type": "application/x-www-form-urlencoded"},
				[]byte("Action=DescribeDBInstances")); code < 400 {
				n := strings.Count(body, "<DBInstance>")
				if n > 0 {
					addCost("RDS", float64(n)*rdsHourlyRate*hoursElapsed, float64(n)*rdsHourlyRate*hoursInMonth)
				}
			}

			if code, body := h.callGateway(ctx, caller, reg, "elasticache", http.MethodPost, "/",
				map[string]string{"Content-Type": "application/x-www-form-urlencoded"},
				[]byte("Action=DescribeCacheClusters&ShowCacheNodeInfo=true")); code < 400 {
				n := strings.Count(body, "<CacheCluster>")
				if n > 0 {
					addCost("ElastiCache", float64(n)*elasticacheHourlyRate*hoursElapsed, float64(n)*elasticacheHourlyRate*hoursInMonth)
				}
			}

			if code, body := h.callGateway(ctx, caller, reg, "monitoring", http.MethodPost, "/", cwHeaders("DescribeAlarms"), []byte("{}")); code < 400 {
				var parsed struct {
					MetricAlarms []struct {
						AlarmName   string `json:"AlarmName"`
						StateValue  string `json:"StateValue"`
						StateReason string `json:"StateReason"`
					} `json:"MetricAlarms"`
				}
				if json.Unmarshal([]byte(body), &parsed) == nil {
					for _, a := range parsed.MetricAlarms {
						switch strings.ToUpper(a.StateValue) {
						case "ALARM":
							resp.Alarms.Alarm++
							resp.Health.OpenIssues++
							resp.Health.Items = append(resp.Health.Items, HomeHealthItem{
								ID:     a.AlarmName,
								Title:  "CloudWatch alarm in ALARM: " + a.AlarmName,
								Status: "ALARM",
								Detail: a.StateReason,
							})
						case "OK":
							resp.Alarms.OK++
						default:
							resp.Alarms.InsufficientData++
						}
					}
				}
			}
		}

		var totalCur, totalForecast float64
		for svc, cur := range currentByService {
			usd := roundUSD(cur)
			if usd <= 0 && forecastByService[svc] <= 0 {
				continue
			}
			resp.Cost.ByService = append(resp.Cost.ByService, HomeCostServiceItem{
				Service: svc,
				USD:     usd,
			})
			totalCur += usd
			totalForecast += roundUSD(forecastByService[svc])
		}
		sort.Slice(resp.Cost.ByService, func(i, j int) bool {
			if resp.Cost.ByService[i].USD != resp.Cost.ByService[j].USD {
				return resp.Cost.ByService[i].USD > resp.Cost.ByService[j].USD
			}
			return resp.Cost.ByService[i].Service < resp.Cost.ByService[j].Service
		})
		resp.Cost.CurrentMonthUSD = roundUSD(totalCur)
		resp.Cost.ForecastedUSD = roundUSD(totalForecast)
		if resp.Cost.ForecastedUSD < resp.Cost.CurrentMonthUSD {
			resp.Cost.ForecastedUSD = resp.Cost.CurrentMonthUSD
		}

		if h.deps.ControlTower != nil {
			severityByID := map[string]string{}
			for _, def := range controltower.BuiltInCatalog() {
				severityByID[def.Identifier] = strings.ToUpper(def.Severity)
			}
			enabled, _ := h.deps.ControlTower.ListEnabledControls(ctx, sess.ID)
			findings, _ := h.deps.ControlTower.EvaluateCompliance(ctx, sess.ID)

			failedSet := map[string]bool{}
			for _, f := range findings {
				if strings.EqualFold(f.Status, "NON_COMPLIANT") {
					failedSet[f.ControlIdentifier] = true
					switch severityByID[f.ControlIdentifier] {
					case "CRITICAL":
						resp.Security.CriticalFindings++
					case "HIGH":
						resp.Security.HighFindings++
					}
				}
			}
			totalControls := len(enabled)
			if len(failedSet) > totalControls {
				totalControls = len(failedSet)
			}
			resp.Security.TotalControls = totalControls
			resp.Security.FailedControls = len(failedSet)
			if totalControls > 0 {
				passed := totalControls - len(failedSet)
				if passed < 0 {
					passed = 0
				}
				resp.Security.ScorePercent = (passed * 100) / totalControls
			} else {
				resp.Security.ScorePercent = 100
			}
		}

		if h.deps.CloudTrail != nil {
			events, err := h.deps.CloudTrail.QueryAuditEventsFiltered(ctx, sess.ID, acct, cloudtrail.AuditQueryFilter{
				Status: "denied",
				Limit:  50,
			})
			if err == nil {
				for _, ev := range events {
					if ev.ErrorCode == "HTTP_404" || ev.ErrorCode == "HTTP_400" {
						continue
					}
					resp.DeniedEvents = append(resp.DeniedEvents, HomeDeniedEvent{
						ID:           ev.ID,
						Service:      ev.Service,
						Action:       ev.Action,
						PrincipalARN: ev.PrincipalARN,
						ErrorCode:    ev.ErrorCode,
						Timestamp:    ev.Timestamp,
					})
					if len(resp.DeniedEvents) >= 10 {
						break
					}
				}
			}
		}

		writeJSON(w, http.StatusOK, resp)
	})
}
