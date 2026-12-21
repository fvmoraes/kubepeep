package actions

import (
	"context"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resourcecatalog"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

type resourceDeleteStub struct {
	*actionAdapterStub
	deletes int
}

func (s *resourceDeleteStub) DeleteResource(context.Context, ResourceDeleteCommand) (MutationResult, error) {
	s.deletes++
	return MutationResult{}, nil
}

func TestResourceDeleteExactAuthorizationAndScope(t *testing.T) {
	for _, collection := range []string{"configmaps", "secrets"} {
		for _, scenario := range []string{"allowed", "denied", "unconfirmed", "old generation", "outside scope", "wrong kind", "wrong name", "canceled"} {
			t.Run(collection+"/"+scenario, func(t *testing.T) {
				resource, _ := resourcecatalog.Lookup(collection)
				ns := "payments"
				name := "sample"
				auth := &authorizerStub{}
				adapter := &resourceDeleteStub{actionAdapterStub: &actionAdapterStub{}}
				service, err := NewActionService(t.Context(), auth, &generationStub{generation: "gen_1"}, adapter, NoopAuditSink{})
				if err != nil {
					t.Fatal(err)
				}
				binding := testBinding("gen_1")
				resolution := namespaces.ScopeResolution{Namespaces: []string{"payments"}}
				route := RouteTarget{Kind: collection, Namespace: ns, Name: name}
				confirmation := testRestart("gen_1", ns, name).Confirmation
				confirmation.Action, confirmation.ConsequenceCode, confirmation.Target.Kind = ActionDeleteResource, ConsequenceDeleteResource, resource.Kind
				request := ResourceDeleteRequest{Confirmation: confirmation, ExpectedUID: "uid", ExpectedResourceVersion: "17"}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				switch scenario {
				case "denied":
					auth.err = apierrors.NewForbidden(schema.GroupResource{Resource: resource.Resource}, name, nil)
				case "unconfirmed":
					request.Confirmed = false
				case "old generation":
					request.ExpectedGeneration = "old"
				case "outside scope":
					route.Namespace, request.Target.Namespace = "outside", "outside"
				case "wrong kind":
					request.Target.Kind = "WrongKind"
				case "wrong name":
					request.Target.Name = "another"
				case "canceled":
					cancel()
				}
				result, err := service.DeleteResource(ctx, binding, resolution, route, request)
				if scenario == "allowed" {
					if err != nil || !result.Accepted || adapter.deletes != 1 {
						t.Fatalf("delete failed: %v", err)
					}
					key := auth.snapshot()[0].key
					if key.Verb != "delete" || key.Resource != resource.Resource || key.APIGroup != resource.Group || key.Namespace != ns || key.ResourceName != name {
						t.Fatalf("inexact authorization: %#v", key)
					}
				} else if err == nil || adapter.deletes != 0 {
					t.Fatalf("unsafe delete: %v", err)
				}
			})
		}
	}
}

func TestResourceDeleteRejectsNonConfigurationCollections(t *testing.T) {
	for _, collection := range []string{"pods", "deployments", "nodes"} {
		resource, _ := resourcecatalog.Lookup(collection)
		ns := ""
		if resource.Namespaced {
			ns = "payments"
		}
		auth := &authorizerStub{}
		adapter := &resourceDeleteStub{actionAdapterStub: &actionAdapterStub{}}
		service, err := NewActionService(t.Context(), auth, &generationStub{generation: "gen_1"}, adapter, NoopAuditSink{})
		if err != nil {
			t.Fatal(err)
		}
		confirmation := testRestart("gen_1", ns, "sample").Confirmation
		confirmation.Action, confirmation.ConsequenceCode, confirmation.Target.Kind = ActionDeleteResource, ConsequenceDeleteResource, resource.Kind
		request := ResourceDeleteRequest{Confirmation: confirmation, ExpectedUID: "uid", ExpectedResourceVersion: "17"}
		route := RouteTarget{Kind: collection, Namespace: ns, Name: "sample"}
		if _, err := service.DeleteResource(t.Context(), testBinding("gen_1"), namespaces.ScopeResolution{Namespaces: []string{"payments"}}, route, request); err == nil || adapter.deletes != 0 {
			t.Fatalf("collection %q must not be deletable via deleteResource: %v", collection, err)
		}
	}
}

func TestResourceDeleteRequiresPreconditions(t *testing.T) {
	resource, _ := resourcecatalog.Lookup("configmaps")
	auth := &authorizerStub{}
	adapter := &resourceDeleteStub{actionAdapterStub: &actionAdapterStub{}}
	service, err := NewActionService(t.Context(), auth, &generationStub{generation: "gen_1"}, adapter, NoopAuditSink{})
	if err != nil {
		t.Fatal(err)
	}
	confirmation := testRestart("gen_1", "payments", "sample").Confirmation
	confirmation.Action, confirmation.ConsequenceCode, confirmation.Target.Kind = ActionDeleteResource, ConsequenceDeleteResource, resource.Kind
	request := ResourceDeleteRequest{Confirmation: confirmation, ExpectedUID: "", ExpectedResourceVersion: ""}
	route := RouteTarget{Kind: "configmaps", Namespace: "payments", Name: "sample"}
	if _, err := service.DeleteResource(t.Context(), testBinding("gen_1"), namespaces.ScopeResolution{Namespaces: []string{"payments"}}, route, request); err == nil || adapter.deletes != 0 {
		t.Fatalf("missing preconditions must be rejected: %v", err)
	}
}
