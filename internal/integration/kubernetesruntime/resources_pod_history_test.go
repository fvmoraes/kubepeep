package kubernetesruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	kubeadapter "github.com/fvmoraes/kubepeep/internal/adapters/kubernetes"
	"github.com/fvmoraes/kubepeep/internal/adapters/sqlite"
	"github.com/fvmoraes/kubepeep/internal/services/authorization"
	"github.com/fvmoraes/kubepeep/internal/services/contexts"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func TestPodHistoryCapturesPreviousTerminationAndObservedLifecycle(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	started, deleted, finished := metav1.NewTime(now.Add(-10*time.Minute)), metav1.NewTime(now.Add(time.Minute)), metav1.NewTime(now.Add(-time.Minute))
	pod := corev1.Pod{ObjectMeta: metav1.ObjectMeta{CreationTimestamp: started, DeletionTimestamp: &deleted}, Status: corev1.PodStatus{
		StartTime: &started,
		ContainerStatuses: []corev1.ContainerStatus{{Name: "main", RestartCount: 2, LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			FinishedAt: finished, ExitCode: 137, Reason: "OOMKilled", Message: "raw termination text",
		}}}},
	}}
	entries := podStatusEntries(&pod, now)
	if len(entries) != 4 || entries[0].Reason != "PodCreated" || entries[1].Reason != "PodStarted" || entries[2].Reason != "PodTerminating" || !entries[2].OccurredAt.Equal(now) {
		t.Fatalf("lifecycle entries = %#v", entries)
	}
	last := entries[3]
	if last.Container != "main" || last.Count != 2 || last.Reason != "OOMKilled" || !last.OccurredAt.Equal(finished.Time) || last.ExitCode == nil || *last.ExitCode != 137 {
		t.Fatalf("restart = %#v", last)
	}
	serialized, err := json.Marshal(entries)
	if err != nil || strings.Contains(string(serialized), "raw termination text") {
		t.Fatalf("history serialized raw termination text: %s, %v", serialized, err)
	}
}

func TestPodHistoryDrainsOnShutdownAndUsesTheAuthorizedEventVersion(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store, binding := newHistoryBackendTestStore(t)
	now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	backend := &ResourceBackend{now: func() time.Time { return now }, podHistory: sqlite.NewPodHistoryRepository(store),
		authorizer: &selectiveResourceAuthorization{denied: map[string]authorization.Decision{"/events/list": authorization.DecisionDenied}}}
	scope := namespaces.ScopeResolution{ScopeName: "scope", Namespaces: []string{"allowed"}}
	origins, recheck := backend.historyEventOrigins(ctx, binding, scope)
	if len(origins) != 1 || origins[0].gvr != resources.HistoryEventsV1 || origins[0].namespace != "allowed" || !recheck(ctx) {
		t.Fatalf("selected watch targets = %#v", origins)
	}
	backend.StartPodHistory(ctx, func() (namespaces.SelectionBinding, namespaces.ScopeResolution) { return binding, scope })
	subject := resources.PodHistorySubject{Namespace: "allowed", Name: "job", UID: "pod-uid", Lifecycle: resources.PodHistoryDeleted}
	entry := resources.PodHistoryEntry{ID: "status/PodDeleted", Reason: "PodDeleted", Sources: resources.PodHistoryRestart, OccurredAt: now, ObservedAt: now}
	backend.queuePodHistory(ctx, binding, subject, []resources.PodHistoryEntry{entry}, now)
	cancel()
	backend.stopHistory()
	// Closing history should reject new work without panicking, even if an HTTP
	// list or UI watch survives longer than the archive subscription.
	backend.queuePodHistory(t.Context(), binding, subject, []resources.PodHistoryEntry{entry}, now)
	got, err := backend.podHistory.ListPodHistory(t.Context(), binding, "allowed", subject.UID, false, resources.PodHistoryRestart, now)
	if err != nil || len(got) != 1 || got[0].Reason != "PodDeleted" {
		t.Fatalf("shutdown lost a queued observation: %+v, %v", got, err)
	}
}

func TestPodHistoryUsesAuthorizedPodNamespacesFromMixedScope(t *testing.T) {
	t.Parallel()
	backend := &ResourceBackend{authorizer: historyAuthorization(func(key authorization.Key) authorization.Decision {
		if key.Namespace == "available" {
			return authorization.DecisionAllowed
		}
		if key.Namespace == "disconnected" {
			return authorization.DecisionUnknown
		}
		return authorization.DecisionDenied
	})}
	binding := namespaces.SelectionBinding{Generation: "gen"}
	scope := namespaces.ScopeResolution{ScopeName: "scope", Namespaces: []string{"available", "denied", "disconnected"}}
	origins, reauthorize := backend.historyPodOrigins(t.Context(), binding, scope)
	if len(origins) != 1 || origins[0].namespace != "available" || !reauthorize(t.Context()) {
		t.Fatalf("background Pods watch selected incorrect authorized targets: %+v", origins)
	}
}

