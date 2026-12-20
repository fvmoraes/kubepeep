package kubernetes

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fvmoraes/kubepeep/internal/observability"
	"github.com/fvmoraes/kubepeep/internal/throttle"
	"k8s.io/client-go/rest"
)

func TestClientMetricsCounts429DurationAndBytesWithoutSensitiveLabels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte("retry"))
	}))
	defer server.Close()
	registry := observability.NewRegistry()
	config := &rest.Config{Host: server.URL, QPS: 10, Burst: 20}
	observeTransport(config, registry, "unary")
	client, err := rest.HTTPClientFor(config)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	response, err := client.Get(server.URL + "/sensitive-pod?token=private")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	rendered := registry.Render()
	for _, want := range []string{
		`kubepeep_kubernetes_requests_total{status="429",traffic="unary"} 1`,
		`kubepeep_kubernetes_429_total{traffic="unary"} 1`,
		`kubepeep_kubernetes_response_bytes_total{status="429",traffic="unary"} 5`,
		`kubepeep_kubernetes_request_duration_nanoseconds_total{status="429",traffic="unary"}`,
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("missing %q: %s", want, rendered)
		}
	}
	if strings.Contains(rendered, "sensitive") || strings.Contains(rendered, "private") || strings.Contains(rendered, server.URL) {
		t.Fatal("sensitive transport attributes were recorded")
	}
}

func TestMeasuredRateLimiterPreservesFamilyBudgetsAndCancellation(t *testing.T) {
	registry := observability.NewRegistry()
	config := &rest.Config{QPS: 1, Burst: 1}
	first := observeRateLimit(config, registry, "unary")
	second := observeRateLimit(config, registry, "unary")
	if config.RateLimiter != nil {
		t.Fatal("source config was modified")
	}
	if !first.RateLimiter.TryAccept() || !second.RateLimiter.TryAccept() {
		t.Fatal("independent family budgets were merged")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := first.RateLimiter.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation was lost: %v", err)
	}
	if first.RateLimiter.QPS() != 1 {
		t.Fatal("QPS changed")
	}
	if !strings.Contains(registry.Render(), `kubepeep_client_throttle_total{traffic="unary"} 1`) {
		t.Fatalf("wait not measured: %s", registry.Render())
	}
	withoutMetrics := observeRateLimit(config, nil, "unary")
	if withoutMetrics == config || withoutMetrics.RateLimiter == nil {
		t.Fatal("disabled metrics dropped the interactive gate")
	}
	if config.RateLimiter != nil {
		t.Fatal("source config was modified")
	}
}

// The interactive-first admission is a scheduling guarantee, not an
// observability feature: it must hold with the metrics endpoint disabled
// (the default), otherwise the first visible page queues behind the watch
// snapshot fan-out on the shared token bucket (incident PH3-1500).
func TestUnaryInteractiveGateAppliesWithoutMetrics(t *testing.T) {
	config := &rest.Config{QPS: 1, Burst: 1}
	observed := observeRateLimit(config, nil, "unary")
	gate, ok := observed.RateLimiter.(*throttle.Gate)
	if !ok {
		t.Fatalf("unary limiter is not interactive-gated without metrics: %T", observed.RateLimiter)
	}
	if gate.QPS() != 1 {
		t.Fatal("QPS changed")
	}
	if config.RateLimiter != nil {
		t.Fatal("source config was modified")
	}
	streaming := observeRateLimit(config, nil, "streaming")
	if _, ok := streaming.RateLimiter.(*throttle.Gate); ok {
		t.Fatal("streaming family must keep its own arrival order")
	}
}

func TestUnaryGateServesInteractiveBeforeBackgroundWithoutMetrics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		config := &rest.Config{QPS: 1, Burst: 1}
		limiter := observeRateLimit(config, nil, "unary").RateLimiter
		if limiter == nil {
			t.Fatal("unary limiter missing without metrics")
		}
		if !limiter.TryAccept() {
			t.Fatal("burst token missing")
		}
		blockerDone := make(chan struct{})
		go func() {
			_ = limiter.Wait(context.Background())
			close(blockerDone)
		}()
		synctest.Wait()
		backgroundDone := make(chan struct{})
		go func() {
			ctx := throttle.WithThrottleClass(context.Background(), throttle.Background)
			_ = limiter.Wait(ctx)
			close(backgroundDone)
		}()
		synctest.Wait()
		interactiveDone := make(chan struct{})
		go func() {
			_ = limiter.Wait(context.Background())
			close(interactiveDone)
		}()
		synctest.Wait()
		// The first refill completes the admitted blocker; admission then
		// passes to the queued interactive waiter, never to background.
		time.Sleep(1100 * time.Millisecond)
		synctest.Wait()
		select {
		case <-blockerDone:
		default:
			t.Fatal("admitted blocker did not receive the first refill")
		}
		select {
		case <-backgroundDone:
			t.Fatal("background overtook the queued interactive waiter")
		default:
		}
		// The second refill serves interactive while background stays queued.
		time.Sleep(1100 * time.Millisecond)
		synctest.Wait()
		select {
		case <-interactiveDone:
		default:
			t.Fatal("interactive did not receive the refill before background")
		}
		select {
		case <-backgroundDone:
			t.Fatal("background ran before the interactive one")
		default:
		}
		time.Sleep(1100 * time.Millisecond)
		synctest.Wait()
		select {
		case <-backgroundDone:
		default:
			t.Fatal("background waiter never completed")
		}
	})
}
