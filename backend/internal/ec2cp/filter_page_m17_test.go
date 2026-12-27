package ec2cp

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

func extractAllXMLTags(body, tag string) []string {
	re := regexp.MustCompile(`<` + tag + `>([^<]+)</` + tag + `>`)
	matches := re.FindAllStringSubmatch(body, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) >= 2 {
			out = append(out, m[1])
		}
	}
	return out
}

func paginateAll(t *testing.T, svc *Service, callerRegion string, base url.Values, idTag string, maxResults int, regionFn func(url.Values) string) []string {
	t.Helper()
	var got []string
	token := ""
	seenTokens := map[string]bool{}
	for page := 0; page < 50; page++ {
		vals := url.Values{}
		for k, vs := range base {
			vals[k] = append([]string(nil), vs...)
		}
		vals.Set("MaxResults", fmt.Sprintf("%d", maxResults))
		if token != "" {
			vals.Set("NextToken", token)
		}
		body := regionFn(vals)
		ids := extractAllXMLTags(body, idTag)
		got = append(got, ids...)
		next := extractXMLTag(body, "nextToken")
		if next == "" {
			if strings.Contains(body, "<nextToken>") {
				t.Fatalf("unexpected empty <nextToken> tag in %s: %s", base.Get("Action"), body)
			}
			return got
		}
		if len(ids) == 0 {
			t.Fatalf("page %d returned 0 items with nextToken for %s", page, base.Get("Action"))
		}
		if len(ids) > maxResults {
			t.Fatalf("page %d returned %d items > MaxResults=%d for %s", page, len(ids), maxResults, base.Get("Action"))
		}
		if seenTokens[next] {
			t.Fatalf("duplicate nextToken %q for %s", next, base.Get("Action"))
		}
		seenTokens[next] = true
		token = next
	}
	t.Fatalf("pagination exceeded 50 pages for %s", base.Get("Action"))
	return nil
}

func TestEC2WildcardAndTagHelpers(t *testing.T) {
	cases := []struct {
		pattern string
		value   string
		want    bool
	}{
		{"", "", true},
		{"", "a", false},
		{"*", "", true},
		{"*", "anything", true},
		{"al2023-ami-*", "al2023-ami-2023.6-kernel-6.1-x86_64", true},
		{"al2023-ami-*", "ubuntu/images/hvm-ssd-gp3", false},
		{"web-?-sg", "web-1-sg", true},
		{"web-?-sg", "web-12-sg", false},
		{"web-?-sg", "web--sg", false},
		{"Web-*", "web-1", false}, // case-sensitive
		{"a*b*c", "axxxbyyyc", true},
		{"a*b*c", "axxxbyyy", false},
	}
	for _, tc := range cases {
		if got := matchWildcard(tc.pattern, tc.value); got != tc.want {
			t.Errorf("matchWildcard(%q, %q) = %v, want %v", tc.pattern, tc.value, got, tc.want)
		}
	}

	tags := map[string]string{"Env": "prod-us-1", "Team": "platform", "Name": "web-a"}
	if !matchTagFilters(map[string][]string{"tag:Env": {"prod-*"}}, tags) {
		t.Error("expected tag:Env wildcard to match")
	}
	if matchTagFilters(map[string][]string{"tag:Env": {"PROD-*"}}, tags) {
		t.Error("expected tag:Env wildcard to be case-sensitive")
	}
	if !matchTagFilters(map[string][]string{"tag-key": {"Te?m"}}, tags) {
		t.Error("expected tag-key wildcard to match")
	}
	if matchTagFilters(map[string][]string{"tag-key": {"Missing*"}}, tags) {
		t.Error("expected tag-key missing to fail")
	}
	if !matchTagFilters(map[string][]string{"tag-value": {"plat*"}}, tags) {
		t.Error("expected tag-value wildcard to match")
	}
	if matchTagFilters(map[string][]string{"tag-value": {"staging*"}}, tags) {
		t.Error("expected tag-value non-match to fail")
	}
	if matchTagFilters(map[string][]string{"tag-key": {"Env"}}, nil) {
		t.Error("expected tag-key on nil tags to fail")
	}

	// Sparse Filter.N parsing up to 100
	f := url.Values{
		"Filter.1.Name":    {"tag:Env"},
		"Filter.1.Value.1": {"prod-*"},
		"Filter.1.Value.2": {"stage-*"},
		"Filter.2.Name":    {"state"},
		"Filter.2.Value.1": {"available"},
	}
	parsed := parseEC2Filters(f)
	if !slices.Equal(parsed["tag:Env"], []string{"prod-*", "stage-*"}) {
		t.Fatalf("unexpected Filter.1 parse: %v", parsed)
	}
	if !slices.Equal(parsed["state"], []string{"available"}) {
		t.Fatalf("unexpected Filter.2 parse: %v", parsed)
	}
}

