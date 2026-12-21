package kubernetesruntime

import (
	"context"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	eventsv1 "k8s.io/api/events/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	kwatch "k8s.io/apimachinery/pkg/watch"

	"github.com/fvmoraes/kubepeep/internal/throttle"

	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
)

type resourceWatchPort struct{ backend *ResourceBackend }

const maximumWatchFanout = 100

func (backend *ResourceBackend) AuthorizeTopics(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, topics []resources.Topic) (namespaces.ScopeResolution, error) {
	if resolution.PreferGlobal || len(resolution.Namespaces) > 1 {
		global := resolution
		global.PreferGlobal = true
		global.Namespaces = []string{metav1.NamespaceAll}
		if err := resources.AuthorizeTopics(ctx, backend.authorizer, resourceSelection(binding, global), topics); err == nil {
			return global, nil
		} else if code := resources.ErrorCodeOf(err); code != resources.CodeForbidden && code != resources.CodeAuthorizationUnavailable {
			return namespaces.ScopeResolution{}, err
		}
	}
	effective := resolution
	effective.PreferGlobal = false
	if err := validateWatchFanout(effective, topics); err != nil {
		return namespaces.ScopeResolution{}, err
	}
	if err := resources.AuthorizeTopics(ctx, backend.authorizer, resourceSelection(binding, effective), topics); err != nil {
		return namespaces.ScopeResolution{}, err
	}
	return effective, nil
}

func (backend *ResourceBackend) ReauthorizeTopics(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, topics []resources.Topic) error {
	if resolution.PreferGlobal {
		resolution.Namespaces = []string{metav1.NamespaceAll}
	} else if err := validateWatchFanout(resolution, topics); err != nil {
		return err
	}
	return resources.ReauthorizeTopics(ctx, backend.authorizer, resourceSelection(binding, resolution), topics)
}

func validateWatchFanout(resolution namespaces.ScopeResolution, topics []resources.Topic) error {
	fanout := 0
	for _, topic := range topics {
		fanout += len(resources.TopicGVRs(topic)) * len(resolution.Namespaces)
	}
	if len(resolution.Namespaces) > resources.MaximumNamespaces || fanout > maximumWatchFanout {
		return resourceDomain(resources.CodeLimitExceeded, "The selected scope is too large for namespace watch fan-out; use HTTP refresh.", nil)
	}
	return nil
}

func (backend *ResourceBackend) Subscribe(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, topic resources.Topic, gvr schema.GroupVersionResource, namespace string) (*resources.Subscription, error) {
	backend.watchMu.Lock()
	manager := backend.watchManager
	if manager != nil {
		backend.watchBindings[binding.Generation] = binding
		backend.watchGeneration = binding.Generation
	}
	backend.watchMu.Unlock()
	if manager == nil {
		return nil, resourceDomain(resources.CodeFeatureUnavailable, "Resource watches are unavailable.", nil)
	}
	selection := resourceSelection(binding, resolution)
	return manager.Subscribe(ctx, resources.WatchKey{
		Generation: binding.Generation, Context: binding.Context, Scope: selection.Scope,
		Topic: topic, GVR: gvr, Namespace: namespace, EffectiveOrigins: resolution.Namespaces,
	})
}

func (port *resourceWatchPort) binding(generation string) (namespaces.SelectionBinding, error) {
	if port == nil || port.backend == nil {
		return namespaces.SelectionBinding{}, resourceDomain(resources.CodeFeatureUnavailable, "Resource watches are unavailable.", nil)
	}
	port.backend.watchMu.Lock()
	binding, ok := port.backend.watchBindings[generation]
	port.backend.watchMu.Unlock()
	if !ok || binding.Generation != generation {
		return namespaces.SelectionBinding{}, resourceDomain(resources.CodeGenerationChanged, "The active selection changed.", nil)
	}
	return binding, nil
}