type historyAuthorization func(key authorization.Key) authorization.Decision

func (check historyAuthorization) Check(_ context.Context, key authorization.Key) authorization.Capability {
	return authorization.Capability{Decision: check(key)}
}

func TestPodHistoryDeploymentWatchChecksOnlyItsExactGrants(t *testing.T) {
	t.Parallel()
	backend := &ResourceBackend{authorizer: historyAuthorization(func(key authorization.Key) authorization.Decision {
		if key.APIGroup != "apps" || key.Resource != "deployments" || (key.Verb != "list" && key.Verb != "watch") {
			t.Errorf("history checked an unrelated workload grant: %+v", key)
		}
		if key.Namespace == "available" || (key.Namespace == "list-only" && key.Verb == "list") {
			return authorization.DecisionAllowed
		}
		return authorization.DecisionDenied
	})}
	binding := namespaces.SelectionBinding{Generation: "gen"}
	scope := namespaces.ScopeResolution{ScopeName: "scope", Namespaces: []string{"available", "list-only", "denied"}}
	origins, reauthorize := backend.historyDeploymentOrigins(t.Context(), binding, scope)
	if len(origins) != 1 || origins[0].namespace != "available" || origins[0].gvr != historyDeploymentGVR || !reauthorize(t.Context()) {
		t.Fatalf("Deployment watch targeted unauthorized resources: %+v", origins)
	}
}

func TestPodHistoryDeploymentReconciliationRequiresCompleteUnfilteredVisibility(t *testing.T) {
	for _, fixture := range []struct {
		name      string
		selector  string
		secondErr error
		want      bool
	}{
		{name: "complete", want: true},
		{name: "filtered", selector: "app=one"},
		{name: "permission denied mid-list", secondErr: apierrors.NewForbidden(historyDeploymentGVR.GroupResource(), "", errors.New("denied"))},
		{name: "disconnected mid-list", secondErr: apierrors.NewServiceUnavailable("disconnected")},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			binding := namespaces.SelectionBinding{ClusterProfileID: 1, Context: "ctx", Cluster: "cluster", Generation: "gen"}
			scope := namespaces.ScopeResolution{ScopeName: "scope", Namespaces: []string{"default"}}
			backend := &ResourceBackend{now: time.Now, historyQueue: make(chan podHistoryWrite, 8),
				historySelection: func() (namespaces.SelectionBinding, namespaces.ScopeResolution) { return binding, scope }}
			port := &resourceWatchPort{backend: backend}
			client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{historyDeploymentGVR: "DeploymentList"})
			page := 0
			client.PrependReactor("list", "deployments", func(ktesting.Action) (bool, kruntime.Object, error) {
				page++
				if page == 2 && fixture.secondErr != nil {
					return true, nil, fixture.secondErr
				}
				list := &unstructured.UnstructuredList{}
				list.SetAPIVersion("apps/v1")
				list.SetKind("DeploymentList")
				list.SetResourceVersion("10")
				if page == 1 {
					list.Items = []unstructured.Unstructured{*historyDeploymentObject()}
					list.SetContinue("page-two")
				}
				return true, list, nil
			})
			_, err := port.listWithClients(t.Context(), binding, resourceClientSet{dynamic: client}, resources.WatchKey{
				Generation: binding.Generation, Namespace: "default", Topic: resources.TopicWorkloads, GVR: historyDeploymentGVR, Selector: fixture.selector,
			}, nil)
			if (err != nil) != (fixture.secondErr != nil) {
				t.Fatalf("unexpected list failure: %v", err)
			}
			for _, action := range client.Actions() {
				if action.GetVerb() != "list" || action.GetResource() != historyDeploymentGVR {
					t.Fatalf("reconciliation issued an unexpected Kubernetes action: %+v", action)
				}
			}
			var snapshots []*resources.PodHistorySnapshot
			for len(backend.historyQueue) > 0 {
				if observation := <-backend.historyQueue; observation.snapshot != nil {
					snapshots = append(snapshots, observation.snapshot)
				}
			}
			if (len(snapshots) == 1) != fixture.want {
				t.Fatalf("received %d authoritative Deployment snapshots", len(snapshots))
			}
			if fixture.want && (snapshots[0].Kind != "Deployment" || len(snapshots[0].UIDs) != 1 || snapshots[0].UIDs[0] != "deployment-uid") {
				t.Fatalf("incorrect authoritative snapshot: %+v", snapshots[0])
			}
		})
	}
}

