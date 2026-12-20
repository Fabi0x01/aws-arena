package gateway

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const emulatorDefaultAccount = "000000000000"

type Config struct {
	TrustInternalVPCE bool
}

type ServiceHandler interface {
	HandleAWS(w http.ResponseWriter, r *http.Request, parsed *ParsedRequest, caller *sts.CallerIdentity) bool
}

type Gateway struct {
	cfg        Config
	sm         *arena.SessionManager
	stsSvc     *sts.Service
	iamSvc     *iam.Service
	iamStore   *iam.Store
	eval       *iam.Evaluator
	emu              *emulator.Manager
	store            *db.Store
	vpceLookup       func(vpceID string) *iam.PolicyDoc
	scpLookup        func(ctx context.Context, sessionID, accountID string) (mgmtAcct string, levels [][]iam.PolicyDoc, err error)
	accountValidator func(ctx context.Context, sessionID, accountID string) bool
	postResponseHook  func(sessID, acctID, region, service, op string, r *http.Request, reqBody []byte, status int)
	responseTransform func(ctx context.Context, p *ParsedRequest, sid, accountID string, statusCode int, body []byte) []byte

	mu       sync.RWMutex
	handlers map[string]ServiceHandler

	clientMu sync.RWMutex
	clients  map[string]*http.Client
}

func New(cfg Config, sm *arena.SessionManager, stsSvc *sts.Service, iamSvc *iam.Service, iamStore *iam.Store, eval *iam.Evaluator, emu *emulator.Manager, store *db.Store, extra map[string]ServiceHandler) *Gateway {
	h := make(map[string]ServiceHandler)
	for k, v := range extra {
		h[strings.ToLower(k)] = v
	}
	return &Gateway{
		cfg:      cfg,
		sm:       sm,
		stsSvc:   stsSvc,
		iamSvc:   iamSvc,
		iamStore: iamStore,
		eval:     eval,
		emu:      emu,
		store:    store,
		handlers: h,
		clients:  make(map[string]*http.Client),
	}
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (sw *statusWriter) WriteHeader(code int) {
	sw.code = code
	sw.ResponseWriter.WriteHeader(code)
}

// SetResponseTransform registers a hook that can transform emulator responses (e.g. ACM DNS validation overlay).
func (g *Gateway) SetResponseTransform(fn func(ctx context.Context, p *ParsedRequest, sid, accountID string, statusCode int, body []byte) []byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.responseTransform = fn
}

func (g *Gateway) emulatorClient(containerID string, caPEM []byte) *http.Client {
	g.clientMu.RLock()
	c, ok := g.clients[containerID]
	g.clientMu.RUnlock()
	if ok {
		return c
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	c = &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    pool,
				ServerName: "localhost",
				MinVersion: tls.VersionTLS12,
			},
		},
	}
	g.clientMu.Lock()
	if g.clients == nil {
		g.clients = map[string]*http.Client{}
	}
	g.clients[containerID] = c
	g.clientMu.Unlock()
	return c
}

func (g *Gateway) RegisterService(service string, h ServiceHandler) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.handlers[strings.ToLower(service)] = h
}

func (g *Gateway) ResetClients() {
	g.clientMu.Lock()
	defer g.clientMu.Unlock()
	for id, c := range g.clients {
		c.CloseIdleConnections()
		delete(g.clients, id)
	}
}

func (g *Gateway) SetVPCEPolicyLookup(fn func(vpceID string) *iam.PolicyDoc) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.vpceLookup = fn
}

func (g *Gateway) SetSCPLookup(fn func(ctx context.Context, sessionID, accountID string) (mgmtAcct string, levels [][]iam.PolicyDoc, err error)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.scpLookup = fn
}

func (g *Gateway) SetAccountValidator(fn func(ctx context.Context, sessionID, accountID string) bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.accountValidator = fn
}

