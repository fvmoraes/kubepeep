package handlers

import (
	"context"
	"net/http"

	"github.com/fvmoraes/ginger/pkg/response"
	"github.com/fvmoraes/kubepeep/internal/api"
	"github.com/fvmoraes/kubepeep/internal/services/actions"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
)

type deploymentRollbackService interface {
	PreviewDeploymentRollback(context.Context, namespaces.SelectionBinding, namespaces.ScopeResolution, actions.RouteTarget) (actions.DeploymentRollbackPlan, error)
	ApplyDeploymentRollback(context.Context, namespaces.SelectionBinding, namespaces.ScopeResolution, actions.RouteTarget, actions.DeploymentRollbackRequest) (actions.ActionAcceptedDTO, error)
}

func (handler *ActionHandlers) DeploymentRollback(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	service, ok := handler.actions.(deploymentRollbackService)
	if !ok {
		api.WriteError(w, r, api.NewHTTPError(http.StatusNotImplemented, api.CodeInternal, "Deployment rollback is unavailable.", nil, nil))
		return
	}
	binding, resolution := handler.selection.Snapshot()
	route := actions.RouteTarget{Kind: "deployments", Namespace: r.PathValue("namespace"), Name: r.PathValue("name")}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if err := validateDetailRequest(r); err != nil {
			api.WriteError(w, r, err)
			return
		}
		plan, err := service.PreviewDeploymentRollback(r.Context(), binding, resolution, route)
		if err != nil {
			api.WriteError(w, r, actionHTTPError(err))
			return
		}
		response.OK(w, plan)
		return
	}
	var request actions.DeploymentRollbackRequest
	if err := api.DecodeStrict(w, r, &request, actionBodyLimit); err != nil {
		api.WriteError(w, r, err)
		return
	}
	result, err := service.ApplyDeploymentRollback(r.Context(), binding, resolution, route, request)
	if err != nil {
		api.WriteError(w, r, actionHTTPError(err))
		return
	}
	response.OK(w, result)
}
