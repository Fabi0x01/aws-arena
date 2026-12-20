package events

import (
	"sync"
	"testing"
	"time"
)

func recvWithTimeout(t *testing.T, ch <-chan Envelope) Envelope {
	t.Helper()
	select {
	case env, ok := <-ch:
		if !ok {
			t.Fatal("channel closed unexpectedly")
		}
		return env
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for event")
		return Envelope{}
	}
}

func assertNoEvent(t *testing.T, ch <-chan Envelope) {
	t.Helper()
	select {
	case env, ok := <-ch:
		if ok {
			t.Fatalf("expected no event, got %+v", env)
		}
	case <-time.After(25 * time.Millisecond):
	}
}

func TestBrokerScoping(t *testing.T) {
	b := NewBroker()
	s1a1, unsub1 := b.Subscribe("s1", "111111111111")
	defer unsub1()
	s1a2, unsub2 := b.Subscribe("s1", "222222222222")
	defer unsub2()
	s1All, unsub3 := b.Subscribe("s1", "")
	defer unsub3()
	s2a1, unsub4 := b.Subscribe("s2", "111111111111")
	defer unsub4()

	if got := b.SubscriberCount("s1"); got != 3 {
		t.Fatalf("SubscriberCount(s1)=%d, want 3", got)
	}
	if got := b.SubscriberCount("s2"); got != 1 {
		t.Fatalf("SubscriberCount(s2)=%d, want 1", got)
	}

	arns := []string{"arn:aws:s3:::demo"}
	b.PublishAudit(AuditEvent{
		SessionID:    "s1",
		AccountID:    "111111111111",
		Region:       "us-east-1",
		Service:      "s3",
		Action:       "s3:PutObject",
		Allowed:      false,
		ErrorCode:    "AccessDenied",
		DenyReason:   "explicit deny",
		ResourceARNs: arns,
	})
	// Mutating caller slice must not affect published event.
	arns[0] = "mutated"

	env := recvWithTimeout(t, s1a1)
	if env.Kind != KindAudit {
		t.Fatalf("kind=%q, want %q", env.Kind, KindAudit)
	}
	ev, ok := env.Data.(AuditEvent)
	if !ok {
		t.Fatalf("unexpected payload type %T", env.Data)
	}
	if ev.ID == 0 || ev.Timestamp == "" || ev.DenyReason != "explicit deny" || ev.ResourceARNs[0] != "arn:aws:s3:::demo" {
		t.Fatalf("unexpected audit event: %+v", ev)
	}
	_ = recvWithTimeout(t, s1All)
	assertNoEvent(t, s1a2)
	assertNoEvent(t, s2a1)

	// Event with empty AccountID fans out to all accounts in matching session only.
	b.PublishResourceChanged(ResourceChangedEvent{
		SessionID: "s1",
		AccountID: "",
		Service:   "ec2",
		Operation: "Reconcile",
	})
	_ = recvWithTimeout(t, s1a1)
	_ = recvWithTimeout(t, s1a2)
	_ = recvWithTimeout(t, s1All)
	assertNoEvent(t, s2a1)
}

func TestBrokerUnsubIdempotent(t *testing.T) {
	b := NewBroker()
	ch, unsub := b.Subscribe("s1", "111111111111")
	if got := b.SubscriberCount("s1"); got != 1 {
		t.Fatalf("SubscriberCount=%d, want 1", got)
	}
	unsub()
	unsub()
	if got := b.SubscriberCount("s1"); got != 0 {
		t.Fatalf("SubscriberCount after unsub=%d, want 0", got)
	}
	if _, ok := <-ch; ok {
		t.Fatal("expected closed channel after unsub")
	}
}

func TestBrokerOverflowEmitsResyncNonBlocking(t *testing.T) {
	b := NewBroker()
	ch, unsub := b.Subscribe("s1", "111111111111")
	defer unsub()

	// Fill buffer to capacity and overflow without blocking.
	for i := 0; i < defaultSubscriberCap+5; i++ {
		b.PublishResourceChanged(ResourceChangedEvent{
			SessionID: "s1",
			AccountID: "111111111111",
			Service:   "ec2",
			Operation: "RunInstances",
		})
	}
	// Drain full buffer.
	for i := 0; i < defaultSubscriberCap; i++ {
		env := recvWithTimeout(t, ch)
		if env.Kind != KindResourceChanged {
			t.Fatalf("item %d kind=%q, want %q", i, env.Kind, KindResourceChanged)
		}
	}
	// Next send must emit resync before the new event.
	b.PublishResourceChanged(ResourceChangedEvent{
		SessionID: "s1",
		AccountID: "111111111111",
		Service:   "vpc",
		Operation: "CreateVpc",
	})
	first := recvWithTimeout(t, ch)
	if first.Kind != KindResync {
		t.Fatalf("expected resync after overflow, got %q", first.Kind)
	}
	second := recvWithTimeout(t, ch)
	if second.Kind != KindResourceChanged {
		t.Fatalf("expected trailing resource_changed, got %q", second.Kind)
	}
	rc := second.Data.(ResourceChangedEvent)
	if rc.Service != "vpc" || rc.Operation != "CreateVpc" {
		t.Fatalf("unexpected trailing event: %+v", rc)
	}
}

