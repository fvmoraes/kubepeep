package diagnostic

import (
	"context"
	"testing"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/resources"
)

type fakeCollector struct {
	result   CollectResult
	err      error
	block    chan struct{}
	progress []CollectProgress
	started  chan struct{}
}

func (f *fakeCollector) Collect(ctx context.Context, _ CollectRequest, progress func(CollectProgress)) (CollectResult, error) {
	if f.started != nil {
		close(f.started)
	}
	for _, p := range f.progress {
		progress(p)
	}
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return CollectResult{}, ctx.Err()
		}
	}
	return f.result, f.err
}

// waitForDone waits for a terminal run AND full release of the session/process
// collection slots so sequential async tests do not contend.
func waitForDone(t *testing.T, c *Coordinator, id string) Run {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		run, ok := c.Get(id)
		c.mu.Lock()
		active := c.activeCollection
		c.mu.Unlock()
		if ok && run.State.Terminal() && active == "" && len(processCollectionSlots) == 0 {
			return run
		}
		time.Sleep(2 * time.Millisecond)
	}
	run, _ := c.Get(id)
	t.Fatalf("run did not finish and release slots: %#v", run)
	return Run{}
}

func asyncIndex() resources.LocalIndexSnapshot {
	return resources.LocalIndexSnapshot{
		Generation: "gen",
		Pods: []resources.PodDTO{{Namespace: "portal", Name: "api", UID: "uid-pod",
			ConfigMapRefs: []resources.ConfigRefDTO{{Name: "missing", Kind: "Env"}, {Name: "opt", Kind: "Env", Optional: true}},
			SecretRefs:    []resources.ConfigRefDTO{{Name: "creds", Kind: "Volume"}},
		}},
		Coverage: []resources.IndexCoverage{completeCoverage(resources.TopicConfigMaps)},
	}
}

func TestAsyncCollectionAppliesAuthorizedVerifications(t *testing.T) {
	collector := &fakeCollector{result: CollectResult{
		Operations: 2,
		Verifications: []RefVerification{
			{Ref: PendingRef{Kind: "ConfigMap", Namespace: "portal", Name: "missing"}, Outcome: VerifyAbsent},
			{Ref: PendingRef{Kind: "Secret", Namespace: "portal", Name: "creds"}, Outcome: VerifyDenied},
		},
	}}
	c := NewCoordinator("gen", time.Now, nil)
	run, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, asyncIndex(), collector, Budget{MaxOperations: 120})
	if err != nil {
		t.Fatal(err)
	}
	if run.State != RunQueued {
		t.Fatalf("async start must return queued run immediately: %#v", run)
	}
	done := waitForDone(t, c, run.ID)
	if done.State != RunComplete {
		t.Fatalf("expected complete: %#v", done)
	}
	config := find(done.Findings, "C2", "missing")
	if config == nil || config.Certainty != Confirmed {
		t.Fatalf("served 404 must confirm absence: %#v", config)
	}
	secret := find(done.Findings, "C2", "creds")
	if secret == nil || secret.Certainty != PermissionDenied {
		t.Fatalf("real 403 must be permission denied: %#v", secret)
	}
	if find(done.Findings, "C2", "opt") != nil {
		t.Fatal("optional reference must never be pending")
	}
	if done.Progress.Operations != 2 {
		t.Fatalf("progress must report operations: %#v", done.Progress)
	}
}

func TestAsyncCollectionPresentResolvesAndUnknownKeepsCached(t *testing.T) {
	collector := &fakeCollector{result: CollectResult{
		Operations: 2,
		Verifications: []RefVerification{
			{Ref: PendingRef{Kind: "ConfigMap", Namespace: "portal", Name: "missing"}, Outcome: VerifyPresent},
			{Ref: PendingRef{Kind: "Secret", Namespace: "portal", Name: "creds"}, Outcome: VerifyUnknown},
		},
	}}
	c := NewCoordinator("gen", time.Now, nil)
	run, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, asyncIndex(), collector, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	done := waitForDone(t, c, run.ID)
	if find(done.Findings, "C2", "missing") != nil {
		t.Fatal("present target must resolve the pending finding")
	}
	secret := find(done.Findings, "C2", "creds")
	if secret == nil || secret.Certainty != Unknown {
		t.Fatalf("unknown verification keeps cached Unknown: %#v", secret)
	}
}

func TestAsyncCollectionOperationCeilingIsPartial(t *testing.T) {
	collector := &fakeCollector{result: CollectResult{Operations: 5}}
	c := NewCoordinator("gen", time.Now, nil)
	run, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, asyncIndex(), collector, Budget{MaxOperations: 5})
	if err != nil {
		t.Fatal(err)
	}
	done := waitForDone(t, c, run.ID)
	if done.State != RunPartial || !done.Partial {
		t.Fatalf("reaching the operation ceiling must be partial: %#v", done)
	}
}

