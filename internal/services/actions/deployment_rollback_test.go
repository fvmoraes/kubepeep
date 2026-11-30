package actions

import (
	"context"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
)

type rollbackAdapterStub struct {
	*actionAdapterStub
	plan    DeploymentRollbackPlan
	applied []DeploymentRollbackPlan
}

func (adapter *rollbackAdapterStub) PreviewDeploymentRollback(context.Context, MutationTarget) (DeploymentRollbackPlan, error) {
	return adapter.plan, nil
}

func (adapter *rollbackAdapterStub) ApplyDeploymentRollback(_ context.Context, _ MutationTarget, plan DeploymentRollbackPlan) (MutationResult, error) {
	adapter.applied = append(adapter.applied, plan)
	return MutationResult{ResourceVersion: "18"}, nil
}

func TestDeploymentRollbackRequiresCurrentReviewedPlan(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"reviewed", "unconfirmed", "changed revision", "changed deployment", "outside scope"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			adapter := &rollbackAdapterStub{actionAdapterStub: &actionAdapterStub{}, plan: DeploymentRollbackPlan{
				UID: "deployment-uid", ResourceVersion: "17", CurrentRevision: 4, PreviousRevision: 3,
				Images: []DeploymentImageChange{{Container: "api", Current: "api:4", Previous: "api:3"}},
			}}
			auth := &authorizerStub{}
			service, err := NewActionService(t.Context(), auth, &generationStub{generation: "gen_1"}, adapter, NoopAuditSink{})
			if err != nil {
				t.Fatal(err)
			}
			binding := testBinding("gen_1")
			route := RouteTarget{Kind: "deployments", Namespace: "payments", Name: "api"}
			resolution := namespaces.ScopeResolution{Namespaces: []string{"payments"}}
			plan, err := service.PreviewDeploymentRollback(t.Context(), binding, resolution, route)
			if err != nil || len(plan.ReviewToken) != 64 {
				t.Fatalf("preview = %#v, %v", plan, err)
			}
			confirmation := testRestart("gen_1", "payments", "api").Confirmation
			confirmation.Action, confirmation.ConsequenceCode = ActionRollbackDeployment, ConsequenceRollbackDeployment
			request := DeploymentRollbackRequest{Confirmation: confirmation, ReviewToken: plan.ReviewToken}
			switch scenario {
			case "unconfirmed":
				request.Confirmed = false
			case "changed revision":
				adapter.plan.Images[0].Previous = "api:2"
			case "changed deployment":
				adapter.plan.ResourceVersion = "19"
			case "outside scope":
				resolution.Namespaces = []string{"other"}
			}
			result, err := service.ApplyDeploymentRollback(t.Context(), binding, resolution, route, request)
			if scenario != "reviewed" {
				if err == nil || len(adapter.applied) != 0 {
					t.Fatalf("unsafe request reached mutation: %+v, %v", result, err)
				}
				return
			}
			if err != nil || !result.Accepted || len(adapter.applied) != 1 {
				t.Fatalf("rollback = %+v, %v; patches = %d", result, err, len(adapter.applied))
			}
			checks := auth.snapshot()
			if len(checks) != 5 || checks[0].key.Verb != "get" || checks[1].key.Resource != "replicasets" || checks[1].key.Verb != "list" || checks[4].key.Verb != "patch" || checks[4].key.ResourceName != "api" {
				t.Fatalf("unexpected capability checks: %#v", checks)
			}
		})
	}
}
