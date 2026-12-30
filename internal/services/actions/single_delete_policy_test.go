package actions

import (
	"context"
	"testing"
)

// The single-object endpoints must not be a weaker door to the same objects.
func TestSingleDeleteOfACriticalWorkloadNeedsTheReinforcedConfirmation(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		mutate func(*WorkloadDeleteRequest)
	}{
		{"no acknowledgement", func(r *WorkloadDeleteRequest) { r.Acknowledged = false }},
		{"no typed word", func(r *WorkloadDeleteRequest) { r.TypedConfirmation = "" }},
		{"wrong typed word", func(r *WorkloadDeleteRequest) { r.TypedConfirmation = "delete" }},
		{"workload name instead of DELETE", func(r *WorkloadDeleteRequest) { r.TypedConfirmation = "api" }},
		{"not confirmed", func(r *WorkloadDeleteRequest) { r.Confirmed = false }},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, authorizer, adapter := newTestWorkloadService(t)
			request := testWorkloadDelete("gen_1", "Deployment", "payments", "api")
			test.mutate(&request)
			_, err := service.DeleteWorkload(context.Background(), testBinding("gen_1"), RouteTarget{Kind: "deployments", Namespace: "payments", Name: "api"}, request)
			if err == nil {
				t.Fatal("the delete was accepted")
			}
			if len(adapter.deletes) != 0 || len(authorizer.snapshot()) != 0 {
				t.Fatal("a refused confirmation must not reach authorization or Kubernetes")
			}
		})
	}
}

func TestSingleDeleteOfAControlledPodKeepsTheStandardConfirmation(t *testing.T) {
	t.Parallel()
	service, _, adapter := newTestWorkloadService(t)
	request := PodDeleteRequest{Confirmation: testDelete("gen_1", "payments", "api-abc").Confirmation, ExpectedUID: "uid-pod", ExpectedResourceVersion: "9"}
	if _, err := service.DeletePod(context.Background(), testBinding("gen_1"), RouteTarget{Kind: "pods", Namespace: "payments", Name: "api-abc"}, request); err != nil {
		t.Fatalf("a Pod with a verified controller must stay a standard delete: %v", err)
	}
	if len(adapter.deletes) != 1 {
		t.Fatalf("deletes = %d", len(adapter.deletes))
	}
}

// An adapter that cannot read objects cannot classify them, so the reinforced
// confirmation is required instead of assuming the delete is harmless.
type blindAdapter struct{ *actionAdapterStub }

func (blindAdapter) ReadFacts(context.Context, MutationTarget, []FactsRef) (map[FactsKey]ObjectFacts, error) {
	return nil, context.DeadlineExceeded
}

func TestAnObjectThatCannotBeInspectedRequiresTheReinforcedConfirmation(t *testing.T) {
	t.Parallel()
	service, err := NewActionService(context.Background(), &authorizerStub{}, &generationStub{generation: "gen_1"}, blindAdapter{&actionAdapterStub{}}, NoopAuditSink{})
	if err != nil {
		t.Fatal(err)
	}
	request := PodDeleteRequest{Confirmation: testDelete("gen_1", "payments", "api-abc").Confirmation, ExpectedUID: "uid-pod", ExpectedResourceVersion: "9"}
	_, err = service.DeletePod(context.Background(), testBinding("gen_1"), RouteTarget{Kind: "pods", Namespace: "payments", Name: "api-abc"}, request)
	if ErrorCodeOf(err) != CodeConfirmationRequired {
		t.Fatalf("expected the reinforced confirmation to be required, got %v", err)
	}
	request.DeleteConfirmation = reinforced
	if _, err := service.DeletePod(context.Background(), testBinding("gen_1"), RouteTarget{Kind: "pods", Namespace: "payments", Name: "api-abc"}, request); err != nil {
		t.Fatalf("with the reinforced confirmation the delete may proceed: %v", err)
	}
}
