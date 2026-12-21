package kubernetesruntime

import (
	"context"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/diagnostic"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
	"golang.org/x/time/rate"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// environmentCollector verifies pending config references with bounded,
// authorized, metadata-only GETs. It never reads ConfigMap/Secret data, never
// falls back to a typed read, and never mutates Kubernetes. A served 404 is the
// only conclusive absence; a real 403 prevails over the cache; a 401 aborts the
// collection (the session/cache is invalidated by recoverReadAuthentication); a
// 429 stops collection respecting Retry-After without looping.
type environmentCollector struct {
	backend    *ResourceBackend
	binding    namespaces.SelectionBinding
	resolution namespaces.ScopeResolution
	limiter    *rate.Limiter
	// get performs one authorized metadata-only GET for a reference. It is a
	// field so tests can inject a fake; production wires the backend readers.
	get func(ctx context.Context, ref diagnostic.PendingRef) error
	// listPVs performs the authorized bounded PV list for S1. Injectable for tests.
	listPVs func(ctx context.Context) (resources.ListResult[resources.PersistentVolumeDTO], error)
	// listPDBs performs the authorized bounded PDB list for E2. Injectable for tests.
	listPDBs func(ctx context.Context) (resources.ListResult[resources.PodDisruptionBudgetDTO], error)
	// listHPAs performs the authorized bounded HPA list for W5. Injectable for tests.
	listHPAs func(ctx context.Context) (resources.ListResult[resources.HorizontalPodAutoscalerDTO], error)
	// listGateways performs the authorized bounded Gateway list for N3. Injectable for tests.
	listGateways func(ctx context.Context) (resources.ListResult[resources.GatewayDTO], error)
	// listResourceQuotas performs the authorized bounded ResourceQuota list for E2. Injectable for tests.
	listResourceQuotas func(ctx context.Context) (resources.ListResult[resources.ResourceQuotaDTO], error)
	// listNamespaces performs the authorized bounded namespace list for E2. Injectable for tests.
	listNamespaces func(ctx context.Context) ([]resources.NamespaceDTO, bool, error)
	// listHTTPRoutes performs the authorized bounded HTTPRoute list for N3. Injectable for tests.
	listHTTPRoutes func(ctx context.Context) (resources.ListResult[resources.GatewayDTO], error)
	// listIngressTLS projects internal-only Ingress TLS secret references (C1/C2).
	// Injectable for tests; reads raw spec.tls secret names, never the public DTO.
	listIngressTLS func(ctx context.Context) ([]resources.TLSSecretRef, bool, error)
	// listGatewayTLS projects internal-only Gateway listener TLS certificateRefs
	// (C1/C2). Injectable for tests; reads raw certificateRef names, never the DTO.
	listGatewayTLS func(ctx context.Context) ([]resources.TLSSecretRef, bool, error)
	// listNodes projects internal-only Node pressure conditions (E2), collected
	// only when expressly authorized. Injectable for tests; reads raw conditions.
	listNodes func(ctx context.Context) ([]resources.NodePressure, bool, error)
}

// EnvironmentCollector returns the async Environment collector bound to a fixed
// selection. It rate-limits to 4 req/s with burst 2 and bounds each call to 3s;
// the operation ceiling comes from the caller's CollectRequest. Navigation keeps
// priority because collection only runs within these independent ceilings.
func (backend *ResourceBackend) EnvironmentCollector(binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution) diagnostic.Collector {
	collector := &environmentCollector{backend: backend, binding: binding, resolution: resolution, limiter: rate.NewLimiter(rate.Limit(4), 2)}
	collector.get = collector.backendGet
	collector.listPVs = func(ctx context.Context) (resources.ListResult[resources.PersistentVolumeDTO], error) {
		return backend.ListPersistentVolumes(ctx, binding, resolution, resources.ListOptions{Limit: 100}, nil)
	}
	collector.listPDBs = func(ctx context.Context) (resources.ListResult[resources.PodDisruptionBudgetDTO], error) {
		return backend.ListPDBs(ctx, binding, resolution, resources.ListOptions{Limit: 100}, nil)
	}
	collector.listHPAs = func(ctx context.Context) (resources.ListResult[resources.HorizontalPodAutoscalerDTO], error) {
		return backend.ListHPAs(ctx, binding, resolution, resources.ListOptions{Limit: 100}, nil)
	}
	collector.listGateways = func(ctx context.Context) (resources.ListResult[resources.GatewayDTO], error) {
		return backend.ListGatewayResources(ctx, binding, resolution, "gateways", resources.ListOptions{Limit: 100}, nil)
	}
	collector.listResourceQuotas = func(ctx context.Context) (resources.ListResult[resources.ResourceQuotaDTO], error) {
		return backend.ListResourceQuotas(ctx, binding, resolution, resources.ListOptions{Limit: 100}, nil)
	}
	collector.listNamespaces = collector.backendListNamespaces
	collector.listHTTPRoutes = func(ctx context.Context) (resources.ListResult[resources.GatewayDTO], error) {
		return backend.ListGatewayResources(ctx, binding, resolution, "http-routes", resources.ListOptions{Limit: 100}, nil)
	}
	collector.listIngressTLS = collector.backendListIngressTLS
	collector.listGatewayTLS = collector.backendListGatewayTLS
	collector.listNodes = collector.backendListNodePressures
	return collector
}

// backendListIngressTLS projects internal-only Ingress TLS secret references. It
// reads the raw Ingress spec.tls secret names (names only, never certificate data)
// through the authorized unary client. The references stay in memory (collected
// into the index, never serialized to the API nor cached), respecting
// DoNotExposeTLSSecret. A cluster without ingresses-list permission returns
// Forbidden, which the caller treats as uncollected.
func (c *environmentCollector) backendListIngressTLS(ctx context.Context) ([]resources.TLSSecretRef, bool, error) {
	requestContext, cancel, clients, err := c.backend.unary(ctx, c.binding)
	if err != nil {
		return nil, false, err
	}
	defer cancel()
	list, err := clients.kubernetes.NetworkingV1().Ingresses("").List(requestContext, metav1.ListOptions{Limit: 100})
	if err != nil {
		return nil, false, mapResourceError(err)
	}
	var refs []resources.TLSSecretRef
	for i := range list.Items {
		ingress := &list.Items[i]
		for _, tls := range ingress.Spec.TLS {
			if tls.SecretName != "" {
				refs = append(refs, resources.TLSSecretRef{Namespace: ingress.Namespace, Name: tls.SecretName, SourceKind: "Ingress", SourceName: ingress.Name})
			}
		}
	}
	return refs, list.Continue != "", nil
}

// backendListGatewayTLS projects internal-only Gateway listener TLS certificate
// references. It reads the raw Gateway spec.listeners[].tls.certificateRefs names
// (Secret kind only, never certificate data) through the authorized dynamic client.
// The references stay in memory (collected into the index, never serialized to the
// API nor cached), respecting DoNotExposeTLSSecret. An unserved Gateway API CRD or
// a cluster without gateways-list permission leaves refs uncollected.
func (c *environmentCollector) backendListGatewayTLS(ctx context.Context) ([]resources.TLSSecretRef, bool, error) {
	requestContext, cancel, clients, err := c.backend.unary(ctx, c.binding)
	if err != nil {
		return nil, false, err
	}
	defer cancel()
	gvr := schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gateways"}
	list, err := clients.dynamic.Resource(gvr).Namespace("").List(requestContext, metav1.ListOptions{Limit: 100})
	if err != nil {
		return nil, false, mapResourceError(err)
	}
	var refs []resources.TLSSecretRef
	for i := range list.Items {
		gateway := &list.Items[i]
		listeners, _, _ := unstructured.NestedSlice(gateway.Object, "spec", "listeners")
		for _, listener := range listeners {
			listenerMap, ok := listener.(map[string]any)
			if !ok {
				continue
			}
			certRefs, _, _ := unstructured.NestedSlice(listenerMap, "tls", "certificateRefs")
			for _, certRef := range certRefs {
				refMap, ok := certRef.(map[string]any)
				if !ok {
					continue
				}
				name, _, _ := unstructured.NestedString(refMap, "name")
				kind, _, _ := unstructured.NestedString(refMap, "kind")
				if name != "" && (kind == "" || kind == "Secret") {
					refs = append(refs, resources.TLSSecretRef{Namespace: gateway.GetNamespace(), Name: name, SourceKind: "Gateway", SourceName: gateway.GetName()})
				}
			}
		}
	}
	return refs, list.GetContinue() != "", nil
}

// backendListNodePressures projects internal-only Node pressure conditions. It
// reads the raw Node status.conditions (MemoryPressure/DiskPressure/PIDPressure
// =True) through the authorized unary client. Collected only when expressly
// authorized; the projection stays in memory (never serialized to the API nor
// cached). A cluster without nodes-list permission leaves pressures uncollected.
func (c *environmentCollector) backendListNodePressures(ctx context.Context) ([]resources.NodePressure, bool, error) {
	requestContext, cancel, clients, err := c.backend.unary(ctx, c.binding)
	if err != nil {
		return nil, false, err
	}
	defer cancel()
	list, err := clients.kubernetes.CoreV1().Nodes().List(requestContext, metav1.ListOptions{Limit: 100})
	if err != nil {
		return nil, false, mapResourceError(err)
	}
	var pressures []resources.NodePressure
	for i := range list.Items {
		node := &list.Items[i]
		for _, condition := range node.Status.Conditions {
			if condition.Status != corev1.ConditionTrue {
				continue
			}
			switch condition.Type {
			case corev1.NodeMemoryPressure, corev1.NodeDiskPressure, corev1.NodePIDPressure:
				pressures = append(pressures, resources.NodePressure{Name: node.Name, Condition: string(condition.Type)})
			}
		}
	}
	return pressures, list.Continue != "", nil
}

// backendListNamespaces lists cluster-scoped namespaces through the authorized
// unary client, projecting identity/phase/age only. The restricted identity's
// token is the authorization boundary: a cluster without namespaces-list permission
// returns Forbidden, which the caller treats as uncollected (never inferred).
func (c *environmentCollector) backendListNamespaces(ctx context.Context) ([]resources.NamespaceDTO, bool, error) {
	requestContext, cancel, clients, err := c.backend.unary(ctx, c.binding)
	if err != nil {
		return nil, false, err
	}
	defer cancel()
	list, err := clients.kubernetes.CoreV1().Namespaces().List(requestContext, metav1.ListOptions{Limit: 100})
	if err != nil {
		return nil, false, mapResourceError(err)
	}
	items := make([]resources.NamespaceDTO, 0, len(list.Items))
	for i := range list.Items {
		items = append(items, resources.ConvertNamespace(&list.Items[i], c.backend.now()))
	}
	return items, list.Continue != "", nil
}

// backendGet dispatches to the metadata-only authorized readers. Secrets reuse
// GetSecret (never data); ConfigMaps use a metadata-only GET (never the typed
// client that would return data).
func (c *environmentCollector) backendGet(ctx context.Context, ref diagnostic.PendingRef) error {
	if ref.Kind == "Secret" {
		_, err := c.backend.GetSecret(ctx, c.binding, c.resolution, ref.Namespace, ref.Name)
		return err
	}
	return c.configMapMetadataGet(ctx, ref.Namespace, ref.Name)
}

func (c *environmentCollector) Collect(ctx context.Context, request diagnostic.CollectRequest, progress func(diagnostic.CollectProgress)) (diagnostic.CollectResult, error) {
	result := diagnostic.CollectResult{}
	total := len(request.PendingRefs)
	denied := 0
	for index, ref := range request.PendingRefs {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if result.Operations >= request.MaxOperations {
			result.Partial = true
			break
		}
		if err := c.limiter.Wait(ctx); err != nil {
			return result, err
		}
		result.Operations++
		callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		outcome, stop, err := c.verify(callCtx, ref)
		cancel()
		if err != nil {
			// 401: abort the whole collection; upstream already invalidated the
			// affected session/cache. Never continue with rejected credentials.
			return result, err
		}
		if stop {
			// Server rate limit: respect Retry-After by stopping, not looping.
			result.Partial = true
			break
		}
		if outcome == diagnostic.VerifyDenied {
			denied++
		}
		result.Verifications = append(result.Verifications, diagnostic.RefVerification{Ref: ref, Outcome: outcome})
		progress(diagnostic.CollectProgress{
			Collected: index + 1, Pending: total - (index + 1), Denied: denied,
			Operations: result.Operations, Domain: diagnostic.DomainConfig,
		})
	}
	if request.CollectPersistentVolumes && result.Operations < request.MaxOperations && ctx.Err() == nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return result, err
		}
		result.Operations++
		callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		pvs, stop, err := c.collectPersistentVolumes(callCtx)
		cancel()
		if err != nil {
			return result, err
		}
		if stop {
			result.Partial = true
		}
		result.PVs = append(result.PVs, pvs...)
		progress(diagnostic.CollectProgress{
			Collected: total, Pending: 0, Denied: denied,
			Operations: result.Operations, Domain: diagnostic.DomainStorage,
		})
	}
	if request.CollectPDBs && result.Operations < request.MaxOperations && ctx.Err() == nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return result, err
		}
		result.Operations++
		callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		pdbs, stop, err := c.collectPDBs(callCtx)
		cancel()
		if err != nil {
			return result, err
		}
		if stop {
			result.Partial = true
		}
		result.PDBs = append(result.PDBs, pdbs...)
		progress(diagnostic.CollectProgress{
			Collected: total, Pending: 0, Denied: denied,
			Operations: result.Operations, Domain: diagnostic.DomainWorkload,
		})
	}
	if request.CollectHPAs && result.Operations < request.MaxOperations && ctx.Err() == nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return result, err
		}
		result.Operations++
		callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		hpas, stop, err := c.collectHPAs(callCtx)
		cancel()
		if err != nil {
			return result, err
		}
		if stop {
			result.Partial = true
		}
		result.HPAs = append(result.HPAs, hpas...)
		progress(diagnostic.CollectProgress{
			Collected: total, Pending: 0, Denied: denied,
			Operations: result.Operations, Domain: diagnostic.DomainWorkload,
		})
	}
	if request.CollectGateways && result.Operations < request.MaxOperations && ctx.Err() == nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return result, err
		}
		result.Operations++
		callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		gateways, stop, err := c.collectGateways(callCtx)
		cancel()
		if err != nil {
			return result, err
		}
		if stop {
			result.Partial = true
		}
		result.Gateways = append(result.Gateways, gateways...)
		progress(diagnostic.CollectProgress{
			Collected: total, Pending: 0, Denied: denied,
			Operations: result.Operations, Domain: diagnostic.DomainNetwork,
		})
	}
	if request.CollectResourceQuotas && result.Operations < request.MaxOperations && ctx.Err() == nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return result, err
		}
		result.Operations++
		callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		quotas, stop, err := c.collectResourceQuotas(callCtx)
		cancel()
		if err != nil {
			return result, err
		}
		if stop {
			result.Partial = true
		}
		result.ResourceQuotas = append(result.ResourceQuotas, quotas...)
		progress(diagnostic.CollectProgress{
			Collected: total, Pending: 0, Denied: denied,
			Operations: result.Operations, Domain: diagnostic.DomainWorkload,
		})
	}
	if request.CollectNamespaces && result.Operations < request.MaxOperations && ctx.Err() == nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return result, err
		}
		result.Operations++
		callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		ns, stop, err := c.collectNamespaces(callCtx)
		cancel()
		if err != nil {
			return result, err
		}
		if stop {
			result.Partial = true
		}
		result.Namespaces = append(result.Namespaces, ns...)
		progress(diagnostic.CollectProgress{
			Collected: total, Pending: 0, Denied: denied,
			Operations: result.Operations, Domain: diagnostic.DomainWorkload,
		})
	}
	if request.CollectHTTPRoutes && result.Operations < request.MaxOperations && ctx.Err() == nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return result, err
		}
		result.Operations++
		callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		routes, stop, err := c.collectHTTPRoutes(callCtx)
		cancel()
		if err != nil {
			return result, err
		}
		if stop {
			result.Partial = true
		}
		result.HTTPRoutes = append(result.HTTPRoutes, routes...)
		progress(diagnostic.CollectProgress{
			Collected: total, Pending: 0, Denied: denied,
			Operations: result.Operations, Domain: diagnostic.DomainNetwork,
		})
	}
	if request.CollectIngressTLS && result.Operations < request.MaxOperations && ctx.Err() == nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return result, err
		}
		result.Operations++
		callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		refs, stop, err := c.collectIngressTLS(callCtx)
		cancel()
		if err != nil {
			return result, err
		}
		if stop {
			result.Partial = true
		}
		result.IngressTLSSecrets = append(result.IngressTLSSecrets, refs...)
		progress(diagnostic.CollectProgress{
			Collected: total, Pending: 0, Denied: denied,
			Operations: result.Operations, Domain: diagnostic.DomainConfig,
		})
	}
	if request.CollectGatewayTLS && result.Operations < request.MaxOperations && ctx.Err() == nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return result, err
		}
		result.Operations++
		callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		gatewayRefs, stop, err := c.collectGatewayTLS(callCtx)
		cancel()
		if err != nil {
			return result, err
		}
		if stop {
			result.Partial = true
		}
		result.GatewayTLSSecrets = append(result.GatewayTLSSecrets, gatewayRefs...)
		progress(diagnostic.CollectProgress{
			Collected: total, Pending: 0, Denied: denied,
			Operations: result.Operations, Domain: diagnostic.DomainConfig,
		})
	}
	if request.CollectNodes && result.Operations < request.MaxOperations && ctx.Err() == nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return result, err
		}
		result.Operations++
		callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		pressures, stop, err := c.collectNodes(callCtx)
		cancel()
		if err != nil {
			return result, err
		}
		if stop {
			result.Partial = true
		}
		result.NodePressures = append(result.NodePressures, pressures...)
		progress(diagnostic.CollectProgress{
			Collected: total, Pending: 0, Denied: denied,
			Operations: result.Operations, Domain: diagnostic.DomainWorkload,
		})
	}
	return result, nil
}

