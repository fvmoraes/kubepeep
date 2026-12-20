package resources

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fvmoraes/kubepeep/internal/observability"
	"github.com/fvmoraes/kubepeep/internal/services/authorization"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	WatchTimeoutSeconds       = int64(300)
	MaximumStreams            = 8
	MaximumStreamEventBytes   = 64 << 10
	MaximumSnapshotItems      = 10000
	MaximumSnapshotBytes      = 10 << 20
	DefaultWatchSnapshotBytes = 32 << 20
	MaximumStreamQueueBytes   = 1 << 20
	MaximumStreamQueueEvents  = 1000
	DefaultWatchIdleTimeout   = 45 * time.Second
	InitialWatchSyncTimeout   = 10 * time.Second
	streamSSEEnvelopeReserve  = 64
	// A single slow scope must not serialize hundreds of SAR requests, while
	// concurrent streams must not create an unbounded authorization burst.
	maximumConcurrentStreamAuthorizations = 16
)

var streamAuthorizationSlots = make(chan struct{}, maximumConcurrentStreamAuthorizations)

type Topic string

const (
	TopicPods           Topic = "pods"
	TopicEvents         Topic = "events"
	TopicWorkloads      Topic = "workloads"
	TopicServices       Topic = "services"
	TopicIngresses      Topic = "ingresses"
	TopicEndpointSlices Topic = "endpoint-slices"
	TopicConfigMaps     Topic = "configmaps"
	TopicPVCs           Topic = "persistent-volume-claims"
)

var topicOrder = []Topic{TopicPods, TopicEvents, TopicWorkloads, TopicServices, TopicIngresses, TopicEndpointSlices, TopicConfigMaps, TopicPVCs}
var topicGVRs = map[Topic][]schema.GroupVersionResource{
	TopicPods: {{Group: "", Version: "v1", Resource: "pods"}}, TopicEvents: {{Group: "", Version: "v1", Resource: "events"}},
	TopicWorkloads: {{Group: "apps", Version: "v1", Resource: "deployments"}, {Group: "apps", Version: "v1", Resource: "statefulsets"}, {Group: "apps", Version: "v1", Resource: "daemonsets"}, {Group: "batch", Version: "v1", Resource: "jobs"}, {Group: "batch", Version: "v1", Resource: "cronjobs"}},
	TopicServices:  {{Group: "", Version: "v1", Resource: "services"}}, TopicIngresses: {{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}}, TopicEndpointSlices: {{Group: "discovery.k8s.io", Version: "v1", Resource: "endpointslices"}}, TopicConfigMaps: {{Group: "", Version: "v1", Resource: "configmaps"}},
	TopicPVCs: {{Group: "", Version: "v1", Resource: "persistentvolumeclaims"}},
}

// HistoryEventsV1 is a private collector alternative when the selected
// identity cannot watch core/v1 Events. It is not another public SSE topic.
var HistoryEventsV1 = schema.GroupVersionResource{Group: "events.k8s.io", Version: "v1", Resource: "events"}

func ValidateTopics(values []Topic) ([]Topic, error) {
	if len(values) < 1 || len(values) > len(topicOrder) {
		return nil, validationError("topic cardinality must be between 1 and 8")
	}
	seen := map[Topic]struct{}{}
	for _, value := range values {
		if _, ok := topicGVRs[value]; !ok {
			return nil, validationError("topic is not supported")
		}
		if _, duplicate := seen[value]; duplicate {
			return nil, validationError("topic must not contain duplicates")
		}
		seen[value] = struct{}{}
	}
	result := make([]Topic, 0, len(values))
	for _, value := range topicOrder {
		if _, ok := seen[value]; ok {
			result = append(result, value)
		}
	}
	return result, nil
}
func TopicGVRs(topic Topic) []schema.GroupVersionResource {
	return append([]schema.GroupVersionResource(nil), topicGVRs[topic]...)
}

// TopicObject is sealed to the seven allowlisted DTO families. SecretMetadataDTO
// intentionally cannot be placed in a watch snapshot or event.
type TopicObject interface{ resourceTopic() Topic }

func (PodDTO) resourceTopic() Topic                   { return TopicPods }
func (EventDTO) resourceTopic() Topic                 { return TopicEvents }
func (WorkloadDTO) resourceTopic() Topic              { return TopicWorkloads }
func (ServiceDTO) resourceTopic() Topic               { return TopicServices }
func (IngressDTO) resourceTopic() Topic               { return TopicIngresses }
func (EndpointSliceDTO) resourceTopic() Topic         { return TopicEndpointSlices }
func (ConfigMapListDTO) resourceTopic() Topic         { return TopicConfigMaps }
func (PersistentVolumeClaimDTO) resourceTopic() Topic { return TopicPVCs }

type WatchKey struct {
	Generation string
	Context    string
	Scope      string
	Topic      Topic
	GVR        schema.GroupVersionResource
	Namespace  string
	Selector   string
	// EffectiveOrigins contains the canonical scope resolution used to build
	// this watch. It prevents sharing when the named scope is unchanged but its
	// resolved namespace set differs.
	EffectiveOrigins []string
}

func (key WatchKey) identity() string {
	return key.Generation + "\x00" + key.Context + "\x00" + key.Scope + "\x00" + string(key.Topic) + "\x00" + key.GVR.String() + "\x00" + key.Namespace + "\x00" + key.Selector + "\x00" + strings.Join(canonicalCacheStrings(key.EffectiveOrigins), "\x1e")
}

type WatchSnapshot struct {
	ResourceVersion string
	Items           []TopicObject
}
type WatchChange struct {
	ReceivedAt       time.Time
	Type             string
	ResourceVersion  string
	Object           TopicObject
	Deleted          *ResourceRef
	InitialEventsEnd bool
	Err              error
}
type WatchStream interface {
	ResultChan() <-chan WatchChange
	Stop()
}
type WatchPort interface {
	List(context.Context, WatchKey) (WatchSnapshot, error)
	Watch(context.Context, WatchKey, string, int64, bool) (WatchStream, error)
}

// ProgressiveListPort may emit bounded, non-authoritative pages while the
// initial LIST is still running. The complete snapshot remains transactional.
type ProgressiveListPort interface {
	ListProgress(context.Context, WatchKey, func([]TopicObject) bool) (WatchSnapshot, error)
}

// InitialWatchPort is optional. Clusters that do not implement streaming
// lists continue to use the classic LIST+WATCH path.
type InitialWatchPort interface {
	WatchInitial(context.Context, WatchKey, int64) (WatchStream, error)
}

var ErrStreamingListsUnsupported = errors.New("streaming lists unsupported")

type StreamEvent struct {
	Event               string        `json:"event"`
	Topic               Topic         `json:"topic,omitempty"`
	Generation          string        `json:"generation"`
	ResourceVersion     string        `json:"resourceVersion,omitempty"`
	Items               []TopicObject `json:"items,omitempty"`
	Object              TopicObject   `json:"object,omitempty"`
	Deleted             *ResourceRef  `json:"deleted,omitempty"`
	Reason              string        `json:"reason,omitempty"`
	RefetchRequired     bool          `json:"refetchRequired,omitempty"`
	Final               bool          `json:"final,omitempty"`
	Chunk               int           `json:"chunk,omitempty"`
	CompletedNamespaces int           `json:"completedNamespaces,omitempty"`
	RequestedNamespaces int           `json:"requestedNamespaces,omitempty"`
	ObservedAt          string        `json:"observedAt,omitempty"`
}

