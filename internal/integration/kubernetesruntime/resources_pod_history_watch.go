package kubernetesruntime

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

type podHistoryWrite struct {
	binding  namespaces.SelectionBinding
	subject  resources.PodHistorySubject
	entries  []resources.PodHistoryEntry
	now      time.Time
	snapshot *resources.PodHistorySnapshot
}

// StartPodHistory keeps one subscriber for the active selection's existing
// Pod and Event watch workers. It runs independently of the open UI route.
func (backend *ResourceBackend) StartPodHistory(parent context.Context, snapshot func() (namespaces.SelectionBinding, namespaces.ScopeResolution)) {
	if backend.podHistory == nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	writerCtx, cancelWriter := context.WithCancel(context.WithoutCancel(parent))
	backend.historySelection = snapshot
	backend.historyQueue = make(chan podHistoryWrite, 4096)
	backend.historyDone = make(chan struct{})
	var workers sync.WaitGroup
	workers.Go(func() { backend.watchPodHistory(ctx, snapshot) })
	workers.Go(func() { backend.recyclePodHistory(ctx) })
	writerFinished := make(chan struct{})
	go func() {
		defer close(writerFinished)
		backend.writePodHistory(writerCtx, ctx)
	}()
	backend.stopHistory = sync.OnceFunc(func() {
		close(backend.historyDone)
		cancel()
		// Prevent a stuck database from extending process shutdown indefinitely.
		timer := time.AfterFunc(4*time.Second, cancelWriter)
		defer timer.Stop()
		defer cancelWriter()
		workers.Wait()
		backend.historyQueueMu.Lock()
		close(backend.historyQueue)
		backend.historyQueueMu.Unlock()
		<-writerFinished
	})
	go func() {
		<-ctx.Done()
		backend.stopHistory()
	}()
}

func (backend *ResourceBackend) queuePodHistory(ctx context.Context, binding namespaces.SelectionBinding, subject resources.PodHistorySubject, entries []resources.PodHistoryEntry, now time.Time) {
	if backend.historyQueue == nil || subject.UID == "" || subject.Name == "" || subject.Namespace == "" || !historyBindingReady(binding) ||
		(len(entries) == 0 && subject.Lifecycle == "" && subject.Revision == 0) {
		return
	}
	current, scope := backend.historySelection()
	if current.Generation != binding.Generation || (!scope.PreferGlobal && !slices.Contains(scope.Namespaces, subject.Namespace)) {
		return
	}
	backend.enqueuePodHistory(ctx, podHistoryWrite{binding: binding, subject: subject, entries: entries, now: now})
}

func (backend *ResourceBackend) queuePodHistorySnapshot(ctx context.Context, binding namespaces.SelectionBinding, kind, namespace string, uids []string, startedAt time.Time) {
	if backend.historyQueue == nil || !historyBindingReady(binding) || startedAt.IsZero() {
		return
	}
	current, scope := backend.historySelection()
	if current.Generation != binding.Generation {
		return
	}
	snapshot := resources.PodHistorySnapshot{Kind: kind, UIDs: uids, StartedAt: startedAt, ObservedAt: backend.now().UTC()}
	if namespace != "" {
		if !scope.PreferGlobal && !slices.Contains(scope.Namespaces, namespace) {
			return
		}
		snapshot.Namespaces = []string{namespace}
	} else {
		snapshot.Namespaces = append([]string(nil), scope.Namespaces...)
		snapshot.ClusterWide = scope.PreferGlobal
	}
	if snapshot.ClusterWide || len(snapshot.Namespaces) > 0 {
		backend.enqueuePodHistory(ctx, podHistoryWrite{binding: binding, snapshot: &snapshot})
	}
}

func (backend *ResourceBackend) enqueuePodHistory(ctx context.Context, job podHistoryWrite) {
	backend.historyQueueMu.RLock()
	defer backend.historyQueueMu.RUnlock()
	select {
	case <-backend.historyDone:
		return
	default:
	}
	select {
	case <-backend.historyDone:
	case <-ctx.Done():
	case backend.historyQueue <- job:
	}
}

