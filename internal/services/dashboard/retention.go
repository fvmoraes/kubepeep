package dashboard

import (
	"sort"
	"sync"
	"time"
)

// RetentionTTL bounds how long the last valid CPU and memory sample keeps
// being served after the provider stops reporting it. The requirement is a
// hard product rule: two minutes, measured from the sample's own timestamp —
// never from a failed collection attempt.
const RetentionTTL = 120 * time.Second

const maxRetentionPods = 10_000
const maxRetainedContainers = 100

// metricPoint is one independently expiring measurement. CPU and memory carry
// separate points because providers may refresh one without the other, and a
// zero value collected for real is still a valid sample.
type metricPoint struct {
	Value     int64
	SampledAt time.Time
}

func (point metricPoint) fresh(reference time.Time, ttl time.Duration) bool {
	return !point.SampledAt.IsZero() && !point.SampledAt.After(reference) && reference.Sub(point.SampledAt) < ttl
}

type retainedContainer struct {
	CPU    metricPoint
	Memory metricPoint
}

type retainedPod struct {
	WindowSeconds int64
	containers    map[string]retainedContainer
}

func (pod *retainedPod) latestSample() time.Time {
	latest := time.Time{}
	for _, container := range pod.containers {
		for _, point := range []metricPoint{container.CPU, container.Memory} {
			if !point.SampledAt.IsZero() && (latest.IsZero() || point.SampledAt.After(latest)) {
				latest = point.SampledAt
			}
		}
	}
	return latest
}

// Container and metric type are separate points within the Pod identity.
type retentionKey struct {
	Cluster   string
	Context   string
	Namespace string
	Pod       string
	UID       string
}

const retentionSweepInterval = 256

// MetricsRetention stores the last valid sample per Pod, container and metric.
// Failed collections never renew a point. It is safe for concurrent use.
type MetricsRetention struct {
	mu      sync.Mutex
	entries map[retentionKey]*retainedPod
	stores  int
	ttl     time.Duration
	maxPods int
	now     func() time.Time
}

func NewMetricsRetention(now func() time.Time) *MetricsRetention {
	if now == nil {
		now = time.Now
	}
	return &MetricsRetention{entries: make(map[retentionKey]*retainedPod), ttl: RetentionTTL, maxPods: maxRetentionPods, now: now}
}

func (cache *MetricsRetention) hasNamespace(selection Selection, namespace string) bool {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cluster := selection.cacheCluster()
	for key := range cache.entries {
		if key.Cluster == cluster && key.Context == selection.Context && key.Namespace == namespace {
			return true
		}
	}
	return false
}

func (cache *MetricsRetention) StorePod(cluster, contextName, namespace, pod, uid string, windowSeconds int64, containers []ContainerMetricDTO, sampledAt time.Time) {
	if cache == nil || pod == "" || namespace == "" || uid == "" || len(containers) > maxRetainedContainers {
		return
	}
	now := cache.now()
	if !(metricPoint{SampledAt: sampledAt}).fresh(now, cache.ttl) {
		return
	}
	key := retentionKey{Cluster: cluster, Context: contextName, Namespace: namespace, Pod: pod, UID: uid}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	entry, exists := cache.entries[key]
	if !exists {
		entry = &retainedPod{containers: make(map[string]retainedContainer, len(containers))}
		cache.entries[key] = entry
	}
	for name, points := range entry.containers {
		if !points.CPU.fresh(now, cache.ttl) && !points.Memory.fresh(now, cache.ttl) {
			delete(entry.containers, name)
		}
	}
	entry.WindowSeconds = windowSeconds
	for _, container := range containers {
		points := entry.containers[container.Name]
		if container.CPUMillicores != nil && sampledAt.After(points.CPU.SampledAt) {
			points.CPU = metricPoint{Value: *container.CPUMillicores, SampledAt: sampledAt}
		}
		if container.MemoryBytes != nil && sampledAt.After(points.Memory.SampledAt) {
			points.Memory = metricPoint{Value: *container.MemoryBytes, SampledAt: sampledAt}
		}
		if _, exists := entry.containers[container.Name]; exists || len(entry.containers) < maxRetainedContainers {
			entry.containers[container.Name] = points
		}
	}
	cache.sweepLocked()
}

