package kubernetesruntime

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fvmoraes/kubepeep/internal/adapters/discoverycache"
	"github.com/fvmoraes/kubepeep/internal/observability"
	"github.com/fvmoraes/kubepeep/internal/services/authorization"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
)

// ResourceBackendOptions carries production wiring for the resource backend.
type ResourceBackendOptions struct {
	// StreamingLists enables the optional Kubernetes initial-events watch fast
	// path. It is off by default and falls back to LIST+WATCH when unsupported.
	StreamingLists bool
	// PartialMetadata enables metadata-only LIST/GET calls for views that do
	// not consume spec or status. Unsupported servers fall back to JSON.
	PartialMetadata *bool
	// AdaptiveConcurrency enables bounded AIMD (2..8, starting at 4).
	AdaptiveConcurrency bool
	// IntelligentPrefetch warms bounded related Pod/Event pages after a
	// visible workload page without delaying the visible response.
	IntelligentPrefetch bool
	// ListWindowTimeout bounds one collection fan-out window. Zero falls back
	// to the resources package default; values are clamped to the supported
	// ceiling.
	ListWindowTimeout time.Duration
	// Metrics optionally receives over-fetch instrumentation (items received
	// from Kubernetes versus items returned to the UI). A nil registry keeps
	// collection uninstrumented; this is the default.
	Metrics *observability.Registry
	// ListFanout is an internal benchmark/rollback knob. Four remains the safe
	// default; values above eight are clamped.
	ListFanout int
	// CursorMemory participates in the process-wide in-memory budget without
	// exposing cursor payloads to the Kubernetes adapter.
	CursorMemory CursorMemoryStore
	// MemoryBudget bounds cached and live watch snapshots, screen pages and
	// cursor payloads together. Zero uses the sum of their default budgets.
	MemoryBudget int64
	PodHistory   resources.PodHistoryRepository
	// DiscoveryCacheDir enables the persistent API catalog cache under this
	// absolute directory. Empty keeps the catalog in memory only. The cache
	// holds API resource names only: no credentials, tokens or object data.
	DiscoveryCacheDir string
}

// CursorMemoryStore is the narrow lifecycle surface required by aggregate
// cache pressure. api.CursorStore satisfies it without creating a package
// dependency from the Kubernetes adapter back to the HTTP layer.
type CursorMemoryStore interface {
	Bytes() int64
	PurgeExpired() int
}

// ResourceBackend is the Phase 6 application-facing adapter. It owns no
// credentials: every operation obtains a generation-bound lease from Runtime
// and exposes only resource DTOs or a bounded YAML document.
type ResourceBackend struct {
	runtime           *Runtime
	clients           resourceClientProvider
	authorizer        resources.AuthorizationChecker
	redactor          resources.TextRedactor
	podHistory        resources.PodHistoryRepository
	historySelection  func() (namespaces.SelectionBinding, namespaces.ScopeResolution)
	historyQueue      chan podHistoryWrite
	historyDone       chan struct{}
	historyQueueMu    sync.RWMutex
	stopHistory       func()
	now               func() time.Time
	discovery         *resources.DiscoveryStore
	discoveryOnce     sync.Once
	jobRunsMu         sync.Mutex
	jobRuns           map[jobRunCacheKey]jobRunCacheEntry
	jobRunsEpoch      uint64
	jobRunsGeneration string
	jobRunsClosed     bool

	listWindowTimeout      time.Duration
	metrics                *observability.Registry
	listFanout             int
	listCoalescerOnce      sync.Once
	listCoalescer          *resources.RequestCoalescer
	collectionCache        *resources.CollectionCache
	resourceCache          *resources.ResourceCache
	scheduler              *resources.RequestScheduler
	disablePartialMetadata bool
	intelligentPrefetch    bool
	cursorMemory           CursorMemoryStore
	memoryBudget           int64
	prefetchMu             sync.Mutex
	prefetchClosed         bool
	prefetchNextID         uint64
	prefetchCancels        map[uint64]context.CancelFunc
	prefetchWG             sync.WaitGroup

	watchMu         sync.Mutex
	watchManager    *resources.WatchManager
	watchGeneration string
	watchBindings   map[string]namespaces.SelectionBinding
}

func NewResourceBackend(runtime *Runtime, authorizer resources.AuthorizationChecker, redactor resources.TextRedactor) (*ResourceBackend, error) {
	return NewResourceBackendWithOptions(runtime, authorizer, redactor, ResourceBackendOptions{})
}

func NewResourceBackendWithOptions(runtime *Runtime, authorizer resources.AuthorizationChecker, redactor resources.TextRedactor, options ResourceBackendOptions) (*ResourceBackend, error) {
	if runtime == nil || authorizer == nil {
		return nil, errors.New("resource backend: runtime and authorizer are required")
	}
	memoryBudget := options.MemoryBudget
	if memoryBudget <= 0 {
		memoryBudget = int64(128<<20 + resources.DefaultCollectionCacheMaxBytes + 32<<20)
	}
	partialMetadata := true
	if options.PartialMetadata != nil {
		partialMetadata = *options.PartialMetadata
	}
	// Reserve 32 MiB of the previous 128 MiB snapshot allowance for live
	// workers, which retain DTO copies independently of the resource cache.
	resourceCache := resources.NewResourceCache(resources.ResourceCacheConfig{MaxBytes: (128 << 20) - resources.DefaultWatchSnapshotBytes, Metrics: options.Metrics})
	backend := &ResourceBackend{
		runtime: runtime, clients: runtimeResourceClientProvider{runtime: runtime}, authorizer: authorizer, redactor: redactor, now: time.Now,
		listWindowTimeout: resources.NormalizeListWindowTimeout(options.ListWindowTimeout),
		metrics:           options.Metrics,
		listFanout:        resources.NormalizeFanout(options.ListFanout),
		watchBindings:     make(map[string]namespaces.SelectionBinding),
		collectionCache:   resources.NewCollectionCacheWithMetrics(0, 0, 0, nil, options.Metrics),
		resourceCache:     resourceCache,
		scheduler: resources.NewRequestSchedulerWithConfig(resources.SchedulerConfig{
			Minimum: 2, Initial: 4, Maximum: 8, Adaptive: options.AdaptiveConcurrency,
		}, nil),
		disablePartialMetadata: !partialMetadata,
		intelligentPrefetch:    options.IntelligentPrefetch,
		prefetchCancels:        make(map[uint64]context.CancelFunc),
		cursorMemory:           options.CursorMemory,
		memoryBudget:           memoryBudget,
		podHistory:             options.PodHistory,
	}
	var persistence resources.DiscoveryPersistence
	if options.DiscoveryCacheDir != "" {
		// A cache that cannot be created must never stop the product: discovery
		// then simply stays in memory.
		if disk, err := discoverycache.NewDisk(options.DiscoveryCacheDir); err == nil {
			persistence = disk
		}
	}
	backend.discovery = resources.NewDiscoveryStore(resources.DiscoveryStoreConfig{Persistence: persistence})
	runtime.SetActivationHook(backend.WarmDiscovery)
	backend.watchManager = resources.NewWatchManagerWithConfig(&resourceWatchPort{backend: backend}, resources.WatchManagerConfig{
		Metrics: options.Metrics, StreamingLists: options.StreamingLists,
		Cache: resourceCache,
		OnChange: func(key resources.WatchKey) {
			if collection, ok := collectionForTopic(key.Topic); ok {
				backend.collectionCache.InvalidateCollection(key.Generation, collection)
			}
		},
	})
	return backend, nil
}

func (backend *ResourceBackend) OnGeneration(next string) {
	backend.jobRunsMu.Lock()
	backend.jobRunsEpoch++
	backend.jobRunsGeneration = next
	clear(backend.jobRuns)
	backend.jobRunsMu.Unlock()
	backend.collectionCache.SwitchGeneration(next)
	backend.watchMu.Lock()
	previous := backend.watchGeneration
	backend.watchGeneration = next
	if previous != "" && previous != next {
		delete(backend.watchBindings, previous)
	}
	manager := backend.watchManager
	backend.watchMu.Unlock()
	if manager != nil && previous != "" && previous != next {
		manager.CancelGeneration(previous)
	}
	backend.enforceMemoryBudget()
}

func (backend *ResourceBackend) Close() {
	if backend.stopHistory != nil {
		backend.stopHistory()
	}
	backend.stopPrefetch()
	backend.discoveryStore().Close()
	backend.watchMu.Lock()
	manager := backend.watchManager
	backend.watchManager = nil
	backend.watchMu.Unlock()
	if manager != nil {
		manager.Close()
	}
	backend.requestCoalescer().Close()
	backend.jobRunsMu.Lock()
	backend.jobRunsEpoch++
	backend.jobRunsClosed = true
	clear(backend.jobRuns)
	backend.jobRunsMu.Unlock()
}

func (backend *ResourceBackend) activeWatchManager() *resources.WatchManager {
	backend.watchMu.Lock()
	defer backend.watchMu.Unlock()
	return backend.watchManager
}

type ResourceMemoryStats struct {
	ResourceBytes      int
	WatchBytes         int
	CollectionBytes    int
	CursorBytes        int64
	IdleWatchesEvicted int
	ExpiredCursors     int
	ResourceEntries    int
	CollectionEntries  int
	ResourceEvictions  uint64
}

func (backend *ResourceBackend) memoryStats() ResourceMemoryStats {
	if backend == nil {
		return ResourceMemoryStats{}
	}
	resourceStats := backend.resourceCache.Stats()
	collectionStats := backend.collectionCache.Stats()
	stats := ResourceMemoryStats{
		ResourceBytes: resourceStats.Bytes, CollectionBytes: collectionStats.Bytes,
		ResourceEntries: resourceStats.Entries, CollectionEntries: collectionStats.Entries,
		ResourceEvictions: resourceStats.Evictions,
	}
	if backend.cursorMemory != nil {
		stats.CursorBytes = backend.cursorMemory.Bytes()
	}
	if manager := backend.activeWatchManager(); manager != nil {
		stats.WatchBytes = manager.SnapshotBytes()
	}
	return stats
}

func (backend *ResourceBackend) MemoryStats() ResourceMemoryStats { return backend.memoryStats() }

func (backend *ResourceBackend) LocalIndex(generation string, expectedNamespaces []string) resources.LocalIndexSnapshot {
	if backend == nil || backend.resourceCache == nil {
		return resources.LocalIndexSnapshot{Generation: generation}
	}
	return backend.resourceCache.LocalIndex(generation, expectedNamespaces...)
}

func (backend *ResourceBackend) Investigation(generation, kind, namespace, name string, expectedNamespaces []string) resources.Investigation {
	return backend.LocalIndex(generation, expectedNamespaces).Investigate(kind, namespace, name)
}

