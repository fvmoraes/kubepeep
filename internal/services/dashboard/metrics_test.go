package dashboard

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
)

func TestBuildMetricsNormalizesQuantitiesAndRanksDeterministically(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC)
	values := []metricsv1beta1.PodMetrics{
		podMetric("ns", "b", time.Minute, containerMetric("sidecar", "500m", "1Gi"), containerMetric("app", "1", "512Mi")),
		podMetric("ns", "a", time.Minute, containerMetric("app", "1500m", "1536Mi")),
		podMetric("other", "c", time.Minute, containerMetric("app", "250u", "1024Ki")),
	}
	result, err := BuildMetrics(values, now)
	if err != nil {
		t.Fatal(err)
	}
	if result.WindowSeconds != 60 || len(result.Pods) != 3 {
		t.Fatalf("unexpected metrics: %+v", result)
	}
	if result.Pods[0].Pod != "a" || *result.Pods[0].CPUMillicores != 1500 || *result.Pods[0].MemoryBytes != 1536*1024*1024 {
		t.Fatalf("quantity conversion mismatch: %+v", result.Pods[0])
	}
	if result.Pods[1].Containers[0].Name != "app" || *result.Pods[1].CPUMillicores != 1500 {
		t.Fatalf("container sorting/sum mismatch: %+v", result.Pods[1])
	}
	if result.TopCPU[0].Pod != "a" || result.TopCPU[1].Pod != "b" {
		t.Fatalf("CPU tie was not deterministic: %+v", result.TopCPU)
	}
	if result.TopMemory[0].Pod != "a" || result.TopMemory[1].Pod != "b" {
		t.Fatalf("memory tie was not deterministic: %+v", result.TopMemory)
	}
}

func TestBuildMetricsRejectsNegativeAndMissingWindowButAcceptsIndependentSamples(t *testing.T) {
	t.Parallel()
	now := time.Now()
	negative := podMetric("ns", "pod", time.Minute, containerMetric("app", "-1m", "1Mi"))
	if _, err := BuildMetrics([]metricsv1beta1.PodMetrics{negative}, now); err == nil {
		t.Fatal("negative quantity accepted")
	}
	if _, err := BuildMetrics([]metricsv1beta1.PodMetrics{podMetric("ns", "a", time.Minute, containerMetric("a", "1m", "1Mi")), podMetric("ns", "b", 2*time.Minute, containerMetric("b", "1m", "1Mi"))}, now); err != nil {
		t.Fatalf("independent sampling windows rejected: %v", err)
	}
	if _, err := BuildMetrics(nil, now); err == nil {
		t.Fatal("missing positive window accepted")
	}
}

func TestMetricsServiceOptionalUnavailableDeniedAndAvailable(t *testing.T) {
	t.Parallel()
	clock := fixedClock{time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC)}
	selection := Selection{Namespaces: []string{"allowed", "denied"}}

	unavailable := NewMetricsService(&fakeMetricsPort{available: false}, allowMetrics{}, clock, QueryBudget{})
	block := unavailable.Collect(context.Background(), selection)
	if block.Complete || len(block.Errors) != 1 || block.Errors[0].Code != CodeFeatureUnavailable {
		t.Fatalf("unexpected unavailable state: %+v", block)
	}

	port := &fakeMetricsPort{available: true, pages: map[string]MetricsPage{
		"allowed": {Items: []metricsv1beta1.PodMetrics{podMetric("allowed", "pod", time.Minute, containerMetric("app", "10m", "2Mi"))}},
	}}
	port.pages["allowed"].Items[0].Timestamp = metav1.NewTime(clock.Now())
	service := NewMetricsService(port, selectiveMetricsAuth{}, clock, QueryBudget{})
	block = service.Collect(context.Background(), selection)
	if block.Complete || block.Coverage.CompletedNamespaces != 1 || len(block.Coverage.DeniedNamespaces) != 1 || len(block.Value.Pods) != 1 {
		t.Fatalf("unexpected partial metrics state: %+v", block)
	}
	if port.calls["denied"] != 0 {
		t.Fatal("metrics were queried before/after denied authorization")
	}
}

func TestMetricsServiceRepresentsAuthoritativeEmptyCollection(t *testing.T) {
	t.Parallel()
	port := &fakeMetricsPort{available: true, pages: map[string]MetricsPage{
		"empty": {Window: time.Minute},
	}}
	block := NewMetricsService(port, allowMetrics{}, fixedClock{time.Now()}, QueryBudget{}).Collect(context.Background(), Selection{Namespaces: []string{"empty"}})
	if !block.Complete || block.Value.WindowSeconds != 60 || block.Value.Pods == nil || len(block.Value.Pods) != 0 {
		t.Fatalf("authoritative zero was not represented: %+v", block)
	}
}

type fixedClock struct{ now time.Time }

func (clock fixedClock) Now() time.Time { return clock.now }

func containerMetric(name, cpu, memory string) metricsv1beta1.ContainerMetrics {
	return metricsv1beta1.ContainerMetrics{Name: name, Usage: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(memory)}}
}

func podMetric(namespace, name string, window time.Duration, containers ...metricsv1beta1.ContainerMetrics) metricsv1beta1.PodMetrics {
	return metricsv1beta1.PodMetrics{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Window: metav1.Duration{Duration: window}, Containers: containers}
}

type fakeMetricsPort struct {
	mu        sync.Mutex
	available bool
	pages     map[string]MetricsPage
	calls     map[string]int
	failures  map[string]error
}

func (port *fakeMetricsPort) Available(context.Context) (bool, error) { return port.available, nil }

