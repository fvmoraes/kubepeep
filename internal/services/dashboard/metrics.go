package dashboard

import (
	"context"
	"errors"
	"math"
	"sort"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
)

var errInvalidMetric = errors.New("invalid metric value")

const OriginMetricsAPI = "metrics-api"
const metricsNamespaceConcurrency = 4

type MetricPodIdentity struct {
	UID       string
	CreatedAt time.Time
}

// MetricsIdentityPort verifies that names returned by an aggregated API still
// belong to the same Pod. It is separate from the provider's sample format.
type MetricsIdentityPort interface {
	MetricPodIdentities(context.Context, string, QueryBudget) (map[string]MetricPodIdentity, error)
}

type MetricsService struct {
	port       MetricsPort
	authorizer MetricsAuthorizer
	clock      Clock
	budget     QueryBudget
	retention  *MetricsRetention
}

func NewMetricsService(port MetricsPort, authorizer MetricsAuthorizer, clock Clock, budget QueryBudget) *MetricsService {
	if clock == nil {
		clock = realClock{}
	}
	return &MetricsService{port: port, authorizer: authorizer, clock: clock, budget: budget.Normalized(), retention: NewMetricsRetention(clock.Now)}
}

func (s *MetricsService) WithRetention(retention *MetricsRetention) *MetricsService {
	if retention != nil {
		s.retention = retention
	}
	return s
}

func BuildMetrics(values []metricsv1beta1.PodMetrics, capturedAt time.Time) (MetricsDTO, error) {
	var window time.Duration
	pods := make([]PodMetricDTO, 0, len(values))
	for _, value := range values {
		pod, err := convertMetric(value)
		if err != nil {
			return MetricsDTO{}, err
		}
		window = max(window, value.Window.Duration)
		pods = append(pods, pod)
	}
	if window < time.Second {
		return MetricsDTO{}, errInvalidMetric
	}
	sortMetricPods(pods)
	result := MetricsDTO{CollectedAt: capturedAt.UTC().Format(time.RFC3339Nano), WindowSeconds: int64(window / time.Second), Pods: pods}
	result.RebuildRanks()
	return result, nil
}

func convertMetric(value metricsv1beta1.PodMetrics) (PodMetricDTO, error) {
	if value.Window.Duration < time.Second {
		return PodMetricDTO{}, errInvalidMetric
	}
	pod := PodMetricDTO{
		Namespace: value.Namespace, Pod: value.Name, UID: string(value.UID),
		Origin: OriginMetricsAPI, WindowSeconds: int64Pointer(int64(value.Window.Duration / time.Second)),
		Containers: make([]ContainerMetricDTO, 0, len(value.Containers)),
	}
	if !value.Timestamp.IsZero() {
		pod.SampledAt = value.Timestamp.UTC().Format(time.RFC3339Nano)
	}
	cpuComplete, memoryComplete := len(value.Containers) > 0, len(value.Containers) > 0
	for _, container := range value.Containers {
		sample := ContainerMetricDTO{Name: container.Name}
		if cpu, ok := container.Usage[corev1.ResourceCPU]; ok {
			if cpu.Sign() < 0 || cpu.CmpInt64(math.MaxInt64/1000) > 0 {
				return PodMetricDTO{}, errInvalidMetric
			}
			sample.CPUMillicores = int64Pointer(cpu.MilliValue())
			pod.CPUMillicores = addMetricPoint(pod.CPUMillicores, *sample.CPUMillicores)
			if pod.CPUMillicores == nil {
				return PodMetricDTO{}, errInvalidMetric
			}
		} else {
			cpuComplete = false
		}
		if memory, ok := container.Usage[corev1.ResourceMemory]; ok {
			if memory.Sign() < 0 || memory.CmpInt64(math.MaxInt64) > 0 {
				return PodMetricDTO{}, errInvalidMetric
			}
			sample.MemoryBytes = int64Pointer(memory.Value())
			pod.MemoryBytes = addMetricPoint(pod.MemoryBytes, *sample.MemoryBytes)
			if pod.MemoryBytes == nil {
				return PodMetricDTO{}, errInvalidMetric
			}
		} else {
			memoryComplete = false
		}
		pod.Containers = append(pod.Containers, sample)
	}
	if !cpuComplete {
		pod.CPUMillicores = nil
	}
	if !memoryComplete {
		pod.MemoryBytes = nil
	}
	sort.Slice(pod.Containers, func(i, j int) bool { return pod.Containers[i].Name < pod.Containers[j].Name })
	return pod, nil
}

func addMetricPoint(current *int64, value int64) *int64 {
	if current == nil {
		return int64Pointer(value)
	}
	if *current > math.MaxInt64-value {
		return nil
	}
	*current += value
	return current
}