func (backend *ResourceBackend) memoryOverBudget(stats ResourceMemoryStats) bool {
	return backend != nil && backend.memoryBudget > 0 && int64(stats.ResourceBytes+stats.WatchBytes+stats.CollectionBytes)+stats.CursorBytes > backend.memoryBudget
}

// enforceMemoryBudget coordinates the independently bounded stores in the
// documented pressure order: idle watches, expired cursors, unreferenced
// resource snapshots, then least-recently-used screen pages.
func (backend *ResourceBackend) enforceMemoryBudget() ResourceMemoryStats {
	stats := backend.memoryStats()
	if !backend.memoryOverBudget(stats) {
		return stats
	}
	idleWatchesEvicted := 0
	if manager := backend.activeWatchManager(); manager != nil {
		idleWatchesEvicted = manager.EvictIdle()
	}
	stats = backend.memoryStats()
	if !backend.memoryOverBudget(stats) {
		stats.IdleWatchesEvicted = idleWatchesEvicted
		return stats
	}
	expiredCursors := 0
	if backend.cursorMemory != nil {
		expiredCursors = backend.cursorMemory.PurgeExpired()
	}
	stats = backend.memoryStats()
	if !backend.memoryOverBudget(stats) {
		stats.IdleWatchesEvicted = idleWatchesEvicted
		stats.ExpiredCursors = expiredCursors
		return stats
	}
	backend.collectionCache.PurgeExpired()
	stats = backend.memoryStats()
	if !backend.memoryOverBudget(stats) {
		stats.IdleWatchesEvicted = idleWatchesEvicted
		stats.ExpiredCursors = expiredCursors
		return stats
	}
	backend.resourceCache.EvictInactive(0)
	stats = backend.memoryStats()
	if backend.memoryOverBudget(stats) {
		total := int64(stats.ResourceBytes+stats.WatchBytes+stats.CollectionBytes) + stats.CursorBytes
		target := stats.CollectionBytes - int(total-backend.memoryBudget)
		backend.collectionCache.EvictLRU(target)
	}
	final := backend.memoryStats()
	final.IdleWatchesEvicted = idleWatchesEvicted
	final.ExpiredCursors = expiredCursors
	return final
}

func resourceSelection(binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution) resources.Selection {
	scope := resolution.ScopeName
	if scope == "" {
		scope = resolution.ScopeSource
	}
	return resources.Selection{Generation: binding.Generation, Context: binding.Context, Scope: scope, Namespaces: append([]string(nil), resolution.Namespaces...)}
}

func collectionForTopic(topic resources.Topic) (resources.Collection, bool) {
	switch topic {
	case resources.TopicPods:
		return resources.CollectionPods, true
	case resources.TopicEvents:
		return resources.CollectionEvents, true
	case resources.TopicWorkloads:
		return resources.CollectionWorkloads, true
	case resources.TopicServices:
		return resources.CollectionServices, true
	case resources.TopicIngresses:
		return resources.CollectionIngresses, true
	case resources.TopicEndpointSlices:
		return resources.CollectionEndpointSlices, true
	case resources.TopicConfigMaps:
		return resources.CollectionConfigMaps, true
	case resources.TopicPVCs:
		return resources.CollectionPersistentVolumeClaims, true
	default:
		return "", false
	}
}

func topicForCollection(collection resources.Collection) (resources.Topic, bool) {
	switch collection {
	case resources.CollectionPods:
		return resources.TopicPods, true
	case resources.CollectionEvents:
		return resources.TopicEvents, true
	case resources.CollectionWorkloads:
		return resources.TopicWorkloads, true
	case resources.CollectionServices:
		return resources.TopicServices, true
	case resources.CollectionIngresses:
		return resources.TopicIngresses, true
	case resources.CollectionEndpointSlices:
		return resources.TopicEndpointSlices, true
	case resources.CollectionConfigMaps:
		return resources.TopicConfigMaps, true
	case resources.CollectionPersistentVolumeClaims:
		return resources.TopicPVCs, true
	default:
		return "", false
	}
}

type originListerFunc[T resources.ListItem] func(context.Context, resources.PageRequest) (resources.OriginPage[T], error)

func (function originListerFunc[T]) ListPage(ctx context.Context, request resources.PageRequest) (resources.OriginPage[T], error) {
	return function(ctx, request)
}

func collectFilteredResource[T resources.ListItem](
	ctx context.Context,
	backend *ResourceBackend,
	binding namespaces.SelectionBinding,
	resolution namespaces.ScopeResolution,
	collection resources.Collection,
	options resources.ListOptions,
	cursor *resources.CompositeCursor[T],
	less func(T, T) bool,
	list originListerFunc[T],
	filterSort func([]T, resources.ListOptions) []T,
) (resources.ListResult[T], error) {
	defer backend.enforceMemoryBudget()
	normalized, err := resources.NormalizeListOptions(collection, options)
	if err != nil {
		return resources.ListResult[T]{}, err
	}
	key, err := collectionRequestKey(binding, resolution, collection, normalized, cursor)
	if err != nil {
		return resources.ListResult[T]{}, err
	}
	coalescingKey := key
	if normalized.Priority != resources.PriorityVisible {
		coalescingKey += ":speculative"
	}
	value, err := backend.requestCoalescer().Do(ctx, coalescingKey, func(shared context.Context) (any, error) {
		topic, mapped := topicForCollection(collection)
		if mapped {
			if cached, ok := resources.LoadCollectionPage[T](shared, backend.collectionCache, key, binding.Generation, backend.authorizer); ok && cached.Cursor != nil {
				origins := make([]resources.Origin, 0, len(cached.Cursor.Origins))
				for _, state := range cached.Cursor.Origins {
					origins = append(origins, state.Origin)
				}
				if manager := backend.activeWatchManager(); manager != nil && manager.Covers(watchCoverageSelection(binding, resolution, origins), topic, origins) {
					backend.metrics.IncCounter(observability.CollectionCacheHitsTotalName, map[string]string{"resource": string(collection)})
					return cached, nil
				}
			}
			backend.metrics.IncCounter(observability.CollectionCacheMissesTotalName, map[string]string{"resource": string(collection)})
		}
		var token resources.CollectionCacheToken
		cacheable := false
		if mapped {
			token, cacheable = backend.collectionCache.Begin(binding.Generation, key)
			if cacheable && cursor == nil {
				if local, ok := collectFromWatchSnapshots(shared, backend, binding, resolution, collection, topic, normalized, filterSort); ok {
					if cacheable {
						resources.StoreCollectionPage(backend.collectionCache, token, collection, local)
					}
					return local, nil
				}
			}
		}
		release, scheduleErr := backend.scheduler.Acquire(shared, normalized.Priority)
		if scheduleErr != nil {
			return resources.ListResult[T]{}, scheduleErr
		}
		started := time.Now()
		result, collectErr := collectResource(shared, backend, binding, resolution, collection, normalized, cursor, less, list)
		if cursor == nil && resources.ErrorCodeOf(collectErr) == resources.CodeCursorExpired && shared.Err() == nil {
			result, collectErr = collectResource(shared, backend, binding, resolution, collection, normalized, nil, less, list)
		}
		backend.scheduler.Observe(time.Since(started), resources.ErrorCodeOf(collectErr) == resources.CodeRateLimited, resources.ErrorCodeOf(collectErr) == resources.CodeUpstreamTimeout || errors.Is(collectErr, context.DeadlineExceeded))
		release()
		if collectErr == nil {
			result.Items = filterSort(result.Items, normalized)
			markCollectionScope(&result, cursor == nil)
			if cacheable {
				resources.StoreCollectionPage(backend.collectionCache, token, collection, result)
			}
		} else if resources.ErrorCodeOf(collectErr) == resources.CodeForbidden {
			backend.collectionCache.InvalidateCollection(binding.Generation, collection)
		}
		return result, collectErr
	})
	result, ok := value.(resources.ListResult[T])
	if err == nil && !ok {
		return resources.ListResult[T]{}, resourceDomain(resources.CodeClusterUnavailable, "The resource request could not be completed.", nil)
	}
	return result, err
}

// A complete, authorized watch snapshot can satisfy a bounded first page
// without another Kubernetes LIST. Larger or incomplete snapshots keep the
// established paginated LIST path and its cursor semantics.
func collectFromWatchSnapshots[T resources.ListItem](ctx context.Context, backend *ResourceBackend, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, collection resources.Collection, topic resources.Topic, options resources.ListOptions, filterSort func([]T, resources.ListOptions) []T) (resources.ListResult[T], bool) {
	manager := backend.activeWatchManager()
	if manager == nil {
		return resources.ListResult[T]{}, false
	}
	var origins []resources.Origin
	var err error
	if resolution.PreferGlobal && len(options.Namespaces) == 0 {
		origins, err = resources.GlobalOriginsFor(collection, options.Kinds)
	} else {
		var names []string
		names, err = resources.ResolveNamespaces(resolution.Namespaces, options.Namespaces)
		if err == nil {
			origins, err = resources.OriginsFor(collection, names, options.Kinds)
		}
	}
	if err != nil || len(origins) == 0 {
		return resources.ListResult[T]{}, false
	}
	snapshots, covered := manager.SnapshotsFor(watchCoverageSelection(binding, resolution, origins), topic, origins)
	if !covered {
		return resources.ListResult[T]{}, false
	}
	items := make([]T, 0)
	snapshotBytes := 0
	cursor := resources.NewCompositeCursor[T](origins)
	for index := range cursor.Origins {
		origin := cursor.Origins[index].Origin
		capability := backend.authorizer.Check(ctx, authorization.Key{Generation: binding.Generation, Namespace: origin.Namespace, APIGroup: origin.APIGroup, Resource: origin.Resource, Verb: "list"})
		if capability.Decision != authorization.DecisionAllowed {
			return resources.ListResult[T]{}, false
		}
		snapshot := snapshots[origin.Key()]
		if len(items)+len(snapshot.Items) > resources.MaximumSnapshotItems {
			return resources.ListResult[T]{}, false
		}
		encoded, encodeErr := json.Marshal(snapshot.Items)
		if encodeErr != nil || snapshotBytes+len(encoded) > resources.MaximumSnapshotBytes {
			return resources.ListResult[T]{}, false
		}
		snapshotBytes += len(encoded)
		for _, object := range snapshot.Items {
			item, ok := object.(T)
			if !ok {
				return resources.ListResult[T]{}, false
			}
			items = append(items, item)
		}
		cursor.Origins[index].ResourceVersion = snapshot.ResourceVersion
		cursor.Origins[index].Exhausted = true
	}
	items = filterSort(items, options)
	if len(items) > options.Limit {
		return resources.ListResult[T]{}, false
	}
	completed := len(resolution.Namespaces)
	if len(options.Namespaces) != 0 {
		completed = len(options.Namespaces)
	}
	return resources.ListResult[T]{
		Items: items, Cursor: &cursor,
		Page:        resources.PageDTO{Limit: options.Limit, Complete: true, FilterScope: resources.FilterScopeCollection},
		Coverage:    resources.CoverageDTO{RequestedNamespaces: completed, CompletedNamespaces: completed, DeniedNamespaces: []string{}, Failed: []resources.PartialErrorDTO{}},
		CollectedAt: time.Now().UTC(),
	}, true
}

