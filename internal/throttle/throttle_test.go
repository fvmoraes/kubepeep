package throttle

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"k8s.io/client-go/util/flowcontrol"
)

type fakeCallerKey struct{}

func withFakeCaller(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, fakeCallerKey{}, id)
}

// recordingLimiter admits one waiter at a time in inner-arrival order and
// reports which caller entered, so tests observe exactly what the gate lets
// through and when.
type recordingLimiter struct {
	mu      sync.Mutex
	entered chan string
	history []string
	gates   map[string]chan struct{}
}

func newRecordingLimiter() *recordingLimiter {
	return &recordingLimiter{entered: make(chan string, 16), gates: map[string]chan struct{}{}}
}

func (limiter *recordingLimiter) Wait(ctx context.Context) error {
	id, _ := ctx.Value(fakeCallerKey{}).(string)
	limiter.mu.Lock()
	release := make(chan struct{})
	limiter.gates[id] = release
	limiter.history = append(limiter.history, id)
	limiter.mu.Unlock()
	limiter.entered <- id
	<-release
	return nil
}

func (limiter *recordingLimiter) release(id string) {
	limiter.mu.Lock()
	release := limiter.gates[id]
	delete(limiter.gates, id)
	limiter.mu.Unlock()
	close(release)
}

func (limiter *recordingLimiter) enteredCalls() []string {
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	return append([]string(nil), limiter.history...)
}

func (limiter *recordingLimiter) TryAccept() bool { return true }
func (limiter *recordingLimiter) Accept()         {}
func (limiter *recordingLimiter) Stop()           {}
func (limiter *recordingLimiter) QPS() float32    { return 0 }

func waitForEntered(t *testing.T, limiter *recordingLimiter, want string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case id := <-limiter.entered:
			if id == want {
				return
			}
		case <-deadline:
			t.Fatalf("caller %s never entered the limiter; entered so far: %v", want, limiter.enteredCalls())
		}
	}
}

func assertNotEntered(t *testing.T, limiter *recordingLimiter, absent string) {
	t.Helper()
	synctest.Wait()
	for _, id := range limiter.enteredCalls() {
		if id == absent {
			t.Fatalf("caller %s entered before every earlier interactive waiter", absent)
		}
	}
}

// The initial watch snapshot starts its LIST fan-out first; when the first
// page arrives it must be served by the shared limiter before the remaining
// background waits, otherwise the first-page commit queues behind the whole
// snapshot (incident PH3-1500).
func TestGateServesInteractiveBeforeQueuedBackground(t *testing.T) {
	synctest.Test(t, checkPriority)
}

func checkPriority(t *testing.T) {
	limiter := newRecordingLimiter()
	gate := NewGate(limiter)
	background := func(id string) context.Context {
		return WithThrottleClass(withFakeCaller(context.Background(), id), Background)
	}
	interactive := func(id string) context.Context {
		return WithThrottleClass(withFakeCaller(context.Background(), id), Interactive)
	}

	backgroundErrors := make(chan error, 2)
	go func() { backgroundErrors <- gate.Wait(background("bg-1")) }()
	waitForEntered(t, limiter, "bg-1")

	go func() { backgroundErrors <- gate.Wait(background("bg-2")) }()
	synctest.Wait()
	interactiveErrors := make(chan error, 1)
	go func() { interactiveErrors <- gate.Wait(interactive("in-1")) }()

	// bg-1 holds admission; bg-2 and in-1 are queued. The gate must not let
	// the background waiter that arrived earlier jump the interactive one.
	assertNotEntered(t, limiter, "bg-2")
	assertNotEntered(t, limiter, "in-1")

	limiter.release("bg-1")
	waitForEntered(t, limiter, "in-1")
	assertNotEntered(t, limiter, "bg-2")

	limiter.release("in-1")
	waitForEntered(t, limiter, "bg-2")
	limiter.release("bg-2")

	if err := <-interactiveErrors; err != nil {
		t.Fatalf("interactive wait failed: %v", err)
	}
	for range 2 {
		if err := <-backgroundErrors; err != nil {
			t.Fatalf("background waits failed: %v", err)
		}
	}
}