// collectPersistentVolumes lists cluster-scoped PVs through the authorized
// collection path within a bounded page. A 401 aborts; a 429 or a truncated page
// stops collection (partial); a 403 leaves PVs uncollected so S1 stays incomplete
// rather than inferring absence. PVs carry no secret data.
func (c *environmentCollector) collectPersistentVolumes(ctx context.Context) ([]resources.PersistentVolumeDTO, bool, error) {
	result, err := c.listPVs(ctx)
	if err != nil {
		switch resources.ErrorCodeOf(err) {
		case resources.CodeAuthenticationUnavailable:
			return nil, false, err
		case resources.CodeRateLimited:
			return nil, true, nil
		case resources.CodeForbidden:
			return nil, false, nil
		default:
			return nil, true, nil
		}
	}
	return result.Items, !result.Page.Complete || result.Page.Truncated, nil
}

// collectPDBs lists PodDisruptionBudgets through the authorized collection path
// within a bounded page. Same error contract as PV collection: 401 aborts, 429 or
// a truncated page stops (partial), 403 leaves PDBs uncollected so E2 stays
// incomplete rather than inferring absence.
func (c *environmentCollector) collectPDBs(ctx context.Context) ([]resources.PodDisruptionBudgetDTO, bool, error) {
	result, err := c.listPDBs(ctx)
	if err != nil {
		switch resources.ErrorCodeOf(err) {
		case resources.CodeAuthenticationUnavailable:
			return nil, false, err
		case resources.CodeRateLimited:
			return nil, true, nil
		case resources.CodeForbidden:
			return nil, false, nil
		default:
			return nil, true, nil
		}
	}
	return result.Items, !result.Page.Complete || result.Page.Truncated, nil
}