func (s *MetricsService) Collect(ctx context.Context, selection Selection) DashboardBlockDTO[MetricsDTO] {
	namespaces := canonicalNamespaces(selection.Namespaces)
	block := blockWithValue(MetricsDTO{Pods: []PodMetricDTO{}, TopCPU: []MetricRankDTO{}, TopMemory: []MetricRankDTO{}}, emptyCoverage(len(namespaces)))
	if s == nil || s.port == nil {
		addBlockError(&block, "", NewFeatureUnavailableError())
		return block
	}
	ctx, cancel := context.WithTimeout(ctx, s.budget.Timeout)
	defer cancel()
	discoveryContext, cancelDiscovery := context.WithTimeout(ctx, min(2*time.Second, s.budget.Timeout))
	available, err := s.port.Available(discoveryContext)
	cancelDiscovery()
	if err == nil && !available {
		err = NewFeatureUnavailableError()
	}
	if err != nil {
		addBlockError(&block, "", err)
	}
	for offset := 0; offset < len(namespaces); offset += metricsNamespaceConcurrency {
		remaining := s.budget.MaxItems - len(block.Value.Pods)
		if remaining <= 0 {
			block.Complete, block.Truncated = false, true
			break
		}
		if ctx.Err() != nil {
			addBlockError(&block, "", ctx.Err())
			break
		}
		batch := namespaces[offset:min(offset+metricsNamespaceConcurrency, len(namespaces))]
		results := make([]namespaceMetrics, len(batch))
		var workers sync.WaitGroup
		for index, namespace := range batch {
			workers.Go(func() {
				results[index] = s.collectNamespace(ctx, selection, namespace, remaining, available && err == nil)
			})
		}
		workers.Wait()
		for index, result := range results {
			if result.err != nil {
				addBlockError(&block, batch[index], result.err)
			}
			room := s.budget.MaxItems - len(block.Value.Pods)
			if result.truncated || len(result.pods) > room {
				block.Complete, block.Truncated = false, true
			} else if result.complete {
				block.Coverage.CompletedNamespaces++
			}
			block.Value.Pods = append(block.Value.Pods, result.pods[:min(room, len(result.pods))]...)
			block.Value.WindowSeconds = max(block.Value.WindowSeconds, result.window)
		}
	}
	sortMetricPods(block.Value.Pods)
	block.Value.CollectedAt = s.clock.Now().UTC().Format(time.RFC3339Nano)
	return block
}

func MetricsCollectionError(namespaceCount int, err error) DashboardBlockDTO[MetricsDTO] {
	block := blockWithValue(MetricsDTO{Pods: []PodMetricDTO{}, TopCPU: []MetricRankDTO{}, TopMemory: []MetricRankDTO{}}, emptyCoverage(namespaceCount))
	addBlockError(&block, "", err)
	return block
}

type namespaceMetrics struct {
	pods      []PodMetricDTO
	window    int64
	complete  bool
	truncated bool
	err       error
}