func (port *fakeMetricsPort) ListPodMetrics(ctx context.Context, namespace string, page PageRequest) (MetricsPage, error) {
	port.mu.Lock()
	defer port.mu.Unlock()
	if port.calls == nil {
		port.calls = make(map[string]int)
	}
	port.calls[namespace]++
	if failure := port.failures[namespace]; failure != nil {
		return MetricsPage{}, failure
	}
	return port.pages[namespace], nil
}

type allowMetrics struct{}

func (allowMetrics) CanListPodMetrics(context.Context, string) (PermissionDecision, error) {
	return PermissionAllowed, nil
}

type selectiveMetricsAuth struct{}

func (selectiveMetricsAuth) CanListPodMetrics(_ context.Context, namespace string) (PermissionDecision, error) {
	if namespace == "denied" {
		return PermissionDenied, nil
	}
	return PermissionAllowed, nil
}

func TestCollectFansOutNamespacesWithinBoundedConcurrency(t *testing.T) {
	t.Parallel()
	// Deterministic concurrency proof: every list call holds until the whole
	// batch of four is in flight. A sequential implementation stalls each call
	// for the full window and finishes with exactly one call at a time; more
	// parallelism than the bound would be visible as a higher peak.
	port := &rendezvousMetricsPort{sampledAt: time.Now().Add(-time.Second)}
	namespaces := make([]string, 0, 8)
	for index := 0; index < 8; index++ {
		namespaces = append(namespaces, fmt.Sprintf("ns-%d", index))
	}
	service := NewMetricsService(port, allowMetrics{}, fixedClock{time.Now()}, QueryBudget{Timeout: 30 * time.Second})
	block := service.Collect(context.Background(), Selection{Cluster: "c", Context: "x", Namespaces: namespaces})
	if len(block.Value.Pods) != 8 || !block.Complete {
		t.Fatalf("bounded fan-out lost pods or coverage: %+v", block)
	}
	if got := port.maxInflight.Load(); got != metricsNamespaceConcurrency {
		t.Fatalf("max concurrent list calls = %d, want %d", got, metricsNamespaceConcurrency)
	}
	if port.calls.Load() != 8 {
		t.Fatalf("list calls = %d, want exactly one per namespace", port.calls.Load())
	}
}

func TestCollectTruncatesAtBudgetMaxItems(t *testing.T) {
	t.Parallel()
	// The item budget bounds every response regardless of scope width: pods
	// are appended in canonical namespace order and the block is marked
	// truncated instead of over-collecting.
	now := time.Now()
	sample := func(namespace string) metricsv1beta1.PodMetrics {
		raw := podMetric(namespace, "api", time.Minute, containerMetric("app", "1m", "1Mi"))
		raw.Timestamp = metav1.NewTime(now)
		return raw
	}
	port := &fakeMetricsPort{available: true, pages: map[string]MetricsPage{
		"ns-0": {Items: []metricsv1beta1.PodMetrics{sample("ns-0"), sample("ns-0"), sample("ns-0")}, Window: time.Minute},
		"ns-1": {Items: []metricsv1beta1.PodMetrics{sample("ns-1"), sample("ns-1"), sample("ns-1")}, Window: time.Minute},
		"ns-2": {Items: []metricsv1beta1.PodMetrics{sample("ns-2"), sample("ns-2"), sample("ns-2")}, Window: time.Minute},
		"ns-3": {Items: []metricsv1beta1.PodMetrics{sample("ns-3"), sample("ns-3"), sample("ns-3")}, Window: time.Minute},
	}}
	service := NewMetricsService(port, allowMetrics{}, fixedClock{now}, QueryBudget{Timeout: 10 * time.Second, MaxItems: 6, PageSize: 100, MaxPages: 50})
	block := service.Collect(context.Background(), Selection{Namespaces: []string{"ns-0", "ns-1", "ns-2", "ns-3"}})
	if len(block.Value.Pods) != 6 {
		t.Fatalf("budget did not bound the response: %d pods", len(block.Value.Pods))
	}
	if !block.Truncated || block.Complete {
		t.Fatalf("truncation was not reported: %+v", block)
	}
	for _, pod := range block.Value.Pods {
		if pod.Namespace == "ns-2" || pod.Namespace == "ns-3" {
			t.Fatalf("pods beyond the budget leaked into the response: %+v", pod)
		}
	}
}

// rendezvousMetricsPort proves the bounded parallel fan-out without wall-clock
// assertions: calls synchronize on the concurrency bound itself.
type rendezvousMetricsPort struct {
	sampledAt   time.Time
	inflight    atomic.Int32
	maxInflight atomic.Int32
	calls       atomic.Int64
}

func (port *rendezvousMetricsPort) Available(context.Context) (bool, error) { return true, nil }

func (port *rendezvousMetricsPort) ListPodMetrics(_ context.Context, namespace string, _ PageRequest) (MetricsPage, error) {
	port.calls.Add(1)
	current := port.inflight.Add(1)
	for {
		observed := port.maxInflight.Load()
		if current <= observed || port.maxInflight.CompareAndSwap(observed, current) {
			break
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for port.inflight.Load() < metricsNamespaceConcurrency && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(5 * time.Millisecond)
	port.inflight.Add(-1)
	raw := podMetric(namespace, "api", time.Minute, containerMetric("app", "1m", "1Mi"))
	raw.Timestamp = metav1.NewTime(port.sampledAt)
	return MetricsPage{Items: []metricsv1beta1.PodMetrics{raw}, Window: time.Minute}, nil
}
