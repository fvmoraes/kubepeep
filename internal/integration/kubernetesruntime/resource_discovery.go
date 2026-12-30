package kubernetesruntime

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	kubeadapter "github.com/fvmoraes/kubepeep/internal/adapters/kubernetes"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
	"github.com/fvmoraes/kubepeep/internal/throttle"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	// maximumLegacyGroupVersions bounds the per group version fallback sweep.
	maximumLegacyGroupVersions = 512
	legacyDiscoveryWorkers     = 4
)

// discoveryStore returns the shared catalog store, creating a memory-only one
// for a backend built without options (tests and tools).
func (backend *ResourceBackend) discoveryStore() *resources.DiscoveryStore {
	backend.discoveryOnce.Do(func() {
		if backend.discovery == nil {
			backend.discovery = resources.NewDiscoveryStore(resources.DiscoveryStoreConfig{})
		}
	})
	return backend.discovery
}

// discoveryKey identifies the cluster and caller, not the selection
// generation: the served API surface does not change when the user changes
// namespace scope, so the catalog must survive that. A different context,
// cluster or credential identity always yields a different key.
func (backend *ResourceBackend) discoveryKey(binding namespaces.SelectionBinding) string {
	if backend.runtime != nil {
		if identity, ok := backend.runtime.IdentityKey(binding); ok {
			return "identity:" + identity
		}
	}
	digest := sha256.Sum256(fmt.Appendf(nil, "%d\x00%s\x00%s", binding.ClusterProfileID, binding.Context, binding.Cluster))
	return fmt.Sprintf("binding:%x", digest)
}

// discoveryLoader builds the loader for one binding. Background syncs run at
// the lowest throttle priority so they never delay a user-requested call.
func (backend *ResourceBackend) discoveryLoader(binding namespaces.SelectionBinding, class throttle.Class) resources.DiscoveryLoader {
	return func(ctx context.Context) (resources.DiscoveryCatalog, error) {
		return backend.loadDiscoveryCatalog(throttle.WithThrottleClass(ctx, class), binding)
	}
}

// WarmDiscovery starts a background sync when the catalog for this cluster is
// missing or stale. It never blocks and is safe to call on every activation.
func (backend *ResourceBackend) WarmDiscovery(binding namespaces.SelectionBinding) {
	if backend == nil || binding.ClusterProfileID <= 0 || binding.Context == "" || binding.Generation == "" {
		return
	}
	backend.discoveryStore().Ensure(backend.discoveryKey(binding), backend.discoveryLoader(binding, throttle.Background))
}

// InvalidateDiscovery marks the catalog stale after an operation that can
// change the served APIs, such as deleting a CustomResourceDefinition. Readers
// keep the last valid catalog while it is revalidated.
func (backend *ResourceBackend) InvalidateDiscovery(binding namespaces.SelectionBinding) {
	if backend == nil {
		return
	}
	store := backend.discoveryStore()
	key := backend.discoveryKey(binding)
	store.Invalidate(key)
	store.Ensure(key, backend.discoveryLoader(binding, throttle.Background))
}

// LookupDeletable resolves a discovered resource from the cached catalog, with
// no network call, and reports whether the API server offers the delete verb.
// It implements the catalog the bulk delete uses for custom resources; a stale
// catalog still answers, and a miss only starts a background revalidation.
func (backend *ResourceBackend) LookupDeletable(binding namespaces.SelectionBinding, group, version, resource string, namespaced bool) (kind string, canDelete bool, found bool) {
	store := backend.discoveryStore()
	key := backend.discoveryKey(binding)
	store.Ensure(key, backend.discoveryLoader(binding, throttle.Background))
	entry, ok := store.Find(key, resources.DynamicResource{Group: group, Version: version, Resource: resource, Namespaced: namespaced})
	if !ok {
		return "", false, false
	}
	return entry.Kind, entry.CanDelete(), true
}

// InvalidateAfterDelete marks the catalog stale after a delete that can change
// the served APIs, such as a CustomResourceDefinition.
func (backend *ResourceBackend) InvalidateAfterDelete(binding namespaces.SelectionBinding) {
	backend.InvalidateDiscovery(binding)
}

