package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
)

var (
	reArenaVPCID    = regexp.MustCompile(`\bvpc-[0-9a-f]{4,32}\b`)
	reArenaSubnetID = regexp.MustCompile(`\bsubnet-[0-9a-f]{4,32}\b`)
	reArenaSGID     = regexp.MustCompile(`\bsg-[0-9a-f]{4,32}\b`)
)

type emuNetMap struct {
	arenaToEmu map[string]string
	emuToArena map[string]string
}

func shouldSyncEC2Network(service string) bool {
	switch service {
	case "kafka", "route53resolver", "mq", "batch", "dms",
		"es", "opensearch", "efs", "elasticfilesystem", "glue", "firehose",
		"memorydb", "neptune", "docdb":
		return true
	default:
		return false
	}
}

func extractXMLTagValue(xmlStr, tag string) string {
	open := "<" + tag + ">"
	closeTag := "</" + tag + ">"
	i := strings.Index(xmlStr, open)
	if i < 0 {
		return ""
	}
	rest := xmlStr[i+len(open):]
	j := strings.Index(rest, closeTag)
	if j < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:j])
}

func uniqueMatches(re *regexp.Regexp, body []byte) []string {
	raw := re.FindAll(body, -1)
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, b := range raw {
		s := string(b)
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func (g *Gateway) getMappedEmuID(cacheKey, arenaID string) string {
	g.netSyncMu.Lock()
	defer g.netSyncMu.Unlock()
	if m := g.netMaps[cacheKey]; m != nil {
		return m.arenaToEmu[arenaID]
	}
	return ""
}

func (g *Gateway) setMappedNetID(cacheKey, arenaID, emuID string) {
	g.netSyncMu.Lock()
	defer g.netSyncMu.Unlock()
	if g.netMaps == nil {
		g.netMaps = make(map[string]*emuNetMap)
	}
	m := g.netMaps[cacheKey]
	if m == nil {
		m = &emuNetMap{
			arenaToEmu: make(map[string]string),
			emuToArena: make(map[string]string),
		}
		g.netMaps[cacheKey] = m
	}
	m.arenaToEmu[arenaID] = emuID
	m.emuToArena[emuID] = arenaID
}

func (g *Gateway) callEmulatorEC2Query(ctx context.Context, inst *emulator.Instance, accountID, region string, vals url.Values) (int, string, error) {
	if region == "" {
		region = "us-east-1"
	}
	vals.Set("Version", "2016-11-15")
	encoded := []byte(vals.Encode())
	endpoint := strings.TrimRight(inst.BaseURL, "/") + "/"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return 0, "", err
	}
	req.ContentLength = int64(len(encoded))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	signAK := inst.AccessKeyID
	if isAWSAccountID(accountID) {
		signAK = accountID
	}
	signSK := inst.SecretAccessKey
	if signSK == "" {
		signSK = emulator.DefaultFlociSecret
	}
	SignRequestV4(req, encoded, signAK, signSK, region, "ec2", time.Now().UTC())

	client := defaultRoleSyncClient
	if len(inst.CAPEM) > 0 {
		client = g.emulatorClient(inst.ContainerID, inst.CAPEM)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), nil
}

func (g *Gateway) ensureEmulatorVPC(ctx context.Context, inst *emulator.Instance, sid, accountID, region, cacheKey, vpcID string) string {
	if vpcID == "" {
		return ""
	}
	if mapped := g.getMappedEmuID(cacheKey, vpcID); mapped != "" {
		return mapped
	}
	var raw string
	err := g.store.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM ec2_resources WHERE session_id=? AND kind='vpc' AND id=? LIMIT 1`,
		sid, vpcID,
	).Scan(&raw)
	if err != nil || raw == "" {
		return ""
	}
	var v struct {
		ID        string `json:"id"`
		CidrBlock string `json:"cidr_block"`
	}
	if json.Unmarshal([]byte(raw), &v) != nil {
		return ""
	}
	cidr := v.CidrBlock
	if cidr == "" {
		cidr = "10.200.0.0/16"
	}
	code, respXML, err := g.callEmulatorEC2Query(ctx, inst, accountID, region, url.Values{
		"Action":    {"CreateVpc"},
		"CidrBlock": {cidr},
	})
	if err != nil || code >= 400 {
		return ""
	}
	emuID := extractXMLTagValue(respXML, "vpcId")
	if emuID == "" {
		return ""
	}
	g.setMappedNetID(cacheKey, vpcID, emuID)
	return emuID
}

func (g *Gateway) ensureEmulatorSubnet(ctx context.Context, inst *emulator.Instance, sid, accountID, region, cacheKey, subID string) string {
	if subID == "" {
		return ""
	}
	if mapped := g.getMappedEmuID(cacheKey, subID); mapped != "" {
		return mapped
	}
	var raw string
	err := g.store.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM ec2_resources WHERE session_id=? AND kind='subnet' AND id=? LIMIT 1`,
		sid, subID,
	).Scan(&raw)
	if err != nil || raw == "" {
		return ""
	}
	var sub struct {
		ID               string `json:"id"`
		VpcID            string `json:"vpc_id"`
		CidrBlock        string `json:"cidr_block"`
		AvailabilityZone string `json:"availability_zone"`
	}
	if json.Unmarshal([]byte(raw), &sub) != nil {
		return ""
	}
	emuVPC := g.ensureEmulatorVPC(ctx, inst, sid, accountID, region, cacheKey, sub.VpcID)
	if emuVPC == "" {
		return ""
	}
	vals := url.Values{
		"Action":    {"CreateSubnet"},
		"VpcId":     {emuVPC},
		"CidrBlock": {sub.CidrBlock},
	}
	if sub.AvailabilityZone != "" {
		vals.Set("AvailabilityZone", sub.AvailabilityZone)
	}
	code, respXML, err := g.callEmulatorEC2Query(ctx, inst, accountID, region, vals)
	if err != nil || code >= 400 {
		return ""
	}
	emuID := extractXMLTagValue(respXML, "subnetId")
	if emuID == "" {
		return ""
	}
	g.setMappedNetID(cacheKey, subID, emuID)
	return emuID
}

