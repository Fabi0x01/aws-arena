package iot

import (
	"bufio"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func newTestIoT(t *testing.T) *Service {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "iot.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := NewService(store)
	svc.SetActiveSessionFunc(func() string { return "s1" })
	return svc
}

func callIoT(svc *Service, service, method, path, op, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rr := httptest.NewRecorder()
	p := &gateway.ParsedRequest{Service: service, Operation: op, Region: "us-east-1", RawBody: []byte(body)}
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}
	if !svc.HandleAWS(rr, req, p, caller) {
		rr.Code = http.StatusNotImplemented
	}
	return rr
}

func TestIoTCRUDBrokerShadowAndSQLRule(t *testing.T) {
	svc := newTestIoT(t)

	// Thing CRUD
	r := callIoT(svc, "iot", http.MethodPost, "/things/sensor-1", "CreateThing", `{"attributePayload":{"attributes":{"loc":"lab"}}}`)
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "sensor-1") {
		t.Fatalf("CreateThing failed: %d %s", r.Code, r.Body.String())
	}

	// Real X.509 Certificate
	cr := callIoT(svc, "iot", http.MethodPost, "/keys-and-certificate?setAsActive=true", "CreateKeysAndCertificate", `{}`)
	if cr.Code != http.StatusOK {
		t.Fatalf("CreateKeysAndCertificate failed: %d %s", cr.Code, cr.Body.String())
	}
	var certResp struct {
		CertificateID  string `json:"certificateId"`
		CertificatePem string `json:"certificatePem"`
	}
	_ = json.Unmarshal(cr.Body.Bytes(), &certResp)
	blk, _ := pem.Decode([]byte(certResp.CertificatePem))
	if blk == nil {
		t.Fatalf("invalid certificate PEM")
	}
	if _, err := x509.ParseCertificate(blk.Bytes); err != nil {
		t.Fatalf("failed to parse issued X.509 cert: %v", err)
	}

	// Policy CRUD
	if pr := callIoT(svc, "iot", http.MethodPost, "/policies/dev-pol", "CreatePolicy", `{"policyDocument":"{}"}`); pr.Code != http.StatusOK {
		t.Fatalf("CreatePolicy failed: %d", pr.Code)
	}

	// Shadow merge + delta + version increment
	s1 := callIoT(svc, "iotdata", http.MethodPost, "/things/sensor-1/shadow", "UpdateThingShadow", `{"state":{"desired":{"temp":30,"mode":"auto"},"reported":{"temp":22}}}`)
	if s1.Code != http.StatusOK {
		t.Fatalf("UpdateThingShadow failed: %d %s", s1.Code, s1.Body.String())
	}
	var sh ThingShadow
	_ = json.Unmarshal(s1.Body.Bytes(), &sh)
	if sh.Version != 1 || sh.State.Delta["temp"] != float64(30) || sh.State.Delta["mode"] != "auto" {
		t.Fatalf("unexpected shadow delta/version: %+v", sh)
	}

	// Topic rule with WHERE predicate
	var mu sync.Mutex
	var fired []string
	svc.SetActionHook(func(ruleName, topic string, _ map[string]any, payload []byte) {
		mu.Lock()
		fired = append(fired, ruleName+":"+topic+":"+string(payload))
		mu.Unlock()
	})
	tr := callIoT(svc, "iot", http.MethodPost, "/rules/high_temp", "CreateTopicRule",
		`{"sql":"SELECT temp, topic() AS t FROM 'sensors/+' WHERE temp > 25","actions":[{"republish":{"topic":"alerts/hot"}}]}`)
	if tr.Code != http.StatusOK {
		t.Fatalf("CreateTopicRule failed: %d %s", tr.Code, tr.Body.String())
	}

	// Start embedded MQTT 3.1.1 broker on ephemeral port
	addr, err := svc.Broker().Start("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start broker: %v", err)
	}
	defer svc.Broker().Close()

	// Connect real TCP MQTT client, subscribe, receive published message
	conn, err := net.DialTimeout("tcp", addr.String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial mqtt broker: %v", err)
	}
	defer conn.Close()
	br := bufio.NewReader(conn)

	// CONNECT (MQTT 3.1.1)
	var conBody []byte
	conBody = appendMQTTString(conBody, "MQTT")
	conBody = append(conBody, 0x04, 0x02, 0x00, 0x3C)
	conBody = appendMQTTString(conBody, "test-client")
	if err := writeRawPacket(conn, pktCONNECT<<4, conBody); err != nil {
		t.Fatal(err)
	}
	hdr, body, err := readPacket(br)
	if err != nil || hdr>>4 != pktCONNACK || len(body) != 2 || body[1] != 0 {
		t.Fatalf("bad CONNACK: hdr=%x body=%v err=%v", hdr, body, err)
	}

	// SUBSCRIBE sensors/+
	var subBody []byte
	var idBuf [2]byte
	binary.BigEndian.PutUint16(idBuf[:], 7)
	subBody = append(subBody, idBuf[:]...)
	subBody = appendMQTTString(subBody, "sensors/+")
	subBody = append(subBody, 0x00)
	if err := writeRawPacket(conn, (pktSUBSCRIBE<<4)|0x02, subBody); err != nil {
		t.Fatal(err)
	}
	if hdr, _, err := readPacket(br); err != nil || hdr>>4 != pktSUBACK {
		t.Fatalf("bad SUBACK: hdr=%x err=%v", hdr, err)
	}

	// Publish retained message via iotdata REST API -> should deliver to TCP client + fire rule
	pub := callIoT(svc, "iotdata", http.MethodPost, "/topics/sensors%2Froom1?retain=true", "Publish", `{"temp":31,"ok":true}`)
	if pub.Code != http.StatusOK {
		t.Fatalf("Publish failed: %d %s", pub.Code, pub.Body.String())
	}

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	hdr, pubBody, err := readPacket(br)
	if err != nil || hdr>>4 != pktPUBLISH {
		t.Fatalf("expected PUBLISH from broker: hdr=%x err=%v", hdr, err)
	}
	gotTopic, _, gotPayload, err := parsePublish(pubBody, (hdr>>1)&0x03)
	if err != nil || gotTopic != "sensors/room1" || !strings.Contains(string(gotPayload), "31") {
		t.Fatalf("unexpected received publish: topic=%q payload=%q err=%v", gotTopic, gotPayload, err)
	}

	// Verify retained list
	ret := callIoT(svc, "iotdata", http.MethodGet, "/retainedMessage", "ListRetainedMessages", "")
	if !strings.Contains(ret.Body.String(), "sensors/room1") {
		t.Fatalf("retained message missing: %s", ret.Body.String())
	}

	// Wait briefly for async rule callback
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(fired)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(fired) != 1 || !strings.Contains(fired[0], "high_temp:sensors/room1:") || !strings.Contains(fired[0], `"temp":31`) {
		t.Fatalf("expected SQL rule to fire once with projected payload, got %v", fired)
	}

	// Below-threshold message must not trigger rule
	callIoT(svc, "iotdata", http.MethodPost, "/topics/sensors%2Froom2", "Publish", `{"temp":18}`)
	time.Sleep(80 * time.Millisecond)
	if len(fired) != 1 {
		t.Fatalf("expected rule NOT to fire for temp=18, got %v", fired)
	}

	// MQTT Device Shadow reserved topic interception ($aws/things/sensor1/shadow/update -> /accepted & /delta)
	var shadowMsgs []string
	var sMu sync.Mutex
	// Subscribe TCP client to $aws/things/sensor1/shadow/#
	var subSh []byte
	binary.BigEndian.PutUint16(idBuf[:], 8)
	subSh = append(subSh, idBuf[:]...)
	subSh = appendMQTTString(subSh, "$aws/things/sensor1/shadow/#")
	subSh = append(subSh, 0x00)
	_ = writeRawPacket(conn, (pktSUBSCRIBE<<4)|0x02, subSh)
	// Drain any queued PUBLISH packets (e.g., sensors/room2) until SUBACK arrives.
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		shHdr, _, shErr := readPacket(br)
		if shErr != nil {
			t.Fatalf("expected SUBACK for shadow subscribe, got err=%v", shErr)
		}
		if shHdr>>4 == pktSUBACK {
			break
		}
	}

	svc.Broker().Publish("", "$aws/things/sensor1/shadow/update", []byte(`{"state":{"desired":{"temp":25},"reported":{"temp":20}}}`), 0, false)
	for i := 0; i < 4; i++ {
		_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		h2, b2, e2 := readPacket(br)
		if e2 != nil || h2>>4 != pktPUBLISH {
			break
		}
		tp, _, pl, _ := parsePublish(b2, (h2>>1)&0x03)
		sMu.Lock()
		shadowMsgs = append(shadowMsgs, tp+":"+string(pl))
		sMu.Unlock()
	}
	joinedSh := strings.Join(shadowMsgs, "|")
	if !strings.Contains(joinedSh, "/shadow/update/accepted") || !strings.Contains(joinedSh, "/shadow/update/delta") {
		t.Fatalf("expected shadow accepted + delta MQTT messages, got %q", joinedSh)
	}

	// AuthHook denial on CONNECT
	svc.Broker().SetAuthHook(func(clientID, action, topic string) bool {
		return clientID != "blocked-client"
	})
	c2, err := net.DialTimeout("tcp", addr.String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	var con2 []byte
	con2 = appendMQTTString(con2, "MQTT")
	con2 = append(con2, 0x04, 0x02, 0x00, 0x3C)
	con2 = appendMQTTString(con2, "blocked-client")
	_ = writeRawPacket(c2, pktCONNECT<<4, con2)
	h3, b3, err := readPacket(bufio.NewReader(c2))
	if err != nil || h3>>4 != pktCONNACK || len(b3) != 2 || b3[1] != 0x05 {
		t.Fatalf("expected CONNACK rc=5 (not authorized), got hdr=%x body=%v err=%v", h3, b3, err)
	}
}