func (port *resourceWatchPort) List(ctx context.Context, key resources.WatchKey) (resources.WatchSnapshot, error) {
	return port.list(ctx, key, nil)
}

func (port *resourceWatchPort) ListProgress(ctx context.Context, key resources.WatchKey, emit func([]resources.TopicObject) bool) (resources.WatchSnapshot, error) {
	return port.list(ctx, key, emit)
}

// watchListContext marks the initial watch snapshot fan-out as background
// work on the shared unary token bucket: it must never delay the interactive
// collection path that commits the first page (incident PH3-1500).
func watchListContext(ctx context.Context) context.Context {
	return throttle.WithThrottleClass(ctx, throttle.Background)
}

func (port *resourceWatchPort) list(ctx context.Context, key resources.WatchKey, emit func([]resources.TopicObject) bool) (resources.WatchSnapshot, error) {
	ctx = watchListContext(ctx)
	binding, err := port.binding(key.Generation)
	if err != nil {
		return resources.WatchSnapshot{}, err
	}
	requestContext, cancel, clients, err := port.backend.unary(ctx, binding)
	if err != nil {
		return resources.WatchSnapshot{}, err
	}
	defer cancel()
	if key.Topic != resources.TopicConfigMaps && clients.dynamic == nil {
		return resources.WatchSnapshot{}, resourceDomain(resources.CodeFeatureUnavailable, "Resource watches are unavailable.", nil)
	}
	return port.listWithClients(requestContext, binding, clients, key, emit)
}

