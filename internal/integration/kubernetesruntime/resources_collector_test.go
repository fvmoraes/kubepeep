package kubernetesruntime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/diagnostic"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
	"golang.org/x/time/rate"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	kubefake "k8s.io/client-go/kubernetes/fake"
	metadatafake "k8s.io/client-go/metadata/fake"
	k8stesting "k8s.io/client-go/testing"
)

func fastCollector(get func(context.Context, diagnostic.PendingRef) error) *environmentCollector {
	return &environmentCollector{limiter: rate.NewLimiter(rate.Limit(10000), 10000), get: get}
}

func ref(kind, name string) diagnostic.PendingRef {
	return diagnostic.PendingRef{Kind: kind, Namespace: "portal", Name: name}
}

func notFoundErr() error {
	return mapResourceError(apierrors.NewNotFound(schema.GroupResource{Resource: "configmaps"}, "missing"))
}
func forbiddenErr() error {
	return mapResourceError(apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, "secret", errors.New("denied")))
}
func unauthorizedErr() error {
	return mapResourceError(apierrors.NewUnauthorized("rejected"))
}

func TestCollectorMapsAuthorizedGetOutcomes(t *testing.T) {
	t.Parallel()
	get := func(_ context.Context, r diagnostic.PendingRef) error {
		switch r.Name {
		case "present":
			return nil
		case "absent":
			return notFoundErr()
		case "denied":
			return forbiddenErr()
		default:
			return errors.New("transient")
		}
	}
	c := fastCollector(get)
	var progress []diagnostic.CollectProgress
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{
		MaxOperations: 120,
		PendingRefs:   []diagnostic.PendingRef{ref("ConfigMap", "present"), ref("ConfigMap", "absent"), ref("Secret", "denied"), ref("ConfigMap", "other")},
	}, func(p diagnostic.CollectProgress) { progress = append(progress, p) })
	if err != nil {
		t.Fatal(err)
	}
	want := []diagnostic.VerifyOutcome{diagnostic.VerifyPresent, diagnostic.VerifyAbsent, diagnostic.VerifyDenied, diagnostic.VerifyUnknown}
	if len(result.Verifications) != 4 {
		t.Fatalf("verifications = %#v", result.Verifications)
	}
	for i, verification := range result.Verifications {
		if verification.Outcome != want[i] {
			t.Fatalf("verification %d = %s want %s", i, verification.Outcome, want[i])
		}
	}
	if result.Operations != 4 || result.Partial {
		t.Fatalf("operations/partial wrong: %#v", result)
	}
	if len(progress) != 4 || progress[3].Collected != 4 || progress[3].Pending != 0 || progress[3].Denied != 1 || progress[3].Operations != 4 {
		t.Fatalf("progress wrong: %#v", progress)
	}
}

func TestCollectorUnauthorizedAbortsCollection(t *testing.T) {
	t.Parallel()
	calls := 0
	get := func(_ context.Context, r diagnostic.PendingRef) error {
		calls++
		if r.Name == "bad" {
			return unauthorizedErr()
		}
		return nil
	}
	c := fastCollector(get)
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{
		MaxOperations: 120,
		PendingRefs:   []diagnostic.PendingRef{ref("ConfigMap", "ok"), ref("Secret", "bad"), ref("ConfigMap", "never")},
	}, func(diagnostic.CollectProgress) {})
	if err == nil {
		t.Fatal("401 must abort the collection with an error")
	}
	if calls != 2 {
		t.Fatalf("collection must stop at the 401, calls=%d", calls)
	}
	if len(result.Verifications) != 1 {
		t.Fatalf("only the pre-401 verification is kept: %#v", result.Verifications)
	}
}

func TestCollectorRateLimitStopsWithoutLooping(t *testing.T) {
	t.Parallel()
	calls := 0
	get := func(_ context.Context, r diagnostic.PendingRef) error {
		calls++
		if r.Name == "limited" {
			return resources.NewRateLimitedError(5*time.Second, nil)
		}
		return nil
	}
	c := fastCollector(get)
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{
		MaxOperations: 120,
		PendingRefs:   []diagnostic.PendingRef{ref("ConfigMap", "ok"), ref("ConfigMap", "limited"), ref("ConfigMap", "never")},
	}, func(diagnostic.CollectProgress) {})
	if err != nil {
		t.Fatalf("429 must stop gracefully, not error: %v", err)
	}
	if !result.Partial {
		t.Fatal("429 stop must mark the result partial")
	}
	if calls != 2 {
		t.Fatalf("must not loop past the 429, calls=%d", calls)
	}
}

func TestCollectorOperationCeilingIsPartial(t *testing.T) {
	t.Parallel()
	calls := 0
	get := func(_ context.Context, _ diagnostic.PendingRef) error { calls++; return nil }
	c := fastCollector(get)
	refs := []diagnostic.PendingRef{ref("ConfigMap", "a"), ref("ConfigMap", "b"), ref("ConfigMap", "c"), ref("ConfigMap", "d")}
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 2, PendingRefs: refs}, func(diagnostic.CollectProgress) {})
	if err != nil {
		t.Fatal(err)
	}
	if result.Operations != 2 || calls != 2 || !result.Partial {
		t.Fatalf("ceiling must stop at 2 operations and be partial: %#v calls=%d", result, calls)
	}
}