// An authorized all-namespaces WATCH uses the single Kubernetes global origin
// as its effective origin. Match that identity only for global cursor/snapshot
// origins; namespaced fan-out must retain its exact resolved namespace set.
func watchCoverageSelection(binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, origins []resources.Origin) resources.Selection {
	selection := resourceSelection(binding, resolution)
	if !resolution.PreferGlobal || len(origins) == 0 {
		return selection
	}
	for _, origin := range origins {
		if origin.Namespace != "" {
			return selection
		}
	}
	selection.Namespaces = []string{""}
	return selection
}

func (backend *ResourceBackend) requestCoalescer() *resources.RequestCoalescer {
	backend.listCoalescerOnce.Do(func() {
		backend.listCoalescer = resources.NewRequestCoalescer()
	})
	return backend.listCoalescer
}

func (backend *ResourceBackend) listRetryPolicy() resources.RetryPolicy {
	return resources.RetryPolicy{OnThrottle: func() { backend.scheduler.Observe(0, true, false) }}
}

func collectionRequestKey[T resources.ListItem](binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, collection resources.Collection, options resources.ListOptions, cursor *resources.CompositeCursor[T]) (string, error) {
	material := struct {
		Binding    namespaces.SelectionBinding
		Resolution namespaces.ScopeResolution
		Collection resources.Collection
		Options    resources.ListOptions
		Cursor     *resources.CompositeCursor[T]
	}{binding, resolution, collection, options, cursor}
	encoded, err := json.Marshal(material)
	if err != nil {
		return "", fmt.Errorf("encode collection request identity: %w", err)
	}
	digest := sha256.Sum256(encoded)
	return fmt.Sprintf("%x", digest), nil
}

func collectResource[T resources.ListItem](
	ctx context.Context,
	backend *ResourceBackend,
	binding namespaces.SelectionBinding,
	resolution namespaces.ScopeResolution,
	collection resources.Collection,
	options resources.ListOptions,
	cursor *resources.CompositeCursor[T],
	less func(T, T) bool,
	list originListerFunc[T],
) (resources.ListResult[T], error) {
	cursorGlobal, cursorNamespaced, err := listCursorMode(cursor)
	if err != nil {
		return resources.ListResult[T]{}, err
	}
	preferredNamespace := preferredListNamespace(resolution, options)
	globalCandidate := preferredNamespace == "" && resolution.PreferGlobal && len(options.Namespaces) == 0 && !cursorNamespaced
	if globalCandidate {
		origins, originsErr := resources.GlobalOriginsFor(collection, options.Kinds)
		if originsErr != nil {
			return resources.ListResult[T]{}, originsErr
		}
		decision := globalListDecision(ctx, backend.authorizer, binding.Generation, origins)
		if decision == authorization.DecisionAllowed || decision == authorization.DecisionUnknown && cursorGlobal {
			backend.metrics.IncCounter(observability.ResourceListsTotalName, map[string]string{"resource": string(collection), "strategy": "global"})
			selection := resourceSelection(binding, resolution)
			selection.Namespaces = []string{""}
			var received atomic.Int64
			started := time.Now()
			result, collectErr := resources.Collect(ctx, resources.CollectionRequest[T]{
				ReadThroughUnknown: true,
				Selection:          selection, Options: options, Origins: origins, Cursor: cursor,
				Lister: countingLister(list, &received, backend, binding), Authorizer: backend.authorizer, Less: less,
				Timeout:             backend.listWindowTimeout,
				RequestedNamespaces: len(resolution.Namespaces),
				Fanout:              backend.listFanout,
				NativeIdentityOrder: true,
				Retry:               backend.listRetryPolicy(),
			})
			observeListDuration(backend.metrics, collection, "global", started)
			if collectErr == nil {
				backend.observeList(collection, int(received.Load()), len(result.Items))
			}
			return result, collectErr
		}
		if cursorGlobal {
			if decision == authorization.DecisionDenied {
				return resources.ListResult[T]{}, resourceDomain(resources.CodeForbidden, "Access to this resource was denied.", nil)
			}
			return resources.ListResult[T]{}, resourceDomain(resources.CodeAuthorizationUnavailable, "Authorization could not be confirmed.", nil)
		}
	}
	if preferredNamespace == "" && globalScopeFilterEligible(collection) && !resolution.PreferGlobal && !cursorNamespaced && len(resolution.Namespaces) > 1 && (len(options.Namespaces) != 1 || cursorGlobal) {
		names, namesErr := resources.ResolveNamespaces(resolution.Namespaces, options.Namespaces)
		if namesErr != nil {
			return resources.ListResult[T]{}, namesErr
		}
		origins, originsErr := resources.GlobalOriginsFor(collection, options.Kinds)
		if originsErr != nil {
			return resources.ListResult[T]{}, originsErr
		}
		// listGlobalPageInScope bounds its raw scan per call, which only bounds
		// the request while the strategy calls the lister once per window.
		// That holds for GlobalNative, and GlobalNative is selected only for a
		// single origin. A multi-GVR collection would land on LazyMerge, which
		// re-enters the lister every round while any origin advanced, so it
		// falls through to the per-namespace fan-out below rather than scanning
		// without a request-level bound.
		if len(origins) == 1 {
			decision := globalListDecision(ctx, backend.authorizer, binding.Generation, origins)
			if decision == authorization.DecisionAllowed || decision == authorization.DecisionUnknown && cursorGlobal {
				allowed := make(map[string]struct{}, len(names))
				for _, name := range names {
					allowed[name] = struct{}{}
				}
				selection := resourceSelection(binding, resolution)
				selection.Namespaces = []string{""}
				var received atomic.Int64
				counted := countingLister(list, &received, backend, binding)
				started := time.Now()
				result, collectErr := resources.Collect(ctx, resources.CollectionRequest[T]{
					ReadThroughUnknown: true,
					Selection:          selection, Options: options, Origins: origins, Cursor: cursor,
					Lister: originListerFunc[T](func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[T], error) {
						return listGlobalPageInScope(ctx, page, counted, allowed)
					}),
					Authorizer: backend.authorizer, Less: less, Timeout: backend.listWindowTimeout,
					RequestedNamespaces: len(names), Fanout: backend.listFanout, NativeIdentityOrder: true,
					Retry: backend.listRetryPolicy(),
				})
				observeListDuration(backend.metrics, collection, "global", started)
				if collectErr == nil {
					backend.observeList(collection, int(received.Load()), len(result.Items))
				}
				return result, collectErr
			}
			if cursorGlobal {
				if decision == authorization.DecisionDenied {
					return resources.ListResult[T]{}, resourceDomain(resources.CodeForbidden, "The global list grant required by this cursor is unavailable.", nil)
				}
				return resources.ListResult[T]{}, resourceDomain(resources.CodeAuthorizationUnavailable, "Authorization could not be confirmed.", nil)
			}
		}
	}
	if len(options.Namespaces) == 0 && len(resolution.Namespaces) > resources.MaximumNamespaces {
		return resources.ListResult[T]{}, resourceDomain(resources.CodeLimitExceeded, "The selected scope is too large for namespace list fan-out; narrow the namespace filter.", nil)
	}
	names, err := resources.ResolveNamespaces(resolution.Namespaces, options.Namespaces)
	if err != nil {
		return resources.ListResult[T]{}, err
	}
	selection := resourceSelection(binding, resolution)
	selection.Namespaces = names
	origins, err := resources.OriginsFor(collection, names, options.Kinds)
	if err != nil {
		return resources.ListResult[T]{}, err
	}
	var received atomic.Int64
	backend.metrics.IncCounter(observability.ResourceListsTotalName, map[string]string{"resource": string(collection), "strategy": "fanout"})
	started := time.Now()
	result, collectErr := resources.Collect(ctx, resources.CollectionRequest[T]{
		ReadThroughUnknown: true,
		Selection:          selection, Options: options, Origins: origins, Cursor: cursor,
		Lister: countingLister(list, &received, backend, binding), Authorizer: backend.authorizer, Less: less,
		Timeout:             backend.listWindowTimeout,
		RequestedNamespaces: len(names),
		Fanout:              backend.listFanout,
		NativeIdentityOrder: true,
		GlobalGrantFastPath: true,
		PreferredNamespace:  preferredNamespace,
		Retry:               backend.listRetryPolicy(),
	})
	observeListDuration(backend.metrics, collection, "fanout", started)
	if collectErr == nil {
		backend.observeList(collection, int(received.Load()), len(result.Items))
	}
	return result, collectErr
}

func preferredListNamespace(resolution namespaces.ScopeResolution, options resources.ListOptions) string {
	if resolution.DefaultNamespace == nil || !slices.Contains(resolution.Namespaces, *resolution.DefaultNamespace) {
		return ""
	}
	if len(options.Namespaces) > 0 && !slices.Contains(options.Namespaces, *resolution.DefaultNamespace) {
		return ""
	}
	return *resolution.DefaultNamespace
}

// globalScopeScanPages bounds the raw pages one call of listGlobalPageInScope
// may scan. It is a per-call bound, and that is only a per-request bound while
// the strategy calls the lister once per window.
//
// GlobalNative does exactly one fetch per window and is selected only for a
// single origin. LazyMerge, which serves several origins, re-enters the lister
// every round while any origin advanced, and a page that filtered every row
// out still counts as advancing: a sparse scope would scan this many pages per
// origin per round until the collection window times out. So the caller
// requires a single global origin before engaging, which keeps the strategy on
// GlobalNative and keeps this bound meaningful.
const globalScopeScanPages = 5

// globalScopeFilterEligible reports whether a collection may answer an
// explicit namespace scope with one cluster-wide LIST filtered back to that
// scope, instead of one LIST per namespace. Four properties are required:
//
//   - rows are namespaced, so resources.NamespacedListItem can filter them;
//   - the collection is a Kubernetes built-in, whose native LIST order is
//     namespace-major, which the scan's early exit depends on;
//   - the collection's default sort is identity ascending, which *is*
//     namespace-major order, so the bounded scan admits rows in the order the
//     caller asked for;
//   - a cluster-wide read does not widen sensitivity beyond the fan-out it
//     replaces.
//
// Secrets fail the fourth property. Dynamic and CRD collections fail the
// second: an aggregated API server need not preserve namespace-major
// ordering, so the early exit could drop rows.
//
// Events fail the third. Their default sort is timestamp descending
// (options.go rulesByCollection), so a scan that fills the page from the
// alphabetically-first namespaces would change which rows reach page one:
// fan-out draws a chunk from every namespace in the scope, and the newest
// event could otherwise sit arbitrarily deep in the cursor.
//
// Workloads fail a bound rather than a property, and the guard below enforces
// it structurally: see globalScopeScanPages.
func globalScopeFilterEligible(collection resources.Collection) bool {
	switch collection {
	case resources.CollectionPods, resources.CollectionServices, resources.CollectionIngresses,
		resources.CollectionEndpointSlices, resources.CollectionConfigMaps:
		return true
	default:
		return false
	}
}