// Unmarked requests keep the interactive class: only explicitly background
// work yields to later interactive arrivals.
func TestGateDefaultsToInteractive(t *testing.T) {
	synctest.Test(t, checkDefaultClass)
}

func checkDefaultClass(t *testing.T) {
	limiter := newRecordingLimiter()
	gate := NewGate(limiter)
	unmarked := func(id string) context.Context { return withFakeCaller(context.Background(), id) }

	firstErrors := make(chan error, 1)
	go func() { firstErrors <- gate.Wait(unmarked("first")) }()
	waitForEntered(t, limiter, "first")

	backgroundErrors := make(chan error, 1)
	go func() { backgroundErrors <- gate.Wait(WithThrottleClass(unmarked("bg"), Background)) }()
	synctest.Wait()
	markedErrors := make(chan error, 1)
	go func() { markedErrors <- gate.Wait(WithThrottleClass(unmarked("marked"), Interactive)) }()
	synctest.Wait()

	limiter.release("first")
	waitForEntered(t, limiter, "marked")
	assertNotEntered(t, limiter, "bg")
	limiter.release("marked")
	waitForEntered(t, limiter, "bg")
	limiter.release("bg")

	if err := <-firstErrors; err != nil {
		t.Fatal(err)
	}
	if err := <-markedErrors; err != nil {
		t.Fatalf("marked interactive wait failed: %v", err)
	}
	if err := <-backgroundErrors; err != nil {
		t.Fatalf("background wait failed: %v", err)
	}
}

// A cancelled waiter leaves its queue without wedging admission.
func TestGateCancelledWaiterDoesNotWedgeQueue(t *testing.T) {
	synctest.Test(t, checkCancelledWaiter)
}

func checkCancelledWaiter(t *testing.T) {
	limiter := newRecordingLimiter()
	gate := NewGate(limiter)

	holderErrors := make(chan error, 1)
	holderCtx, cancelHolder := context.WithCancel(WithThrottleClass(withFakeCaller(context.Background(), "holder"), Background))
	defer cancelHolder()
	go func() { holderErrors <- gate.Wait(holderCtx) }()
	waitForEntered(t, limiter, "holder")

	cancelledCtx, cancelWaiter := context.WithCancel(WithThrottleClass(withFakeCaller(context.Background(), "cancelled"), Interactive))
	waiterErrors := make(chan error, 1)
	go func() { waiterErrors <- gate.Wait(cancelledCtx) }()
	synctest.Wait()
	cancelWaiter()
	backgroundErrors := make(chan error, 1)
	go func() {
		backgroundErrors <- gate.Wait(WithThrottleClass(withFakeCaller(context.Background(), "bg"), Background))
	}()

	synctest.Wait()
	limiter.release("holder")
	waitForEntered(t, limiter, "bg")
	limiter.release("bg")

	if err := <-holderErrors; err != nil {
		t.Fatalf("holder wait failed: %v", err)
	}
	if err := <-backgroundErrors; err != nil {
		t.Fatalf("background wait failed: %v", err)
	}
	select {
	case err := <-waiterErrors:
		if err == nil {
			t.Fatal("cancelled waiter must report its context error")
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled waiter never returned")
	}
}

func TestGateRejectsCancelledContextBeforeAdmission(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	gate := NewGate(flowcontrol.NewFakeAlwaysRateLimiter())
	for range 64 {
		if err := gate.Wait(ctx); err != context.Canceled {
			t.Fatalf("cancelled request reached limiter: %v", err)
		}
	}
}

// With no contention the gate passes straight through to the inner limiter.
func TestGatePreservesInnerLimiterBudget(t *testing.T) {
	inner := flowcontrol.NewTokenBucketRateLimiter(10, 20)
	gate := NewGate(inner)
	if gate.QPS() != inner.QPS() {
		t.Fatalf("gate must report the inner budget: qps=%v", gate.QPS())
	}
	if !gate.TryAccept() {
		t.Fatal("gate must delegate TryAccept to the inner limiter")
	}
	for range 19 {
		if err := gate.Wait(context.Background()); err != nil {
			t.Fatalf("uncontended wait failed: %v", err)
		}
	}
}
