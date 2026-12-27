package bff

import (
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var validZoneIDRe = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

func acmHeaders(op string) map[string]string {
	return map[string]string{
		"Content-Type": "application/x-amz-json-1.1",
		"X-Amz-Target": "CertificateManager." + op,
	}
}

func wafHeaders(op string) map[string]string {
	return map[string]string{
		"Content-Type": "application/x-amz-json-1.1",
		"X-Amz-Target": "AWSWAF_20190729." + op,
	}
}

func (h *Handler) registerM13Routes() {
	// --- Route 53 Overview (Hosted Zones + Health Checks) ---
	h.mux.HandleFunc("GET /api/console/route53/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		zones := make([]map[string]any, 0)
		hcs := make([]map[string]any, 0)
		out := map[string]any{
			"hosted_zones":  zones,
			"health_checks": hcs,
			"errors":        errs,
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		zc, zb := h.callGateway(r.Context(), caller, "us-east-1", "route53", http.MethodGet, "/2013-04-01/hostedzone", nil, nil)
		if zc < 400 {
			var parsed struct {
				HostedZones []struct {
					Id                     string `xml:"Id"`
					Name                   string `xml:"Name"`
					CallerReference        string `xml:"CallerReference"`
					ResourceRecordSetCount int    `xml:"ResourceRecordSetCount"`
					Config                 struct {
						Comment     string `xml:"Comment"`
						PrivateZone bool   `xml:"PrivateZone"`
					} `xml:"Config"`
				} `xml:"HostedZones>HostedZone"`
			}
			if xml.Unmarshal([]byte(zb), &parsed) == nil {
				for _, z := range parsed.HostedZones {
					id := strings.TrimPrefix(z.Id, "/hostedzone/")
					zones = append(zones, map[string]any{
						"id":          id,
						"name":        z.Name,
						"comment":     z.Config.Comment,
						"privateZone": z.Config.PrivateZone,
						"recordCount": z.ResourceRecordSetCount,
					})
				}
			}
		} else {
			errs["hosted_zones"] = zb
		}
		hc, hb := h.callGateway(r.Context(), caller, "us-east-1", "route53", http.MethodGet, "/2013-04-01/healthcheck", nil, nil)
		if hc < 400 {
			var parsed struct {
				HealthChecks []struct {
					Id     string `xml:"Id"`
					Config struct {
						Type                     string `xml:"Type"`
						IPAddress                string `xml:"IPAddress"`
						FullyQualifiedDomainName string `xml:"FullyQualifiedDomainName"`
						Port                     int    `xml:"Port"`
						ResourcePath             string `xml:"ResourcePath"`
						RequestInterval          int    `xml:"RequestInterval"`
						FailureThreshold         int    `xml:"FailureThreshold"`
					} `xml:"HealthCheckConfig"`
				} `xml:"HealthChecks>HealthCheck"`
			}
			if xml.Unmarshal([]byte(hb), &parsed) == nil {
				for _, x := range parsed.HealthChecks {
					hcs = append(hcs, map[string]any{
						"id":               x.Id,
						"type":             x.Config.Type,
						"ipAddress":        x.Config.IPAddress,
						"fqdn":             x.Config.FullyQualifiedDomainName,
						"port":             x.Config.Port,
						"resourcePath":     x.Config.ResourcePath,
						"requestInterval":  x.Config.RequestInterval,
						"failureThreshold": x.Config.FailureThreshold,
					})
				}
			}
		} else {
			errs["health_checks"] = hb
		}
		out["hosted_zones"] = zones
		out["health_checks"] = hcs
		writeJSON(w, http.StatusOK, out)
	})

	// --- Route 53 Zone Detail + Record Sets ---
	h.mux.HandleFunc("GET /api/console/route53/records", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		zoneID := strings.TrimPrefix(strings.TrimSpace(r.URL.Query().Get("zoneId")), "/hostedzone/")
		if !validZoneIDRe.MatchString(zoneID) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid zoneId"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		errs := map[string]string{}
		var zone map[string]any
		vpcs := make([]map[string]any, 0)
		records := make([]map[string]any, 0)
		ns := make([]string, 0)

		zc, zb := h.callGateway(r.Context(), caller, "us-east-1", "route53", http.MethodGet, "/2013-04-01/hostedzone/"+url.PathEscape(zoneID), nil, nil)
		if zc < 400 {
			var parsed struct {
				HostedZone struct {
					Id                     string `xml:"Id"`
					Name                   string `xml:"Name"`
					ResourceRecordSetCount int    `xml:"ResourceRecordSetCount"`
					Config                 struct {
						Comment     string `xml:"Comment"`
						PrivateZone bool   `xml:"PrivateZone"`
					} `xml:"Config"`
				} `xml:"HostedZone"`
				VPCs []struct {
					VPCId     string `xml:"VPCId"`
					VPCRegion string `xml:"VPCRegion"`
				} `xml:"VPCs>VPC"`
				NameServers []string `xml:"DelegationSet>NameServers>NameServer"`
			}
			if xml.Unmarshal([]byte(zb), &parsed) == nil {
				zone = map[string]any{
					"id":          strings.TrimPrefix(parsed.HostedZone.Id, "/hostedzone/"),
					"name":        parsed.HostedZone.Name,
					"comment":     parsed.HostedZone.Config.Comment,
					"privateZone": parsed.HostedZone.Config.PrivateZone,
					"recordCount": parsed.HostedZone.ResourceRecordSetCount,
				}
				for _, v := range parsed.VPCs {
					vpcs = append(vpcs, map[string]any{"vpcId": v.VPCId, "vpcRegion": v.VPCRegion})
				}
				ns = append(ns, parsed.NameServers...)
			}
		} else {
			errs["zone"] = zb
		}

		rc, rb := h.callGateway(r.Context(), caller, "us-east-1", "route53", http.MethodGet, "/2013-04-01/hostedzone/"+url.PathEscape(zoneID)+"/rrset", nil, nil)
		if rc < 400 {
			var parsed struct {
				Sets []struct {
					Name   string   `xml:"Name"`
					Type   string   `xml:"Type"`
					TTL    int64    `xml:"TTL"`
					Values []string `xml:"ResourceRecords>ResourceRecord>Value"`
					Alias  *struct {
						HostedZoneId string `xml:"HostedZoneId"`
						DNSName      string `xml:"DNSName"`
					} `xml:"AliasTarget"`
				} `xml:"ResourceRecordSets>ResourceRecordSet"`
			}
			if xml.Unmarshal([]byte(rb), &parsed) == nil {
				for _, rr := range parsed.Sets {
					item := map[string]any{
						"name":   rr.Name,
						"type":   rr.Type,
						"ttl":    rr.TTL,
						"values": rr.Values,
					}
					if rr.Alias != nil {
						item["aliasTarget"] = map[string]any{
							"hostedZoneId": rr.Alias.HostedZoneId,
							"dnsName":      rr.Alias.DNSName,
						}
					}
					records = append(records, item)
				}
			}
		} else {
			errs["records"] = rb
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"zone":         zone,
			"vpcs":         vpcs,
			"name_servers": ns,
			"records":      records,
			"errors":       errs,
		})
	})

	// --- ACM Overview ---
	h.mux.HandleFunc("GET /api/console/acm/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		certs := make([]map[string]any, 0)
		out := map[string]any{"certificates": certs, "errors": errs}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		reg := h.resolveRegion(r, sess)
		lc, lb := h.callGateway(r.Context(), caller, reg, "acm", http.MethodPost, "/", acmHeaders("ListCertificates"), []byte(`{}`))
		if lc >= 400 {
			errs["certificates"] = lb
			writeJSON(w, http.StatusOK, out)
			return
		}
		var listRes struct {
			CertificateSummaryList []map[string]any `json:"CertificateSummaryList"`
		}
		_ = json.Unmarshal([]byte(lb), &listRes)
		for i, cs := range listRes.CertificateSummaryList {
			if i >= 25 || r.Context().Err() != nil {
				out["truncated"] = true
				break
			}
			if cs == nil {
				continue
			}
			arn, _ := cs["CertificateArn"].(string)
			if arn == "" {
				continue
			}
			dc, db := h.callGateway(r.Context(), caller, reg, "acm", http.MethodPost, "/", acmHeaders("DescribeCertificate"), mustJSON(map[string]string{"CertificateArn": arn}))
			if dc < 400 {
				var desc struct {
					Certificate map[string]any `json:"Certificate"`
				}
				if json.Unmarshal([]byte(db), &desc) == nil && desc.Certificate != nil {
					certs = append(certs, desc.Certificate)
					continue
				}
			}
			certs = append(certs, cs)
		}
		out["certificates"] = certs
		writeJSON(w, http.StatusOK, out)
	})

	// --- ACM 1-Click Route 53 DNS Validation ---
	h.mux.HandleFunc("POST /api/console/acm/validate-route53", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req struct {
			CertificateArn string `json:"certificateArn"`
			HostedZoneId   string `json:"hostedZoneId"`
			Region         string `json:"region"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
			return
		}
		certARN := strings.TrimSpace(req.CertificateArn)
		zoneID := strings.TrimPrefix(strings.TrimSpace(req.HostedZoneId), "/hostedzone/")
		if certARN == "" || !validZoneIDRe.MatchString(zoneID) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "valid certificateArn and hostedZoneId are required"})
			return
		}
		reg := strings.TrimSpace(req.Region)
		if reg == "" {
			reg = h.resolveRegion(r, sess)
		} else if !isValidSessionRegion(reg, sess) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid region"})
			return
		}

		dc, db := h.callGateway(r.Context(), caller, reg, "acm", http.MethodPost, "/", acmHeaders("DescribeCertificate"), mustJSON(map[string]string{"CertificateArn": certARN}))
		if dc >= 400 {
			writeJSON(w, dc, map[string]string{"error": db})
			return
		}
		var desc struct {
			Certificate struct {
				DomainValidationOptions []struct {
					ResourceRecord struct {
						Name  string `json:"Name"`
						Type  string `json:"Type"`
						Value string `json:"Value"`
					} `json:"ResourceRecord"`
				} `json:"DomainValidationOptions"`
			} `json:"Certificate"`
		}
		if err := json.Unmarshal([]byte(db), &desc); err != nil || len(desc.Certificate.DomainValidationOptions) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "certificate has no DNS validation records"})
			return
		}
		var changes strings.Builder
		changes.WriteString(`<ChangeResourceRecordSetsRequest xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><ChangeBatch><Changes>`)
		count := 0
		seen := map[string]bool{}
		for _, opt := range desc.Certificate.DomainValidationOptions {
			if opt.ResourceRecord.Name == "" || opt.ResourceRecord.Value == "" {
				continue
			}
			if opt.ResourceRecord.Type != "" && !strings.EqualFold(opt.ResourceRecord.Type, "CNAME") {
				continue
			}
			key := strings.ToLower(opt.ResourceRecord.Name) + "|" + strings.ToLower(opt.ResourceRecord.Value)
			if seen[key] {
				continue
			}
			seen[key] = true
			count++
			changes.WriteString(`<Change><Action>UPSERT</Action><ResourceRecordSet><Name>`)
			_ = xml.EscapeText(&changes, []byte(opt.ResourceRecord.Name))
			changes.WriteString(`</Name><Type>CNAME</Type><TTL>60</TTL><ResourceRecords><ResourceRecord><Value>`)
			_ = xml.EscapeText(&changes, []byte(opt.ResourceRecord.Value))
			changes.WriteString(`</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></Change>`)
		}
		changes.WriteString(`</Changes></ChangeBatch></ChangeResourceRecordSetsRequest>`)
		if count == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no CNAME validation records found"})
			return
		}
		rc, rb := h.callGateway(r.Context(), caller, "us-east-1", "route53", http.MethodPost, "/2013-04-01/hostedzone/"+url.PathEscape(zoneID)+"/rrset", map[string]string{"Content-Type": "application/xml"}, []byte(changes.String()))
		if rc >= 400 {
			writeJSON(w, rc, map[string]string{"error": rb})
			return
		}
		dc2, db2 := h.callGateway(r.Context(), caller, reg, "acm", http.MethodPost, "/", acmHeaders("DescribeCertificate"), mustJSON(map[string]string{"CertificateArn": certARN}))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(dc2)
		_, _ = w.Write([]byte(db2))
	})

	// --- WAFv2 Overview ---
	h.mux.HandleFunc("GET /api/console/wafv2/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		acls := make([]map[string]any, 0)
		ipSets := make([]map[string]any, 0)
		out := map[string]any{"web_acls": acls, "ip_sets": ipSets, "errors": errs}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		reg := h.resolveRegion(r, sess)
		scope := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("scope")))
		if scope == "CLOUDFRONT" {
			reg = "us-east-1"
		} else {
			scope = "REGIONAL"
		}
		ac, ab := h.callGateway(r.Context(), caller, reg, "wafv2", http.MethodPost, "/", wafHeaders("ListWebACLs"), mustJSON(map[string]any{"Scope": scope}))
		if ac < 400 {
			var res struct {
				WebACLs []map[string]any `json:"WebACLs"`
			}
			_ = json.Unmarshal([]byte(ab), &res)
			for i, item := range res.WebACLs {
				if i >= 20 || r.Context().Err() != nil {
					out["truncated"] = true
					break
				}
				if item == nil {
					continue
				}
				if lt, _ := item["LockToken"].(string); lt == "" {
					name, _ := item["Name"].(string)
					id, _ := item["Id"].(string)
					if name != "" && id != "" {
						if gc, gb := h.callGateway(r.Context(), caller, reg, "wafv2", http.MethodPost, "/", wafHeaders("GetWebACL"), mustJSON(map[string]any{"Name": name, "Id": id, "Scope": scope})); gc < 400 {
							var gr struct {
								LockToken string `json:"LockToken"`
							}
							if json.Unmarshal([]byte(gb), &gr) == nil && gr.LockToken != "" {
								item["LockToken"] = gr.LockToken
							}
						}
					}
				}
				aclARN, _ := item["ARN"].(string)
				entry := map[string]any{
					"summary":      item,
					"resourceArns": []string{},
				}
				if aclARN != "" {
					lc, lb := h.callGateway(r.Context(), caller, reg, "wafv2", http.MethodPost, "/", wafHeaders("ListResourcesForWebACL"), mustJSON(map[string]any{"WebACLArn": aclARN}))
					if lc < 400 {
						var lr struct {
							ResourceArns []string `json:"ResourceArns"`
						}
						if json.Unmarshal([]byte(lb), &lr) == nil && lr.ResourceArns != nil {
							entry["resourceArns"] = lr.ResourceArns
						}
					}
				}
				acls = append(acls, entry)
			}
		} else {
			errs["web_acls"] = ab
		}
		ic, ib := h.callGateway(r.Context(), caller, reg, "wafv2", http.MethodPost, "/", wafHeaders("ListIPSets"), mustJSON(map[string]any{"Scope": scope}))
		if ic < 400 {
			var res struct {
				IPSets []map[string]any `json:"IPSets"`
			}
			_ = json.Unmarshal([]byte(ib), &res)
			for i, item := range res.IPSets {
				if i >= 20 || r.Context().Err() != nil {
					out["truncated"] = true
					break
				}
				if item == nil {
					continue
				}
				name, _ := item["Name"].(string)
				id, _ := item["Id"].(string)
				gc, gb := h.callGateway(r.Context(), caller, reg, "wafv2", http.MethodPost, "/", wafHeaders("GetIPSet"), mustJSON(map[string]any{"Name": name, "Id": id, "Scope": scope}))
				if gc < 400 {
					var gr struct {
						IPSet     map[string]any `json:"IPSet"`
						LockToken string         `json:"LockToken"`
					}
					if json.Unmarshal([]byte(gb), &gr) == nil && gr.IPSet != nil {
						gr.IPSet["LockToken"] = gr.LockToken
						ipSets = append(ipSets, gr.IPSet)
						continue
					}
				}
				ipSets = append(ipSets, item)
			}
		} else {
			errs["ip_sets"] = ib
		}
		out["web_acls"] = acls
		out["ip_sets"] = ipSets
		writeJSON(w, http.StatusOK, out)
	})

	// --- EC2 Auto Scaling + Launch Templates Overview ---
	h.mux.HandleFunc("GET /api/console/autoscaling/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		lts := make([]map[string]any, 0)
		groups := make([]map[string]any, 0)
		policies := make([]map[string]any, 0)
		activities := make([]map[string]any, 0)
		out := map[string]any{
			"launch_templates": lts,
			"groups":           groups,
			"policies":         policies,
			"activities":       activities,
			"errors":           errs,
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		reg := h.resolveRegion(r, sess)
		formHdr := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}

		if c, b := h.callGateway(r.Context(), caller, reg, "ec2", http.MethodPost, "/", formHdr, []byte("Action=DescribeLaunchTemplates&Version=2016-11-15")); c < 400 {
			var parsed struct {
				Items []struct {
					ID      string `xml:"launchTemplateId"`
					Name    string `xml:"launchTemplateName"`
					DefVer  int64  `xml:"defaultVersionNumber"`
					LastVer int64  `xml:"latestVersionNumber"`
					Created string `xml:"createTime"`
				} `xml:"launchTemplates>item"`
			}
			if xml.Unmarshal([]byte(b), &parsed) == nil {
				for _, x := range parsed.Items {
					lts = append(lts, map[string]any{
						"id": x.ID, "name": x.Name, "defaultVersion": x.DefVer, "latestVersion": x.LastVer, "createdAt": x.Created,
					})
				}
			}
		} else {
			errs["launch_templates"] = b
		}

		if c, b := h.callGateway(r.Context(), caller, reg, "autoscaling", http.MethodPost, "/", formHdr, []byte("Action=DescribeAutoScalingGroups&Version=2011-01-01")); c < 400 {
			var parsed struct {
				Groups []struct {
					Name    string   `xml:"AutoScalingGroupName"`
					ARN     string   `xml:"AutoScalingGroupARN"`
					Min     int      `xml:"MinSize"`
					Max     int      `xml:"MaxSize"`
					Desired int      `xml:"DesiredCapacity"`
					Subnets string   `xml:"VPCZoneIdentifier"`
					HCType  string   `xml:"HealthCheckType"`
					LTID    string   `xml:"LaunchTemplate>LaunchTemplateId"`
					LTName  string   `xml:"LaunchTemplate>LaunchTemplateName"`
					LTVer   string   `xml:"LaunchTemplate>Version"`
					TGs     []string `xml:"TargetGroupARNs>member"`
					SPs     []struct {
						Name string `xml:"ProcessName"`
					} `xml:"SuspendedProcesses>member"`
					Insts []struct {
						ID        string `xml:"InstanceId"`
						Type      string `xml:"InstanceType"`
						State     string `xml:"LifecycleState"`
						Health    string `xml:"HealthStatus"`
						Protected bool   `xml:"ProtectedFromScaleIn"`
					} `xml:"Instances>member"`
				} `xml:"DescribeAutoScalingGroupsResult>AutoScalingGroups>member"`
			}
			if xml.Unmarshal([]byte(b), &parsed) == nil {
				for _, g := range parsed.Groups {
					insts := make([]map[string]any, 0, len(g.Insts))
					for _, inst := range g.Insts {
						insts = append(insts, map[string]any{
							"instanceId":           inst.ID,
							"instanceType":         inst.Type,
							"lifecycleState":       inst.State,
							"healthStatus":         inst.Health,
							"protectedFromScaleIn": inst.Protected,
						})
					}
					tgs := g.TGs
					if tgs == nil {
						tgs = []string{}
					}
					sps := make([]string, 0, len(g.SPs))
					for _, sp := range g.SPs {
						if sp.Name != "" {
							sps = append(sps, sp.Name)
						}
					}
					groups = append(groups, map[string]any{
						"name": g.Name, "arn": g.ARN, "minSize": g.Min, "maxSize": g.Max, "desiredCapacity": g.Desired,
						"subnets": g.Subnets, "healthCheckType": g.HCType,
						"launchTemplateId": g.LTID, "launchTemplateName": g.LTName, "launchTemplateVersion": g.LTVer,
						"targetGroupArns": tgs, "suspendedProcesses": sps, "instances": insts,
					})
				}
			}
		} else {
			errs["groups"] = b
		}

		if c, b := h.callGateway(r.Context(), caller, reg, "autoscaling", http.MethodPost, "/", formHdr, []byte("Action=DescribePolicies&Version=2011-01-01")); c < 400 {
			var parsed struct {
				Items []struct {
					GroupName  string `xml:"AutoScalingGroupName"`
					PolicyName string `xml:"PolicyName"`
					PolicyType string `xml:"PolicyType"`
					AdjType    string `xml:"AdjustmentType"`
					Adj        int    `xml:"ScalingAdjustment"`
				} `xml:"DescribePoliciesResult>ScalingPolicies>member"`
			}
			if xml.Unmarshal([]byte(b), &parsed) == nil {
				for _, p := range parsed.Items {
					policies = append(policies, map[string]any{
						"groupName": p.GroupName, "policyName": p.PolicyName, "policyType": p.PolicyType, "adjustmentType": p.AdjType, "scalingAdjustment": p.Adj,
					})
				}
			}
		} else {
			errs["policies"] = b
		}

		if c, b := h.callGateway(r.Context(), caller, reg, "autoscaling", http.MethodPost, "/", formHdr, []byte("Action=DescribeScalingActivities&Version=2011-01-01")); c < 400 {
			var parsed struct {
				Items []struct {
					ID          string `xml:"ActivityId"`
					GroupName   string `xml:"AutoScalingGroupName"`
					Description string `xml:"Description"`
					Status      string `xml:"StatusCode"`
					StartTime   string `xml:"StartTime"`
				} `xml:"DescribeScalingActivitiesResult>Activities>member"`
			}
			if xml.Unmarshal([]byte(b), &parsed) == nil {
				for _, a := range parsed.Items {
					activities = append(activities, map[string]any{
						"activityId": a.ID, "groupName": a.GroupName, "description": a.Description, "statusCode": a.Status, "startTime": a.StartTime,
					})
				}
			}
		} else {
			errs["activities"] = b
		}

		out["launch_templates"] = lts
		out["groups"] = groups
		out["policies"] = policies
		out["activities"] = activities
		writeJSON(w, http.StatusOK, out)
	})

	// --- Transit Gateway Overview ---
	h.mux.HandleFunc("GET /api/console/tgw/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		tgws := make([]map[string]any, 0)
		atts := make([]map[string]any, 0)
		rtbs := make([]map[string]any, 0)
		out := map[string]any{
			"transit_gateways": tgws,
			"attachments":      atts,
			"route_tables":     rtbs,
			"errors":           errs,
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		reg := h.resolveRegion(r, sess)
		formHdr := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}

		if c, b := h.callGateway(r.Context(), caller, reg, "ec2", http.MethodPost, "/", formHdr, []byte("Action=DescribeTransitGateways&Version=2016-11-15")); c < 400 {
			var parsed struct {
				Items []struct {
					ID     string `xml:"transitGatewayId"`
					State  string `xml:"state"`
					Desc   string `xml:"description"`
					ASN    int64  `xml:"options>amazonSideAsn"`
					DefRTB string `xml:"options>associationDefaultRouteTableId"`
				} `xml:"transitGatewaySet>item"`
			}
			if xml.Unmarshal([]byte(b), &parsed) == nil {
				for _, t := range parsed.Items {
					tgws = append(tgws, map[string]any{"id": t.ID, "state": t.State, "description": t.Desc, "amazonSideAsn": t.ASN, "defaultRouteTableId": t.DefRTB})
				}
			}
		} else {
			errs["transit_gateways"] = b
		}

		if c, b := h.callGateway(r.Context(), caller, reg, "ec2", http.MethodPost, "/", formHdr, []byte("Action=DescribeTransitGatewayVpcAttachments&Version=2016-11-15")); c < 400 {
			var parsed struct {
				Items []struct {
					ID      string   `xml:"transitGatewayAttachmentId"`
					TGWID   string   `xml:"transitGatewayId"`
					VpcID   string   `xml:"vpcId"`
					State   string   `xml:"state"`
					Subnets []string `xml:"subnetIds>item"`
				} `xml:"transitGatewayVpcAttachments>item"`
			}
			if xml.Unmarshal([]byte(b), &parsed) == nil {
				for _, a := range parsed.Items {
					subs := a.Subnets
					if subs == nil {
						subs = []string{}
					}
					atts = append(atts, map[string]any{"id": a.ID, "transitGatewayId": a.TGWID, "vpcId": a.VpcID, "state": a.State, "subnetIds": subs})
				}
			}
		} else {
			errs["attachments"] = b
		}

		if c, b := h.callGateway(r.Context(), caller, reg, "ec2", http.MethodPost, "/", formHdr, []byte("Action=DescribeTransitGatewayRouteTables&Version=2016-11-15")); c < 400 {
			var parsed struct {
				Items []struct {
					ID      string `xml:"transitGatewayRouteTableId"`
					TGWID   string `xml:"transitGatewayId"`
					State   string `xml:"state"`
					DefAss  bool   `xml:"defaultAssociationRouteTable"`
					DefProp bool   `xml:"defaultPropagationRouteTable"`
				} `xml:"transitGatewayRouteTables>item"`
			}
			if xml.Unmarshal([]byte(b), &parsed) == nil {
				for i, rt := range parsed.Items {
					if i >= 50 || r.Context().Err() != nil {
						out["truncated"] = true
						break
					}
					routes := make([]map[string]any, 0)
					body := "Action=SearchTransitGatewayRoutes&Version=2016-11-15&TransitGatewayRouteTableId=" + url.QueryEscape(rt.ID)
					if rc, rb := h.callGateway(r.Context(), caller, reg, "ec2", http.MethodPost, "/", formHdr, []byte(body)); rc < 400 {
						var rp struct {
							Routes []struct {
								CIDR  string `xml:"destinationCidrBlock"`
								Type  string `xml:"type"`
								State string `xml:"state"`
								AttID string `xml:"transitGatewayAttachments>item>transitGatewayAttachmentId"`
								VpcID string `xml:"transitGatewayAttachments>item>resourceId"`
							} `xml:"routeSet>item"`
						}
						if xml.Unmarshal([]byte(rb), &rp) == nil {
							for _, x := range rp.Routes {
								routes = append(routes, map[string]any{"cidr": x.CIDR, "type": x.Type, "state": x.State, "attachmentId": x.AttID, "vpcId": x.VpcID})
							}
						}
					}
					rtbs = append(rtbs, map[string]any{
						"id": rt.ID, "transitGatewayId": rt.TGWID, "state": rt.State,
						"defaultAssociation": rt.DefAss, "defaultPropagation": rt.DefProp,
						"routes": routes,
					})
				}
			}
		} else {
			errs["route_tables"] = b
		}

		out["transit_gateways"] = tgws
		out["attachments"] = atts
		out["route_tables"] = rtbs
		writeJSON(w, http.StatusOK, out)
	})
}
