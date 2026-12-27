package iot

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	pktCONNECT     byte = 1
	pktCONNACK     byte = 2
	pktPUBLISH     byte = 3
	pktPUBACK      byte = 4
	pktSUBSCRIBE   byte = 8
	pktSUBACK      byte = 9
	pktUNSUBSCRIBE byte = 10
	pktUNSUBACK    byte = 11
	pktPINGREQ     byte = 12
	pktPINGRESP    byte = 13
	pktDISCONNECT  byte = 14
)

// RetainedMessage represents a retained MQTT message stored by the broker.
type RetainedMessage struct {
	Topic     string `json:"topic"`
	Payload   []byte `json:"payload"`
	QoS       byte   `json:"qos"`
	Timestamp int64  `json:"timestamp"`
}

// LiveMessage is pushed over WebSocket subscribers on /ws/iot/mqtt.
type LiveMessage struct {
	Topic     string `json:"topic"`
	Payload   string `json:"payload"`
	QoS       int    `json:"qos"`
	Retained  bool   `json:"retained"`
	Timestamp string `json:"timestamp"`
}

type mqttClient struct {
	id     string
	sid    string
	conn   net.Conn
	wmu    sync.Mutex
	subs   map[string]byte
	subsMu sync.RWMutex
	closed bool
}

func (c *mqttClient) writePacket(header byte, body []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.closed {
		return errors.New("client closed")
	}
	var buf []byte
	buf = append(buf, header)
	buf = appendRemainingLength(buf, len(body))
	buf = append(buf, body...)
	_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := c.conn.Write(buf)
	return err
}

func (c *mqttClient) matches(topic string) (bool, byte) {
	c.subsMu.RLock()
	defer c.subsMu.RUnlock()
	var matched bool
	var maxQoS byte
	for filter, qos := range c.subs {
		if TopicMatches(filter, topic) {
			matched = true
			if qos > maxQoS {
				maxQoS = qos
			}
		}
	}
	return matched, maxQoS
}

type wsSubscriber struct {
	sid    string
	ch     chan LiveMessage
	mu     sync.RWMutex
	topics map[string]bool
}

func (w *wsSubscriber) matches(topic string) bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	for f := range w.topics {
		if TopicMatches(f, topic) {
			return true
		}
	}
	return false
}

// Broker is a pure-Go embedded MQTT 3.1.1 broker with WebSocket live subscription support.
type Broker struct {
	mu       sync.RWMutex
	ln       net.Listener
	clients  map[*mqttClient]struct{}
	wsSubs   map[*wsSubscriber]struct{}
	retained map[string]map[string]RetainedMessage // sessionID -> topic -> msg
	shadows  map[string]map[string]map[string]any  // sessionID -> thingName -> shadowDoc
	closed   bool
	wg       sync.WaitGroup

	defaultSessionFn func() string
	onPublish        func(sid, topic string, payload []byte, qos byte, retain bool)
	authHook         func(clientID, action, topic string) bool
}

func NewBroker() *Broker {
	return &Broker{
		clients:  make(map[*mqttClient]struct{}),
		wsSubs:   make(map[*wsSubscriber]struct{}),
		retained: make(map[string]map[string]RetainedMessage),
		shadows:  make(map[string]map[string]map[string]any),
	}
}

// SetAuthHook registers an optional authorization callback evaluated on CONNECT, PUBLISH, and SUBSCRIBE.
func (b *Broker) SetAuthHook(fn func(clientID, action, topic string) bool) {
	b.mu.Lock()
	b.authHook = fn
	b.mu.Unlock()
}

// StartTLS opens a TLS (mTLS :8883) listener for MQTT 3.1.1 clients.
func (b *Broker) StartTLS(addr string, tlsCfg *tls.Config) (net.Addr, error) {
	ln, err := tls.Listen("tcp", addr, tlsCfg)
	if err != nil {
		return nil, err
	}
	b.wg.Add(1)
	go b.acceptLoop(ln)
	return ln.Addr(), nil
}

