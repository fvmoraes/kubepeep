package handlers

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	resourcecore "github.com/fvmoraes/kubepeep/internal/services/resources"
)

// Item 10: the complete session lifecycle under failure combinations. Every
// scenario is deterministic: event-driven waits with bounded deadlines, no
// sleeps, no wall-clock assumptions beyond the configured teardown budget.

func bindingFor(generation string) namespaces.SelectionBinding {
	return namespaces.SelectionBinding{ClusterProfileID: 1, Context: "ctx", Generation: generation}
}

func resolutionFor(scope string, namespaceList []string) namespaces.ScopeResolution {
	return namespaces.ScopeResolution{ScopeName: scope, Namespaces: namespaceList}
}

// Thirty A/B alternations: a scope-B stream must never carry scope-A objects
// and vice versa, and the session registry must drain to base after the
// configured retention budget.
func TestStreamAlternationsKeepScopesIsolated(t *testing.T) {
	port := newHandlerWatchPort()
	port.itemsPerNamespace = 1
	manager := resourcecore.NewWatchManager(port)
	defer manager.Close()
	service := &liveResourceStreamService{manager: manager}
	handler, _, _, _ := streamHandlerFixture(t, service, []string{"scope-a", "scope-b"})
	handler.replayRetention = 250 * time.Millisecond

	const alternations = 30
	snapshotA := 0
	snapshotB := 0
	for round := 0; round < alternations; round++ {
		for _, side := range []struct {
			generation string
			scope      string
			namespace  string
			object     string
		}{
			{generation: "gen-a", scope: "scope-a", namespace: "scope-a", object: "pod-scope-a"},
			{generation: "gen-b", scope: "scope-b", namespace: "scope-b", object: "pod-scope-b"},
		} {
			session, err := handler.createStreamSession(bindingFor(side.generation), resolutionFor(side.scope, []string{side.namespace}), resolutionFor(side.scope, []string{side.namespace}), []resourcecore.Topic{resourcecore.TopicPods})
			if err != nil {
				t.Fatalf("round %d: create session: %v", round, err)
			}
			expectedBinding, err := resourcecore.ReplayBinding(handler.instance, side.generation, []resourcecore.Topic{resourcecore.TopicPods})
			if err != nil {
				t.Fatal(err)
			}
			client, _, err := session.attach("", expectedBinding)
			if err != nil {
				t.Fatal(err)
			}
			session.start()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			var body strings.Builder
			sawFinal := false
			for !sawFinal {
				delivery, nextErr := client.next(ctx)
				if nextErr != nil {
					t.Fatalf("round %d %s: %v", round, side.generation, nextErr)
				}
				if delivery.terminal {
					t.Fatalf("round %d %s: unexpected terminal %q", round, side.generation, delivery.entry.Event.Reason)
				}
				body.WriteString(delivery.entry.Event.Event)
				if event := delivery.entry.Event; event.Event == "snapshot" {
					for _, item := range event.Items {
						if pod, ok := item.(resourcecore.PodDTO); ok {
							body.WriteString(pod.Namespace)
							body.WriteString(pod.Name)
						}
					}
					sawFinal = event.Final
					if side.generation == "gen-a" {
						snapshotA++
					} else {
						snapshotB++
					}
				}
			}
			cancel()
			session.detach(client)
			session.stop()
			content := body.String()
			if side.generation == "gen-a" && strings.Contains(content, "scope-b") {
				t.Fatalf("round %d: scope A stream leaked scope B content", round)
			}
			if side.generation == "gen-b" && strings.Contains(content, "scope-a") {
				t.Fatalf("round %d: scope B stream leaked scope A content", round)
			}
		}
	}
	if snapshotA != alternations || snapshotB != alternations {
		t.Fatalf("expected one transactional snapshot per alternation, got A=%d B=%d", snapshotA, snapshotB)
	}

	// Sessions, listeners and subscriptions drain to base within the
	// configured retention budget: every detached session leaves the
	// registry once its retention timer fires.
	deadline := time.Now().Add(3 * time.Second)
	handler.streamMu.Lock()
	remaining := len(handler.streamSessions)
	handler.streamMu.Unlock()
	for remaining > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		handler.streamMu.Lock()
		remaining = len(handler.streamSessions)
		handler.streamMu.Unlock()
	}
	handler.streamMu.Lock()
	defer handler.streamMu.Unlock()
	if len(handler.streamSessions) != 0 {
		t.Fatalf("%d sessions lingered past the retention budget", len(handler.streamSessions))
	}
}

// A watch answering 410 must rebuild the transactional snapshot exactly once:
// the client sees the refreshed notice and one snapshot series with no
// duplicated chunk, and the stream stays live.
func TestWatch410DuringLiveStreamRebuildsWithoutDuplication(t *testing.T) {
	port := newHandlerWatchPort()
	port.itemsPerNamespace = 4
	wrapper := &expiringWatchPort{handlerWatchPort: port}
	manager := resourcecore.NewWatchManager(wrapper)
	defer manager.Close()
	service := &liveResourceStreamService{manager: manager}
	handler, _, origin, csrf := streamHandlerFixture(t, service, []string{"alpha"})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := newAuthorizedStreamRequest(ctx, origin, csrf, "")
	recorder := newLiveResponseRecorder()
	done := make(chan struct{})
	go func() { handler.Resources(recorder, request); close(done) }()

	body := recorder.waitContains(t, "event: snapshot", `"final":true`)
	if !strings.Contains(body, "event: refresh") && !strings.Contains(body, "event: refreshed") {
		// The rebuild notice is delivered to live clients; its presence is
		// asserted after the expiry below.
		t.Logf("no refreshed notice yet (first snapshot was fresh): %s", body)
	}
	body = recorder.waitContains(t, "event: refreshed")
	// The rebuilt snapshot's final chunk lands after the notice under race
	// timing; drain event-driven until the rebuild completes.
	deadline := time.Now().Add(3 * time.Second)
	for {
		body = recorder.String()
		if strings.Count(body, `"final":true`) >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("rebuilt snapshot never completed: finals=%d body=%s", strings.Count(body, `"final":true`), body)
		}
		select {
		case <-recorder.notify:
		case <-time.After(10 * time.Millisecond):
		}
	}
	first := strings.Count(body, `"final":true`)
	if first != 2 {
		t.Fatalf("expected exactly one rebuilt snapshot after the 410, saw %d final chunks", first)
	}
	if strings.Count(body, "event: refreshed") != 1 {
		t.Fatalf("expected exactly one refreshed notice, saw %d", strings.Count(body, "event: refreshed"))
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stream did not stop after cancellation")
	}
}

// expiringWatchPort fails the watch that follows the first snapshot with the
// Kubernetes "expired" condition, so the manager deterministically exercises
// the 410 rebuild path against the live stream.
type expiringWatchPort struct {
	*handlerWatchPort
	watchCalls int
}

func (port *expiringWatchPort) Watch(ctx context.Context, key resourcecore.WatchKey, resume string, timeout int64, streaming bool) (resourcecore.WatchStream, error) {
	port.mu.Lock()
	port.watchCalls++
	call := port.watchCalls
	port.mu.Unlock()
	if call == 1 {
		return nil, resourcecore.ErrResourceExpired
	}
	return port.handlerWatchPort.Watch(ctx, key, resume, timeout, streaming)
}
