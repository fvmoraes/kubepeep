package dashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sync/atomic"

	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
)

// slowMetricsPort simulates one Metrics Server round trip of the given
// latency per paged list call, exactly like a remote cluster. It reports the
// number of Kubernetes calls issued so benchmarks can prove request counts,
// not only wall time.
type slowMetricsPort struct {
	latency time.Duration
	pods    int
	calls   atomic.Int64
}

func (port *slowMetricsPort) Available(context.Context) (bool, error) { return true, nil }

func (port *slowMetricsPort) ListPodMetrics(ctx context.Context, namespace string, _ PageRequest) (MetricsPage, error) {
	port.calls.Add(1)
	select {
	case <-ctx.Done():
		return MetricsPage{}, ctx.Err()
	case <-time.After(port.latency):
	}
	items := make([]metricsv1beta1.PodMetrics, 0, port.pods)
	timestamp := metav1.Now()
	for pod := 0; pod < port.pods; pod++ {
		items = append(items, metricsv1beta1.PodMetrics{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: namespace,
				Name:      fmt.Sprintf("pod-%d", pod),
			},
			Window:     metav1.Duration{Duration: time.Minute},
			Timestamp:  timestamp,
			Containers: []metricsv1beta1.ContainerMetrics{containerMetric("app", "10m", "2Mi")},
		})
	}
	return MetricsPage{Items: items}, nil
}

func benchmarkCollect(b *testing.B, namespaces, pods int, latency time.Duration) {
	port := &slowMetricsPort{latency: latency, pods: pods}
	service := NewMetricsService(port, allowMetrics{}, nil, QueryBudget{})
	selection := Selection{}
	for index := 0; index < namespaces; index++ {
		selection.Namespaces = append(selection.Namespaces, fmt.Sprintf("ns-%03d", index))
	}
	b.ReportAllocs()
	latencies := make([]time.Duration, b.N)
	var block DashboardBlockDTO[MetricsDTO]
	b.ResetTimer()
	for run := 0; run < b.N; run++ {
		start := time.Now()
		block = service.Collect(context.Background(), selection)
		latencies[run] = time.Since(start)
		if len(block.Value.Pods) != namespaces*pods {
			b.Fatalf("unexpected pod count: %d", len(block.Value.Pods))
		}
	}
	b.StopTimer()
	slices.Sort(latencies)
	for _, percentile := range []int{50, 95, 99} {
		index := int(math.Ceil(float64(percentile*b.N)/100)) - 1
		b.ReportMetric(float64(latencies[index])/float64(time.Millisecond), fmt.Sprintf("p%d_ms", percentile))
	}
	value, err := json.Marshal(block)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(len(value)), "json_B")
	b.ReportMetric(float64(port.calls.Load())/float64(b.N), "list_calls/op")
}

// BenchmarkMetricsCollectWideScope measures the full fan-out cost of one
// collection over 20 namespaces with a 25 ms Metrics Server per call — the
// sequential path costs 20 round trips in series.
func BenchmarkMetricsCollectWideScope(b *testing.B) {
	benchmarkCollect(b, 20, 50, 25*time.Millisecond)
}

// BenchmarkMetricsCollectSingleNamespace isolates the per-namespace overhead.
func BenchmarkMetricsCollectSingleNamespace(b *testing.B) {
	benchmarkCollect(b, 1, 50, 25*time.Millisecond)
}

// BenchmarkMetricsCollectSerializationProof asserts the request count directly:
// the sequential baseline issues exactly one list call per namespace.
func BenchmarkMetricsCollectSerializationProof(b *testing.B) {
	port := &slowMetricsPort{latency: time.Microsecond, pods: 1}
	service := NewMetricsService(port, allowMetrics{}, nil, QueryBudget{})
	selection := Selection{Namespaces: []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"}}
	b.ReportAllocs()
	b.ResetTimer()
	for run := 0; run < b.N; run++ {
		if block := service.Collect(context.Background(), selection); len(block.Value.Pods) != 10 {
			b.Fatal("unexpected pod count")
		}
	}
	// The proof: exactly one list call per namespace per collection.
	if got := port.calls.Load() / int64(b.N); got != 10 {
		b.Fatalf("list calls per collection = %d, want 10", got)
	}
}

// BenchmarkMetricsRetentionRoundTrip measures the steady-state cost of the
// 120s retention cache on a namespace with one thousand pods: one upsert plus
// one full namespace load per iteration.
func BenchmarkMetricsRetentionRoundTrip(b *testing.B) {
	cache := NewMetricsRetention(nil)
	base := time.Now()
	containers := []ContainerMetricDTO{{Name: "app", CPUMillicores: int64Pointer(10), MemoryBytes: int64Pointer(2048)}}
	for pod := 0; pod < 1000; pod++ {
		cache.StorePod("cluster", "context", "apps", fmt.Sprintf("pod-%d", pod), fmt.Sprintf("uid-%d", pod), 60, containers, base)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		cache.StorePod("cluster", "context", "apps", "api", "uid-api", 60, containers, base)
		if pods := cache.LoadNamespace("cluster", "context", "apps", nil); len(pods) != 1001 {
			b.Fatalf("unexpected pods: %d", len(pods))
		}
	}
}
