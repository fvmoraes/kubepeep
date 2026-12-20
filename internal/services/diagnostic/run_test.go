package diagnostic

import (
	"bytes"
	"testing"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/resources"
)

func fixedClock() time.Time { return time.Unix(1_800_000_000, 0).UTC() }

func runIndex() resources.LocalIndexSnapshot {
	desired, available := int64(3), int64(0)
	otherDesired, otherAvailable := int64(2), int64(0)
	return resources.LocalIndexSnapshot{
		Generation: "gen",
		Coverage: []resources.IndexCoverage{
			{Topic: resources.TopicWorkloads, State: resources.CacheStateFresh, Complete: true},
			{Topic: resources.TopicPods, State: resources.CacheStateFresh, Complete: true},
		},
		Resources: []resources.IndexedResource{
			{Kind: "Deployment", Namespace: "portal", Name: "api", UID: "uid-api"},
			{Kind: "Deployment", Namespace: "portal", Name: "other", UID: "uid-other"},
		},
		Workloads: []resources.WorkloadDTO{
			{Namespace: "portal", Kind: "Deployment", Name: "api", UID: "uid-api", Desired: &desired, Available: &available},
			{Namespace: "portal", Kind: "Deployment", Name: "other", UID: "uid-other", Desired: &otherDesired, Available: &otherAvailable},
		},
	}
}

func TestRunStartCompletesScopedToNeighborhood(t *testing.T) {
	t.Parallel()
	index := runIndex()
	investigation := index.Investigate("Deployment", "portal", "api")
	coordinator := NewCoordinator("gen", fixedClock, bytes.NewReader(make([]byte, 64)))
	run, err := coordinator.Start(RunTarget{Kind: "Deployment", Namespace: "portal", Name: "api"}, "dev", 1, index, investigation, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	if run.State != RunComplete || run.Partial {
		t.Fatalf("run must complete: %#v", run)
	}
	if run.Mode != ModeResource || run.Generation != "gen" || run.Context != "dev" || run.ClusterProfileID != 1 || run.RulesVersion != RulesVersion {
		t.Fatalf("run binding/version wrong: %#v", run)
	}
	if len(run.ID) < 20 || run.Revision < 2 {
		t.Fatalf("run must carry an opaque id and advance revision: %#v", run)
	}
	// Only the target neighborhood is kept: "other" is outside the two hops.
	if len(run.Findings) != 1 || run.Findings[0].Subject.Name != "api" || run.Findings[0].Rule != "W2" {
		t.Fatalf("findings must be scoped to the neighborhood: %#v", run.Findings)
	}
	if _, ok := coordinator.Get(run.ID); !ok {
		t.Fatal("run must be retrievable by id")
	}
}

func TestRunMaxFindingsBudgetYieldsPartial(t *testing.T) {
	t.Parallel()
	desired, available := int64(3), int64(0)
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		Coverage:   []resources.IndexCoverage{{Topic: resources.TopicWorkloads, State: resources.CacheStateFresh, Complete: true}},
		Resources:  []resources.IndexedResource{{Kind: "Pod", Namespace: "portal", Name: "api-abc", UID: "uid-pod"}},
		Pods:       []resources.PodDTO{{Namespace: "portal", Name: "api-abc", UID: "uid-pod", Owner: &resources.OwnerDTO{Kind: "ReplicaSet", Name: "api-rs", UID: "uid-rs"}}},
		Workloads: []resources.WorkloadDTO{
			{Namespace: "portal", Kind: "ReplicaSet", Name: "api-rs", UID: "uid-rs", Desired: &desired, Available: &available, Owner: &resources.OwnerDTO{Kind: "Deployment", Name: "api", UID: "uid-deploy"}},
			{Namespace: "portal", Kind: "Deployment", Name: "api", UID: "uid-deploy", Desired: &desired, Available: &available},
		},
	}
	investigation := index.Investigate("Pod", "portal", "api-abc")
	coordinator := NewCoordinator("gen", fixedClock, bytes.NewReader(make([]byte, 64)))
	run, err := coordinator.Start(RunTarget{Kind: "Pod", Namespace: "portal", Name: "api-abc"}, "dev", 1, index, investigation, Budget{MaxFindings: 1})
	if err != nil {
		t.Fatal(err)
	}
	if run.State != RunPartial || !run.Partial || len(run.Findings) != 1 {
		t.Fatalf("exceeding MaxFindings must yield partial with a capped set: %#v", run)
	}
}

