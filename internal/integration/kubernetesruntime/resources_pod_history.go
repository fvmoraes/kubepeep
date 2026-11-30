package kubernetesruntime

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubeclient "k8s.io/client-go/kubernetes"

	"github.com/fvmoraes/kubepeep/internal/services/authorization"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
)

func historyBindingReady(binding namespaces.SelectionBinding) bool {
	return binding.ClusterProfileID > 0 && binding.Context != "" && binding.Cluster != ""
}

func podHistorySubject(pod *corev1.Pod) resources.PodHistorySubject {
	subject := resources.PodHistorySubject{Namespace: pod.Namespace, UID: string(pod.UID), Name: pod.Name, Kind: "Pod", Lifecycle: resources.PodHistoryLive}
	if pod.DeletionTimestamp != nil {
		subject.Lifecycle = resources.PodHistoryTerminating
	}
	if owner := metav1.GetControllerOf(pod); owner != nil && owner.Kind == "ReplicaSet" {
		subject.ReplicaSetUID = string(owner.UID)
		subject.ReplicaSetName = owner.Name
	}
	return subject
}

func podHistoryRevision(replicaSet *appsv1.ReplicaSet) int64 {
	revision, err := strconv.ParseInt(replicaSet.Annotations["deployment.kubernetes.io/revision"], 10, 64)
	if err != nil || revision < 1 {
		return 0
	}
	return revision
}

func deploymentOwnerUID(replicaSet *appsv1.ReplicaSet) string {
	if owner := metav1.GetControllerOf(replicaSet); owner != nil && owner.Kind == "Deployment" {
		return string(owner.UID)
	}
	return ""
}

func (backend *ResourceBackend) resolvePodHistorySubject(ctx context.Context, binding namespaces.SelectionBinding, client kubeclient.Interface, pod *corev1.Pod) resources.PodHistorySubject {
	subject := podHistorySubject(pod)
	if backend.podHistory == nil || client == nil || subject.ReplicaSetUID == "" {
		return subject
	}
	return backend.resolvePodHistoryDeployment(ctx, binding, client, subject)
}

func (backend *ResourceBackend) resolvePodHistoryDeployment(ctx context.Context, binding namespaces.SelectionBinding, client kubeclient.Interface, subject resources.PodHistorySubject) resources.PodHistorySubject {
	capability := backend.authorizer.Check(ctx, authorization.Key{Generation: binding.Generation, Namespace: subject.Namespace, APIGroup: "apps", Resource: "replicasets", Verb: "get", ResourceName: subject.ReplicaSetName})
	if capability.Decision != authorization.DecisionAllowed {
		return subject
	}
	replicaSet, err := client.AppsV1().ReplicaSets(subject.Namespace).Get(ctx, subject.ReplicaSetName, metav1.GetOptions{})
	if err == nil && string(replicaSet.UID) == subject.ReplicaSetUID {
		subject.DeploymentUID = deploymentOwnerUID(replicaSet)
		if subject.DeploymentUID != "" {
			subject.Revision = podHistoryRevision(replicaSet)
		}
	}
	return subject
}

func (backend *ResourceBackend) linkPodHistory(ctx context.Context, binding namespaces.SelectionBinding, replicaSet *appsv1.ReplicaSet) {
	if backend.podHistory == nil || !historyBindingReady(binding) || replicaSet.Namespace == "" || replicaSet.UID == "" {
		return
	}
	if deploymentUID := deploymentOwnerUID(replicaSet); deploymentUID != "" {
		revision := podHistoryRevision(replicaSet)
		if backend.historyQueue != nil && revision > 0 {
			subject := resources.PodHistorySubject{Namespace: replicaSet.Namespace, UID: string(replicaSet.UID), Name: replicaSet.Name,
				Kind: "ReplicaSet", DeploymentUID: deploymentUID, Revision: revision}
			backend.queuePodHistory(ctx, binding, subject, nil, backend.now().UTC())
			return
		}
		if err := backend.podHistory.LinkPodHistoryReplicaSet(ctx, binding, replicaSet.Namespace, string(replicaSet.UID), deploymentUID, revision); err != nil && ctx.Err() == nil {
			slog.Warn("Could not link Pod history to its Deployment", "error", err)
		}
	}
}

