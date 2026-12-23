package extraservices

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindAccountContact = "acct_contact"
	kindAccountAlt     = "acct_alt_contact"
	kindAccountRegions = "acct_regions"
	kindAccountInfo    = "acct_info"
)

var defaultAccountRegions = []struct {
	name   string
	status string
}{
	{"us-east-1", "ENABLED_BY_DEFAULT"},
	{"us-east-2", "ENABLED_BY_DEFAULT"},
	{"us-west-1", "ENABLED_BY_DEFAULT"},
	{"us-west-2", "ENABLED_BY_DEFAULT"},
	{"eu-west-1", "ENABLED_BY_DEFAULT"},
	{"eu-central-1", "ENABLED_BY_DEFAULT"},
	{"ap-southeast-1", "ENABLED_BY_DEFAULT"},
	{"ap-northeast-1", "ENABLED_BY_DEFAULT"},
	{"sa-east-1", "ENABLED_BY_DEFAULT"},
	{"af-south-1", "DISABLED"},
	{"ap-east-1", "DISABLED"},
	{"eu-south-1", "DISABLED"},
	{"me-south-1", "DISABLED"},
	{"il-central-1", "DISABLED"},
}

func writeAcctJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Service) handleAccount(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	ctx, sid, acct := r.Context(), c.SessionID, c.AccountID
	const reg = "global"
	var req map[string]any
	_ = json.Unmarshal(p.RawBody, &req)
	str := func(k string) string {
		v, _ := req[k].(string)
		return v
	}

	switch p.Operation {
	case "GetContactInformation":
		var info map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindAccountContact, "primary", &info); !ok {
			info = map[string]any{
				"FullName":       "AWS Arena Account Owner",
				"AddressLine1":   "410 Terry Ave N",
				"City":           "Seattle",
				"StateOrRegion":  "WA",
				"PostalCode":     "98109",
				"CountryCode":    "US",
				"PhoneNumber":    "+12065550100",
				"CompanyName":    "AWS Arena Local",
			}
		}
		writeAcctJSON(w, http.StatusOK, map[string]any{"ContactInformation": info})
		return true

	case "PutContactInformation":
		info, _ := req["ContactInformation"].(map[string]any)
		if info == nil {
			info = map[string]any{}
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindAccountContact, "primary", info)
		writeAcctJSON(w, http.StatusOK, map[string]any{})
		return true

	case "GetAlternateContact":
		ct := strings.ToUpper(str("AlternateContactType"))
		var alt map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindAccountAlt, ct, &alt); !ok {
			writeAcctJSON(w, http.StatusNotFound, map[string]string{"message": "Alternate contact not found for type " + ct})
			return true
		}
		writeAcctJSON(w, http.StatusOK, map[string]any{"AlternateContact": alt})
		return true

	case "PutAlternateContact":
		ct := strings.ToUpper(str("AlternateContactType"))
		if ct == "" {
			writeAcctJSON(w, http.StatusBadRequest, map[string]string{"message": "AlternateContactType is required"})
			return true
		}
		alt := map[string]any{
			"AlternateContactType": ct,
			"EmailAddress":         str("EmailAddress"),
			"Name":                 str("Name"),
			"PhoneNumber":          str("PhoneNumber"),
			"Title":                str("Title"),
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindAccountAlt, ct, alt)
		writeAcctJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DeleteAlternateContact":
		ct := strings.ToUpper(str("AlternateContactType"))
		_ = s.store.Delete(ctx, sid, acct, reg, kindAccountAlt, ct)
		writeAcctJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListRegions":
		states := map[string]string{}
		for _, dr := range defaultAccountRegions {
			states[dr.name] = dr.status
		}
		var saved map[string]string
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindAccountRegions, "regions", &saved); ok {
			for k, v := range saved {
				states[k] = v
			}
		}
		regions := make([]map[string]string, 0, len(defaultAccountRegions))
		for _, dr := range defaultAccountRegions {
			regions = append(regions, map[string]string{
				"RegionName":      dr.name,
				"RegionOptStatus": states[dr.name],
			})
		}
		writeAcctJSON(w, http.StatusOK, map[string]any{"Regions": regions})
		return true

	case "EnableRegion":
		rn := strings.TrimSpace(str("RegionName"))
		states := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindAccountRegions, "regions", &states)
		states[rn] = "ENABLED"
		_ = s.store.Put(ctx, sid, acct, reg, kindAccountRegions, "regions", states)
		writeAcctJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DisableRegion":
		rn := strings.TrimSpace(str("RegionName"))
		states := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindAccountRegions, "regions", &states)
		states[rn] = "DISABLED"
		_ = s.store.Put(ctx, sid, acct, reg, kindAccountRegions, "regions", states)
		writeAcctJSON(w, http.StatusOK, map[string]any{})
		return true

	case "GetRegionOptStatus":
		rn := strings.TrimSpace(str("RegionName"))
		status := "DISABLED"
		for _, dr := range defaultAccountRegions {
			if dr.name == rn {
				status = dr.status
				break
			}
		}
		var saved map[string]string
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindAccountRegions, "regions", &saved); ok {
			if v, exists := saved[rn]; exists {
				status = v
			}
		}
		writeAcctJSON(w, http.StatusOK, map[string]any{
			"RegionName":      rn,
			"RegionOptStatus": status,
		})
		return true

	case "GetAccountInformation":
		var info map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindAccountInfo, "info", &info); !ok {
			info = map[string]any{
				"AccountId":          acct,
				"AccountName":        "AWS Arena Account",
				"AccountCreatedDate": time.Now().UTC().Format(time.RFC3339),
			}
		}
		writeAcctJSON(w, http.StatusOK, info)
		return true

	case "PutAccountName":
		var info map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindAccountInfo, "info", &info); !ok {
			info = map[string]any{
				"AccountId":          acct,
				"AccountCreatedDate": time.Now().UTC().Format(time.RFC3339),
			}
		}
		info["AccountName"] = str("AccountName")
		_ = s.store.Put(ctx, sid, acct, reg, kindAccountInfo, "info", info)
		writeAcctJSON(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}