func TestRunDeadlineExceededYieldsPartial(t *testing.T) {
	t.Parallel()
	index := runIndex()
	investigation := index.Investigate("Deployment", "portal", "api")
	// An advancing clock makes the evaluation deadline elapse deterministically.
	var calls int
	clock := func() time.Time {
		calls++
		return time.Unix(1_800_000_000, 0).UTC().Add(time.Duration(calls) * time.Second)
	}
	coordinator := NewCoordinator("gen", clock, bytes.NewReader(make([]byte, 64)))
	run, err := coordinator.Start(RunTarget{Kind: "Deployment", Namespace: "portal", Name: "api"}, "dev", 1, index, investigation, Budget{Timeout: time.Nanosecond})
	if err != nil {
		t.Fatal(err)
	}
	if run.State != RunPartial || !run.Partial {
		t.Fatalf("exceeded deadline must yield partial: %#v", run)
	}
}

func TestCancelIsIdempotentAndTerminalImmutable(t *testing.T) {
	t.Parallel()
	index := runIndex()
	investigation := index.Investigate("Deployment", "portal", "api")
	coordinator := NewCoordinator("gen", fixedClock, bytes.NewReader(make([]byte, 64)))
	run, err := coordinator.Start(RunTarget{Kind: "Deployment", Namespace: "portal", Name: "api"}, "dev", 1, index, investigation, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	if coordinator.Cancel(run.ID) {
		t.Fatal("a terminal run must not be cancellable")
	}
	if coordinator.Cancel(run.ID) {
		t.Fatal("cancel must be idempotent on a terminal run")
	}
	if coordinator.Cancel("run_unknown") {
		t.Fatal("unknown run cancel must report false")
	}
	after, _ := coordinator.Get(run.ID)
	if after.State != RunComplete {
		t.Fatalf("terminal state must be immutable: %#v", after)
	}
}

func TestCancelNonTerminalRun(t *testing.T) {
	t.Parallel()
	coordinator := NewCoordinator("gen", fixedClock, bytes.NewReader(make([]byte, 64)))
	run := &Run{ID: "run_live", State: RunEvaluating, Revision: 2, Generation: "gen"}
	coordinator.mu.Lock()
	coordinator.runs[run.ID] = run
	coordinator.mu.Unlock()

	if !coordinator.Cancel(run.ID) {
		t.Fatal("a non-terminal run must be cancellable")
	}
	after, _ := coordinator.Get(run.ID)
	if after.State != RunCancelled || after.Revision != 3 {
		t.Fatalf("cancel must set cancelled and advance revision: %#v", after)
	}
	if coordinator.Cancel(run.ID) {
		t.Fatal("cancel must be idempotent once cancelled")
	}
}

func TestDiscardGenerationDropsRuns(t *testing.T) {
	t.Parallel()
	index := runIndex()
	investigation := index.Investigate("Deployment", "portal", "api")
	coordinator := NewCoordinator("gen", fixedClock, bytes.NewReader(make([]byte, 64)))
	run, err := coordinator.Start(RunTarget{Kind: "Deployment", Namespace: "portal", Name: "api"}, "dev", 1, index, investigation, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	coordinator.DiscardGeneration("gen")
	if _, ok := coordinator.Get(run.ID); !ok {
		t.Fatal("same generation must keep runs")
	}
	coordinator.DiscardGeneration("gen-2")
	if _, ok := coordinator.Get(run.ID); ok {
		t.Fatal("a generation change must discard runs")
	}
}

func TestRunStateTerminalPredicate(t *testing.T) {
	t.Parallel()
	for _, state := range []RunState{RunQueued, RunCollecting, RunEvaluating} {
		if state.Terminal() {
			t.Fatalf("%s must not be terminal", state)
		}
	}
	for _, state := range []RunState{RunComplete, RunPartial, RunCancelled, RunFailed} {
		if !state.Terminal() {
			t.Fatalf("%s must be terminal", state)
		}
	}
}

func TestNilCoordinatorIsSafe(t *testing.T) {
	t.Parallel()
	var coordinator *Coordinator
	if _, err := coordinator.Start(RunTarget{Kind: "Pod", Namespace: "portal", Name: "api"}, "dev", 1, resources.LocalIndexSnapshot{}, resources.Investigation{}, Budget{}); err == nil {
		t.Fatal("nil coordinator must refuse to start")
	}
	if _, ok := coordinator.Get("run_x"); ok {
		t.Fatal("nil coordinator must not return runs")
	}
	if coordinator.Cancel("run_x") {
		t.Fatal("nil coordinator must not cancel")
	}
	coordinator.DiscardGeneration("gen")
}

func TestStartEnvironmentAggregatesByDomainWithoutNeighborhoodScoping(t *testing.T) {
	t.Parallel()
	desired, available := int64(3), int64(0)
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		Coverage: []resources.IndexCoverage{
			{Topic: resources.TopicWorkloads, State: resources.CacheStateFresh, Complete: true},
			{Topic: resources.TopicPods, State: resources.CacheStateFresh, Complete: true},
		},
		Workloads: []resources.WorkloadDTO{
			{Namespace: "portal", Kind: "Deployment", Name: "api", UID: "uid-api", Desired: &desired, Available: &available},
			{Namespace: "other", Kind: "Deployment", Name: "beta", UID: "uid-beta", Desired: &desired, Available: &available},
		},
		ConfigMaps: []resources.ConfigMapListDTO{{Namespace: "portal", Name: "unused", UID: "uid-cm"}},
	}
	coordinator := NewCoordinator("gen", fixedClock, bytes.NewReader(make([]byte, 64)))
	run, err := coordinator.StartEnvironment("dev", 1, index, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	if run.Mode != ModeEnvironment || run.State != RunComplete {
		t.Fatalf("environment run must complete: %#v", run)
	}
	// Both namespaces' workloads are kept (no target-neighborhood scoping), plus
	// the ConfigMap orphan and the C1 inventory aggregate: W2 api, W2 beta,
	// C3 unused, C1 portal.
	if len(run.Findings) != 4 {
		t.Fatalf("environment must aggregate across the index: %#v", run.Findings)
	}
	grouped := GroupByDomain(run.Findings)
	if len(grouped[DomainWorkload]) != 2 || len(grouped[DomainConfig]) != 2 {
		t.Fatalf("domains must bucket findings: %#v", grouped)
	}
}

func TestStartEnvironmentBudgetYieldsPartial(t *testing.T) {
	t.Parallel()
	desired, available := int64(3), int64(0)
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		Coverage:   []resources.IndexCoverage{{Topic: resources.TopicWorkloads, State: resources.CacheStateFresh, Complete: true}},
		Workloads: []resources.WorkloadDTO{
			{Namespace: "portal", Kind: "Deployment", Name: "api", Desired: &desired, Available: &available},
			{Namespace: "portal", Kind: "Deployment", Name: "beta", Desired: &desired, Available: &available},
		},
	}
	coordinator := NewCoordinator("gen", fixedClock, bytes.NewReader(make([]byte, 64)))
	run, err := coordinator.StartEnvironment("dev", 1, index, Budget{MaxFindings: 1})
	if err != nil {
		t.Fatal(err)
	}
	if run.State != RunPartial || !run.Partial || len(run.Findings) != 1 {
		t.Fatalf("environment budget must yield partial: %#v", run)
	}
}