func TestBrokerBroadcastSessionExpired(t *testing.T) {
	b := NewBroker()
	s1a1, unsub1 := b.Subscribe("s1", "111111111111")
	defer unsub1()
	s1a2, unsub2 := b.Subscribe("s1", "222222222222")
	defer unsub2()
	s2, unsub3 := b.Subscribe("s2", "111111111111")
	defer unsub3()

	b.BroadcastSessionExpired("s1", "paused")

	for name, ch := range map[string]<-chan Envelope{"s1a1": s1a1, "s1a2": s1a2} {
		env := recvWithTimeout(t, ch)
		if env.Kind != KindSessionExpired {
			t.Fatalf("%s kind=%q, want %q", name, env.Kind, KindSessionExpired)
		}
		se, ok := env.Data.(SessionExpiredEvent)
		if !ok || se.SessionID != "s1" || se.Reason != "paused" || se.Timestamp == "" {
			t.Fatalf("%s unexpected payload: %+v", name, env.Data)
		}
	}
	assertNoEvent(t, s2)
}

func TestIsReadOnlyOperation(t *testing.T) {
	readOnly := []string{
		"GetObject", "ListBuckets", "DescribeInstances", "HeadBucket",
		"LookupEvents", "SearchResources", "BatchGetItem", "CheckPermission",
		"SimulatePrincipalPolicy", "ValidateTemplate", "TestMetricFilter",
	}
	for _, op := range readOnly {
		if !IsReadOnlyOperation(op) {
			t.Errorf("IsReadOnlyOperation(%q)=false, want true", op)
		}
	}
	mutations := []string{
		"", "PutObject", "CreateVpc", "DeleteBucket", "UpdateService",
		"RunInstances", "StopTask", "AssumeRole", "SendMessage", "Invoke",
	}
	for _, op := range mutations {
		if IsReadOnlyOperation(op) {
			t.Errorf("IsReadOnlyOperation(%q)=true, want false", op)
		}
	}
}

func TestBrokerConcurrentRace(t *testing.T) {
	b := NewBroker()
	var wg sync.WaitGroup

	// Concurrent subscribers.
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			acct := "111111111111"
			if idx%2 == 1 {
				acct = "222222222222"
			}
			ch, unsub := b.Subscribe("s1", acct)
			done := make(chan struct{})
			go func() {
				defer close(done)
				for range ch {
				}
			}()
			time.Sleep(10 * time.Millisecond)
			unsub()
			unsub()
			<-done
		}(i)
	}

	// Concurrent publishers.
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				b.PublishAudit(AuditEvent{SessionID: "s1", AccountID: "111111111111", Service: "s3", Action: "s3:PutObject"})
				b.PublishResourceChanged(ResourceChangedEvent{SessionID: "s1", Service: "ec2", Operation: "RunInstances"})
				_ = b.SubscriberCount("s1")
			}
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 10; j++ {
			b.BroadcastSessionExpired("s1", "stopped")
			time.Sleep(time.Millisecond)
		}
	}()

	wg.Wait()
	if got := b.SubscriberCount("s1"); got != 0 {
		t.Fatalf("expected 0 subscribers after race test, got %d", got)
	}
}

func TestBrokerAuditEmptyAccountFailsClosedAndExpiredEvictsFullBuffer(t *testing.T) {
	b := NewBroker()
	acctCh, unsubAcct := b.Subscribe("s-1", "111111111111")
	defer unsubAcct()
	allCh, unsubAll := b.Subscribe("s-1", "")
	defer unsubAll()

	// Empty AccountID audit event must NOT leak to account-scoped subscriber.
	b.PublishAudit(AuditEvent{SessionID: "s-1", AccountID: "", Action: "s3:ListBuckets"})
	select {
	case env := <-acctCh:
		t.Fatalf("expected empty-account audit event not to leak to acct subscriber, got %+v", env)
	default:
	}
	select {
	case env := <-allCh:
		if env.Kind != KindAudit {
			t.Fatalf("expected wildcard subscriber to receive audit event, got %s", env.Kind)
		}
	default:
		t.Fatal("expected wildcard subscriber to receive audit event")
	}

	// Fill subscriber buffer completely, then verify BroadcastSessionExpired still delivers.
	for i := 0; i < defaultSubscriberCap+10; i++ {
		b.PublishAudit(AuditEvent{SessionID: "s-1", AccountID: "111111111111", Action: "s3:PutObject"})
	}
	b.BroadcastSessionExpired("s-1", "stopped")

	sawExpired := false
	for {
		select {
		case env := <-acctCh:
			if env.Kind == KindSessionExpired {
				sawExpired = true
			}
		default:
			if !sawExpired {
				t.Fatal("expected session_expired to be delivered even when subscriber buffer was full")
			}
			return
		}
	}
}

func TestBrokerCloseUnblocksSubscribers(t *testing.T) {
	b := NewBroker()
	ch1, unsub1 := b.Subscribe("s1", "111111111111")
	defer unsub1()
	ch2, unsub2 := b.Subscribe("s2", "")
	defer unsub2()

	var wg sync.WaitGroup
	for _, ch := range []<-chan Envelope{ch1, ch2} {
		wg.Add(1)
		go func(c <-chan Envelope) {
			defer wg.Done()
			for range c {
			}
		}(ch)
	}

	b.Close()
	// Calling Close and unsub repeatedly must be safe.
	b.Close()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for broker subscribers to unblock on Close")
	}

	if got := b.SubscriberCount("s1"); got != 0 {
		t.Fatalf("SubscriberCount(s1)=%d after Close, want 0", got)
	}
	ch3, unsub3 := b.Subscribe("s3", "111111111111")
	defer unsub3()
	if _, ok := <-ch3; ok {
		t.Fatal("expected post-Close Subscribe channel to be closed immediately")
	}
}