func (backend *ResourceBackend) recordPodHistory(ctx context.Context, binding namespaces.SelectionBinding, subject resources.PodHistorySubject, entries []resources.PodHistoryEntry, now time.Time) {
	if backend.podHistory == nil || !historyBindingReady(binding) || subject.Namespace == "" || subject.UID == "" || subject.Name == "" ||
		(len(entries) == 0 && subject.Lifecycle == "" && subject.Revision == 0) {
		return
	}
	if err := backend.podHistory.RecordPodHistory(ctx, binding, subject, entries, now); err != nil && ctx.Err() == nil {
		slog.Warn("Could not retain Pod history", "error", err)
	}
}

func (backend *ResourceBackend) recordPodHistoryBatch(ctx context.Context, binding namespaces.SelectionBinding, observations []resources.PodHistoryObservation, now time.Time) {
	if backend.podHistory == nil || !historyBindingReady(binding) || len(observations) == 0 {
		return
	}
	if err := backend.podHistory.RecordPodHistoryBatch(ctx, binding, observations, now); err != nil && ctx.Err() == nil {
		slog.Warn("Could not retain Pod history", "error", err)
	}
}

func (backend *ResourceBackend) readPodHistory(ctx context.Context, binding namespaces.SelectionBinding, namespace, uid string, deployment bool, now time.Time) []resources.PodHistoryEntry {
	if backend.podHistory == nil || !historyBindingReady(binding) || namespace == "" || uid == "" {
		return nil
	}
	page, err := backend.readPodHistoryPage(ctx, binding, namespace, uid, "", deployment, now)
	if err != nil && ctx.Err() == nil {
		slog.Warn("Could not read retained Pod history", "error", err)
	}
	return page.Items
}

func (backend *ResourceBackend) readPodHistoryPage(ctx context.Context, binding namespaces.SelectionBinding, namespace, uid, cursor string, deployment bool, now time.Time) (resources.PodHistoryPage, error) {
	query := resources.PodHistoryQuery{Namespace: namespace, UID: uid, Cursor: cursor, Deployment: deployment}
	query.IncludeRelated = deployment && backend.canListNamespace(ctx, binding, namespace, "", "pods") &&
		backend.canListNamespace(ctx, binding, namespace, "apps", "replicasets")
	if !deployment || query.IncludeRelated {
		query.Sources |= resources.PodHistoryRestart
	}
	if backend.canListNamespace(ctx, binding, namespace, "", "events") {
		query.Sources |= resources.PodHistoryCoreEvent
	}
	if backend.canListNamespace(ctx, binding, namespace, "events.k8s.io", "events") {
		query.Sources |= resources.PodHistoryEventsV1
	}
	return backend.podHistory.ReadPodHistoryPage(ctx, binding, query, now)
}