func TestCollectorCancelledContextStops(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := fastCollector(func(_ context.Context, _ diagnostic.PendingRef) error { return nil })
	_, err := c.Collect(ctx, diagnostic.CollectRequest{MaxOperations: 120, PendingRefs: []diagnostic.PendingRef{ref("ConfigMap", "a")}}, func(diagnostic.CollectProgress) {})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context must stop collection: %v", err)
	}
}

func collectorTestBackend(metadataClient *metadatafake.FakeMetadataClient, typedClient *kubefake.Clientset) (*ResourceBackend, namespaces.SelectionBinding, namespaces.ScopeResolution) {
	binding := namespaces.SelectionBinding{ClusterProfileID: 1, Context: "ctx", Generation: "gen"}
	resolution := namespaces.ScopeResolution{ScopeName: "scope", Namespaces: []string{"portal"}}
	backend := &ResourceBackend{
		clients:    fixedResourceClientProvider{set: resourceClientSet{kubernetes: typedClient, metadata: metadataClient}},
		authorizer: &allowResourceAuthorization{},
		now:        time.Now,
	}
	return backend, binding, resolution
}

func TestCollectorConfigMapVerificationIsMetadataOnly(t *testing.T) {
	t.Parallel()
	scheme := metadatafake.NewTestScheme()
	metav1.AddMetaToScheme(scheme)
	metadataObject := &metav1.PartialObjectMetadata{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"}, ObjectMeta: metav1.ObjectMeta{Namespace: "portal", Name: "settings", UID: "cm-uid"}}
	metadataClient := metadatafake.NewSimpleMetadataClient(scheme, metadataObject)
	typedClient := kubefake.NewSimpleClientset(&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "portal", Name: "settings"}, Data: map[string]string{"key": "must-never-be-read"}})
	backend, binding, resolution := collectorTestBackend(metadataClient, typedClient)
	collector := backend.EnvironmentCollector(binding, resolution).(*environmentCollector)
	if err := collector.backendGet(context.Background(), ref("ConfigMap", "settings")); err != nil {
		t.Fatal(err)
	}
	if actions := typedClient.Actions(); len(actions) != 0 {
		t.Fatalf("typed ConfigMap client (data) was accessed: %#v", actions)
	}
	actions := metadataClient.Actions()
	if len(actions) != 1 || actions[0].GetVerb() != "get" || actions[0].GetResource().Resource != "configmaps" {
		t.Fatalf("expected a single metadata get on configmaps: %#v", actions)
	}
}

func TestCollectorConfigMapNeverFallsBackToTypedOnUnsupportedMetadata(t *testing.T) {
	t.Parallel()
	scheme := metadatafake.NewTestScheme()
	metav1.AddMetaToScheme(scheme)
	metadataClient := metadatafake.NewSimpleMetadataClient(scheme)
	metadataClient.PrependReactor("get", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewGenericServerResponse(406, "", schema.GroupResource{Resource: "configmaps"}, "", "", 0, false)
	})
	typedClient := kubefake.NewSimpleClientset(&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "portal", Name: "settings"}, Data: map[string]string{"key": "must-never-be-returned"}})
	backend, binding, resolution := collectorTestBackend(metadataClient, typedClient)
	collector := backend.EnvironmentCollector(binding, resolution).(*environmentCollector)
	err := collector.backendGet(context.Background(), ref("ConfigMap", "settings"))
	if resources.ErrorCodeOf(err) != resources.CodeFeatureUnavailable {
		t.Fatalf("metadata negotiation must fail closed, got %v", err)
	}
	if actions := typedClient.Actions(); len(actions) != 0 {
		t.Fatalf("typed ConfigMap client was used as fallback: %#v", actions)
	}
}

func TestCollectorSecretVerificationIsMetadataOnly(t *testing.T) {
	t.Parallel()
	scheme := metadatafake.NewTestScheme()
	metav1.AddMetaToScheme(scheme)
	metadataObject := &metav1.PartialObjectMetadata{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"}, ObjectMeta: metav1.ObjectMeta{Namespace: "portal", Name: "creds", UID: "secret-uid"}}
	metadataClient := metadatafake.NewSimpleMetadataClient(scheme, metadataObject)
	typedClient := kubefake.NewSimpleClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "portal", Name: "creds"}, Data: map[string][]byte{"token": []byte("must-never-be-read")}})
	backend, binding, resolution := collectorTestBackend(metadataClient, typedClient)
	collector := backend.EnvironmentCollector(binding, resolution).(*environmentCollector)
	if err := collector.backendGet(context.Background(), ref("Secret", "creds")); err != nil {
		t.Fatal(err)
	}
	if actions := typedClient.Actions(); len(actions) != 0 {
		t.Fatalf("typed Secret client (data) was accessed: %#v", actions)
	}
	actions := metadataClient.Actions()
	if len(actions) != 1 || actions[0].GetVerb() != "get" || actions[0].GetResource().Resource != "secrets" {
		t.Fatalf("expected a single metadata get on secrets: %#v", actions)
	}
}

func pvCollector(listPVs func(context.Context) (resources.ListResult[resources.PersistentVolumeDTO], error)) *environmentCollector {
	c := fastCollector(func(context.Context, diagnostic.PendingRef) error { return nil })
	c.listPVs = listPVs
	return c
}