func TestAsyncCollectionCancelRetainsLocalPartial(t *testing.T) {
	collector := &fakeCollector{block: make(chan struct{}), started: make(chan struct{})}
	c := NewCoordinator("gen", time.Now, nil)
	run, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, asyncIndex(), collector, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	<-collector.started
	if !c.Cancel(run.ID) {
		t.Fatal("cancel must succeed on a non-terminal run")
	}
	done := waitForDone(t, c, run.ID)
	if done.State != RunCancelled || !done.Partial {
		t.Fatalf("cancel must retain a local partial: %#v", done)
	}
	if len(done.Findings) == 0 {
		t.Fatal("cancelled run must retain the local cached summary")
	}
	if c.Cancel(run.ID) {
		t.Fatal("cancel must be idempotent on a terminal run")
	}
}

func TestAsyncCollectionGenerationDiscardStopsCollection(t *testing.T) {
	collector := &fakeCollector{block: make(chan struct{}), started: make(chan struct{})}
	c := NewCoordinator("gen", time.Now, nil)
	run, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, asyncIndex(), collector, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	<-collector.started
	c.DiscardGeneration("gen2")
	// The run is discarded (no replay into another generation); the collection
	// goroutine must stop and release the session/process slots.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		active := c.activeCollection
		c.mu.Unlock()
		if active == "" && len(processCollectionSlots) == 0 {
			if _, ok := c.Get(run.ID); ok {
				t.Fatal("discarded run must not remain retrievable")
			}
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("generation discard did not stop the collection and release slots")
}

func TestAsyncCollectionBusyPerSession(t *testing.T) {
	collector := &fakeCollector{block: make(chan struct{}), started: make(chan struct{})}
	c := NewCoordinator("gen", time.Now, nil)
	run, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, asyncIndex(), collector, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	<-collector.started
	if _, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, asyncIndex(), &fakeCollector{}, Budget{}); err != ErrCollectionBusy {
		t.Fatalf("second collection in the same session must be busy: %v", err)
	}
	close(collector.block)
	waitForDone(t, c, run.ID)
}

func TestAsyncCollectionFailureMarksFailed(t *testing.T) {
	collector := &fakeCollector{err: context.DeadlineExceeded}
	c := NewCoordinator("gen", time.Now, nil)
	run, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, asyncIndex(), collector, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	done := waitForDone(t, c, run.ID)
	if done.State != RunFailed {
		t.Fatalf("collector error must mark the run failed: %#v", done)
	}
}

func TestPendingConfigRefsSkipsOptionalAndVisible(t *testing.T) {
	t.Parallel()
	index := resources.LocalIndexSnapshot{
		ConfigMaps: []resources.ConfigMapListDTO{{Namespace: "portal", Name: "visible"}},
		Pods: []resources.PodDTO{{Namespace: "portal", Name: "api",
			ConfigMapRefs: []resources.ConfigRefDTO{{Name: "visible", Kind: "Env"}, {Name: "missing", Kind: "Env"}, {Name: "opt", Kind: "Env", Optional: true}},
			SecretRefs:    []resources.ConfigRefDTO{{Name: "creds", Kind: "Volume"}, {Name: "opt-secret", Kind: "Env", Optional: true}},
		}},
	}
	refs := pendingConfigRefs(index)
	want := []PendingRef{{Kind: "ConfigMap", Namespace: "portal", Name: "missing"}, {Kind: "Secret", Namespace: "portal", Name: "creds"}}
	if len(refs) != 2 {
		t.Fatalf("refs = %#v want %#v", refs, want)
	}
	for _, ref := range refs {
		if ref.Name == "visible" || ref.Name == "opt" || ref.Name == "opt-secret" {
			t.Fatalf("visible/optional refs must not be pending: %#v", ref)
		}
	}
}

func TestApplyVerificationsOnlyAffectsC2(t *testing.T) {
	t.Parallel()
	findings := []Finding{
		{Rule: "W2", Subject: Subject{Kind: "Deployment", Namespace: "portal", Name: "api"}, Certainty: Confirmed},
		{Rule: "C2", Subject: Subject{Kind: "ConfigMap", Namespace: "portal", Name: "missing"}, Certainty: Potential},
	}
	got := applyVerifications(findings, []RefVerification{{Ref: PendingRef{Kind: "ConfigMap", Namespace: "portal", Name: "missing"}, Outcome: VerifyAbsent}})
	if got[0].Certainty != Confirmed || got[0].Rule != "W2" {
		t.Fatalf("non-C2 finding must be untouched: %#v", got[0])
	}
	if got[1].Certainty != Confirmed {
		t.Fatalf("C2 absent must be confirmed: %#v", got[1])
	}
}