type WatchManager struct {
	metrics              *observability.Registry
	port                 WatchPort
	cache                *ResourceCache
	idleTimeout          time.Duration
	maxSnapshotBytes     int
	streamingLists       bool
	streamingUnsupported map[string]bool
	onChange             func(WatchKey)
	mu                   sync.Mutex
	workers              map[string]*watchWorker
	closed               bool
}
type watchWorker struct {
	manager           *WatchManager
	key               WatchKey
	ctx               context.Context
	cancel            context.CancelFunc
	subscribers       map[*Subscription]struct{}
	initial           []StreamEvent
	snapshot          WatchSnapshot
	snapshotBytes     int
	snapshotReady     bool
	connected         bool
	cacheFresh        bool
	cacheSubscription *CacheSubscription
	idleTimer         *time.Timer
	stopping          bool
}

type WatchManagerConfig struct {
	Metrics     *observability.Registry
	Cache       *ResourceCache
	IdleTimeout time.Duration
	// MaxSnapshotBytes bounds the sum retained by all workers, independently
	// of the resource cache's own copies and each worker's per-snapshot limit.
	MaxSnapshotBytes int
	StreamingLists   bool
	OnChange         func(WatchKey)
}

func NewWatchManager(port WatchPort) *WatchManager {
	return NewWatchManagerWithMetrics(port, nil)
}

func NewWatchManagerWithMetrics(port WatchPort, metrics *observability.Registry) *WatchManager {
	return NewWatchManagerWithConfig(port, WatchManagerConfig{Metrics: metrics})
}

func NewWatchManagerWithConfig(port WatchPort, config WatchManagerConfig) *WatchManager {
	if config.Cache == nil {
		config.Cache = NewResourceCache(ResourceCacheConfig{Metrics: config.Metrics})
	}
	if config.IdleTimeout <= 0 {
		config.IdleTimeout = DefaultWatchIdleTimeout
	}
	if config.MaxSnapshotBytes <= 0 {
		config.MaxSnapshotBytes = DefaultWatchSnapshotBytes
	}
	return &WatchManager{
		port: port, workers: map[string]*watchWorker{}, metrics: config.Metrics,
		cache: config.Cache, idleTimeout: config.IdleTimeout,
		maxSnapshotBytes: config.MaxSnapshotBytes,
		streamingLists:   config.StreamingLists, streamingUnsupported: make(map[string]bool),
		onChange: config.OnChange,
	}
}
func (manager *WatchManager) Subscribe(ctx context.Context, key WatchKey) (*Subscription, error) {
	if ctx == nil {
		ctx = context.TODO()
	}
	if manager == nil || manager.port == nil {
		return nil, domainError(CodeFeatureUnavailable, "Resource watches are unavailable.", nil)
	}
	if key.Generation == "" || key.Context == "" || key.Scope == "" {
		return nil, validationError("watch binding is incomplete")
	}
	if !slices.Contains(topicGVRs[key.Topic], key.GVR) && (key.Topic != TopicEvents || key.GVR != HistoryEventsV1) {
		return nil, validationError("watch topic and resource do not match")
	}
	subscription := newSubscription(ctx)
	manager.mu.Lock()
	if manager.closed {
		manager.mu.Unlock()
		return nil, domainError(CodeFeatureUnavailable, "Resource watches are shutting down.", nil)
	}
	identity := key.identity()
	worker := manager.workers[identity]
	created := false
	if worker == nil {
		workerContext, cancel := context.WithCancel(observability.DetachedTracing(ctx))
		cacheSubscription, cacheErr := manager.cache.Subscribe(workerContext, ResourceCacheKey{WatchKey: key})
		if cacheErr != nil {
			cancel()
			manager.mu.Unlock()
			return nil, cacheErr
		}
		worker = &watchWorker{
			manager: manager, key: key, ctx: workerContext, cancel: cancel,
			subscribers: map[*Subscription]struct{}{}, cacheSubscription: cacheSubscription,
		}
		if cached, ok := cacheSubscription.Load(ctx); ok && cached.State != CacheStateExpired {
			events, snapshotErr := SnapshotEvents(key.Generation, key.Topic, cached.Snapshot)
			if snapshotErr == nil {
				if err := worker.installSnapshotLocked(cached.Snapshot, events); err != nil {
					cacheSubscription.Close()
					cancel()
					manager.mu.Unlock()
					return nil, err
				}
				worker.cacheFresh = cached.State == CacheStateFresh
			} else {
				if invalidateErr := manager.cache.Invalidate(ResourceCacheKey{WatchKey: key}); invalidateErr != nil {
					cacheSubscription.Close()
					cancel()
					manager.mu.Unlock()
					return nil, invalidateErr
				}
			}
		}
		manager.workers[identity] = worker
		created = true
	}
	if worker.idleTimer != nil {
		worker.idleTimer.Stop()
		worker.idleTimer = nil
	}
	if worker.snapshotReady && len(worker.initial) == 0 {
		events, snapshotErr := SnapshotEvents(key.Generation, key.Topic, worker.snapshot)
		if snapshotErr != nil {
			manager.mu.Unlock()
			return nil, snapshotErr
		}
		worker.initial = events
	}
	worker.subscribers[subscription] = struct{}{}
	subscription.closeFn = func() { worker.remove(subscription) }
	// A returning reader can traverse the live worker's immutable, already
	// budgeted snapshot. A new worker must still pass cached replay admission.
	if !created {
		subscription.replay = worker.initial
	} else {
		for _, event := range worker.initial {
			if !subscription.push(event) {
				subscription.forceTerminal(StreamEvent{Event: "reset", Topic: key.Topic, Generation: key.Generation, Reason: "slow_consumer", RefetchRequired: true})
				delete(manager.workers, identity)
				worker.stopping = true
				manager.mu.Unlock()
				worker.finish()
				return subscription, nil
			}
		}
	}
	manager.mu.Unlock()
	if created {
		go worker.run()
	}
	go func() {
		select {
		case <-ctx.Done():
			subscription.Close()
		case <-worker.ctx.Done():
		}
	}()
	return subscription, nil
}
func (manager *WatchManager) CancelGeneration(generation string) {
	manager.cache.InvalidateGeneration(generation)
	manager.mu.Lock()
	for key := range manager.streamingUnsupported {
		if strings.HasPrefix(key, generation+"\x00") {
			delete(manager.streamingUnsupported, key)
		}
	}
	workers := make([]*watchWorker, 0)
	for identity, worker := range manager.workers {
		if worker.key.Generation == generation {
			delete(manager.workers, identity)
			workers = append(workers, worker)
		}
	}
	manager.mu.Unlock()
	for _, worker := range workers {
		worker.terminal("generation_changed")
		worker.cancel()
	}
}
func (manager *WatchManager) Close() {
	manager.mu.Lock()
	if manager.closed {
		manager.mu.Unlock()
		return
	}
	manager.closed = true
	workers := make([]*watchWorker, 0, len(manager.workers))
	for identity, worker := range manager.workers {
		delete(manager.workers, identity)
		workers = append(workers, worker)
	}
	manager.mu.Unlock()
	for _, worker := range workers {
		worker.terminal("server_shutdown")
		worker.cancel()
	}
}
func (manager *WatchManager) SharedWatchCount() int {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return len(manager.workers)
}

