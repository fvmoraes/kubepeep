package sqlite

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
)

func TestPodHistorySurvivesReopenAndKeepsHistoricalPodIdentity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "history.db")
	store, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if _, err := store.SQLDB().ExecContext(ctx, `INSERT INTO cluster_profiles (id, name, is_default, created_at, updated_at) VALUES (1, 'fixture', 0, 1, 1), (2, 'other', 0, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	binding := namespaces.SelectionBinding{ClusterProfileID: 1, Context: "context-a", Cluster: "cluster-a", Generation: "generation-a"}
	subject := resources.PodHistorySubject{Namespace: "default", UID: "pod-old", Name: "example"}
	repository := NewPodHistoryRepository(store)
	event := resources.PodHistoryEntry{ID: "event/event-one", Sources: resources.PodHistoryCoreEvent, OccurredAt: now, ObservedAt: now, Reason: "Scheduled", Message: "Assigned default/example to worker", Count: 1}
	if err := repository.RecordPodHistory(ctx, binding, subject, []resources.PodHistoryEntry{event}, now); err != nil {
		t.Fatal(err)
	}
	subject.ReplicaSetUID = "replica-old"
	exitCode := int32(137)
	restart := resources.PodHistoryEntry{ID: "restart/main/2", Sources: resources.PodHistoryRestart, OccurredAt: now.Add(-time.Minute), ObservedAt: now, Container: "main", Reason: "OOMKilled", Count: 2, ExitCode: &exitCode}
	event.Sources, event.Count = resources.PodHistoryEventsV1, 3
	if err := repository.RecordPodHistory(ctx, binding, subject, []resources.PodHistoryEntry{restart, event}, now); err != nil {
		t.Fatal(err)
	}
	if err := repository.RecordPodHistory(ctx, binding, subject, []resources.PodHistoryEntry{restart}, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := repository.LinkPodHistoryReplicaSet(ctx, binding, "default", "replica-old", "deployment-a"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	repository = NewPodHistoryRepository(reopened)
	binding.Generation = "generation-b"
	got, err := repository.ListPodHistory(ctx, binding, "default", "deployment-a", true, resources.PodHistoryRestart|resources.PodHistoryEventsV1, now)
	if err != nil || len(got) != 2 {
		t.Fatalf("deployment history = %#v, %v", got, err)
	}
	if got[0].Kind != "event" || got[0].PodUID != "pod-old" || got[0].Count != 3 || got[0].Message != event.Message || got[1].Kind != "restart" || got[1].ExitCode == nil || *got[1].ExitCode != exitCode || !got[1].ObservedAt.Equal(now) {
		t.Fatalf("incorrect historical event or restart: %#v", got)
	}
	for _, scenario := range []struct {
		name    string
		binding namespaces.SelectionBinding
		uid     string
		now     time.Time
		want    int
	}{
		{"current pod uid", binding, "pod-old", now, 1},
		{"new pod with reused name", binding, "pod-new", now, 0},
		{"different context", namespaces.SelectionBinding{ClusterProfileID: 1, Context: "context-b", Cluster: binding.Cluster}, "pod-old", now, 0},
		{"different cluster", namespaces.SelectionBinding{ClusterProfileID: 1, Context: binding.Context, Cluster: "cluster-b"}, "pod-old", now, 0},
		{"different profile", namespaces.SelectionBinding{ClusterProfileID: 2, Context: binding.Context, Cluster: binding.Cluster}, "pod-old", now, 0},
		{"expired", binding, "pod-old", now.Add(resources.PodHistoryRetention + time.Hour), 0},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			got, err := repository.ListPodHistory(ctx, scenario.binding, "default", scenario.uid, false, resources.PodHistoryRestart, scenario.now)
			if err != nil || len(got) != scenario.want {
				t.Fatalf("history = %#v, %v; want %d entries", got, err, scenario.want)
			}
		})
	}
}
