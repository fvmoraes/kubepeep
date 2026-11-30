package actions

import (
	"context"
	"encoding/hex"
	"net/http"

	"github.com/fvmoraes/kubepeep/internal/services/authorization"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
)

const ActionRollbackDeployment Action = "rollbackDeployment"
const ConsequenceRollbackDeployment ConsequenceCode = "ROLLBACK_DEPLOYMENT_IMAGES"

type DeploymentImageChange struct {
	Container string `json:"container"`
	Init      bool   `json:"init"`
	Current   string `json:"current"`
	Previous  string `json:"previous"`
}

type DeploymentSettingChange struct {
	Field    string `json:"field"`
	Current  string `json:"current"`
	Previous string `json:"previous"`
}

type DeploymentRollbackPlan struct {
	UID                string                    `json:"uid"`
	ResourceVersion    string                    `json:"resourceVersion"`
	CurrentRevision    int64                     `json:"currentRevision"`
	PreviousRevision   int64                     `json:"previousRevision"`
	Images             []DeploymentImageChange   `json:"images"`
	CurrentConfigMaps  []string                  `json:"currentConfigMaps"`
	PreviousConfigMaps []string                  `json:"previousConfigMaps"`
	OtherDifferences   []string                  `json:"otherDifferences"`
	Settings           []DeploymentSettingChange `json:"settings,omitempty"`
	Generation         string                    `json:"generation"`
	ReviewToken        string                    `json:"reviewToken"`
	Blocked            string                    `json:"blocked,omitempty"`
}

type DeploymentRollbackRequest struct {
	Confirmation
	ReviewToken string `json:"reviewToken"`
}

type DeploymentRollbackAdapter interface {
	PreviewDeploymentRollback(context.Context, MutationTarget) (DeploymentRollbackPlan, error)
	ApplyDeploymentRollback(context.Context, MutationTarget, DeploymentRollbackPlan) (MutationResult, error)
}

func (s *Service) PreviewDeploymentRollback(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, route RouteTarget) (plan DeploymentRollbackPlan, err error) {
	if err = validateContext(ctx); err != nil {
		return plan, err
	}
	if route.Kind != "deployments" {
		return plan, validationError(FieldViolation{Field: "path.kind", Rule: "deployments"})
	}
	if _, err = yamlResource(binding, resolution, route); err != nil {
		return plan, err
	}
	adapter, ok := s.adapter.(DeploymentRollbackAdapter)
	if !ok {
		return plan, publicError(CodeInternal, http.StatusNotImplemented, false, nil)
	}
	getKey, err := authorization.KeyForCapability(binding.Generation, route.Namespace, "deployments.get", route.Name)
	if err != nil {
		return plan, translateError(err)
	}
	listKey, err := authorization.KeyForCapability(binding.Generation, route.Namespace, "replicasets.list", "")
	if err != nil {
		return plan, translateError(err)
	}
	target := mutationTarget(binding, ActionTargetDTO{Namespace: route.Namespace, Kind: "Deployment", Name: route.Name})
	err = s.guarded(ctx, binding.Generation, getKey, authorization.OperationRead, func(readContext context.Context) error {
		return s.guarded(readContext, binding.Generation, listKey, authorization.OperationRead, func(operationContext context.Context) error {
			var readErr error
			plan, readErr = adapter.PreviewDeploymentRollback(operationContext, target)
			return readErr
		})
	})
	if err != nil {
		return DeploymentRollbackPlan{}, err
	}
	plan.Generation = binding.Generation
	if len(plan.Images) > 0 {
		plan.ReviewToken, err = canonicalBodyHash(plan)
	}
	return plan, err
}

func (s *Service) ApplyDeploymentRollback(ctx context.Context, binding namespaces.SelectionBinding, resolution namespaces.ScopeResolution, route RouteTarget, request DeploymentRollbackRequest) (result ActionAcceptedDTO, returnedErr error) {
	if err := validateContext(ctx); err != nil {
		return result, err
	}
	if err := validateConfirmation(binding, route, request.Confirmation, ActionRollbackDeployment, ConsequenceRollbackDeployment, "deployments", "Deployment"); err != nil {
		return result, err
	}
	if digest, err := hex.DecodeString(request.ReviewToken); err != nil || len(digest) != 32 {
		return result, validationError(FieldViolation{Field: "reviewToken", Rule: "sha256_preview_token"})
	}
	adapter, ok := s.adapter.(DeploymentRollbackAdapter)
	if !ok {
		return result, publicError(CodeInternal, http.StatusNotImplemented, false, nil)
	}
	target := mutationTarget(binding, request.Target)
	started := s.clock.Now().UTC()
	defer func() { recordAudit(ctx, s.audit, s.clock, started, "rollback_deployment", target, returnedErr) }()
	plan, err := s.PreviewDeploymentRollback(ctx, binding, resolution, route)
	if err != nil {
		return result, err
	}
	if plan.ReviewToken != request.ReviewToken {
		return result, publicError(CodeConflict, http.StatusConflict, false, nil)
	}
	// Rollback and restart use the same named Deployment patch permission.
	key, err := authorization.KeyForCapability(binding.Generation, target.Namespace, "deployments.restart", target.Name)
	if err != nil {
		return result, translateError(err)
	}
	var mutation MutationResult
	err = s.guarded(ctx, binding.Generation, key, authorization.OperationMutation, func(operationContext context.Context) error {
		var mutationErr error
		mutation, mutationErr = adapter.ApplyDeploymentRollback(operationContext, target, plan)
		return mutationErr
	})
	if err != nil {
		return result, err
	}
	if mutation.ResourceVersion == "" {
		return result, publicError(CodeInternal, http.StatusInternalServerError, false, nil)
	}
	return ActionAcceptedDTO{Accepted: true, Action: ActionRollbackDeployment, Target: request.Target, Generation: binding.Generation, ResourceVersion: &mutation.ResourceVersion}, nil
}
