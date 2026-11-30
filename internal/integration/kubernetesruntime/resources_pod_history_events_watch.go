package kubernetesruntime

import (
	"context"

	"github.com/fvmoraes/kubepeep/internal/services/authorization"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func (backend *ResourceBackend) historyEventOrigins(ctx context.Context, binding namespaces.SelectionBinding, scope namespaces.ScopeResolution) ([]historyWatchOrigin, func(context.Context) bool) {
	coreTopic := []resources.Topic{resources.TopicEvents}
	// The ordinary Events watch can be shared by the history collector and UI.
	if effective, err := backend.AuthorizeTopics(ctx, binding, scope, coreTopic); err == nil {
		return historyWatchOrigins(effective, resources.TopicGVRs(resources.TopicEvents)), func(ctx context.Context) bool {
			return backend.ReauthorizeTopics(ctx, binding, effective, coreTopic) == nil
		}
	}
	modern := resources.HistoryEventsV1
	if (scope.PreferGlobal || len(scope.Namespaces) > 1) && backend.historyWatchGrant(ctx, binding, "", modern, false) {
		effective := scope
		effective.PreferGlobal, effective.Namespaces = true, []string{""}
		return historyWatchOrigins(effective, []schema.GroupVersionResource{modern}), func(ctx context.Context) bool {
			return backend.historyWatchGrant(ctx, binding, "", modern, true)
		}
	}
	// Scoped identities may use different Events API groups in different
	// namespaces. Select only one watch for each authorized namespace.
	var origins []historyWatchOrigin
	if len(scope.Namespaces) <= min(resources.MaximumNamespaces, maximumWatchFanout) {
		core := resources.TopicGVRs(resources.TopicEvents)[0]
		for _, namespace := range scope.Namespaces {
			gvr := core
			if !backend.historyWatchGrant(ctx, binding, namespace, core, false) {
				gvr = modern
				if !backend.historyWatchGrant(ctx, binding, namespace, modern, false) {
					continue
				}
			}
			effective := scope
			effective.PreferGlobal, effective.Namespaces = namespace == "", []string{namespace}
			origins = append(origins, historyWatchOrigin{scope: effective, gvr: gvr, namespace: namespace})
		}
	}
	return origins, func(ctx context.Context) bool {
		for _, origin := range origins {
			if !backend.historyWatchGrant(ctx, binding, origin.namespace, origin.gvr, true) {
				return false
			}
		}
		return true
	}
}

func (backend *ResourceBackend) historyWatchGrant(ctx context.Context, binding namespaces.SelectionBinding, namespace string, gvr schema.GroupVersionResource, refresh bool) bool {
	if backend.authorizer == nil {
		return false
	}
	review := backend.authorizer.Check
	if refresher, ok := backend.authorizer.(resources.AuthorizationRefresher); ok && refresh {
		review = refresher.Refresh
	}
	for _, verb := range []string{"list", "watch"} {
		if review(ctx, authorization.Key{Generation: binding.Generation, Namespace: namespace, APIGroup: gvr.Group, Resource: gvr.Resource, Verb: verb}).Decision != authorization.DecisionAllowed {
			return false
		}
	}
	return true
}