func (s *MetricsService) collectNamespace(ctx context.Context, selection Selection, namespace string, limit int, available bool) namespaceMetrics {
	if !available && !s.retention.hasNamespace(selection, namespace) {
		return namespaceMetrics{}
	}
	if s.authorizer == nil {
		return namespaceMetrics{err: NewAuthorizationUnavailableError()}
	}
	decision, err := s.authorizer.CanListPodMetrics(ctx, namespace)
	if err != nil {
		return namespaceMetrics{err: err}
	}
	switch decision {
	case PermissionDenied:
		return namespaceMetrics{err: NewDeniedError()}
	case PermissionAllowed:
	default:
		return namespaceMetrics{err: NewAuthorizationUnavailableError()}
	}

	var items []metricsv1beta1.PodMetrics
	var result namespaceMetrics
	if available {
		listContext, cancel := context.WithTimeout(ctx, min(3*time.Second, s.budget.Timeout))
		items, result = s.loadNamespace(listContext, namespace, limit)
		cancel()
	}
	partial, denied := classifyPartialError(namespace, result.err)
	if denied || partial.Code == CodeAuthorizationUnavailable || partial.Code == CodeAuthenticationUnavailable {
		return result
	}

	// Production verifies identity and creation time independently of the
	// provider. Unverified measurements are never retained.
	var identities map[string]MetricPodIdentity
	if port, verifiesIdentity := s.port.(MetricsIdentityPort); verifiesIdentity {
		if len(items) > 0 || s.retention.hasNamespace(selection, namespace) {
			identities, err = port.MetricPodIdentities(ctx, namespace, s.budget)
			if err != nil {
				if result.err == nil {
					result.err, result.complete = err, false
				}
				return result
			}
			if identities == nil {
				identities = map[string]MetricPodIdentity{}
			}
		} else {
			return result
		}
	}
	now := s.clock.Now()
	for _, item := range items {
		if item.Namespace != namespace || item.Name == "" {
			continue
		}
		if identities != nil {
			identity, ok := identities[item.Name]
			if !ok || identity.UID == "" || identity.CreatedAt.IsZero() || item.Timestamp.Time.Before(identity.CreatedAt) ||
				(item.UID != "" && string(item.UID) != identity.UID) {
				continue
			}
			if item.Timestamp.Add(-item.Window.Duration).Before(identity.CreatedAt) {
				// A CPU window spanning Pod creation cannot safely be attributed
				// to this UID. Memory is a point-in-time working set.
				item = *item.DeepCopy()
				for index := range item.Containers {
					delete(item.Containers[index].Usage, corev1.ResourceCPU)
				}
			}
			item.UID = types.UID(identity.UID)
		}
		if !((metricPoint{SampledAt: item.Timestamp.Time}).fresh(now, RetentionTTL)) {
			continue
		}
		pod, err := convertMetric(item)
		if err != nil {
			result.err, result.complete = err, false
			continue
		}
		result.window = max(result.window, *pod.WindowSeconds)
		if pod.UID != "" && len(pod.Containers) <= maxRetainedContainers {
			s.retention.StorePod(selection.cacheCluster(), selection.Context, namespace, pod.Pod, pod.UID,
				*pod.WindowSeconds, pod.Containers, item.Timestamp.Time)
		} else {
			result.pods = append(result.pods, pod)
		}
	}
	for _, pod := range s.retention.LoadNamespace(selection.cacheCluster(), selection.Context, namespace, identities) {
		result.window = max(result.window, *pod.WindowSeconds)
		result.pods = append(result.pods, pod)
	}
	sortMetricPods(result.pods)
	return result
}

func (s *MetricsService) loadNamespace(ctx context.Context, namespace string, limit int) ([]metricsv1beta1.PodMetrics, namespaceMetrics) {
	var items []metricsv1beta1.PodMetrics
	var result namespaceMetrics
	continuation := ""
	for page := 0; page < s.budget.MaxPages; page++ {
		remaining := limit - len(items)
		response, err := s.port.ListPodMetrics(ctx, namespace, PageRequest{Limit: min(s.budget.PageSize, remaining), Continue: continuation})
		if err != nil {
			result.err = err
			return items, result
		}
		result.window = max(result.window, int64(response.Window/time.Second))
		items = append(items, response.Items[:min(len(response.Items), remaining)]...)
		if len(response.Items) > remaining || len(items) == limit && response.Continue != "" {
			break
		}
		if response.Continue == "" {
			result.complete = true
			return items, result
		}
		if response.Continue == continuation {
			break
		}
		continuation = response.Continue
	}
	result.truncated = true
	return items, result
}

func sortMetricPods(pods []PodMetricDTO) {
	sort.Slice(pods, func(i, j int) bool {
		if pods[i].Namespace != pods[j].Namespace {
			return pods[i].Namespace < pods[j].Namespace
		}
		return pods[i].Pod < pods[j].Pod
	})
}

func (value *MetricsDTO) RebuildRanks() {
	value.TopCPU = make([]MetricRankDTO, 0, len(value.Pods))
	value.TopMemory = make([]MetricRankDTO, 0, len(value.Pods))
	for _, pod := range value.Pods {
		rank := MetricRankDTO{Namespace: pod.Namespace, Pod: pod.Pod, CPUMillicores: pod.CPUMillicores, MemoryBytes: pod.MemoryBytes}
		if rank.CPUMillicores != nil {
			value.TopCPU = append(value.TopCPU, rank)
		}
		if rank.MemoryBytes != nil {
			value.TopMemory = append(value.TopMemory, rank)
		}
	}
	sort.Slice(value.TopCPU, func(i, j int) bool {
		return rankBefore(value.TopCPU[i], value.TopCPU[j], *value.TopCPU[i].CPUMillicores, *value.TopCPU[j].CPUMillicores)
	})
	sort.Slice(value.TopMemory, func(i, j int) bool {
		return rankBefore(value.TopMemory[i], value.TopMemory[j], *value.TopMemory[i].MemoryBytes, *value.TopMemory[j].MemoryBytes)
	})
	value.TopCPU = value.TopCPU[:min(10, len(value.TopCPU))]
	value.TopMemory = value.TopMemory[:min(10, len(value.TopMemory))]
}

func rankBefore(left, right MetricRankDTO, leftValue, rightValue int64) bool {
	if leftValue != rightValue {
		return leftValue > rightValue
	}
	if left.Namespace != right.Namespace {
		return left.Namespace < right.Namespace
	}
	return left.Pod < right.Pod
}