func TestCollectorCollectsPersistentVolumesWithinBudget(t *testing.T) {
	t.Parallel()
	c := pvCollector(func(context.Context) (resources.ListResult[resources.PersistentVolumeDTO], error) {
		return resources.ListResult[resources.PersistentVolumeDTO]{Items: []resources.PersistentVolumeDTO{{Name: "pv-1", Status: "Bound"}}, Page: resources.PageDTO{Complete: true}}, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectPersistentVolumes: true}, func(diagnostic.CollectProgress) {})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.PVs) != 1 || result.PVs[0].Name != "pv-1" || result.Operations != 1 || result.Partial {
		t.Fatalf("PV collection wrong: %#v", result)
	}
}

func TestCollectorPVUnauthorizedAborts(t *testing.T) {
	t.Parallel()
	c := pvCollector(func(context.Context) (resources.ListResult[resources.PersistentVolumeDTO], error) {
		return resources.ListResult[resources.PersistentVolumeDTO]{}, unauthorizedErr()
	})
	_, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectPersistentVolumes: true}, func(diagnostic.CollectProgress) {})
	if err == nil {
		t.Fatal("401 on PV collection must abort")
	}
}

func TestCollectorPVRateLimitStopsPartial(t *testing.T) {
	t.Parallel()
	c := pvCollector(func(context.Context) (resources.ListResult[resources.PersistentVolumeDTO], error) {
		return resources.ListResult[resources.PersistentVolumeDTO]{}, resources.NewRateLimitedError(5*time.Second, nil)
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectPersistentVolumes: true}, func(diagnostic.CollectProgress) {})
	if err != nil || !result.Partial || len(result.PVs) != 0 {
		t.Fatalf("429 must stop partial without error: %#v err=%v", result, err)
	}
}

func TestCollectorPVForbiddenLeavesUncollected(t *testing.T) {
	t.Parallel()
	c := pvCollector(func(context.Context) (resources.ListResult[resources.PersistentVolumeDTO], error) {
		return resources.ListResult[resources.PersistentVolumeDTO]{}, forbiddenErr()
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectPersistentVolumes: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.PVs) != 0 || result.Partial {
		t.Fatalf("403 must leave PVs uncollected without aborting: %#v err=%v", result, err)
	}
}

func TestCollectorPVTruncatedPageIsPartial(t *testing.T) {
	t.Parallel()
	c := pvCollector(func(context.Context) (resources.ListResult[resources.PersistentVolumeDTO], error) {
		return resources.ListResult[resources.PersistentVolumeDTO]{Items: []resources.PersistentVolumeDTO{{Name: "pv-1"}}, Page: resources.PageDTO{Complete: false, Truncated: true}}, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectPersistentVolumes: true}, func(diagnostic.CollectProgress) {})
	if err != nil || !result.Partial || len(result.PVs) != 1 {
		t.Fatalf("truncated PV page must be partial: %#v err=%v", result, err)
	}
}

func TestCollectorPVSkippedWhenBudgetExhausted(t *testing.T) {
	t.Parallel()
	calls := 0
	c := pvCollector(func(context.Context) (resources.ListResult[resources.PersistentVolumeDTO], error) {
		calls++
		return resources.ListResult[resources.PersistentVolumeDTO]{}, nil
	})
	// One pending ref consumes the single-operation budget; PV collection skipped.
	c.get = func(context.Context, diagnostic.PendingRef) error { return nil }
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 1, CollectPersistentVolumes: true, PendingRefs: []diagnostic.PendingRef{ref("ConfigMap", "a")}}, func(diagnostic.CollectProgress) {})
	if err != nil || calls != 0 || len(result.PVs) != 0 {
		t.Fatalf("PV collection must be skipped at the budget ceiling: calls=%d %#v err=%v", calls, result, err)
	}
}

func pdbCollector(listPDBs func(context.Context) (resources.ListResult[resources.PodDisruptionBudgetDTO], error)) *environmentCollector {
	c := fastCollector(func(context.Context, diagnostic.PendingRef) error { return nil })
	c.listPDBs = listPDBs
	return c
}

func TestCollectorCollectsPDBsWithinBudget(t *testing.T) {
	t.Parallel()
	c := pdbCollector(func(context.Context) (resources.ListResult[resources.PodDisruptionBudgetDTO], error) {
		return resources.ListResult[resources.PodDisruptionBudgetDTO]{Items: []resources.PodDisruptionBudgetDTO{{Namespace: "portal", Name: "tight", DisruptionsAllowed: 0, ExpectedPods: 2}}, Page: resources.PageDTO{Complete: true}}, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectPDBs: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.PDBs) != 1 || result.Operations != 1 || result.Partial {
		t.Fatalf("PDB collection wrong: %#v err=%v", result, err)
	}
}

func TestCollectorPDBUnauthorizedAborts(t *testing.T) {
	t.Parallel()
	c := pdbCollector(func(context.Context) (resources.ListResult[resources.PodDisruptionBudgetDTO], error) {
		return resources.ListResult[resources.PodDisruptionBudgetDTO]{}, unauthorizedErr()
	})
	if _, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectPDBs: true}, func(diagnostic.CollectProgress) {}); err == nil {
		t.Fatal("401 on PDB collection must abort")
	}
}