// collectHPAs lists HorizontalPodAutoscalers through the authorized collection
// path within a bounded page. Same error contract as PV/PDB collection: 401
// aborts, 429 or a truncated page stops (partial), 403 leaves HPAs uncollected so
// W5 stays silent rather than inferring absence.
func (c *environmentCollector) collectHPAs(ctx context.Context) ([]resources.HorizontalPodAutoscalerDTO, bool, error) {
	result, err := c.listHPAs(ctx)
	if err != nil {
		switch resources.ErrorCodeOf(err) {
		case resources.CodeAuthenticationUnavailable:
			return nil, false, err
		case resources.CodeRateLimited:
			return nil, true, nil
		case resources.CodeForbidden:
			return nil, false, nil
		default:
			return nil, true, nil
		}
	}
	return result.Items, !result.Page.Complete || result.Page.Truncated, nil
}

// collectGateways lists Gateway API resources through the authorized collection
// path within a bounded page. Same error contract as the other supplemental
// collections: 401 aborts, 429 or a truncated page stops (partial), 403 leaves
// Gateways uncollected so N3 stays silent rather than inferring absence. An
// unserved Gateway API CRD (feature unavailable) is treated as uncollected, not
// an error.
func (c *environmentCollector) collectGateways(ctx context.Context) ([]resources.GatewayDTO, bool, error) {
	result, err := c.listGateways(ctx)
	if err != nil {
		switch resources.ErrorCodeOf(err) {
		case resources.CodeAuthenticationUnavailable:
			return nil, false, err
		case resources.CodeRateLimited:
			return nil, true, nil
		case resources.CodeForbidden, resources.CodeFeatureUnavailable:
			return nil, false, nil
		default:
			return nil, true, nil
		}
	}
	return result.Items, !result.Page.Complete || result.Page.Truncated, nil
}

