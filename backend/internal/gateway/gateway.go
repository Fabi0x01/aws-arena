package gateway

import (
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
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

const (
	emulatorDefaultAccount  = "000000000000"
	maxCapturedResponseBody = 1 << 20 // 1 MiB
)

type internalCallCtxKey struct{}
type trustedServiceWriteCtxKey struct{}

// WithInternalCall marks ctx as originating from an internal platform bridge or hook
// so post-response hooks can skip it and avoid recursive feedback loops.
func WithInternalCall(ctx context.Context) context.Context {
	return context.WithValue(ctx, internalCallCtxKey{}, true)
}

// IsInternalCall reports whether ctx was marked with WithInternalCall.
func IsInternalCall(ctx context.Context) bool {
	v, _ := ctx.Value(internalCallCtxKey{}).(bool)
	return v
}

// WithTrustedServiceWrite marks ctx as an already-authorized internal AWS service delivery
// write (e.g., CloudTrail log delivery after bucket policy evaluation). The context key is
// unexported and cannot be spoofed via HTTP headers. It also applies WithInternalCall so
// audit events and post-response hooks are skipped.
func WithTrustedServiceWrite(ctx context.Context) context.Context {
	return context.WithValue(WithInternalCall(ctx), trustedServiceWriteCtxKey{}, true)
}

// IsTrustedServiceWrite reports whether ctx was marked with WithTrustedServiceWrite.
func IsTrustedServiceWrite(ctx context.Context) bool {
	v, _ := ctx.Value(trustedServiceWriteCtxKey{}).(bool)
	return v
}

// PostResponseHook is invoked after a successful (< 400) AWS API request.
type PostResponseHook func(sessID, acctID, region, service, op string, r *http.Request, reqBody []byte, status int)

// PostResponseEvent carries request and bounded response metadata for full post-response hooks.
type PostResponseEvent struct {
	SessionID     string
	AccountID     string
	Region        string
	Service       string
	Operation     string
	Request       *http.Request
	ReqBody       []byte
	RespBody      []byte
	RespHeader    http.Header
	RespTruncated bool
	Status        int
	Duration      time.Duration
}

// PostResponseHookFull is invoked after an AWS API request completes (including >= 400 errors).
type PostResponseHookFull func(ev PostResponseEvent)

type Config struct {
	TrustInternalVPCE bool
}

type ServiceHandler interface {
	HandleAWS(w http.ResponseWriter, r *http.Request, parsed *ParsedRequest, caller *sts.CallerIdentity) bool
}

type Gateway struct {
	cfg                   Config
	sm                    *arena.SessionManager
	stsSvc                *sts.Service
	iamSvc                *iam.Service
	iamStore              *iam.Store
	eval                  *iam.Evaluator
	emu                   *emulator.Manager
	store                 *db.Store
	auditWriter           *AuditWriter
	vpceLookup            func(vpceID string) *iam.PolicyDoc
	vpceVpcLookup         func(ctx context.Context, sessionID, vpceID string) string
	orgIDLookup           func(ctx context.Context, sessionID string) string
	orgPathLookup         func(ctx context.Context, sessionID, accountID string) string
	tunnelTokenFn         func(sessionID string) string
	scpLookup             func(ctx context.Context, sessionID, accountID string) (mgmtAcct string, levels [][]iam.PolicyDoc, err error)
	rcpLookup             func(ctx context.Context, sessionID, accountID string) (mgmtAcct string, levels [][]iam.PolicyDoc, err error)
	accountValidator      func(ctx context.Context, sessionID, accountID string) bool
	athenaAccessCheck     func(ctx context.Context, sid, acct, reg, principalARN, dbName, tableName string) (bool, string)
	postResponseHook      PostResponseHook
	postResponseHooks     []PostResponseHook
	postResponseHooksFull []PostResponseHookFull
	responseTransform     func(ctx context.Context, p *ParsedRequest, sid, accountID string, statusCode int, body []byte) []byte

	mu         sync.RWMutex
	handlers   map[string]ServiceHandler
	kmsAliases map[string]string

	clientMu sync.RWMutex
	clients  map[string]*http.Client

	netSyncMu sync.Mutex
	netMaps   map[string]*emuNetMap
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
	code      int
	capture   bool
	buf       bytes.Buffer
	truncated bool
}

func (sw *statusWriter) Unwrap() http.ResponseWriter {
	return sw.ResponseWriter
}

func (sw *statusWriter) WriteHeader(code int) {
	sw.code = code
	sw.ResponseWriter.WriteHeader(code)
}

func (sw *statusWriter) Write(p []byte) (int, error) {
	if sw.capture && !sw.truncated {
		rem := maxCapturedResponseBody - sw.buf.Len()
		if len(p) <= rem {
			_, _ = sw.buf.Write(p)
		} else {
			if rem > 0 {
				_, _ = sw.buf.Write(p[:rem])
			}
			sw.truncated = true
		}
	}
	return sw.ResponseWriter.Write(p)
}

func shouldCaptureResponseBody(service, op string) bool {
	if service == "s3" {
		switch op {
		case "GetObject", "GetObjectVersion", "GetObjectTorrent", "HeadObject":
			return false
		}
	}
	if service == "ecr" && (op == "GetDownloadUrlForLayer" || op == "BatchGetImage") {
		return false
	}
	if service == "lambda" && op == "Invoke" {
		return false
	}
	return true
}

// SetResponseTransform registers a hook that can transform emulator responses (e.g. ACM DNS validation overlay).
func (g *Gateway) SetResponseTransform(fn func(ctx context.Context, p *ParsedRequest, sid, accountID string, statusCode int, body []byte) []byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.responseTransform = fn
}

func (g *Gateway) emulatorClient(containerID string, caPEM []byte) *http.Client {
	key := containerID
	if len(caPEM) == 0 {
		key = "http:" + containerID
	}
	g.clientMu.RLock()
	c, ok := g.clients[key]
	g.clientMu.RUnlock()
	if ok {
		return c
	}
	if len(caPEM) == 0 {
		c = &http.Client{
			Timeout: 30 * time.Second,
		}
	} else {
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
	}
	g.clientMu.Lock()
	if g.clients == nil {
		g.clients = map[string]*http.Client{}
	}
	g.clients[key] = c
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
	for id, c := range g.clients {
		c.CloseIdleConnections()
		delete(g.clients, id)
	}
	g.clientMu.Unlock()

	g.netSyncMu.Lock()
	g.netMaps = nil
	g.netSyncMu.Unlock()
}

// SetAuditWriter registers an asynchronous AuditWriter batcher for gateway audit events.
// When unset, the gateway falls back to synchronous recordAudit writes.
func (g *Gateway) SetAuditWriter(w *AuditWriter) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.auditWriter = w
}

func (g *Gateway) emitAudit(ctx context.Context, ev AuditEvent) {
	g.mu.RLock()
	w := g.auditWriter
	g.mu.RUnlock()
	if w != nil {
		w.Enqueue(ctx, ev)
		return
	}
	recordAudit(ctx, g.store, ev)
}

func (g *Gateway) SetVPCEPolicyLookup(fn func(vpceID string) *iam.PolicyDoc) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.vpceLookup = fn
}

func (g *Gateway) SetVPCEVpcLookup(fn func(ctx context.Context, sessionID, vpceID string) string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.vpceVpcLookup = fn
}