func (backend *ResourceBackend) writePodHistory(ctx, lookupContext context.Context) {
	type ownerKey struct{ generation, namespace, uid string }
	type ownerLookup struct {
		uid       string
		revision  int64
		expiresAt time.Time
	}
	owners := map[ownerKey]ownerLookup{}
	type observationBatch struct {
		observations []resources.PodHistoryObservation
		now          time.Time
	}
	jobs := make([]podHistoryWrite, 0, 64)
	for {
		closed := false
		select {
		case <-ctx.Done():
			return
		case job, ok := <-backend.historyQueue:
			if !ok {
				return
			}
			jobs = append(jobs[:0], job)
		}
	collect:
		for len(jobs) < cap(jobs) {
			select {
			case job, ok := <-backend.historyQueue:
				if !ok {
					closed = true
					break collect
				}
				jobs = append(jobs, job)
			default:
				break collect
			}
		}
		batches := map[namespaces.SelectionBinding]observationBatch{}
		flush := func() {
			for binding, batch := range batches {
				backend.recordPodHistoryBatch(ctx, binding, batch.observations, batch.now)
			}
			clear(batches)
		}
		for _, job := range jobs {
			if job.snapshot != nil {
				flush()
				if err := backend.podHistory.ReconcilePodHistory(ctx, job.binding, *job.snapshot); err != nil && ctx.Err() == nil {
					slog.Warn("Could not reconcile retained Pod history", "error", err)
				}
				continue
			}
			if job.subject.ReplicaSetUID != "" && job.subject.ReplicaSetName != "" && job.subject.DeploymentUID == "" {
				key := ownerKey{job.binding.Generation, job.subject.Namespace, job.subject.ReplicaSetUID}
				lookup, known := owners[key]
				if lookupContext.Err() == nil && (!known || time.Now().After(lookup.expiresAt)) {
					requestContext, cancel, clients, err := backend.unary(lookupContext, job.binding)
					if err == nil {
						job.subject = backend.resolvePodHistoryDeployment(requestContext, job.binding, clients.kubernetes, job.subject)
						cancel()
					}
					lookup = ownerLookup{uid: job.subject.DeploymentUID, revision: job.subject.Revision, expiresAt: time.Now().Add(time.Minute)}
					if len(owners) >= 4096 {
						clear(owners)
					}
					owners[key] = lookup
				}
				job.subject.DeploymentUID = lookup.uid
				job.subject.Revision = lookup.revision
			}
			batch := batches[job.binding]
			batch.observations = append(batch.observations, resources.PodHistoryObservation{Subject: job.subject, Entries: job.entries, ObservedAt: job.now})
			if job.now.After(batch.now) {
				batch.now = job.now
			}
			batches[job.binding] = batch
		}
		flush()
		clear(jobs)
		if closed {
			return
		}
	}
}

func (backend *ResourceBackend) recyclePodHistory(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			operation, cancel := context.WithTimeout(ctx, 20*time.Second)
			err := backend.podHistory.RecyclePodHistory(operation, backend.now().UTC())
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.Warn("Could not recycle Pod history", "error", err)
			}
		}
	}
}

func (backend *ResourceBackend) watchPodHistory(ctx context.Context, snapshot func() (namespaces.SelectionBinding, namespaces.ScopeResolution)) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	var active string
	var cancelWatch context.CancelFunc
	var workers sync.WaitGroup
	defer func() {
		if cancelWatch != nil {
			cancelWatch()
		}
		workers.Wait()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		binding, scope := snapshot()
		if active == binding.Generation {
			continue
		}
		if cancelWatch != nil {
			cancelWatch()
			workers.Wait()
			cancelWatch = nil
		}
		if !historyBindingReady(binding) || (len(scope.Namespaces) == 0 && !scope.PreferGlobal) {
			continue
		}
		active = binding.Generation
		cancelWatch = backend.startPodHistorySelection(ctx, binding, scope, &workers)
	}
}

func (backend *ResourceBackend) startPodHistorySelection(parent context.Context, binding namespaces.SelectionBinding, scope namespaces.ScopeResolution, workers *sync.WaitGroup) context.CancelFunc {
	ctx, cancel := context.WithCancel(parent)
	workers.Go(func() {
		backend.observeHistoryResource(ctx, binding, scope, resources.TopicPods, backend.historyPodOrigins)
	})
	workers.Go(func() {
		backend.observeHistoryResource(ctx, binding, scope, resources.TopicEvents, backend.historyEventOrigins)
	})
	workers.Go(func() {
		backend.observeHistoryResource(ctx, binding, scope, resources.TopicWorkloads, backend.historyDeploymentOrigins)
	})
	return cancel
}

func (backend *ResourceBackend) observeHistoryResource(ctx context.Context, binding namespaces.SelectionBinding, scope namespaces.ScopeResolution, topic resources.Topic,
	selectOrigins func(context.Context, namespaces.SelectionBinding, namespaces.ScopeResolution) ([]historyWatchOrigin, func(context.Context) bool),
) {
	for ctx.Err() == nil {
		origins, reauthorize := selectOrigins(ctx, binding, scope)
		backend.observeHistorySubscriptions(ctx, binding, topic, origins, reauthorize)
		timer := time.NewTimer(10 * time.Second)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
		}
	}
}