// collectResourceQuotas lists ResourceQuotas through the authorized collection
// path within a bounded page. Same error contract as the other supplemental
// collections: 401 aborts, 429 or a truncated page stops (partial), 403 leaves
// quotas uncollected so E2 stays silent rather than inferring absence.
func (c *environmentCollector) collectResourceQuotas(ctx context.Context) ([]resources.ResourceQuotaDTO, bool, error) {
	result, err := c.listResourceQuotas(ctx)
	if err != nil {
		switch resources.ErrorCodeOf(err) {
		case resources.CodeAuthenticationUnavailable:
			return nil, false, err
		case resources.CodeRateLimited:
			return nil, true, nil
		case resources.CodeForbidden:
			return nil, false, nil
		default:
			return nil, true, nil
		}
	}
	return result.Items, !result.Page.Complete || result.Page.Truncated, nil
}

// collectNamespaces lists namespaces through the authorized unary path within a
// bounded page. Same error contract as the other supplemental collections: 401
// aborts, 429 or a truncated page stops (partial), 403 leaves namespaces
// uncollected so E2 stays silent rather than inferring absence.
func (c *environmentCollector) collectNamespaces(ctx context.Context) ([]resources.NamespaceDTO, bool, error) {
	items, truncated, err := c.listNamespaces(ctx)
	if err != nil {
		switch resources.ErrorCodeOf(err) {
		case resources.CodeAuthenticationUnavailable:
			return nil, false, err
		case resources.CodeRateLimited:
			return nil, true, nil
		case resources.CodeForbidden:
			return nil, false, nil
		default:
			return nil, true, nil
		}
	}
	return items, truncated, nil
}

