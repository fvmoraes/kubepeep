package actions

import (
	"context"
	"net/http"

	"github.com/fvmoraes/kubepeep/internal/services/authorization"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
)

// ActionDeleteResource deletes one registered configuration object (ConfigMap or
// Secret) with optimistic preconditions. It is distinct from the workload delete
// action and is intentionally limited to the configuration collections.
const ActionDeleteResource Action = "deleteResource"

// deletableResourceCollections limits the generic resource delete to the
// configuration collections exposed for bulk deletion. Other registered
// resources keep their existing, dedicated action paths.
var deletableResourceCollections = map[string]bool{
	"configmaps": true,
	"secrets":    true,
}

// ResourceDeleteRequest deletes one ConfigMap or Secret with optimistic
// preconditions (UID and resourceVersion).
type ResourceDeleteRequest struct {
	Confirmation
	ExpectedUID             string `json:"expectedUid"`
	ExpectedResourceVersion string `json:"expectedResourceVersion"`
}

// ResourceDeleteCommand carries the validated delete to the adapter.
type ResourceDeleteCommand struct {
	Target                  MutationTarget
	Collection              string
	ExpectedUID             string
	ExpectedResourceVersion string
}

// ResourceDeleteAdapter is implemented by the runtime adapter to delete one
// registered configuration object.
type ResourceDeleteAdapter interface {
	DeleteResource(context.Context, ResourceDeleteCommand) (MutationResult, error)
}

// DeleteResource removes one ConfigMap or Secret after authorization and
// optimistic precondition checks. It mirrors the generic YAML update path:
// registered-target validation, namespace scope, confirmation matching the
// active selection/generation, and a guarded mutation. Secrets are deleted
// exactly like any other object; no Secret data is read or logged here.
func (s *Service) DeleteResource(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, route RouteTarget, request ResourceDeleteRequest) (result ActionAcceptedDTO, returnedErr error) {
	if err := validateContext(ctx); err != nil {
		return result, err
	}
	if !deletableResourceCollections[route.Kind] {
		return result, validationError(FieldViolation{Field: "path.kind", Rule: "configmaps_or_secrets"})
	}
	resource, err := yamlResource(binding, resolution, route)
	if err != nil {
		return result, err
	}
	if err := validateConfirmation(binding, route, request.Confirmation, ActionDeleteResource, ConsequenceDeleteResource, route.Kind, resource.Kind); err != nil {
		return result, err
	}
	if err := validateOpaquePrecondition("expectedUid", request.ExpectedUID); err != nil {
		return result, err
	}
	if err := validateOpaquePrecondition("expectedResourceVersion", request.ExpectedResourceVersion); err != nil {
		return result, err
	}
	adapter, ok := s.adapter.(ResourceDeleteAdapter)
	if !ok {
		return result, publicError(CodeInternal, http.StatusNotImplemented, false, nil)
	}
	target := mutationTarget(binding, request.Target)
	started := s.clock.Now().UTC()
	defer func() { recordAudit(ctx, s.audit, s.clock, started, "delete_resource", target, returnedErr) }()
	err = s.guarded(ctx, binding.Generation, yamlKey(binding, route, resource, "delete"), authorization.OperationMutation, func(operationContext context.Context) error {
		_, deleteErr := adapter.DeleteResource(operationContext, ResourceDeleteCommand{Target: target, Collection: route.Kind, ExpectedUID: request.ExpectedUID, ExpectedResourceVersion: request.ExpectedResourceVersion})
		return deleteErr
	})
	if err != nil {
		return result, err
	}
	return ActionAcceptedDTO{Accepted: true, Action: ActionDeleteResource, Target: request.Target, Generation: binding.Generation}, nil
}