func (manager *WatchManager) SnapshotBytes() int {
	if manager == nil {
		return 0
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	total := 0
	for _, worker := range manager.workers {
		total += worker.snapshotBytes
	}
	return total
}

func (worker *watchWorker) snapshotFitsLocked(size int) bool {
	limit := worker.manager.maxSnapshotBytes
	if limit <= 0 {
		limit = DefaultWatchSnapshotBytes
	}
	total := size
	for _, other := range worker.manager.workers {
		if other != worker {
			total += other.snapshotBytes
		}
	}
	return total <= limit
}

func (worker *watchWorker) installSnapshotLocked(snapshot WatchSnapshot, events []StreamEvent) error {
	if worker.stopping || worker.manager.closed || worker.ctx.Err() != nil {
		return context.Canceled
	}
	encoded, err := json.Marshal(snapshot.Items)
	if err != nil {
		return err
	}
	if len(snapshot.Items) > MaximumSnapshotItems || len(encoded) > MaximumSnapshotBytes || !worker.snapshotFitsLocked(len(encoded)) {
		return domainError(CodeLimitExceeded, "The resource watch snapshot memory budget was reached.", nil)
	}
	worker.snapshot = snapshot
	worker.snapshotBytes = len(encoded)
	worker.snapshotReady = true
	worker.initial = append([]StreamEvent(nil), events...)
	return nil
}

// EvictIdle stops workers with no subscribers immediately. Normal navigation
// keeps them for idleTimeout so returning to a screen is cheap; aggregate
// memory pressure may call this method before evicting cached snapshots.
func (manager *WatchManager) EvictIdle() int {
	if manager == nil {
		return 0
	}
	manager.mu.Lock()
	workers := make([]*watchWorker, 0)
	for identity, worker := range manager.workers {
		if worker.stopping || len(worker.subscribers) != 0 {
			continue
		}
		worker.stopping = true
		if worker.idleTimer != nil {
			worker.idleTimer.Stop()
			worker.idleTimer = nil
		}
		delete(manager.workers, identity)
		workers = append(workers, worker)
	}
	manager.mu.Unlock()
	for _, worker := range workers {
		if err := worker.flushCache(); err != nil && worker.cacheSubscription != nil {
			worker.cacheSubscription.MarkStale()
		}
		if worker.cacheSubscription != nil {
			worker.cacheSubscription.Close()
		}
		worker.cancel()
	}
	return len(workers)
}

// Covers reports whether every Kubernetes origin of a page has a live local
// snapshot. Pages without this coverage must revalidate through LIST so a
// manual refresh cannot be answered by an unwatched stale page cache.
func (manager *WatchManager) Covers(selection Selection, topic Topic, origins []Origin) bool {
	if manager == nil || len(origins) == 0 {
		return false
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	for _, origin := range origins {
		if manager.coveringWorkerLocked(selection, topic, origin) == nil {
			return false
		}
	}
	return true
}

// SnapshotsFor returns one current, connected snapshot for every origin under
// the exact resolved selection. Callers must still reauthorize every origin;
// watch coverage alone never grants LIST permission.
func (manager *WatchManager) SnapshotsFor(selection Selection, topic Topic, origins []Origin) (map[string]WatchSnapshot, bool) {
	if manager == nil || len(origins) == 0 {
		return nil, false
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	snapshots := make(map[string]WatchSnapshot, len(origins))
	for _, origin := range origins {
		worker := manager.coveringWorkerLocked(selection, topic, origin)
		if worker == nil {
			return nil, false
		}
		snapshots[origin.Key()] = WatchSnapshot{ResourceVersion: worker.snapshot.ResourceVersion, Items: append([]TopicObject(nil), worker.snapshot.Items...)}
	}
	return snapshots, true
}

func (manager *WatchManager) coveringWorkerLocked(selection Selection, topic Topic, origin Origin) *watchWorker {
	for _, worker := range manager.workers {
		key := worker.key
		if worker.stopping || !worker.connected || !worker.snapshotReady || key.Selector != "" || key.Generation != selection.Generation || key.Context != selection.Context || key.Scope != selection.Scope || key.Topic != topic || !slices.Equal(canonicalCacheStrings(key.EffectiveOrigins), canonicalCacheStrings(selection.Namespaces)) {
			continue
		}
		if key.GVR.Group == origin.APIGroup && key.GVR.Version == origin.Version && key.GVR.Resource == origin.Resource && key.Namespace == origin.Namespace {
			return worker
		}
	}
	return nil
}

func (worker *watchWorker) run() {
	defer worker.finish()
	labels := map[string]string{"resource": string(worker.key.Topic)}
	metrics := worker.manager.metrics
	metrics.AddGauge(observability.WatchActiveName, labels, 1)
	defer metrics.AddGauge(observability.WatchActiveName, labels, -1)
	rv := worker.snapshot.ResourceVersion
	var initialStream WatchStream
	if !worker.snapshotReady {
		initialStream, rv = worker.tryInitialWatch()
	}
	if !worker.cacheFresh || rv == "" {
		if initialStream == nil {
			var err error
			rv, err = worker.relist()
			if err != nil {
				worker.fail(err)
				return
			}
		}
	}
	backoff := 250 * time.Millisecond
	attempted := false
	for {
		spanName := "watch.connect"
		if attempted {
			spanName = "watch.reconnect"
			metrics.IncCounter(observability.WatchReconnectsTotalName, labels)
		}
		attempted = true
		var stream WatchStream
		var watchErr error
		if initialStream != nil {
			stream, initialStream = initialStream, nil
		} else {
			_, endConnect := observability.StartSpan(worker.ctx, spanName)
			stream, watchErr = worker.manager.port.Watch(worker.ctx, worker.key, rv, WatchTimeoutSeconds, true)
			endConnect(watchErr)
		}
		if watchErr != nil {
			if errors.Is(watchErr, ErrResourceExpired) {
				metrics.IncCounter(observability.WatchExpiredTotalName, labels)
				if invalidateErr := worker.invalidateCache(); invalidateErr != nil {
					worker.fail(invalidateErr)
					return
				}
				worker.broadcast(StreamEvent{Event: "refreshed", Topic: worker.key.Topic, Generation: worker.key.Generation, Reason: "resource_version_expired", RefetchRequired: true})
				rv, watchErr = worker.relist()
				if watchErr != nil {
					worker.fail(watchErr)
					return
				}
				backoff = 250 * time.Millisecond
				continue
			}
			code := ErrorCodeOf(sanitizePortError(watchErr))
			if code == CodeForbidden || code == CodeAuthorizationUnavailable {
				if invalidateErr := worker.invalidateCache(); invalidateErr != nil {
					worker.fail(invalidateErr)
					return
				}
				worker.fail(watchErr)
				return
			}
			if !worker.wait(jitterDuration(backoff)) {
				return
			}
			backoff = min(backoff*2, 10*time.Second)
			continue
		}
		worker.setConnected(true)
		stable := time.NewTimer(60 * time.Second)
		for {
			select {
			case <-worker.ctx.Done():
				worker.setConnected(false)
				stable.Stop()
				stream.Stop()
				return
			case <-stable.C:
				backoff = 250 * time.Millisecond
				stable.Reset(60 * time.Second)
			case change, ok := <-stream.ResultChan():
				if !ok {
					worker.setConnected(false)
					stable.Stop()
					stream.Stop()
					if !worker.wait(jitterDuration(backoff)) {
						return
					}
					backoff = min(backoff*2, 10*time.Second)
					goto reconnect
				}
				if errors.Is(change.Err, ErrResourceExpired) {
					worker.setConnected(false)
					metrics.IncCounter(observability.WatchExpiredTotalName, labels)
					stable.Stop()
					stream.Stop()
					if invalidateErr := worker.invalidateCache(); invalidateErr != nil {
						worker.fail(invalidateErr)
						return
					}
					worker.broadcast(StreamEvent{Event: "refreshed", Topic: worker.key.Topic, Generation: worker.key.Generation, Reason: "resource_version_expired", RefetchRequired: true})
					var relistErr error
					rv, relistErr = worker.relist()
					if relistErr != nil {
						worker.fail(relistErr)
						return
					}
					backoff = 250 * time.Millisecond
					goto reconnect
				}
				if change.Err != nil {
					worker.setConnected(false)
					stable.Stop()
					stream.Stop()
					code := ErrorCodeOf(sanitizePortError(change.Err))
					if code == CodeForbidden || code == CodeAuthorizationUnavailable {
						if invalidateErr := worker.invalidateCache(); invalidateErr != nil {
							worker.fail(invalidateErr)
							return
						}
					}
					worker.fail(change.Err)
					return
				}
				if strings.EqualFold(change.Type, "BOOKMARK") {
					if change.ResourceVersion != "" {
						rv = change.ResourceVersion
						worker.manager.mu.Lock()
						if worker.snapshotReady {
							worker.snapshot.ResourceVersion = rv
							worker.initial = nil
						}
						worker.manager.mu.Unlock()
					}
					continue
				}
				event, convertErr := watchChangeEvent(worker.key, change)
				if convertErr != nil {
					worker.setConnected(false)
					stable.Stop()
					stream.Stop()
					worker.terminal("event_too_large")
					return
				}
				if change.ResourceVersion != "" {
					rv = change.ResourceVersion
				}
				if !worker.updateSnapshot(event) {
					worker.setConnected(false)
					stable.Stop()
					stream.Stop()
					return
				}
				worker.cacheSubscription.MarkStale()
				if worker.manager.onChange != nil {
					worker.manager.onChange(worker.key)
				}
				metrics.IncCounter(observability.WatchEventsTotalName, labels)
				if !change.ReceivedAt.IsZero() {
					metrics.SetGauge(observability.WatchLagMillisecondsName, labels, max(0, time.Since(change.ReceivedAt).Milliseconds()))
				}
				if !worker.broadcast(event) {
					worker.setConnected(false)
					stable.Stop()
					stream.Stop()
					return
				}
			}
		}
	reconnect:
	}
}

func (worker *watchWorker) setConnected(connected bool) {
	worker.manager.mu.Lock()
	worker.connected = connected
	stopping := worker.stopping
	worker.manager.mu.Unlock()
	// An intentional idle shutdown retains its last RV as a safe reconnect
	// checkpoint. An unexpected disconnect still makes the cache stale.
	if !connected && !stopping && worker.cacheSubscription != nil {
		worker.cacheSubscription.MarkStale()
	}
}

func (worker *watchWorker) tryInitialWatch() (WatchStream, string) {
	port, ok := worker.manager.port.(InitialWatchPort)
	if !ok || !worker.manager.streamingLists {
		return nil, ""
	}
	capabilityKey := worker.key.Generation + "\x00" + worker.key.GVR.String()
	worker.manager.mu.Lock()
	unsupported := worker.manager.streamingUnsupported[capabilityKey]
	worker.manager.mu.Unlock()
	if unsupported {
		return nil, ""
	}
	stream, err := port.WatchInitial(worker.ctx, worker.key, WatchTimeoutSeconds)
	if err != nil {
		worker.markInitialUnsupported(capabilityKey, err)
		return nil, ""
	}
	ready := false
	defer func() {
		if !ready {
			stream.Stop()
		}
	}()
	timer := time.NewTimer(InitialWatchSyncTimeout)
	defer timer.Stop()
	snapshot := WatchSnapshot{Items: []TopicObject{}}
	bytes := 0
	for {
		select {
		case <-worker.ctx.Done():
			return nil, ""
		case <-timer.C:
			return nil, ""
		case change, open := <-stream.ResultChan():
			if !open {
				return nil, ""
			}
			if change.Err != nil {
				worker.markInitialUnsupported(capabilityKey, change.Err)
				return nil, ""
			}
			if strings.EqualFold(change.Type, "BOOKMARK") && change.InitialEventsEnd {
				snapshot.ResourceVersion = change.ResourceVersion
				if snapshot.ResourceVersion == "" {
					return nil, ""
				}
				events, snapshotErr := SnapshotEvents(worker.key.Generation, worker.key.Topic, snapshot)
				if snapshotErr != nil {
					return nil, ""
				}
				token, tokenErr := worker.cacheSubscription.BeginRefresh(worker.ctx)
				if tokenErr == nil {
					if commitErr := worker.cacheSubscription.Commit(worker.ctx, token, snapshot, false); commitErr != nil {
						worker.cacheSubscription.AbortRefresh(token)
					}
				}
				if err := worker.publishSnapshot(snapshot, events); err != nil {
					return nil, ""
				}
				ready = true
				return stream, snapshot.ResourceVersion
			}
			if !strings.EqualFold(change.Type, "ADDED") || change.Object == nil || change.Object.resourceTopic() != worker.key.Topic {
				return nil, ""
			}
			encoded, encodeErr := json.Marshal(change.Object)
			if encodeErr != nil || len(snapshot.Items) >= MaximumSnapshotItems || bytes+len(encoded) > MaximumSnapshotBytes {
				return nil, ""
			}
			bytes += len(encoded)
			snapshot.Items = append(snapshot.Items, change.Object)
		}
	}
}

func (worker *watchWorker) markInitialUnsupported(key string, err error) {
	if !errors.Is(err, ErrStreamingListsUnsupported) {
		return
	}
	worker.manager.mu.Lock()
	worker.manager.streamingUnsupported[key] = true
	worker.manager.mu.Unlock()
}

// relist creates a new consistent LIST checkpoint after a cold start or a
// resourceVersion expiration. It never publishes a partial list.
// Bounded preview fan-out: subscriber queues reject any single event larger
// than MaximumStreamEventBytes, so a whole list page (up to 100 items of a
// global Pod list, ~87 KB) must travel as several small preview events. The
// densest DTO family stays far below the per-event budget at this size.
const maximumPreviewItemsPerEvent = 32

func (worker *watchWorker) relist() (string, error) {
	token, err := worker.cacheSubscription.BeginRefresh(worker.ctx)
	if err != nil {
		return "", err
	}
	var snapshot WatchSnapshot
	if port, ok := worker.manager.port.(ProgressiveListPort); ok {
		previewed := 0
		snapshot, err = port.ListProgress(worker.ctx, worker.key, func(items []TopicObject) bool {
			if previewed >= 500 {
				return true
			}
			if remaining := 500 - previewed; len(items) > remaining {
				items = items[:remaining]
			}
			previewed += len(items)
			for len(items) > 0 {
				event := StreamEvent{Event: "progress", Topic: worker.key.Topic, Generation: worker.key.Generation}
				count := min(maximumPreviewItemsPerEvent, len(items))
				// Leave room for the session's snapshot ID and namespace counters.
				// An oversized preview is optional; the authoritative snapshot
				// still enforces the per-object limit.
				for count > 0 {
					event.Items = items[:count]
					encoded, err := json.Marshal(event)
					if err == nil && len(encoded) <= MaximumStreamEventBytes-512 {
						break
					}
					count /= 2
				}
				if count == 0 {
					items = items[1:]
					continue
				}
				event.Items = append([]TopicObject(nil), event.Items...)
				if !worker.broadcast(event) {
					return false
				}
				items = items[count:]
			}
			return true
		})
	} else {
		snapshot, err = worker.manager.port.List(worker.ctx, worker.key)
	}
	if err != nil {
		worker.cacheSubscription.AbortRefresh(token)
		code := ErrorCodeOf(sanitizePortError(err))
		if code == CodeForbidden || code == CodeAuthorizationUnavailable {
			if invalidateErr := worker.invalidateCache(); invalidateErr != nil {
				return "", errors.Join(err, invalidateErr)
			}
		}
		return "", err
	}
	events, err := SnapshotEvents(worker.key.Generation, worker.key.Topic, snapshot)
	if err != nil {
		worker.cacheSubscription.AbortRefresh(token)
		return "", err
	}
	if cacheErr := worker.cacheSubscription.Commit(worker.ctx, token, snapshot, false); cacheErr != nil {
		worker.cacheSubscription.AbortRefresh(token)
		if errors.Is(cacheErr, ErrCacheWriteFenced) {
			return "", cacheErr
		}
		// Cache pressure must not break the established LIST+WATCH path.
		if invalidateErr := worker.invalidateCache(); invalidateErr != nil {
			return "", errors.Join(cacheErr, invalidateErr)
		}
	}
	if err := worker.publishSnapshot(snapshot, events); err != nil {
		return "", err
	}
	return snapshot.ResourceVersion, nil
}

// Capture recipients in the same critical section as installation. Later
// subscribers already have this snapshot through their replay cursor.
func (worker *watchWorker) publishSnapshot(snapshot WatchSnapshot, events []StreamEvent) error {
	worker.manager.mu.Lock()
	if err := worker.installSnapshotLocked(snapshot, events); err != nil {
		worker.manager.mu.Unlock()
		return err
	}
	subscribers := worker.subscribersLocked()
	worker.manager.mu.Unlock()
	if worker.manager.onChange != nil {
		worker.manager.onChange(worker.key)
	}
	for _, event := range events {
		if err := worker.ctx.Err(); err != nil {
			return err
		}
		worker.sendTo(subscribers, event)
	}
	return nil
}

func (worker *watchWorker) updateSnapshot(event StreamEvent) bool {
	worker.manager.mu.Lock()
	if worker.stopping || !worker.snapshotReady {
		active := !worker.stopping
		worker.manager.mu.Unlock()
		return active
	}
	_, end := observability.StartSpan(worker.ctx, "cache.apply_event")
	defer end(nil)
	if worker.snapshotBytes == 0 {
		encoded, _ := json.Marshal(worker.snapshot.Items)
		worker.snapshotBytes = len(encoded)
		if len(worker.snapshot.Items) == 0 {
			worker.snapshotBytes = 2 // Empty arrays have no item or separator bytes.
		}
	}
	next := applyStreamEventToSnapshot(worker.key.Topic, worker.snapshot, event)
	delta, err := snapshotEventSizeDelta(worker.key.Topic, worker.snapshot, event)
	if err != nil || len(next.Items) > MaximumSnapshotItems || worker.snapshotBytes+delta > MaximumSnapshotBytes || !worker.snapshotFitsLocked(worker.snapshotBytes+delta) {
		// A stream can grow beyond its bounded initial LIST. Drop the now
		// incomplete level state before any reader can reuse or cache it.
		worker.snapshot = WatchSnapshot{}
		worker.snapshotBytes = 0
		worker.snapshotReady = false
		worker.initial = nil
		worker.stopping = true
		worker.manager.mu.Unlock()
		if invalidateErr := worker.invalidateCache(); invalidateErr != nil {
			worker.fail(invalidateErr)
		} else {
			worker.terminal("snapshot_limit_exceeded")
		}
		return false
	}
	worker.snapshot = next
	worker.snapshotBytes += delta
	worker.initial = nil
	worker.manager.mu.Unlock()
	return true
}

// snapshotEventSizeDelta accounts only for the changed object and its array
// separator; serializing the entire collection on every delta would turn a
// bounded watch into repeated multi-megabyte allocations.
func snapshotEventSizeDelta(topic Topic, snapshot WatchSnapshot, event StreamEvent) (int, error) {
	var identity string
	var ok bool
	newBytes := 0
	switch event.Event {
	case "added", "modified":
		identity, ok = topicObjectIdentity(event.Object)
		if ok {
			encoded, err := json.Marshal(event.Object)
			if err != nil {
				return 0, err
			}
			newBytes = len(encoded)
		}
	case "deleted":
		identity, ok = resourceRefIdentity(topic, event.Deleted)
	}
	if !ok {
		return 0, nil
	}
	for _, item := range snapshot.Items {
		if candidate, valid := topicObjectIdentity(item); valid && candidate == identity {
			encoded, err := json.Marshal(item)
			if err != nil {
				return 0, err
			}
			delta := newBytes - len(encoded)
			if newBytes == 0 && len(snapshot.Items) > 1 {
				delta--
			}
			return delta, nil
		}
	}
	if newBytes > 0 && len(snapshot.Items) > 0 {
		newBytes++
	}
	return newBytes, nil
}

func (worker *watchWorker) invalidateCache() error {
	err := worker.manager.cache.Invalidate(ResourceCacheKey{WatchKey: worker.key})
	if worker.manager.onChange != nil {
		worker.manager.onChange(worker.key)
	}
	return err
}

func applyStreamEventToSnapshot(topic Topic, snapshot WatchSnapshot, event StreamEvent) WatchSnapshot {
	result := WatchSnapshot{ResourceVersion: event.ResourceVersion, Items: append([]TopicObject(nil), snapshot.Items...)}
	if result.ResourceVersion == "" {
		result.ResourceVersion = snapshot.ResourceVersion
	}
	switch event.Event {
	case "added", "modified":
		identity, ok := topicObjectIdentity(event.Object)
		if !ok {
			return result
		}
		for index, item := range result.Items {
			if candidate, candidateOK := topicObjectIdentity(item); candidateOK && candidate == identity {
				result.Items[index] = event.Object
				return result
			}
		}
		result.Items = append(result.Items, event.Object)
	case "deleted":
		identity, ok := resourceRefIdentity(topic, event.Deleted)
		if !ok {
			return result
		}
		for index, item := range result.Items {
			if candidate, candidateOK := topicObjectIdentity(item); candidateOK && candidate == identity {
				result.Items = append(result.Items[:index], result.Items[index+1:]...)
				return result
			}
		}
	}
	return result
}

func topicObjectIdentity(object TopicObject) (string, bool) {
	switch value := object.(type) {
	case PodDTO:
		return objectIdentity("pod", value.Namespace, value.Name), true
	case *PodDTO:
		if value != nil {
			return objectIdentity("pod", value.Namespace, value.Name), true
		}
	case EventDTO:
		return eventObjectIdentity(value), true
	case *EventDTO:
		if value != nil {
			return eventObjectIdentity(*value), true
		}
	case WorkloadDTO:
		return objectIdentity(value.Kind, value.Namespace, value.Name), true
	case *WorkloadDTO:
		if value != nil {
			return objectIdentity(value.Kind, value.Namespace, value.Name), true
		}
	case ServiceDTO:
		return objectIdentity("service", value.Namespace, value.Name), true
	case *ServiceDTO:
		if value != nil {
			return objectIdentity("service", value.Namespace, value.Name), true
		}
	case IngressDTO:
		return objectIdentity("ingress", value.Namespace, value.Name), true
	case *IngressDTO:
		if value != nil {
			return objectIdentity("ingress", value.Namespace, value.Name), true
		}
	case EndpointSliceDTO:
		return objectIdentity("endpointslice", value.Namespace, value.Name), true
	case *EndpointSliceDTO:
		if value != nil {
			return objectIdentity("endpointslice", value.Namespace, value.Name), true
		}
	case ConfigMapListDTO:
		return objectIdentity("configmap", value.Namespace, value.Name), true
	case *ConfigMapListDTO:
		if value != nil {
			return objectIdentity("configmap", value.Namespace, value.Name), true
		}
	case PersistentVolumeClaimDTO:
		return objectIdentity("persistentvolumeclaim", value.Namespace, value.Name), true
	case *PersistentVolumeClaimDTO:
		if value != nil {
			return objectIdentity("persistentvolumeclaim", value.Namespace, value.Name), true
		}
	}
	return "", false
}

func eventObjectIdentity(event EventDTO) string {
	if event.Name != "" {
		return objectIdentity("event", event.Namespace, event.Name)
	}
	timestamp := ""
	if event.Timestamp != nil {
		timestamp = *event.Timestamp
	}
	return strings.Join([]string{"event", event.Namespace, event.ObjectKind, event.ObjectName, event.Reason, timestamp}, "\x00")
}

func resourceRefIdentity(topic Topic, ref *ResourceRef) (string, bool) {
	if ref == nil {
		return "", false
	}
	kind := ref.Kind
	if kind == "" {
		switch topic {
		case TopicPods:
			kind = "pod"
		case TopicServices:
			kind = "service"
		case TopicIngresses:
			kind = "ingress"
		case TopicEndpointSlices:
			kind = "endpointslice"
		case TopicConfigMaps:
			kind = "configmap"
		case TopicPVCs:
			kind = "persistentvolumeclaim"
		}
	}
	return objectIdentity(kind, ref.Namespace, ref.Name), true
}

func objectIdentity(kind, namespace, name string) string {
	return strings.ToLower(strings.TrimSpace(kind)) + "\x00" + namespace + "\x00" + name
}

func (worker *watchWorker) wait(duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-worker.ctx.Done():
		return false
	}
}
func (worker *watchWorker) subscribersLocked() []*Subscription {
	subscribers := make([]*Subscription, 0, len(worker.subscribers))
	for subscription := range worker.subscribers {
		subscribers = append(subscribers, subscription)
	}
	return subscribers
}

func (worker *watchWorker) broadcast(event StreamEvent) bool {
	worker.manager.mu.Lock()
	subscribers := worker.subscribersLocked()
	stopping := worker.stopping
	worker.manager.mu.Unlock()
	if len(subscribers) == 0 {
		return !stopping
	}
	worker.sendTo(subscribers, event)
	return true
}

func (worker *watchWorker) sendTo(subscribers []*Subscription, event StreamEvent) {
	for _, subscription := range subscribers {
		if !subscription.push(event) {
			subscription.forceTerminal(StreamEvent{Event: "reset", Topic: worker.key.Topic, Generation: worker.key.Generation, Reason: "slow_consumer", RefetchRequired: true})
			worker.remove(subscription)
		}
	}
}
func (worker *watchWorker) terminal(reason string) {
	worker.broadcast(StreamEvent{Event: "reset", Topic: worker.key.Topic, Generation: worker.key.Generation, Reason: reason, RefetchRequired: true})
}
func (worker *watchWorker) fail(err error) {
	code := ErrorCodeOf(sanitizePortError(err))
	worker.broadcast(StreamEvent{Event: "error", Topic: worker.key.Topic, Generation: worker.key.Generation, Reason: string(code), RefetchRequired: true})
}
func (worker *watchWorker) remove(subscription *Subscription) {
	worker.manager.mu.Lock()
	delete(worker.subscribers, subscription)
	empty := len(worker.subscribers) == 0
	immediate := false
	if empty && worker.idleTimer == nil {
		current := worker.manager.workers[worker.key.identity()] == worker
		if !current || worker.manager.idleTimeout <= 0 {
			if current {
				delete(worker.manager.workers, worker.key.identity())
			}
			worker.stopping = true
			immediate = true
		} else {
			worker.idleTimer = time.AfterFunc(worker.manager.idleTimeout, worker.stopIfIdle)
		}
	}
	worker.manager.mu.Unlock()
	if immediate {
		if err := worker.flushCache(); err != nil && worker.cacheSubscription != nil {
			worker.cacheSubscription.MarkStale()
		}
		worker.cancel()
	}
}

func (worker *watchWorker) stopIfIdle() {
	worker.manager.mu.Lock()
	if worker.manager.workers[worker.key.identity()] != worker || len(worker.subscribers) != 0 {
		worker.idleTimer = nil
		worker.manager.mu.Unlock()
		return
	}
	worker.stopping = true
	err := worker.flushSnapshot(worker.snapshot, worker.snapshotReady)
	if (err != nil || !worker.connected) && worker.cacheSubscription != nil {
		worker.cacheSubscription.MarkStale()
	}
	delete(worker.manager.workers, worker.key.identity())
	worker.idleTimer = nil
	worker.manager.mu.Unlock()
	worker.cancel()
}

func (worker *watchWorker) flushCache() error {
	if worker.cacheSubscription == nil {
		return nil
	}
	worker.manager.mu.Lock()
	if !worker.snapshotReady {
		worker.manager.mu.Unlock()
		return nil
	}
	snapshot := worker.snapshot
	ready := worker.snapshotReady
	connected := worker.connected
	worker.manager.mu.Unlock()
	err := worker.flushSnapshot(snapshot, ready)
	if (err != nil || !connected) && worker.cacheSubscription != nil {
		worker.cacheSubscription.MarkStale()
	}
	return err
}

func (worker *watchWorker) flushSnapshot(snapshot WatchSnapshot, ready bool) error {
	if worker.cacheSubscription == nil || !ready {
		return nil
	}
	token, err := worker.cacheSubscription.BeginRefresh(worker.ctx)
	if err != nil {
		return err
	}
	if err = worker.cacheSubscription.Commit(worker.ctx, token, snapshot, false); err != nil {
		worker.cacheSubscription.AbortRefresh(token)
		return err
	}
	return nil
}

func (worker *watchWorker) finish() {
	worker.cancel()
	worker.manager.mu.Lock()
	if worker.manager.workers[worker.key.identity()] == worker {
		delete(worker.manager.workers, worker.key.identity())
	}
	worker.stopping = true
	if worker.idleTimer != nil {
		worker.idleTimer.Stop()
		worker.idleTimer = nil
	}
	subscribers := make([]*Subscription, 0, len(worker.subscribers))
	for subscription := range worker.subscribers {
		subscribers = append(subscribers, subscription)
	}
	worker.subscribers = map[*Subscription]struct{}{}
	worker.manager.mu.Unlock()
	if worker.cacheSubscription != nil {
		worker.cacheSubscription.Close()
	}
	for _, subscription := range subscribers {
		subscription.Close()
	}
}

type Subscription struct {
	ctx     context.Context
	mu      sync.Mutex
	signal  chan struct{}
	replay  []StreamEvent
	queue   []queuedEvent
	bytes   int
	closed  bool
	closeFn func()
}
type queuedEvent struct {
	event StreamEvent
	bytes int
}

func newSubscription(ctx context.Context) *Subscription {
	if ctx == nil {
		ctx = context.Background()
	}
	return &Subscription{ctx: ctx, signal: make(chan struct{}, 1), queue: []queuedEvent{}}
}
func (subscription *Subscription) Next(ctx context.Context) (StreamEvent, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		subscription.mu.Lock()
		if len(subscription.replay) > 0 {
			event := subscription.replay[0]
			subscription.replay = subscription.replay[1:]
			if len(subscription.replay) == 0 {
				subscription.replay = nil
			}
			subscription.mu.Unlock()
			return event, nil
		}
		if len(subscription.queue) > 0 {
			item := subscription.queue[0]
			subscription.queue = subscription.queue[1:]
			subscription.bytes -= item.bytes
			subscription.mu.Unlock()
			return item.event, nil
		}
		closed := subscription.closed
		subscription.mu.Unlock()
		if closed {
			return StreamEvent{}, io.EOF
		}
		select {
		case <-ctx.Done():
			return StreamEvent{}, ctx.Err()
		case <-subscription.ctx.Done():
			subscription.Close()
			return StreamEvent{}, subscription.ctx.Err()
		case <-subscription.signal:
		}
	}
}
func (subscription *Subscription) push(event StreamEvent) bool {
	encoded, _ := json.Marshal(event)
	wireBytes := len(encoded) + streamSSEEnvelopeReserve
	if wireBytes > MaximumStreamEventBytes {
		return false
	}
	subscription.mu.Lock()
	defer subscription.mu.Unlock()
	if subscription.closed {
		return false
	}
	// Resource lists are level-driven: replace an undelivered delta for the
	// same object with its latest state. Event streams remain chronological.
	if identity, ok := streamEventIdentity(event); ok {
		for index := len(subscription.queue) - 1; index >= 0; index-- {
			if subscription.queue[index].event.Event == "snapshot" && subscription.queue[index].event.Topic == event.Topic {
				break
			}
			if previous, previousOK := streamEventIdentity(subscription.queue[index].event); previousOK && previous == identity {
				if subscription.bytes-subscription.queue[index].bytes+wireBytes > MaximumStreamQueueBytes {
					return false
				}
				subscription.bytes += wireBytes - subscription.queue[index].bytes
				subscription.queue[index] = queuedEvent{event: event, bytes: wireBytes}
				return true
			}
		}
	}
	if len(subscription.queue) >= MaximumStreamQueueEvents || subscription.bytes+wireBytes > MaximumStreamQueueBytes {
		return false
	}
	subscription.queue = append(subscription.queue, queuedEvent{event: event, bytes: wireBytes})
	subscription.bytes += wireBytes
	select {
	case subscription.signal <- struct{}{}:
	default:
	}
	return true
}

func streamEventIdentity(event StreamEvent) (string, bool) {
	if event.Topic == "" || event.Topic == TopicEvents {
		return "", false
	}
	var identity string
	var ok bool
	switch event.Event {
	case "added", "modified":
		identity, ok = topicObjectIdentity(event.Object)
	case "deleted":
		identity, ok = resourceRefIdentity(event.Topic, event.Deleted)
	}
	if !ok {
		return "", false
	}
	return string(event.Topic) + "\x00" + identity, true
}
func (subscription *Subscription) forceTerminal(event StreamEvent) {
	encoded, _ := json.Marshal(event)
	wireBytes := len(encoded) + streamSSEEnvelopeReserve
	subscription.mu.Lock()
	if subscription.closed {
		subscription.mu.Unlock()
		return
	}
	subscription.replay = nil
	subscription.queue = []queuedEvent{{event: event, bytes: wireBytes}}
	subscription.bytes = wireBytes
	subscription.closed = true
	select {
	case subscription.signal <- struct{}{}:
	default:
	}
	subscription.mu.Unlock()
}
func (subscription *Subscription) Close() {
	subscription.mu.Lock()
	if subscription.closed {
		subscription.mu.Unlock()
		return
	}
	subscription.closed = true
	subscription.replay = nil
	closeFn := subscription.closeFn
	subscription.closeFn = nil
	select {
	case subscription.signal <- struct{}{}:
	default:
	}
	subscription.mu.Unlock()
	if closeFn != nil {
		closeFn()
	}
}

func SnapshotEvents(generation string, topic Topic, snapshot WatchSnapshot) ([]StreamEvent, error) {
	if len(snapshot.Items) > MaximumSnapshotItems {
		return nil, domainError(CodeLimitExceeded, "The initial snapshot is too large.", nil)
	}
	for _, item := range snapshot.Items {
		if item == nil || item.resourceTopic() != topic {
			return nil, validationError("snapshot contains an object for another topic")
		}
	}
	whole, _ := json.Marshal(snapshot.Items)
	if len(whole) > MaximumSnapshotBytes {
		return nil, domainError(CodeLimitExceeded, "The initial snapshot is too large.", nil)
	}
	events := []StreamEvent{}
	chunk := []TopicObject{}
	for _, item := range snapshot.Items {
		candidate := append(append([]TopicObject(nil), chunk...), item)
		event := StreamEvent{Event: "snapshot", Topic: topic, Generation: generation, ResourceVersion: snapshot.ResourceVersion, Items: candidate, Chunk: len(events)}
		encoded, _ := json.Marshal(event)
		if len(encoded) > MaximumStreamEventBytes-512 {
			if len(chunk) == 0 {
				return nil, domainError(CodeLimitExceeded, "A snapshot object exceeds the event limit.", nil)
			}
			events = append(events, StreamEvent{Event: "snapshot", Topic: topic, Generation: generation, ResourceVersion: snapshot.ResourceVersion, Items: chunk, Chunk: len(events)})
			chunk = []TopicObject{item}
			single := StreamEvent{Event: "snapshot", Topic: topic, Generation: generation, ResourceVersion: snapshot.ResourceVersion, Items: chunk, Chunk: len(events), Final: true}
			singleBytes, _ := json.Marshal(single)
			if len(singleBytes)+streamSSEEnvelopeReserve > MaximumStreamEventBytes {
				return nil, domainError(CodeLimitExceeded, "A snapshot object exceeds the event limit.", nil)
			}
			continue
		}
		chunk = candidate
	}
	events = append(events, StreamEvent{Event: "snapshot", Topic: topic, Generation: generation, ResourceVersion: snapshot.ResourceVersion, Items: chunk, Chunk: len(events), Final: true})
	return events, nil
}
func watchChangeEvent(key WatchKey, change WatchChange) (StreamEvent, error) {
	eventType := strings.ToLower(change.Type)
	if eventType != "added" && eventType != "modified" && eventType != "deleted" {
		return StreamEvent{}, validationError("watch event type is invalid")
	}
	event := StreamEvent{Event: eventType, Topic: key.Topic, Generation: key.Generation, ResourceVersion: change.ResourceVersion, ObservedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	if eventType == "deleted" {
		if change.Deleted == nil {
			return StreamEvent{}, validationError("deleted watch event requires a reference")
		}
		event.Deleted = change.Deleted
	} else {
		if change.Object == nil || change.Object.resourceTopic() != key.Topic {
			return StreamEvent{}, validationError("watch object does not match its topic")
		}
		event.Object = change.Object
	}
	encoded, _ := json.Marshal(event)
	if len(encoded)+streamSSEEnvelopeReserve > MaximumStreamEventBytes {
		return StreamEvent{}, domainError(CodeLimitExceeded, "The watch event exceeds the event limit.", nil)
	}
	return event, nil
}

func AuthorizeTopics(ctx context.Context, checker AuthorizationChecker, selection Selection, topics []Topic) error {
	return authorizeTopics(ctx, checker, selection, topics, false)
}

// ReauthorizeTopics repeats the all-or-nothing stream capability matrix and,
// when available, bypasses the authorization cache through Refresh.
func ReauthorizeTopics(ctx context.Context, checker AuthorizationChecker, selection Selection, topics []Topic) error {
	return authorizeTopics(ctx, checker, selection, topics, true)
}

func authorizeTopics(ctx context.Context, checker AuthorizationChecker, selection Selection, topics []Topic, refresh bool) error {
	canonical, err := ValidateTopics(topics)
	if err != nil {
		return err
	}
	if checker == nil {
		return domainError(CodeFeatureUnavailable, "Resource authorization is unavailable.", nil)
	}
	if selection.Generation == "" || len(selection.Namespaces) == 0 {
		return validationError("stream selection is incomplete")
	}
	if len(selection.Namespaces) > 1 {
		// A cluster-wide grant is stronger than every requested namespace grant.
		// A denied/unknown global probe is never used as a denial: restricted
		// identities still get the complete per-origin capability check below.
		globalAllowed := true
		for _, topic := range canonical {
			for _, gvr := range topicGVRs[topic] {
				for _, verb := range []string{"list", "watch"} {
					capability := authorizationCapability(ctx, checker, authorization.Key{Generation: selection.Generation, APIGroup: gvr.Group, Resource: gvr.Resource, Verb: verb}, refresh)
					if capability.Decision != authorization.DecisionAllowed {
						globalAllowed = false
						break
					}
				}
				if !globalAllowed {
					break
				}
			}
			if !globalAllowed {
				break
			}
		}
		if globalAllowed {
			return nil
		}
		return authorizeTopicsConcurrently(ctx, checker, selection, canonical, refresh)
	}
	if selection.Namespaces[0] == "" {
		return authorizeTopicsConcurrently(ctx, checker, selection, canonical, refresh)
	}
	for _, topic := range canonical {
		for _, gvr := range topicGVRs[topic] {
			for _, namespace := range selection.Namespaces {
				for _, verb := range []string{"list", "watch"} {
					capability := authorizationCapability(ctx, checker, authorization.Key{Generation: selection.Generation, Namespace: namespace, APIGroup: gvr.Group, Resource: gvr.Resource, Verb: verb}, refresh)
					switch capability.Decision {
					case authorization.DecisionAllowed:
					case authorization.DecisionDenied:
						return domainError(CodeForbidden, "Access to the requested resource stream was denied.", nil)
					default:
						failure := authorization.ReviewFailure(capability)
						return domainError(ErrorCode(failure.Code), failure.Message, nil)
					}
				}
			}
		}
	}
	return nil
}

func authorizeTopicsConcurrently(ctx context.Context, checker AuthorizationChecker, selection Selection, topics []Topic, refresh bool) error {
	keys := make([]authorization.Key, 0, len(selection.Namespaces)*len(topics)*2)
	for _, topic := range topics {
		for _, gvr := range topicGVRs[topic] {
			for _, namespace := range selection.Namespaces {
				for _, verb := range []string{"list", "watch"} {
					keys = append(keys, authorization.Key{Generation: selection.Generation, Namespace: namespace, APIGroup: gvr.Group, Resource: gvr.Resource, Verb: verb})
				}
			}
		}
	}
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan authorization.Key)
	producerDone := make(chan struct{})
	go func() {
		defer close(producerDone)
		defer close(jobs)
		for _, key := range keys {
			select {
			case jobs <- key:
			case <-workCtx.Done():
				return
			}
		}
	}()
	var workers sync.WaitGroup
	var resultMu sync.Mutex
	denied := false
	var unavailable *authorization.PublicError
	for range min(maximumConcurrentStreamAuthorizations, len(keys)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for key := range jobs {
				select {
				case streamAuthorizationSlots <- struct{}{}:
				case <-workCtx.Done():
					return
				}
				capability := authorizationCapability(workCtx, checker, key, refresh)
				<-streamAuthorizationSlots
				if capability.Decision == authorization.DecisionAllowed {
					continue
				}
				resultMu.Lock()
				if capability.Decision == authorization.DecisionDenied {
					denied = true
				} else if unavailable == nil {
					unavailable = authorization.ReviewFailure(capability)
				}
				resultMu.Unlock()
				cancel()
				return
			}
		}()
	}
	workers.Wait()
	<-producerDone
	if denied {
		return domainError(CodeForbidden, "Access to the requested resource stream was denied.", nil)
	}
	if unavailable != nil {
		return domainError(ErrorCode(unavailable.Code), unavailable.Message, nil)
	}
	if ctx.Err() != nil {
		return sanitizePortError(ctx.Err())
	}
	return nil
}