func TestCollectorPDBRateLimitStopsPartial(t *testing.T) {
	t.Parallel()
	c := pdbCollector(func(context.Context) (resources.ListResult[resources.PodDisruptionBudgetDTO], error) {
		return resources.ListResult[resources.PodDisruptionBudgetDTO]{}, resources.NewRateLimitedError(5*time.Second, nil)
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectPDBs: true}, func(diagnostic.CollectProgress) {})
	if err != nil || !result.Partial || len(result.PDBs) != 0 {
		t.Fatalf("429 must stop partial: %#v err=%v", result, err)
	}
}

func TestCollectorPDBForbiddenLeavesUncollected(t *testing.T) {
	t.Parallel()
	c := pdbCollector(func(context.Context) (resources.ListResult[resources.PodDisruptionBudgetDTO], error) {
		return resources.ListResult[resources.PodDisruptionBudgetDTO]{}, forbiddenErr()
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectPDBs: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.PDBs) != 0 || result.Partial {
		t.Fatalf("403 must leave PDBs uncollected: %#v err=%v", result, err)
	}
}

func TestCollectorPDBSkippedWhenBudgetExhausted(t *testing.T) {
	t.Parallel()
	calls := 0
	c := pdbCollector(func(context.Context) (resources.ListResult[resources.PodDisruptionBudgetDTO], error) {
		calls++
		return resources.ListResult[resources.PodDisruptionBudgetDTO]{}, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 1, CollectPDBs: true, PendingRefs: []diagnostic.PendingRef{ref("ConfigMap", "a")}}, func(diagnostic.CollectProgress) {})
	if err != nil || calls != 0 || len(result.PDBs) != 0 {
		t.Fatalf("PDB collection must be skipped at the ceiling: calls=%d %#v err=%v", calls, result, err)
	}
}

func hpaCollector(listHPAs func(context.Context) (resources.ListResult[resources.HorizontalPodAutoscalerDTO], error)) *environmentCollector {
	c := fastCollector(func(context.Context, diagnostic.PendingRef) error { return nil })
	c.listHPAs = listHPAs
	return c
}

func TestCollectorCollectsHPAsWithinBudget(t *testing.T) {
	t.Parallel()
	c := hpaCollector(func(context.Context) (resources.ListResult[resources.HorizontalPodAutoscalerDTO], error) {
		return resources.ListResult[resources.HorizontalPodAutoscalerDTO]{Items: []resources.HorizontalPodAutoscalerDTO{{Namespace: "portal", Name: "api"}}, Page: resources.PageDTO{Complete: true}}, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectHPAs: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.HPAs) != 1 || result.Operations != 1 || result.Partial {
		t.Fatalf("HPA collection wrong: %#v err=%v", result, err)
	}
}

func TestCollectorHPAUnauthorizedAborts(t *testing.T) {
	t.Parallel()
	c := hpaCollector(func(context.Context) (resources.ListResult[resources.HorizontalPodAutoscalerDTO], error) {
		return resources.ListResult[resources.HorizontalPodAutoscalerDTO]{}, unauthorizedErr()
	})
	if _, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectHPAs: true}, func(diagnostic.CollectProgress) {}); err == nil {
		t.Fatal("401 on HPA collection must abort")
	}
}

func TestCollectorHPARateLimitStopsPartial(t *testing.T) {
	t.Parallel()
	c := hpaCollector(func(context.Context) (resources.ListResult[resources.HorizontalPodAutoscalerDTO], error) {
		return resources.ListResult[resources.HorizontalPodAutoscalerDTO]{}, resources.NewRateLimitedError(5*time.Second, nil)
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectHPAs: true}, func(diagnostic.CollectProgress) {})
	if err != nil || !result.Partial || len(result.HPAs) != 0 {
		t.Fatalf("429 must stop partial: %#v err=%v", result, err)
	}
}

func TestCollectorHPAForbiddenLeavesUncollected(t *testing.T) {
	t.Parallel()
	c := hpaCollector(func(context.Context) (resources.ListResult[resources.HorizontalPodAutoscalerDTO], error) {
		return resources.ListResult[resources.HorizontalPodAutoscalerDTO]{}, forbiddenErr()
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectHPAs: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.HPAs) != 0 || result.Partial {
		t.Fatalf("403 must leave HPAs uncollected: %#v err=%v", result, err)
	}
}

func TestCollectorHPASkippedWhenBudgetExhausted(t *testing.T) {
	t.Parallel()
	calls := 0
	c := hpaCollector(func(context.Context) (resources.ListResult[resources.HorizontalPodAutoscalerDTO], error) {
		calls++
		return resources.ListResult[resources.HorizontalPodAutoscalerDTO]{}, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 1, CollectHPAs: true, PendingRefs: []diagnostic.PendingRef{ref("ConfigMap", "a")}}, func(diagnostic.CollectProgress) {})
	if err != nil || calls != 0 || len(result.HPAs) != 0 {
		t.Fatalf("HPA collection must be skipped at the ceiling: calls=%d %#v err=%v", calls, result, err)
	}
}

func gatewayCollector(listGateways func(context.Context) (resources.ListResult[resources.GatewayDTO], error)) *environmentCollector {
	c := fastCollector(func(context.Context, diagnostic.PendingRef) error { return nil })
	c.listGateways = listGateways
	return c
}

func TestCollectorCollectsGatewaysWithinBudget(t *testing.T) {
	t.Parallel()
	c := gatewayCollector(func(context.Context) (resources.ListResult[resources.GatewayDTO], error) {
		return resources.ListResult[resources.GatewayDTO]{Items: []resources.GatewayDTO{{Namespace: "portal", Name: "gw", Kind: "Gateway"}}, Page: resources.PageDTO{Complete: true}}, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectGateways: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.Gateways) != 1 || result.Operations != 1 || result.Partial {
		t.Fatalf("Gateway collection wrong: %#v err=%v", result, err)
	}
}

func TestCollectorGatewayUnauthorizedAborts(t *testing.T) {
	t.Parallel()
	c := gatewayCollector(func(context.Context) (resources.ListResult[resources.GatewayDTO], error) {
		return resources.ListResult[resources.GatewayDTO]{}, unauthorizedErr()
	})
	if _, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectGateways: true}, func(diagnostic.CollectProgress) {}); err == nil {
		t.Fatal("401 on Gateway collection must abort")
	}
}