func (b *Broker) SetDefaultSessionFunc(fn func() string) {
	b.mu.Lock()
	b.defaultSessionFn = fn
	b.mu.Unlock()
}

func (b *Broker) SetOnPublish(fn func(sid, topic string, payload []byte, qos byte, retain bool)) {
	b.mu.Lock()
	b.onPublish = fn
	b.mu.Unlock()
}

func (b *Broker) defaultSession() string {
	b.mu.RLock()
	fn := b.defaultSessionFn
	b.mu.RUnlock()
	if fn != nil {
		if s := strings.TrimSpace(fn()); s != "" {
			return s
		}
	}
	return "default"
}

// Start opens a TCP listener on addr (e.g. ":1883" or "127.0.0.1:0") and accepts MQTT 3.1.1 clients.
func (b *Broker) Start(addr string) (net.Addr, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.ln = ln
	b.closed = false
	b.mu.Unlock()
	b.wg.Add(1)
	go b.acceptLoop(ln)
	return ln.Addr(), nil
}

// Addr returns the listening address if started.
func (b *Broker) Addr() net.Addr {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.ln == nil {
		return nil
	}
	return b.ln.Addr()
}

// Close shuts down the listener and disconnects all active MQTT clients.
func (b *Broker) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	ln := b.ln
	b.ln = nil
	for c := range b.clients {
		c.wmu.Lock()
		c.closed = true
		c.wmu.Unlock()
		_ = c.conn.Close()
	}
	b.clients = make(map[*mqttClient]struct{})
	b.mu.Unlock()
	var err error
	if ln != nil {
		err = ln.Close()
	}
	b.wg.Wait()
	return err
}

func (b *Broker) ClearSession(sid string) {
	b.mu.Lock()
	delete(b.retained, sid)
	b.mu.Unlock()
}

func (b *Broker) ListRetained(sid string) []RetainedMessage {
	b.mu.RLock()
	defer b.mu.RUnlock()
	m := b.retained[sid]
	out := make([]RetainedMessage, 0, len(m))
	for _, rm := range m {
		cp := rm
		cp.Payload = append([]byte(nil), rm.Payload...)
		out = append(out, cp)
	}
	return out
}

func (b *Broker) GetRetained(sid, topic string) (RetainedMessage, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	m := b.retained[sid]
	if m == nil {
		return RetainedMessage{}, false
	}
	rm, ok := m[topic]
	if !ok {
		return RetainedMessage{}, false
	}
	rm.Payload = append([]byte(nil), rm.Payload...)
	return rm, true
}

// Publish stores retained messages (when retain=true), fans out to matching MQTT TCP clients
// and WebSocket subscribers, and invokes the topic-rules callback.
func (b *Broker) Publish(sid, topic string, payload []byte, qos byte, retain bool) {
	b.publishInternal(sid, topic, payload, qos, retain, true)
}