// A global LIST is safe for an explicit scope only after a global LIST grant.
// Filter each native page before it reaches the cursor. Bound the raw scan to
// globalScopeScanPages so a scope sparse in a large cluster cannot monopolize
// a request.
func listGlobalPageInScope[T resources.ListItem](ctx context.Context, page resources.PageRequest, list originListerFunc[T], allowed map[string]struct{}) (resources.OriginPage[T], error) {
	result := resources.OriginPage[T]{Origin: page.Origin, Items: []T{}}
	maxNamespace := ""
	for namespace := range allowed {
		if namespace > maxNamespace {
			maxNamespace = namespace
		}
	}
	next := page
	for range globalScopeScanPages {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		fetched, err := list(ctx, next)
		if err != nil {
			return result, err
		}
		if result.ResourceVersion == "" {
			result.ResourceVersion = fetched.ResourceVersion
		}
		lastNamespace := ""
		for _, item := range fetched.Items {
			// Only a namespaced DTO can be filtered back to an explicit
			// scope. globalScopeFilterEligible gates which collections reach
			// this path, so a missing accessor is a wiring defect, not input.
			scoped, ok := any(item).(resources.NamespacedListItem)
			if !ok {
				return result, resourceDomain(resources.CodeClusterUnavailable, "The global list returned an item without a namespace.", nil)
			}
			lastNamespace = scoped.ListNamespace()
			if _, included := allowed[lastNamespace]; included {
				result.Items = append(result.Items, item)
			}
		}
		result.Continue = fetched.Continue
		// Native LIST order is namespace/name for every namespaced built-in
		// collection. Once it passes the last selected namespace, no later
		// raw page can add an allowed row.
		if lastNamespace > maxNamespace {
			result.Continue = ""
			return result, nil
		}
		if result.Continue == "" || len(result.Items) > int(page.Limit) || len(result.Items) >= int(page.Limit) && lastNamespace < maxNamespace {
			return result, nil
		}
		next.Continue = result.Continue
		// A full page at the last selected namespace needs one-item lookahead
		// to distinguish an exact terminal page from a real continuation.
		if len(result.Items) >= int(page.Limit) {
			next.Limit = 1
		} else {
			next.Limit = page.Limit
		}
	}
	return result, nil
}

func listCursorMode[T resources.ListItem](cursor *resources.CompositeCursor[T]) (global, namespaced bool, err error) {
	if cursor == nil {
		return false, false, nil
	}
	for _, state := range cursor.Origins {
		if state.Origin.Namespace == "" {
			global = true
		} else {
			namespaced = true
		}
	}
	if global && namespaced {
		return false, false, resourceDomain(resources.CodeValidationFailed, "The cursor mixes global and namespace list strategies.", nil)
	}
	return global, namespaced, nil
}

func globalListDecision(ctx context.Context, checker resources.AuthorizationChecker, generation string, origins []resources.Origin) authorization.Decision {
	if checker == nil {
		return authorization.DecisionUnknown
	}
	decision := authorization.DecisionAllowed
	for _, origin := range origins {
		capability := checker.Check(ctx, authorization.Key{Generation: generation, Namespace: "", APIGroup: origin.APIGroup, Resource: origin.Resource, Verb: "list"})
		switch capability.Decision {
		case authorization.DecisionAllowed:
		case authorization.DecisionDenied:
			decision = authorization.DecisionDenied
		case authorization.DecisionUnknown:
			return authorization.DecisionUnknown
		default:
			return authorization.DecisionUnknown
		}
	}
	return decision
}

func (backend *ResourceBackend) ListWorkloads(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.WorkloadDTO]) (resources.ListResult[resources.WorkloadDTO], error) {
	result, err := collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionWorkloads, options, cursor, workloadIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.WorkloadDTO], error) {
		return backend.listWorkloadPage(ctx, binding, page)
	}, filterSortWorkloads)
	if err == nil && cursor == nil && options.Priority == resources.PriorityVisible && len(result.Items) > 0 {
		backend.scheduleRelatedPrefetch(ctx, binding, resolution, result.Items[0])
	}
	return result, err
}

func (backend *ResourceBackend) ListPods(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.PodDTO]) (resources.ListResult[resources.PodDTO], error) {
	result, err := collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionPods, options, cursor, podIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.PodDTO], error) {
		return backend.listPodPage(ctx, binding, page)
	}, filterSortPods)
	if err == nil && options.LatestJobRuns && options.Workload == "" && options.FieldSelector == "" {
		result.Items, result.Page.JobRunsPartial = backend.latestJobRunPods(ctx, binding, result.Items)
		if ctx.Err() != nil {
			return resources.ListResult[resources.PodDTO]{}, ctx.Err()
		}
	}
	return result, err
}

func (backend *ResourceBackend) ListEvents(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.EventDTO]) (resources.ListResult[resources.EventDTO], error) {
	return collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionEvents, options, cursor, eventIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.EventDTO], error) {
		return backend.listEventPage(ctx, binding, page)
	}, filterSortEvents)
}

func (backend *ResourceBackend) ListServices(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.ServiceDTO]) (resources.ListResult[resources.ServiceDTO], error) {
	return collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionServices, options, cursor, serviceIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.ServiceDTO], error) {
		return backend.listServicePage(ctx, binding, page)
	}, filterSortServices)
}

func (backend *ResourceBackend) ListIngresses(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.IngressDTO]) (resources.ListResult[resources.IngressDTO], error) {
	return collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionIngresses, options, cursor, ingressIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.IngressDTO], error) {
		return backend.listIngressPage(ctx, binding, page)
	}, filterSortIngresses)
}

func (backend *ResourceBackend) ListEndpointSlices(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.EndpointSliceDTO]) (resources.ListResult[resources.EndpointSliceDTO], error) {
	return collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionEndpointSlices, options, cursor, endpointSliceIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.EndpointSliceDTO], error) {
		return backend.listEndpointSlicePage(ctx, binding, page)
	}, filterSortEndpointSlices)
}

func (backend *ResourceBackend) ListConfigMaps(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.ConfigMapListDTO]) (resources.ListResult[resources.ConfigMapListDTO], error) {
	return collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionConfigMaps, options, cursor, configMapIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.ConfigMapListDTO], error) {
		return backend.listConfigMapPage(ctx, binding, page)
	}, filterSortConfigMaps)
}

func (backend *ResourceBackend) ListSecrets(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.SecretMetadataDTO]) (resources.ListResult[resources.SecretMetadataDTO], error) {
	return collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionSecrets, options, cursor, secretIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.SecretMetadataDTO], error) {
		return backend.listSecretPage(ctx, binding, page)
	}, filterSortSecrets)
}

// clusterCollect runs one cluster-scoped collection window (ADR 0006). The
// local scope label is identity material only; no namespace list applies.
func clusterCollect[T resources.ListItem](ctx context.Context, backend *ResourceBackend, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, collection resources.Collection, options resources.ListOptions, cursor *resources.CompositeCursor[T], less func(T, T) bool, list originListerFunc[T], filterSort func([]T, resources.ListOptions) []T) (resources.ListResult[T], error) {
	normalized, err := resources.NormalizeListOptions(collection, options)
	if err != nil {
		return resources.ListResult[T]{}, err
	}
	key, err := collectionRequestKey(binding, resolution, collection, normalized, cursor)
	if err != nil {
		return resources.ListResult[T]{}, err
	}
	coalescingKey := key
	if normalized.Priority != resources.PriorityVisible {
		coalescingKey += ":speculative"
	}
	value, err := backend.requestCoalescer().Do(ctx, coalescingKey, func(shared context.Context) (any, error) {
		return clusterCollectUncoalesced(shared, backend, binding, resolution, collection, normalized, cursor, less, list, filterSort)
	})
	if err != nil {
		return resources.ListResult[T]{}, err
	}
	result, ok := value.(resources.ListResult[T])
	if !ok {
		return resources.ListResult[T]{}, resourceDomain(resources.CodeClusterUnavailable, "The resource request could not be completed.", nil)
	}
	return result, nil
}

func clusterCollectUncoalesced[T resources.ListItem](ctx context.Context, backend *ResourceBackend, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, collection resources.Collection, options resources.ListOptions, cursor *resources.CompositeCursor[T], less func(T, T) bool, list originListerFunc[T], filterSort func([]T, resources.ListOptions) []T) (resources.ListResult[T], error) {
	release, scheduleErr := backend.scheduler.Acquire(ctx, options.Priority)
	if scheduleErr != nil {
		return resources.ListResult[T]{}, scheduleErr
	}
	defer release()
	normalized, err := resources.NormalizeListOptions(collection, options)
	if err != nil {
		return resources.ListResult[T]{}, err
	}
	origin, err := resources.ClusterOriginFor(collection)
	if err != nil {
		return resources.ListResult[T]{}, err
	}
	selection := resourceSelection(binding, resolution)
	selection.Namespaces = nil
	if selection.Scope == "" {
		// No local scope is active; keep the honest label instead of failing
		// the namespaced selection validation.
		selection.Scope = "none"
	}
	var received atomic.Int64
	backend.metrics.IncCounter(observability.ResourceListsTotalName, map[string]string{"resource": string(collection), "strategy": "global"})
	started := time.Now()
	result, collectErr := resources.Collect(ctx, resources.CollectionRequest[T]{
		ReadThroughUnknown: true,
		Selection:          selection, Options: normalized, Origins: []resources.Origin{origin}, Cursor: cursor,
		Lister: countingLister(list, &received, backend, binding), Authorizer: backend.authorizer, Less: less,
		Timeout:             backend.listWindowTimeout,
		Fanout:              backend.listFanout,
		NativeIdentityOrder: true,
		Retry:               backend.listRetryPolicy(),
	})
	if cursor == nil && resources.ErrorCodeOf(collectErr) == resources.CodeCursorExpired && ctx.Err() == nil {
		result, collectErr = resources.Collect(ctx, resources.CollectionRequest[T]{
			ReadThroughUnknown: true,
			Selection:          selection, Options: normalized, Origins: []resources.Origin{origin},
			Lister: countingLister(list, &received, backend, binding), Authorizer: backend.authorizer, Less: less,
			Timeout: backend.listWindowTimeout, Fanout: backend.listFanout, NativeIdentityOrder: true,
			Retry: backend.listRetryPolicy(),
		})
	}
	backend.scheduler.Observe(time.Since(started), resources.ErrorCodeOf(collectErr) == resources.CodeRateLimited, resources.ErrorCodeOf(collectErr) == resources.CodeUpstreamTimeout || errors.Is(collectErr, context.DeadlineExceeded))
	observeListDuration(backend.metrics, collection, "global", started)
	if collectErr != nil {
		return resources.ListResult[T]{}, collectErr
	}
	backend.observeList(collection, int(received.Load()), len(result.Items))
	// Cluster-scoped lists never simulate namespace fan-out (ADR 0006): the
	// single empty namespace origin must not surface as fictitious counts.
	result.Coverage = resources.CoverageDTO{RequestedNamespaces: 0, CompletedNamespaces: 0, DeniedNamespaces: []string{}, Failed: sanitizeClusterFailures(result.Coverage.Failed)}
	result.Items = filterSort(result.Items, normalized)
	markCollectionScope(&result, cursor == nil)
	return result, nil
}

