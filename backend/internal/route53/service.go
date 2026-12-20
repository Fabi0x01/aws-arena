package route53

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	xmlNS      = "https://route53.amazonaws.com/doc/2013-04-01/"
	zoneKind   = "r53_zone"
	hcKind     = "r53_hc"
	changeKind = "r53_change"
	globalReg  = "global"
	defaultTTL = int64(300)
)

var defaultNameServers = []string{
	"ns-101.awsdns-12.com",
	"ns-625.awsdns-20.net",
	"ns-1415.awsdns-45.org",
	"ns-1156.awsdns-58.co.uk",
}

type VPCAssociation struct {
	VPCId     string `json:"vpc_id"`
	VPCRegion string `json:"vpc_region"`
}

type AliasTarget struct {
	HostedZoneId         string `json:"hosted_zone_id"`
	DNSName              string `json:"dns_name"`
	EvaluateTargetHealth bool   `json:"evaluate_target_health"`
}

type RecordSet struct {
	Name        string       `json:"name"`
	Type        string       `json:"type"`
	TTL         int64        `json:"ttl,omitempty"`
	Values      []string     `json:"values,omitempty"`
	AliasTarget *AliasTarget `json:"alias_target,omitempty"`
}

type HostedZone struct {
	ID              string           `json:"id"`
	AccountID       string           `json:"account_id"`
	Name            string           `json:"name"`
	CallerReference string           `json:"caller_reference"`
	Comment         string           `json:"comment,omitempty"`
	PrivateZone     bool             `json:"private_zone"`
	VPCs            []VPCAssociation `json:"vpcs,omitempty"`
	Records         []RecordSet      `json:"records"`
	NameServers     []string         `json:"name_servers,omitempty"`
	CreatedAt       string           `json:"created_at"`
}

type HealthCheck struct {
	ID                       string `json:"id"`
	AccountID                string `json:"account_id"`
	CallerReference          string `json:"caller_reference"`
	Type                     string `json:"type"`
	IPAddress                string `json:"ip_address,omitempty"`
	FullyQualifiedDomainName string `json:"fqdn,omitempty"`
	Port                     int    `json:"port,omitempty"`
	ResourcePath             string `json:"resource_path,omitempty"`
	RequestInterval          int    `json:"request_interval"`
	FailureThreshold         int    `json:"failure_threshold"`
	Inverted                 bool   `json:"inverted"`
	Disabled                 bool   `json:"disabled"`
	EnableSNI                bool   `json:"enable_sni"`
	CreatedAt                string `json:"created_at"`
}

type ChangeRecord struct {
	ID          string `json:"id"`
	AccountID   string `json:"account_id"`
	Status      string `json:"status"`
	SubmittedAt string `json:"submitted_at"`
}

type VPCPrivateRecord struct {
	Name   string
	Type   string
	Values []string
}

type Service struct {
	ec2Store *ec2cp.Store

	writeMu      sync.Mutex
	mu           sync.RWMutex
	onChange     func(sessionID string)
	certExpected map[string][]validationCNAME // key: sessionID|accountID|certARN
}

func (s *Service) ClearSession(sessionID string) {
	prefix := sessionID + "|"
	s.mu.Lock()
	for k := range s.certExpected {
		if strings.HasPrefix(k, prefix) {
			delete(s.certExpected, k)
		}
	}
	s.mu.Unlock()
}

type validationCNAME struct {
	Name  string
	Value string
}

func NewService(ec2Store *ec2cp.Store) *Service {
	return &Service{
		ec2Store:     ec2Store,
		certExpected: make(map[string][]validationCNAME),
	}
}

func (s *Service) SetOnChange(fn func(sessionID string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onChange = fn
}

func (s *Service) notifyChange(sessionID string) {
	s.mu.RLock()
	fn := s.onChange
	s.mu.RUnlock()
	if fn != nil {
		fn(sessionID)
	}
}

func normalizeDomain(name string) string {
	n := strings.TrimSpace(strings.ToLower(name))
	if n == "" {
		return ""
	}
	if !strings.HasSuffix(n, ".") {
		n += "."
	}
	return n
}

func cleanZoneID(id string) string {
	id = strings.TrimSpace(id)
	id = strings.TrimPrefix(id, "/hostedzone/")
	return id
}

func newZoneID() string {
	const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	var b [13]byte
	_, _ = rand.Read(b[:])
	out := make([]byte, 14)
	out[0] = 'Z'
	for i := range b {
		out[i+1] = alpha[int(b[i])%len(alpha)]
	}
	return string(out)
}

func newChangeID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "C" + strings.ToUpper(hex.EncodeToString(b[:]))
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func xmlEsc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func writeR53XML(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(xml.Header + body))
}

func writeR53Error(w http.ResponseWriter, status int, code, msg string) {
	writeR53XML(w, status, fmt.Sprintf(
		`<ErrorResponse xmlns="%s"><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error><RequestId>%s</RequestId></ErrorResponse>`,
		xmlNS, xmlEsc(code), xmlEsc(msg), newUUID(),
	))
}