// Go interfaces cannot express client-go's covariant NamespaceableResource
// return type. Keep the actual list implementations concrete and small.
func (port *resourceWatchPort) listWithClients(ctx context.Context, binding namespaces.SelectionBinding, clients resourceClientSet, key resources.WatchKey, emit func([]resources.TopicObject) bool) (resources.WatchSnapshot, error) {
	snapshot := resources.WatchSnapshot{Items: []resources.TopicObject{}}
	var historyUIDs []string
	var snapshotStarted time.Time
	historyKind := historyWatchKind(key)
	if port.backend.historyQueue != nil && historyKind != "" {
		snapshotStarted = port.backend.now().UTC()
	}
	var cronJobs []batchv1.Job
	cronHistoryComplete := false
	if key.GVR.Resource == "cronjobs" {
		cronJobs, cronHistoryComplete = port.backend.cronJobHistory(ctx, binding, clients.kubernetes, key.Namespace)
	}
	continueToken := ""
	restarted := false
	for {
		pageStart := len(snapshot.Items)
		limit := int64(500)
		if emit != nil {
			limit = 100
			if continueToken == "" {
				limit = 20
			}
		}
		options := metav1.ListOptions{Limit: limit, Continue: continueToken}
		if key.Topic == resources.TopicConfigMaps {
			if !port.backend.disablePartialMetadata {
				list, err := clients.metadata.Resource(key.GVR).Namespace(key.Namespace).List(ctx, options)
				if err == nil {
					for index := range list.Items {
						snapshot.Items = append(snapshot.Items, resources.ConvertConfigMapMetadata(&list.Items[index]))
					}
					snapshot.ResourceVersion, continueToken = list.ResourceVersion, list.Continue
					if len(snapshot.Items) > resources.MaximumSnapshotItems {
						return resources.WatchSnapshot{}, resourceDomain(resources.CodeLimitExceeded, "The initial snapshot is too large.", nil)
					}
					if emit != nil && !emit(snapshot.Items[pageStart:]) {
						return resources.WatchSnapshot{}, context.Canceled
					}
					if continueToken == "" {
						return snapshot, nil
					}
					continue
				}
				if continueToken != "" && !restarted && (apierrors.IsResourceExpired(err) || apierrors.IsGone(err)) {
					snapshot = resources.WatchSnapshot{Items: []resources.TopicObject{}}
					continueToken, restarted = "", true
					continue
				}
				if !shouldFallbackMetadata(err) {
					return resources.WatchSnapshot{}, mapMetadataError(err, "ConfigMap metadata watches are unavailable.")
				}
			}
			list, err := clients.kubernetes.CoreV1().ConfigMaps(key.Namespace).List(ctx, options)
			if err != nil {
				if continueToken != "" && !restarted && (apierrors.IsResourceExpired(err) || apierrors.IsGone(err)) {
					snapshot = resources.WatchSnapshot{Items: []resources.TopicObject{}}
					continueToken, restarted = "", true
					continue
				}
				return resources.WatchSnapshot{}, mapResourceError(err)
			}
			for index := range list.Items {
				snapshot.Items = append(snapshot.Items, resources.ConvertConfigMapMetadata(&list.Items[index]))
			}
			snapshot.ResourceVersion, continueToken = list.ResourceVersion, list.Continue
		} else {
			list, err := clients.dynamic.Resource(key.GVR).Namespace(key.Namespace).List(ctx, options)
			if err != nil {
				if continueToken != "" && !restarted && (apierrors.IsResourceExpired(err) || apierrors.IsGone(err)) {
					snapshot = resources.WatchSnapshot{Items: []resources.TopicObject{}}
					historyUIDs = nil
					if !snapshotStarted.IsZero() {
						snapshotStarted = port.backend.now().UTC()
					}
					continueToken, restarted = "", true
					continue
				}
				return resources.WatchSnapshot{}, mapResourceError(err)
			}
			for index := range list.Items {
				if !snapshotStarted.IsZero() {
					if uid := list.Items[index].GetUID(); uid != "" {
						historyUIDs = append(historyUIDs, string(uid))
					} else {
						snapshotStarted = time.Time{}
					}
				}
				item, convertErr := port.convertWithCronHistory(ctx, binding, key, &list.Items[index], cronJobs, cronHistoryComplete)
				if convertErr != nil {
					return resources.WatchSnapshot{}, convertErr
				}
				snapshot.Items = append(snapshot.Items, item)
			}
			snapshot.ResourceVersion, continueToken = list.GetResourceVersion(), list.GetContinue()
		}
		if len(snapshot.Items) > resources.MaximumSnapshotItems {
			return resources.WatchSnapshot{}, resourceDomain(resources.CodeLimitExceeded, "The initial snapshot is too large.", nil)
		}
		if emit != nil && len(snapshot.Items) > pageStart && !emit(snapshot.Items[pageStart:]) {
			return resources.WatchSnapshot{}, context.Canceled
		}
		if continueToken == "" {
			if !snapshotStarted.IsZero() && snapshot.ResourceVersion != "" {
				port.backend.queuePodHistorySnapshot(ctx, binding, historyKind, key.Namespace, historyUIDs, snapshotStarted)
			}
			return snapshot, nil
		}
	}
}

func historyWatchKind(key resources.WatchKey) string {
	if key.Selector != "" {
		return ""
	}
	if key.Topic == resources.TopicPods && key.GVR.Group == "" && key.GVR.Resource == "pods" {
		return "Pod"
	}
	if key.Topic == resources.TopicWorkloads && key.GVR == historyDeploymentGVR {
		return "Deployment"
	}
	return ""
}

func (port *resourceWatchPort) Watch(ctx context.Context, key resources.WatchKey, resourceVersion string, timeoutSeconds int64, bookmarks bool) (resources.WatchStream, error) {
	return port.watchWithOptions(ctx, key, metav1.ListOptions{ResourceVersion: resourceVersion, TimeoutSeconds: &timeoutSeconds, AllowWatchBookmarks: bookmarks})
}

func (port *resourceWatchPort) WatchInitial(ctx context.Context, key resources.WatchKey, timeoutSeconds int64) (resources.WatchStream, error) {
	enabled := true
	return port.watchWithOptions(ctx, key, metav1.ListOptions{
		ResourceVersion: "", ResourceVersionMatch: metav1.ResourceVersionMatchNotOlderThan,
		TimeoutSeconds: &timeoutSeconds, AllowWatchBookmarks: true, SendInitialEvents: &enabled,
	})
}