func (g *Gateway) SetPostResponseHook(fn func(sessID, acctID, region, service, op string, r *http.Request, reqBody []byte, status int)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.postResponseHook = fn
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body []byte
	if r.Body != nil {
		var err error
		body, err = io.ReadAll(r.Body)
		if err != nil {
			writeProtocolError(w, "query", http.StatusBadRequest, "InvalidRequest", "failed reading request body")
			return
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(body))

	// In real AWS, sts:AssumeRoleWithWebIdentity is unsigned (authenticated by the OIDC JWT).
	if r.Header.Get("Authorization") == "" && r.URL.Query().Get("X-Amz-Signature") == "" {
		vals, qErr := url.ParseQuery(string(body))
		action := r.URL.Query().Get("Action")
		if qErr == nil && vals.Get("Action") != "" {
			action = vals.Get("Action")
		}
		if action == "AssumeRoleWithWebIdentity" {
			sess := g.sm.Active()
			if sess == nil || sess.Status != arena.StatusReady {
				writeProtocolError(w, "query", http.StatusServiceUnavailable, "SessionUnavailable", "no active AWS Arena session")
				return
			}
			auditAcct := sess.AccountID
			roleARN := r.URL.Query().Get("RoleArn")
			if qErr == nil && vals.Get("RoleArn") != "" {
				roleARN = vals.Get("RoleArn")
			}
			if parts := strings.Split(roleARN, ":"); len(parts) >= 5 && parts[0] == "arn" && parts[4] != "" {
				auditAcct = parts[4]
			}
			sourceIP, _, _ := net.SplitHostPort(r.RemoteAddr)
			sw := &statusWriter{ResponseWriter: w, code: http.StatusOK}
			if g.stsSvc.ServeQuery(sw, r, &sts.CallerIdentity{SessionID: sess.ID, AccountID: sess.AccountID}) {
				recordAudit(r.Context(), g.store, AuditEvent{
					SessionID: sess.ID, AccountID: auditAcct, Region: "",
					Service: "sts", Action: "sts:AssumeRoleWithWebIdentity", PrincipalARN: "anonymous",
					SourceIP: sourceIP, Allowed: sw.code < 400, ErrorCode: func() string {
						if sw.code < 400 {
							return ""
						}
						return fmt.Sprintf("HTTP_%d", sw.code)
					}(),
				})
				return
			}
		}
	}

	parsed, err := ClassifyRequest(r, body)
	if err != nil {
		writeProtocolError(w, "query", http.StatusForbidden, "InvalidSignature", err.Error())
		return
	}

	sess := g.sm.Active()
	if sess == nil || sess.Status != arena.StatusReady {
		writeProtocolError(w, parsed.Protocol, http.StatusServiceUnavailable, "SessionUnavailable", "no active AWS Arena session")
		return
	}

	// Only trust X-Arena-Source-Vpce on the internal VPC-facing listener.
	sourceVpce := ""
	if g.cfg.TrustInternalVPCE {
		sourceVpce = strings.TrimSpace(r.Header.Get("X-Arena-Source-Vpce"))
		if sourceVpce != "" {
			parsed.Context["aws:SourceVpce"] = sourceVpce
		}
	} else {
		r.Header.Del("X-Arena-Source-Vpce")
	}

	sourceIP, _, _ := net.SplitHostPort(r.RemoteAddr)
	if sourceIP != "" {
		parsed.Context["aws:SourceIp"] = sourceIP
	}

	caller, ok := g.stsSvc.ResolveAccessKey(parsed.AccessKeyID)
	if !ok || caller.SessionID != sess.ID {
		writeProtocolError(w, parsed.Protocol, http.StatusForbidden, "InvalidClientTokenId", "The security token included in the request is invalid.")
		return
	}

	// Verify incoming SigV4 signature & temporary ASIA session token on raw wire request.
	if err := VerifySigV4(r, body, caller); err != nil {
		writeProtocolError(w, parsed.Protocol, http.StatusForbidden, "SignatureDoesNotMatch", err.Error())
		return
	}

	// Decode aws-chunked framing once after signature verification.
	isChunked := strings.Contains(strings.ToLower(r.Header.Get("Content-Encoding")), "aws-chunked") ||
		strings.HasPrefix(r.Header.Get("X-Amz-Content-Sha256"), "STREAMING-")
	if isChunked {
		body = DecodeAWSChunked(body)
		parsed.RawBody = body
	}

	// Normalize bare KMS KeyId, Lambda function name, and wildcard-account ARNs once AccountID is known.
	for i, resARN := range parsed.ResourceARNs {
		if parsed.Service == "kms" && resARN != "*" && !strings.HasPrefix(resARN, "arn:") {
			parsed.ResourceARNs[i] = fmt.Sprintf("arn:aws:kms:%s:%s:key/%s", parsed.Region, caller.AccountID, resARN)
		} else if parsed.Service == "lambda" && resARN != "*" && !strings.HasPrefix(resARN, "arn:") {
			parsed.ResourceARNs[i] = fmt.Sprintf("arn:aws:lambda:%s:%s:function:%s", parsed.Region, caller.AccountID, resARN)
		} else if strings.Contains(resARN, ":*:") {
			parsed.ResourceARNs[i] = strings.Replace(resARN, ":*:", ":"+caller.AccountID+":", 1)
		}
	}

	// Undeclared-region guard (exempt global Route 53 and WAFv2 CLOUDFRONT signed in us-east-1).
	wafCloudFront := parsed.Service == "wafv2" && parsed.Region == "us-east-1" && strings.Contains(string(parsed.RawBody), `"CLOUDFRONT"`)
	if parsed.Region != "" && !slices.Contains(sess.Regions, parsed.Region) && !(parsed.Service == "route53" && parsed.Region == "us-east-1") && !wafCloudFront {
		recordAudit(r.Context(), g.store, AuditEvent{
			SessionID: sess.ID, AccountID: caller.AccountID, Region: parsed.Region,
			Service: parsed.Service, Action: parsed.Action, PrincipalARN: caller.PrincipalARN,
			SourceIP: sourceIP, SourceVpce: sourceVpce, Allowed: false, ErrorCode: "InvalidRegion",
		})
		writeProtocolError(w, parsed.Protocol, http.StatusBadRequest, "InvalidRegion",
			fmt.Sprintf("Region %q is not enabled for session %s (declared: %v)", parsed.Region, sess.ID, sess.Regions))
		return
	}

	// IAM + SCP evaluation (skip only for sts:GetCallerIdentity).
	skipIAM := parsed.Service == "sts" && parsed.Operation == "GetCallerIdentity"
	if !skipIAM {
		g.mu.RLock()
		scpFn := g.scpLookup
		g.mu.RUnlock()
		var scpLevels [][]iam.PolicyDoc
		var mgmtAcct string
		if scpFn != nil {
			var scpErr error
			mgmtAcct, scpLevels, scpErr = scpFn(r.Context(), sess.ID, caller.AccountID)
			if scpErr != nil {
				recordAudit(r.Context(), g.store, AuditEvent{
					SessionID: sess.ID, AccountID: caller.AccountID, Region: parsed.Region,
					Service: parsed.Service, Action: parsed.Action, PrincipalARN: caller.PrincipalARN,
					SourceIP: sourceIP, SourceVpce: sourceVpce, Allowed: false, ErrorCode: "InternalError",
				})
				writeProtocolError(w, parsed.Protocol, http.StatusInternalServerError, "InternalError", "failed resolving organization SCP chain")
				return
			}
		}
		for _, resARN := range parsed.ResourceARNs {
			dec := g.eval.Evaluate(r.Context(), sess.ID, iam.EvalRequest{
				AccountID:           caller.AccountID,
				ManagementAccountID: mgmtAcct,
				PrincipalARN:        caller.PrincipalARN,
				ParentPrincipalARN:  caller.ParentPrincipalARN,
				Action:              parsed.Action,
				Resource:            resARN,
				Context:             parsed.Context,
				SourceVpce:          sourceVpce,
				ViaVPCE:             sourceVpce != "",
				SessionPolicy:       caller.SessionPolicy,
				SCPLevels:           scpLevels,
			})
			if !dec.Allowed {
				errCode := "AccessDenied"
				if parsed.Protocol == "json-1.1" {
					errCode = "AccessDeniedException"
				} else if parsed.Service == "ec2" {
					errCode = "UnauthorizedOperation"
				}
				recordAudit(r.Context(), g.store, AuditEvent{
					SessionID: sess.ID, AccountID: caller.AccountID, Region: parsed.Region,
					Service: parsed.Service, Action: parsed.Action, PrincipalARN: caller.PrincipalARN,
					SourceIP: sourceIP, SourceVpce: sourceVpce, Allowed: false, ErrorCode: errCode,
				})
				encPayload, _ := json.Marshal(map[string]any{
					"allowed":  false,
					"account":  caller.AccountID,
					"principal": caller.PrincipalARN,
					"action":   parsed.Action,
					"resource": resARN,
					"source":   dec.MatchedSource,
					"reason":   dec.Reason,
					"region":   parsed.Region,
				})
				errMsg := fmt.Sprintf("%s. Encoded authorization failure message: %s", dec.Reason, base64.StdEncoding.EncodeToString(encPayload))
				writeServiceProtocolError(w, parsed.Service, parsed.Protocol, http.StatusForbidden, errCode, errMsg)
				return
			}
		}
		// Enforce iam:PassRole for execution roles referenced by scheduler/firehose/states/events/config/m14 services.
		for _, roleARN := range extractExecutionRoleARNs(r, parsed, caller.AccountID, body) {
			passCtx := map[string]string{}
			for k, v := range parsed.Context {
				passCtx[k] = v
			}
			passCtx["iam:PassedToService"] = parsed.Service + ".amazonaws.com"
			dec := g.eval.Evaluate(r.Context(), sess.ID, iam.EvalRequest{
				AccountID:           caller.AccountID,
				ManagementAccountID: mgmtAcct,
				PrincipalARN:        caller.PrincipalARN,
				ParentPrincipalARN:  caller.ParentPrincipalARN,
				Action:              "iam:PassRole",
				Resource:            roleARN,
				Context:             passCtx,
				SourceVpce:          sourceVpce,
				ViaVPCE:             sourceVpce != "",
				SessionPolicy:       caller.SessionPolicy,
				SCPLevels:           scpLevels,
			})
			if !dec.Allowed {
				errCode := "AccessDenied"
				if parsed.Protocol == "json-1.1" {
					errCode = "AccessDeniedException"
				}
				recordAudit(r.Context(), g.store, AuditEvent{
					SessionID: sess.ID, AccountID: caller.AccountID, Region: parsed.Region,
					Service: parsed.Service, Action: "iam:PassRole", PrincipalARN: caller.PrincipalARN,
					SourceIP: sourceIP, SourceVpce: sourceVpce, Allowed: false, ErrorCode: errCode,
				})
				writeServiceProtocolError(w, parsed.Service, parsed.Protocol, http.StatusForbidden, errCode, "iam:PassRole denied for "+roleARN+": "+dec.Reason)
				return
			}
		}
	}

	// Stamp active session header for Go-authoritative handlers.
	r.Header.Set("X-Arena-Session", sess.ID)
	r.Body = io.NopCloser(bytes.NewReader(body))

	sw := &statusWriter{ResponseWriter: w, code: http.StatusOK}
	defer func() {
		allowed := sw.code < 400
		errCode := ""
		if !allowed {
			errCode = fmt.Sprintf("HTTP_%d", sw.code)
		}
		recordAudit(r.Context(), g.store, AuditEvent{
			SessionID: sess.ID, AccountID: caller.AccountID, Region: parsed.Region,
			Service: parsed.Service, Action: parsed.Action, PrincipalARN: caller.PrincipalARN,
			SourceIP: sourceIP, SourceVpce: sourceVpce, Allowed: allowed, ErrorCode: errCode,
		})
		if allowed {
			g.mu.RLock()
			hook := g.postResponseHook
			g.mu.RUnlock()
			if hook != nil {
				hook(sess.ID, caller.AccountID, parsed.Region, parsed.Service, parsed.Operation, r, body, sw.code)
			}
		}
	}()

	// Intercept Go-authoritative resource policy overlay mutations.
	if g.interceptResourcePolicy(sw, r, parsed, sess.ID, caller.AccountID) {
		return
	}

	// Dispatch to Go-authoritative STS / IAM / registered extra services.
	if parsed.Service == "sts" && g.stsSvc.ServeQuery(sw, r, caller) {
		return
	}
	if parsed.Service == "iam" && g.iamSvc.ServeQuery(sw, r, caller.AccountID, caller.PrincipalARN) {
		return
	}
	g.mu.RLock()
	extraH := g.handlers[parsed.Service]
	g.mu.RUnlock()
	if extraH != nil && extraH.HandleAWS(sw, r, parsed, caller) {
		return
	}

	// Proxy remaining services (S3 data plane, KMS crypto, etc.) to managed aws-emulator.
	g.proxyToEmulator(sw, r, parsed, sess.ID, caller.AccountID, body, isChunked)
}

func (g *Gateway) interceptResourcePolicy(w http.ResponseWriter, r *http.Request, p *ParsedRequest, sid, accountID string) bool {
	if p.Service == "s3" {
		arn := fmt.Sprintf("arn:aws:s3::%s:%s", accountID, p.Bucket)
		switch p.Operation {
		case "PutBucketPolicy":
			var doc iam.PolicyDoc
			if err := json.Unmarshal(p.RawBody, &doc); err != nil {
				writeProtocolError(w, "rest-xml", http.StatusBadRequest, "MalformedPolicy", err.Error())
				return true
			}
			if err := g.iamStore.SetResourcePolicy(r.Context(), sid, arn, doc); err != nil {
				writeProtocolError(w, "rest-xml", http.StatusInternalServerError, "InternalError", err.Error())
				return true
			}
			g.eval.Invalidate(sid)
			g.mirrorBucketPolicyToEmulatorRegion(r.Context(), sid, accountID, p.Region, p.Bucket)
			w.WriteHeader(http.StatusNoContent)
			return true
		case "GetBucketPolicy":
			doc, _ := g.iamStore.GetResourcePolicy(r.Context(), sid, arn)
			if doc == nil {
				writeProtocolError(w, "rest-xml", http.StatusNotFound, "NoSuchBucketPolicy", "The bucket policy does not exist")
				return true
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(doc)
			return true
		case "DeleteBucketPolicy":
			if err := g.iamStore.DeleteResourcePolicy(r.Context(), sid, arn); err != nil {
				writeProtocolError(w, "rest-xml", http.StatusInternalServerError, "InternalError", err.Error())
				return true
			}
			g.eval.Invalidate(sid)
			g.mirrorBucketPolicyToEmulatorRegion(r.Context(), sid, accountID, p.Region, p.Bucket)
			w.WriteHeader(http.StatusNoContent)
			return true
		}
	}
	if p.Service == "kms" {
		switch p.Operation {
		case "PutKeyPolicy":
			var payload struct {
				KeyId  string `json:"KeyId"`
				Policy string `json:"Policy"`
			}
			if err := json.Unmarshal(p.RawBody, &payload); err != nil {
				writeProtocolError(w, "json-1.1", http.StatusBadRequest, "MalformedPolicyDocumentException", err.Error())
				return true
			}
			var doc iam.PolicyDoc
			if err := json.Unmarshal([]byte(payload.Policy), &doc); err != nil {
				writeProtocolError(w, "json-1.1", http.StatusBadRequest, "MalformedPolicyDocumentException", err.Error())
				return true
			}
			keyARN := payload.KeyId
			if strings.HasPrefix(keyARN, "arn:") {
				parts := strings.Split(keyARN, ":")
				if len(parts) >= 5 && parts[4] != "" && parts[4] != accountID {
					writeProtocolError(w, "json-1.1", http.StatusForbidden, "AccessDeniedException", "cross-account KMS key policy modification is not allowed")
					return true
				}
			} else {
				keyARN = fmt.Sprintf("arn:aws:kms:%s:%s:key/%s", p.Region, accountID, payload.KeyId)
			}
			if err := g.iamStore.SetResourcePolicy(r.Context(), sid, keyARN, doc); err != nil {
				writeProtocolError(w, "json-1.1", http.StatusInternalServerError, "InternalError", err.Error())
				return true
			}
			g.eval.Invalidate(sid)
			w.Header().Set("Content-Type", "application/x-amz-json-1.1")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
			return true
		case "GetKeyPolicy":
			var payload struct {
				KeyId string `json:"KeyId"`
			}
			_ = json.Unmarshal(p.RawBody, &payload)
			keyARN := payload.KeyId
			if strings.HasPrefix(keyARN, "arn:") {
				parts := strings.Split(keyARN, ":")
				if len(parts) >= 5 && parts[4] != "" && parts[4] != accountID {
					writeProtocolError(w, "json-1.1", http.StatusForbidden, "AccessDeniedException", "cross-account KMS key policy access is not allowed")
					return true
				}
			} else {
				keyARN = fmt.Sprintf("arn:aws:kms:%s:%s:key/%s", p.Region, accountID, payload.KeyId)
			}
			doc, _ := g.iamStore.GetResourcePolicy(r.Context(), sid, keyARN)
			if doc == nil {
				doc = &iam.PolicyDoc{Version: "2012-10-17", Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "arn:aws:iam::" + accountID + ":root"}, Action: iam.StringOrSlice{"kms:*"}, Resource: iam.StringOrSlice{"*"}}}}
			}
			raw, _ := json.Marshal(doc)
			w.Header().Set("Content-Type", "application/x-amz-json-1.1")
			_ = json.NewEncoder(w).Encode(map[string]string{"Policy": string(raw)})
			return true
		}
	}
	// Mirror SQS / SNS resource policies into Go's authoritative resource policy overlay,
	// returning false so the emulator still persists the queue/topic attributes.
	if p.Service == "sqs" && p.Operation == "SetQueueAttributes" {
		var polStr, qURL string
		var hasPol bool
		if p.Protocol == "json-1.1" {
			var body struct {
				QueueUrl   string            `json:"QueueUrl"`
				Attributes map[string]string `json:"Attributes"`
			}
			if json.Unmarshal(p.RawBody, &body) == nil {
				qURL = body.QueueUrl
				polStr, hasPol = body.Attributes["Policy"]
			}
		} else if vals, err := url.ParseQuery(string(p.RawBody)); err == nil {
			qURL = vals.Get("QueueUrl")
			for i := 1; i <= 10; i++ {
				if vals.Get(fmt.Sprintf("Attribute.%d.Name", i)) == "Policy" {
					polStr = vals.Get(fmt.Sprintf("Attribute.%d.Value", i))
					hasPol = true
					break
				}
			}
		}
		if hasPol && qURL != "" {
			qName := qURL[strings.LastIndex(qURL, "/")+1:]
			arn := fmt.Sprintf("arn:aws:sqs:%s:%s:%s", p.Region, accountID, qName)
			if strings.TrimSpace(polStr) == "" {
				_ = g.iamStore.DeleteResourcePolicy(r.Context(), sid, arn)
				g.eval.Invalidate(sid)
			} else {
				var doc iam.PolicyDoc
				if json.Unmarshal([]byte(polStr), &doc) == nil {
					_ = g.iamStore.SetResourcePolicy(r.Context(), sid, arn, doc)
					g.eval.Invalidate(sid)
				}
			}
		}
	}
	if p.Service == "sns" && p.Operation == "SetTopicAttributes" {
		if vals, err := url.ParseQuery(string(p.RawBody)); err == nil && vals.Get("AttributeName") == "Policy" {
			topicARN := vals.Get("TopicArn")
			polStr := vals.Get("AttributeValue")
			if topicARN != "" {
				parts := strings.Split(topicARN, ":")
				if len(parts) >= 5 {
					parts[4] = accountID
					topicARN = strings.Join(parts, ":")
				}
				if strings.TrimSpace(polStr) == "" {
					_ = g.iamStore.DeleteResourcePolicy(r.Context(), sid, topicARN)
					g.eval.Invalidate(sid)
				} else {
					var doc iam.PolicyDoc
					if json.Unmarshal([]byte(polStr), &doc) == nil {
						_ = g.iamStore.SetResourcePolicy(r.Context(), sid, topicARN, doc)
						g.eval.Invalidate(sid)
					}
				}
			}
		}
	}
	return false
}