func markCollectionScope[T resources.ListItem](result *resources.ListResult[T], firstPage bool) {
	if firstPage && result.Page.Complete && !result.Page.Truncated && len(result.Coverage.Failed) == 0 {
		result.Page.FilterScope = resources.FilterScopeCollection
	}
}

func sanitizeClusterFailures(failures []resources.PartialErrorDTO) []resources.PartialErrorDTO {
	sanitized := make([]resources.PartialErrorDTO, 0, len(failures))
	for _, failure := range failures {
		failure.Namespace = ""
		sanitized = append(sanitized, failure)
	}
	return sanitized
}

// countingLister records how many items Kubernetes returned for one window so
// the over-fetch ratio (received versus returned) can be measured. Concurrency
// is bounded by the collection fan-out, so an atomic counter is sufficient.
func countingLister[T resources.ListItem](list originListerFunc[T], received *atomic.Int64, backend *ResourceBackend, binding namespaces.SelectionBinding) originListerFunc[T] {
	return func(ctx context.Context, request resources.PageRequest) (resources.OriginPage[T], error) {
		ctx, end := observability.StartSpanWithAttributes(ctx, "resources.list.origin", observability.SafeSpanAttributes{PageSize: int(request.Limit), Fanout: 1})
		page, err := list(ctx, request)
		backend.recoverReadAuthentication(binding, err)
		end(err)
		if err == nil {
			received.Add(int64(len(page.Items)))
		}
		return page, err
	}
}

func observeListDuration(registry *observability.Registry, collection resources.Collection, strategy string, started time.Time) {
	nanoseconds := time.Since(started).Nanoseconds()
	if nanoseconds < 1 {
		nanoseconds = 1
	}
	registry.AddCounter(observability.ResourceListDurationNanosecondsTotalName, map[string]string{"resource": string(collection), "strategy": strategy}, uint64(nanoseconds))
	registry.ObserveDuration(observability.ResourceListDurationNanosecondsTotalName, map[string]string{"resource": string(collection), "strategy": strategy}, time.Duration(nanoseconds))
}

// observeList records the per-collection over-fetch counters. Label values are
// the bounded collection names; no namespace, resource name, or identity data
// is ever recorded.
func (backend *ResourceBackend) observeList(collection resources.Collection, received, returned int) {
	if backend.metrics == nil {
		return
	}
	labels := map[string]string{"resource": string(collection)}
	backend.metrics.AddCounter(observability.ResourceListItemsReceivedTotalName, labels, uint64(received))
	backend.metrics.AddCounter(observability.ResourceListItemsReturnedTotalName, labels, uint64(returned))
}

func (backend *ResourceBackend) ListNodes(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.NodeDTO]) (resources.ListResult[resources.NodeDTO], error) {
	return clusterCollect(ctx, backend, binding, resolution, resources.CollectionNodes, options, cursor, nodeIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.NodeDTO], error) {
		return backend.listNodePage(ctx, binding, page)
	}, filterSortNodes)
}

func (backend *ResourceBackend) ListLeases(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.LeaseDTO]) (resources.ListResult[resources.LeaseDTO], error) {
	return collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionLeases, options, cursor, leaseIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.LeaseDTO], error) {
		return backend.listLeasePage(ctx, binding, page)
	}, filterSortLeases)
}

func (backend *ResourceBackend) ListPersistentVolumeClaims(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.PersistentVolumeClaimDTO]) (resources.ListResult[resources.PersistentVolumeClaimDTO], error) {
	return collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionPersistentVolumeClaims, options, cursor, persistentVolumeClaimIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.PersistentVolumeClaimDTO], error) {
		return backend.listPersistentVolumeClaimPage(ctx, binding, page)
	}, filterSortPersistentVolumeClaims)
}

func (backend *ResourceBackend) ListPersistentVolumes(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.PersistentVolumeDTO]) (resources.ListResult[resources.PersistentVolumeDTO], error) {
	return clusterCollect(ctx, backend, binding, resolution, resources.CollectionPersistentVolumes, options, cursor, persistentVolumeIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.PersistentVolumeDTO], error) {
		return backend.listPersistentVolumePage(ctx, binding, page)
	}, filterSortPersistentVolumes)
}

func (backend *ResourceBackend) ListStorageClasses(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.StorageClassDTO]) (resources.ListResult[resources.StorageClassDTO], error) {
	return clusterCollect(ctx, backend, binding, resolution, resources.CollectionStorageClasses, options, cursor, storageClassIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.StorageClassDTO], error) {
		return backend.listStorageClassPage(ctx, binding, page)
	}, filterSortStorageClasses)
}

func (backend *ResourceBackend) ListCSIDrivers(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.CSIDriverDTO]) (resources.ListResult[resources.CSIDriverDTO], error) {
	return clusterCollect(ctx, backend, binding, resolution, resources.CollectionCSIDrivers, options, cursor, csiDriverIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.CSIDriverDTO], error) {
		return backend.listCSIDriverPage(ctx, binding, page)
	}, filterSortCSIDrivers)
}

func (backend *ResourceBackend) ListCSINodes(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.CSINodeDTO]) (resources.ListResult[resources.CSINodeDTO], error) {
	return clusterCollect(ctx, backend, binding, resolution, resources.CollectionCSINodes, options, cursor, csiNodeIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.CSINodeDTO], error) {
		return backend.listCSINodePage(ctx, binding, page)
	}, filterSortCSINodes)
}

func (backend *ResourceBackend) ListVolumeAttachments(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.VolumeAttachmentDTO]) (resources.ListResult[resources.VolumeAttachmentDTO], error) {
	return clusterCollect(ctx, backend, binding, resolution, resources.CollectionVolumeAttachments, options, cursor, volumeAttachmentIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.VolumeAttachmentDTO], error) {
		return backend.listVolumeAttachmentPage(ctx, binding, page)
	}, filterSortVolumeAttachments)
}

func (backend *ResourceBackend) ListServiceAccounts(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.ServiceAccountDTO]) (resources.ListResult[resources.ServiceAccountDTO], error) {
	return collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionServiceAccounts, options, cursor, serviceAccountIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.ServiceAccountDTO], error) {
		return backend.listServiceAccountPage(ctx, binding, page)
	}, filterSortServiceAccounts)
}

func (backend *ResourceBackend) ListResourceQuotas(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.ResourceQuotaDTO]) (resources.ListResult[resources.ResourceQuotaDTO], error) {
	return collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionResourceQuotas, options, cursor, resourceQuotaIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.ResourceQuotaDTO], error) {
		return backend.listResourceQuotaPage(ctx, binding, page)
	}, filterSortResourceQuotas)
}

func (backend *ResourceBackend) ListLimitRanges(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.LimitRangeDTO]) (resources.ListResult[resources.LimitRangeDTO], error) {
	return collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionLimitRanges, options, cursor, limitRangeIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.LimitRangeDTO], error) {
		return backend.listLimitRangePage(ctx, binding, page)
	}, filterSortLimitRanges)
}

func (backend *ResourceBackend) ListHPAs(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.HorizontalPodAutoscalerDTO]) (resources.ListResult[resources.HorizontalPodAutoscalerDTO], error) {
	return collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionHPAs, options, cursor, hpaIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.HorizontalPodAutoscalerDTO], error) {
		return backend.listHPAPage(ctx, binding, page)
	}, filterSortHPAs)
}

func (backend *ResourceBackend) ListPDBs(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.PodDisruptionBudgetDTO]) (resources.ListResult[resources.PodDisruptionBudgetDTO], error) {
	return collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionPDBs, options, cursor, pdbIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.PodDisruptionBudgetDTO], error) {
		return backend.listPDBPage(ctx, binding, page)
	}, filterSortPDBs)
}

func serviceAccountIdentityLess(l, r resources.ServiceAccountDTO) bool {
	if l.Namespace != r.Namespace {
		return l.Namespace < r.Namespace
	}
	return l.Name < r.Name
}
func resourceQuotaIdentityLess(l, r resources.ResourceQuotaDTO) bool {
	if l.Namespace != r.Namespace {
		return l.Namespace < r.Namespace
	}
	return l.Name < r.Name
}
func limitRangeIdentityLess(l, r resources.LimitRangeDTO) bool {
	if l.Namespace != r.Namespace {
		return l.Namespace < r.Namespace
	}
	return l.Name < r.Name
}
func hpaIdentityLess(l, r resources.HorizontalPodAutoscalerDTO) bool {
	if l.Namespace != r.Namespace {
		return l.Namespace < r.Namespace
	}
	return l.Name < r.Name
}
func pdbIdentityLess(l, r resources.PodDisruptionBudgetDTO) bool {
	if l.Namespace != r.Namespace {
		return l.Namespace < r.Namespace
	}
	return l.Name < r.Name
}

func filterSortServiceAccounts(items []resources.ServiceAccountDTO, options resources.ListOptions) []resources.ServiceAccountDTO {
	result := items[:0]
	for _, item := range items {
		if options.Search == "" || matchesSearch(options, item.Namespace, item.Name) {
			result = append(result, item)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		identity := strings.Compare(l.Namespace+"/"+l.Name, r.Namespace+"/"+r.Name)
		primary := identity
		if options.Sort == "name" {
			primary = naturalTextCompare(l.Name, r.Name)
		}
		return pageSortLess(primary, identity, options.Order == resources.OrderDescending)
	})
	return result
}

func filterSortResourceQuotas(items []resources.ResourceQuotaDTO, options resources.ListOptions) []resources.ResourceQuotaDTO {
	result := items[:0]
	for _, item := range items {
		if options.Search == "" || matchesSearch(options, item.Namespace, item.Name) {
			result = append(result, item)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		identity := strings.Compare(l.Namespace+"/"+l.Name, r.Namespace+"/"+r.Name)
		primary := identity
		if options.Sort == "name" {
			primary = naturalTextCompare(l.Name, r.Name)
		}
		return pageSortLess(primary, identity, options.Order == resources.OrderDescending)
	})
	return result
}