func TestAsyncCollectionMergesCollectedPVsIntoStorageInventory(t *testing.T) {
	collector := &fakeCollector{result: CollectResult{
		Operations: 1,
		PVs:        []resources.PersistentVolumeDTO{{Name: "pv-released", Status: "Released"}},
	}}
	c := NewCoordinator("gen", time.Now, nil)
	index := resources.LocalIndexSnapshot{
		Generation: "gen",
		PVCs:       []resources.PersistentVolumeClaimDTO{{Namespace: "portal", Name: "data", UID: "uid", Status: "Bound", VolumeName: "pv-missing"}},
	}
	run, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, index, collector, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	done := waitForDone(t, c, run.ID)
	if done.State != RunComplete {
		t.Fatalf("expected complete: %#v", done)
	}
	if find(done.Findings, "S1", "pv-released") == nil {
		t.Fatalf("collected released PV must produce an S1 finding: %#v", done.Findings)
	}
	if find(done.Findings, "S1", "data") == nil {
		t.Fatalf("collected PVs must enable the reciprocal divergence finding: %#v", done.Findings)
	}
}

func TestAsyncCollectionMergesCollectedPDBsIntoResilience(t *testing.T) {
	collector := &fakeCollector{result: CollectResult{
		Operations: 1,
		PDBs:       []resources.PodDisruptionBudgetDTO{{Namespace: "portal", Name: "tight", DisruptionsAllowed: 0, ExpectedPods: 2}},
	}}
	c := NewCoordinator("gen", time.Now, nil)
	run, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, resources.LocalIndexSnapshot{Generation: "gen"}, collector, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	done := waitForDone(t, c, run.ID)
	finding := find(done.Findings, "E2", "tight")
	if finding == nil || finding.Certainty != Potential || finding.Domain != DomainWorkload {
		t.Fatalf("collected restrictive PDB must produce an E2 Potential finding: %#v", done.Findings)
	}
}

func TestAsyncCollectionMergesCollectedHPAsIntoScaling(t *testing.T) {
	collector := &fakeCollector{result: CollectResult{
		Operations: 1,
		HPAs:       []resources.HorizontalPodAutoscalerDTO{{Namespace: "portal", Name: "inactive", Conditions: []resources.ConditionDTO{{Type: "ScalingActive", Status: "False"}}}},
	}}
	c := NewCoordinator("gen", time.Now, nil)
	run, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, resources.LocalIndexSnapshot{Generation: "gen"}, collector, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	done := waitForDone(t, c, run.ID)
	finding := find(done.Findings, "W5", "inactive")
	if finding == nil || finding.Certainty != Potential || finding.Domain != DomainWorkload {
		t.Fatalf("collected inactive HPA must produce a W5 Potential finding: %#v", done.Findings)
	}
}

func TestAsyncCollectionMergesCollectedGatewaysIntoConditions(t *testing.T) {
	collector := &fakeCollector{result: CollectResult{
		Operations: 1,
		Gateways:   []resources.GatewayDTO{{Namespace: "portal", Name: "gw", Kind: "Gateway", APIVersion: "gateway.networking.k8s.io/v1", Conditions: []resources.ConditionDTO{{Type: "Accepted", Status: "False"}}}},
	}}
	c := NewCoordinator("gen", time.Now, nil)
	run, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, resources.LocalIndexSnapshot{Generation: "gen"}, collector, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	done := waitForDone(t, c, run.ID)
	finding := find(done.Findings, "N3", "gw")
	if finding == nil || finding.Certainty != Potential || finding.Domain != DomainNetwork {
		t.Fatalf("collected not-accepted Gateway must produce an N3 Potential finding: %#v", done.Findings)
	}
}

func TestAsyncCollectionMergesCollectedQuotasIntoResilience(t *testing.T) {
	collector := &fakeCollector{result: CollectResult{
		Operations:     1,
		ResourceQuotas: []resources.ResourceQuotaDTO{{Namespace: "portal", Name: "tight", Hard: map[string]string{"pods": "10"}, Used: map[string]string{"pods": "10"}}},
	}}
	c := NewCoordinator("gen", time.Now, nil)
	run, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, resources.LocalIndexSnapshot{Generation: "gen"}, collector, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	done := waitForDone(t, c, run.ID)
	finding := find(done.Findings, "E2", "tight")
	if finding == nil || finding.Certainty != Potential || finding.Domain != DomainWorkload {
		t.Fatalf("collected near-limit quota must produce an E2 Potential finding: %#v", done.Findings)
	}
}

