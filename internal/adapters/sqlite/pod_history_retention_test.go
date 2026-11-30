package sqlite

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fvmoraes/kubepeep/internal/migrations"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
)

func TestPodHistoryMigrationKeepsLegacyRecordsAndUnknownLifecycle(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "history.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dataSourceName(path, false))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := &Store{db: db, path: path}
	all, err := migrations.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ApplyMigrations(ctx, all[:8]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO cluster_profiles (id, name, is_default, created_at, updated_at) VALUES (1, 'fixture', 0, 1, 1);
		INSERT INTO pod_history_subjects VALUES (1, 'context', 'cluster', 'default', 'pod-uid', 'pod', 'rs-uid', 'deployment-uid');
		INSERT INTO pod_history VALUES (1, 'context', 'cluster', 'default', 'pod-uid', 'restart/main/1', 1, 10, 11, 'main', 'OOMKilled', '', '', 1, 137);
	`); err != nil {
		t.Fatal(err)
	}
	if err := store.ApplyMigrations(ctx, all); err != nil {
		t.Fatal(err)
	}
	var kind, lifecycle string
	var revision, seen, deleted int64
	if err := db.QueryRowContext(ctx, `SELECT object_kind, lifecycle, deployment_revision, last_seen_at, deleted_at FROM pod_history_subjects WHERE pod_uid = 'pod-uid'`).
		Scan(&kind, &lifecycle, &revision, &seen, &deleted); err != nil || kind != "Pod" || lifecycle != "" || revision != 0 || seen != 0 || deleted != 0 {
		t.Fatalf("migration inferred legacy subject state: %q %q %d %d %d, %v", kind, lifecycle, revision, seen, deleted, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT object_kind, lifecycle, deleted_at FROM pod_history_subjects WHERE pod_uid = 'deployment-uid'`).
		Scan(&kind, &lifecycle, &deleted); err != nil || kind != "Deployment" || lifecycle != "" || deleted != 0 {
		t.Fatalf("migration inferred legacy Deployment retirement: %q %q %d, %v", kind, lifecycle, deleted, err)
	}
	var episode string
	var first int64
	if err := db.QueryRowContext(ctx, `SELECT episode_key, first_occurred_at FROM pod_history`).Scan(&episode, &first); err != nil || episode != "10" || first != 10 {
		t.Fatalf("legacy restart episode = %q %d, %v", episode, first, err)
	}
	repository := NewPodHistoryRepository(store)
	plan, err := repository.PlanPodHistoryRecycling(ctx, time.Now())
	if err != nil || plan != (PodHistoryRecyclePlan{}) {
		t.Fatalf("migration made unidentified data eligible for recycling: %+v, %v", plan, err)
	}
}