func isS3ObjectDataOp(p *ParsedRequest) bool {
	if p.Service != "s3" {
		return false
	}
	switch p.Operation {
	case "PutObject", "GetObject", "HeadObject", "UploadPart":
		return true
	}
	return false
}

func (g *Gateway) proxyToEmulator(w http.ResponseWriter, r *http.Request, p *ParsedRequest, sid, accountID string, body []byte, isChunked bool) {
	inst, ok := g.emu.Get(sid, accountID, p.Region)
	if !ok {
		g.mu.RLock()
		valFn := g.accountValidator
		g.mu.RUnlock()
		allowed := accountID == ""
		if !allowed {
			if sess := g.sm.Active(); sess != nil && sess.ID == sid && accountID == sess.AccountID {
				allowed = true
			} else if valFn != nil && valFn(r.Context(), sid, accountID) {
				allowed = true
			}
		}
		if allowed {
			var err error
			inst, err = g.emu.Ensure(r.Context(), sid, accountID, p.Region)
			if err != nil {
				log.Printf("emulator Ensure(%s, %s, %s) failed: %v", sid, accountID, p.Region, err)
			}
			ok = err == nil && inst != nil
		}
	}
	if !ok {
		writeProtocolError(w, p.Protocol, http.StatusBadGateway, "EmulatorUnavailable", "managed aws-emulator instance not running")
		return
	}
	g.syncExecutionRolesToEmulator(r.Context(), r, inst, p, sid, accountID, body)
	g.syncBucketPoliciesToEmulator(r.Context(), inst, p, sid, accountID, body)
	skipRewrite := isS3ObjectDataOp(p)
	normBody := body
	if !skipRewrite {
		normBody = NormalizeAccountID(normBody, r.Header.Get("Content-Type"), accountID, emulatorDefaultAccount)
	}
	targetURL := strings.TrimRight(inst.BaseURL, "/") + r.URL.RequestURI()
	outReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, bytes.NewReader(normBody))
	if err != nil {
		writeProtocolError(w, p.Protocol, http.StatusInternalServerError, "InternalError", err.Error())
		return
	}
	outReq.ContentLength = int64(len(normBody))
	for k, vals := range r.Header {
		switch strings.ToLower(k) {
		case "authorization", "host", "content-length", "x-amz-date", "x-amz-security-token", "x-amz-content-sha256", "x-arena-session", "x-arena-source-vpce":
			continue
		case "content-encoding", "x-amz-decoded-content-length", "x-amz-trailer", "x-amz-sdk-checksum-algorithm", "transfer-encoding":
			if isChunked {
				continue
			}
		}
		for _, v := range vals {
			outReq.Header.Add(k, v)
		}
	}
	SignRequestV4(outReq, normBody, inst.AccessKeyID, inst.SecretAccessKey, p.Region, p.Service, time.Now().UTC())

	client := g.emulatorClient(inst.ContainerID, inst.CAPEM)
	resp, err := client.Do(outReq)
	if err != nil {
		writeProtocolError(w, p.Protocol, http.StatusBadGateway, "EmulatorError", err.Error())
		return
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if !skipRewrite {
		origLen := len(respBody)
		rewritten := NormalizeAccountID(respBody, resp.Header.Get("Content-Type"), emulatorDefaultAccount, accountID)
		if !bytes.Equal(rewritten, respBody) || len(rewritten) != origLen {
			resp.Header.Del("X-Amz-Crc32")
			resp.Header.Del("Content-Md5")
		}
		respBody = rewritten
	}
	g.mu.RLock()
	rtFn := g.responseTransform
	g.mu.RUnlock()
	if rtFn != nil {
		transformed := rtFn(r.Context(), p, sid, accountID, resp.StatusCode, respBody)
		if !bytes.Equal(transformed, respBody) {
			resp.Header.Del("X-Amz-Crc32")
			resp.Header.Del("Content-Md5")
			respBody = transformed
		}
	}

	for k, vals := range resp.Header {
		switch strings.ToLower(k) {
		case "transfer-encoding", "connection", "keep-alive", "proxy-connection", "te", "trailer", "upgrade":
			continue
		case "content-length":
			if r.Method != http.MethodHead {
				continue
			}
		}
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	if r.Method != http.MethodHead {
		w.Header().Set("Content-Length", strconv.Itoa(len(respBody)))
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(respBody)
}

func writeProtocolError(w http.ResponseWriter, protocol string, status int, code, message string) {
	writeServiceProtocolError(w, "", protocol, status, code, message)
}

func writeServiceProtocolError(w http.ResponseWriter, service, protocol string, status int, code, message string) {
	if protocol == "json-1.1" || protocol == "rest-json" {
		ct := "application/x-amz-json-1.1"
		if protocol == "rest-json" {
			ct = "application/json"
			w.Header().Set("X-Amzn-Errortype", code)
		}
		w.Header().Set("Content-Type", ct)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"__type":  code,
			"message": message,
		})
		return
	}
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(message))
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	if service == "ec2" {
		_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Response><Errors><Error><Code>%s</Code><Message>%s</Message></Error></Errors><RequestID>req-arena</RequestID></Response>`, code, b.String())
		return
	}
	if protocol == "query" {
		_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><ErrorResponse><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error><RequestId>req-arena</RequestId></ErrorResponse>`, code, b.String())
		return
	}
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>%s</Message><RequestId>req-arena</RequestId></Error>`, code, b.String())
}