func (port *resourceWatchPort) watchWithOptions(ctx context.Context, key resources.WatchKey, options metav1.ListOptions) (resources.WatchStream, error) {
	var snapshotStarted time.Time
	if options.SendInitialEvents != nil && *options.SendInitialEvents && port.backend.historyQueue != nil && historyWatchKind(key) != "" {
		snapshotStarted = port.backend.now().UTC()
	}
	binding, err := port.binding(key.Generation)
	if err != nil {
		return nil, err
	}
	lease, err := port.backend.runtime.leaseFor(ctx, binding)
	if err != nil {
		return nil, mapResourceError(err)
	}
	streamContext, err := lease.Generation.Stream(ctx, time.Duration(*options.TimeoutSeconds+30)*time.Second)
	if err != nil {
		return nil, mapResourceError(err)
	}
	var source kwatch.Interface
	if key.Topic == resources.TopicConfigMaps {
		if !port.backend.disablePartialMetadata {
			client := lease.Clients.StreamingMetadata()
			if client != nil {
				source, err = client.Resource(key.GVR).Namespace(key.Namespace).Watch(streamContext.Context(), options)
			}
			if err != nil && !shouldFallbackMetadata(err) {
				streamContext.Close()
				if options.SendInitialEvents != nil && (apierrors.IsBadRequest(err) || apierrors.IsInvalid(err)) {
					return nil, resources.ErrStreamingListsUnsupported
				}
				return nil, mapMetadataError(err, "ConfigMap metadata watches are unavailable.")
			}
		}
		if source == nil {
			client := lease.Clients.StreamingKubernetes()
			if client == nil {
				streamContext.Close()
				return nil, resourceDomain(resources.CodeFeatureUnavailable, "ConfigMap watches are unavailable.", nil)
			}
			source, err = client.CoreV1().ConfigMaps(key.Namespace).Watch(streamContext.Context(), options)
			if err != nil {
				streamContext.Close()
				if options.SendInitialEvents != nil && (apierrors.IsBadRequest(err) || apierrors.IsInvalid(err)) {
					return nil, resources.ErrStreamingListsUnsupported
				}
				return nil, mapResourceError(err)
			}
		}
	} else {
		client := lease.Clients.StreamingDynamic()
		if client == nil {
			streamContext.Close()
			return nil, resourceDomain(resources.CodeFeatureUnavailable, "Resource watches are unavailable.", nil)
		}
		source, err = client.Resource(key.GVR).Namespace(key.Namespace).Watch(streamContext.Context(), options)
		if err != nil {
			streamContext.Close()
			if options.SendInitialEvents != nil && (apierrors.IsBadRequest(err) || apierrors.IsInvalid(err)) {
				return nil, resources.ErrStreamingListsUnsupported
			}
			return nil, mapResourceError(err)
		}
	}
	result := &resourceWatchStream{ctx: streamContext.Context(), source: source, cancel: streamContext.Close, results: make(chan resources.WatchChange, 64), initial: options.SendInitialEvents != nil, snapshotStarted: snapshotStarted}
	go result.run(key, port)
	return result, nil
}

type resourceWatchStream struct {
	ctx             context.Context
	source          kwatch.Interface
	cancel          func()
	results         chan resources.WatchChange
	once            sync.Once
	initial         bool
	snapshotStarted time.Time
}

func (stream *resourceWatchStream) ResultChan() <-chan resources.WatchChange { return stream.results }
func (stream *resourceWatchStream) Stop() {
	stream.once.Do(func() { stream.cancel(); stream.source.Stop() })
}