var historyDeploymentGVR = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}

func (backend *ResourceBackend) historyDeploymentOrigins(ctx context.Context, binding namespaces.SelectionBinding, scope namespaces.ScopeResolution) ([]historyWatchOrigin, func(context.Context) bool) {
	effective := scope
	effective.PreferGlobal, effective.Namespaces = false, nil
	if (scope.PreferGlobal || len(scope.Namespaces) > 1) && backend.historyWatchGrant(ctx, binding, "", historyDeploymentGVR, false) {
		effective.PreferGlobal, effective.Namespaces = true, []string{""}
	} else if len(scope.Namespaces) <= min(resources.MaximumNamespaces, maximumWatchFanout) {
		for _, namespace := range scope.Namespaces {
			if backend.historyWatchGrant(ctx, binding, namespace, historyDeploymentGVR, false) {
				effective.Namespaces = append(effective.Namespaces, namespace)
			}
		}
	}
	return historyWatchOrigins(effective, []schema.GroupVersionResource{historyDeploymentGVR}), func(ctx context.Context) bool {
		for _, namespace := range effective.Namespaces {
			if !backend.historyWatchGrant(ctx, binding, namespace, historyDeploymentGVR, true) {
				return false
			}
		}
		return true
	}
}

func (backend *ResourceBackend) historyPodOrigins(ctx context.Context, binding namespaces.SelectionBinding, scope namespaces.ScopeResolution) ([]historyWatchOrigin, func(context.Context) bool) {
	topics := []resources.Topic{resources.TopicPods}
	gvrs := resources.TopicGVRs(resources.TopicPods)
	if effective, err := backend.AuthorizeTopics(ctx, binding, scope, topics); err == nil {
		return historyWatchOrigins(effective, gvrs), func(ctx context.Context) bool {
			return backend.ReauthorizeTopics(ctx, binding, effective, topics) == nil
		}
	}
	// A mixed namespace scope may include namespaces where Pod list or watch is
	// unavailable. Archive the authorized subset without interpreting the rest.
	var origins []historyWatchOrigin
	if validateWatchFanout(scope, topics) == nil {
		for _, namespace := range scope.Namespaces {
			effective := scope
			effective.PreferGlobal, effective.Namespaces = false, []string{namespace}
			if _, err := backend.AuthorizeTopics(ctx, binding, effective, topics); err == nil {
				origins = append(origins, historyWatchOrigins(effective, gvrs)...)
			}
		}
	}
	return origins, func(ctx context.Context) bool {
		for _, origin := range origins {
			if backend.ReauthorizeTopics(ctx, binding, origin.scope, topics) != nil {
				return false
			}
		}
		return true
	}
}

type historyWatchOrigin struct {
	scope     namespaces.ScopeResolution
	gvr       schema.GroupVersionResource
	namespace string
}

func historyWatchOrigins(scope namespaces.ScopeResolution, resources []schema.GroupVersionResource) []historyWatchOrigin {
	origins := make([]historyWatchOrigin, 0, len(scope.Namespaces)*len(resources))
	for _, gvr := range resources {
		for _, namespace := range scope.Namespaces {
			origins = append(origins, historyWatchOrigin{scope: scope, gvr: gvr, namespace: namespace})
		}
	}
	return origins
}

func (backend *ResourceBackend) observeHistorySubscriptions(ctx context.Context, binding namespaces.SelectionBinding, topic resources.Topic, origins []historyWatchOrigin, authorize func(context.Context) bool) {
	if len(origins) == 0 || !authorize(ctx) {
		return
	}
	observeContext, cancel := context.WithCancel(ctx)
	var subscriptions sync.WaitGroup
	defer func() { cancel(); subscriptions.Wait() }()
	for _, origin := range origins {
		subscription, err := backend.Subscribe(observeContext, binding, origin.scope, topic, origin.gvr, origin.namespace)
		if err != nil {
			return
		}
		subscriptions.Go(func() {
			defer subscription.Close()
			for observeContext.Err() == nil {
				if _, err := subscription.Next(observeContext); err != nil {
					cancel()
					return
				}
			}
		})
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-observeContext.Done():
			return
		case <-ticker.C:
			if !authorize(observeContext) {
				return
			}
		}
	}
}