func TestPodHistoryDeploymentRetirementOnlyReadsKubernetes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store, binding := newHistoryBackendTestStore(t)
	retired := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	requests := make(chan string, 16)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/apis/apps/v1/namespaces/default/deployments" {
			t.Errorf("unexpected Kubernetes request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("watch") == "true" {
			requests <- "watch"
			viewJSON(w, map[string]any{"type": "DELETED", "object": historyDeploymentObject()})
			return
		}
		requests <- "list"
		list := &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*historyDeploymentObject()}}
		list.SetAPIVersion("apps/v1")
		list.SetKind("DeploymentList")
		list.SetResourceVersion("10")
		viewJSON(w, list)
	}))
	t.Cleanup(server.Close)
	path := filepath.Join(t.TempDir(), "kubeconfig")
	config := fmt.Sprintf("apiVersion: v1\nkind: Config\ncurrent-context: context\nclusters:\n- name: cluster\n  cluster:\n    server: %s\ncontexts:\n- name: context\n  context:\n    cluster: cluster\n    user: test\nusers:\n- name: test\n  user: {}\n", server.URL)
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	factory, err := kubeadapter.NewClientFactory(kubeadapter.FactoryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := New(ctx, kubeadapter.NewLoader(kubeadapter.LoaderOptions{}), factory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close() })
	resolved, err := runtime.Resolve(ctx, contexts.SourceRequest{ExplicitPath: &path, FirstReconcile: true})
	if err != nil || !runtime.beginActivation(resolved.(*candidate), binding) {
		t.Fatalf("could not configure the isolated runtime: %v", err)
	}
	repository := sqlite.NewPodHistoryRepository(store)
	backend := &ResourceBackend{runtime: runtime, clients: runtimeResourceClientProvider{runtime}, now: func() time.Time { return retired },
		podHistory: repository, historyQueue: make(chan podHistoryWrite, 8),
		watchBindings: map[string]namespaces.SelectionBinding{binding.Generation: binding},
		historySelection: func() (namespaces.SelectionBinding, namespaces.ScopeResolution) {
			return binding, namespaces.ScopeResolution{Namespaces: []string{"default"}}
		}}
	port := &resourceWatchPort{backend: backend}
	key := resources.WatchKey{Generation: binding.Generation, Namespace: "default", Topic: resources.TopicWorkloads, GVR: historyDeploymentGVR}
	snapshot, err := port.List(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := port.Watch(ctx, key, snapshot.ResourceVersion, 2, false)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Stop()
	changes := 0
	for change := range stream.ResultChan() {
		changes++
		if change.Err != nil || change.Deleted == nil || change.Deleted.UID != "deployment-uid" {
			t.Fatalf("unexpected Deployment watch change: %+v", change)
		}
	}
	if changes != 1 || len(requests) != 2 || <-requests != "list" || <-requests != "watch" {
		t.Fatalf("unexpected list/watch sequence, changes=%d", changes)
	}
	oldPod := resources.PodHistorySubject{Namespace: "default", Name: "old", UID: "old-pod", DeploymentUID: "deployment-uid", Revision: 1,
		Lifecycle: resources.PodHistoryDeleted}
	status := resources.PodHistoryEntry{ID: "status/PodDeleted", Sources: resources.PodHistoryRestart, OccurredAt: retired, ObservedAt: retired}
	if err := repository.RecordPodHistory(ctx, binding, oldPod, []resources.PodHistoryEntry{status}, retired); err != nil {
		t.Fatal(err)
	}
	for len(backend.historyQueue) > 0 {
		observation := <-backend.historyQueue
		if observation.snapshot != nil {
			if err := repository.ReconcilePodHistory(ctx, binding, *observation.snapshot); err != nil {
				t.Fatal(err)
			}
		} else if err := repository.RecordPodHistory(ctx, binding, observation.subject, observation.entries, observation.now); err != nil {
			t.Fatal(err)
		}
	}
	now := retired.Add(31 * 24 * time.Hour)
	for range 2 {
		if err := backend.podHistory.RecyclePodHistory(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := repository.ListPodHistory(ctx, binding, "default", oldPod.UID, false, resources.PodHistoryRestart, now)
	if err != nil || len(entries) != 0 || len(requests) != 0 {
		t.Fatalf("local recycling retained %d obsolete entries and made %d Kubernetes requests: %v", len(entries), len(requests), err)
	}
}

func historyDeploymentObject() *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"namespace": "default", "name": "app", "uid": "deployment-uid", "resourceVersion": "9"},
	}}
}