func (stream *resourceWatchStream) send(change resources.WatchChange) bool {
	select {
	case <-stream.ctx.Done():
		return false
	case stream.results <- change:
		return true
	}
}

func (stream *resourceWatchStream) run(key resources.WatchKey, port *resourceWatchPort) {
	defer close(stream.results)
	defer stream.Stop()
	var initialUIDs []string
	for {
		var event kwatch.Event
		select {
		case <-stream.ctx.Done():
			return
		case next, ok := <-stream.source.ResultChan():
			if !ok {
				return
			}
			event = next
		}
		change := resources.WatchChange{Type: string(event.Type), ReceivedAt: time.Now()}
		if event.Type == kwatch.Bookmark {
			accessor, err := meta.Accessor(event.Object)
			if err != nil {
				change.Err = resourceDomain(resources.CodeClusterUnavailable, "The Kubernetes bookmark is invalid.", err)
				stream.send(change)
				return
			}
			change.ResourceVersion = accessor.GetResourceVersion()
			if stream.initial && accessor.GetAnnotations()["k8s.io/initial-events-end"] == "true" {
				change.InitialEventsEnd = true
				stream.initial = false
				if change.ResourceVersion != "" && !stream.snapshotStarted.IsZero() {
					binding, err := port.binding(key.Generation)
					if err == nil {
						port.backend.queuePodHistorySnapshot(stream.ctx, binding, historyWatchKind(key), key.Namespace, initialUIDs, stream.snapshotStarted)
					}
				}
				initialUIDs = nil
			}
			if change.ResourceVersion != "" && !stream.send(change) {
				return
			}
			continue
		}
		if event.Type == kwatch.Error {
			if apierrors.IsResourceExpired(apierrors.FromObject(event.Object)) || apierrors.IsGone(apierrors.FromObject(event.Object)) {
				change.Err = resources.ErrResourceExpired
			} else if stream.initial && (apierrors.IsBadRequest(apierrors.FromObject(event.Object)) || apierrors.IsInvalid(apierrors.FromObject(event.Object))) {
				change.Err = resources.ErrStreamingListsUnsupported
			} else {
				change.Err = mapResourceError(apierrors.FromObject(event.Object))
			}
			stream.send(change)
			return
		}
		accessor, err := meta.Accessor(event.Object)
		if err != nil {
			change.Err = resourceDomain(resources.CodeClusterUnavailable, "The Kubernetes watch returned an invalid object.", err)
			stream.send(change)
			return
		}
		change.ResourceVersion = accessor.GetResourceVersion()
		if stream.initial && !stream.snapshotStarted.IsZero() {
			if uid := accessor.GetUID(); event.Type == kwatch.Added && uid != "" && len(initialUIDs) < resources.MaximumSnapshotItems {
				initialUIDs = append(initialUIDs, string(uid))
			} else {
				// Incomplete initial streams are not authoritative absence evidence.
				stream.snapshotStarted, initialUIDs = time.Time{}, nil
			}
		}
		if event.Type == kwatch.Deleted {
			change.Deleted = &resources.ResourceRef{APIGroup: key.GVR.Group, Kind: kindForGVR(key.GVR), Namespace: accessor.GetNamespace(), Name: accessor.GetName(), UID: string(accessor.GetUID())}
			if port.backend != nil && port.backend.historyQueue != nil && historyWatchKind(key) == "Pod" {
				if object, ok := event.Object.(*unstructured.Unstructured); ok {
					var pod corev1.Pod
					if err := kruntime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &pod); err == nil {
						binding, _ := port.binding(key.Generation)
						now := port.backend.now().UTC()
						entries := append(podStatusEntries(&pod, now), resources.PodHistoryEntry{ID: "status/PodDeleted", Sources: resources.PodHistoryRestart, Reason: "PodDeleted", OccurredAt: now, ObservedAt: now})
						subject := podHistorySubject(&pod)
						subject.Lifecycle = resources.PodHistoryDeleted
						port.backend.queuePodHistory(stream.ctx, binding, subject, entries, now)
					}
				}
			}
			if port.backend != nil && port.backend.historyQueue != nil && historyWatchKind(key) == "Deployment" {
				binding, _ := port.binding(key.Generation)
				now := port.backend.now().UTC()
				subject := resources.PodHistorySubject{Kind: "Deployment", Namespace: accessor.GetNamespace(), Name: accessor.GetName(),
					UID: string(accessor.GetUID()), Lifecycle: resources.PodHistoryDeleted}
				port.backend.queuePodHistory(stream.ctx, binding, subject, nil, now)
			}
		} else {
			object, convertErr := port.convertRuntime(stream.ctx, key, event.Object)
			if convertErr != nil {
				change.Err = convertErr
				stream.send(change)
				return
			}
			change.Object = object
		}
		if !stream.send(change) {
			return
		}
	}
}

