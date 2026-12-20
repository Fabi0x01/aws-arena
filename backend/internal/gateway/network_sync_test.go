package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNetworkSyncTranslatesArenaEC2IDsBidirectionally(t *testing.T) {
	var createVPCCount, createSubCount, createSGCount atomic.Int32
	var seenClusterBodies []string

	emu := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/api/v2/clusters" {
			seenClusterBodies = append(seenClusterBodies, string(raw))
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ClusterArn":"arn:aws:kafka:us-east-1:000000000000:cluster/c1","SubnetIds":["subnet-emu2"],"SecurityGroupIds":["sg-emu3"]}`)
			return
		}
		vals, _ := url.ParseQuery(string(raw))
		w.Header().Set("Content-Type", "text/xml")
		switch vals.Get("Action") {
		case "CreateVpc":
			createVPCCount.Add(1)
			_, _ = io.WriteString(w, `<CreateVpcResponse><vpc><vpcId>vpc-emu1</vpcId></vpc></CreateVpcResponse>`)
		case "CreateSubnet":
			createSubCount.Add(1)
			if vals.Get("VpcId") != "vpc-emu1" {
				t.Errorf("CreateSubnet expected VpcId=vpc-emu1, got %q", vals.Get("VpcId"))
			}
			_, _ = io.WriteString(w, `<CreateSubnetResponse><subnet><subnetId>subnet-emu2</subnetId></subnet></CreateSubnetResponse>`)
		case "CreateSecurityGroup":
			createSGCount.Add(1)
			if vals.Get("VpcId") != "vpc-emu1" {
				t.Errorf("CreateSecurityGroup expected VpcId=vpc-emu1, got %q", vals.Get("VpcId"))
			}
			_, _ = io.WriteString(w, `<CreateSecurityGroupResponse><groupId>sg-emu3</groupId></CreateSecurityGroupResponse>`)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer emu.Close()

	gw, st, sess, _, _, _ := setupTestGateway(t)
	inst, ok := gw.emu.Get(sess.ID, "111111111111", "us-east-1")
	if !ok {
		t.Fatalf("expected emulator instance registered for session %s", sess.ID)
	}
	inst.BaseURL = emu.URL
	inst.CAPEM = nil

	ctx := context.Background()
	now := "2026-12-20T00:00:00Z"
	vpcJSON, _ := json.Marshal(map[string]any{"id": "vpc-aaaa1111", "cidr_block": "10.77.0.0/16"})
	subJSON, _ := json.Marshal(map[string]any{"id": "subnet-bbbb2222", "vpc_id": "vpc-aaaa1111", "cidr_block": "10.77.1.0/24", "availability_zone": "us-east-1a"})
	sgJSON, _ := json.Marshal(map[string]any{"id": "sg-cccc3333", "vpc_id": "vpc-aaaa1111", "name": "msk-sg", "description": "msk"})
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, 'us-east-1', 'vpc', 'vpc-aaaa1111', ?, ?)`, sess.ID, sess.AccountID, string(vpcJSON), now)
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, 'us-east-1', 'subnet', 'subnet-bbbb2222', ?, ?)`, sess.ID, sess.AccountID, string(subJSON), now)
	_, _ = st.WriteDB().ExecContext(ctx, `INSERT INTO ec2_resources (session_id, account_id, region, kind, id, data_json, updated_at) VALUES (?, ?, 'us-east-1', 'sg', 'sg-cccc3333', ?, ?)`, sess.ID, sess.AccountID, string(sgJSON), now)

	payload := []byte(`{"ClusterName":"m20-msk","Serverless":{"VpcConfigs":[{"SubnetIds":["subnet-bbbb2222"],"SecurityGroupIds":["sg-cccc3333"]}]}}`)
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v2/clusters", strings.NewReader(string(payload)))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		gw.proxyToEmulator(rec, req, &ParsedRequest{Service: "kafka", Operation: "CreateClusterV2", Region: "us-east-1", RawBody: payload}, sess.ID, sess.AccountID, payload, false)
		if rec.Code != http.StatusOK {
			t.Fatalf("call %d expected 200, got %d: %s", i, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "subnet-bbbb2222") || !strings.Contains(rec.Body.String(), "sg-cccc3333") {
			t.Fatalf("call %d expected Arena IDs restored in response, got: %s", i, rec.Body.String())
		}
	}

	if createVPCCount.Load() != 1 || createSubCount.Load() != 1 || createSGCount.Load() != 1 {
		t.Fatalf("expected exactly 1 CreateVpc/CreateSubnet/CreateSecurityGroup call (cached on 2nd request), got vpc=%d sub=%d sg=%d",
			createVPCCount.Load(), createSubCount.Load(), createSGCount.Load())
	}
	for i, b := range seenClusterBodies {
		if !strings.Contains(b, "subnet-emu2") || !strings.Contains(b, "sg-emu3") {
			t.Fatalf("call %d emulator should receive mapped IDs, got: %s", i, b)
		}
	}
}