func (s *Service) verifyVPCOwned(ctx context.Context, sid, acct, vpcID, vpcReg string) bool {
	if s.ec2Store == nil || strings.TrimSpace(vpcID) == "" {
		return false
	}
	var v ec2cp.VPC
	ok, err := s.ec2Store.Get(ctx, sid, "vpc", vpcID, &v)
	if err != nil || !ok {
		return false
	}
	if v.AccountID != "" && v.AccountID != acct {
		return false
	}
	return v.Region == "" || vpcReg == "" || v.Region == vpcReg
}

func (s *Service) RecordsForVPC(ctx context.Context, sessionID, accountID, vpcID string) []VPCPrivateRecord {
	if s.ec2Store == nil || vpcID == "" {
		return nil
	}
	zones, err := ec2cp.ListTyped[HostedZone](ctx, s.ec2Store, sessionID, zoneKind)
	if err != nil {
		return nil
	}
	var out []VPCPrivateRecord
	for _, z := range zones {
		if !z.PrivateZone {
			continue
		}
		if accountID != "" && z.AccountID != "" && z.AccountID != accountID {
			continue
		}
		matched := false
		for _, v := range z.VPCs {
			if v.VPCId == vpcID {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		for _, rr := range z.Records {
			t := strings.ToUpper(rr.Type)
			if t == "A" || t == "AAAA" || t == "CNAME" || t == "TXT" {
				if len(rr.Values) > 0 {
					vals := append([]string(nil), rr.Values...)
					out = append(out, VPCPrivateRecord{Name: rr.Name, Type: t, Values: vals})
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Type < out[j].Type
	})
	return out
}

func (s *Service) HasValidationCNAME(ctx context.Context, sessionID, accountID, recordName, recordValue string) bool {
	if s.ec2Store == nil {
		return false
	}
	wantName := normalizeDomain(recordName)
	wantVal := normalizeDomain(recordValue)
	if wantName == "" || wantVal == "" {
		return false
	}
	zones, err := ec2cp.ListTypedByAccount[HostedZone](ctx, s.ec2Store, sessionID, accountID, zoneKind)
	if err != nil {
		return false
	}
	for _, z := range zones {
		for _, rr := range z.Records {
			if strings.ToUpper(rr.Type) != "CNAME" {
				continue
			}
			if normalizeDomain(rr.Name) != wantName {
				continue
			}
			for _, v := range rr.Values {
				if normalizeDomain(v) == wantVal {
					return true
				}
			}
		}
	}
	return false
}

func (s *Service) recordChange(ctx context.Context, caller *sts.CallerIdentity, submittedAt string) (string, error) {
	id := newChangeID()
	rec := ChangeRecord{
		ID:          id,
		AccountID:   caller.AccountID,
		Status:      "INSYNC",
		SubmittedAt: submittedAt,
	}
	if err := s.ec2Store.Put(ctx, caller.SessionID, caller.AccountID, globalReg, changeKind, id, rec); err != nil {
		return "", err
	}
	return id, nil
}

func (s *Service) extractChangeIDFromPath(path string) string {
	trimmed := strings.TrimPrefix(path, "/2013-04-01/change/")
	trimmed = strings.TrimPrefix(trimmed, "/change/")
	trimmed = strings.TrimPrefix(trimmed, "change/")
	id, _, _ := strings.Cut(trimmed, "/")
	return strings.TrimSpace(id)
}

func (s *Service) getChange(w http.ResponseWriter, r *http.Request, _ *gateway.ParsedRequest, caller *sts.CallerIdentity) {
	id := s.extractChangeIDFromPath(r.URL.Path)
	var rec ChangeRecord
	ok, err := s.ec2Store.Get(r.Context(), caller.SessionID, changeKind, id, &rec)
	if err != nil || !ok || rec.AccountID != caller.AccountID {
		writeR53Error(w, http.StatusNotFound, "NoSuchChange", "No change found with ID: "+id)
		return
	}
	writeR53XML(w, http.StatusOK, fmt.Sprintf(
		`<GetChangeResponse xmlns="%s"><ChangeInfo><Id>/change/%s</Id><Status>%s</Status><SubmittedAt>%s</SubmittedAt></ChangeInfo></GetChangeResponse>`,
		xmlNS, xmlEsc(rec.ID), xmlEsc(rec.Status), xmlEsc(rec.SubmittedAt),
	))
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if s.ec2Store == nil || caller == nil || p == nil {
		return false
	}
	esc := r.URL.EscapedPath()
	if strings.Contains(esc, "%2F") || strings.Contains(esc, "%2f") {
		writeR53Error(w, http.StatusBadRequest, "InvalidInput", "encoded slash is not allowed in Route 53 resource path")
		return true
	}
	switch p.Operation {
	case "CreateHostedZone":
		s.writeMu.Lock()
		s.createHostedZone(w, r, p, caller)
		s.writeMu.Unlock()
	case "ListHostedZones":
		s.listHostedZones(w, r, caller)
	case "GetHostedZone":
		s.getHostedZone(w, r, p, caller)
	case "DeleteHostedZone":
		s.writeMu.Lock()
		s.deleteHostedZone(w, r, p, caller)
		s.writeMu.Unlock()
	case "ChangeResourceRecordSets":
		s.writeMu.Lock()
		s.changeRRSets(w, r, p, caller)
		s.writeMu.Unlock()
	case "ListResourceRecordSets":
		s.listRRSets(w, r, p, caller)
	case "AssociateVPCWithHostedZone":
		s.writeMu.Lock()
		s.associateVPC(w, r, p, caller)
		s.writeMu.Unlock()
	case "DisassociateVPCFromHostedZone":
		s.writeMu.Lock()
		s.disassociateVPC(w, r, p, caller)
		s.writeMu.Unlock()
	case "CreateHealthCheck":
		s.writeMu.Lock()
		s.createHealthCheck(w, r, p, caller)
		s.writeMu.Unlock()
	case "ListHealthChecks":
		s.listHealthChecks(w, r, caller)
	case "GetHealthCheck":
		s.getHealthCheck(w, r, p, caller)
	case "DeleteHealthCheck":
		s.writeMu.Lock()
		s.deleteHealthCheck(w, r, p, caller)
		s.writeMu.Unlock()
	case "GetChange":
		s.getChange(w, r, p, caller)
	default:
		return false
	}
	return true
}

func (s *Service) extractZoneIDFromPath(path string) string {
	trimmed := strings.TrimPrefix(path, "/2013-04-01/hostedzone/")
	id, _, _ := strings.Cut(trimmed, "/")
	return cleanZoneID(id)
}

func (s *Service) extractHCIDFromPath(path string) string {
	trimmed := strings.TrimPrefix(path, "/2013-04-01/healthcheck/")
	id, _, _ := strings.Cut(trimmed, "/")
	return strings.TrimSpace(id)
}

func (s *Service) loadOwnedZone(ctx context.Context, sid, acct, zoneID string) (*HostedZone, bool) {
	var z HostedZone
	ok, err := s.ec2Store.Get(ctx, sid, zoneKind, cleanZoneID(zoneID), &z)
	if err != nil || !ok || z.AccountID != acct {
		return nil, false
	}
	return &z, true
}

func (s *Service) createHostedZone(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) {
	var req struct {
		Name            string `xml:"Name"`
		CallerReference string `xml:"CallerReference"`
		VPC             *struct {
			VPCRegion string `xml:"VPCRegion"`
			VPCId     string `xml:"VPCId"`
		} `xml:"VPC"`
		HostedZoneConfig *struct {
			Comment     string `xml:"Comment"`
			PrivateZone bool   `xml:"PrivateZone"`
		} `xml:"HostedZoneConfig"`
	}
	if err := xml.Unmarshal(p.RawBody, &req); err != nil {
		writeR53Error(w, http.StatusBadRequest, "MalformedInput", err.Error())
		return
	}
	name := normalizeDomain(req.Name)
	if name == "" || strings.TrimSpace(req.CallerReference) == "" {
		writeR53Error(w, http.StatusBadRequest, "InvalidInput", "Name and CallerReference are required")
		return
	}
	isPrivate := (req.HostedZoneConfig != nil && req.HostedZoneConfig.PrivateZone) || (req.VPC != nil && strings.TrimSpace(req.VPC.VPCId) != "")
	var vpcs []VPCAssociation
	if isPrivate {
		if req.VPC == nil || strings.TrimSpace(req.VPC.VPCId) == "" {
			writeR53Error(w, http.StatusBadRequest, "InvalidVPCId", "Private hosted zone requires a VPCId")
			return
		}
		vpcID := strings.TrimSpace(req.VPC.VPCId)
		vpcReg := strings.TrimSpace(req.VPC.VPCRegion)
		if vpcReg == "" {
			vpcReg = "us-east-1"
		}
		if !s.verifyVPCOwned(r.Context(), caller.SessionID, caller.AccountID, vpcID, vpcReg) {
			writeR53Error(w, http.StatusBadRequest, "InvalidVPCId", fmt.Sprintf("VPC %s not found or not owned by account %s", vpcID, caller.AccountID))
			return
		}
		vpcs = []VPCAssociation{{VPCId: vpcID, VPCRegion: vpcReg}}
	}

	comment := ""
	if req.HostedZoneConfig != nil {
		comment = req.HostedZoneConfig.Comment
	}
	ns := append([]string(nil), defaultNameServers...)
	nsVals := make([]string, 0, len(ns))
	for _, n := range ns {
		nsVals = append(nsVals, n+".")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	z := HostedZone{
		ID:              newZoneID(),
		AccountID:       caller.AccountID,
		Name:            name,
		CallerReference: strings.TrimSpace(req.CallerReference),
		Comment:         comment,
		PrivateZone:     isPrivate,
		VPCs:            vpcs,
		NameServers:     ns,
		Records: []RecordSet{
			{Name: name, Type: "NS", TTL: 172800, Values: nsVals},
			{Name: name, Type: "SOA", TTL: 900, Values: []string{ns[0] + ". awsdns-hostmaster.amazon.com. 1 7200 900 1209600 86400"}},
		},
		CreatedAt: now,
	}
	if err := s.ec2Store.Put(r.Context(), caller.SessionID, caller.AccountID, globalReg, zoneKind, z.ID, z); err != nil {
		writeR53Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
		return
	}
	if isPrivate {
		s.notifyChange(caller.SessionID)
	}

	var extra strings.Builder
	if isPrivate {
		fmt.Fprintf(&extra, `<VPC><VPCRegion>%s</VPCRegion><VPCId>%s</VPCId></VPC>`, xmlEsc(vpcs[0].VPCRegion), xmlEsc(vpcs[0].VPCId))
	} else {
		extra.WriteString(`<DelegationSet><NameServers>`)
		for _, n := range ns {
			fmt.Fprintf(&extra, `<NameServer>%s</NameServer>`, xmlEsc(n))
		}
		extra.WriteString(`</NameServers></DelegationSet>`)
	}
	changeID, err := s.recordChange(r.Context(), caller, now)
	if err != nil {
		writeR53Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
		return
	}
	w.Header().Set("Location", "/2013-04-01/hostedzone/"+z.ID)
	writeR53XML(w, http.StatusCreated, fmt.Sprintf(
		`<CreateHostedZoneResponse xmlns="%s">%s<ChangeInfo><Id>/change/%s</Id><Status>INSYNC</Status><SubmittedAt>%s</SubmittedAt></ChangeInfo>%s</CreateHostedZoneResponse>`,
		xmlNS, hostedZoneXML(z), changeID, now, extra.String(),
	))
}

func hostedZoneXML(z HostedZone) string {
	return fmt.Sprintf(
		`<HostedZone><Id>/hostedzone/%s</Id><Name>%s</Name><CallerReference>%s</CallerReference><Config><Comment>%s</Comment><PrivateZone>%t</PrivateZone></Config><ResourceRecordSetCount>%d</ResourceRecordSetCount></HostedZone>`,
		xmlEsc(z.ID), xmlEsc(z.Name), xmlEsc(z.CallerReference), xmlEsc(z.Comment), z.PrivateZone, len(z.Records),
	)
}

func (s *Service) listHostedZones(w http.ResponseWriter, r *http.Request, caller *sts.CallerIdentity) {
	zones, err := ec2cp.ListTypedByAccount[HostedZone](r.Context(), s.ec2Store, caller.SessionID, caller.AccountID, zoneKind)
	if err != nil {
		writeR53Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
		return
	}
	sort.Slice(zones, func(i, j int) bool { return zones[i].ID < zones[j].ID })
	var b strings.Builder
	fmt.Fprintf(&b, `<ListHostedZonesResponse xmlns="%s"><HostedZones>`, xmlNS)
	for _, z := range zones {
		b.WriteString(hostedZoneXML(z))
	}
	b.WriteString(`</HostedZones><IsTruncated>false</IsTruncated><MaxItems>100</MaxItems></ListHostedZonesResponse>`)
	writeR53XML(w, http.StatusOK, b.String())
}

func (s *Service) getHostedZone(w http.ResponseWriter, r *http.Request, _ *gateway.ParsedRequest, caller *sts.CallerIdentity) {
	id := s.extractZoneIDFromPath(r.URL.Path)
	z, ok := s.loadOwnedZone(r.Context(), caller.SessionID, caller.AccountID, id)
	if !ok {
		writeR53Error(w, http.StatusNotFound, "NoSuchHostedZone", "No hosted zone found with ID: "+id)
		return
	}
	var extra strings.Builder
	if z.PrivateZone {
		extra.WriteString(`<VPCs>`)
		for _, v := range z.VPCs {
			fmt.Fprintf(&extra, `<VPC><VPCRegion>%s</VPCRegion><VPCId>%s</VPCId></VPC>`, xmlEsc(v.VPCRegion), xmlEsc(v.VPCId))
		}
		extra.WriteString(`</VPCs>`)
	} else {
		extra.WriteString(`<DelegationSet><NameServers>`)
		for _, n := range z.NameServers {
			fmt.Fprintf(&extra, `<NameServer>%s</NameServer>`, xmlEsc(n))
		}
		extra.WriteString(`</NameServers></DelegationSet>`)
	}
	writeR53XML(w, http.StatusOK, fmt.Sprintf(`<GetHostedZoneResponse xmlns="%s">%s%s</GetHostedZoneResponse>`, xmlNS, hostedZoneXML(*z), extra.String()))
}

func (s *Service) deleteHostedZone(w http.ResponseWriter, r *http.Request, _ *gateway.ParsedRequest, caller *sts.CallerIdentity) {
	id := s.extractZoneIDFromPath(r.URL.Path)
	z, ok := s.loadOwnedZone(r.Context(), caller.SessionID, caller.AccountID, id)
	if !ok {
		writeR53Error(w, http.StatusNotFound, "NoSuchHostedZone", "No hosted zone found with ID: "+id)
		return
	}
	for _, rr := range z.Records {
		if rr.Type != "NS" && rr.Type != "SOA" {
			writeR53Error(w, http.StatusBadRequest, "HostedZoneNotEmpty", "The specified hosted zone contains non-required resource record sets and cannot be deleted.")
			return
		}
	}
	if err := s.ec2Store.Delete(r.Context(), caller.SessionID, zoneKind, z.ID); err != nil {
		writeR53Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
		return
	}
	if z.PrivateZone {
		s.notifyChange(caller.SessionID)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	changeID, err := s.recordChange(r.Context(), caller, now)
	if err != nil {
		writeR53Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
		return
	}
	writeR53XML(w, http.StatusOK, fmt.Sprintf(
		`<DeleteHostedZoneResponse xmlns="%s"><ChangeInfo><Id>/change/%s</Id><Status>INSYNC</Status><SubmittedAt>%s</SubmittedAt></ChangeInfo></DeleteHostedZoneResponse>`,
		xmlNS, changeID, now,
	))
}

func (s *Service) changeRRSets(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) {
	id := s.extractZoneIDFromPath(r.URL.Path)
	z, ok := s.loadOwnedZone(r.Context(), caller.SessionID, caller.AccountID, id)
	if !ok {
		writeR53Error(w, http.StatusNotFound, "NoSuchHostedZone", "No hosted zone found with ID: "+id)
		return
	}
	var req struct {
		ChangeBatch struct {
			Changes []struct {
				Action            string `xml:"Action"`
				ResourceRecordSet struct {
					Name            string `xml:"Name"`
					Type            string `xml:"Type"`
					TTL             int64  `xml:"TTL"`
					ResourceRecords []struct {
						Value string `xml:"Value"`
					} `xml:"ResourceRecords>ResourceRecord"`
					AliasTarget *struct {
						HostedZoneId         string `xml:"HostedZoneId"`
						DNSName              string `xml:"DNSName"`
						EvaluateTargetHealth bool   `xml:"EvaluateTargetHealth"`
					} `xml:"AliasTarget"`
				} `xml:"ResourceRecordSet"`
			} `xml:"Changes>Change"`
		} `xml:"ChangeBatch"`
	}
	if err := xml.Unmarshal(p.RawBody, &req); err != nil {
		writeR53Error(w, http.StatusBadRequest, "MalformedInput", err.Error())
		return
	}
	if len(req.ChangeBatch.Changes) == 0 {
		writeR53Error(w, http.StatusBadRequest, "InvalidChangeBatch", "ChangeBatch must contain at least one change")
		return
	}

	next := append([]RecordSet(nil), z.Records...)
	findIdx := func(name, typ string) int {
		for i, rr := range next {
			if normalizeDomain(rr.Name) == name && strings.EqualFold(rr.Type, typ) {
				return i
			}
		}
		return -1
	}

	for _, ch := range req.ChangeBatch.Changes {
		act := strings.ToUpper(strings.TrimSpace(ch.Action))
		rrName := normalizeDomain(ch.ResourceRecordSet.Name)
		rrType := strings.ToUpper(strings.TrimSpace(ch.ResourceRecordSet.Type))
		if rrName == "" || rrType == "" {
			writeR53Error(w, http.StatusBadRequest, "InvalidChangeBatch", "Record Name and Type are required")
			return
		}
		var vals []string
		for _, rv := range ch.ResourceRecordSet.ResourceRecords {
			vals = append(vals, strings.TrimSpace(rv.Value))
		}
		ttl := ch.ResourceRecordSet.TTL
		var alias *AliasTarget
		if ch.ResourceRecordSet.AliasTarget != nil && ch.ResourceRecordSet.AliasTarget.DNSName != "" {
			alias = &AliasTarget{
				HostedZoneId:         ch.ResourceRecordSet.AliasTarget.HostedZoneId,
				DNSName:              normalizeDomain(ch.ResourceRecordSet.AliasTarget.DNSName),
				EvaluateTargetHealth: ch.ResourceRecordSet.AliasTarget.EvaluateTargetHealth,
			}
		} else if ttl <= 0 {
			ttl = defaultTTL
		}
		rr := RecordSet{Name: rrName, Type: rrType, TTL: ttl, Values: vals, AliasTarget: alias}
		idx := findIdx(rrName, rrType)
		switch act {
		case "CREATE":
			if idx >= 0 {
				writeR53Error(w, http.StatusBadRequest, "InvalidChangeBatch", fmt.Sprintf("Record %s %s already exists", rrName, rrType))
				return
			}
			next = append(next, rr)
		case "UPSERT":
			if idx >= 0 {
				next[idx] = rr
			} else {
				next = append(next, rr)
			}
		case "DELETE":
			if idx < 0 {
				writeR53Error(w, http.StatusBadRequest, "InvalidChangeBatch", fmt.Sprintf("Record %s %s not found", rrName, rrType))
				return
			}
			next = append(next[:idx], next[idx+1:]...)
		default:
			writeR53Error(w, http.StatusBadRequest, "InvalidChangeBatch", "Unsupported change action: "+ch.Action)
			return
		}
	}

	z.Records = next
	if err := s.ec2Store.Put(r.Context(), caller.SessionID, caller.AccountID, globalReg, zoneKind, z.ID, *z); err != nil {
		writeR53Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
		return
	}
	if z.PrivateZone {
		s.notifyChange(caller.SessionID)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	changeID, err := s.recordChange(r.Context(), caller, now)
	if err != nil {
		writeR53Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
		return
	}
	writeR53XML(w, http.StatusOK, fmt.Sprintf(
		`<ChangeResourceRecordSetsResponse xmlns="%s"><ChangeInfo><Id>/change/%s</Id><Status>INSYNC</Status><SubmittedAt>%s</SubmittedAt></ChangeInfo></ChangeResourceRecordSetsResponse>`,
		xmlNS, changeID, now,
	))
}

func (s *Service) listRRSets(w http.ResponseWriter, r *http.Request, _ *gateway.ParsedRequest, caller *sts.CallerIdentity) {
	id := s.extractZoneIDFromPath(r.URL.Path)
	z, ok := s.loadOwnedZone(r.Context(), caller.SessionID, caller.AccountID, id)
	if !ok {
		writeR53Error(w, http.StatusNotFound, "NoSuchHostedZone", "No hosted zone found with ID: "+id)
		return
	}
	recs := append([]RecordSet(nil), z.Records...)
	sort.Slice(recs, func(i, j int) bool {
		if recs[i].Name != recs[j].Name {
			return recs[i].Name < recs[j].Name
		}
		return recs[i].Type < recs[j].Type
	})
	filterName := normalizeDomain(r.URL.Query().Get("name"))
	filterType := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("type")))
	maxItems, _ := strconv.Atoi(r.URL.Query().Get("maxitems"))
	if maxItems <= 0 || maxItems > 300 {
		maxItems = 300
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<ListResourceRecordSetsResponse xmlns="%s"><ResourceRecordSets>`, xmlNS)
	count := 0
	for _, rr := range recs {
		if filterName != "" && normalizeDomain(rr.Name) != filterName {
			continue
		}
		if filterType != "" && !strings.EqualFold(rr.Type, filterType) {
			continue
		}
		if count >= maxItems {
			break
		}
		count++
		fmt.Fprintf(&b, `<ResourceRecordSet><Name>%s</Name><Type>%s</Type>`, xmlEsc(rr.Name), xmlEsc(rr.Type))
		if rr.AliasTarget != nil {
			fmt.Fprintf(&b, `<AliasTarget><HostedZoneId>%s</HostedZoneId><DNSName>%s</DNSName><EvaluateTargetHealth>%t</EvaluateTargetHealth></AliasTarget>`,
				xmlEsc(rr.AliasTarget.HostedZoneId), xmlEsc(rr.AliasTarget.DNSName), rr.AliasTarget.EvaluateTargetHealth)
		} else {
			fmt.Fprintf(&b, `<TTL>%d</TTL><ResourceRecords>`, rr.TTL)
			for _, v := range rr.Values {
				fmt.Fprintf(&b, `<ResourceRecord><Value>%s</Value></ResourceRecord>`, xmlEsc(v))
			}
			b.WriteString(`</ResourceRecords>`)
		}
		b.WriteString(`</ResourceRecordSet>`)
	}
	b.WriteString(`</ResourceRecordSets><IsTruncated>false</IsTruncated><MaxItems>300</MaxItems></ListResourceRecordSetsResponse>`)
	writeR53XML(w, http.StatusOK, b.String())
}

func (s *Service) associateVPC(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) {
	id := s.extractZoneIDFromPath(r.URL.Path)
	z, ok := s.loadOwnedZone(r.Context(), caller.SessionID, caller.AccountID, id)
	if !ok {
		writeR53Error(w, http.StatusNotFound, "NoSuchHostedZone", "No hosted zone found with ID: "+id)
		return
	}
	if !z.PrivateZone {
		writeR53Error(w, http.StatusBadRequest, "PublicZoneVPCAssociation", "Cannot associate VPC with a public hosted zone")
		return
	}
	var req struct {
		VPC struct {
			VPCRegion string `xml:"VPCRegion"`
			VPCId     string `xml:"VPCId"`
		} `xml:"VPC"`
	}
	if err := xml.Unmarshal(p.RawBody, &req); err != nil || strings.TrimSpace(req.VPC.VPCId) == "" {
		writeR53Error(w, http.StatusBadRequest, "InvalidVPCId", "VPCId is required")
		return
	}
	vpcID := strings.TrimSpace(req.VPC.VPCId)
	vpcReg := strings.TrimSpace(req.VPC.VPCRegion)
	if vpcReg == "" {
		vpcReg = "us-east-1"
	}
	if !s.verifyVPCOwned(r.Context(), caller.SessionID, caller.AccountID, vpcID, vpcReg) {
		writeR53Error(w, http.StatusBadRequest, "InvalidVPCId", fmt.Sprintf("VPC %s not found or not owned by account %s", vpcID, caller.AccountID))
		return
	}
	found := false
	for _, v := range z.VPCs {
		if v.VPCId == vpcID {
			found = true
			break
		}
	}
	if !found {
		z.VPCs = append(z.VPCs, VPCAssociation{VPCId: vpcID, VPCRegion: vpcReg})
		if err := s.ec2Store.Put(r.Context(), caller.SessionID, caller.AccountID, globalReg, zoneKind, z.ID, *z); err != nil {
			writeR53Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return
		}
		s.notifyChange(caller.SessionID)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	changeID, err := s.recordChange(r.Context(), caller, now)
	if err != nil {
		writeR53Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
		return
	}
	writeR53XML(w, http.StatusOK, fmt.Sprintf(
		`<AssociateVPCWithHostedZoneResponse xmlns="%s"><ChangeInfo><Id>/change/%s</Id><Status>INSYNC</Status><SubmittedAt>%s</SubmittedAt></ChangeInfo></AssociateVPCWithHostedZoneResponse>`,
		xmlNS, changeID, now,
	))
}

func (s *Service) disassociateVPC(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) {
	id := s.extractZoneIDFromPath(r.URL.Path)
	z, ok := s.loadOwnedZone(r.Context(), caller.SessionID, caller.AccountID, id)
	if !ok {
		writeR53Error(w, http.StatusNotFound, "NoSuchHostedZone", "No hosted zone found with ID: "+id)
		return
	}
	var req struct {
		VPC struct {
			VPCRegion string `xml:"VPCRegion"`
			VPCId     string `xml:"VPCId"`
		} `xml:"VPC"`
	}
	if err := xml.Unmarshal(p.RawBody, &req); err != nil || strings.TrimSpace(req.VPC.VPCId) == "" {
		writeR53Error(w, http.StatusBadRequest, "InvalidVPCId", "VPCId is required")
		return
	}
	vpcID := strings.TrimSpace(req.VPC.VPCId)
	if len(z.VPCs) <= 1 {
		writeR53Error(w, http.StatusBadRequest, "LastVPCAssociation", "The last VPC cannot be disassociated from a private hosted zone.")
		return
	}
	next := make([]VPCAssociation, 0, len(z.VPCs))
	removed := false
	for _, v := range z.VPCs {
		if v.VPCId == vpcID {
			removed = true
			continue
		}
		next = append(next, v)
	}
	if !removed {
		writeR53Error(w, http.StatusBadRequest, "VPCAssociationNotFound", "The specified VPC is not associated with the hosted zone.")
		return
	}
	z.VPCs = next
	if err := s.ec2Store.Put(r.Context(), caller.SessionID, caller.AccountID, globalReg, zoneKind, z.ID, *z); err != nil {
		writeR53Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
		return
	}
	s.notifyChange(caller.SessionID)
	now := time.Now().UTC().Format(time.RFC3339)
	changeID, err := s.recordChange(r.Context(), caller, now)
	if err != nil {
		writeR53Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
		return
	}
	writeR53XML(w, http.StatusOK, fmt.Sprintf(
		`<DisassociateVPCFromHostedZoneResponse xmlns="%s"><ChangeInfo><Id>/change/%s</Id><Status>INSYNC</Status><SubmittedAt>%s</SubmittedAt></ChangeInfo></DisassociateVPCFromHostedZoneResponse>`,
		xmlNS, changeID, now,
	))
}

func healthCheckXML(hc HealthCheck) string {
	var cfg strings.Builder
	if hc.IPAddress != "" {
		fmt.Fprintf(&cfg, `<IPAddress>%s</IPAddress>`, xmlEsc(hc.IPAddress))
	}
	if hc.FullyQualifiedDomainName != "" {
		fmt.Fprintf(&cfg, `<FullyQualifiedDomainName>%s</FullyQualifiedDomainName>`, xmlEsc(hc.FullyQualifiedDomainName))
	}
	if hc.Port > 0 {
		fmt.Fprintf(&cfg, `<Port>%d</Port>`, hc.Port)
	}
	fmt.Fprintf(&cfg, `<Type>%s</Type>`, xmlEsc(hc.Type))
	if hc.ResourcePath != "" {
		fmt.Fprintf(&cfg, `<ResourcePath>%s</ResourcePath>`, xmlEsc(hc.ResourcePath))
	}
	fmt.Fprintf(&cfg, `<RequestInterval>%d</RequestInterval><FailureThreshold>%d</FailureThreshold><Inverted>%t</Inverted><Disabled>%t</Disabled><EnableSNI>%t</EnableSNI>`,
		hc.RequestInterval, hc.FailureThreshold, hc.Inverted, hc.Disabled, hc.EnableSNI)
	return fmt.Sprintf(`<HealthCheck><Id>%s</Id><CallerReference>%s</CallerReference><HealthCheckConfig>%s</HealthCheckConfig><HealthCheckVersion>1</HealthCheckVersion></HealthCheck>`,
		xmlEsc(hc.ID), xmlEsc(hc.CallerReference), cfg.String())
}

func (s *Service) createHealthCheck(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) {
	var req struct {
		CallerReference   string `xml:"CallerReference"`
		HealthCheckConfig struct {
			IPAddress                string `xml:"IPAddress"`
			FullyQualifiedDomainName string `xml:"FullyQualifiedDomainName"`
			Port                     int    `xml:"Port"`
			Type                     string `xml:"Type"`
			ResourcePath             string `xml:"ResourcePath"`
			RequestInterval          int    `xml:"RequestInterval"`
			FailureThreshold         int    `xml:"FailureThreshold"`
			Inverted                 bool   `xml:"Inverted"`
			Disabled                 bool   `xml:"Disabled"`
			EnableSNI                bool   `xml:"EnableSNI"`
		} `xml:"HealthCheckConfig"`
	}
	if err := xml.Unmarshal(p.RawBody, &req); err != nil {
		writeR53Error(w, http.StatusBadRequest, "MalformedInput", err.Error())
		return
	}
	if strings.TrimSpace(req.CallerReference) == "" || strings.TrimSpace(req.HealthCheckConfig.Type) == "" {
		writeR53Error(w, http.StatusBadRequest, "InvalidInput", "CallerReference and HealthCheckConfig.Type are required")
		return
	}
	interval := req.HealthCheckConfig.RequestInterval
	if interval <= 0 {
		interval = 30
	}
	thresh := req.HealthCheckConfig.FailureThreshold
	if thresh <= 0 {
		thresh = 3
	}
	hc := HealthCheck{
		ID:                       newUUID(),
		AccountID:                caller.AccountID,
		CallerReference:          strings.TrimSpace(req.CallerReference),
		Type:                     strings.ToUpper(strings.TrimSpace(req.HealthCheckConfig.Type)),
		IPAddress:                strings.TrimSpace(req.HealthCheckConfig.IPAddress),
		FullyQualifiedDomainName: strings.TrimSpace(req.HealthCheckConfig.FullyQualifiedDomainName),
		Port:                     req.HealthCheckConfig.Port,
		ResourcePath:             strings.TrimSpace(req.HealthCheckConfig.ResourcePath),
		RequestInterval:          interval,
		FailureThreshold:         thresh,
		Inverted:                 req.HealthCheckConfig.Inverted,
		Disabled:                 req.HealthCheckConfig.Disabled,
		EnableSNI:                req.HealthCheckConfig.EnableSNI,
		CreatedAt:                time.Now().UTC().Format(time.RFC3339),
	}
	if err := s.ec2Store.Put(r.Context(), caller.SessionID, caller.AccountID, globalReg, hcKind, hc.ID, hc); err != nil {
		writeR53Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
		return
	}
	w.Header().Set("Location", "/2013-04-01/healthcheck/"+hc.ID)
	writeR53XML(w, http.StatusCreated, fmt.Sprintf(`<CreateHealthCheckResponse xmlns="%s">%s</CreateHealthCheckResponse>`, xmlNS, healthCheckXML(hc)))
}

func (s *Service) listHealthChecks(w http.ResponseWriter, r *http.Request, caller *sts.CallerIdentity) {
	hcs, err := ec2cp.ListTypedByAccount[HealthCheck](r.Context(), s.ec2Store, caller.SessionID, caller.AccountID, hcKind)
	if err != nil {
		writeR53Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
		return
	}
	sort.Slice(hcs, func(i, j int) bool { return hcs[i].ID < hcs[j].ID })
	var b strings.Builder
	fmt.Fprintf(&b, `<ListHealthChecksResponse xmlns="%s"><HealthChecks>`, xmlNS)
	for _, hc := range hcs {
		b.WriteString(healthCheckXML(hc))
	}
	b.WriteString(`</HealthChecks><IsTruncated>false</IsTruncated><MaxItems>100</MaxItems></ListHealthChecksResponse>`)
	writeR53XML(w, http.StatusOK, b.String())
}

func (s *Service) getHealthCheck(w http.ResponseWriter, r *http.Request, _ *gateway.ParsedRequest, caller *sts.CallerIdentity) {
	id := s.extractHCIDFromPath(r.URL.Path)
	var hc HealthCheck
	ok, err := s.ec2Store.Get(r.Context(), caller.SessionID, hcKind, id, &hc)
	if err != nil || !ok || hc.AccountID != caller.AccountID {
		writeR53Error(w, http.StatusNotFound, "NoSuchHealthCheck", "No health check found with ID: "+id)
		return
	}
	writeR53XML(w, http.StatusOK, fmt.Sprintf(`<GetHealthCheckResponse xmlns="%s">%s</GetHealthCheckResponse>`, xmlNS, healthCheckXML(hc)))
}

func (s *Service) deleteHealthCheck(w http.ResponseWriter, r *http.Request, _ *gateway.ParsedRequest, caller *sts.CallerIdentity) {
	id := s.extractHCIDFromPath(r.URL.Path)
	var hc HealthCheck
	ok, err := s.ec2Store.Get(r.Context(), caller.SessionID, hcKind, id, &hc)
	if err != nil || !ok || hc.AccountID != caller.AccountID {
		writeR53Error(w, http.StatusNotFound, "NoSuchHealthCheck", "No health check found with ID: "+id)
		return
	}
	if err := s.ec2Store.Delete(r.Context(), caller.SessionID, hcKind, id); err != nil {
		writeR53Error(w, http.StatusInternalServerError, "InternalFailure", err.Error())
		return
	}
	writeR53XML(w, http.StatusOK, fmt.Sprintf(`<DeleteHealthCheckResponse xmlns="%s"></DeleteHealthCheckResponse>`, xmlNS))
}