func (port *resourceWatchPort) convertRuntime(ctx context.Context, key resources.WatchKey, object kruntime.Object) (resources.TopicObject, error) {
	if key.Topic == resources.TopicConfigMaps {
		metadataObject, err := meta.Accessor(object)
		if err != nil {
			return nil, resourceDomain(resources.CodeFeatureUnavailable, "ConfigMap metadata watches are unavailable.", nil)
		}
		return resources.ConvertConfigMapMetadata(metadataObject), nil
	}
	unstructuredObject, ok := object.(*unstructured.Unstructured)
	if !ok {
		return nil, resourceDomain(resources.CodeClusterUnavailable, "The Kubernetes watch returned an invalid object.", nil)
	}
	if key.GVR.Resource == "cronjobs" {
		binding, err := port.binding(key.Generation)
		if err != nil {
			return nil, err
		}
		requestContext, cancel, clients, err := port.backend.unary(ctx, binding)
		if err != nil {
			return nil, err
		}
		defer cancel()
		jobs, complete := port.backend.cronJobHistory(requestContext, binding, clients.kubernetes, key.Namespace)
		return port.convertWithCronHistory(ctx, binding, key, unstructuredObject, jobs, complete)
	}
	var binding namespaces.SelectionBinding
	if port.backend.historyQueue != nil {
		binding, _ = port.binding(key.Generation)
	}
	return port.convertWithCronHistory(ctx, binding, key, unstructuredObject, nil, false)
}