func filterSortLimitRanges(items []resources.LimitRangeDTO, options resources.ListOptions) []resources.LimitRangeDTO {
	result := items[:0]
	for _, item := range items {
		if options.Search == "" || matchesSearch(options, item.Namespace, item.Name) {
			result = append(result, item)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		identity := strings.Compare(l.Namespace+"/"+l.Name, r.Namespace+"/"+r.Name)
		primary := identity
		if options.Sort == "name" {
			primary = naturalTextCompare(l.Name, r.Name)
		}
		return pageSortLess(primary, identity, options.Order == resources.OrderDescending)
	})
	return result
}

func filterSortHPAs(items []resources.HorizontalPodAutoscalerDTO, options resources.ListOptions) []resources.HorizontalPodAutoscalerDTO {
	result := items[:0]
	for _, item := range items {
		if options.Search == "" || matchesSearch(options, item.Namespace, item.Name, item.TargetKind, item.TargetName) {
			result = append(result, item)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		identity := strings.Compare(l.Namespace+"/"+l.Name, r.Namespace+"/"+r.Name)
		primary := identity
		switch options.Sort {
		case "name":
			primary = naturalTextCompare(l.Name, r.Name)
		case "age":
			primary = int64Compare(l.AgeSeconds, r.AgeSeconds)
		}
		return pageSortLess(primary, identity, options.Order == resources.OrderDescending)
	})
	return result
}

func filterSortPDBs(items []resources.PodDisruptionBudgetDTO, options resources.ListOptions) []resources.PodDisruptionBudgetDTO {
	result := items[:0]
	for _, item := range items {
		if options.Search == "" || matchesSearch(options, item.Namespace, item.Name) {
			result = append(result, item)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		identity := strings.Compare(l.Namespace+"/"+l.Name, r.Namespace+"/"+r.Name)
		primary := identity
		if options.Sort == "name" {
			primary = naturalTextCompare(l.Name, r.Name)
		}
		return pageSortLess(primary, identity, options.Order == resources.OrderDescending)
	})
	return result
}

func nodeIdentityLess(left, right resources.NodeDTO) bool {
	return left.Name < right.Name
}

func leaseIdentityLess(left, right resources.LeaseDTO) bool {
	if left.Namespace != right.Namespace {
		return left.Namespace < right.Namespace
	}
	return left.Name < right.Name
}
func persistentVolumeClaimIdentityLess(left, right resources.PersistentVolumeClaimDTO) bool {
	if left.Namespace != right.Namespace {
		return left.Namespace < right.Namespace
	}
	return left.Name < right.Name
}
func persistentVolumeIdentityLess(left, right resources.PersistentVolumeDTO) bool {
	return left.Name < right.Name
}
func storageClassIdentityLess(left, right resources.StorageClassDTO) bool {
	return left.Name < right.Name
}
func csiDriverIdentityLess(left, right resources.CSIDriverDTO) bool {
	return left.Name < right.Name
}
func csiNodeIdentityLess(left, right resources.CSINodeDTO) bool {
	return left.Name < right.Name
}
func volumeAttachmentIdentityLess(left, right resources.VolumeAttachmentDTO) bool {
	return left.Name < right.Name
}

func filterSortLeases(items []resources.LeaseDTO, options resources.ListOptions) []resources.LeaseDTO {
	result := items[:0]
	for _, item := range items {
		if options.Search == "" || matchesSearch(options, item.Namespace, item.Name, item.HolderName) {
			result = append(result, item)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		identity := strings.Compare(l.Namespace, r.Namespace)
		if identity == 0 {
			identity = strings.Compare(l.Name, r.Name)
		}
		primary := identity
		switch options.Sort {
		case "name":
			primary = naturalTextCompare(l.Name, r.Name)
		case "age":
			primary = int64Compare(l.AgeSeconds, r.AgeSeconds)
		}
		return pageSortLess(primary, identity, options.Order == resources.OrderDescending)
	})
	return result
}
func filterSortPersistentVolumeClaims(items []resources.PersistentVolumeClaimDTO, options resources.ListOptions) []resources.PersistentVolumeClaimDTO {
	result := items[:0]
	statuses := stringSet(options.Statuses)
	for _, item := range items {
		if len(statuses) > 0 && !statuses[item.Status] {
			continue
		}
		if options.Search != "" && !matchesSearch(options, item.Namespace, item.Name, item.VolumeName) {
			continue
		}
		result = append(result, item)
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		identity := strings.Compare(l.Namespace, r.Namespace)
		if identity == 0 {
			identity = strings.Compare(l.Name, r.Name)
		}
		primary := identity
		switch options.Sort {
		case "name":
			primary = naturalTextCompare(l.Name, r.Name)
		case "age":
			primary = int64Compare(l.AgeSeconds, r.AgeSeconds)
		case "status":
			primary = naturalTextCompare(l.Status, r.Status)
		}
		return pageSortLess(primary, identity, options.Order == resources.OrderDescending)
	})
	return result
}
func filterSortPersistentVolumes(items []resources.PersistentVolumeDTO, options resources.ListOptions) []resources.PersistentVolumeDTO {
	result := items[:0]
	statuses := stringSet(options.Statuses)
	for _, item := range items {
		if len(statuses) > 0 && !statuses[item.Status] {
			continue
		}
		if options.Search != "" && !matchesSearch(options, item.Name, item.StorageClass) {
			continue
		}
		result = append(result, item)
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		identity := strings.Compare(l.Name, r.Name)
		primary := identity
		switch options.Sort {
		case "name":
			primary = naturalTextCompare(l.Name, r.Name)
		case "age":
			primary = int64Compare(l.AgeSeconds, r.AgeSeconds)
		case "status":
			primary = naturalTextCompare(l.Status, r.Status)
		}
		return pageSortLess(primary, identity, options.Order == resources.OrderDescending)
	})
	return result
}
func filterSortStorageClasses(items []resources.StorageClassDTO, options resources.ListOptions) []resources.StorageClassDTO {
	result := items[:0]
	for _, item := range items {
		if options.Search == "" || matchesSearch(options, item.Name, item.Provisioner) {
			result = append(result, item)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		identity := strings.Compare(l.Name, r.Name)
		primary := identity
		switch options.Sort {
		case "name":
			primary = naturalTextCompare(l.Name, r.Name)
		case "age":
			primary = int64Compare(l.AgeSeconds, r.AgeSeconds)
		}
		return pageSortLess(primary, identity, options.Order == resources.OrderDescending)
	})
	return result
}
func filterSortCSIDrivers(items []resources.CSIDriverDTO, options resources.ListOptions) []resources.CSIDriverDTO {
	result := items[:0]
	for _, item := range items {
		if options.Search == "" || matchesSearch(options, item.Name) {
			result = append(result, item)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		identity := strings.Compare(l.Name, r.Name)
		primary := identity
		switch options.Sort {
		case "name":
			primary = naturalTextCompare(l.Name, r.Name)
		case "age":
			primary = int64Compare(l.AgeSeconds, r.AgeSeconds)
		}
		return pageSortLess(primary, identity, options.Order == resources.OrderDescending)
	})
	return result
}
func filterSortCSINodes(items []resources.CSINodeDTO, options resources.ListOptions) []resources.CSINodeDTO {
	result := items[:0]
	for _, item := range items {
		if options.Search == "" || matchesSearch(options, item.Name) {
			result = append(result, item)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		identity := strings.Compare(l.Name, r.Name)
		primary := identity
		switch options.Sort {
		case "name":
			primary = naturalTextCompare(l.Name, r.Name)
		case "age":
			primary = int64Compare(l.AgeSeconds, r.AgeSeconds)
		}
		return pageSortLess(primary, identity, options.Order == resources.OrderDescending)
	})
	return result
}
func filterSortVolumeAttachments(items []resources.VolumeAttachmentDTO, options resources.ListOptions) []resources.VolumeAttachmentDTO {
	result := items[:0]
	for _, item := range items {
		if options.Search != "" && !matchesSearch(options, item.Name, item.NodeName, item.Attacher, item.VolumeName) {
			continue
		}
		result = append(result, item)
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		identity := strings.Compare(l.Name, r.Name)
		primary := identity
		switch options.Sort {
		case "name":
			primary = naturalTextCompare(l.Name, r.Name)
		case "age":
			primary = int64Compare(l.AgeSeconds, r.AgeSeconds)
		}
		return pageSortLess(primary, identity, options.Order == resources.OrderDescending)
	})
	return result
}
func filterSortNodes(items []resources.NodeDTO, options resources.ListOptions) []resources.NodeDTO {
	result := items[:0]
	statuses := stringSet(options.Statuses)
	for _, item := range items {
		if len(statuses) > 0 && !statuses[item.Status] {
			continue
		}
		if options.Search != "" && !matchesSearch(options, item.Name, strings.Join(item.Roles, " "), item.KubeletVersion) {
			continue
		}
		result = append(result, item)
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		primary := strings.Compare(l.Name, r.Name)
		switch options.Sort {
		case "name":
			primary = naturalTextCompare(l.Name, r.Name)
		case "age":
			primary = int64Compare(l.AgeSeconds, r.AgeSeconds)
		case "status":
			primary = naturalTextCompare(l.Status, r.Status)
		}
		return pageSortLess(primary, strings.Compare(l.Name, r.Name), options.Order == resources.OrderDescending)
	})
	return result
}

func workloadIdentityLess(left, right resources.WorkloadDTO) bool {
	if left.Kind != right.Kind {
		return workloadKindRank(left.Kind) < workloadKindRank(right.Kind)
	}
	if left.Namespace != right.Namespace {
		return left.Namespace < right.Namespace
	}
	return left.Name < right.Name
}
func podIdentityLess(left, right resources.PodDTO) bool {
	if left.Namespace != right.Namespace {
		return left.Namespace < right.Namespace
	}
	return left.Name < right.Name
}
func eventIdentityLess(left, right resources.EventDTO) bool {
	l, r := pointerString(left.Timestamp), pointerString(right.Timestamp)
	if l != r {
		return l > r
	}
	if left.Namespace != right.Namespace {
		return left.Namespace < right.Namespace
	}
	if left.ObjectKind != right.ObjectKind {
		return left.ObjectKind < right.ObjectKind
	}
	if left.ObjectName != right.ObjectName {
		return left.ObjectName < right.ObjectName
	}
	if left.Reason != right.Reason {
		return left.Reason < right.Reason
	}
	return left.Name < right.Name
}
func serviceIdentityLess(left, right resources.ServiceDTO) bool {
	if left.Namespace != right.Namespace {
		return left.Namespace < right.Namespace
	}
	return left.Name < right.Name
}
func ingressIdentityLess(left, right resources.IngressDTO) bool {
	if left.Namespace != right.Namespace {
		return left.Namespace < right.Namespace
	}
	return left.Name < right.Name
}
func endpointSliceIdentityLess(left, right resources.EndpointSliceDTO) bool {
	if left.Namespace != right.Namespace {
		return left.Namespace < right.Namespace
	}
	return left.Name < right.Name
}
func configMapIdentityLess(left, right resources.ConfigMapListDTO) bool {
	if left.Namespace != right.Namespace {
		return left.Namespace < right.Namespace
	}
	if left.Name != right.Name {
		return left.Name < right.Name
	}
	return left.UID < right.UID
}
func secretIdentityLess(left, right resources.SecretMetadataDTO) bool {
	if left.Metadata.Namespace != right.Metadata.Namespace {
		return left.Metadata.Namespace < right.Metadata.Namespace
	}
	if left.Metadata.Name != right.Metadata.Name {
		return left.Metadata.Name < right.Metadata.Name
	}
	return left.Metadata.UID < right.Metadata.UID
}