func TestCollectorGatewayRateLimitStopsPartial(t *testing.T) {
	t.Parallel()
	c := gatewayCollector(func(context.Context) (resources.ListResult[resources.GatewayDTO], error) {
		return resources.ListResult[resources.GatewayDTO]{}, resources.NewRateLimitedError(5*time.Second, nil)
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectGateways: true}, func(diagnostic.CollectProgress) {})
	if err != nil || !result.Partial || len(result.Gateways) != 0 {
		t.Fatalf("429 must stop partial: %#v err=%v", result, err)
	}
}

func TestCollectorGatewayUnservedCRDLeavesUncollected(t *testing.T) {
	t.Parallel()
	c := gatewayCollector(func(context.Context) (resources.ListResult[resources.GatewayDTO], error) {
		return resources.ListResult[resources.GatewayDTO]{}, resourceDomain(resources.CodeFeatureUnavailable, "Gateway API not served", nil)
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectGateways: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.Gateways) != 0 || result.Partial {
		t.Fatalf("unserved Gateway CRD must leave uncollected without error: %#v err=%v", result, err)
	}
}

func TestCollectorGatewaySkippedWhenBudgetExhausted(t *testing.T) {
	t.Parallel()
	calls := 0
	c := gatewayCollector(func(context.Context) (resources.ListResult[resources.GatewayDTO], error) {
		calls++
		return resources.ListResult[resources.GatewayDTO]{}, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 1, CollectGateways: true, PendingRefs: []diagnostic.PendingRef{ref("ConfigMap", "a")}}, func(diagnostic.CollectProgress) {})
	if err != nil || calls != 0 || len(result.Gateways) != 0 {
		t.Fatalf("Gateway collection must be skipped at the ceiling: calls=%d %#v err=%v", calls, result, err)
	}
}

func quotaCollector(listQuotas func(context.Context) (resources.ListResult[resources.ResourceQuotaDTO], error)) *environmentCollector {
	c := fastCollector(func(context.Context, diagnostic.PendingRef) error { return nil })
	c.listResourceQuotas = listQuotas
	return c
}

func TestCollectorCollectsResourceQuotasWithinBudget(t *testing.T) {
	t.Parallel()
	c := quotaCollector(func(context.Context) (resources.ListResult[resources.ResourceQuotaDTO], error) {
		return resources.ListResult[resources.ResourceQuotaDTO]{Items: []resources.ResourceQuotaDTO{{Namespace: "portal", Name: "tight"}}, Page: resources.PageDTO{Complete: true}}, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectResourceQuotas: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.ResourceQuotas) != 1 || result.Operations != 1 || result.Partial {
		t.Fatalf("ResourceQuota collection wrong: %#v err=%v", result, err)
	}
}

func TestCollectorQuotaUnauthorizedAborts(t *testing.T) {
	t.Parallel()
	c := quotaCollector(func(context.Context) (resources.ListResult[resources.ResourceQuotaDTO], error) {
		return resources.ListResult[resources.ResourceQuotaDTO]{}, unauthorizedErr()
	})
	if _, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectResourceQuotas: true}, func(diagnostic.CollectProgress) {}); err == nil {
		t.Fatal("401 on ResourceQuota collection must abort")
	}
}

func TestCollectorQuotaRateLimitStopsPartial(t *testing.T) {
	t.Parallel()
	c := quotaCollector(func(context.Context) (resources.ListResult[resources.ResourceQuotaDTO], error) {
		return resources.ListResult[resources.ResourceQuotaDTO]{}, resources.NewRateLimitedError(5*time.Second, nil)
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectResourceQuotas: true}, func(diagnostic.CollectProgress) {})
	if err != nil || !result.Partial || len(result.ResourceQuotas) != 0 {
		t.Fatalf("429 must stop partial: %#v err=%v", result, err)
	}
}