func (g *Gateway) SetOrgIDLookup(fn func(ctx context.Context, sessionID string) string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.orgIDLookup = fn
}

func (g *Gateway) SetOrgPathLookup(fn func(ctx context.Context, sessionID, accountID string) string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.orgPathLookup = fn
}

func (g *Gateway) SetRCPLookup(fn func(ctx context.Context, sessionID, accountID string) (mgmtAcct string, levels [][]iam.PolicyDoc, err error)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.rcpLookup = fn
}

// SetTunnelTokenFunc registers a per-session tunnel token lookup used to authenticate
// X-Arena-Source-Vpce and X-Arena-Real-Source-IP headers on the internal VPC-facing listener.
func (g *Gateway) SetTunnelTokenFunc(fn func(sessionID string) string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tunnelTokenFn = fn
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

// SetAthenaAccessCheck registers a Lake Formation access evaluator invoked on athena:StartQueryExecution.
func (g *Gateway) SetAthenaAccessCheck(fn func(ctx context.Context, sid, acct, reg, principalARN, dbName, tableName string) (bool, string)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.athenaAccessCheck = fn
}

// SetPostResponseHook replaces the legacy single post-response hook slot.
// Prefer AddPostResponseHook / AddPostResponseHookFull to avoid clobbering other hooks.
func (g *Gateway) SetPostResponseHook(fn func(sessID, acctID, region, service, op string, r *http.Request, reqBody []byte, status int)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.postResponseHook = fn
}

// AddPostResponseHook appends a post-response hook invoked in registration order on HTTP < 400.
func (g *Gateway) AddPostResponseHook(fn PostResponseHook) {
	if fn == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.postResponseHooks = append(g.postResponseHooks, fn)
}

// AddPostResponseHookFull appends a full post-response hook (with bounded response body) invoked
// in registration order after every AWS API request completes.
func (g *Gateway) AddPostResponseHookFull(fn PostResponseHookFull) {
	if fn == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.postResponseHooksFull = append(g.postResponseHooksFull, fn)
}

func invokeHookSafe(fn func()) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("gateway post-response hook panic: %v", rec)
		}
	}()
	fn()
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

	// CodeArtifact package-manager protocol passthrough (npm, pip, maven, nuget, cargo).
	// These clients authenticate with Bearer/Basic tokens from GetAuthorizationToken rather than SigV4.
	if strings.HasPrefix(r.URL.EscapedPath(), "/codeartifact/") && !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256") {
		g.proxyCodeArtifactPassthrough(w, r, body)
		return
	}

	// In real AWS, certain endpoints are legitimately unsigned (authenticated by OIDC JWT,
	// SSO bearer token, Cognito pool client ID, or public identity pool ID).
	if r.Header.Get("Authorization") == "" && r.URL.Query().Get("X-Amz-Signature") == "" {
		if g.tryServeUnsignedAWS(w, r, body) {
			return
		}
	}

	parsed, err := ClassifyRequest(r, body)
	if err != nil {
		var ce *classifyError
		if errors.As(err, &ce) {
			writeProtocolError(w, ce.protocol, ce.status, ce.code, ce.message)
			return
		}
		errProto := "query"
		if isSmithyRPCV2CBOR(r) {
			errProto = smithyRPCV2CBORProtocol
		}
		writeProtocolError(w, errProto, http.StatusForbidden, "InvalidSignature", err.Error())
		return
	}

	sess := g.sm.Active()
	if sess == nil || sess.Status != arena.StatusReady {
		writeProtocolError(w, parsed.Protocol, http.StatusServiceUnavailable, "SessionUnavailable", "no active AWS Arena session")
		return
	}

	// Only trust X-Arena-Source-Vpce and X-Arena-Real-Source-IP on the internal VPC-facing listener,
	// and authenticate them via X-Arena-Tunnel-Token when a tunnel token lookup is configured.
	sourceVpce := ""
	sourceIP, _, _ := net.SplitHostPort(r.RemoteAddr)
	if g.cfg.TrustInternalVPCE {
		sourceVpce = strings.TrimSpace(r.Header.Get("X-Arena-Source-Vpce"))
		realIPRaw := strings.TrimSpace(r.Header.Get("X-Arena-Real-Source-IP"))
		if sourceVpce != "" || realIPRaw != "" {
			g.mu.RLock()
			tokFn := g.tunnelTokenFn
			g.mu.RUnlock()
			if tokFn != nil {
				expected := tokFn(sess.ID)
				got := r.Header.Get("X-Arena-Tunnel-Token")
				if expected == "" || got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
					writeProtocolError(w, parsed.Protocol, http.StatusForbidden, "AccessDenied", "missing or invalid tunnel token for internal VPC headers")
					return
				}
			}
			if sourceVpce != "" {
				parsed.Context["aws:SourceVpce"] = sourceVpce
			}
			if realIPRaw != "" {
				if addr, parseErr := netip.ParseAddr(realIPRaw); parseErr == nil {
					sourceIP = addr.Unmap().String()
				}
			}
		}
	} else {
		r.Header.Del("X-Arena-Source-Vpce")
		r.Header.Del("X-Arena-Real-Source-IP")
		r.Header.Del("X-Arena-Tunnel-Token")
	}

	if sourceIP != "" {
		parsed.Context["aws:SourceIp"] = sourceIP
	}
	if r.TLS != nil {
		parsed.Context["aws:SecureTransport"] = "true"
	} else {
		parsed.Context["aws:SecureTransport"] = "false"
	}
	g.mu.RLock()
	orgFn := g.orgIDLookup
	vpceVpcFn := g.vpceVpcLookup
	g.mu.RUnlock()
	if orgFn != nil {
		if orgID := orgFn(r.Context(), sess.ID); orgID != "" {
			parsed.Context["aws:PrincipalOrgID"] = orgID
		}
	}
	if sourceVpce != "" && vpceVpcFn != nil {
		if vpcID := vpceVpcFn(r.Context(), sess.ID, sourceVpce); vpcID != "" {
			parsed.Context["aws:SourceVpc"] = vpcID
		}
	}

	caller, ok := g.stsSvc.ResolveAccessKey(parsed.AccessKeyID)
	if !ok || caller.SessionID != sess.ID {
		writeProtocolError(w, parsed.Protocol, http.StatusForbidden, "InvalidClientTokenId", "The security token included in the request is invalid.")
		return
	}
	g.mu.RLock()
	orgPathFn := g.orgPathLookup
	g.mu.RUnlock()
	if orgPathFn != nil {
		if orgPath := orgPathFn(r.Context(), sess.ID, caller.AccountID); orgPath != "" {
			parsed.Context["aws:PrincipalOrgPaths"] = orgPath
		}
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

	// Normalize bare KMS KeyId, Lambda function name, SQS QueueUrl, and wildcard-account ARNs once AccountID is known.
	if parsed.Service == "sqs" {
		if qURL := extractSQSQueueURLFromBody(parsed, r); qURL != "" {
			qReg, qAcct, qName := parseSQSQueueURL(qURL, parsed.Region, caller.AccountID)
			if qName != "" {
				qARN := fmt.Sprintf("arn:aws:sqs:%s:%s:%s", qReg, qAcct, qName)
				replaced := false
				for i, resARN := range parsed.ResourceARNs {
					if strings.HasPrefix(resARN, "arn:aws:sqs:") && strings.HasSuffix(resARN, ":"+qName) {
						parsed.ResourceARNs[i] = qARN
						replaced = true
					}
				}
				if !replaced {
					parsed.ResourceARNs = []string{qARN}
				}
			}
		}
	}
	for i, resARN := range parsed.ResourceARNs {
		if parsed.Service == "kms" && resARN != "*" {
			if !strings.HasPrefix(resARN, "arn:") {
				if strings.HasPrefix(resARN, "alias/") {
					if target := g.resolveKMSAlias(sess.ID, caller.AccountID, parsed.Region, resARN); target != "" {
						parsed.ResourceARNs[i] = target
					} else {
						parsed.ResourceARNs[i] = fmt.Sprintf("arn:aws:kms:%s:%s:%s", parsed.Region, caller.AccountID, resARN)
					}
				} else {
					parsed.ResourceARNs[i] = fmt.Sprintf("arn:aws:kms:%s:%s:key/%s", parsed.Region, caller.AccountID, resARN)
				}
			} else if strings.Contains(resARN, ":alias/") {
				if target := g.resolveKMSAlias(sess.ID, caller.AccountID, parsed.Region, resARN); target != "" {
					parsed.ResourceARNs[i] = target
				}
			}
		} else if parsed.Service == "lambda" && resARN != "*" && !strings.HasPrefix(resARN, "arn:") {
			parsed.ResourceARNs[i] = fmt.Sprintf("arn:aws:lambda:%s:%s:function:%s", parsed.Region, caller.AccountID, resARN)
		} else if strings.Contains(resARN, ":*:") {
			parsed.ResourceARNs[i] = strings.Replace(resARN, ":*:", ":"+caller.AccountID+":", 1)
		}
	}
	if parsed.Service == "secretsmanager" {
		for _, resARN := range parsed.ResourceARNs {
			if base := normalizeSecretsManagerARN(resARN); base != "" && base != resARN {
				parsed.ResourceARNs = append(parsed.ResourceARNs, base)
			}
		}
	}

	// Reject calls from suspended/inactive member accounts.
	g.mu.RLock()
	acctValFn := g.accountValidator
	g.mu.RUnlock()
	if acctValFn != nil && caller.AccountID != "" && caller.AccountID != sess.AccountID && !acctValFn(r.Context(), sess.ID, caller.AccountID) {
		errCode := "AccessDenied"
		if parsed.Protocol == "json-1.1" || parsed.Protocol == smithyRPCV2CBORProtocol {
			errCode = "AccessDeniedException"
		}
		g.emitAudit(r.Context(), AuditEvent{
			SessionID: sess.ID, AccountID: caller.AccountID, Region: parsed.Region,
			Service: parsed.Service, Action: parsed.Action, PrincipalARN: caller.PrincipalARN,
			SourceIP: sourceIP, SourceVpce: sourceVpce, ResourceARNs: parsed.ResourceARNs, Allowed: false, ErrorCode: errCode,
			DenyReason: "Account " + caller.AccountID + " is suspended or inactive", MatchedSource: "organizations",
		})
		writeServiceProtocolError(w, parsed.Service, parsed.Protocol, http.StatusForbidden, errCode, "Account "+caller.AccountID+" is suspended or inactive")
		return
	}

	// Undeclared-region guard (exempt global services and WAFv2 CLOUDFRONT signed in us-east-1).
	if parsed.Region != "" && !slices.Contains(sess.Regions, parsed.Region) && !isGlobalService(parsed.Service) && !isWAFv2CloudFront(parsed, r) {
		g.emitAudit(r.Context(), AuditEvent{
			SessionID: sess.ID, AccountID: caller.AccountID, Region: parsed.Region,
			Service: parsed.Service, Action: parsed.Action, PrincipalARN: caller.PrincipalARN,
			SourceIP: sourceIP, SourceVpce: sourceVpce, ResourceARNs: parsed.ResourceARNs, Allowed: false, ErrorCode: "InvalidRegion",
			DenyReason: "Region " + parsed.Region + " is not enabled for session " + sess.ID, MatchedSource: "session_policy",
		})
		writeProtocolError(w, parsed.Protocol, http.StatusBadRequest, "InvalidRegion",
			fmt.Sprintf("Region %q is not enabled for session %s (declared: %v)", parsed.Region, sess.ID, sess.Regions))
		return
	}

	// IAM + SCP evaluation (skip only for sts:GetCallerIdentity and trusted internal service writes).
	skipIAM := (parsed.Service == "sts" && parsed.Operation == "GetCallerIdentity") || IsTrustedServiceWrite(r.Context())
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
				g.emitAudit(r.Context(), AuditEvent{
					SessionID: sess.ID, AccountID: caller.AccountID, Region: parsed.Region,
					Service: parsed.Service, Action: parsed.Action, PrincipalARN: caller.PrincipalARN,
					SourceIP: sourceIP, SourceVpce: sourceVpce, ResourceARNs: parsed.ResourceARNs, Allowed: false, ErrorCode: "InternalError",
					DenyReason: "failed resolving organization SCP chain", MatchedSource: "scp",
				})
				writeProtocolError(w, parsed.Protocol, http.StatusInternalServerError, "InternalError", "failed resolving organization SCP chain")
				return
			}
		}
		isS3PolicyCRUD := parsed.Service == "s3" && (parsed.Operation == "PutBucketPolicy" || parsed.Operation == "GetBucketPolicy" || parsed.Operation == "DeleteBucketPolicy")
		var s3OwnerFn func(bucket string) string
		if parsed.Service == "s3" && !isS3PolicyCRUD {
			s3OwnerFn = func(bucket string) string {
				return g.lookupS3BucketOwner(r.Context(), sess.ID, caller.AccountID, bucket)
			}
		}
		for _, resARN := range parsed.ResourceARNs {
			targetAcct := extractTargetAccount(resARN, caller.AccountID, s3OwnerFn)
			if acctValFn != nil && parsed.Service != "organizations" && parsed.Service != "controltower" &&
				targetAcct != "" && targetAcct != sess.AccountID && targetAcct != caller.AccountID && !acctValFn(r.Context(), sess.ID, targetAcct) {
				errCode := "AccessDenied"
				if parsed.Protocol == "json-1.1" || parsed.Protocol == smithyRPCV2CBORProtocol {
					errCode = "AccessDeniedException"
				}
				g.emitAudit(r.Context(), AuditEvent{
					SessionID: sess.ID, AccountID: caller.AccountID, Region: parsed.Region,
					Service: parsed.Service, Action: parsed.Action, PrincipalARN: caller.PrincipalARN,
					SourceIP: sourceIP, SourceVpce: sourceVpce, ResourceARNs: []string{resARN}, Allowed: false, ErrorCode: errCode,
					DenyReason: "Target account " + targetAcct + " is suspended or inactive", MatchedSource: "organizations",
				})
				writeServiceProtocolError(w, parsed.Service, parsed.Protocol, http.StatusForbidden, errCode, "Target account "+targetAcct+" is suspended or inactive")
				return
			}
			evalAcct := targetAcct
			if parsed.Service == "sts" && parsed.Operation == "AssumeRole" {
				evalAcct = caller.AccountID
			}
			var rcpLevels [][]iam.PolicyDoc
			g.mu.RLock()
			rcpFn := g.rcpLookup
			g.mu.RUnlock()
			if rcpFn != nil {
				rcpMgmt, rl, rcpErr := rcpFn(r.Context(), sess.ID, evalAcct)
				if rcpErr != nil {
					g.emitAudit(r.Context(), AuditEvent{
						SessionID: sess.ID, AccountID: caller.AccountID, Region: parsed.Region,
						Service: parsed.Service, Action: parsed.Action, PrincipalARN: caller.PrincipalARN,
						SourceIP: sourceIP, SourceVpce: sourceVpce, ResourceARNs: []string{resARN}, Allowed: false, ErrorCode: "InternalError",
						DenyReason: "failed resolving organization RCP chain", MatchedSource: "rcp",
					})
					writeProtocolError(w, parsed.Protocol, http.StatusInternalServerError, "InternalError", "failed resolving organization RCP chain")
					return
				}
				if mgmtAcct == "" {
					mgmtAcct = rcpMgmt
				}
				rcpLevels = rl
			}
			dec := g.eval.Evaluate(r.Context(), sess.ID, iam.EvalRequest{
				AccountID:           evalAcct,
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
				RCPLevels:           rcpLevels,
			})
			if !dec.Allowed {
				errCode := "AccessDenied"
				if parsed.Protocol == "json-1.1" || parsed.Protocol == smithyRPCV2CBORProtocol {
					errCode = "AccessDeniedException"
				} else if parsed.Service == "ec2" {
					errCode = "UnauthorizedOperation"
				}
				g.emitAudit(r.Context(), AuditEvent{
					SessionID: sess.ID, AccountID: caller.AccountID, Region: parsed.Region,
					Service: parsed.Service, Action: parsed.Action, PrincipalARN: caller.PrincipalARN,
					SourceIP: sourceIP, SourceVpce: sourceVpce, ResourceARNs: []string{resARN}, Allowed: false, ErrorCode: errCode,
					DenyReason: dec.Reason, MatchedSource: dec.MatchedSource,
				})
				encPayload, _ := json.Marshal(map[string]any{
					"allowed":   false,
					"account":   caller.AccountID,
					"principal": caller.PrincipalARN,
					"action":    parsed.Action,
					"resource":  resARN,
					"source":    dec.MatchedSource,
					"reason":    dec.Reason,
					"region":    parsed.Region,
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
				if parsed.Protocol == "json-1.1" || parsed.Protocol == smithyRPCV2CBORProtocol {
					errCode = "AccessDeniedException"
				}
				g.emitAudit(r.Context(), AuditEvent{
					SessionID: sess.ID, AccountID: caller.AccountID, Region: parsed.Region,
					Service: parsed.Service, Action: "iam:PassRole", PrincipalARN: caller.PrincipalARN,
					SourceIP: sourceIP, SourceVpce: sourceVpce, ResourceARNs: []string{roleARN}, Allowed: false, ErrorCode: errCode,
					DenyReason: dec.Reason, MatchedSource: dec.MatchedSource,
				})
				encPayload, _ := json.Marshal(map[string]any{
					"allowed":   false,
					"account":   caller.AccountID,
					"principal": caller.PrincipalARN,
					"action":    "iam:PassRole",
					"resource":  roleARN,
					"source":    dec.MatchedSource,
					"reason":    dec.Reason,
					"region":    parsed.Region,
				})
				errMsg := fmt.Sprintf("iam:PassRole denied for %s: %s. Encoded authorization failure message: %s", roleARN, dec.Reason, base64.StdEncoding.EncodeToString(encPayload))
				writeServiceProtocolError(w, parsed.Service, parsed.Protocol, http.StatusForbidden, errCode, errMsg)
				return
			}
		}
	}

	// Stamp active session header for Go-authoritative handlers.
	r.Header.Set("X-Arena-Session", sess.ID)
	r.Body = io.NopCloser(bytes.NewReader(body))

	g.mu.RLock()
	hasFullHooks := len(g.postResponseHooksFull) > 0
	g.mu.RUnlock()
	dispatchStart := time.Now()
	sw := &statusWriter{
		ResponseWriter: w,
		code:           http.StatusOK,
		capture:        (hasFullHooks && shouldCaptureResponseBody(parsed.Service, parsed.Operation)) || (parsed.Service == "kms" && isKMSOverlayOp(parsed.Operation)),
	}
	defer func() {
		allowed := sw.code < 400
		if allowed && parsed.Service == "kms" && isKMSOverlayOp(parsed.Operation) {
			g.applyKMSPostResponse(r.Context(), sess.ID, caller.AccountID, parsed, sw.buf.Bytes())
		}
		errCode := ""
		if !allowed {
			errCode = fmt.Sprintf("HTTP_%d", sw.code)
		}
		if !(allowed && parsed.Service == "cloudtrail" && parsed.Operation == "LookupEvents") {
			g.emitAudit(r.Context(), AuditEvent{
				SessionID: sess.ID, AccountID: caller.AccountID, Region: parsed.Region,
				Service: parsed.Service, Action: parsed.Action, PrincipalARN: caller.PrincipalARN,
				SourceIP: sourceIP, SourceVpce: sourceVpce, ResourceARNs: parsed.ResourceARNs, Allowed: allowed, ErrorCode: errCode,
			})
		}
		g.mu.RLock()
		legacyHook := g.postResponseHook
		var hooks []PostResponseHook
		if allowed && len(g.postResponseHooks) > 0 {
			hooks = make([]PostResponseHook, len(g.postResponseHooks))
			copy(hooks, g.postResponseHooks)
		}
		var fullHooks []PostResponseHookFull
		if len(g.postResponseHooksFull) > 0 {
			fullHooks = make([]PostResponseHookFull, len(g.postResponseHooksFull))
			copy(fullHooks, g.postResponseHooksFull)
		}
		g.mu.RUnlock()
		if allowed {
			if legacyHook != nil {
				invokeHookSafe(func() {
					legacyHook(sess.ID, caller.AccountID, parsed.Region, parsed.Service, parsed.Operation, r, body, sw.code)
				})
			}
			for _, hk := range hooks {
				h := hk
				invokeHookSafe(func() {
					h(sess.ID, caller.AccountID, parsed.Region, parsed.Service, parsed.Operation, r, body, sw.code)
				})
			}
		}
		if len(fullHooks) > 0 {
			var capturedResp []byte
			if sw.capture {
				capturedResp = sw.buf.Bytes()
			}
			for _, hk := range fullHooks {
				h := hk
				var respCopy []byte
				if len(capturedResp) > 0 {
					respCopy = bytes.Clone(capturedResp)
				}
				var respHdr http.Header
				if sw.Header() != nil {
					respHdr = sw.Header().Clone()
				}
				ev := PostResponseEvent{
					SessionID:     sess.ID,
					AccountID:     caller.AccountID,
					Region:        parsed.Region,
					Service:       parsed.Service,
					Operation:     parsed.Operation,
					Request:       r,
					ReqBody:       body,
					RespBody:      respCopy,
					RespHeader:    respHdr,
					RespTruncated: sw.truncated,
					Status:        sw.code,
					Duration:      time.Since(dispatchStart),
				}
				invokeHookSafe(func() {
					h(ev)
				})
			}
		}
	}()

	// Intercept Go-authoritative resource policy overlay mutations.
	// Deferred commitPolicy runs LIFO before the audit/postResponseHook defer,
	// persisting SQS/SNS policy overlays only when the handler/emulator returns < 400.
	handled, commitPolicy := g.interceptResourcePolicy(sw, r, parsed, sess.ID, caller.AccountID)
	if handled {
		return
	}
	if commitPolicy != nil {
		defer func() {
			if sw.code < 400 {
				commitPolicy()
			}
		}()
	}

	// Propagate or mint AWS X-Amzn-Trace-Id header for distributed tracing.
	traceID := strings.TrimSpace(r.Header.Get("X-Amzn-Trace-Id"))
	if traceID == "" {
		traceID = fmt.Sprintf("Root=1-%08x-%024x;Sampled=1", time.Now().UTC().Unix(), time.Now().UTC().UnixNano())
	}
	sw.Header().Set("X-Amzn-Trace-Id", traceID)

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

	// Optional Lake Formation access check for athena:StartQueryExecution.
	if parsed.Service == "athena" && parsed.Operation == "StartQueryExecution" && len(body) > 0 {
		g.mu.RLock()
		lfCheck := g.athenaAccessCheck
		g.mu.RUnlock()
		if lfCheck != nil {
			var qReq struct {
				QueryString           string `json:"QueryString"`
				QueryExecutionContext struct {
					Database string `json:"Database"`
				} `json:"QueryExecutionContext"`
			}
			if json.Unmarshal(body, &qReq) == nil {
				fallbackDB := strings.TrimSpace(qReq.QueryExecutionContext.Database)
				refs := extractSQLTableRefs(qReq.QueryString, fallbackDB)
				if len(refs) == 0 && fallbackDB != "" {
					refs = append(refs, sqlTableRef{db: fallbackDB, table: ""})
				}
				for _, ref := range refs {
					if allowed, reason := lfCheck(r.Context(), sess.ID, caller.AccountID, parsed.Region, caller.PrincipalARN, ref.db, ref.table); !allowed {
						writeProtocolError(sw, parsed.Protocol, http.StatusForbidden, "AccessDeniedException", "Insufficient Lake Formation permission(s): "+reason)
						return
					}
				}
			}
		}
	}

	// Proxy remaining services (S3 data plane, KMS crypto, etc.) to managed Floci emulator.
	g.proxyToEmulator(sw, r, parsed, sess.ID, caller.AccountID, body, isChunked)
}