func TestAsyncCollectionMergesCollectedNamespacesIntoLifecycle(t *testing.T) {
	collector := &fakeCollector{result: CollectResult{
		Operations: 1,
		Namespaces: []resources.NamespaceDTO{{Name: "stuck", UID: "u1", Phase: "Terminating", AgeSeconds: 600}},
	}}
	c := NewCoordinator("gen", time.Now, nil)
	run, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, resources.LocalIndexSnapshot{Generation: "gen"}, collector, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	done := waitForDone(t, c, run.ID)
	finding := find(done.Findings, "E2", "stuck")
	if finding == nil || finding.Certainty != Potential || finding.Domain != DomainWorkload {
		t.Fatalf("collected terminating namespace must produce an E2 Potential finding: %#v", done.Findings)
	}
}

func TestAsyncCollectionMergesCollectedHTTPRoutesIntoConditions(t *testing.T) {
	collector := &fakeCollector{result: CollectResult{
		Operations: 1,
		HTTPRoutes: []resources.GatewayDTO{{Namespace: "portal", Name: "route", Kind: "HTTPRoute", APIVersion: "gateway.networking.k8s.io/v1", Conditions: []resources.ConditionDTO{{Type: "ResolvedRefs", Status: "False"}}}},
	}}
	c := NewCoordinator("gen", time.Now, nil)
	run, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, resources.LocalIndexSnapshot{Generation: "gen"}, collector, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	done := waitForDone(t, c, run.ID)
	finding := find(done.Findings, "N3", "route")
	if finding == nil || finding.Certainty != Potential || finding.Domain != DomainNetwork {
		t.Fatalf("collected unresolved HTTPRoute must produce an N3 Potential finding: %#v", done.Findings)
	}
}

func TestAsyncCollectionMergesIngressTLSSecretsIntoInventory(t *testing.T) {
	collector := &fakeCollector{result: CollectResult{
		Operations:        1,
		IngressTLSSecrets: []resources.TLSSecretRef{{Namespace: "portal", Name: "tls-cert", SourceKind: "Ingress", SourceName: "web"}},
	}}
	c := NewCoordinator("gen", time.Now, nil)
	run, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, resources.LocalIndexSnapshot{Generation: "gen"}, collector, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	done := waitForDone(t, c, run.ID)
	if find(done.Findings, "C2", "tls-cert") == nil {
		t.Fatalf("collected Ingress TLS secret must produce a C2 SecretPending finding: %#v", done.Findings)
	}
}

func TestAsyncCollectionMergesGatewayTLSSecretsIntoInventory(t *testing.T) {
	collector := &fakeCollector{result: CollectResult{
		Operations:        1,
		GatewayTLSSecrets: []resources.TLSSecretRef{{Namespace: "portal", Name: "gw-cert", SourceKind: "Gateway", SourceName: "gw"}},
	}}
	c := NewCoordinator("gen", time.Now, nil)
	run, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, resources.LocalIndexSnapshot{Generation: "gen"}, collector, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	done := waitForDone(t, c, run.ID)
	if find(done.Findings, "C2", "gw-cert") == nil {
		t.Fatalf("collected Gateway TLS secret must produce a C2 SecretPending finding: %#v", done.Findings)
	}
}

type nodeGateCollector struct{ called bool }

func (c *nodeGateCollector) Collect(_ context.Context, request CollectRequest, _ func(CollectProgress)) (CollectResult, error) {
	if request.CollectNodes {
		c.called = true
		return CollectResult{Operations: 1, NodePressures: []resources.NodePressure{{Name: "worker-1", Condition: "MemoryPressure"}}}, nil
	}
	return CollectResult{}, nil
}

func TestAsyncCollectionNodePressureRequiresExpressAuthorization(t *testing.T) {
	// Default budget: Node collection is NOT authorized, so no Node pressure.
	gated := &nodeGateCollector{}
	c := NewCoordinator("gen", time.Now, nil)
	run, err := c.StartEnvironmentAsync(context.Background(), "dev", 1, resources.LocalIndexSnapshot{Generation: "gen"}, gated, Budget{})
	if err != nil {
		t.Fatal(err)
	}
	done := waitForDone(t, c, run.ID)
	if gated.called {
		t.Fatal("Node collection must not run without express authorization")
	}
	if find(done.Findings, "E2", "worker-1") != nil {
		t.Fatalf("no Node pressure finding without authorization: %#v", done.Findings)
	}
	// Express authorization: Node pressure is collected and projected.
	authorized := &nodeGateCollector{}
	c2 := NewCoordinator("gen", time.Now, nil)
	run2, err := c2.StartEnvironmentAsync(context.Background(), "dev", 1, resources.LocalIndexSnapshot{Generation: "gen"}, authorized, Budget{AuthorizeNodeCollection: true})
	if err != nil {
		t.Fatal(err)
	}
	done2 := waitForDone(t, c2, run2.ID)
	if !authorized.called {
		t.Fatal("Node collection must run with express authorization")
	}
	if find(done2.Findings, "E2", "worker-1") == nil {
		t.Fatalf("authorized Node pressure must produce an E2 finding: %#v", done2.Findings)
	}
}