func TestCollectorQuotaForbiddenLeavesUncollected(t *testing.T) {
	t.Parallel()
	c := quotaCollector(func(context.Context) (resources.ListResult[resources.ResourceQuotaDTO], error) {
		return resources.ListResult[resources.ResourceQuotaDTO]{}, forbiddenErr()
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectResourceQuotas: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.ResourceQuotas) != 0 || result.Partial {
		t.Fatalf("403 must leave quotas uncollected: %#v err=%v", result, err)
	}
}

func TestCollectorQuotaSkippedWhenBudgetExhausted(t *testing.T) {
	t.Parallel()
	calls := 0
	c := quotaCollector(func(context.Context) (resources.ListResult[resources.ResourceQuotaDTO], error) {
		calls++
		return resources.ListResult[resources.ResourceQuotaDTO]{}, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 1, CollectResourceQuotas: true, PendingRefs: []diagnostic.PendingRef{ref("ConfigMap", "a")}}, func(diagnostic.CollectProgress) {})
	if err != nil || calls != 0 || len(result.ResourceQuotas) != 0 {
		t.Fatalf("ResourceQuota collection must be skipped at the ceiling: calls=%d %#v err=%v", calls, result, err)
	}
}

func namespaceCollector(listNamespaces func(context.Context) ([]resources.NamespaceDTO, bool, error)) *environmentCollector {
	c := fastCollector(func(context.Context, diagnostic.PendingRef) error { return nil })
	c.listNamespaces = listNamespaces
	return c
}

func TestCollectorCollectsNamespacesWithinBudget(t *testing.T) {
	t.Parallel()
	c := namespaceCollector(func(context.Context) ([]resources.NamespaceDTO, bool, error) {
		return []resources.NamespaceDTO{{Name: "stuck", Phase: "Terminating"}}, false, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectNamespaces: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.Namespaces) != 1 || result.Operations != 1 || result.Partial {
		t.Fatalf("namespace collection wrong: %#v err=%v", result, err)
	}
}

func TestCollectorNamespaceUnauthorizedAborts(t *testing.T) {
	t.Parallel()
	c := namespaceCollector(func(context.Context) ([]resources.NamespaceDTO, bool, error) {
		return nil, false, unauthorizedErr()
	})
	if _, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectNamespaces: true}, func(diagnostic.CollectProgress) {}); err == nil {
		t.Fatal("401 on namespace collection must abort")
	}
}

func TestCollectorNamespaceRateLimitStopsPartial(t *testing.T) {
	t.Parallel()
	c := namespaceCollector(func(context.Context) ([]resources.NamespaceDTO, bool, error) {
		return nil, false, resources.NewRateLimitedError(5*time.Second, nil)
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectNamespaces: true}, func(diagnostic.CollectProgress) {})
	if err != nil || !result.Partial || len(result.Namespaces) != 0 {
		t.Fatalf("429 must stop partial: %#v err=%v", result, err)
	}
}

func TestCollectorNamespaceForbiddenLeavesUncollected(t *testing.T) {
	t.Parallel()
	c := namespaceCollector(func(context.Context) ([]resources.NamespaceDTO, bool, error) {
		return nil, false, forbiddenErr()
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectNamespaces: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.Namespaces) != 0 || result.Partial {
		t.Fatalf("403 must leave namespaces uncollected: %#v err=%v", result, err)
	}
}

func TestCollectorNamespaceTruncatedIsPartial(t *testing.T) {
	t.Parallel()
	c := namespaceCollector(func(context.Context) ([]resources.NamespaceDTO, bool, error) {
		return []resources.NamespaceDTO{{Name: "stuck"}}, true, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectNamespaces: true}, func(diagnostic.CollectProgress) {})
	if err != nil || !result.Partial || len(result.Namespaces) != 1 {
		t.Fatalf("truncated namespace page must be partial: %#v err=%v", result, err)
	}
}

func TestCollectorNamespaceSkippedWhenBudgetExhausted(t *testing.T) {
	t.Parallel()
	calls := 0
	c := namespaceCollector(func(context.Context) ([]resources.NamespaceDTO, bool, error) {
		calls++
		return nil, false, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 1, CollectNamespaces: true, PendingRefs: []diagnostic.PendingRef{ref("ConfigMap", "a")}}, func(diagnostic.CollectProgress) {})
	if err != nil || calls != 0 || len(result.Namespaces) != 0 {
		t.Fatalf("namespace collection must be skipped at the ceiling: calls=%d %#v err=%v", calls, result, err)
	}
}

func httpRouteCollector(listHTTPRoutes func(context.Context) (resources.ListResult[resources.GatewayDTO], error)) *environmentCollector {
	c := fastCollector(func(context.Context, diagnostic.PendingRef) error { return nil })
	c.listHTTPRoutes = listHTTPRoutes
	return c
}

func TestCollectorCollectsHTTPRoutesWithinBudget(t *testing.T) {
	t.Parallel()
	c := httpRouteCollector(func(context.Context) (resources.ListResult[resources.GatewayDTO], error) {
		return resources.ListResult[resources.GatewayDTO]{Items: []resources.GatewayDTO{{Namespace: "portal", Name: "route", Kind: "HTTPRoute"}}, Page: resources.PageDTO{Complete: true}}, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectHTTPRoutes: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.HTTPRoutes) != 1 || result.Operations != 1 || result.Partial {
		t.Fatalf("HTTPRoute collection wrong: %#v err=%v", result, err)
	}
}

func TestCollectorHTTPRouteUnauthorizedAborts(t *testing.T) {
	t.Parallel()
	c := httpRouteCollector(func(context.Context) (resources.ListResult[resources.GatewayDTO], error) {
		return resources.ListResult[resources.GatewayDTO]{}, unauthorizedErr()
	})
	if _, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectHTTPRoutes: true}, func(diagnostic.CollectProgress) {}); err == nil {
		t.Fatal("401 on HTTPRoute collection must abort")
	}
}