// ReadResourceHistory verifies the current object with a named Kubernetes GET.
// A stale detail panel cannot read history for another instance with that name.
func (backend *ResourceBackend) ReadResourceHistory(ctx context.Context, binding namespaces.SelectionBinding, scope namespaces.ScopeResolution, collection, namespace, name, expectedUID, cursor string) (resources.PodHistoryPage, error) {
	page := resources.PodHistoryPage{Items: []resources.PodHistoryEntry{}}
	if namespace == "" || name == "" || expectedUID == "" || !historyBindingReady(binding) || binding.Generation == "" {
		return page, resourceDomain(resources.CodeValidationFailed, "The history resource identity is incomplete.", nil)
	}
	if !scope.PreferGlobal && !slices.Contains(scope.Namespaces, namespace) {
		return page, resourceDomain(resources.CodeForbidden, "The Kubernetes resource is outside the active namespace scope.", nil)
	}
	deployment := collection == "deployments"
	origin := resources.Origin{Namespace: namespace, Version: "v1", Resource: collection}
	if deployment {
		origin.APIGroup = "apps"
	} else if collection != "pods" {
		return page, resourceDomain(resources.CodeValidationFailed, "The history resource kind is invalid.", nil)
	}
	if err := backend.authorizeGet(ctx, binding, origin, name); err != nil {
		return page, err
	}
	requestContext, cancel, clients, err := backend.unary(ctx, binding)
	if err != nil {
		return page, err
	}
	defer cancel()
	var object metav1.Object
	if deployment {
		object, err = clients.kubernetes.AppsV1().Deployments(namespace).Get(requestContext, name, metav1.GetOptions{})
	} else {
		object, err = clients.kubernetes.CoreV1().Pods(namespace).Get(requestContext, name, metav1.GetOptions{})
	}
	if err != nil {
		mapped := mapResourceError(err)
		backend.recoverReadAuthentication(binding, mapped)
		return page, mapped
	}
	if string(object.GetUID()) != expectedUID {
		return page, resourceDomain(resources.CodeNotFound, "The Kubernetes resource instance has changed.", nil)
	}
	if backend.podHistory == nil {
		return page, nil
	}
	return backend.readPodHistoryPage(requestContext, binding, namespace, expectedUID, cursor, deployment, backend.now().UTC())
}

func podStatusEntries(pod *corev1.Pod, now time.Time) []resources.PodHistoryEntry {
	entries := make([]resources.PodHistoryEntry, 0, 4)
	addStatus := func(reason string, timestamp time.Time) {
		entries = append(entries, resources.PodHistoryEntry{ID: "status/" + reason, Sources: resources.PodHistoryRestart, Reason: reason, OccurredAt: timestamp.UTC(), ObservedAt: now})
	}
	if !pod.CreationTimestamp.IsZero() {
		addStatus("PodCreated", pod.CreationTimestamp.Time)
	}
	if pod.Status.StartTime != nil && !pod.Status.StartTime.IsZero() {
		addStatus("PodStarted", pod.Status.StartTime.Time)
	}
	if pod.DeletionTimestamp != nil && !pod.DeletionTimestamp.IsZero() {
		// The deletion deadline may be in the future during graceful shutdown.
		addStatus("PodTerminating", now)
	}
	if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
		addStatus("Pod"+string(pod.Status.Phase), now)
	}
	for _, group := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses, pod.Status.EphemeralContainerStatuses} {
		for _, container := range group {
			if container.RestartCount > 0 {
				terminated := container.LastTerminationState.Terminated
				entry := containerHistoryEntry(container, "ContainerRestarted", terminated, now)
				entry.ID = "restart/" + container.Name + "/" + strconv.FormatInt(int64(container.RestartCount), 10)
				if terminated != nil && !terminated.FinishedAt.IsZero() {
					entry.ID += "/" + terminated.FinishedAt.UTC().Format(time.RFC3339Nano)
				}
				entry.EpisodeKey = containerEpisodeKey(terminated, entry.ID)
				entries = append(entries, entry)
			}
			if terminated := container.State.Terminated; terminated != nil && !terminated.FinishedAt.IsZero() {
				entry := containerHistoryEntry(container, "ContainerTerminated", terminated, now)
				entry.ID = "status/terminated/" + container.Name + "/" + terminated.FinishedAt.UTC().Format(time.RFC3339Nano)
				entry.EpisodeKey = containerEpisodeKey(terminated, entry.ID)
				entries = append(entries, entry)
			}
		}
	}
	return entries
}

func containerEpisodeKey(terminated *corev1.ContainerStateTerminated, fallback string) string {
	if terminated != nil && !terminated.FinishedAt.IsZero() {
		return strconv.FormatInt(terminated.FinishedAt.UnixMilli(), 10)
	}
	return fallback
}

func containerHistoryEntry(container corev1.ContainerStatus, reason string, terminated *corev1.ContainerStateTerminated, now time.Time) resources.PodHistoryEntry {
	entry := resources.PodHistoryEntry{Sources: resources.PodHistoryRestart, Container: container.Name, Reason: reason, OccurredAt: now, ObservedAt: now, Count: int64(container.RestartCount)}
	if terminated != nil {
		entry.ExitCode = &terminated.ExitCode
		if safe := historyReason(terminated.Reason); safe != "" {
			entry.Reason = safe
		}
		if !terminated.FinishedAt.IsZero() {
			entry.OccurredAt = terminated.FinishedAt.UTC()
		}
	}
	return entry
}