func TestPodHistoryRetiresOwnersOnlyAfterAuthoritativeEvidence(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	_, repository, binding := historyFixture(t)
	now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	old := now.Add(-45 * 24 * time.Hour)
	retired := now.Add(-35 * 24 * time.Hour)
	recent := now.Add(-5 * 24 * time.Hour)
	for _, fixture := range []struct {
		uid, owner, namespace string
		state                 resources.PodHistoryLifecycle
		seen                  time.Time
	}{
		{"expired", "retired-owner", "default", resources.PodHistoryDeleted, old},
		{"young", "retired-owner", "default", resources.PodHistoryDeleted, recent},
		{"active", "retired-owner", "default", resources.PodHistoryLive, old},
		{"terminating", "retired-owner", "default", resources.PodHistoryTerminating, old},
		{"unknown-pod", "retired-owner", "default", "", old},
		{"live-owner-pod", "active-owner", "default", resources.PodHistoryDeleted, old},
		{"unknown-owner-pod", "unknown-owner", "restricted", resources.PodHistoryDeleted, old},
		{"deleted-owner-pod", "deleted-owner", "default", resources.PodHistoryDeleted, old},
	} {
		subject := resources.PodHistorySubject{Namespace: fixture.namespace, Name: fixture.uid, UID: fixture.uid,
			DeploymentUID: fixture.owner, Revision: 1, Lifecycle: fixture.state}
		entry := resources.PodHistoryEntry{ID: "restart/web/1", Sources: resources.PodHistoryRestart, EpisodeKey: "episode",
			Container: "web", OccurredAt: fixture.seen, ObservedAt: fixture.seen}
		if err := repository.RecordPodHistory(ctx, binding, subject, []resources.PodHistoryEntry{entry}, fixture.seen); err != nil {
			t.Fatal(err)
		}
	}
	for _, owner := range []resources.PodHistorySubject{
		{Kind: "Deployment", Name: "application", Namespace: "default", UID: "active-owner", Lifecycle: resources.PodHistoryLive},
		{Kind: "Deployment", Name: "application", Namespace: "default", UID: "deleted-owner", Lifecycle: resources.PodHistoryDeleted},
	} {
		if err := repository.RecordPodHistory(ctx, binding, owner, nil, retired); err != nil {
			t.Fatal(err)
		}
	}
	duringSnapshot := retired.Add(10 * time.Second)
	if err := repository.RecordPodHistory(ctx, binding, resources.PodHistorySubject{
		Kind: "Deployment", Name: "late", Namespace: "default", UID: "late-owner",
	}, []resources.PodHistoryEntry{{ID: "event/new-owner", Sources: resources.PodHistoryEventsV1, OccurredAt: duringSnapshot, ObservedAt: duringSnapshot}}, duringSnapshot); err != nil {
		t.Fatal(err)
	}
	if err := repository.ReconcilePodHistory(ctx, binding, resources.PodHistorySnapshot{Kind: "Deployment", Namespaces: []string{"default"},
		UIDs: []string{"active-owner"}, StartedAt: retired, ObservedAt: retired.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	var lateLifecycle string
	if err := repository.db.QueryRowContext(ctx, `SELECT lifecycle FROM pod_history_subjects WHERE pod_uid = 'late-owner'`).Scan(&lateLifecycle); err != nil || lateLifecycle != "" {
		t.Fatalf("owner first observed during a snapshot was retired: %s, %v", lateLifecycle, err)
	}
	recentDeploymentEvent := resources.PodHistoryEntry{ID: "event/new", Sources: resources.PodHistoryEventsV1, OccurredAt: recent, ObservedAt: recent}
	if err := repository.RecordPodHistory(ctx, binding, resources.PodHistorySubject{
		Kind: "Deployment", Name: "application", Namespace: "default", UID: "retired-owner",
	}, []resources.PodHistoryEntry{recentDeploymentEvent}, recent); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := repository.RecyclePodHistory(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	for uid, want := range map[string]int{"expired": 0, "deleted-owner-pod": 0, "young": 1, "active": 1, "terminating": 1, "unknown-pod": 1, "live-owner-pod": 1, "unknown-owner-pod": 1} {
		namespace := "default"
		if uid == "unknown-owner-pod" {
			namespace = "restricted"
		}
		got, err := repository.ListPodHistory(ctx, binding, namespace, uid, false, resources.PodHistoryRestart, now)
		if err != nil || len(got) != want {
			t.Errorf("%s retained %d entries, want %d: %v", uid, len(got), want, err)
		}
	}
	direct, err := repository.ListPodHistory(ctx, binding, "default", "retired-owner", true, resources.PodHistoryEventsV1, now)
	if err != nil || len(direct) != 1 || direct[0].ID != recentDeploymentEvent.ID || direct[0].PodName != "application" {
		t.Fatalf("retirement changed direct Events or their owner name: %+v, %v", direct, err)
	}
	var owners int
	if err := repository.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pod_history_subjects WHERE pod_uid = 'deleted-owner'`).Scan(&owners); err != nil || owners != 0 {
		t.Fatalf("empty retired owner remains: %d, %v", owners, err)
	}
}

func TestPodHistoryRetainsActualRevisionsWhenReplicaSetIsReused(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	_, repository, binding := historyFixture(t)
	now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	old := now.Add(-72 * time.Hour)
	const namespace, deployment, replicaSet = "default", "deployment-uid", "reused-rs"
	for _, revision := range []int64{3, 5, 8} {
		if err := repository.LinkPodHistoryReplicaSet(ctx, binding, namespace, replicaSet, deployment, revision); err != nil {
			t.Fatal(err)
		}
	}
	for revision, uid := range map[int64]string{2: "old-pod", 3: "retained-pod"} {
		subject := resources.PodHistorySubject{Namespace: namespace, Name: "pod", UID: uid, ReplicaSetUID: replicaSet,
			DeploymentUID: deployment, Revision: revision, Lifecycle: resources.PodHistoryDeleted}
		entry := resources.PodHistoryEntry{ID: "status/PodDeleted", Sources: resources.PodHistoryRestart, OccurredAt: old, ObservedAt: old}
		if err := repository.RecordPodHistory(ctx, binding, subject, []resources.PodHistoryEntry{entry}, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := repository.LinkPodHistoryReplicaSet(ctx, binding, namespace, replicaSet, deployment, 8); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := repository.RecyclePodHistory(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	got, err := repository.ListPodHistory(ctx, binding, namespace, deployment, true, resources.PodHistoryRestart, now)
	if err != nil || len(got) != 1 || got[0].PodUID != "retained-pod" {
		t.Fatalf("actual prior rollout history = %+v, %v", got, err)
	}
}

func TestPodHistoryRecyclingProtectsLiveObjectsAndTwoPriorRevisions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store, repository, binding := historyFixture(t)
	now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	old := now.Add(-7 * 24 * time.Hour)
	for _, fixture := range []struct {
		uid       string
		revision  int64
		lifecycle resources.PodHistoryLifecycle
	}{
		{"current", 9, resources.PodHistoryLive},
		{"prior-one", 8, resources.PodHistoryDeleted},
		{"prior-two", 7, resources.PodHistoryDeleted},
		{"obsolete", 6, resources.PodHistoryDeleted},
		{"old-live", 5, resources.PodHistoryLive},
		{"old-terminating", 5, resources.PodHistoryTerminating},
		{"unconfirmed", 5, ""},
	} {
		subject := resources.PodHistorySubject{Namespace: "default", UID: fixture.uid, Name: "pod", Kind: "Pod",
			DeploymentUID: "application", Revision: fixture.revision, Lifecycle: fixture.lifecycle}
		var episodes []resources.PodHistoryEntry
		for index := 1; index <= 3; index++ {
			id := fmt.Sprintf("restart/api/%d", index)
			episodes = append(episodes, resources.PodHistoryEntry{ID: id, EpisodeKey: id, Container: "api",
				Sources: resources.PodHistoryRestart, OccurredAt: old.Add(time.Duration(index) * time.Minute), ObservedAt: old})
		}
		if fixture.uid == "unconfirmed" {
			episodes = []resources.PodHistoryEntry{{ID: "status/PodStarted", Sources: resources.PodHistoryRestart, OccurredAt: old, ObservedAt: old}}
		}
		if err := repository.RecordPodHistory(ctx, binding, subject, episodes, old); err != nil {
			t.Fatal(err)
		}
	}
	other := binding
	other.Context = "other"
	if err := repository.RecordPodHistory(ctx, other, resources.PodHistorySubject{Namespace: "default", UID: "obsolete", Name: "pod"},
		[]resources.PodHistoryEntry{{ID: "status/PodStarted", Sources: resources.PodHistoryRestart, OccurredAt: old, ObservedAt: old}}, old); err != nil {
		t.Fatal(err)
	}
	plan, err := repository.PlanPodHistoryRecycling(ctx, now)
	if err != nil || plan.Entries != 8 {
		t.Fatalf("unexpected plan: %+v, %v", plan, err)
	}
	if err := repository.RecyclePodHistory(ctx, now); err != nil {
		t.Fatal(err)
	}
	if err := Verify(ctx, store.Path()+".pre-history-recycling.bak"); err != nil {
		t.Fatal(err)
	}
	if got, err := repository.ListPodHistory(ctx, binding, "default", "obsolete", false, resources.PodHistoryRestart, now); err != nil || len(got) != 3 {
		t.Fatalf("planning pass changed data: %+v, %v", got, err)
	}
	if err := repository.RecyclePodHistory(ctx, now); err != nil {
		t.Fatal(err)
	}
	for uid, want := range map[string]int{"current": 2, "prior-one": 2, "prior-two": 2, "obsolete": 0, "old-live": 2, "old-terminating": 2, "unconfirmed": 1} {
		got, err := repository.ListPodHistory(ctx, binding, "default", uid, false, resources.PodHistoryRestart, now)
		if err != nil || len(got) != want {
			t.Errorf("%s history: got %d, want %d, error %v", uid, len(got), want, err)
		}
		if want == 2 && (got[0].ID != "restart/api/3" || got[1].ID != "restart/api/2") {
			t.Errorf("%s lost a protected termination: %+v", uid, got)
		}
	}
	if got, err := repository.ListPodHistory(ctx, other, "default", "obsolete", false, resources.PodHistoryRestart, now); err != nil || len(got) != 1 {
		t.Fatalf("recycling crossed contexts: %+v, %v", got, err)
	}
	if err := repository.RecyclePodHistory(ctx, now); err != nil {
		t.Fatal(err)
	}
	plan, err = repository.PlanPodHistoryRecycling(ctx, now)
	if err != nil || plan.Entries != 0 || plan.Subjects != 0 {
		t.Fatalf("repeat recycling still has candidates: %+v, %v", plan, err)
	}
}

func TestPodHistorySnapshotConfirmsAbsenceOnlyWithinTheCompletedScope(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	_, repository, binding := historyFixture(t)
	now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	for _, subject := range []struct {
		uid       string
		namespace string
		observed  time.Time
	}{
		{"missing", "default", now.Add(-time.Hour)},
		{"present", "default", now.Add(-time.Hour)},
		{"created-during-list", "default", now.Add(time.Second)},
		{"out-of-scope", "other", now.Add(-time.Hour)},
	} {
		if err := repository.RecordPodHistory(ctx, binding, resources.PodHistorySubject{Namespace: subject.namespace,
			UID: subject.uid, Name: "pod", Lifecycle: resources.PodHistoryLive}, nil, subject.observed); err != nil {
			t.Fatal(err)
		}
	}
	if err := repository.ReconcilePodHistory(ctx, binding, resources.PodHistorySnapshot{
		Namespaces: []string{"default"}, UIDs: []string{"present"}, StartedAt: now, ObservedAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	for uid, expect := range map[string]string{"missing": "deleted", "present": "live", "created-during-list": "live", "out-of-scope": "live"} {
		var lifecycle string
		if err := repository.db.QueryRowContext(ctx, `SELECT lifecycle FROM pod_history_subjects WHERE pod_uid = ?`, uid).Scan(&lifecycle); err != nil || lifecycle != expect {
			t.Errorf("%s lifecycle: got %s, want %s, error %v", uid, lifecycle, expect, err)
		}
	}
	got, err := repository.ListPodHistory(ctx, binding, "default", "missing", false, resources.PodHistoryRestart, now.Add(time.Minute))
	if err != nil || len(got) != 1 || got[0].Reason != "PodNoLongerPresent" {
		t.Fatalf("missing Pod reconciliation not recorded: %+v, %v", got, err)
	}
}

func TestPodHistoryPageKeepsItsOrderAfterEventSeriesUpdates(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	_, repository, binding := historyFixture(t)
	now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	subject := resources.PodHistorySubject{Namespace: "default", UID: "deployment-uid", Name: "application", Kind: "Deployment"}
	var entries []resources.PodHistoryEntry
	for index := range 101 {
		entries = append(entries, resources.PodHistoryEntry{ID: fmt.Sprintf("event/%03d", index), Sources: resources.PodHistoryEventsV1,
			OccurredAt: now.Add(time.Duration(index) * time.Millisecond), ObservedAt: now, Count: 1})
	}
	if err := repository.RecordPodHistory(ctx, binding, subject, entries, now); err != nil {
		t.Fatal(err)
	}
	query := resources.PodHistoryQuery{Namespace: "default", UID: subject.UID, Deployment: true, Sources: resources.PodHistoryEventsV1}
	first, err := repository.ReadPodHistoryPage(ctx, binding, query, now)
	if err != nil || len(first.Items) != 100 || first.Next == "" || first.Items[0].ObjectKind != "Deployment" {
		t.Fatalf("first direct Deployment Events page: %d records, cursor=%t, %v", len(first.Items), first.Next != "", err)
	}
	event := entries[0]
	event.Count, event.OccurredAt = 4, now.Add(time.Minute)
	if err := repository.RecordPodHistory(ctx, binding, subject, []resources.PodHistoryEntry{event}, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	query.Cursor = first.Next
	second, err := repository.ReadPodHistoryPage(ctx, binding, query, now)
	if err != nil || second.Next != "" || len(second.Items) != 1 || second.Items[0].ID != event.ID || second.Items[0].Count != 4 {
		t.Fatalf("event series appeared in the wrong page: %+v, %v", second, err)
	}
	query.UID = "recreated-deployment-uid"
	if _, err := repository.ReadPodHistoryPage(ctx, binding, query, now); resources.ErrorCodeOf(err) != resources.CodeValidationFailed {
		t.Fatalf("page cursor followed a different UID: %v", err)
	}
}

func historyFixture(t *testing.T) (*Store, *PodHistoryRepository, namespaces.SelectionBinding) {
	t.Helper()
	store, err := Open(t.Context(), filepath.Join(t.TempDir(), "history.db"))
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
	return store, NewPodHistoryRepository(store), namespaces.SelectionBinding{ClusterProfileID: 1, Context: "context", Cluster: "cluster", Generation: "gen"}
}