func (g *Gateway) ensureEmulatorSG(ctx context.Context, inst *emulator.Instance, sid, accountID, region, cacheKey, sgID string) string {
	if sgID == "" {
		return ""
	}
	if mapped := g.getMappedEmuID(cacheKey, sgID); mapped != "" {
		return mapped
	}
	var raw string
	err := g.store.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM ec2_resources WHERE session_id=? AND kind='sg' AND id=? LIMIT 1`,
		sid, sgID,
	).Scan(&raw)
	if err != nil || raw == "" {
		return ""
	}
	var sg struct {
		ID          string `json:"id"`
		VpcID       string `json:"vpc_id"`
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if json.Unmarshal([]byte(raw), &sg) != nil {
		return ""
	}
	emuVPC := g.ensureEmulatorVPC(ctx, inst, sid, accountID, region, cacheKey, sg.VpcID)
	if emuVPC == "" {
		return ""
	}
	desc := strings.TrimSpace(sg.Description)
	if desc == "" {
		desc = "Synced from AWS Arena"
	}
	code, respXML, err := g.callEmulatorEC2Query(ctx, inst, accountID, region, url.Values{
		"Action":           {"CreateSecurityGroup"},
		"VpcId":            {emuVPC},
		"GroupName":        {"arena-" + sgID},
		"GroupDescription": {desc},
	})
	if err != nil || code >= 400 {
		return ""
	}
	emuID := extractXMLTagValue(respXML, "groupId")
	if emuID == "" {
		return ""
	}
	g.setMappedNetID(cacheKey, sgID, emuID)
	return emuID
}

func (g *Gateway) syncAndRewriteNetworkRequest(ctx context.Context, inst *emulator.Instance, p *ParsedRequest, sid, accountID string, body []byte) []byte {
	if g.store == nil || inst == nil || p == nil || !shouldSyncEC2Network(p.Service) || len(body) == 0 {
		return body
	}
	vpcIDs := uniqueMatches(reArenaVPCID, body)
	subIDs := uniqueMatches(reArenaSubnetID, body)
	sgIDs := uniqueMatches(reArenaSGID, body)
	if len(vpcIDs) == 0 && len(subIDs) == 0 && len(sgIDs) == 0 {
		return body
	}
	cacheKey := inst.ContainerID + "|" + accountID + "|" + p.Region
	replacements := make(map[string]string, len(vpcIDs)+len(subIDs)+len(sgIDs))

	for _, id := range vpcIDs {
		if emu := g.ensureEmulatorVPC(ctx, inst, sid, accountID, p.Region, cacheKey, id); emu != "" {
			replacements[id] = emu
		}
	}
	for _, id := range subIDs {
		if emu := g.ensureEmulatorSubnet(ctx, inst, sid, accountID, p.Region, cacheKey, id); emu != "" {
			replacements[id] = emu
		}
	}
	for _, id := range sgIDs {
		if emu := g.ensureEmulatorSG(ctx, inst, sid, accountID, p.Region, cacheKey, id); emu != "" {
			replacements[id] = emu
		}
	}
	if len(replacements) == 0 {
		return body
	}
	out := body
	for arenaID, emuID := range replacements {
		out = bytes.ReplaceAll(out, []byte(arenaID), []byte(emuID))
	}
	return out
}

func (g *Gateway) rewriteNetworkResponse(inst *emulator.Instance, p *ParsedRequest, accountID string, body []byte) []byte {
	if inst == nil || p == nil || !shouldSyncEC2Network(p.Service) || len(body) == 0 {
		return body
	}
	if accountID == "" {
		accountID = inst.AccountID
	}
	cacheKey := inst.ContainerID + "|" + accountID + "|" + p.Region
	g.netSyncMu.Lock()
	m := g.netMaps[cacheKey]
	if m == nil || len(m.emuToArena) == 0 {
		g.netSyncMu.Unlock()
		return body
	}
	snapshot := make(map[string]string, len(m.emuToArena))
	for k, v := range m.emuToArena {
		snapshot[k] = v
	}
	g.netSyncMu.Unlock()

	out := body
	for emuID, arenaID := range snapshot {
		out = bytes.ReplaceAll(out, []byte(emuID), []byte(arenaID))
	}
	return out
}
