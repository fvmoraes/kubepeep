package handlers

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/fvmoraes/kubepeep/internal/api"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	resourcecore "github.com/fvmoraes/kubepeep/internal/services/resources"
	pathvalidation "k8s.io/apimachinery/pkg/api/validation/path"
)

type DynamicResourceService interface {
	DiscoverResources(context.Context, namespaces.SelectionBinding, bool) (resourcecore.ResourceDiscoveryDTO, error)
	ListDynamicResources(context.Context, namespaces.SelectionBinding, namespaces.ScopeResolution, resourcecore.DynamicResource, resourcecore.ListOptions, *resourcecore.CompositeCursor[resourcecore.DynamicRow]) (resourcecore.ListResult[resourcecore.DynamicRow], error)
	GetDynamicResource(context.Context, namespaces.SelectionBinding, namespaces.ScopeResolution, resourcecore.DynamicResource, string, string) (resourcecore.DynamicRow, error)
	GetDynamicYAML(context.Context, namespaces.SelectionBinding, namespaces.ScopeResolution, resourcecore.DynamicResource, string, string) (resourcecore.DynamicDocument, error)
}

func (handler *Resources) dynamicService(w http.ResponseWriter, r *http.Request) (DynamicResourceService, bool) {
	service, ok := handler.service.(DynamicResourceService)
	if !ok {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "Dynamic resource views are unavailable.", nil, nil))
	}
	return service, ok
}
func dynamicTarget(r *http.Request) (resourcecore.DynamicResource, error) {
	group := r.PathValue("group")
	if group == "_" {
		group = ""
	}
	target := resourcecore.DynamicResource{Group: group, Version: r.PathValue("version"), Resource: r.PathValue("resource"), Namespaced: r.PathValue("scope") == "n"}
	if !target.Valid() || (r.PathValue("scope") != "n" && r.PathValue("scope") != "c") {
		return target, validationHTTPError("The resource identity is invalid.", nil)
	}
	return target, nil
}

// cachedDiscoveryService is the non-blocking read path of the catalog. It
// answers from memory or disk and starts a background revalidation.
type cachedDiscoveryService interface {
	CachedDiscovery(context.Context, namespaces.SelectionBinding) resourcecore.ResourceDiscoveryDTO
}

// ResourceDiscovery serves the API resource catalog.
//
//	GET /resource-discovery            cached catalog, never waits for the cluster
//	GET /resource-discovery?wait=true  waits only when nothing is cached yet
//	GET /resource-discovery?refresh=true  forces a sync and waits for it
//
// The response always says how old the catalog is (syncedAt, fresh, origin) and
// whether a sync is running, so stale data is never presented as current.
func (handler *Resources) ResourceDiscovery(w http.ResponseWriter, r *http.Request) {
	service, ok := handler.dynamicService(w, r)
	if !ok {
		return
	}
	values := r.URL.Query()
	for key, list := range values {
		if (key != "refresh" && key != "wait") || len(list) != 1 || list[0] != "true" {
			api.WriteError(w, r, validationHTTPError("Only refresh=true and wait=true are supported.", nil))
			return
		}
	}
	binding, _, err := handler.clusterSelection()
	if err != nil {
		api.WriteError(w, r, err)
		return
	}
	refresh, wait := values.Get("refresh") == "true", values.Get("wait") == "true"
	var result resourcecore.ResourceDiscoveryDTO
	if cached, ok := service.(cachedDiscoveryService); ok && !refresh && !wait {
		result = cached.CachedDiscovery(r.Context(), binding)
	} else if result, err = service.DiscoverResources(r.Context(), binding, refresh); err != nil {
		api.WriteError(w, r, resourceHTTPError(err))
		return
	}
	noStore(w)
	handler.writeJSONIfCurrent(w, r, binding, map[string]any{"data": result, "meta": map[string]any{"generation": binding.Generation}})
}

func (handler *Resources) DynamicList(w http.ResponseWriter, r *http.Request) {
	service, ok := handler.dynamicService(w, r)
	if !ok {
		return
	}
	target, err := dynamicTarget(r)
	if err != nil {
		api.WriteError(w, r, err)
		return
	}
	call := func(ctx context.Context, b namespaces.SelectionBinding, s namespaces.ScopeResolution, o resourcecore.ListOptions, c *resourcecore.CompositeCursor[resourcecore.DynamicRow]) (resourcecore.ListResult[resourcecore.DynamicRow], error) {
		return service.ListDynamicResources(ctx, b, s, target, o, c)
	}
	if target.Namespaced {
		handleList(handler, w, r, target.Collection(), call)
	} else {
		handleClusterList(handler, w, r, target.Collection(), call)
	}
}
func (handler *Resources) DynamicDetail(w http.ResponseWriter, r *http.Request) {
	handler.dynamicDetail(w, r, false)
}
func (handler *Resources) DynamicYAML(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	handler.dynamicDetail(w, r, true)
}
func (handler *Resources) dynamicDetail(w http.ResponseWriter, r *http.Request, document bool) {
	service, ok := handler.dynamicService(w, r)
	if !ok {
		return
	}
	target, err := dynamicTarget(r)
	if err != nil {
		api.WriteError(w, r, err)
		return
	}
	if err := validateDetailRequest(r); err != nil {
		api.WriteError(w, r, err)
		return
	}
	binding, resolution, err := handler.clusterSelection()
	if target.Namespaced {
		binding, resolution, err = handler.activeSelection()
	}
	if err != nil {
		api.WriteError(w, r, err)
		return
	}
	namespace, name := r.PathValue("namespace"), r.PathValue("name")
	if name == "" || len(name) > 1024 || len(pathvalidation.IsValidPathSegmentName(name)) > 0 || strings.ContainsAny(name, "?#") {
		api.WriteError(w, r, validationHTTPError("The resource name is invalid.", nil))
		return
	}
	if target.Namespaced {
		if _, err := resourcecore.ResolveNamespaces(resolution.Namespaces, []string{namespace}); err != nil {
			api.WriteError(w, r, resourceHTTPError(err))
			return
		}
	} else {
		if namespace != "_" {
			api.WriteError(w, r, validationHTTPError("Cluster resources use the cluster namespace marker.", nil))
			return
		}
		namespace = ""
	}
	var result any
	if document {
		result, err = service.GetDynamicYAML(r.Context(), binding, resolution, target, namespace, name)
	} else {
		result, err = service.GetDynamicResource(r.Context(), binding, resolution, target, namespace, name)
	}
	if err != nil {
		api.WriteError(w, r, resourceHTTPError(err))
		return
	}
	handler.writeJSONIfCurrent(w, r, binding, map[string]any{"data": result, "meta": map[string]any{"generation": binding.Generation, "collectedAt": handler.now().UTC().Format(time.RFC3339Nano)}})
}