func (port *resourceWatchPort) convertWithCronHistory(ctx context.Context, binding namespaces.SelectionBinding, key resources.WatchKey, object *unstructured.Unstructured, cronJobs []batchv1.Job, cronHistoryComplete bool) (resources.TopicObject, error) {
	now := port.backend.now().UTC()
	switch key.GVR.Resource {
	case "pods":
		var value corev1.Pod
		if err := kruntime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &value); err != nil {
			return nil, mapResourceError(err)
		}
		if port.backend.historyQueue != nil {
			port.backend.queuePodHistory(ctx, binding, podHistorySubject(&value), podStatusEntries(&value, now), now)
		}
		return resources.ConvertPod(&value, now), nil
	case "events":
		if key.GVR.Group == resources.HistoryEventsV1.Group {
			var value eventsv1.Event
			if err := kruntime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &value); err != nil {
				return nil, mapResourceError(err)
			}
			subject, entry := port.backend.v1PodHistoryEvent(&value, now)
			port.backend.queuePodHistory(ctx, binding, subject, []resources.PodHistoryEntry{entry}, now)
			// The shared watch manager expects its Event DTO even for the
			// private alternate-version history subscriber.
			return resources.ConvertEvent(&corev1.Event{ObjectMeta: value.ObjectMeta, InvolvedObject: value.Regarding,
				Reason: value.Reason, Message: value.Note, Type: value.Type, Count: int32(entry.Count), EventTime: value.EventTime,
				LastTimestamp: value.DeprecatedLastTimestamp, ReportingController: value.ReportingController}, port.backend.redactor), nil
		}
		var value corev1.Event
		if err := kruntime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &value); err != nil {
			return nil, mapResourceError(err)
		}
		if port.backend.historyQueue != nil {
			subject, entry := port.backend.corePodHistoryEvent(&value, now)
			port.backend.queuePodHistory(ctx, binding, subject, []resources.PodHistoryEntry{entry}, now)
		}
		return resources.ConvertEvent(&value, port.backend.redactor), nil
	case "deployments":
		var value appsv1.Deployment
		if err := kruntime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &value); err != nil {
			return nil, mapResourceError(err)
		}
		if port.backend.historyQueue != nil && key.GVR == historyDeploymentGVR {
			subject := resources.PodHistorySubject{Kind: "Deployment", Namespace: value.Namespace, Name: value.Name,
				UID: string(value.UID), Lifecycle: resources.PodHistoryLive}
			if value.DeletionTimestamp != nil {
				subject.Lifecycle = resources.PodHistoryTerminating
			}
			port.backend.queuePodHistory(ctx, binding, subject, nil, now)
		}
		return resources.ConvertDeployment(&value, now), nil
	case "statefulsets":
		var value appsv1.StatefulSet
		if err := kruntime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &value); err != nil {
			return nil, mapResourceError(err)
		}
		return resources.ConvertStatefulSet(&value, now), nil
	case "daemonsets":
		var value appsv1.DaemonSet
		if err := kruntime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &value); err != nil {
			return nil, mapResourceError(err)
		}
		return resources.ConvertDaemonSet(&value, now), nil
	case "jobs":
		var value batchv1.Job
		if err := kruntime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &value); err != nil {
			return nil, mapResourceError(err)
		}
		return resources.ConvertJob(&value, now), nil
	case "cronjobs":
		var value batchv1.CronJob
		if err := kruntime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &value); err != nil {
			return nil, mapResourceError(err)
		}
		return resources.ConvertCronJobWithHistory(&value, cronJobs, cronHistoryComplete && value.UID != "", now), nil
	case "services":
		var value corev1.Service
		if err := kruntime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &value); err != nil {
			return nil, mapResourceError(err)
		}
		return resources.ConvertService(&value), nil
	case "ingresses":
		var value networkingv1.Ingress
		if err := kruntime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &value); err != nil {
			return nil, mapResourceError(err)
		}
		return resources.ConvertIngress(&value)
	case "endpointslices":
		var value discoveryv1.EndpointSlice
		if err := kruntime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &value); err != nil {
			return nil, mapResourceError(err)
		}
		return resources.ConvertEndpointSlice(&value), nil
	case "persistentvolumeclaims":
		var value corev1.PersistentVolumeClaim
		if err := kruntime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &value); err != nil {
			return nil, mapResourceError(err)
		}
		return resources.ConvertPersistentVolumeClaim(&value, now), nil
	default:
		return nil, resourceDomain(resources.CodeValidationFailed, "The watch resource is invalid.", nil)
	}
}

func kindForGVR(gvr schema.GroupVersionResource) string {
	switch gvr.Resource {
	case "pods":
		return "Pod"
	case "events":
		return "Event"
	case "deployments":
		return "Deployment"
	case "statefulsets":
		return "StatefulSet"
	case "daemonsets":
		return "DaemonSet"
	case "jobs":
		return "Job"
	case "cronjobs":
		return "CronJob"
	case "services":
		return "Service"
	case "ingresses":
		return "Ingress"
	case "endpointslices":
		return "EndpointSlice"
	case "configmaps":
		return "ConfigMap"
	case "persistentvolumeclaims":
		return "PersistentVolumeClaim"
	default:
		return "Unknown"
	}
}

var _ resources.WatchPort = (*resourceWatchPort)(nil)
var _ resources.WatchStream = (*resourceWatchStream)(nil)