func (g *Gateway) interceptResourcePolicy(w http.ResponseWriter, r *http.Request, p *ParsedRequest, sid, accountID string) (bool, func()) {
	if p.Service == "s3" {
		arn := fmt.Sprintf("arn:aws:s3::%s:%s", accountID, p.Bucket)
		switch p.Operation {
		case "PutBucketPolicy":
			var doc iam.PolicyDoc
			if err := json.Unmarshal(p.RawBody, &doc); err != nil {
				writeProtocolError(w, "rest-xml", http.StatusBadRequest, "MalformedPolicy", err.Error())
				return true, nil
			}
			if err := g.iamStore.SetResourcePolicy(r.Context(), sid, arn, doc); err != nil {
				writeProtocolError(w, "rest-xml", http.StatusInternalServerError, "InternalError", err.Error())
				return true, nil
			}
			g.eval.Invalidate(sid)
			g.mirrorBucketPolicyToEmulatorRegion(r.Context(), sid, accountID, p.Region, p.Bucket)
			w.WriteHeader(http.StatusNoContent)
			return true, nil
		case "GetBucketPolicy":
			doc, _ := g.iamStore.GetResourcePolicy(r.Context(), sid, arn)
			if doc == nil {
				writeProtocolError(w, "rest-xml", http.StatusNotFound, "NoSuchBucketPolicy", "The bucket policy does not exist")
				return true, nil
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(doc)
			return true, nil
		case "DeleteBucketPolicy":
			if err := g.iamStore.DeleteResourcePolicy(r.Context(), sid, arn); err != nil {
				writeProtocolError(w, "rest-xml", http.StatusInternalServerError, "InternalError", err.Error())
				return true, nil
			}
			g.eval.Invalidate(sid)
			g.mirrorBucketPolicyToEmulatorRegion(r.Context(), sid, accountID, p.Region, p.Bucket)
			w.WriteHeader(http.StatusNoContent)
			return true, nil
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
				return true, nil
			}
			var doc iam.PolicyDoc
			if err := json.Unmarshal([]byte(payload.Policy), &doc); err != nil {
				writeProtocolError(w, "json-1.1", http.StatusBadRequest, "MalformedPolicyDocumentException", err.Error())
				return true, nil
			}
			keyARN := payload.KeyId
			if strings.HasPrefix(keyARN, "arn:") {
				parts := strings.Split(keyARN, ":")
				if len(parts) < 5 || parts[4] == "" || parts[4] != accountID {
					writeProtocolError(w, "json-1.1", http.StatusForbidden, "AccessDeniedException", "cross-account KMS key policy modification is not allowed")
					return true, nil
				}
			} else {
				keyARN = fmt.Sprintf("arn:aws:kms:%s:%s:key/%s", p.Region, accountID, payload.KeyId)
			}
			// Preserve active KMS grants (stored as synthetic arena-kms-grant-* statements)
			// so PutKeyPolicy never silently wipes out active grants.
			if existing, _ := g.iamStore.GetResourcePolicy(r.Context(), sid, keyARN); existing != nil {
				for _, st := range existing.Statement {
					if strings.HasPrefix(st.Sid, "arena-kms-grant-") {
						doc.Statement = append(doc.Statement, st)
					}
				}
			}
			if err := g.iamStore.SetResourcePolicy(r.Context(), sid, keyARN, doc); err != nil {
				writeProtocolError(w, "json-1.1", http.StatusInternalServerError, "InternalError", err.Error())
				return true, nil
			}
			g.eval.Invalidate(sid)
			w.Header().Set("Content-Type", "application/x-amz-json-1.1")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
			return true, nil
		case "GetKeyPolicy":
			var payload struct {
				KeyId string `json:"KeyId"`
			}
			_ = json.Unmarshal(p.RawBody, &payload)
			keyARN := payload.KeyId
			if strings.HasPrefix(keyARN, "arn:") {
				parts := strings.Split(keyARN, ":")
				if len(parts) < 5 || parts[4] == "" || parts[4] != accountID {
					writeProtocolError(w, "json-1.1", http.StatusForbidden, "AccessDeniedException", "cross-account KMS key policy access is not allowed")
					return true, nil
				}
			} else {
				keyARN = fmt.Sprintf("arn:aws:kms:%s:%s:key/%s", p.Region, accountID, payload.KeyId)
			}
			doc, _ := g.iamStore.GetResourcePolicy(r.Context(), sid, keyARN)
			if doc == nil {
				doc = &iam.PolicyDoc{Version: "2012-10-17", Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "arn:aws:iam::" + accountID + ":root"}, Action: iam.StringOrSlice{"kms:*"}, Resource: iam.StringOrSlice{"*"}}}}
			} else {
				filtered := make([]iam.Statement, 0, len(doc.Statement))
				for _, st := range doc.Statement {
					if !strings.HasPrefix(st.Sid, "arena-kms-grant-") {
						filtered = append(filtered, st)
					}
				}
				cp := *doc
				cp.Statement = filtered
				doc = &cp
			}
			raw, _ := json.Marshal(doc)
			w.Header().Set("Content-Type", "application/x-amz-json-1.1")
			_ = json.NewEncoder(w).Encode(map[string]string{"Policy": string(raw)})
			return true, nil
		}
	}
	// Mirror SQS / SNS resource policies into Go's authoritative resource policy overlay
	// only after the emulator/handler succeeds (HTTP < 400).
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
		} else if vals, err := parseFormOrQuery(p, r); err == nil {
			qURL = vals.Get("QueueUrl")
			for i := 1; i <= 100; i++ {
				if vals.Get(fmt.Sprintf("Attribute.%d.Name", i)) == "Policy" {
					polStr = vals.Get(fmt.Sprintf("Attribute.%d.Value", i))
					hasPol = true
					break
				}
			}
		}
		if hasPol && qURL != "" {
			qRegion, qAcct, qName := parseSQSQueueURL(qURL, p.Region, accountID)
			if qName != "" {
				arn := fmt.Sprintf("arn:aws:sqs:%s:%s:%s", qRegion, qAcct, qName)
				if strings.TrimSpace(polStr) == "" {
					ctx := r.Context()
					return false, func() {
						_ = g.iamStore.DeleteResourcePolicy(ctx, sid, arn)
						g.eval.Invalidate(sid)
					}
				}
				var doc iam.PolicyDoc
				if json.Unmarshal([]byte(polStr), &doc) == nil {
					ctx := r.Context()
					return false, func() {
						_ = g.iamStore.SetResourcePolicy(ctx, sid, arn, doc)
						g.eval.Invalidate(sid)
					}
				}
			}
		}
	}
	if p.Service == "sns" && p.Operation == "SetTopicAttributes" {
		if vals, err := parseFormOrQuery(p, r); err == nil && vals.Get("AttributeName") == "Policy" {
			topicARN := vals.Get("TopicArn")
			polStr := vals.Get("AttributeValue")
			if topicARN != "" {
				parts := strings.Split(topicARN, ":")
				if len(parts) >= 5 && (parts[4] == "" || parts[4] == "*") {
					parts[4] = accountID
					topicARN = strings.Join(parts, ":")
				}
				if strings.TrimSpace(polStr) == "" {
					ctx := r.Context()
					return false, func() {
						_ = g.iamStore.DeleteResourcePolicy(ctx, sid, topicARN)
						g.eval.Invalidate(sid)
					}
				}
				var doc iam.PolicyDoc
				if json.Unmarshal([]byte(polStr), &doc) == nil {
					ctx := r.Context()
					return false, func() {
						_ = g.iamStore.SetResourcePolicy(ctx, sid, topicARN, doc)
						g.eval.Invalidate(sid)
					}
				}
			}
		}
	}
	if p.Service == "secretsmanager" {
		switch p.Operation {
		case "PutResourcePolicy":
			var body struct {
				SecretId       string `json:"SecretId"`
				ResourcePolicy string `json:"ResourcePolicy"`
			}
			if json.Unmarshal(p.RawBody, &body) == nil && body.SecretId != "" && body.ResourcePolicy != "" {
				secARN := body.SecretId
				if strings.HasPrefix(secARN, "arn:") {
					parts := strings.Split(secARN, ":")
					if len(parts) < 5 || parts[4] == "" || parts[4] != accountID {
						writeProtocolError(w, "json-1.1", http.StatusForbidden, "AccessDeniedException", "cross-account Secrets Manager resource policy modification is not allowed")
						return true, nil
					}
				} else {
					secARN = fmt.Sprintf("arn:aws:secretsmanager:%s:%s:secret:%s", p.Region, accountID, body.SecretId)
				}
				var doc iam.PolicyDoc
				if json.Unmarshal([]byte(body.ResourcePolicy), &doc) == nil {
					ctx := r.Context()
					baseARN := normalizeSecretsManagerARN(secARN)
					return false, func() {
						_ = g.iamStore.SetResourcePolicy(ctx, sid, secARN, doc)
						if baseARN != "" && baseARN != secARN {
							_ = g.iamStore.SetResourcePolicy(ctx, sid, baseARN, doc)
						}
						g.eval.Invalidate(sid)
					}
				}
			}
		case "DeleteResourcePolicy":
			var body struct {
				SecretId string `json:"SecretId"`
			}
			if json.Unmarshal(p.RawBody, &body) == nil && body.SecretId != "" {
				secARN := body.SecretId
				if strings.HasPrefix(secARN, "arn:") {
					parts := strings.Split(secARN, ":")
					if len(parts) < 5 || parts[4] == "" || parts[4] != accountID {
						writeProtocolError(w, "json-1.1", http.StatusForbidden, "AccessDeniedException", "cross-account Secrets Manager resource policy modification is not allowed")
						return true, nil
					}
				} else {
					secARN = fmt.Sprintf("arn:aws:secretsmanager:%s:%s:secret:%s", p.Region, accountID, body.SecretId)
				}
				ctx := r.Context()
				baseARN := normalizeSecretsManagerARN(secARN)
				return false, func() {
					_ = g.iamStore.DeleteResourcePolicy(ctx, sid, secARN)
					if baseARN != "" && baseARN != secARN {
						_ = g.iamStore.DeleteResourcePolicy(ctx, sid, baseARN)
					}
					g.eval.Invalidate(sid)
				}
			}
		}
	}
	if p.Service == "events" {
		switch p.Operation {
		case "PutPermission":
			var body struct {
				EventBusName string `json:"EventBusName"`
				Policy       string `json:"Policy"`
				StatementId  string `json:"StatementId"`
				Action       string `json:"Action"`
				Principal    string `json:"Principal"`
				Condition    struct {
					Type  string `json:"Type"`
					Key   string `json:"Key"`
					Value string `json:"Value"`
				} `json:"Condition"`
			}
			if json.Unmarshal(p.RawBody, &body) == nil {
				busName := body.EventBusName
				if busName == "" {
					busName = "default"
				}
				busARN := busName
				if strings.HasPrefix(busARN, "arn:") {
					parts := strings.Split(busARN, ":")
					if len(parts) < 5 || parts[4] == "" || parts[4] != accountID {
						writeProtocolError(w, "json-1.1", http.StatusForbidden, "AccessDeniedException", "cross-account EventBridge bus permission modification is not allowed")
						return true, nil
					}
				} else {
					busARN = fmt.Sprintf("arn:aws:events:%s:%s:event-bus/%s", p.Region, accountID, busName)
				}
				if body.Policy != "" {
					var doc iam.PolicyDoc
					if json.Unmarshal([]byte(body.Policy), &doc) == nil {
						ctx := r.Context()
						return false, func() {
							_ = g.iamStore.SetResourcePolicy(ctx, sid, busARN, doc)
							g.eval.Invalidate(sid)
						}
					}
				} else if body.StatementId != "" {
					if strings.TrimSpace(body.Principal) == "" {
						writeProtocolError(w, "json-1.1", http.StatusBadRequest, "InvalidParameterException", "Principal is required when Policy is not provided")
						return true, nil
					}
					act := body.Action
					if act == "" {
						act = "events:PutEvents"
					}
					st := iam.Statement{
						Sid:       body.StatementId,
						Effect:    "Allow",
						Principal: map[string]any{"AWS": body.Principal},
						Action:    iam.StringOrSlice{act},
						Resource:  iam.StringOrSlice{busARN},
					}
					if body.Condition.Type != "" && body.Condition.Key != "" {
						st.Condition = map[string]map[string]any{
							body.Condition.Type: {body.Condition.Key: body.Condition.Value},
						}
					}
					ctx := r.Context()
					return false, func() {
						doc, _ := g.iamStore.GetResourcePolicy(ctx, sid, busARN)
						if doc == nil {
							doc = &iam.PolicyDoc{Version: "2012-10-17"}
						}
						kept := make([]iam.Statement, 0, len(doc.Statement)+1)
						for _, existing := range doc.Statement {
							if existing.Sid != st.Sid {
								kept = append(kept, existing)
							}
						}
						doc.Statement = append(kept, st)
						_ = g.iamStore.SetResourcePolicy(ctx, sid, busARN, *doc)
						g.eval.Invalidate(sid)
					}
				}
			}
		case "RemovePermission":
			var body struct {
				EventBusName         string `json:"EventBusName"`
				StatementId          string `json:"StatementId"`
				RemoveAllPermissions bool   `json:"RemoveAllPermissions"`
			}
			if json.Unmarshal(p.RawBody, &body) == nil {
				busName := body.EventBusName
				if busName == "" {
					busName = "default"
				}
				busARN := busName
				if strings.HasPrefix(busARN, "arn:") {
					parts := strings.Split(busARN, ":")
					if len(parts) < 5 || parts[4] == "" || parts[4] != accountID {
						writeProtocolError(w, "json-1.1", http.StatusForbidden, "AccessDeniedException", "cross-account EventBridge bus permission modification is not allowed")
						return true, nil
					}
				} else {
					busARN = fmt.Sprintf("arn:aws:events:%s:%s:event-bus/%s", p.Region, accountID, busName)
				}
				ctx := r.Context()
				if body.RemoveAllPermissions {
					return false, func() {
						_ = g.iamStore.DeleteResourcePolicy(ctx, sid, busARN)
						g.eval.Invalidate(sid)
					}
				}
				if body.StatementId != "" {
					return false, func() {
						doc, _ := g.iamStore.GetResourcePolicy(ctx, sid, busARN)
						if doc == nil {
							return
						}
						kept := make([]iam.Statement, 0, len(doc.Statement))
						for _, existing := range doc.Statement {
							if existing.Sid != body.StatementId {
								kept = append(kept, existing)
							}
						}
						if len(kept) == 0 {
							_ = g.iamStore.DeleteResourcePolicy(ctx, sid, busARN)
						} else {
							doc.Statement = kept
							_ = g.iamStore.SetResourcePolicy(ctx, sid, busARN, *doc)
						}
						g.eval.Invalidate(sid)
					}
				}
			}
		}
	}
	if p.Service == "logs" {
		switch p.Operation {
		case "PutResourcePolicy":
			var body struct {
				PolicyName     string `json:"policyName"`
				PolicyDocument string `json:"policyDocument"`
			}
			if json.Unmarshal(p.RawBody, &body) == nil && body.PolicyName != "" && body.PolicyDocument != "" {
				polARN := fmt.Sprintf("arn:aws:logs:%s:%s:resource-policy:%s", p.Region, accountID, body.PolicyName)
				var doc iam.PolicyDoc
				if json.Unmarshal([]byte(body.PolicyDocument), &doc) == nil {
					ctx := r.Context()
					return false, func() {
						_ = g.iamStore.SetResourcePolicy(ctx, sid, polARN, doc)
						g.eval.Invalidate(sid)
					}
				}
			}
		case "DeleteResourcePolicy":
			var body struct {
				PolicyName string `json:"policyName"`
			}
			if json.Unmarshal(p.RawBody, &body) == nil && body.PolicyName != "" {
				polARN := fmt.Sprintf("arn:aws:logs:%s:%s:resource-policy:%s", p.Region, accountID, body.PolicyName)
				ctx := r.Context()
				return false, func() {
					_ = g.iamStore.DeleteResourcePolicy(ctx, sid, polARN)
					g.eval.Invalidate(sid)
				}
			}
		}
	}
	return false, nil
}