// collectHTTPRoutes lists HTTPRoutes through the authorized Gateway collection
// path within a bounded page. Same error contract as collectGateways: 401 aborts,
// 429 or a truncated page stops (partial), 403 or an unserved CRD leaves routes
// uncollected so N3 stays silent rather than inferring absence.
func (c *environmentCollector) collectHTTPRoutes(ctx context.Context) ([]resources.GatewayDTO, bool, error) {
	result, err := c.listHTTPRoutes(ctx)
	if err != nil {
		switch resources.ErrorCodeOf(err) {
		case resources.CodeAuthenticationUnavailable:
			return nil, false, err
		case resources.CodeRateLimited:
			return nil, true, nil
		case resources.CodeForbidden, resources.CodeFeatureUnavailable:
			return nil, false, nil
		default:
			return nil, true, nil
		}
	}
	return result.Items, !result.Page.Complete || result.Page.Truncated, nil
}

// collectIngressTLS projects internal-only Ingress TLS secret references. Same
// error contract as the other supplemental collections: 401 aborts, 429 or a
// truncated page stops (partial), 403 leaves refs uncollected so the secret
// inventory stays incomplete rather than inferring absence.
func (c *environmentCollector) collectIngressTLS(ctx context.Context) ([]resources.TLSSecretRef, bool, error) {
	refs, truncated, err := c.listIngressTLS(ctx)
	if err != nil {
		switch resources.ErrorCodeOf(err) {
		case resources.CodeAuthenticationUnavailable:
			return nil, false, err
		case resources.CodeRateLimited:
			return nil, true, nil
		case resources.CodeForbidden:
			return nil, false, nil
		default:
			return nil, true, nil
		}
	}
	return refs, truncated, nil
}

