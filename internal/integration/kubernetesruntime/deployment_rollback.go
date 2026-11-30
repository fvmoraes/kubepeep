package kubernetesruntime

import (
	"context"

	"github.com/fvmoraes/kubepeep/internal/services/actions"
)

func (backend *MutationBackend) PreviewDeploymentRollback(ctx context.Context, target actions.MutationTarget) (actions.DeploymentRollbackPlan, error) {
	requestContext, cancel, client, err := backend.unary(ctx, target)
	if err != nil {
		return actions.DeploymentRollbackPlan{}, err
	}
	defer cancel()
	return client.PreviewDeploymentRollback(requestContext, target)
}

func (backend *MutationBackend) ApplyDeploymentRollback(ctx context.Context, target actions.MutationTarget, plan actions.DeploymentRollbackPlan) (actions.MutationResult, error) {
	requestContext, cancel, client, err := backend.unary(ctx, target)
	if err != nil {
		return actions.MutationResult{}, err
	}
	defer cancel()
	return client.ApplyDeploymentRollback(requestContext, target, plan)
}