func TestCollectorHTTPRouteUnservedCRDLeavesUncollected(t *testing.T) {
	t.Parallel()
	c := httpRouteCollector(func(context.Context) (resources.ListResult[resources.GatewayDTO], error) {
		return resources.ListResult[resources.GatewayDTO]{}, resourceDomain(resources.CodeFeatureUnavailable, "Gateway API not served", nil)
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectHTTPRoutes: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.HTTPRoutes) != 0 || result.Partial {
		t.Fatalf("unserved HTTPRoute CRD must leave uncollected: %#v err=%v", result, err)
	}
}

func TestCollectorHTTPRouteSkippedWhenBudgetExhausted(t *testing.T) {
	t.Parallel()
	calls := 0
	c := httpRouteCollector(func(context.Context) (resources.ListResult[resources.GatewayDTO], error) {
		calls++
		return resources.ListResult[resources.GatewayDTO]{}, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 1, CollectHTTPRoutes: true, PendingRefs: []diagnostic.PendingRef{ref("ConfigMap", "a")}}, func(diagnostic.CollectProgress) {})
	if err != nil || calls != 0 || len(result.HTTPRoutes) != 0 {
		t.Fatalf("HTTPRoute collection must be skipped at the ceiling: calls=%d %#v err=%v", calls, result, err)
	}
}

func tlsCollector(listIngressTLS func(context.Context) ([]resources.TLSSecretRef, bool, error)) *environmentCollector {
	c := fastCollector(func(context.Context, diagnostic.PendingRef) error { return nil })
	c.listIngressTLS = listIngressTLS
	return c
}

func TestCollectorCollectsIngressTLSWithinBudget(t *testing.T) {
	t.Parallel()
	c := tlsCollector(func(context.Context) ([]resources.TLSSecretRef, bool, error) {
		return []resources.TLSSecretRef{{Namespace: "portal", Name: "tls-cert", SourceKind: "Ingress", SourceName: "web"}}, false, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectIngressTLS: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.IngressTLSSecrets) != 1 || result.Operations != 1 || result.Partial {
		t.Fatalf("Ingress TLS collection wrong: %#v err=%v", result, err)
	}
}

func TestCollectorIngressTLSUnauthorizedAborts(t *testing.T) {
	t.Parallel()
	c := tlsCollector(func(context.Context) ([]resources.TLSSecretRef, bool, error) {
		return nil, false, unauthorizedErr()
	})
	if _, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectIngressTLS: true}, func(diagnostic.CollectProgress) {}); err == nil {
		t.Fatal("401 on Ingress TLS collection must abort")
	}
}

func TestCollectorIngressTLSRateLimitStopsPartial(t *testing.T) {
	t.Parallel()
	c := tlsCollector(func(context.Context) ([]resources.TLSSecretRef, bool, error) {
		return nil, false, resources.NewRateLimitedError(5*time.Second, nil)
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectIngressTLS: true}, func(diagnostic.CollectProgress) {})
	if err != nil || !result.Partial || len(result.IngressTLSSecrets) != 0 {
		t.Fatalf("429 must stop partial: %#v err=%v", result, err)
	}
}

func TestCollectorIngressTLSForbiddenLeavesUncollected(t *testing.T) {
	t.Parallel()
	c := tlsCollector(func(context.Context) ([]resources.TLSSecretRef, bool, error) {
		return nil, false, forbiddenErr()
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectIngressTLS: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.IngressTLSSecrets) != 0 || result.Partial {
		t.Fatalf("403 must leave Ingress TLS refs uncollected: %#v err=%v", result, err)
	}
}

func TestCollectorIngressTLSTruncatedIsPartial(t *testing.T) {
	t.Parallel()
	c := tlsCollector(func(context.Context) ([]resources.TLSSecretRef, bool, error) {
		return []resources.TLSSecretRef{{Namespace: "portal", Name: "tls-cert"}}, true, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectIngressTLS: true}, func(diagnostic.CollectProgress) {})
	if err != nil || !result.Partial || len(result.IngressTLSSecrets) != 1 {
		t.Fatalf("truncated Ingress TLS page must be partial: %#v err=%v", result, err)
	}
}

func TestCollectorIngressTLSSkippedWhenBudgetExhausted(t *testing.T) {
	t.Parallel()
	calls := 0
	c := tlsCollector(func(context.Context) ([]resources.TLSSecretRef, bool, error) {
		calls++
		return nil, false, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 1, CollectIngressTLS: true, PendingRefs: []diagnostic.PendingRef{ref("ConfigMap", "a")}}, func(diagnostic.CollectProgress) {})
	if err != nil || calls != 0 || len(result.IngressTLSSecrets) != 0 {
		t.Fatalf("Ingress TLS collection must be skipped at the ceiling: calls=%d %#v err=%v", calls, result, err)
	}
}

func gatewayTLSCollector(listGatewayTLS func(context.Context) ([]resources.TLSSecretRef, bool, error)) *environmentCollector {
	c := fastCollector(func(context.Context, diagnostic.PendingRef) error { return nil })
	c.listGatewayTLS = listGatewayTLS
	return c
}

func TestCollectorCollectsGatewayTLSWithinBudget(t *testing.T) {
	t.Parallel()
	c := gatewayTLSCollector(func(context.Context) ([]resources.TLSSecretRef, bool, error) {
		return []resources.TLSSecretRef{{Namespace: "portal", Name: "gw-cert", SourceKind: "Gateway", SourceName: "gw"}}, false, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectGatewayTLS: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.GatewayTLSSecrets) != 1 || result.Operations != 1 || result.Partial {
		t.Fatalf("Gateway TLS collection wrong: %#v err=%v", result, err)
	}
}

func TestCollectorGatewayTLSUnauthorizedAborts(t *testing.T) {
	t.Parallel()
	c := gatewayTLSCollector(func(context.Context) ([]resources.TLSSecretRef, bool, error) {
		return nil, false, unauthorizedErr()
	})
	if _, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectGatewayTLS: true}, func(diagnostic.CollectProgress) {}); err == nil {
		t.Fatal("401 on Gateway TLS collection must abort")
	}
}

