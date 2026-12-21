package handlers

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	resourcecore "github.com/fvmoraes/kubepeep/internal/services/resources"
)

type delayedNamespacePort struct {
	*handlerWatchPort
	release chan struct{}
}

func (port *delayedNamespacePort) List(ctx context.Context, key resourcecore.WatchKey) (resourcecore.WatchSnapshot, error) {
	if key.Namespace == "beta" {
		select {
		case <-ctx.Done():
			return resourcecore.WatchSnapshot{}, ctx.Err()
		case <-port.release:
		}
	}
	return port.handlerWatchPort.List(ctx, key)
}

func TestResourceStreamFlushesEarlyDeltaAfterFinalSnapshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		port := &delayedNamespacePort{newHandlerWatchPort(), make(chan struct{})}
		manager := resourcecore.NewWatchManager(port)
		defer manager.Close()
		handler, _, origin, csrf := streamHandlerFixture(t, &liveResourceStreamService{manager: manager}, []string{"alpha", "beta"})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		recorder := newLiveResponseRecorder()
		go handler.Resources(recorder, newAuthorizedStreamRequest(ctx, origin, csrf, ""))
		synctest.Wait()
		watch := port.stream("alpha")
		if watch == nil {
			t.Fatal("alpha watch did not start before beta finished listing")
		}
		watch.changes <- resourcecore.WatchChange{Type: "MODIFIED", ResourceVersion: "rv-change", Object: resourcecore.PodDTO{Namespace: "alpha", Name: "pod-alpha", Status: "Pending"}}
		synctest.Wait()
		close(port.release)
		synctest.Wait()
		body := recorder.String()
		final := strings.Index(body, `"final":true`)
		if final < 0 || strings.Count(body, `"Pending"`) != 1 || strings.Index(body, `"Pending"`) < final {
			t.Fatalf("expected one Pending after final snapshot, got %d", strings.Count(body, `"Pending"`))
		}
	})
}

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
	synctest.Test(t, checkStreamAlternations)
}

func checkStreamAlternations(t *testing.T) {
	port := newHandlerWatchPort()
	port.itemsPerNamespace = 1
	const idle = 100 * time.Millisecond
	manager := resourcecore.NewWatchManagerWithConfig(port, resourcecore.WatchManagerConfig{IdleTimeout: idle})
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
			sawFinal := false
			for !sawFinal {
				delivery, nextErr := client.next(ctx)
				if nextErr != nil {
					t.Fatalf("round %d %s: %v", round, side.generation, nextErr)
				}
				if delivery.terminal {
					t.Fatalf("round %d %s: unexpected terminal %q", round, side.generation, delivery.entry.Event.Reason)
				}
				event := delivery.entry.Event
				if event.Generation != side.generation {
					t.Fatalf("round %d: got generation %q, want %q", round, event.Generation, side.generation)
				}
				for _, item := range event.Items {
					pod, ok := item.(resourcecore.PodDTO)
					if !ok || pod.Namespace != side.namespace || pod.Name != side.object {
						t.Fatalf("round %d: unexpected item for %s: %+v", round, side.namespace, item)
					}
				}
				if event.Event == "snapshot" {
					if len(event.Items) != 1 {
						t.Fatalf("round %d: expected one snapshot item", round)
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
			synctest.Wait()
			if manager.SharedWatchCount() != 1 {
				t.Fatal("expected one live watch")
			}
			session.detach(client)
			// Advance the synthetic clock through both independent retention timers.
			time.Sleep(handler.replayRetention)
			synctest.Wait()
			if session.ctx.Err() == nil || len(session.clients) != 0 || len(handler.streamSessions) != 0 {
				t.Fatalf("round %d: detached session or client survived retention", round)
			}
			time.Sleep(idle)
			synctest.Wait()
			if manager.SharedWatchCount() != 0 {
				t.Fatalf("round %d: watch survived idle timeout", round)
			}
		}
	}
	if snapshotA != alternations || snapshotB != alternations {
		t.Fatalf("expected one transactional snapshot per alternation, got A=%d B=%d", snapshotA, snapshotB)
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

	body := recorder.waitContains(t, "event: refreshed")
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for strings.Count(body, `"final":true`) < 2 {
		select {
		case <-recorder.notify:
			body = recorder.String()
		case <-deadline.C:
			t.Fatal("rebuilt snapshot never completed")
		}
	}
	notice := strings.Index(body, "event: refreshed")
	if notice < strings.Index(body, `"final":true`) || notice > strings.LastIndex(body, `"final":true`) {
		t.Fatal("refresh must follow the first final chunk and precede the rebuilt snapshot")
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