type StreamRegistry struct {
	mu     sync.Mutex
	active int
}

func (registry *StreamRegistry) Acquire() (func(), error) {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if registry.active >= MaximumStreams {
		return nil, domainError(CodeLimitExceeded, "The stream limit was reached.", nil)
	}
	registry.active++
	once := sync.Once{}
	return func() { once.Do(func() { registry.mu.Lock(); registry.active--; registry.mu.Unlock() }) }, nil
}

type ReplayRing struct {
	mu       sync.Mutex
	epoch    string
	binding  string
	sequence uint64
	events   []ringEvent
	bytes    int
}
type ringEvent struct {
	id    string
	event StreamEvent
	bytes int
}

// ReplayEntry preserves the opaque wire identifier alongside the event so an
// HTTP reconnect can replay the exact resumable sequence. The byte accounting
// remains private to ReplayRing.
type ReplayEntry struct {
	ID    string
	Event StreamEvent
}

var ErrResumeUnavailable = errors.New("resources: SSE resume unavailable")

func NewReplayRing(instance, generation string, topics []Topic) (*ReplayRing, error) {
	binding, err := ReplayBinding(instance, generation, topics)
	if err != nil {
		return nil, err
	}
	epochBytes := make([]byte, 16)
	if _, err = rand.Read(epochBytes); err != nil {
		return nil, fmt.Errorf("resources: generate stream epoch: %w", err)
	}
	return &ReplayRing{epoch: base64.RawURLEncoding.EncodeToString(epochBytes), binding: binding}, nil
}