// collectGatewayTLS projects internal-only Gateway listener TLS certificateRefs.
// Same error contract as collectIngressTLS; an unserved Gateway API CRD
// (FeatureUnavailable) leaves refs uncollected rather than erroring.
func (c *environmentCollector) collectGatewayTLS(ctx context.Context) ([]resources.TLSSecretRef, bool, error) {
	refs, truncated, err := c.listGatewayTLS(ctx)
	if err != nil {
		switch resources.ErrorCodeOf(err) {
		case resources.CodeAuthenticationUnavailable:
			return nil, false, err
		case resources.CodeRateLimited:
			return nil, true, nil
		case resources.CodeForbidden, resources.CodeFeatureUnavailable:
			return nil, false, nil
		default:
			return nil, true, nil
		}
	}
	return refs, truncated, nil
}

// collectNodes projects internal-only Node pressure conditions, collected only
// when expressly authorized. Same error contract as the other supplemental
// collections: 401 aborts, 429 or a truncated page stops (partial), 403 leaves
// pressures uncollected so E2 stays silent rather than inferring absence.
func (c *environmentCollector) collectNodes(ctx context.Context) ([]resources.NodePressure, bool, error) {
	pressures, truncated, err := c.listNodes(ctx)
	if err != nil {
		switch resources.ErrorCodeOf(err) {
		case resources.CodeAuthenticationUnavailable:
			return nil, false, err
		case resources.CodeRateLimited:
			return nil, true, nil
		case resources.CodeForbidden:
			return nil, false, nil
		default:
			return nil, true, nil
		}
	}
	return pressures, truncated, nil
}