func filterSortWorkloads(items []resources.WorkloadDTO, options resources.ListOptions) []resources.WorkloadDTO {
	result := items[:0]
	statuses := stringSet(options.Statuses)
	for _, item := range items {
		if len(statuses) > 0 && !statuses[string(item.Status)] {
			continue
		}
		if options.Search != "" && !matchesSearch(options, item.Namespace, item.Name, item.Kind) {
			continue
		}
		result = append(result, item)
	}
	sort.SliceStable(result, func(i, j int) bool {
		left, right := result[i], result[j]
		canonical := workloadPageCanonicalCompare(left, right)
		primary := workloadPageIdentityCompare(left, right)
		switch options.Sort {
		case "name":
			primary = naturalTextCompare(left.Name, right.Name)
		case "age":
			primary = int64Compare(left.AgeSeconds, right.AgeSeconds)
		case "status":
			primary = naturalTextCompare(string(left.Status), string(right.Status))
		}
		return pageSortLess(primary, canonical, options.Order == resources.OrderDescending)
	})
	return result
}

func filterSortPods(items []resources.PodDTO, options resources.ListOptions) []resources.PodDTO {
	result := items[:0]
	statuses := stringSet(options.Statuses)
	for _, item := range items {
		if len(statuses) > 0 && !statuses[item.Status] {
			continue
		}
		if options.Node != "" && pointerString(item.Node) != options.Node {
			continue
		}
		if options.Workload != "" && (item.Owner == nil || item.Owner.Name != options.Workload) {
			continue
		}
		if options.Problematic != nil && item.Problematic != *options.Problematic {
			continue
		}
		if !restartMatches(item.Restarts, options.Restarts) {
			continue
		}
		owner := ""
		if item.Owner != nil {
			owner = item.Owner.Name
		}
		if options.Search != "" && !matchesSearch(options, item.Namespace, item.Name, pointerString(item.Node), owner) {
			continue
		}
		result = append(result, item)
	}
	sort.SliceStable(result, func(i, j int) bool {
		left, right := result[i], result[j]
		canonical := podPageCanonicalCompare(left, right)
		primary := podPageIdentityCompare(left, right)
		switch options.Sort {
		case "name":
			primary = naturalTextCompare(left.Name, right.Name)
		case "age":
			primary = int64Compare(left.AgeSeconds, right.AgeSeconds)
		case "restarts":
			primary = int64Compare(left.Restarts, right.Restarts)
		case "status":
			primary = naturalTextCompare(left.Status, right.Status)
		}
		return pageSortLess(primary, canonical, options.Order == resources.OrderDescending)
	})
	return result
}

func filterSortEvents(items []resources.EventDTO, options resources.ListOptions) []resources.EventDTO {
	result := items[:0]
	statuses := stringSet(options.Statuses)
	for _, item := range items {
		if len(statuses) > 0 && !statuses[item.Type] {
			continue
		}
		if options.ObjectKind != "" && item.ObjectKind != options.ObjectKind {
			continue
		}
		if options.ObjectUID != "" && item.ObjectUID != options.ObjectUID {
			continue
		}
		if options.Reason != "" && item.Reason != options.Reason {
			continue
		}
		if options.Search != "" && !matchesSearch(options, item.Namespace, item.ObjectKind, item.ObjectName, item.Reason, item.Message) {
			continue
		}
		result = append(result, item)
	}
	sort.SliceStable(result, func(i, j int) bool {
		left, right := result[i], result[j]
		canonical := eventPageCanonicalCompare(left, right)
		primary := strings.Compare(pointerString(left.Timestamp), pointerString(right.Timestamp))
		switch options.Sort {
		case "count":
			primary = int64Compare(left.Count, right.Count)
		case "identity":
			primary = eventPageIdentityCompare(left, right)
		}
		return pageSortLess(primary, canonical, options.Order == resources.OrderDescending)
	})
	return result
}

func filterSortServices(items []resources.ServiceDTO, options resources.ListOptions) []resources.ServiceDTO {
	result := items[:0]
	for _, item := range items {
		ips := strings.Join(item.ClusterIPs, " ")
		external := strings.Join(append(append([]string{item.ExternalName}, item.ExternalIPs...), item.LoadBalancerAddresses...), " ")
		if options.Search == "" || matchesSearch(options, item.Namespace, item.Name, item.Type, ips, external, servicePortsText(item.Ports)) {
			result = append(result, item)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		canonical := servicePageCanonicalCompare(l, r)
		primary := servicePageIdentityCompare(l, r)
		switch options.Sort {
		case "name":
			primary = naturalTextCompare(l.Name, r.Name)
		case "type":
			primary = naturalTextCompare(l.Type, r.Type)
		}
		return pageSortLess(primary, canonical, options.Order == resources.OrderDescending)
	})
	return result
}
func filterSortIngresses(items []resources.IngressDTO, options resources.ListOptions) []resources.IngressDTO {
	result := items[:0]
	for _, item := range items {
		if options.Search == "" || matchesSearch(options, item.Namespace, item.Name, pointerString(item.ClassName), strings.Join(item.Hosts, " "), strings.Join(item.Addresses, " ")) {
			result = append(result, item)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		canonical := ingressPageCanonicalCompare(l, r)
		primary := ingressPageIdentityCompare(l, r)
		if options.Sort == "name" {
			primary = naturalTextCompare(l.Name, r.Name)
		}
		return pageSortLess(primary, canonical, options.Order == resources.OrderDescending)
	})
	return result
}
func filterSortEndpointSlices(items []resources.EndpointSliceDTO, options resources.ListOptions) []resources.EndpointSliceDTO {
	result := items[:0]
	for _, item := range items {
		if options.AddressType != "" && item.AddressType != options.AddressType {
			continue
		}
		addresses := []string{}
		for _, endpoint := range item.Endpoints {
			addresses = append(addresses, endpoint.Addresses...)
		}
		if options.Search == "" || matchesSearch(options, item.Namespace, item.Name, strings.Join(addresses, " ")) {
			result = append(result, item)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		canonical := endpointSlicePageCanonicalCompare(l, r)
		primary := endpointSlicePageIdentityCompare(l, r)
		switch options.Sort {
		case "name":
			primary = naturalTextCompare(l.Name, r.Name)
		case "addressType":
			primary = naturalTextCompare(l.AddressType, r.AddressType)
		}
		return pageSortLess(primary, canonical, options.Order == resources.OrderDescending)
	})
	return result
}
func filterSortConfigMaps(items []resources.ConfigMapListDTO, options resources.ListOptions) []resources.ConfigMapListDTO {
	result := items[:0]
	for _, item := range items {
		if options.Search == "" || matchesSearch(options, item.Namespace, item.Name) {
			result = append(result, item)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		canonical := configMapPageCanonicalCompare(l, r)
		primary := configMapPageIdentityCompare(l, r)
		switch options.Sort {
		case "name":
			primary = naturalTextCompare(l.Name, r.Name)
		case "createdAt":
			primary = strings.Compare(l.CreationTimestamp, r.CreationTimestamp)
		}
		return pageSortLess(primary, canonical, options.Order == resources.OrderDescending)
	})
	return result
}
func filterSortSecrets(items []resources.SecretMetadataDTO, options resources.ListOptions) []resources.SecretMetadataDTO {
	result := items[:0]
	for _, item := range items {
		if options.Search == "" || matchesSearch(options, item.Metadata.Namespace, item.Metadata.Name) {
			result = append(result, item)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := result[i], result[j]
		canonical := secretPageCanonicalCompare(l, r)
		primary := secretPageIdentityCompare(l, r)
		switch options.Sort {
		case "name":
			primary = naturalTextCompare(l.Metadata.Name, r.Metadata.Name)
		case "createdAt":
			primary = strings.Compare(l.Metadata.CreationTimestamp, r.Metadata.CreationTimestamp)
		}
		return pageSortLess(primary, canonical, options.Order == resources.OrderDescending)
	})
	return result
}

func matchesSearch(options resources.ListOptions, values ...string) bool {
	query := options.SearchQuery
	if query.IsEmpty() && options.Search != "" {
		query = resources.ParseSearch(options.Search)
	}
	return query.Matches(values...)
}
func pointerString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
func stringSet(values []string) map[string]bool {
	result := make(map[string]bool, len(values))
	for _, value := range values {
		result[value] = true
	}
	return result
}
func workloadKindRank(kind string) int {
	switch kind {
	case "Deployment":
		return 0
	case "StatefulSet":
		return 1
	case "DaemonSet":
		return 2
	case "Job":
		return 3
	case "CronJob":
		return 4
	case "ReplicaSet":
		return 5
	default:
		return 6
	}
}
func restartMatches(value int64, filter resources.RestartFilter) bool {
	switch filter {
	case "", resources.RestartAny:
		return true
	case resources.RestartGT0:
		return value > 0
	case resources.RestartGTE3:
		return value >= 3
	case resources.RestartGTE10:
		return value >= 10
	default:
		return false
	}
}

func (backend *ResourceBackend) ListClusterRoles(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.RoleDTO]) (resources.ListResult[resources.RoleDTO], error) {
	return clusterCollect(ctx, backend, binding, resolution, resources.CollectionClusterRoles, options, cursor, clusterRoleIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.RoleDTO], error) {
		return backend.listClusterRolePage(ctx, binding, page)
	}, filterSortRBACRules)
}

func (backend *ResourceBackend) ListClusterRoleBindings(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.BindingDTO]) (resources.ListResult[resources.BindingDTO], error) {
	return clusterCollect(ctx, backend, binding, resolution, resources.CollectionClusterRoleBindings, options, cursor, clusterRoleBindingIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.BindingDTO], error) {
		return backend.listClusterRoleBindingPage(ctx, binding, page)
	}, filterSortBindings)
}