func ReplayBinding(instance, generation string, topics []Topic) (string, error) {
	if instance == "" || generation == "" {
		return "", validationError("stream replay binding is incomplete")
	}
	canonical, err := ValidateTopics(topics)
	if err != nil {
		return "", err
	}
	names := make([]string, len(canonical))
	for i := range canonical {
		names[i] = string(canonical[i])
	}
	return instance + "\x00" + generation + "\x00" + strings.Join(names, ","), nil
}

func (ring *ReplayRing) Append(event StreamEvent) (string, error) {
	if event.Event == "heartbeat" || event.Event == "reset" || event.Event == "error" {
		return "", nil
	}
	encoded, _ := json.Marshal(event)
	if len(encoded)+streamSSEEnvelopeReserve > MaximumStreamEventBytes {
		return "", domainError(CodeLimitExceeded, "The stream event exceeds the event limit.", nil)
	}
	ring.mu.Lock()
	defer ring.mu.Unlock()
	ring.sequence++
	id := "kpse1." + ring.epoch + "." + strconv.FormatUint(ring.sequence, 36)
	wireBytes := len(encoded) + streamSSEEnvelopeReserve
	ring.events = append(ring.events, ringEvent{id: id, event: event, bytes: wireBytes})
	ring.bytes += wireBytes
	for len(ring.events) > MaximumStreamQueueEvents || ring.bytes > MaximumStreamQueueBytes {
		ring.bytes -= ring.events[0].bytes
		ring.events = ring.events[1:]
	}
	return id, nil
}
func (ring *ReplayRing) Replay(lastID, binding string) ([]StreamEvent, error) {
	entries, err := ring.ReplayEntries(lastID, binding)
	if err != nil {
		return nil, err
	}
	result := make([]StreamEvent, len(entries))
	for index := range entries {
		result[index] = entries[index].Event
	}
	return result, nil
}