func TestReadResourceHistoryValidatesUIDScopeAndCurrentPermissions(t *testing.T) {
	t.Parallel()
	store, binding := newHistoryBackendTestStore(t)
	ctx := t.Context()
	now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	client := kubefake.NewSimpleClientset(&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "allowed", Name: "app", UID: "current-deployment"}})
	authorizer := &selectiveResourceAuthorization{denied: map[string]authorization.Decision{"/pods/list": authorization.DecisionDenied, "/events/list": authorization.DecisionDenied}}
	repository := sqlite.NewPodHistoryRepository(store)
	backend := &ResourceBackend{now: func() time.Time { return now }, podHistory: repository, authorizer: authorizer,
		clients: fixedResourceClientProvider{set: resourceClientSet{kubernetes: client}}}
	for _, subject := range []resources.PodHistorySubject{
		{Kind: "Deployment", Namespace: "allowed", Name: "app", UID: "current-deployment"},
		{Kind: "Deployment", Namespace: "allowed", Name: "app", UID: "old-deployment"},
		{Kind: "Pod", Namespace: "allowed", Name: "app-pod", UID: "pod-uid", DeploymentUID: "current-deployment"},
	} {
		for _, source := range []int{resources.PodHistoryEventsV1, resources.PodHistoryCoreEvent} {
			entry := resources.PodHistoryEntry{ID: subject.UID, Sources: source, Reason: "Created", OccurredAt: now, ObservedAt: now}
			if source == resources.PodHistoryCoreEvent {
				entry.ID += "-core"
			}
			if err := repository.RecordPodHistory(ctx, binding, subject, []resources.PodHistoryEntry{entry}, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	scope := namespaces.ScopeResolution{ScopeName: "scope", Namespaces: []string{"allowed"}}
	page, err := backend.ReadResourceHistory(ctx, binding, scope, "deployments", "allowed", "app", "current-deployment", "")
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != "current-deployment" || page.Items[0].ObjectKind != "Deployment" {
		t.Fatalf("visible history must contain only authorized direct Deployment Events: %+v, %v", page, err)
	}
	if _, err := backend.ReadResourceHistory(ctx, binding, scope, "deployments", "allowed", "app", "old-deployment", ""); resources.ErrorCodeOf(err) != resources.CodeNotFound {
		t.Fatalf("history followed a replaced UID: %v", err)
	}
	if _, err := backend.ReadResourceHistory(ctx, binding, scope, "deployments", "outside", "app", "current-deployment", ""); resources.ErrorCodeOf(err) != resources.CodeForbidden {
		t.Fatalf("history escaped the active namespace scope: %v", err)
	}
}

func newHistoryBackendTestStore(t *testing.T) (*sqlite.Store, namespaces.SelectionBinding) {
	t.Helper()
	store, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := store.SQLDB().ExecContext(t.Context(), `INSERT INTO cluster_profiles (id, name, is_default, created_at, updated_at)
		VALUES (1, 'fixture', 0, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	return store, namespaces.SelectionBinding{ClusterProfileID: 1, Context: "context", Cluster: "cluster", Generation: "gen"}
}

func TestPodHistoryEventUsesRedactionAndCurrentScope(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	binding := namespaces.SelectionBinding{ClusterProfileID: 1, Context: "context-a", Cluster: "cluster-a", Generation: "generation-a"}
	backend := &ResourceBackend{
		redactor: resources.TextRedactorFunc(func(value string) string { return strings.ReplaceAll(value, "fixture-sensitive-data", "[REDACTED]") }),
		historySelection: func() (namespaces.SelectionBinding, namespaces.ScopeResolution) {
			return binding, namespaces.ScopeResolution{Namespaces: []string{"allowed"}}
		},
		historyQueue: make(chan podHistoryWrite, 2),
	}
	event := corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Namespace: "allowed", UID: "event-one"},
		InvolvedObject: corev1.ObjectReference{Namespace: "allowed", Kind: "Pod", APIVersion: "v1", Name: "pod", UID: "pod-one"},
		Reason:         "Created", Type: corev1.EventTypeNormal, Count: 2, Message: "Created fixture-sensitive-data",
	}
	subject, record := backend.corePodHistoryEvent(&event, now)
	if subject.UID != "pod-one" || record.ID != "event/event-one" || record.Message != "Created [REDACTED]" || record.Sources != resources.PodHistoryCoreEvent {
		t.Fatalf("subject = %#v; history event = %#v", subject, record)
	}
	backend.queuePodHistory(ctx, binding, subject, []resources.PodHistoryEntry{record}, now)
	subject.Namespace = "restricted"
	backend.queuePodHistory(ctx, binding, subject, []resources.PodHistoryEntry{record}, now)
	if len(backend.historyQueue) != 1 {
		t.Fatalf("observations outside the current namespace scope entered history: %d", len(backend.historyQueue))
	}
}
