package actions

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/authorization"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// fakeCluster simulates the objects a delete can meet: identity, owners,
// finalizers, termination and per-object RBAC.
type fakeCluster struct {
	*actionAdapterStub
	mu       sync.Mutex
	objects  map[FactsKey]ObjectFacts
	deleted  []DeleteObjectCommand
	denied   map[string]bool
	inflight atomic.Int32
	peak     atomic.Int32
	hold     chan struct{}
	// onDelete mutates the cluster when a delete is accepted.
	onDelete func(*fakeCluster, DeleteObjectCommand)
	// readCalls counts ReadFacts calls.
	readCalls atomic.Int32
}

func newFakeCluster() *fakeCluster {
	return &fakeCluster{actionAdapterStub: &actionAdapterStub{}, objects: map[FactsKey]ObjectFacts{}, denied: map[string]bool{}}
}

func (c *fakeCluster) put(group, resource, namespace, name string, facts ObjectFacts) {
	facts.Known, facts.Exists = true, true
	c.mu.Lock()
	c.objects[FactsKey{Group: group, Resource: resource, Namespace: namespace, Name: name}] = facts
	c.mu.Unlock()
}

func (c *fakeCluster) ReadFacts(_ context.Context, _ MutationTarget, refs []FactsRef) (map[FactsKey]ObjectFacts, error) {
	c.readCalls.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	result := map[FactsKey]ObjectFacts{}
	for _, ref := range refs {
		if facts, ok := c.objects[ref.Key()]; ok {
			result[ref.Key()] = facts
		} else {
			result[ref.Key()] = ObjectFacts{Known: true, Exists: false}
		}
	}
	return result, nil
}