// CachedDiscovery answers from memory or disk without any network call and
// starts a background revalidation when the catalog is not fresh. It reports
// exactly how old the data is, so stale data is never shown as current.
func (backend *ResourceBackend) CachedDiscovery(_ context.Context, binding namespaces.SelectionBinding) resources.ResourceDiscoveryDTO {
	store := backend.discoveryStore()
	key := backend.discoveryKey(binding)
	store.Ensure(key, backend.discoveryLoader(binding, throttle.Background))
	return store.Snapshot(key).DTO()
}

// DiscoverResources returns the catalog. With refresh it forces a sync and
// waits for it; otherwise it serves the cached catalog at once and only waits
// when nothing is cached yet. When a forced sync fails but a previous catalog
// exists, that catalog is returned together with LastError instead of an error.
func (backend *ResourceBackend) DiscoverResources(ctx context.Context, binding namespaces.SelectionBinding, refresh bool) (resources.ResourceDiscoveryDTO, error) {
	store := backend.discoveryStore()
	key := backend.discoveryKey(binding)
	if !refresh {
		snapshot := store.Snapshot(key)
		if snapshot.Loaded {
			if !snapshot.Fresh {
				store.Ensure(key, backend.discoveryLoader(binding, throttle.Background))
			}
			return snapshot.DTO(), nil
		}
	}
	snapshot, err := store.Sync(ctx, key, backend.discoveryLoader(binding, throttle.Interactive))
	if err != nil {
		if snapshot.Loaded && ctx.Err() == nil {
			return snapshot.DTO(), nil
		}
		return resources.ResourceDiscoveryDTO{}, err
	}
	return snapshot.DTO(), nil
}

// loadDiscoveryCatalog performs one remote sync. It reads /api and /apis once
// each; with Aggregated Discovery that is the whole catalog. Only a server
// without it falls back to one request per served group version.
func (backend *ResourceBackend) loadDiscoveryCatalog(ctx context.Context, binding namespaces.SelectionBinding) (resources.DiscoveryCatalog, error) {
	request, cancel, clients, err := backend.unary(ctx, binding)
	if err != nil {
		return resources.DiscoveryCatalog{}, err
	}
	defer cancel()
	if clients.views == nil {
		return resources.DiscoveryCatalog{}, resourceDomain(resources.CodeFeatureUnavailable, "Resource discovery is unavailable.", nil)
	}
	served, err := clients.views.ReadDiscovery(request)
	if err != nil {
		mapped := mapResourceError(err)
		backend.recoverReadAuthentication(binding, mapped)
		return resources.DiscoveryCatalog{}, mapped
	}
	catalog := resources.DiscoveryCatalog{Resources: []resources.DiscoveredResource{}, Failures: []resources.DiscoveryFailure{}, Source: "legacy"}
	if served.Aggregated {
		catalog.Source = "aggregated"
	}
	for gv := range served.Failed {
		catalog.Failures = append(catalog.Failures, resources.DiscoveryFailure{GroupVersion: gv.String(), Code: string(resources.CodeClusterUnavailable), Message: "This API group version is unavailable on the server."})
	}
	versions := served.Served
	if len(versions) > maximumLegacyGroupVersions && !served.Aggregated {
		versions = versions[:maximumLegacyGroupVersions]
		catalog.Truncated = true
	}
	lists := make(map[schema.GroupVersion]*metav1.APIResourceList, len(versions))
	if served.Aggregated {
		lists = served.Resources
	} else {
		sweepGroupVersions(request, backend, binding, clients, versions, lists, &catalog)
		if err := request.Err(); err != nil {
			return resources.DiscoveryCatalog{}, mapResourceError(err)
		}
	}
	preferred := make(map[schema.GroupVersion]bool, len(versions))
	for _, version := range served.Served {
		preferred[version.GroupVersion] = version.Preferred
	}
	ordered := append([]kubeadapter.ServedGroupVersion(nil), served.Served...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Preferred && !ordered[j].Preferred })
	seen := map[resources.Collection]bool{}
	for _, version := range ordered {
		gv := version.GroupVersion
		list := lists[gv]
		if list == nil {
			continue
		}
		for _, item := range list.APIResources {
			resource, ok := discoveredViewResource(gv, item)
			if !ok {
				continue
			}
			resource.Preferred = preferred[gv]
			if seen[resource.Collection()] {
				continue
			}
			seen[resource.Collection()] = true
			if len(catalog.Resources) >= resources.MaximumDiscoveredResources {
				catalog.Truncated = true
				continue
			}
			catalog.Resources = append(catalog.Resources, discoveredWithVerbs(resource, item.Verbs))
		}
	}
	if len(catalog.Failures) > resources.MaximumDiscoveryFailures {
		catalog.Failures = catalog.Failures[:resources.MaximumDiscoveryFailures]
	}
	sort.Slice(catalog.Failures, func(i, j int) bool { return catalog.Failures[i].GroupVersion < catalog.Failures[j].GroupVersion })
	if len(catalog.Resources) == 0 && len(catalog.Failures) > 0 {
		return resources.DiscoveryCatalog{}, resourceDomain(resources.CodeClusterUnavailable, "No API resources could be discovered.", nil)
	}
	return catalog, nil
}

