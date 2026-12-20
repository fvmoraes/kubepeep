// Package throttle orders waiters of a shared client rate limiter without
// changing the configured request budget. Background work (the initial watch
// snapshot fan-out) must never delay the interactive collection path that
// commits the first visible page; both classes still draw from the same
// token bucket, so total QPS, burst and 429 exposure stay identical.
package throttle

import (
	"context"
	"sync"

	"k8s.io/client-go/util/flowcontrol"
)

// Class ranks waiters of one shared limiter. Interactive is the default:
// anything that does not opt out keeps today's arrival order among itself.
type Class int

const (
	Interactive Class = iota
	Background
)

type classKey struct{}

// WithThrottleClass marks a request context with a scheduling class. The
// marker travels through the generated clientset into the limiter wait.
func WithThrottleClass(ctx context.Context, class Class) context.Context {
	return context.WithValue(ctx, classKey{}, class)
}

// ClassOf resolves the scheduling class of a request context. A missing
// marker means interactive: only explicitly background work yields.
func ClassOf(ctx context.Context) Class {
	if ctx == nil {
		return Interactive
	}
	if class, ok := ctx.Value(classKey{}).(Class); ok {
		return class
	}
	return Interactive
}

// Gate serializes admission into the inner limiter so an interactive waiter
// is always served before queued background waiters. The inner limiter keeps
// full ownership of the token budget: the gate only reorders who may enter.
// Concurrent grants still happen while tokens are available because each
// admitted waiter returns as soon as the inner limiter grants its token.
type Gate struct {
	mu          sync.Mutex
	inner       flowcontrol.RateLimiter
	admitted    bool
	interactive []chan struct{}
	background  []chan struct{}
}

// NewGate wraps an existing limiter with interactive-first admission.
func NewGate(inner flowcontrol.RateLimiter) *Gate {
	return &Gate{inner: inner}
}

func (gate *Gate) Wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	slot := make(chan struct{})
	gate.mu.Lock()
	if !gate.admitted && len(gate.interactive) == 0 && len(gate.background) == 0 {
		gate.admitted = true
		close(slot)
	} else if ClassOf(ctx) == Background {
		gate.background = append(gate.background, slot)
	} else {
		gate.interactive = append(gate.interactive, slot)
	}
	gate.mu.Unlock()
	select {
	case <-slot:
	case <-ctx.Done():
		gate.abandon(slot)
		return ctx.Err()
	}
	defer gate.release()
	if err := ctx.Err(); err != nil {
		return err
	}
	return gate.inner.Wait(ctx)
}

// abandon removes a cancelled waiter from its queue. A slot that already
// holds admission releases it so the queue never wedges.
func (gate *Gate) abandon(slot chan struct{}) {
	gate.mu.Lock()
	for index, candidate := range gate.interactive {
		if candidate == slot {
			gate.interactive = append(gate.interactive[:index], gate.interactive[index+1:]...)
			gate.mu.Unlock()
			return
		}
	}
	for index, candidate := range gate.background {
		if candidate == slot {
			gate.background = append(gate.background[:index], gate.background[index+1:]...)
			gate.mu.Unlock()
			return
		}
	}
	gate.mu.Unlock()
	// Not queued means the slot held admission (pre-admitted or released).
	select {
	case <-slot:
		gate.release()
	default:
	}
}

// release hands admission to the next waiter, interactive first.
func (gate *Gate) release() {
	gate.mu.Lock()
	var next chan struct{}
	if len(gate.interactive) > 0 {
		next = gate.interactive[0]
		gate.interactive = gate.interactive[1:]
	} else if len(gate.background) > 0 {
		next = gate.background[0]
		gate.background = gate.background[1:]
	} else {
		gate.admitted = false
	}
	if next != nil {
		// Publish admission before abandon can observe a dequeued slot.
		close(next)
	}
	gate.mu.Unlock()
}

func (gate *Gate) TryAccept() bool { return gate.inner.TryAccept() }
func (gate *Gate) Accept()         { gate.inner.Accept() }
func (gate *Gate) Stop()           { gate.inner.Stop() }
func (gate *Gate) QPS() float32    { return gate.inner.QPS() }