func TestCollectorGatewayTLSUnservedCRDLeavesUncollected(t *testing.T) {
	t.Parallel()
	c := gatewayTLSCollector(func(context.Context) ([]resources.TLSSecretRef, bool, error) {
		return nil, false, resourceDomain(resources.CodeFeatureUnavailable, "Gateway API not served", nil)
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectGatewayTLS: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.GatewayTLSSecrets) != 0 || result.Partial {
		t.Fatalf("unserved Gateway CRD must leave refs uncollected: %#v err=%v", result, err)
	}
}

func TestCollectorGatewayTLSTruncatedIsPartial(t *testing.T) {
	t.Parallel()
	c := gatewayTLSCollector(func(context.Context) ([]resources.TLSSecretRef, bool, error) {
		return []resources.TLSSecretRef{{Namespace: "portal", Name: "gw-cert"}}, true, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectGatewayTLS: true}, func(diagnostic.CollectProgress) {})
	if err != nil || !result.Partial || len(result.GatewayTLSSecrets) != 1 {
		t.Fatalf("truncated Gateway TLS page must be partial: %#v err=%v", result, err)
	}
}

func TestCollectorGatewayTLSSkippedWhenBudgetExhausted(t *testing.T) {
	t.Parallel()
	calls := 0
	c := gatewayTLSCollector(func(context.Context) ([]resources.TLSSecretRef, bool, error) {
		calls++
		return nil, false, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 1, CollectGatewayTLS: true, PendingRefs: []diagnostic.PendingRef{ref("ConfigMap", "a")}}, func(diagnostic.CollectProgress) {})
	if err != nil || calls != 0 || len(result.GatewayTLSSecrets) != 0 {
		t.Fatalf("Gateway TLS collection must be skipped at the ceiling: calls=%d %#v err=%v", calls, result, err)
	}
}

func nodeCollector(listNodes func(context.Context) ([]resources.NodePressure, bool, error)) *environmentCollector {
	c := fastCollector(func(context.Context, diagnostic.PendingRef) error { return nil })
	c.listNodes = listNodes
	return c
}

func TestCollectorCollectsNodePressureWhenAuthorized(t *testing.T) {
	t.Parallel()
	c := nodeCollector(func(context.Context) ([]resources.NodePressure, bool, error) {
		return []resources.NodePressure{{Name: "worker-1", Condition: "MemoryPressure"}}, false, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectNodes: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.NodePressures) != 1 || result.Operations != 1 || result.Partial {
		t.Fatalf("Node pressure collection wrong: %#v err=%v", result, err)
	}
}

func TestCollectorNodePressureSkippedWithoutAuthorization(t *testing.T) {
	t.Parallel()
	calls := 0
	c := nodeCollector(func(context.Context) ([]resources.NodePressure, bool, error) {
		calls++
		return nil, false, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectNodes: false}, func(diagnostic.CollectProgress) {})
	if err != nil || calls != 0 || len(result.NodePressures) != 0 {
		t.Fatalf("Node collection must be skipped without CollectNodes: calls=%d %#v err=%v", calls, result, err)
	}
}

func TestCollectorNodePressureUnauthorizedAborts(t *testing.T) {
	t.Parallel()
	c := nodeCollector(func(context.Context) ([]resources.NodePressure, bool, error) {
		return nil, false, unauthorizedErr()
	})
	if _, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectNodes: true}, func(diagnostic.CollectProgress) {}); err == nil {
		t.Fatal("401 on Node collection must abort")
	}
}

func TestCollectorNodePressureForbiddenLeavesUncollected(t *testing.T) {
	t.Parallel()
	c := nodeCollector(func(context.Context) ([]resources.NodePressure, bool, error) {
		return nil, false, forbiddenErr()
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectNodes: true}, func(diagnostic.CollectProgress) {})
	if err != nil || len(result.NodePressures) != 0 || result.Partial {
		t.Fatalf("403 must leave Node pressures uncollected: %#v err=%v", result, err)
	}
}

func TestCollectorNodePressureTruncatedIsPartial(t *testing.T) {
	t.Parallel()
	c := nodeCollector(func(context.Context) ([]resources.NodePressure, bool, error) {
		return []resources.NodePressure{{Name: "worker-1", Condition: "DiskPressure"}}, true, nil
	})
	result, err := c.Collect(context.Background(), diagnostic.CollectRequest{MaxOperations: 120, CollectNodes: true}, func(diagnostic.CollectProgress) {})
	if err != nil || !result.Partial || len(result.NodePressures) != 1 {
		t.Fatalf("truncated Node page must be partial: %#v err=%v", result, err)
	}
}