func discoveredWithVerbs(resource resources.DynamicResource, verbs metav1.Verbs) resources.DiscoveredResource {
	discovered := resources.DiscoveredResource{DynamicResource: resource}
	for _, verb := range verbs {
		if len(discovered.Verbs) >= 16 {
			break
		}
		if (resources.DynamicResource{Version: "v1", Resource: verb}).Valid() {
			discovered.Verbs = append(discovered.Verbs, verb)
		}
	}
	return discovered
}

// sweepGroupVersions is the conventional-discovery fallback: one GET per served
// group version through a small worker pool. Failures stay per group version.
func sweepGroupVersions(ctx context.Context, backend *ResourceBackend, binding namespaces.SelectionBinding, clients resourceClientSet, versions []kubeadapter.ServedGroupVersion, lists map[schema.GroupVersion]*metav1.APIResourceList, catalog *resources.DiscoveryCatalog) {
	type fetched struct {
		list *metav1.APIResourceList
		err  error
	}
	results := make([]fetched, len(versions))
	jobs := make(chan int)
	var wg sync.WaitGroup
	var retained atomic.Int32
	var overflow atomic.Bool
	for range legacyDiscoveryWorkers {
		wg.Go(func() {
			for index := range jobs {
				gv := versions[index].GroupVersion
				check := resources.DynamicResource{Group: gv.Group, Version: gv.Version, Resource: "resources"}
				if !check.Valid() {
					results[index].err = fmt.Errorf("invalid discovery group version")
					continue
				}
				path := "/apis/" + gv.String()
				if gv.Group == "" {
					path = "/api/" + gv.Version
				}
				var list metav1.APIResourceList
				if err := clients.views.JSONLimited(ctx, path, url.Values{}, "application/json", &list, 2<<20); err != nil {
					results[index].err = err
					continue
				}
				if retained.Add(int32(len(list.APIResources))) > resources.MaximumDiscoveredResources*4 {
					overflow.Store(true)
					continue
				}
				results[index].list = &list
			}
		})
	}
	// Preferred versions first, so a truncated sweep keeps the most useful ones.
	order := make([]int, len(versions))
	for index := range order {
		order[index] = index
	}
	sort.SliceStable(order, func(i, j int) bool { return versions[order[i]].Preferred && !versions[order[j]].Preferred })
	for _, index := range order {
		select {
		case jobs <- index:
		case <-ctx.Done():
			close(jobs)
			wg.Wait()
			return
		}
	}
	close(jobs)
	wg.Wait()
	if overflow.Load() {
		catalog.Truncated = true
	}
	for index, result := range results {
		gv := versions[index].GroupVersion
		if result.err != nil {
			mapped := mapResourceError(result.err)
			backend.recoverReadAuthentication(binding, mapped)
			catalog.Failures = append(catalog.Failures, resources.DiscoveryFailure{GroupVersion: gv.String(), Code: string(resources.ErrorCodeOf(mapped)), Message: resources.PublicMessage(mapped)})
			continue
		}
		if result.list != nil {
			lists[gv] = result.list
		}
	}
}

func hasVerb(verbs metav1.Verbs, verb string) bool {
	for _, item := range verbs {
		if item == verb {
			return true
		}
	}
	return false
}