func (backend *ResourceBackend) ListCustomResourceDefinitions(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.CustomResourceDefinitionDTO]) (resources.ListResult[resources.CustomResourceDefinitionDTO], error) {
	return clusterCollect(ctx, backend, binding, resolution, resources.CollectionCRDs, options, cursor, crdIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.CustomResourceDefinitionDTO], error) {
		return backend.listCRDPage(ctx, binding, page)
	}, filterSortCRDs)
}

func (backend *ResourceBackend) ListPriorityClasses(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.PriorityClassDTO]) (resources.ListResult[resources.PriorityClassDTO], error) {
	return clusterCollect(ctx, backend, binding, resolution, resources.CollectionPriorityClasses, options, cursor, priorityClassIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.PriorityClassDTO], error) {
		return backend.listPriorityClassPage(ctx, binding, page)
	}, filterSortPriorityClasses)
}

func (backend *ResourceBackend) ListRuntimeClasses(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.RuntimeClassDTO]) (resources.ListResult[resources.RuntimeClassDTO], error) {
	return clusterCollect(ctx, backend, binding, resolution, resources.CollectionRuntimeClasses, options, cursor, runtimeClassIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.RuntimeClassDTO], error) {
		return backend.listRuntimeClassPage(ctx, binding, page)
	}, filterSortRuntimeClasses)
}

func (backend *ResourceBackend) ListMutatingWebhookConfigurations(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.WebhookConfigurationDTO]) (resources.ListResult[resources.WebhookConfigurationDTO], error) {
	return clusterCollect(ctx, backend, binding, resolution, resources.CollectionMutatingWebhooks, options, cursor, webhookConfigurationIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.WebhookConfigurationDTO], error) {
		return backend.listMutatingWebhookConfigurationPage(ctx, binding, page)
	}, filterSortWebhooks)
}

func (backend *ResourceBackend) ListValidatingWebhookConfigurations(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.WebhookConfigurationDTO]) (resources.ListResult[resources.WebhookConfigurationDTO], error) {
	return clusterCollect(ctx, backend, binding, resolution, resources.CollectionValidatingWebhooks, options, cursor, webhookConfigurationIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.WebhookConfigurationDTO], error) {
		return backend.listValidatingWebhookConfigurationPage(ctx, binding, page)
	}, filterSortWebhooks)
}

func (backend *ResourceBackend) ListIngressClasses(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.IngressClassDTO]) (resources.ListResult[resources.IngressClassDTO], error) {
	return clusterCollect(ctx, backend, binding, resolution, resources.CollectionIngressClasses, options, cursor, ingressClassIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.IngressClassDTO], error) {
		return backend.listIngressClassPage(ctx, binding, page)
	}, filterSortIngressClasses)
}

func (backend *ResourceBackend) ListRoles(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.RoleDTO]) (resources.ListResult[resources.RoleDTO], error) {
	return collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionRoles, options, cursor, roleIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.RoleDTO], error) {
		return backend.listRolePage(ctx, binding, page)
	}, filterSortRBACRules)
}

func (backend *ResourceBackend) ListRoleBindings(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.BindingDTO]) (resources.ListResult[resources.BindingDTO], error) {
	return collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionRoleBindings, options, cursor, roleBindingIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.BindingDTO], error) {
		return backend.listRoleBindingPage(ctx, binding, page)
	}, filterSortBindings)
}

func (backend *ResourceBackend) ListNetworkPolicies(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.NetworkPolicyDTO]) (resources.ListResult[resources.NetworkPolicyDTO], error) {
	return collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionNetworkPolicies, options, cursor, networkPolicyIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.NetworkPolicyDTO], error) {
		return backend.listNetworkPolicyPage(ctx, binding, page)
	}, filterSortNetworkPolicies)
}

func (backend *ResourceBackend) ListEndpoints(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, options resources.ListOptions, cursor *resources.CompositeCursor[resources.EndpointsDTO]) (resources.ListResult[resources.EndpointsDTO], error) {
	return collectFilteredResource(ctx, backend, binding, resolution, resources.CollectionEndpoints, options, cursor, endpointsIdentityLess, func(ctx context.Context, page resources.PageRequest) (resources.OriginPage[resources.EndpointsDTO], error) {
		return backend.listEndpointsPage(ctx, binding, page)
	}, filterSortEndpoints)
}

func roleDTOIdentityLess(l, r resources.RoleDTO) bool {
	if l.Namespace != r.Namespace {
		return l.Namespace < r.Namespace
	}
	return l.Name < r.Name
}
func roleIdentityLess(l, r resources.RoleDTO) bool        { return roleDTOIdentityLess(l, r) }
func clusterRoleIdentityLess(l, r resources.RoleDTO) bool { return roleDTOIdentityLess(l, r) }
func bindingIdentityLess(l, r resources.BindingDTO) bool {
	if l.Namespace != r.Namespace {
		return l.Namespace < r.Namespace
	}
	return l.Name < r.Name
}
func roleBindingIdentityLess(l, r resources.BindingDTO) bool          { return bindingIdentityLess(l, r) }
func clusterRoleBindingIdentityLess(l, r resources.BindingDTO) bool   { return bindingIdentityLess(l, r) }
func crdIdentityLess(l, r resources.CustomResourceDefinitionDTO) bool { return l.Name < r.Name }
func priorityClassIdentityLess(l, r resources.PriorityClassDTO) bool  { return l.Name < r.Name }
func runtimeClassIdentityLess(l, r resources.RuntimeClassDTO) bool    { return l.Name < r.Name }
func webhookConfigurationIdentityLess(l, r resources.WebhookConfigurationDTO) bool {
	return l.Name < r.Name
}
func ingressClassIdentityLess(l, r resources.IngressClassDTO) bool { return l.Name < r.Name }
func networkPolicyIdentityLess(l, r resources.NetworkPolicyDTO) bool {
	if l.Namespace != r.Namespace {
		return l.Namespace < r.Namespace
	}
	return l.Name < r.Name
}
func endpointsIdentityLess(l, r resources.EndpointsDTO) bool {
	if l.Namespace != r.Namespace {
		return l.Namespace < r.Namespace
	}
	return l.Name < r.Name
}

// filterSortNameOnly covers the collections whose only sort keys are
// identity/name: search over the namespace/name pair, deterministic merge.
func filterSortNameOnly[T any](items []T, options resources.ListOptions, name func(T) string, namespace func(T) string) []T {
	result := make([]T, 0, len(items))
	for _, item := range items {
		if options.Search == "" || matchesSearch(options, append([]string{namespace(item)}, name(item))...) {
			result = append(result, item)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		l, r := name(result[i]), name(result[j])
		primary := strings.Compare(l, r)
		if options.Sort == "name" {
			primary = naturalTextCompare(l, r)
		}
		return pageSortLess(primary, strings.Compare(l, r), options.Order == resources.OrderDescending)
	})
	return result
}

func filterSortRBACRules(items []resources.RoleDTO, options resources.ListOptions) []resources.RoleDTO {
	return filterSortNameOnly(items, options, func(item resources.RoleDTO) string { return item.Name }, func(item resources.RoleDTO) string { return item.Namespace })
}

func filterSortBindings(items []resources.BindingDTO, options resources.ListOptions) []resources.BindingDTO {
	return filterSortNameOnly(items, options, func(item resources.BindingDTO) string { return item.Name }, func(item resources.BindingDTO) string { return item.Namespace })
}

func filterSortWebhooks(items []resources.WebhookConfigurationDTO, options resources.ListOptions) []resources.WebhookConfigurationDTO {
	return filterSortNameOnly(items, options, func(item resources.WebhookConfigurationDTO) string { return item.Name }, func(resources.WebhookConfigurationDTO) string { return "" })
}

func filterSortNameOnlyDefault[T any](items []T, options resources.ListOptions, name func(T) string, namespace func(T) string, searchFields func(T) []string) []T {
	return filterSortNameOnly(items, options, name, namespace)
}

func filterSortCRDs(items []resources.CustomResourceDefinitionDTO, options resources.ListOptions) []resources.CustomResourceDefinitionDTO {
	return filterSortNameOnly(items, options, func(item resources.CustomResourceDefinitionDTO) string { return item.Name }, func(resources.CustomResourceDefinitionDTO) string { return "" })
}

func filterSortPriorityClasses(items []resources.PriorityClassDTO, options resources.ListOptions) []resources.PriorityClassDTO {
	return filterSortNameOnly(items, options, func(item resources.PriorityClassDTO) string { return item.Name }, func(resources.PriorityClassDTO) string { return "" })
}

func filterSortRuntimeClasses(items []resources.RuntimeClassDTO, options resources.ListOptions) []resources.RuntimeClassDTO {
	return filterSortNameOnly(items, options, func(item resources.RuntimeClassDTO) string { return item.Name }, func(resources.RuntimeClassDTO) string { return "" })
}

func filterSortIngressClasses(items []resources.IngressClassDTO, options resources.ListOptions) []resources.IngressClassDTO {
	return filterSortNameOnly(items, options, func(item resources.IngressClassDTO) string { return item.Name }, func(resources.IngressClassDTO) string { return "" })
}

func filterSortNetworkPolicies(items []resources.NetworkPolicyDTO, options resources.ListOptions) []resources.NetworkPolicyDTO {
	return filterSortNameOnly(items, options, func(item resources.NetworkPolicyDTO) string { return item.Name }, func(item resources.NetworkPolicyDTO) string { return item.Namespace })
}

func filterSortEndpoints(items []resources.EndpointsDTO, options resources.ListOptions) []resources.EndpointsDTO {
	matched := make([]resources.EndpointsDTO, 0, len(items))
	for _, item := range items {
		if options.Search != "" {
			addresses := make([]string, 0, len(item.Endpoints))
			for _, entry := range item.Endpoints {
				addresses = append(addresses, entry.Address)
			}
			if !matchesSearch(options, item.Namespace, item.Name, strings.Join(addresses, " "), strings.Join(item.Ports, " ")) {
				continue
			}
		}
		matched = append(matched, item)
	}
	// Search is applied above with the address fields; ordering keeps the
	// shared name-only behaviour.
	options.Search = ""
	return filterSortNameOnly(matched, options, func(item resources.EndpointsDTO) string { return item.Name }, func(item resources.EndpointsDTO) string { return item.Namespace })
}

// servicePortsText renders ports as "80/TCP 443/TCP" for server-side search.
func servicePortsText(ports []resources.ServicePortDTO) string {
	parts := make([]string, 0, len(ports))
	for _, port := range ports {
		parts = append(parts, fmt.Sprintf("%d/%s", port.Port, port.Protocol))
		if port.NodePort != nil {
			parts = append(parts, fmt.Sprintf("%d", *port.NodePort))
		}
	}
	return strings.Join(parts, " ")
}