// verify performs one authorized metadata-only GET and maps the outcome. The
// boolean stop reports a server rate limit (collection must stop). The error is
// non-nil only for a 401, which aborts the collection.
func (c *environmentCollector) verify(ctx context.Context, ref diagnostic.PendingRef) (diagnostic.VerifyOutcome, bool, error) {
	err := c.get(ctx, ref)
	if err == nil {
		return diagnostic.VerifyPresent, false, nil
	}
	switch resources.ErrorCodeOf(err) {
	case resources.CodeNotFound:
		return diagnostic.VerifyAbsent, false, nil
	case resources.CodeForbidden:
		return diagnostic.VerifyDenied, false, nil
	case resources.CodeAuthenticationUnavailable:
		return "", false, err
	case resources.CodeRateLimited:
		return "", true, nil
	default:
		return diagnostic.VerifyUnknown, false, nil
	}
}

// configMapMetadataGet reads only ConfigMap metadata through the metadata client
// (PartialObjectMetadata negotiation), never the typed client that would return
// data. Authorization uses the same get boundary as the rest of the runtime; the
// real GET remains the boundary when SSAR is unavailable.
func (c *environmentCollector) configMapMetadataGet(ctx context.Context, namespace, name string) error {
	origin := resources.Origin{Namespace: namespace, Version: "v1", Resource: "configmaps"}
	if err := c.backend.authorizeGet(ctx, c.binding, origin, name); err != nil {
		return err
	}
	requestContext, cancel, clients, err := c.backend.unary(ctx, c.binding)
	if err != nil {
		return err
	}
	defer cancel()
	_, err = clients.metadata.Resource(schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}).Namespace(namespace).Get(requestContext, name, metav1.GetOptions{})
	if err != nil {
		mapped := mapMetadataError(err, "ConfigMap metadata is unavailable.")
		c.backend.recoverReadAuthentication(c.binding, mapped)
		return mapped
	}
	return nil
}