func discoveredViewResource(gv schema.GroupVersion, item metav1.APIResource) (resources.DynamicResource, bool) {
	resource := resources.DynamicResource{Group: gv.Group, Version: gv.Version, Resource: item.Name, Kind: item.Kind, Namespaced: item.Namespaced}
	if !resource.Valid() || len(item.Kind) == 0 || len(item.Kind) > 128 || strings.ContainsAny(item.Kind, " /\\:.") || !hasVerb(item.Verbs, "list") || !hasVerb(item.Verbs, "get") {
		return resource, false
	}
	for _, short := range item.ShortNames {
		if len(resource.ShortNames) >= 16 {
			break
		}
		if (resources.DynamicResource{Version: gv.Version, Resource: short}).Valid() {
			resource.ShortNames = append(resource.ShortNames, short)
		}
	}
	return resource, true
}

func matchDiscoveredResource(catalog resources.ResourceDiscoveryDTO, target resources.DynamicResource) (resources.DynamicResource, bool) {
	for _, candidate := range catalog.Resources {
		if candidate.Collection() == target.Collection() {
			return candidate, true
		}
	}
	return target, false
}

func servedGroupVersionPath(target resources.DynamicResource) string {
	if target.Group == "" {
		return "/api/" + target.Version
	}
	return "/apis/" + target.Group + "/" + target.Version
}

// resolveFromServedGroupVersion asks the single API path that the target's own
// identity names. It is the last resort before a full catalog sync.
func (backend *ResourceBackend) resolveFromServedGroupVersion(ctx context.Context, binding namespaces.SelectionBinding, target resources.DynamicResource) (resources.DynamicResource, error) {
	request, cancel, clients, err := backend.unary(ctx, binding)
	if err != nil {
		return target, err
	}
	defer cancel()
	if clients.views == nil {
		return target, resourceDomain(resources.CodeFeatureUnavailable, "Resource discovery is unavailable.", nil)
	}
	var list metav1.APIResourceList
	if err := clients.views.JSONLimited(request, servedGroupVersionPath(target), url.Values{}, "application/json", &list, 2<<20); err != nil {
		mapped := mapResourceError(err)
		backend.recoverReadAuthentication(binding, mapped)
		return target, mapped
	}
	for _, item := range list.APIResources {
		candidate, ok := discoveredViewResource(schema.GroupVersion{Group: target.Group, Version: target.Version}, item)
		if ok && candidate.Collection() == target.Collection() {
			return candidate, nil
		}
	}
	return target, resourceDomain(resources.CodeFeatureUnavailable, "This resource or API version is not available in the active cluster. Refresh the resource catalog and add the served version.", nil)
}

// resolveDynamicResource answers from the cached catalog (memory, then disk,
// stale or not) without any request. The identity already names its group
// version, so a catalog miss costs one request to that group version before the
// full sync is attempted. A stale catalog is revalidated in the background.
func (backend *ResourceBackend) resolveDynamicResource(ctx context.Context, binding namespaces.SelectionBinding, target resources.DynamicResource) (resources.DynamicResource, error) {
	if !target.Valid() {
		return target, resourceDomain(resources.CodeValidationFailed, "Invalid resource identity.", nil)
	}
	store := backend.discoveryStore()
	key := backend.discoveryKey(binding)
	if found, ok := store.Find(key, target); ok {
		store.Ensure(key, backend.discoveryLoader(binding, throttle.Background))
		return found.DynamicResource, nil
	}
	resolved, err := backend.resolveFromServedGroupVersion(ctx, binding, target)
	if err == nil {
		return resolved, nil
	}
	if ctx.Err() != nil || resources.ErrorCodeOf(err) == resources.CodeAuthenticationUnavailable {
		return target, err
	}
	catalog, discoverErr := backend.DiscoverResources(ctx, binding, false)
	if discoverErr != nil && (ctx.Err() != nil || resources.ErrorCodeOf(discoverErr) == resources.CodeAuthenticationUnavailable) {
		return target, discoverErr
	}
	if candidate, found := matchDiscoveredResource(catalog, target); found {
		return candidate, nil
	}
	// Report why the target's own group-version could not serve it, not that
	// the catalog also failed to place it.
	return target, err
}