func TestEC2PaginationAcrossDescribeOperations(t *testing.T) {
	svc, _, _, _, caller := newTestEC2(t, nil)
	call := func(vals url.Values) string {
		rec := callEC2Region(svc, caller, "us-east-1", vals)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s failed: %d %s", vals.Get("Action"), rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	// Create 3 VPCs (non-overlapping CIDRs).
	var vpcIDs []string
	for i := 1; i <= 3; i++ {
		body := call(url.Values{"Action": {"CreateVpc"}, "CidrBlock": {fmt.Sprintf("10.%d.0.0/16", i)}})
		vpcIDs = append(vpcIDs, extractXMLTag(body, "vpcId"))
	}
	sort.Strings(vpcIDs)

	// Create 4 Subnets in first VPC.
	var subIDs []string
	for i := 1; i <= 4; i++ {
		body := call(url.Values{
			"Action":    {"CreateSubnet"},
			"VpcId":     {vpcIDs[0]},
			"CidrBlock": {fmt.Sprintf("10.1.%d.0/24", i)},
		})
		subIDs = append(subIDs, extractXMLTag(body, "subnetId"))
	}
	sort.Strings(subIDs)

	// Create 3 Instances.
	var instIDs []string
	for i := 0; i < 3; i++ {
		body := call(url.Values{"Action": {"RunInstances"}, "SubnetId": {subIDs[0]}})
		instIDs = append(instIDs, extractXMLTag(body, "instanceId"))
	}
	sort.Strings(instIDs)

	// Create 3 Volumes.
	var volIDs []string
	for i := 0; i < 3; i++ {
		body := call(url.Values{"Action": {"CreateVolume"}, "AvailabilityZone": {"us-east-1a"}, "Size": {"10"}})
		volIDs = append(volIDs, extractXMLTag(body, "volumeId"))
	}
	sort.Strings(volIDs)

	// Create 2 custom AMIs (+ 2 built-in = 4 total).
	var imgIDs []string
	for _, img := range BuiltInImages("us-east-1") {
		imgIDs = append(imgIDs, img.ID)
	}
	for i := 1; i <= 2; i++ {
		body := call(url.Values{"Action": {"CreateImage"}, "InstanceId": {instIDs[0]}, "Name": {fmt.Sprintf("app-ami-%d", i)}})
		imgIDs = append(imgIDs, extractXMLTag(body, "imageId"))
	}
	sort.Strings(imgIDs)

	// Create 3 NAT Gateways.
	var natIDs []string
	for i := 0; i < 3; i++ {
		body := call(url.Values{"Action": {"CreateNatGateway"}, "SubnetId": {subIDs[i]}})
		natIDs = append(natIDs, extractXMLTag(body, "natGatewayId"))
	}
	sort.Strings(natIDs)

	// Create 3 VPC Endpoints.
	var vpceIDs []string
	for i := 0; i < 3; i++ {
		body := call(url.Values{
			"Action":          {"CreateVpcEndpoint"},
			"VpcId":           {vpcIDs[0]},
			"ServiceName":     {fmt.Sprintf("com.amazonaws.us-east-1.s3")},
			"VpcEndpointType": {"Gateway"},
		})
		vpceIDs = append(vpceIDs, extractXMLTag(body, "vpcEndpointId"))
	}
	sort.Strings(vpceIDs)

	// Create 3 Launch Templates.
	var ltIDs []string
	for i := 1; i <= 3; i++ {
		body := call(url.Values{
			"Action":                          {"CreateLaunchTemplate"},
			"LaunchTemplateName":              {fmt.Sprintf("lt-%d", i)},
			"LaunchTemplateData.InstanceType": {"t3.micro"},
		})
		ltIDs = append(ltIDs, extractXMLTag(body, "launchTemplateId"))
	}
	sort.Strings(ltIDs)

	// Create 3 Transit Gateways.
	var tgwIDs []string
	for i := 1; i <= 3; i++ {
		body := call(url.Values{"Action": {"CreateTransitGateway"}, "Description": {fmt.Sprintf("tgw-%d", i)}})
		tgwIDs = append(tgwIDs, extractXMLTag(body, "transitGatewayId"))
	}
	sort.Strings(tgwIDs)

	checks := []struct {
		action string
		tag    string
		want   []string
		max    int
	}{
		{"DescribeVpcs", "vpcId", vpcIDs, 2},
		{"DescribeSubnets", "subnetId", subIDs, 2},
		{"DescribeInstances", "instanceId", instIDs, 2},
		{"DescribeVolumes", "volumeId", volIDs, 2},
		{"DescribeImages", "imageId", imgIDs, 2},
		{"DescribeNatGateways", "natGatewayId", natIDs, 2},
		{"DescribeVpcEndpoints", "vpcEndpointId", vpceIDs, 2},
		{"DescribeLaunchTemplates", "launchTemplateId", ltIDs, 2},
		{"DescribeTransitGateways", "transitGatewayId", tgwIDs, 2},
	}
	for _, tc := range checks {
		t.Run(tc.action, func(t *testing.T) {
			got := paginateAll(t, svc, "us-east-1", url.Values{"Action": {tc.action}}, tc.tag, tc.max, call)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("%s paginated = %v, want %v", tc.action, got, tc.want)
			}
			// Calling without MaxResults/NextToken returns all items with no nextToken.
			allBody := call(url.Values{"Action": {tc.action}})
			if strings.Contains(allBody, "<nextToken>") {
				t.Fatalf("%s without MaxResults must not emit <nextToken>", tc.action)
			}
			if allIDs := extractAllXMLTags(allBody, tc.tag); !slices.Equal(allIDs, tc.want) {
				t.Fatalf("%s unpaginated = %v, want %v", tc.action, allIDs, tc.want)
			}
		})
	}

	// Malformed / negative / out-of-range NextToken -> 400 InvalidNextToken.
	badTokens := []string{
		"not-base64!!!",
		base64.RawURLEncoding.EncodeToString([]byte("garbage")),
		base64.RawURLEncoding.EncodeToString([]byte("offset:-1")),
		base64.RawURLEncoding.EncodeToString([]byte("offset:99")),
	}
	for _, tok := range badTokens {
		rec := callEC2Region(svc, caller, "us-east-1", url.Values{
			"Action":    {"DescribeVpcs"},
			"NextToken": {tok},
		})
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "<Code>InvalidNextToken</Code>") {
			t.Fatalf("expected 400 InvalidNextToken for %q, got %d: %s", tok, rec.Code, rec.Body.String())
		}
	}

	// Non-positive MaxResults -> 400 InvalidParameterValue.
	for _, badMax := range []string{"0", "-3", "abc"} {
		rec := callEC2Region(svc, caller, "us-east-1", url.Values{
			"Action":     {"DescribeInstances"},
			"MaxResults": {badMax},
		})
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "<Code>InvalidParameterValue</Code>") {
			t.Fatalf("expected 400 InvalidParameterValue for MaxResults=%q, got %d: %s", badMax, rec.Code, rec.Body.String())
		}
	}
}