func (ring *ReplayRing) ReplayEntries(lastID, binding string) ([]ReplayEntry, error) {
	parts := strings.Split(lastID, ".")
	if len(parts) != 3 || parts[0] != "kpse1" {
		return nil, validationError("Last-Event-ID is malformed")
	}
	epoch, decodeErr := base64.RawURLEncoding.DecodeString(parts[1])
	if decodeErr != nil || len(epoch) != 16 {
		return nil, validationError("Last-Event-ID is malformed")
	}
	if _, err := strconv.ParseUint(parts[2], 36, 64); err != nil {
		return nil, validationError("Last-Event-ID is malformed")
	}
	if parts[1] != ring.epoch {
		return nil, ErrResumeUnavailable
	}
	ring.mu.Lock()
	defer ring.mu.Unlock()
	if binding != ring.binding {
		return nil, ErrResumeUnavailable
	}
	index := -1
	for i := range ring.events {
		if ring.events[i].id == lastID {
			index = i
			break
		}
	}
	if index < 0 {
		return nil, ErrResumeUnavailable
	}
	result := make([]ReplayEntry, 0, len(ring.events)-index-1)
	for _, item := range ring.events[index+1:] {
		result = append(result, ReplayEntry{ID: item.id, Event: item.event})
	}
	return result, nil
}
func (ring *ReplayRing) Binding() string { return ring.binding }
func (ring *ReplayRing) Epoch() string   { return ring.epoch }

func jitterDuration(duration time.Duration) time.Duration {
	var sample [1]byte
	if _, err := rand.Read(sample[:]); err != nil {
		return duration
	}
	// Uniformly map 0..255 to 80%..120%.
	factor := 0.8 + (float64(sample[0])/255.0)*0.4
	return time.Duration(float64(duration) * factor)
}