// LoadNamespace returns every pod of the namespace that still has at least one
// fresh metric point. Expired points are dropped, not zeroed; a pod whose
// points all expired disappears from the response entirely.
func (cache *MetricsRetention) LoadNamespace(cluster, contextName, namespace string, identities map[string]MetricPodIdentity) []PodMetricDTO {
	if cache == nil || namespace == "" {
		return nil
	}
	reference := cache.now()
	cache.mu.Lock()
	defer cache.mu.Unlock()
	var pods []PodMetricDTO
	for key, entry := range cache.entries {
		if key.Namespace != namespace || key.Cluster != cluster || key.Context != contextName {
			continue
		}
		if identities != nil && identities[key.Pod].UID != key.UID {
			continue
		}
		pod, valid := retentionPodDTO(key, entry, reference, cache.ttl)
		if valid {
			pods = append(pods, pod)
		} else {
			delete(cache.entries, key)
		}
	}
	return pods
}

func retentionPodDTO(key retentionKey, entry *retainedPod, reference time.Time, ttl time.Duration) (PodMetricDTO, bool) {
	pod := PodMetricDTO{Namespace: key.Namespace, Pod: key.Pod, UID: key.UID, Containers: make([]ContainerMetricDTO, 0, len(entry.containers))}
	names := make([]string, 0, len(entry.containers))
	for name := range entry.containers {
		names = append(names, name)
	}
	sort.Strings(names)
	latest := entry.latestSample()
	var oldestCPU, oldestMemory time.Time
	cpuComplete, memoryComplete := true, true
	for _, name := range names {
		points := entry.containers[name]
		container := ContainerMetricDTO{Name: name}
		if points.CPU.fresh(reference, ttl) {
			value := points.CPU.Value
			container.CPUMillicores = &value
			container.CPUSampledAt = metricTimeOverride(points.CPU.SampledAt, latest)
			pod.CPUMillicores = addMetricPoint(pod.CPUMillicores, value)
			cpuComplete = cpuComplete && pod.CPUMillicores != nil
			if oldestCPU.IsZero() || points.CPU.SampledAt.Before(oldestCPU) {
				oldestCPU = points.CPU.SampledAt
			}
		} else {
			cpuComplete = false
		}
		if points.Memory.fresh(reference, ttl) {
			value := points.Memory.Value
			container.MemoryBytes = &value
			container.MemorySampledAt = metricTimeOverride(points.Memory.SampledAt, latest)
			pod.MemoryBytes = addMetricPoint(pod.MemoryBytes, value)
			memoryComplete = memoryComplete && pod.MemoryBytes != nil
			if oldestMemory.IsZero() || points.Memory.SampledAt.Before(oldestMemory) {
				oldestMemory = points.Memory.SampledAt
			}
		} else {
			memoryComplete = false
		}
		if container.CPUMillicores != nil || container.MemoryBytes != nil {
			pod.Containers = append(pod.Containers, container)
		}
	}
	if len(pod.Containers) == 0 {
		return PodMetricDTO{}, false
	}
	if !latest.IsZero() {
		pod.SampledAt = latest.UTC().Format(time.RFC3339Nano)
	}
	if cpuComplete && !oldestCPU.IsZero() {
		pod.CPUSampledAt = metricTimeOverride(oldestCPU, latest)
	} else {
		pod.CPUMillicores = nil
	}
	if memoryComplete && !oldestMemory.IsZero() {
		pod.MemorySampledAt = metricTimeOverride(oldestMemory, latest)
	} else {
		pod.MemoryBytes = nil
	}
	pod.Origin = OriginMetricsAPI
	pod.WindowSeconds = int64Pointer(entry.WindowSeconds)
	return pod, true
}

func metricTimeOverride(sample, common time.Time) string {
	if sample.Equal(common) {
		return ""
	}
	return sample.UTC().Format(time.RFC3339Nano)
}

// sweepLocked removes fully expired pods and enforces the entry bound. The
// caller holds the mutex. Expiry uses the newest point per pod — allocation
// free, unlike the response reconstruction.
func (cache *MetricsRetention) sweepLocked() {
	cache.stores++
	if cache.stores%retentionSweepInterval != 0 && len(cache.entries) <= cache.maxPods {
		return
	}
	reference := cache.now()
	for key, entry := range cache.entries {
		latest := entry.latestSample()
		if latest.IsZero() || reference.Sub(latest) >= cache.ttl {
			delete(cache.entries, key)
		}
	}
	for len(cache.entries) > cache.maxPods {
		oldestKey := retentionKey{}
		oldest := time.Time{}
		for key, entry := range cache.entries {
			sampled := entry.latestSample()
			if oldest.IsZero() || sampled.Before(oldest) {
				oldest, oldestKey = sampled, key
			}
		}
		if oldest.IsZero() {
			clear(cache.entries)
			return
		}
		delete(cache.entries, oldestKey)
	}
}