func TestEC2WildcardFiltersAndIDParams(t *testing.T) {
	svc, _, _, _, caller := newTestEC2(t, nil)
	call := func(vals url.Values) string {
		rec := callEC2Region(svc, caller, "us-east-1", vals)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s failed: %d %s", vals.Get("Action"), rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	vpcID := extractXMLTag(call(url.Values{
		"Action":                          {"CreateVpc"},
		"CidrBlock":                       {"10.10.0.0/16"},
		"TagSpecification.1.ResourceType": {"vpc"},
		"TagSpecification.1.Tag.1.Key":    {"Env"},
		"TagSpecification.1.Tag.1.Value":  {"prod-east"},
	}), "vpcId")
	subID := extractXMLTag(call(url.Values{
		"Action":    {"CreateSubnet"},
		"VpcId":     {vpcID},
		"CidrBlock": {"10.10.1.0/24"},
	}), "subnetId")

	// Wildcard name filter on DescribeImages: al2023-ami-*
	imgBody := call(url.Values{
		"Action":           {"DescribeImages"},
		"Filter.1.Name":    {"name"},
		"Filter.1.Value.1": {"al2023-ami-*"},
	})
	if ids := extractAllXMLTags(imgBody, "imageId"); !slices.Equal(ids, []string{"ami-arena-al2023"}) {
		t.Fatalf("DescribeImages wildcard al2023-ami-* got %v", ids)
	}

	// Wildcard group-name filter on DescribeSecurityGroups: web-?-sg
	sg1 := extractXMLTag(call(url.Values{
		"Action":                          {"CreateSecurityGroup"},
		"VpcId":                           {vpcID},
		"GroupName":                       {"web-1-sg"},
		"GroupDescription":                {"web tier"},
		"TagSpecification.1.ResourceType": {"security-group"},
		"TagSpecification.1.Tag.1.Key":    {"Env"},
		"TagSpecification.1.Tag.1.Value":  {"prod-web"},
	}), "groupId")
	sg2 := extractXMLTag(call(url.Values{
		"Action":                          {"CreateSecurityGroup"},
		"VpcId":                           {vpcID},
		"GroupName":                       {"web-12-sg"},
		"GroupDescription":                {"other tier"},
		"TagSpecification.1.ResourceType": {"security-group"},
		"TagSpecification.1.Tag.1.Key":    {"Owner"},
		"TagSpecification.1.Tag.1.Value":  {"staging-api"},
	}), "groupId")

	sgWild := call(url.Values{
		"Action":           {"DescribeSecurityGroups"},
		"Filter.1.Name":    {"group-name"},
		"Filter.1.Value.1": {"web-?-sg"},
	})
	if ids := extractAllXMLTags(sgWild, "groupId"); !slices.Equal(ids, []string{sg1}) {
		t.Fatalf("DescribeSecurityGroups web-?-sg got %v, want [%s]", ids, sg1)
	}

	// tag:Env wildcard, tag-key, tag-value
	if ids := extractAllXMLTags(call(url.Values{
		"Action":           {"DescribeSecurityGroups"},
		"Filter.1.Name":    {"tag:Env"},
		"Filter.1.Value.1": {"prod-*"},
	}), "groupId"); !slices.Equal(ids, []string{sg1}) {
		t.Fatalf("tag:Env wildcard got %v, want [%s]", ids, sg1)
	}
	if ids := extractAllXMLTags(call(url.Values{
		"Action":           {"DescribeSecurityGroups"},
		"Filter.1.Name":    {"tag-key"},
		"Filter.1.Value.1": {"Own*"},
	}), "groupId"); !slices.Equal(ids, []string{sg2}) {
		t.Fatalf("tag-key wildcard got %v, want [%s]", ids, sg2)
	}
	if ids := extractAllXMLTags(call(url.Values{
		"Action":           {"DescribeSecurityGroups"},
		"Filter.1.Name":    {"tag-value"},
		"Filter.1.Value.1": {"staging-*"},
	}), "groupId"); !slices.Equal(ids, []string{sg2}) {
		t.Fatalf("tag-value wildcard got %v, want [%s]", ids, sg2)
	}

	// InstanceId.N filtering
	i1 := extractXMLTag(call(url.Values{"Action": {"RunInstances"}, "SubnetId": {subID}}), "instanceId")
	_ = extractXMLTag(call(url.Values{"Action": {"RunInstances"}, "SubnetId": {subID}}), "instanceId")
	if ids := extractAllXMLTags(call(url.Values{"Action": {"DescribeInstances"}, "InstanceId.1": {i1}}), "instanceId"); !slices.Equal(ids, []string{i1}) {
		t.Fatalf("DescribeInstances InstanceId.1 got %v, want [%s]", ids, i1)
	}

	// NatGatewayId.N filtering
	n1 := extractXMLTag(call(url.Values{"Action": {"CreateNatGateway"}, "SubnetId": {subID}}), "natGatewayId")
	_ = extractXMLTag(call(url.Values{"Action": {"CreateNatGateway"}, "SubnetId": {subID}}), "natGatewayId")
	if ids := extractAllXMLTags(call(url.Values{"Action": {"DescribeNatGateways"}, "NatGatewayId.1": {n1}}), "natGatewayId"); !slices.Equal(ids, []string{n1}) {
		t.Fatalf("DescribeNatGateways NatGatewayId.1 got %v, want [%s]", ids, n1)
	}

	// VolumeId.N filtering
	v1 := extractXMLTag(call(url.Values{"Action": {"CreateVolume"}, "AvailabilityZone": {"us-east-1a"}, "Size": {"8"}}), "volumeId")
	_ = extractXMLTag(call(url.Values{"Action": {"CreateVolume"}, "AvailabilityZone": {"us-east-1a"}, "Size": {"16"}}), "volumeId")
	if ids := extractAllXMLTags(call(url.Values{"Action": {"DescribeVolumes"}, "VolumeId.1": {v1}}), "volumeId"); !slices.Equal(ids, []string{v1}) {
		t.Fatalf("DescribeVolumes VolumeId.1 got %v, want [%s]", ids, v1)
	}

	// SnapshotId.N filtering
	sn1 := extractXMLTag(call(url.Values{"Action": {"CreateSnapshot"}, "VolumeId": {v1}, "Description": {"alpha backup"}}), "snapshotId")
	_ = extractXMLTag(call(url.Values{"Action": {"CreateSnapshot"}, "VolumeId": {v1}, "Description": {"beta backup"}}), "snapshotId")
	if ids := extractAllXMLTags(call(url.Values{"Action": {"DescribeSnapshots"}, "SnapshotId.1": {sn1}}), "snapshotId"); !slices.Equal(ids, []string{sn1}) {
		t.Fatalf("DescribeSnapshots SnapshotId.1 got %v, want [%s]", ids, sn1)
	}
	if ids := extractAllXMLTags(call(url.Values{"Action": {"DescribeSnapshots"}, "Filter.1.Name": {"description"}, "Filter.1.Value.1": {"alpha*"}}), "snapshotId"); !slices.Equal(ids, []string{sn1}) {
		t.Fatalf("DescribeSnapshots description wildcard got %v, want [%s]", ids, sn1)
	}

	// VpcEndpointId.N filtering
	vpce1 := extractXMLTag(call(url.Values{"Action": {"CreateVpcEndpoint"}, "VpcId": {vpcID}, "ServiceName": {"com.amazonaws.us-east-1.s3"}, "VpcEndpointType": {"Gateway"}}), "vpcEndpointId")
	_ = extractXMLTag(call(url.Values{"Action": {"CreateVpcEndpoint"}, "VpcId": {vpcID}, "ServiceName": {"com.amazonaws.us-east-1.dynamodb"}, "VpcEndpointType": {"Gateway"}}), "vpcEndpointId")
	if ids := extractAllXMLTags(call(url.Values{"Action": {"DescribeVpcEndpoints"}, "VpcEndpointId.1": {vpce1}}), "vpcEndpointId"); !slices.Equal(ids, []string{vpce1}) {
		t.Fatalf("DescribeVpcEndpoints VpcEndpointId.1 got %v, want [%s]", ids, vpce1)
	}

	// VpcPeeringConnectionId.N filtering
	vpc2 := extractXMLTag(call(url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.20.0.0/16"}}), "vpcId")
	pcx1 := extractXMLTag(call(url.Values{"Action": {"CreateVpcPeeringConnection"}, "VpcId": {vpcID}, "PeerVpcId": {vpc2}}), "vpcPeeringConnectionId")
	_ = extractXMLTag(call(url.Values{"Action": {"CreateVpcPeeringConnection"}, "VpcId": {vpcID}, "PeerVpcId": {vpc2}}), "vpcPeeringConnectionId")
	if ids := extractAllXMLTags(call(url.Values{"Action": {"DescribeVpcPeeringConnections"}, "VpcPeeringConnectionId.1": {pcx1}}), "vpcPeeringConnectionId"); !slices.Equal(ids, []string{pcx1}) {
		t.Fatalf("DescribeVpcPeeringConnections VpcPeeringConnectionId.1 got %v, want [%s]", ids, pcx1)
	}
}

func TestAcceptVpcPeeringConnectionCrossRegion(t *testing.T) {
	svc, store, _, _, caller := newTestEC2(t, nil)

	vEast := extractXMLTag(callEC2Region(svc, caller, "us-east-1", url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.30.0.0/16"}}).Body.String(), "vpcId")
	vWest := extractXMLTag(callEC2Region(svc, caller, "eu-west-1", url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.31.0.0/16"}}).Body.String(), "vpcId")

	createRec := callEC2Region(svc, caller, "us-east-1", url.Values{
		"Action":    {"CreateVpcPeeringConnection"},
		"VpcId":     {vEast},
		"PeerVpcId": {vWest},
	})
	if createRec.Code != http.StatusOK {
		t.Fatalf("CreateVpcPeeringConnection failed: %d %s", createRec.Code, createRec.Body.String())
	}
	pcxID := extractXMLTag(createRec.Body.String(), "vpcPeeringConnectionId")

	// Accept from accepter region (eu-west-1) must persist status=active under pcx.Region (us-east-1).
	accRec := callEC2Region(svc, caller, "eu-west-1", url.Values{
		"Action":                 {"AcceptVpcPeeringConnection"},
		"VpcPeeringConnectionId": {pcxID},
	})
	if accRec.Code != http.StatusOK {
		t.Fatalf("AcceptVpcPeeringConnection cross-region failed: %d %s", accRec.Code, accRec.Body.String())
	}

	var stored VpcPeering
	ok, err := store.Get(t.Context(), caller.SessionID, "peering", pcxID, &stored)
	if err != nil || !ok {
		t.Fatalf("store.Get peering %s failed: ok=%v err=%v", pcxID, ok, err)
	}
	if stored.Status != "active" {
		t.Fatalf("expected stored peering status=active after cross-region accept, got %q", stored.Status)
	}
	if stored.Region != "us-east-1" {
		t.Fatalf("expected stored peering region=us-east-1, got %q", stored.Region)
	}
}

func TestDescribeAddressesWildcardExcludesUnassociatedEIPs(t *testing.T) {
	svc, _, _, _, caller := newTestEC2(t, nil)
	call := func(vals url.Values) string {
		rec := callEC2Region(svc, caller, "us-east-1", vals)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s failed: %d %s", vals.Get("Action"), rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	vpcID := extractXMLTag(call(url.Values{"Action": {"CreateVpc"}, "CidrBlock": {"10.40.0.0/16"}}), "vpcId")
	subID := extractXMLTag(call(url.Values{"Action": {"CreateSubnet"}, "VpcId": {vpcID}, "CidrBlock": {"10.40.1.0/24"}}), "subnetId")
	instID := extractXMLTag(call(url.Values{"Action": {"RunInstances"}, "SubnetId": {subID}}), "instanceId")

	eipUnassoc := extractXMLTag(call(url.Values{"Action": {"AllocateAddress"}}), "allocationId")
	eipAssoc := extractXMLTag(call(url.Values{"Action": {"AllocateAddress"}}), "allocationId")
	call(url.Values{"Action": {"AssociateAddress"}, "AllocationId": {eipAssoc}, "InstanceId": {instID}})

	// Wildcard instance-id=* must only match associated EIPs.
	byInst := extractAllXMLTags(call(url.Values{
		"Action":           {"DescribeAddresses"},
		"Filter.1.Name":    {"instance-id"},
		"Filter.1.Value.1": {"*"},
	}), "allocationId")
	if !slices.Equal(byInst, []string{eipAssoc}) {
		t.Fatalf("DescribeAddresses instance-id=* got %v, want [%s] (unassociated %s must be excluded)", byInst, eipAssoc, eipUnassoc)
	}

	// Wildcard association-id=* must only match associated EIPs.
	byAssoc := extractAllXMLTags(call(url.Values{
		"Action":           {"DescribeAddresses"},
		"Filter.1.Name":    {"association-id"},
		"Filter.1.Value.1": {"*"},
	}), "allocationId")
	if !slices.Equal(byAssoc, []string{eipAssoc}) {
		t.Fatalf("DescribeAddresses association-id=* got %v, want [%s] (unassociated %s must be excluded)", byAssoc, eipAssoc, eipUnassoc)
	}
}