func (c *fakeCluster) DeleteObject(ctx context.Context, command DeleteObjectCommand) error {
	current := c.inflight.Add(1)
	defer c.inflight.Add(-1)
	for {
		peak := c.peak.Load()
		if current <= peak || c.peak.CompareAndSwap(peak, current) {
			break
		}
	}
	if c.hold != nil {
		select {
		case <-c.hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	key := FactsKey{Group: command.Resource.Group, Resource: command.Resource.Resource, Namespace: command.Target.Namespace, Name: command.Target.Name}
	c.mu.Lock()
	defer c.mu.Unlock()
	object, exists := c.objects[key]
	switch {
	case !exists:
		return apierrors.NewNotFound(schema.GroupResource{Resource: command.Resource.Resource}, command.Target.Name)
	case object.UID != command.ExpectedUID:
		return apierrors.NewConflict(schema.GroupResource{Resource: command.Resource.Resource}, command.Target.Name, fmt.Errorf("uid precondition failed"))
	}
	c.deleted = append(c.deleted, command)
	if c.onDelete != nil {
		c.onDelete(c, command)
		return nil
	}
	if len(object.Finalizers) > 0 {
		object.Terminating = true
		c.objects[key] = object
		return nil
	}
	delete(c.objects, key)
	return nil
}

func (c *fakeCluster) deletedNames() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	names := make([]string, 0, len(c.deleted))
	for _, command := range c.deleted {
		names = append(names, command.Target.Name)
	}
	return names
}

// perObjectAuthorizer denies delete for chosen object names.
type perObjectAuthorizer struct {
	*authorizerStub
	denied map[string]bool
}

func (a *perObjectAuthorizer) Revalidate(ctx context.Context, key authorization.Key, kind authorization.OperationKind) (authorization.Capability, error) {
	if a.denied[key.ResourceName] || (key.ResourceName == "" && a.denied["*"]) {
		return authorization.Capability{Decision: authorization.DecisionDenied}, apierrors.NewForbidden(schema.GroupResource{Resource: key.Resource}, key.ResourceName, nil)
	}
	return a.authorizerStub.Revalidate(ctx, key, kind)
}

func (a *perObjectAuthorizer) Guard(ctx context.Context, key authorization.Key, kind authorization.OperationKind, operation authorization.Operation) (authorization.GuardResult, error) {
	capability, err := a.Revalidate(ctx, key, kind)
	if err != nil {
		return authorization.GuardResult{Capability: capability}, err
	}
	return authorization.GuardResult{Capability: capability, Executed: true}, operation(ctx)
}

type bulkFixture struct {
	service *Service
	cluster *fakeCluster
	auth    *perObjectAuthorizer
	audit   *auditStub
	gen     *generationStub
	binding namespaces.SelectionBinding
	scope   namespaces.ScopeResolution
	catalog *catalogStub
}

type catalogStub struct {
	mu        sync.Mutex
	resources map[string]struct {
		kind string
		del  bool
	}
	invalidated atomic.Int32
}

func (c *catalogStub) LookupDeletable(_ namespaces.SelectionBinding, group, version, resource string, namespaced bool) (string, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.resources[fmt.Sprintf("%s/%s/%s/%v", group, version, resource, namespaced)]
	return entry.kind, entry.del, ok
}

func (c *catalogStub) InvalidateAfterDelete(namespaces.SelectionBinding) { c.invalidated.Add(1) }

func newBulkFixture(t *testing.T) *bulkFixture {
	t.Helper()
	cluster := newFakeCluster()
	gen := &generationStub{generation: "gen_1"}
	auth := &perObjectAuthorizer{authorizerStub: &authorizerStub{}, denied: map[string]bool{}}
	audit := &auditStub{}
	service, err := NewActionService(t.Context(), auth, gen, cluster, audit)
	if err != nil {
		t.Fatal(err)
	}
	service.verifyDelay = time.Millisecond
	t.Cleanup(service.Shutdown)
	catalog := &catalogStub{resources: map[string]struct {
		kind string
		del  bool
	}{}}
	service.SetDeleteCatalog(catalog)
	return &bulkFixture{
		service: service, cluster: cluster, auth: auth, audit: audit, gen: gen, catalog: catalog,
		binding: testBinding("gen_1"), scope: namespaces.ScopeResolution{Namespaces: []string{"payments", "billing"}},
	}
}

func (f *bulkFixture) preview(items ...BulkDeleteItemRequest) (BulkDeletePreviewDTO, error) {
	return f.service.PreviewBulkDelete(context.Background(), f.binding, f.scope, BulkDeletePreviewRequest{ExpectedGeneration: "gen_1", Target: BulkDeleteTarget{ClusterProfileID: 7, Context: "development"}, Items: items})
}

func (f *bulkFixture) request(confirmed, acknowledged bool, typed string, items ...BulkDeleteItemRequest) BulkDeleteRequest {
	return BulkDeleteRequest{ExpectedGeneration: "gen_1", Action: ActionBulkDelete, Confirmed: confirmed, Acknowledged: acknowledged, TypedConfirmation: typed, Target: BulkDeleteTarget{ClusterProfileID: 7, Context: "development"}, Items: items}
}

func (f *bulkFixture) start(request BulkDeleteRequest) (BulkDeleteOperationDTO, error) {
	return f.service.StartBulkDelete(context.Background(), f.binding, f.scope, request)
}

func (f *bulkFixture) wait(t *testing.T, id string) BulkDeleteOperationDTO {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		operation, err := f.service.GetBulkDelete(f.binding, id)
		if err != nil {
			t.Fatal(err)
		}
		if operation.State != BulkRunning {
			return operation
		}
		if time.Now().After(deadline) {
			t.Fatalf("operation did not finish: %+v", operation)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func item(collection, namespace, name, uid string) BulkDeleteItemRequest {
	return BulkDeleteItemRequest{Collection: collection, Namespace: namespace, Name: name, UID: uid}
}

var replicaSetOwner = OwnerRef{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "api-rs", UID: "rs-uid", Controller: true}

func (f *bulkFixture) seedControlledPods(count int) []BulkDeleteItemRequest {
	f.cluster.put("apps", "replicasets", "payments", "api-rs", ObjectFacts{UID: "rs-uid"})
	items := make([]BulkDeleteItemRequest, 0, count)
	for index := range count {
		name := fmt.Sprintf("api-%d", index)
		f.cluster.put("", "pods", "payments", name, ObjectFacts{UID: "uid-" + name, Owners: []OwnerRef{replicaSetOwner}})
		items = append(items, item("pods", "payments", name, "uid-"+name))
	}
	return items
}

func TestPreviewClassifiesControlledPodsAsStandardAndReportsNothingChanged(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	items := f.seedControlledPods(3)
	preview, err := f.preview(items...)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Level != RiskStandard || preview.ConfirmWord != "" || len(preview.Items) != 3 || preview.Context != "development" {
		t.Fatalf("preview = %+v", preview)
	}
	for _, entry := range preview.Items {
		if entry.Risk != RiskStandard || entry.RiskReason != ReasonControllerRecreates || entry.UID == "" || entry.Permission != PermissionAllowed {
			t.Fatalf("item = %+v", entry)
		}
	}
	if len(f.cluster.deletedNames()) != 0 {
		t.Fatal("a preview must never delete")
	}
	if len(preview.Namespaces) != 1 || preview.Namespaces[0] != "payments" || len(preview.Kinds) != 1 || preview.Kinds[0] != "Pod" {
		t.Fatalf("namespaces/kinds = %v %v", preview.Namespaces, preview.Kinds)
	}
}

func TestOneReinforcedObjectMakesTheWholeBatchReinforced(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	items := f.seedControlledPods(2)
	f.cluster.put("", "pods", "payments", "standalone", ObjectFacts{UID: "uid-standalone"})
	items = append(items, item("pods", "payments", "standalone", "uid-standalone"))
	preview, err := f.preview(items...)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Level != RiskReinforced || preview.ConfirmWord != ReinforcedPhrase {
		t.Fatalf("level = %d", preview.Level)
	}
}

func TestEveryReinforcedKindRefusesAStandardConfirmation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		collection, namespace string
		group, resource       string
	}{
		{"deployments", "payments", "apps", "deployments"}, {"statefulsets", "payments", "apps", "statefulsets"}, {"daemonsets", "payments", "apps", "daemonsets"},
		{"cronjobs", "payments", "batch", "cronjobs"}, {"namespaces", "", "", "namespaces"}, {"persistent-volumes", "", "", "persistentvolumes"},
		{"persistent-volume-claims", "payments", "", "persistentvolumeclaims"}, {"services", "payments", "", "services"}, {"ingresses", "payments", "networking.k8s.io", "ingresses"},
		{"secrets", "payments", "", "secrets"}, {"configmaps", "payments", "", "configmaps"}, {"customresourcedefinitions", "", "apiextensions.k8s.io", "customresourcedefinitions"},
		{"roles", "payments", "rbac.authorization.k8s.io", "roles"}, {"cluster-roles", "", "rbac.authorization.k8s.io", "clusterroles"},
		{"role-bindings", "payments", "rbac.authorization.k8s.io", "rolebindings"}, {"cluster-role-bindings", "", "rbac.authorization.k8s.io", "clusterrolebindings"},
		{"network-policies", "payments", "networking.k8s.io", "networkpolicies"},
	}
	for _, test := range cases {
		t.Run(test.collection, func(t *testing.T) {
			f := newBulkFixture(t)
			f.cluster.put(test.group, test.resource, test.namespace, "target", ObjectFacts{UID: "u1"})
			target := item(test.collection, test.namespace, "target", "u1")
			if preview, err := f.preview(target); err != nil || preview.Level != RiskReinforced {
				t.Fatalf("preview = %+v / %v", preview, err)
			}
			// Standard confirmation only: refused, nothing deleted.
			_, err := f.start(f.request(true, false, "", target))
			if ErrorCodeOf(err) != CodeConfirmationRequired {
				t.Fatalf("standard confirmation accepted: %v", err)
			}
			if _, err := f.start(f.request(true, true, "delete", target)); ErrorCodeOf(err) != CodeConfirmationRequired {
				t.Fatalf("lower-case DELETE accepted: %v", err)
			}
			if _, err := f.start(f.request(true, false, "DELETE", target)); ErrorCodeOf(err) != CodeConfirmationRequired {
				t.Fatalf("typed word without the acknowledgement accepted: %v", err)
			}
			if _, err := f.start(f.request(true, true, " DELETE", target)); ErrorCodeOf(err) != CodeConfirmationRequired {
				t.Fatalf("padded word accepted: %v", err)
			}
			if len(f.cluster.deletedNames()) != 0 {
				t.Fatal("a refused confirmation must delete nothing")
			}
			operation, err := f.start(f.request(true, true, "DELETE", target))
			if err != nil {
				t.Fatal(err)
			}
			if done := f.wait(t, operation.ID); done.Succeeded != 1 || operation.Level != RiskReinforced {
				t.Fatalf("operation = %+v", done)
			}
		})
	}
}

func TestStandardDeleteNeedsExplicitConfirmationAndNothingElse(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	items := f.seedControlledPods(2)
	_, err := f.start(f.request(false, true, "DELETE", items...))
	if ErrorCodeOf(err) != CodeConfirmationRequired {
		t.Fatalf("an unconfirmed delete must be refused: %v", err)
	}
	if len(f.cluster.deletedNames()) != 0 {
		t.Fatal("nothing may be deleted without confirmation")
	}
	operation, err := f.start(f.request(true, false, "", items...))
	if err != nil {
		t.Fatal(err)
	}
	done := f.wait(t, operation.ID)
	if done.Succeeded != 2 || done.State != BulkCompleted || len(f.cluster.deletedNames()) != 2 {
		t.Fatalf("done = %+v", done)
	}
}

func TestServerEnforcesTheLevelEvenIfTheClientUnderstatesIt(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	// The preview said standard, then the controller disappeared.
	items := f.seedControlledPods(1)
	if preview, _ := f.preview(items...); preview.Level != RiskStandard {
		t.Fatalf("setup: %+v", preview)
	}
	f.cluster.mu.Lock()
	delete(f.cluster.objects, FactsKey{Group: "apps", Resource: "replicasets", Namespace: "payments", Name: "api-rs"})
	f.cluster.mu.Unlock()
	if _, err := f.start(f.request(true, false, "", items...)); ErrorCodeOf(err) != CodeConfirmationRequired {
		t.Fatalf("a pod whose controller vanished needs the reinforced confirmation: %v", err)
	}
}

func TestObjectRecreatedAfterSelectionIsNeverDeleted(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	items := f.seedControlledPods(2)
	// api-1 was replaced by a controller after the user selected it.
	f.cluster.put("", "pods", "payments", "api-1", ObjectFacts{UID: "new-uid", Owners: []OwnerRef{replicaSetOwner}})
	operation, err := f.start(f.request(true, false, "", items...))
	if err != nil {
		t.Fatal(err)
	}
	done := f.wait(t, operation.ID)
	if done.Succeeded != 1 || done.Failed != 1 {
		t.Fatalf("done = %+v", done)
	}
	for _, result := range done.Results {
		if result.Name == "api-1" && (result.Status != StatusConflict || !strings.Contains(result.Message, "replaced")) {
			t.Fatalf("recreated object result = %+v", result)
		}
	}
	for _, name := range f.cluster.deletedNames() {
		if name == "api-1" {
			t.Fatal("the replacement object was deleted")
		}
	}
}

func TestRecreationBetweenCheckAndDeleteIsStoppedByTheUIDPrecondition(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	items := f.seedControlledPods(1)
	// The object is replaced after the server checked it and before the delete.
	f.cluster.onDelete = nil
	f.cluster.hold = make(chan struct{})
	operation, err := f.start(f.request(true, false, "", items...))
	if err != nil {
		t.Fatal(err)
	}
	f.cluster.put("", "pods", "payments", "api-0", ObjectFacts{UID: "replacement", Owners: []OwnerRef{replicaSetOwner}})
	close(f.cluster.hold)
	done := f.wait(t, operation.ID)
	if done.Results[0].Status != StatusConflict || len(f.cluster.deletedNames()) != 0 {
		t.Fatalf("result = %+v deleted=%v", done.Results[0], f.cluster.deletedNames())
	}
}

func TestPartialSuccessReportsEachObjectIndividually(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	items := f.seedControlledPods(4)
	f.auth.denied["api-1"] = true
	f.cluster.mu.Lock()
	delete(f.cluster.objects, FactsKey{Resource: "pods", Namespace: "payments", Name: "api-2"})
	f.cluster.mu.Unlock()
	operation, err := f.start(f.request(true, false, "", items...))
	if err != nil {
		t.Fatal(err)
	}
	done := f.wait(t, operation.ID)
	byName := map[string]BulkDeleteResult{}
	for _, result := range done.Results {
		byName[result.Name] = result
	}
	if byName["api-0"].Status != StatusDeleted || byName["api-3"].Status != StatusDeleted {
		t.Fatalf("allowed objects must be deleted: %+v", done.Results)
	}
	if byName["api-1"].Status != StatusForbidden || byName["api-1"].Code != CodeForbidden {
		t.Fatalf("RBAC denial must be reported per object: %+v", byName["api-1"])
	}
	if byName["api-2"].Status != StatusNotFound {
		t.Fatalf("a missing object must be reported: %+v", byName["api-2"])
	}
	if done.Succeeded != 2 || done.Failed != 1 || done.Skipped != 1 || done.Done != 4 || done.Total != 4 {
		t.Fatalf("counts = %+v", done)
	}
	for _, name := range f.cluster.deletedNames() {
		if name == "api-1" {
			t.Fatal("a denied object was deleted")
		}
	}
}

func TestEveryDeleteIsReviewedForItsOwnObjectWithAFreshAuthorization(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	items := f.seedControlledPods(3)
	operation, err := f.start(f.request(true, false, "", items...))
	if err != nil {
		t.Fatal(err)
	}
	f.wait(t, operation.ID)
	seen := map[string]bool{}
	for _, call := range f.auth.authorizerStub.snapshot() {
		if call.key.Verb == "delete" && call.key.ResourceName != "" {
			if call.kind != authorization.OperationMutation {
				t.Fatalf("a delete must use the fresh mutation review: %+v", call)
			}
			seen[call.key.ResourceName] = true
		}
	}
	if len(seen) != 3 {
		t.Fatalf("each object needs its own review: %v", seen)
	}
}

func TestFinalizersAreReportedAndNeverRemoved(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	f.cluster.put("", "persistentvolumeclaims", "payments", "data", ObjectFacts{UID: "u", Finalizers: []string{"kubernetes.io/pvc-protection"}})
	target := item("persistent-volume-claims", "payments", "data", "u")
	preview, err := f.preview(target)
	if err != nil || len(preview.Items[0].Finalizers) != 1 {
		t.Fatalf("preview must list the finalizers: %+v / %v", preview, err)
	}
	operation, err := f.start(f.request(true, true, "DELETE", target))
	if err != nil {
		t.Fatal(err)
	}
	done := f.wait(t, operation.ID)
	result := done.Results[0]
	if result.Status != StatusTerminating || len(result.Finalizers) != 1 || !strings.Contains(result.Message, "does not remove finalizers") {
		t.Fatalf("a finalizer must leave the object terminating and be reported: %+v", result)
	}
	remaining := f.cluster.objects[FactsKey{Resource: "persistentvolumeclaims", Namespace: "payments", Name: "data"}]
	if len(remaining.Finalizers) != 1 {
		t.Fatal("the finalizer was removed")
	}
}

func TestAnObjectThatIsAlreadyTerminatingIsNotDeletedAgain(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	f.cluster.put("", "namespaces", "", "old", ObjectFacts{UID: "u", Terminating: true, Finalizers: []string{"kubernetes"}})
	f.cluster.put("", "configmaps", "payments", "cfg", ObjectFacts{UID: "c"})
	targets := []BulkDeleteItemRequest{item("namespaces", "", "old", "u"), item("configmaps", "payments", "cfg", "c")}
	preview, _ := f.preview(targets...)
	if preview.Items[0].Problem != "ALREADY_TERMINATING" || !preview.Items[0].Terminating {
		t.Fatalf("preview item = %+v", preview.Items[0])
	}
	operation, err := f.start(f.request(true, true, "DELETE", targets...))
	if err != nil {
		t.Fatal(err)
	}
	done := f.wait(t, operation.ID)
	if done.Results[0].Status != StatusAlreadyTerminating || len(done.Results[0].Finalizers) != 1 {
		t.Fatalf("result = %+v", done.Results[0])
	}
	for _, name := range f.cluster.deletedNames() {
		if name == "old" {
			t.Fatal("a terminating object must not be deleted again")
		}
	}
}

func TestDeleteConcurrencyIsBounded(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	items := f.seedControlledPods(20)
	f.cluster.hold = make(chan struct{})
	operation, err := f.start(f.request(true, false, "", items...))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for f.cluster.inflight.Load() < DefaultBulkDeleteConcurrency && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(30 * time.Millisecond)
	close(f.cluster.hold)
	done := f.wait(t, operation.ID)
	if peak := f.cluster.peak.Load(); peak > DefaultBulkDeleteConcurrency || peak < 2 {
		t.Fatalf("peak concurrency = %d, want between 2 and %d", peak, DefaultBulkDeleteConcurrency)
	}
	if done.Succeeded != 20 {
		t.Fatalf("done = %+v", done)
	}
}

func TestProgressIsVisibleWhileTheOperationRuns(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	items := f.seedControlledPods(6)
	f.cluster.hold = make(chan struct{})
	operation, err := f.start(f.request(true, false, "", items...))
	if err != nil {
		t.Fatal(err)
	}
	if operation.State != BulkRunning || operation.Total != 6 || operation.FinishedAt != nil {
		t.Fatalf("start = %+v", operation)
	}
	running, _ := f.service.GetBulkDelete(f.binding, operation.ID)
	if running.State != BulkRunning || running.Done != 0 {
		t.Fatalf("running = %+v", running)
	}
	close(f.cluster.hold)
	done := f.wait(t, operation.ID)
	if done.Done != 6 || done.FinishedAt == nil {
		t.Fatalf("done = %+v", done)
	}
}

func TestChangingTheContextCancelsARunningOperationAndHidesIt(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	items := f.seedControlledPods(10)
	f.cluster.hold = make(chan struct{})
	operation, err := f.start(f.request(true, false, "", items...))
	if err != nil {
		t.Fatal(err)
	}
	f.gen.set("gen_2")
	f.service.OnGeneration("gen_2")
	deadline := time.Now().Add(10 * time.Second)
	for {
		f.service.bulkRegistry().mu.Lock()
		op := f.service.bulkRegistry().operations[operation.ID]
		f.service.bulkRegistry().mu.Unlock()
		if !op.running() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the operation kept running in another selection")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if _, err := f.service.GetBulkDelete(testBinding("gen_2"), operation.ID); ErrorCodeOf(err) != CodeNotFound {
		t.Fatalf("another selection must not see the operation: %v", err)
	}
	other := testBinding("gen_1")
	other.Context = "production"
	if _, err := f.service.GetBulkDelete(other, operation.ID); ErrorCodeOf(err) != CodeNotFound {
		t.Fatalf("another context must not see the operation: %v", err)
	}
	if len(f.cluster.deletedNames()) > DefaultBulkDeleteConcurrency {
		t.Fatalf("deletes kept being sent after the switch: %d", len(f.cluster.deletedNames()))
	}
}

func TestRequestForAnotherGenerationOrContextIsRefused(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	items := f.seedControlledPods(1)
	stale := f.request(true, false, "", items...)
	stale.ExpectedGeneration = "gen_0"
	if _, err := f.start(stale); ErrorCodeOf(err) != CodeValidationFailed {
		t.Fatalf("stale generation: %v", err)
	}
	wrong := f.request(true, false, "", items...)
	wrong.Target.Context = "production"
	if _, err := f.start(wrong); ErrorCodeOf(err) != CodeValidationFailed {
		t.Fatalf("wrong context: %v", err)
	}
	wrong = f.request(true, false, "", items...)
	wrong.Target.ClusterProfileID = 99
	if _, err := f.start(wrong); ErrorCodeOf(err) != CodeValidationFailed {
		t.Fatalf("wrong cluster profile: %v", err)
	}
	wrong = f.request(true, false, "", items...)
	wrong.Action = "deletePod"
	if _, err := f.start(wrong); ErrorCodeOf(err) != CodeValidationFailed {
		t.Fatalf("wrong action: %v", err)
	}
	if len(f.cluster.deletedNames()) != 0 {
		t.Fatal("a refused request must delete nothing")
	}
}

func TestNamespacesOutsideTheActiveScopeAreForbidden(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	f.cluster.put("", "pods", "kube-system", "dns", ObjectFacts{UID: "u"})
	if _, err := f.preview(item("pods", "kube-system", "dns", "u")); ErrorCodeOf(err) != CodeForbidden {
		t.Fatalf("preview outside scope: %v", err)
	}
	if _, err := f.start(f.request(true, true, "DELETE", item("pods", "kube-system", "dns", "u"))); ErrorCodeOf(err) != CodeForbidden {
		t.Fatalf("delete outside scope: %v", err)
	}
}

func TestInvalidSelectionsAreRefused(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	cases := map[string][]BulkDeleteItemRequest{
		"empty":                nil,
		"bad name":             {item("pods", "payments", "../x", "u")},
		"bad namespace":        {item("pods", "Not_A_Label", "x", "u")},
		"namespace on cluster": {item("nodes", "payments", "x", "u")},
		"missing namespace":    {item("pods", "", "x", "u")},
		"unknown collection":   {item("not-a-collection", "payments", "x", "u")},
		"missing uid":          {item("pods", "payments", "x", "")},
		"duplicate":            {item("pods", "payments", "x", "u"), item("pods", "payments", "x", "u")},
		"invalid dynamic":      {item("dynamic:bad:v1:r", "payments", "x", "u")},
	}
	over := make([]BulkDeleteItemRequest, MaximumBulkDeleteItems+1)
	for index := range over {
		over[index] = item("pods", "payments", fmt.Sprintf("p%d", index), "u")
	}
	cases["too many"] = over
	for name, items := range cases {
		if _, err := f.start(f.request(true, true, "DELETE", items...)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if len(f.cluster.deletedNames()) != 0 {
		t.Fatal("an invalid selection must delete nothing")
	}
}

func TestIdenticalRunningOperationIsNotStartedTwice(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	items := f.seedControlledPods(5)
	f.cluster.hold = make(chan struct{})
	first, err := f.start(f.request(true, false, "", items...))
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.start(f.request(true, false, "", items...))
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != first.ID || !second.Replayed {
		t.Fatalf("a double click must join the running operation: first=%s second=%+v", first.ID, second)
	}
	close(f.cluster.hold)
	f.wait(t, first.ID)
	if got := len(f.cluster.deletedNames()); got != 5 {
		t.Fatalf("each object must be deleted once, got %d deletes", got)
	}
}

func TestTooManyConcurrentOperationsAreRefused(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	f.cluster.hold = make(chan struct{})
	defer close(f.cluster.hold)
	for index := range maximumRunningBulkOperations {
		name := fmt.Sprintf("solo-%d", index)
		f.cluster.put("", "pods", "payments", name, ObjectFacts{UID: "u" + name})
		if _, err := f.start(f.request(true, true, "DELETE", item("pods", "payments", name, "u"+name))); err != nil {
			t.Fatal(err)
		}
	}
	f.cluster.put("", "pods", "payments", "extra", ObjectFacts{UID: "ux"})
	if _, err := f.start(f.request(true, true, "DELETE", item("pods", "payments", "extra", "ux"))); ErrorCodeOf(err) != CodeBusy {
		t.Fatalf("expected BUSY, got %v", err)
	}
}

func TestCancelStopsStartingDeletesAndReportsTheRest(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	items := f.seedControlledPods(12)
	f.cluster.hold = make(chan struct{})
	operation, err := f.start(f.request(true, false, "", items...))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.CancelBulkDelete(f.binding, operation.ID); err != nil {
		t.Fatal(err)
	}
	close(f.cluster.hold)
	done := f.wait(t, operation.ID)
	canceled := 0
	for _, result := range done.Results {
		if result.Status == StatusCanceled {
			canceled++
		}
	}
	if done.State != BulkCanceled || canceled == 0 || canceled+done.Succeeded+done.Failed != 12 {
		t.Fatalf("done = %+v (canceled %d)", done, canceled)
	}
}

func TestRecreatedByControllerIsReportedAsSuch(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	items := f.seedControlledPods(1)
	f.cluster.onDelete = func(c *fakeCluster, command DeleteObjectCommand) {
		key := FactsKey{Resource: "pods", Namespace: "payments", Name: command.Target.Name}
		c.objects[key] = ObjectFacts{Known: true, Exists: true, UID: "replacement-uid", Owners: []OwnerRef{replicaSetOwner}}
	}
	operation, err := f.start(f.request(true, false, "", items...))
	if err != nil {
		t.Fatal(err)
	}
	if done := f.wait(t, operation.ID); done.Results[0].Status != StatusRecreated || done.Succeeded != 1 {
		t.Fatalf("result = %+v", done.Results[0])
	}
}

func TestCustomResourcesResolveFromTheCatalogAndAreAlwaysReinforced(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	f.catalog.resources["sql.cnrm.cloud.google.com/v1beta1/sqldatabases/true"] = struct {
		kind string
		del  bool
	}{"SQLDatabase", true}
	f.catalog.resources["example.com/v1/locked/true"] = struct {
		kind string
		del  bool
	}{"Locked", false}
	f.cluster.put("sql.cnrm.cloud.google.com", "sqldatabases", "payments", "billing", ObjectFacts{UID: "u"})
	f.cluster.put("example.com", "locked", "payments", "x", ObjectFacts{UID: "l"})
	f.cluster.put("unknown.example.com", "things", "payments", "y", ObjectFacts{UID: "t"})
	db := item("dynamic:sql.cnrm.cloud.google.com:v1beta1:sqldatabases:n", "payments", "billing", "u")
	preview, err := f.preview(db, item("dynamic:example.com:v1:locked:n", "payments", "x", "l"), item("dynamic:unknown.example.com:v1:things:n", "payments", "y", "t"))
	if err != nil {
		t.Fatal(err)
	}
	if preview.Level != RiskReinforced || preview.Items[0].Kind != "SQLDatabase" || preview.Items[0].RiskReason != ReasonCustomResource {
		t.Fatalf("custom resource preview = %+v", preview.Items[0])
	}
	if preview.Items[1].Problem != "NOT_DELETABLE" || preview.Items[2].Problem != "NOT_IN_CATALOG" {
		t.Fatalf("problems = %q / %q", preview.Items[1].Problem, preview.Items[2].Problem)
	}
	found := false
	for _, warning := range preview.Warnings {
		if warning.Code == "custom_resource_cascade" {
			found = true
		}
	}
	if !found {
		t.Fatal("a custom resource delete must warn about unknown cascades")
	}
	if _, err := f.start(f.request(true, false, "", db)); ErrorCodeOf(err) != CodeConfirmationRequired {
		t.Fatalf("custom resources need the reinforced confirmation: %v", err)
	}
	operation, err := f.start(f.request(true, true, "DELETE", db, item("dynamic:example.com:v1:locked:n", "payments", "x", "l")))
	if err != nil {
		t.Fatal(err)
	}
	done := f.wait(t, operation.ID)
	if done.Results[0].Status != StatusDeleted || done.Results[1].Status != StatusNotDeletable {
		t.Fatalf("results = %+v", done.Results)
	}
}

func TestDeletingACRDRefreshesTheCatalog(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	f.cluster.put("apiextensions.k8s.io", "customresourcedefinitions", "", "widgets.example.com", ObjectFacts{UID: "u"})
	operation, err := f.start(f.request(true, true, "DELETE", item("customresourcedefinitions", "", "widgets.example.com", "u")))
	if err != nil {
		t.Fatal(err)
	}
	f.wait(t, operation.ID)
	if f.catalog.invalidated.Load() != 1 {
		t.Fatal("removing a CRD changes the served APIs; the catalog must be invalidated")
	}
}

func TestPreviewWarnsAboutCascadesWithoutDuplicatingThem(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	f.cluster.put("", "namespaces", "", "team-a", ObjectFacts{UID: "n1"})
	f.cluster.put("", "namespaces", "", "team-b", ObjectFacts{UID: "n2"})
	f.cluster.put("apps", "deployments", "payments", "api", ObjectFacts{UID: "d1"})
	preview, err := f.preview(item("namespaces", "", "team-a", ""), item("namespaces", "", "team-b", ""), item("deployments", "payments", "api", ""))
	if err != nil {
		t.Fatal(err)
	}
	codes := map[string]int{}
	for _, warning := range preview.Warnings {
		codes[warning.Code]++
	}
	if codes["namespace_cascade"] != 1 || codes["workload_cascade"] != 1 || len(preview.Warnings) != 2 {
		t.Fatalf("warnings = %+v", preview.Warnings)
	}
}

func TestPreviewFlagsAnObjectReplacedSinceItWasSelected(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	f.cluster.put("", "pods", "payments", "api", ObjectFacts{UID: "current"})
	preview, err := f.preview(item("pods", "payments", "api", "selected-earlier"))
	if err != nil || preview.Items[0].Problem != "REPLACED" {
		t.Fatalf("preview = %+v / %v", preview, err)
	}
}

func TestPermissionHintIsReportedWithoutGrantingAnything(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	f.auth.denied["*"] = true
	f.cluster.put("", "pods", "payments", "api", ObjectFacts{UID: "u"})
	preview, err := f.preview(item("pods", "payments", "api", ""))
	if err != nil || preview.Items[0].Permission != PermissionDenied {
		t.Fatalf("preview = %+v / %v", preview, err)
	}
	f.auth.denied["api"] = true
	operation, err := f.start(f.request(true, true, "DELETE", item("pods", "payments", "api", "u")))
	if err != nil {
		t.Fatal(err)
	}
	if done := f.wait(t, operation.ID); done.Results[0].Status != StatusForbidden || len(f.cluster.deletedNames()) != 0 {
		t.Fatalf("a denied delete must not run: %+v", done.Results[0])
	}
}

func TestAuditNamesKindsFromAClosedSetAndNeverObjectNames(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	f.catalog.resources["secret-vendor.example.com/v1/passwords/true"] = struct {
		kind string
		del  bool
	}{"VendorSecretPassword", true}
	f.cluster.put("secret-vendor.example.com", "passwords", "payments", "db-password-prod", ObjectFacts{UID: "u"})
	f.cluster.put("", "secrets", "payments", "tls-private-key", ObjectFacts{UID: "s"})
	operation, err := f.start(f.request(true, true, "DELETE",
		item("dynamic:secret-vendor.example.com:v1:passwords:n", "payments", "db-password-prod", "u"),
		item("secrets", "payments", "tls-private-key", "s")))
	if err != nil {
		t.Fatal(err)
	}
	f.wait(t, operation.ID)
	events := f.audit.snapshot()
	if len(events) < 3 {
		t.Fatalf("events = %+v", events)
	}
	kinds := map[string]bool{}
	for _, event := range events {
		blob := fmt.Sprintf("%+v", event)
		for _, forbidden := range []string{"db-password-prod", "tls-private-key", "VendorSecretPassword", "payments"} {
			if strings.Contains(blob, forbidden) {
				t.Fatalf("audit leaked %q: %s", forbidden, blob)
			}
		}
		kinds[event.Resource] = true
	}
	if !kinds["Custom"] || !kinds["Secret"] {
		t.Fatalf("audit kinds = %v", kinds)
	}
}

func TestShutdownStopsRunningOperationsWithoutLeakingGoroutines(t *testing.T) {
	f := newBulkFixture(t)
	items := f.seedControlledPods(8)
	f.cluster.hold = make(chan struct{})
	if _, err := f.start(f.request(true, false, "", items...)); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { f.service.Shutdown(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Shutdown did not return: a runner is stuck")
	}
	if _, err := f.start(f.request(true, false, "", items[:1]...)); err == nil {
		t.Fatal("a new operation must be refused after Shutdown")
	}
}

func TestMetadataReadsAreBatchedNotPerObject(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	items := f.seedControlledPods(100)
	if _, err := f.preview(items...); err != nil {
		t.Fatal(err)
	}
	// One read for the 100 pods and one for their single distinct owner.
	if calls := f.cluster.readCalls.Load(); calls != 2 {
		t.Fatalf("ReadFacts calls = %d, want 2 for 100 objects (no N+1)", calls)
	}
}

func TestOldOperationsAreEvictedAndTheRegistryStaysBounded(t *testing.T) {
	t.Parallel()
	f := newBulkFixture(t)
	for index := range maximumBulkOperations + 6 {
		name := fmt.Sprintf("p%d", index)
		f.cluster.put("", "pods", "payments", name, ObjectFacts{UID: "u"})
		operation, err := f.start(f.request(true, true, "DELETE", item("pods", "payments", name, "u")))
		if err != nil {
			t.Fatal(err)
		}
		f.wait(t, operation.ID)
	}
	registry := f.service.bulkRegistry()
	registry.mu.Lock()
	size := len(registry.operations)
	registry.mu.Unlock()
	if size > maximumBulkOperations {
		t.Fatalf("registry holds %d operations, want at most %d", size, maximumBulkOperations)
	}
}
