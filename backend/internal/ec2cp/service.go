package ec2cp

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

// RAMShareResolver allows ec2cp to resolve cross-account RAM-shared Subnets and Transit Gateways.
type RAMShareResolver interface {
	SharedResourceARNs(ctx context.Context, sid, callerAcct, region, resourceType string) []string
	IsSharedWith(ctx context.Context, sid, resourceARN, callerAcct string) bool
}

type Service struct {
	store     *Store
	iamStore  *iam.Store
	eval      *iam.Evaluator
	hostCIDRs func(ctx context.Context) ([]string, error)
	ramMu     sync.RWMutex
	ram       RAMShareResolver
	events    chan ReconcileEvent
	mu        sync.Mutex

	rebootHook          func(ctx context.Context, sessionID string, inst Instance) error
	consoleOutputHook   func(ctx context.Context, sessionID string, inst Instance) (string, error)
	createImageHook     func(ctx context.Context, sessionID string, inst Instance, amiID string) (string, error)
	removeImageHook     func(ctx context.Context, dockerImage string) error
	volumeEnsureHook    func(ctx context.Context, sessionID, volID string) error
	volumeRemoveHook    func(ctx context.Context, sessionID, volID string) error
	snapshotCreateHook  func(ctx context.Context, sessionID, volID, snapID string) error
	snapshotCopyHook    func(ctx context.Context, sessionID, srcSnapID, dstSnapID string) error
	snapshotRestoreHook func(ctx context.Context, sessionID, snapID, volID string) error
	snapshotRemoveHook  func(ctx context.Context, sessionID, snapID string) error
}

func NewService(store *Store, iamStore *iam.Store, eval *iam.Evaluator, hostCIDRs func(ctx context.Context) ([]string, error)) *Service {
	return &Service{
		store:     store,
		iamStore:  iamStore,
		eval:      eval,
		hostCIDRs: hostCIDRs,
		events:    make(chan ReconcileEvent, 256),
	}
}

func (s *Service) SetRAMShareResolver(r RAMShareResolver) {
	s.ramMu.Lock()
	defer s.ramMu.Unlock()
	s.ram = r
}

func (s *Service) ramResolver() RAMShareResolver {
	s.ramMu.RLock()
	defer s.ramMu.RUnlock()
	return s.ram
}

func (s *Service) isResourceSharedWith(ctx context.Context, sid, arn, callerAcct string) bool {
	r := s.ramResolver()
	if r == nil || arn == "" || callerAcct == "" {
		return false
	}
	return r.IsSharedWith(ctx, sid, arn, callerAcct)
}

func ec2ARN(region, accountID, resourceType, id string) string {
	return fmt.Sprintf("arn:aws:ec2:%s:%s:%s/%s", region, accountID, resourceType, id)
}

func (s *Service) SetRebootHook(fn func(ctx context.Context, sessionID string, inst Instance) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rebootHook = fn
}

func (s *Service) SetConsoleOutputHook(fn func(ctx context.Context, sessionID string, inst Instance) (string, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.consoleOutputHook = fn
}

func (s *Service) SetCreateImageHook(fn func(ctx context.Context, sessionID string, inst Instance, amiID string) (string, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.createImageHook = fn
}

func (s *Service) SetRemoveImageHook(fn func(ctx context.Context, dockerImage string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeImageHook = fn
}

func (s *Service) SetVolumeEnsureHook(fn func(ctx context.Context, sessionID, volID string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.volumeEnsureHook = fn
}

func (s *Service) SetVolumeRemoveHook(fn func(ctx context.Context, sessionID, volID string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.volumeRemoveHook = fn
}

func (s *Service) SetSnapshotCreateHook(fn func(ctx context.Context, sessionID, volID, snapID string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshotCreateHook = fn
}

func (s *Service) SetSnapshotCopyHook(fn func(ctx context.Context, sessionID, srcSnapID, dstSnapID string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshotCopyHook = fn
}

func (s *Service) SetSnapshotRestoreHook(fn func(ctx context.Context, sessionID, snapID, volID string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshotRestoreHook = fn
}

func (s *Service) SetSnapshotRemoveHook(fn func(ctx context.Context, sessionID, snapID string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshotRemoveHook = fn
}

func (s *Service) Events() <-chan ReconcileEvent {
	return s.events
}

func (s *Service) emit(sessionID, kind, resourceID string) {
	select {
	case s.events <- ReconcileEvent{SessionID: sessionID, Kind: kind, ResourceID: resourceID, Timestamp: time.Now().UTC()}:
	default:
	}
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if err := r.ParseForm(); err != nil {
		return false
	}
	if s.handleVPCAndNet(w, r, p, caller) {
		return true
	}
	if s.handleVPCE(w, r, p, caller) {
		return true
	}
	if s.handleInstances(w, r, p, caller) {
		return true
	}
	if s.handleEC2Extras(w, r, p, caller) {
		return true
	}
	if s.handleEBSAndTags(w, r, p, caller) {
		return true
	}
	if s.handleLaunchTemplates(w, r, p, caller) {
		return true
	}
	if s.handleTransitGateway(w, r, p, caller) {
		return true
	}
	if s.handleNetworkInsights(w, r, p, caller) {
		return true
	}
	if s.handleVPN(w, r, p, caller) {
		return true
	}
	if s.handlePrefixLists(w, r, p, caller) {
		return true
	}
	return false
}

func xmlEsc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func writeEC2XML(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(xml.Header + body))
}

func writeEC2Error(w http.ResponseWriter, status int, code, msg string) {
	writeEC2XML(w, status, fmt.Sprintf(`<Response><Errors><Error><Code>%s</Code><Message>%s</Message></Error></Errors><RequestID>req-ec2</RequestID></Response>`, xmlEsc(code), xmlEsc(msg)))
}