func (b *Broker) publishInternal(sid, topic string, payload []byte, qos byte, retain, triggerRules bool) {
	if sid == "" {
		sid = b.defaultSession()
	}
	now := time.Now().UTC()
	var (
		mqttTargets []struct {
			c   *mqttClient
			qos byte
		}
		wsTargets []*wsSubscriber
		onPub     func(sid, topic string, payload []byte, qos byte, retain bool)
	)
	b.mu.Lock()
	if retain {
		if b.retained[sid] == nil {
			b.retained[sid] = make(map[string]RetainedMessage)
		}
		if len(payload) == 0 {
			delete(b.retained[sid], topic)
		} else {
			b.retained[sid][topic] = RetainedMessage{
				Topic:     topic,
				Payload:   append([]byte(nil), payload...),
				QoS:       qos,
				Timestamp: now.UnixMilli(),
			}
		}
	}
	for c := range b.clients {
		if c.sid != sid {
			continue
		}
		if ok, subQoS := c.matches(topic); ok {
			effQoS := qos
			if subQoS < effQoS {
				effQoS = subQoS
			}
			mqttTargets = append(mqttTargets, struct {
				c   *mqttClient
				qos byte
			}{c: c, qos: effQoS})
		}
	}
	for sub := range b.wsSubs {
		if sub.sid == sid && sub.matches(topic) {
			wsTargets = append(wsTargets, sub)
		}
	}
	if triggerRules {
		onPub = b.onPublish
	}
	b.mu.Unlock()

	if triggerRules && strings.HasPrefix(topic, "$aws/things/") {
		b.handleShadowMQTT(sid, topic, payload)
	}

	for _, t := range mqttTargets {
		_ = sendPublishPacket(t.c, topic, payload, t.qos, false, 1)
	}
	live := LiveMessage{
		Topic:     topic,
		Payload:   string(payload),
		QoS:       int(qos),
		Retained:  retain,
		Timestamp: now.Format(time.RFC3339Nano),
	}
	for _, sub := range wsTargets {
		select {
		case sub.ch <- live:
		default:
		}
	}
	if onPub != nil {
		go onPub(sid, topic, append([]byte(nil), payload...), qos, retain)
	}
}

// ServeWS handles live WebSocket MQTT testing at /ws/iot/mqtt.
func (b *Broker) ServeWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	sid := strings.TrimSpace(r.URL.Query().Get("session"))
	if sid == "" {
		sid = b.defaultSession()
	}

	sub := &wsSubscriber{
		sid:    sid,
		ch:     make(chan LiveMessage, 64),
		topics: make(map[string]bool),
	}
	b.mu.Lock()
	b.wsSubs[sub] = struct{}{}
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.wsSubs, sub)
		b.mu.Unlock()
	}()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case msg := <-sub.ch:
				data, err := json.Marshal(msg)
				if err != nil {
					continue
				}
				wctx, wcancel := context.WithTimeout(ctx, 5*time.Second)
				err = conn.Write(wctx, websocket.MessageText, data)
				wcancel()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var cmd struct {
			Action  string `json:"action"`
			Topic   string `json:"topic"`
			Payload string `json:"payload"`
			Retain  bool   `json:"retain"`
			QoS     int    `json:"qos"`
		}
		if json.Unmarshal(data, &cmd) != nil {
			continue
		}
		switch strings.ToLower(cmd.Action) {
		case "subscribe":
			filter := strings.TrimSpace(cmd.Topic)
			if filter == "" {
				continue
			}
			sub.mu.Lock()
			sub.topics[filter] = true
			sub.mu.Unlock()
			for _, rm := range b.ListRetained(sid) {
				if TopicMatches(filter, rm.Topic) {
					select {
					case sub.ch <- LiveMessage{
						Topic:     rm.Topic,
						Payload:   string(rm.Payload),
						QoS:       int(rm.QoS),
						Retained:  true,
						Timestamp: time.UnixMilli(rm.Timestamp).UTC().Format(time.RFC3339Nano),
					}:
					default:
					}
				}
			}
		case "unsubscribe":
			sub.mu.Lock()
			delete(sub.topics, strings.TrimSpace(cmd.Topic))
			sub.mu.Unlock()
		case "publish":
			t := strings.TrimSpace(cmd.Topic)
			if t == "" {
				continue
			}
			b.Publish(sid, t, []byte(cmd.Payload), byte(cmd.QoS&1), cmd.Retain)
		}
	}
}

func (b *Broker) acceptLoop(ln net.Listener) {
	defer b.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		b.wg.Add(1)
		go func(c net.Conn) {
			defer b.wg.Done()
			b.handleConn(c)
		}(conn)
	}
}

