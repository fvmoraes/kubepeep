package dashboard

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
)

type manualMetricsClock struct{ now time.Time }

func (c *manualMetricsClock) Now() time.Time { return c.now }

type identityMetricsPort struct {
	*fakeMetricsPort
	identity MetricPodIdentity
}

func (p *identityMetricsPort) MetricPodIdentities(context.Context, string, QueryBudget) (map[string]MetricPodIdentity, error) {
	return map[string]MetricPodIdentity{"api": p.identity}, nil
}

func TestMetricsRetentionWithVerifiedPodIdentity(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	clock := &manualMetricsClock{now: base}
	port := &identityMetricsPort{
		fakeMetricsPort: &fakeMetricsPort{available: true, pages: map[string]MetricsPage{}, failures: map[string]error{}},
		identity:        MetricPodIdentity{UID: "first", CreatedAt: base.Add(-time.Minute)},
	}
	service := NewMetricsService(port, allowMetrics{}, clock, QueryBudget{})
	put := func(at time.Time, cpu, memory string) {
		raw := podMetric("apps", "api", 15*time.Second, containerMetric("app", cpu, memory))
		raw.Timestamp = metav1.NewTime(at)
		if memory == "0" {
			delete(raw.Containers[0].Usage, corev1.ResourceMemory)
		}
		port.pages["apps"] = MetricsPage{Items: []metricsv1beta1.PodMetrics{raw}, Window: 15 * time.Second}
	}
	selection := Selection{Cluster: "cluster", Context: "context", Generation: "a", Namespaces: []string{"apps"}}
	collect := func() DashboardBlockDTO[MetricsDTO] { return service.Collect(t.Context(), selection) }
	put(base, "0", "256Mi")
	initial := collect()
	if len(initial.Value.Pods) != 1 || *initial.Value.Pods[0].CPUMillicores != 0 || initial.Value.Pods[0].UID != "first" {
		t.Fatalf("zero and verified UID were not preserved: %+v", initial)
	}

	clock.now = base.Add(90 * time.Second)
	put(clock.now, "125m", "0")
	partial := collect()
	if len(partial.Value.Pods) != 1 || *partial.Value.Pods[0].MemoryBytes != 256<<20 {
		t.Fatalf("missing memory replaced the previous sample: %+v", partial)
	}

	port.failures["apps"] = errors.New("temporary network error")
	clock.now = base.Add(119 * time.Second)
	before := collect()
	if len(before.Value.Pods) != 1 || before.Value.Pods[0].MemorySampledAt != base.Format(time.RFC3339Nano) || len(before.Errors) == 0 {
		t.Fatalf("retention at 119 seconds: %+v", before)
	}
	clock.now = base.Add(120 * time.Second)
	after := collect()
	if len(after.Value.Pods) != 1 || after.Value.Pods[0].MemoryBytes != nil || *after.Value.Pods[0].CPUMillicores != 125 {
		t.Fatalf("metrics did not expire independently at the boundary: %+v", after)
	}
	port.failures["apps"] = context.DeadlineExceeded
	if result := collect(); len(result.Errors) != 1 || result.Errors[0].Code != CodeUpstreamTimeout || len(result.Value.Pods) != 1 {
		t.Fatalf("timeout was not reported alongside a retained sample: %+v", result)
	}

	other := selection
	other.Generation = "b"
	if result := service.Collect(t.Context(), other); len(result.Value.Pods) != 0 {
		t.Fatalf("retention crossed generation: %+v", result)
	}
	clock.now = base.Add(210 * time.Second)
	if result := collect(); len(result.Value.Pods) != 0 {
		t.Fatalf("last CPU sample did not expire: %+v", result)
	}
	delete(port.failures, "apps")
	put(clock.now, "200m", "1Gi")
	recovered := collect()
	if len(recovered.Value.Pods) != 1 || *recovered.Value.Pods[0].CPUMillicores != 200 {
		t.Fatalf("provider did not recover: %+v", recovered)
	}
	clock.now = clock.now.Add(time.Second)
	port.identity = MetricPodIdentity{UID: "recreated", CreatedAt: clock.now}
	if result := collect(); len(result.Value.Pods) != 0 {
		t.Fatalf("recreated Pod inherited a sample: %+v", result)
	}
}

func TestMetricsRetentionProviderDisappears(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	port := &identityMetricsPort{
		fakeMetricsPort: &fakeMetricsPort{available: true, pages: map[string]MetricsPage{}},
		identity:        MetricPodIdentity{UID: "uid", CreatedAt: now.Add(-time.Minute)},
	}
	sample := podMetric("apps", "api", time.Minute, containerMetric("app", "1m", "1Mi"))
	sample.Timestamp = metav1.NewTime(now)
	port.pages["apps"] = MetricsPage{Items: []metricsv1beta1.PodMetrics{sample}}
	service := NewMetricsService(port, allowMetrics{}, fixedClock{now}, QueryBudget{})
	selection := Selection{Namespaces: []string{"apps"}}
	service.Collect(t.Context(), selection)
	port.available = false
	block := service.Collect(t.Context(), selection)
	if len(block.Errors) != 1 || block.Errors[0].Code != CodeFeatureUnavailable || len(block.Value.Pods) != 1 {
		t.Fatalf("provider absence lost the last authorized sample: %+v", block)
	}
}