func isAWSAccountID(s string) bool {
	if len(s) != 12 {
		return false
	}
	for i := 0; i < 12; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func parseFormOrQuery(p *ParsedRequest, r *http.Request) (url.Values, error) {
	if len(bytes.TrimSpace(p.RawBody)) > 0 {
		return url.ParseQuery(string(p.RawBody))
	}
	return url.ParseQuery(r.URL.RawQuery)
}

func extractSQSQueueURLFromBody(p *ParsedRequest, r *http.Request) string {
	if p.Protocol == "json-1.1" {
		var body struct {
			QueueUrl string `json:"QueueUrl"`
		}
		if json.Unmarshal(p.RawBody, &body) == nil {
			return body.QueueUrl
		}
		return ""
	}
	if vals, err := parseFormOrQuery(p, r); err == nil {
		return vals.Get("QueueUrl")
	}
	return ""
}

func parseSQSQueueURL(qURL, fallbackRegion, fallbackAccount string) (region, accountID, queueName string) {
	region = fallbackRegion
	accountID = fallbackAccount
	u, err := url.Parse(qURL)
	if err != nil {
		queueName = qURL[strings.LastIndex(qURL, "/")+1:]
		return
	}
	host := u.Hostname()
	if strings.HasPrefix(host, "sqs.") && strings.Contains(host, ".amazonaws.com") {
		rest := strings.TrimPrefix(host, "sqs.")
		if r, _, ok := strings.Cut(rest, "."); ok && r != "" {
			region = r
		}
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segs) == 0 || segs[len(segs)-1] == "" {
		return
	}
	queueName = segs[len(segs)-1]
	if len(segs) >= 2 && isAWSAccountID(segs[len(segs)-2]) {
		accountID = segs[len(segs)-2]
	}
	if len(segs) >= 4 && segs[0] == "queue" && segs[1] != "" {
		region = segs[1]
	}
	return
}

func extractTargetAccount(resARN, fallbackAccount string, s3OwnerLookup func(bucket string) string) string {
	if strings.HasPrefix(resARN, "arn:aws:s3:::") && s3OwnerLookup != nil {
		rest := strings.TrimPrefix(resARN, "arn:aws:s3:::")
		bucket, _, _ := strings.Cut(rest, "/")
		if bucket != "" {
			if owner := s3OwnerLookup(bucket); owner != "" {
				return owner
			}
		}
		return fallbackAccount
	}
	if strings.HasPrefix(resARN, "arn:") {
		parts := strings.Split(resARN, ":")
		if len(parts) >= 5 && parts[4] != "" && parts[4] != "*" && parts[4] != "aws" {
			return parts[4]
		}
	}
	return fallbackAccount
}

func (g *Gateway) lookupS3BucketOwner(ctx context.Context, sid, callerAcct, bucket string) string {
	if g.iamStore == nil || bucket == "" {
		return callerAcct
	}
	if callerAcct != "" {
		if doc, _ := g.iamStore.GetResourcePolicy(ctx, sid, fmt.Sprintf("arn:aws:s3::%s:%s", callerAcct, bucket)); doc != nil {
			return callerAcct
		}
	}
	all, err := g.iamStore.ListResourcePolicies(ctx, sid)
	if err != nil {
		return callerAcct
	}
	suffix := ":" + bucket
	owner := ""
	for arn := range all {
		if !strings.HasPrefix(arn, "arn:aws:s3::") || strings.HasPrefix(arn, "arn:aws:s3:::") {
			continue
		}
		if !strings.HasSuffix(arn, suffix) {
			continue
		}
		rest := strings.TrimPrefix(arn, "arn:aws:s3::")
		acct, b, ok := strings.Cut(rest, ":")
		if !ok || b != bucket || acct == "" {
			continue
		}
		if owner != "" && owner != acct {
			// Ambiguous across multiple accounts; fall back to caller account.
			return callerAcct
		}
		owner = acct
	}
	if owner != "" {
		return owner
	}
	return callerAcct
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
		writeProtocolError(w, p.Protocol, http.StatusBadGateway, "EmulatorUnavailable", "managed Floci emulator instance not running")
		return
	}
	signAK := inst.AccessKeyID
	if isAWSAccountID(accountID) {
		signAK = accountID
	}
	signSK := inst.SecretAccessKey
	if signSK == "" {
		signSK = emulator.DefaultFlociSecret
	}
	g.syncExecutionRolesToEmulator(r.Context(), r, inst, p, sid, accountID, body)
	g.syncBucketPoliciesToEmulator(r.Context(), inst, p, sid, accountID, body)
	skipRewrite := isS3ObjectDataOp(p)
	isCBOR := p.Protocol == smithyRPCV2CBORProtocol
	normBody := body
	if !skipRewrite && !isCBOR {
		normBody = g.syncAndRewriteNetworkRequest(r.Context(), inst, p, sid, accountID, normBody)
	}

	reqPath := r.URL.EscapedPath()
	if reqPath == "" {
		reqPath = "/"
	}
	rawQuery := stripSigV4QueryParams(r.URL.RawQuery)
	if !isCBOR && p.Service == "s3" && p.IsVirtualHosted && p.Bucket != "" {
		if !strings.HasPrefix(reqPath, "/") {
			reqPath = "/" + reqPath
		}
		reqPath = "/" + url.PathEscape(p.Bucket) + reqPath
	}
	reqURI := reqPath
	if rawQuery != "" {
		reqURI += "?" + rawQuery
	}

	targetURL := strings.TrimRight(inst.BaseURL, "/") + reqURI
	outReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, bytes.NewReader(normBody))
	if err != nil {
		writeProtocolError(w, p.Protocol, http.StatusInternalServerError, "InternalError", err.Error())
		return
	}
	outReq.ContentLength = int64(len(normBody))
	for k, vals := range r.Header {
		lk := strings.ToLower(k)
		switch lk {
		case "authorization", "host", "content-length", "x-amz-date", "x-amz-security-token", "x-amz-content-sha256", "x-arena-session", "x-arena-source-vpce":
			continue
		case "x-amz-sdk-checksum-algorithm":
			if isChunked {
				continue
			}
		case "content-encoding", "x-amz-decoded-content-length", "x-amz-trailer", "transfer-encoding":
			if isChunked {
				continue
			}
		}
		for _, v := range vals {
			outReq.Header.Add(k, v)
		}
	}
	SignRequestV4(outReq, normBody, signAK, signSK, p.Region, p.Service, time.Now().UTC())

	client := g.emulatorClient(inst.ContainerID, inst.CAPEM)
	resp, err := client.Do(outReq)
	if err != nil {
		writeProtocolError(w, p.Protocol, http.StatusBadGateway, "EmulatorError", err.Error())
		return
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if !skipRewrite && !isCBOR {
		origLen := len(respBody)
		rewritten := respBody
		if accountID != "" && accountID != emulatorDefaultAccount && bytes.Contains(rewritten, []byte(emulatorDefaultAccount)) {
			rewritten = NormalizeAccountID(rewritten, resp.Header.Get("Content-Type"), emulatorDefaultAccount, accountID)
			if p.Service == "sqs" {
				rewritten = bytes.ReplaceAll(rewritten, []byte("/"+emulatorDefaultAccount+"/"), []byte("/"+accountID+"/"))
			}
		}
		rewritten = g.rewriteNetworkResponse(inst, p, accountID, rewritten)
		if !bytes.Equal(rewritten, respBody) || len(rewritten) != origLen {
			resp.Header.Del("X-Amz-Crc32")
			resp.Header.Del("Content-Md5")
		}
		respBody = rewritten
	}
	g.mu.RLock()
	rtFn := g.responseTransform
	g.mu.RUnlock()
	if rtFn != nil && !isCBOR {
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

func stripSigV4QueryParams(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return rawQuery
	}
	removed := false
	for k := range q {
		switch strings.ToLower(k) {
		case "x-amz-algorithm", "x-amz-credential", "x-amz-date", "x-amz-expires",
			"x-amz-signedheaders", "x-amz-signature", "x-amz-security-token":
			delete(q, k)
			removed = true
		}
	}
	if !removed {
		return rawQuery
	}
	return q.Encode()
}

func writeServiceProtocolError(w http.ResponseWriter, service, protocol string, status int, code, message string) {
	if protocol == smithyRPCV2CBORProtocol {
		writeCBORError(w, status, code, message)
		return
	}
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

func (g *Gateway) proxyCodeArtifactPassthrough(w http.ResponseWriter, r *http.Request, body []byte) {
	sess := g.sm.Active()
	if sess == nil || sess.Status != arena.StatusReady {
		writeProtocolError(w, "rest-json", http.StatusServiceUnavailable, "SessionUnavailable", "no active AWS Arena session")
		return
	}
	region := "us-east-1"
	if len(sess.Regions) > 0 && sess.Regions[0] != "" {
		region = sess.Regions[0]
	}
	inst, err := g.emu.Ensure(r.Context(), sess.ID, sess.AccountID, region)
	if err != nil || inst == nil {
		writeProtocolError(w, "rest-json", http.StatusBadGateway, "EmulatorUnavailable", "managed Floci emulator instance not running")
		return
	}
	reqURI := r.URL.EscapedPath()
	if r.URL.RawQuery != "" {
		reqURI += "?" + r.URL.RawQuery
	}
	targetURL := strings.TrimRight(inst.BaseURL, "/") + reqURI
	outReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, bytes.NewReader(body))
	if err != nil {
		writeProtocolError(w, "rest-json", http.StatusInternalServerError, "InternalError", err.Error())
		return
	}
	outReq.ContentLength = int64(len(body))
	for k, vals := range r.Header {
		switch strings.ToLower(k) {
		case "host", "content-length", "x-arena-session", "x-arena-source-vpce", "x-arena-real-source-ip", "x-arena-tunnel-token":
			continue
		}
		for _, v := range vals {
			outReq.Header.Add(k, v)
		}
	}
	client := g.emulatorClient(inst.ContainerID, inst.CAPEM)
	resp, err := client.Do(outReq)
	if err != nil {
		writeProtocolError(w, "rest-json", http.StatusBadGateway, "EmulatorError", err.Error())
		return
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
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

func isGlobalService(service string) bool {
	switch service {
	case "iam", "sts", "organizations", "cloudfront", "route53", "controltower",
		"ce", "budgets", "billing", "freetier", "account",
		"globalaccelerator", "cur", "pricing", "bcm-data-exports", "bcm-pricing-calculator":
		return true
	default:
		return false
	}
}

func isWAFv2CloudFront(parsed *ParsedRequest, r *http.Request) bool {
	if parsed == nil || parsed.Service != "wafv2" || parsed.Region != "us-east-1" {
		return false
	}
	var wf struct {
		Scope string `json:"Scope"`
	}
	if len(parsed.RawBody) > 0 && json.Unmarshal(parsed.RawBody, &wf) == nil && wf.Scope != "" {
		return strings.EqualFold(wf.Scope, "CLOUDFRONT")
	}
	return r != nil && strings.EqualFold(r.URL.Query().Get("Scope"), "CLOUDFRONT")
}