func (b *Broker) handleConn(conn net.Conn) {
	defer conn.Close()
	br := bufio.NewReader(conn)

	hdr, body, err := readPacket(br)
	if err != nil || hdr>>4 != pktCONNECT {
		return
	}
	clientID, err := parseConnectClientID(body)
	if err != nil {
		// Return CONNACK: unacceptable protocol / malformed
		_ = writeRawPacket(conn, pktCONNACK<<4, []byte{0x00, 0x02})
		return
	}
	b.mu.RLock()
	ah := b.authHook
	b.mu.RUnlock()
	if ah != nil && !ah(clientID, "iot:Connect", "") {
		// Return CONNACK: not authorized (5)
		_ = writeRawPacket(conn, pktCONNACK<<4, []byte{0x00, 0x05})
		return
	}

	c := &mqttClient{
		id:   clientID,
		sid:  b.defaultSession(),
		conn: conn,
		subs: make(map[string]byte),
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.clients[c] = struct{}{}
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		delete(b.clients, c)
		b.mu.Unlock()
		c.wmu.Lock()
		c.closed = true
		c.wmu.Unlock()
	}()

	// CONNACK: session present=0, return code=0 (accepted)
	if err := c.writePacket(pktCONNACK<<4, []byte{0x00, 0x00}); err != nil {
		return
	}

	var nextPktID uint16 = 1
	for {
		hdr, body, err := readPacket(br)
		if err != nil {
			return
		}
		pktType := hdr >> 4
		flags := hdr & 0x0F

		switch pktType {
		case pktPUBLISH:
			qos := (flags >> 1) & 0x03
			retain := (flags & 0x01) != 0
			topic, pktID, payload, err := parsePublish(body, qos)
			if err != nil {
				return
			}
			if qos == 1 {
				ack := make([]byte, 2)
				binary.BigEndian.PutUint16(ack, pktID)
				_ = c.writePacket(pktPUBACK<<4, ack)
			}
			b.mu.RLock()
			ah := b.authHook
			b.mu.RUnlock()
			if ah != nil && !ah(c.id, "iot:Publish", topic) {
				continue
			}
			b.Publish(c.sid, topic, payload, qos, retain)

		case pktPUBACK:
			// acknowledged

		case pktSUBSCRIBE:
			if len(body) < 2 {
				return
			}
			pktID := binary.BigEndian.Uint16(body[:2])
			pos := 2
			var codes []byte
			var filters []struct {
				filter string
				qos    byte
			}
			for pos < len(body) {
				f, n, err := readMQTTString(body[pos:])
				if err != nil {
					return
				}
				pos += n
				if pos >= len(body) {
					return
				}
				reqQoS := body[pos] & 0x03
				if reqQoS > 1 {
					reqQoS = 1
				}
				pos++
				c.subsMu.Lock()
				c.subs[f] = reqQoS
				c.subsMu.Unlock()
				codes = append(codes, reqQoS)
				filters = append(filters, struct {
					filter string
					qos    byte
				}{filter: f, qos: reqQoS})
			}
			suback := make([]byte, 2+len(codes))
			binary.BigEndian.PutUint16(suback[:2], pktID)
			copy(suback[2:], codes)
			if err := c.writePacket(pktSUBACK<<4, suback); err != nil {
				return
			}
			// Deliver matching retained messages immediately.
			retained := b.ListRetained(c.sid)
			for _, f := range filters {
				for _, rm := range retained {
					if TopicMatches(f.filter, rm.Topic) {
						effQoS := rm.QoS
						if f.qos < effQoS {
							effQoS = f.qos
						}
						_ = sendPublishPacket(c, rm.Topic, rm.Payload, effQoS, true, nextPktID)
						nextPktID++
					}
				}
			}

		case pktUNSUBSCRIBE:
			if len(body) < 2 {
				return
			}
			pktID := binary.BigEndian.Uint16(body[:2])
			pos := 2
			for pos < len(body) {
				f, n, err := readMQTTString(body[pos:])
				if err != nil {
					return
				}
				pos += n
				c.subsMu.Lock()
				delete(c.subs, f)
				c.subsMu.Unlock()
			}
			ack := make([]byte, 2)
			binary.BigEndian.PutUint16(ack, pktID)
			if err := c.writePacket(pktUNSUBACK<<4, ack); err != nil {
				return
			}

		case pktPINGREQ:
			if err := c.writePacket(pktPINGRESP<<4, nil); err != nil {
				return
			}

		case pktDISCONNECT:
			return
		}
	}
}