func (backend *ResourceBackend) corePodHistoryEvent(event *corev1.Event, now time.Time) (resources.PodHistorySubject, resources.PodHistoryEntry) {
	timestamp := event.LastTimestamp.Time
	switch {
	case event.Series != nil && !event.Series.LastObservedTime.IsZero():
		timestamp = event.Series.LastObservedTime.Time
	case !timestamp.IsZero():
	case !event.EventTime.IsZero():
		timestamp = event.EventTime.Time
	case !event.FirstTimestamp.IsZero():
		timestamp = event.FirstTimestamp.Time
	case !event.CreationTimestamp.IsZero():
		timestamp = event.CreationTimestamp.Time
	}
	count := int64(event.Count)
	if event.Series != nil {
		count = max(count, int64(event.Series.Count))
	}
	subject, entry := podHistoryEvent(event.Namespace, string(event.UID), event.InvolvedObject, timestamp, now, event.Reason, event.Type, count, resources.PodHistoryCoreEvent)
	if entry.ID != "" && backend.redactor != nil {
		entry.Message = resources.EventMessage(event.Message, backend.redactor)
	}
	return subject, entry
}

func (backend *ResourceBackend) v1PodHistoryEvent(event *eventsv1.Event, now time.Time) (resources.PodHistorySubject, resources.PodHistoryEntry) {
	timestamp := event.EventTime.Time
	count := int64(event.DeprecatedCount)
	if event.Series != nil {
		count = max(count, int64(event.Series.Count))
		if !event.Series.LastObservedTime.IsZero() {
			timestamp = event.Series.LastObservedTime.Time
		}
	}
	if timestamp.IsZero() {
		timestamp = event.DeprecatedLastTimestamp.Time
	}
	if timestamp.IsZero() {
		timestamp = event.CreationTimestamp.Time
	}
	subject, entry := podHistoryEvent(event.Namespace, string(event.UID), event.Regarding, timestamp, now, event.Reason, event.Type, count, resources.PodHistoryEventsV1)
	if entry.ID != "" && backend.redactor != nil {
		entry.Message = resources.EventMessage(event.Note, backend.redactor)
	}
	return subject, entry
}

func podHistoryEvent(namespace, eventUID string, object corev1.ObjectReference, timestamp, now time.Time, reason, eventType string, count int64, source int) (resources.PodHistorySubject, resources.PodHistoryEntry) {
	pod := object.Kind == "Pod" && !strings.Contains(object.APIVersion, "/")
	deployment := object.Kind == "Deployment" && strings.HasPrefix(object.APIVersion, "apps/")
	if (!pod && !deployment) || object.Namespace != namespace || namespace == "" || object.UID == "" || object.Name == "" || eventUID == "" {
		return resources.PodHistorySubject{}, resources.PodHistoryEntry{}
	}
	if timestamp.IsZero() {
		timestamp = now
	}
	if eventType != corev1.EventTypeNormal && eventType != corev1.EventTypeWarning {
		eventType = "Unknown"
	}
	subject := resources.PodHistorySubject{Namespace: namespace, UID: string(object.UID), Name: object.Name, Kind: object.Kind}
	entry := resources.PodHistoryEntry{ID: "event/" + eventUID, Sources: source, OccurredAt: timestamp.UTC(), ObservedAt: now, Reason: historyReason(reason), EventType: eventType, Count: max(1, count)}
	return subject, entry
}

// Free-form event and termination messages can contain workload values. Retain
// only the Kubernetes reason token alongside source, time, count and exit code.
func historyReason(reason string) string {
	if len(reason) > 100 || strings.ContainsFunc(reason, func(ch rune) bool {
		return !(ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '_' || ch == '-')
	}) {
		return ""
	}
	return reason
}