func sendPublishPacket(c *mqttClient, topic string, payload []byte, qos byte, retain bool, pktID uint16) error {
	hdr := pktPUBLISH << 4
	if qos > 0 {
		hdr |= (qos & 0x03) << 1
	}
	if retain {
		hdr |= 0x01
	}
	var body []byte
	body = appendMQTTString(body, topic)
	if qos > 0 {
		var idBuf [2]byte
		binary.BigEndian.PutUint16(idBuf[:], pktID)
		body = append(body, idBuf[:]...)
	}
	body = append(body, payload...)
	return c.writePacket(hdr, body)
}

func readPacket(r *bufio.Reader) (byte, []byte, error) {
	hdr, err := r.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	remLen, err := readRemainingLength(r)
	if err != nil {
		return 0, nil, err
	}
	if remLen > 16<<20 {
		return 0, nil, fmt.Errorf("mqtt packet too large: %d", remLen)
	}
	body := make([]byte, remLen)
	if remLen > 0 {
		if _, err := io.ReadFull(r, body); err != nil {
			return 0, nil, err
		}
	}
	return hdr, body, nil
}

func readRemainingLength(r *bufio.Reader) (int, error) {
	multiplier := 1
	value := 0
	for i := 0; i < 4; i++ {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		value += int(b&0x7F) * multiplier
		if b&0x80 == 0 {
			return value, nil
		}
		multiplier *= 128
	}
	return 0, errors.New("malformed remaining length")
}

func appendRemainingLength(dst []byte, length int) []byte {
	for {
		enc := byte(length % 128)
		length /= 128
		if length > 0 {
			enc |= 0x80
		}
		dst = append(dst, enc)
		if length == 0 {
			break
		}
	}
	return dst
}

func writeRawPacket(conn net.Conn, hdr byte, body []byte) error {
	var buf []byte
	buf = append(buf, hdr)
	buf = appendRemainingLength(buf, len(body))
	buf = append(buf, body...)
	_, err := conn.Write(buf)
	return err
}

func readMQTTString(b []byte) (string, int, error) {
	if len(b) < 2 {
		return "", 0, io.ErrUnexpectedEOF
	}
	n := int(binary.BigEndian.Uint16(b[:2]))
	if len(b) < 2+n {
		return "", 0, io.ErrUnexpectedEOF
	}
	return string(b[2 : 2+n]), 2 + n, nil
}

func appendMQTTString(dst []byte, s string) []byte {
	var lb [2]byte
	binary.BigEndian.PutUint16(lb[:], uint16(len(s)))
	dst = append(dst, lb[:]...)
	return append(dst, s...)
}

func parseConnectClientID(body []byte) (string, error) {
	proto, n, err := readMQTTString(body)
	if err != nil {
		return "", err
	}
	if proto != "MQTT" && proto != "MQIsdp" {
		return "", fmt.Errorf("unsupported protocol: %s", proto)
	}
	pos := n + 4 // level (1) + flags (1) + keepalive (2)
	if pos > len(body) {
		return "", io.ErrUnexpectedEOF
	}
	if pos == len(body) {
		return "anon", nil
	}
	cid, _, err := readMQTTString(body[pos:])
	if err != nil {
		return "", err
	}
	if cid == "" {
		cid = fmt.Sprintf("client-%d", time.Now().UnixNano())
	}
	return cid, nil
}

func parsePublish(body []byte, qos byte) (topic string, pktID uint16, payload []byte, err error) {
	topic, n, err := readMQTTString(body)
	if err != nil {
		return "", 0, nil, err
	}
	pos := n
	if qos > 0 {
		if len(body) < pos+2 {
			return "", 0, nil, io.ErrUnexpectedEOF
		}
		pktID = binary.BigEndian.Uint16(body[pos : pos+2])
		pos += 2
	}
	return topic, pktID, append([]byte(nil), body[pos:]...), nil
}

// TopicMatches evaluates standard MQTT topic filter matching supporting '+' and '#' wildcards.
func TopicMatches(filter, topic string) bool {
	if filter == "#" {
		return true
	}
	fParts := strings.Split(filter, "/")
	tParts := strings.Split(topic, "/")
	for i := 0; i < len(fParts); i++ {
		if fParts[i] == "#" {
			return true
		}
		if i >= len(tParts) {
			return false
		}
		if fParts[i] != "+" && fParts[i] != tParts[i] {
			return false
		}
	}
	return len(fParts) == len(tParts)
}

func (b *Broker) handleShadowMQTT(sid, topic string, payload []byte) {
	// Format: $aws/things/<thing>/shadow/(update|get|delete)
	parts := strings.Split(topic, "/")
	if len(parts) != 5 || parts[0] != "$aws" || parts[1] != "things" || parts[3] != "shadow" {
		return
	}
	thing := parts[2]
	op := parts[4]
	if op != "update" && op != "get" && op != "delete" {
		return
	}
	base := fmt.Sprintf("$aws/things/%s/shadow/%s", thing, op)

	b.mu.Lock()
	if b.shadows == nil {
		b.shadows = make(map[string]map[string]map[string]any)
	}
	if b.shadows[sid] == nil {
		b.shadows[sid] = make(map[string]map[string]any)
	}
	switch op {
	case "get":
		doc := b.shadows[sid][thing]
		if doc == nil {
			doc = map[string]any{"state": map[string]any{}}
		}
		out, _ := json.Marshal(doc)
		b.mu.Unlock()
		b.publishInternal(sid, base+"/accepted", out, 0, false, false)
	case "delete":
		delete(b.shadows[sid], thing)
		b.mu.Unlock()
		b.publishInternal(sid, base+"/accepted", []byte(`{"timestamp":0}`), 0, false, false)
	case "update":
		var req map[string]any
		if json.Unmarshal(payload, &req) != nil {
			b.mu.Unlock()
			b.publishInternal(sid, base+"/rejected", []byte(`{"code":400,"message":"Invalid JSON"}`), 0, false, false)
			return
		}
		doc := b.shadows[sid][thing]
		if doc == nil {
			doc = map[string]any{"state": map[string]any{"reported": map[string]any{}, "desired": map[string]any{}}, "version": 0}
		}
		stateMap, _ := doc["state"].(map[string]any)
		if stateMap == nil {
			stateMap = map[string]any{}
		}
		if reqState, ok := req["state"].(map[string]any); ok {
			for _, sec := range []string{"reported", "desired"} {
				if inSec, ok := reqState[sec].(map[string]any); ok {
					curSec, _ := stateMap[sec].(map[string]any)
					if curSec == nil {
						curSec = map[string]any{}
					}
					for k, v := range inSec {
						curSec[k] = v
					}
					stateMap[sec] = curSec
				}
			}
		}
		ver, _ := doc["version"].(int)
		doc["state"] = stateMap
		doc["version"] = ver + 1
		doc["timestamp"] = time.Now().UTC().Unix()
		b.shadows[sid][thing] = doc
		// Compute delta where desired != reported
		delta := map[string]any{}
		repMap, _ := stateMap["reported"].(map[string]any)
		desMap, _ := stateMap["desired"].(map[string]any)
		for k, dv := range desMap {
			if rv, exists := repMap[k]; !exists || fmt.Sprint(rv) != fmt.Sprint(dv) {
				delta[k] = dv
			}
		}
		accepted, _ := json.Marshal(doc)
		deltaBytes, _ := json.Marshal(map[string]any{"version": doc["version"], "state": delta})
		b.mu.Unlock()
		b.publishInternal(sid, base+"/accepted", accepted, 0, false, false)
		if len(delta) > 0 {
			b.publishInternal(sid, base+"/delta", deltaBytes, 0, false, false)
		}
	}
}
