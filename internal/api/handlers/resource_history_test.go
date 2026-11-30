package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
)

type historyServiceStub struct {
	ResourceService
	collection, uid, cursor string
}

func (stub *historyServiceStub) ReadResourceHistory(_ context.Context, _ namespaces.SelectionBinding, _ namespaces.ScopeResolution, collection, _, _ string, uid, cursor string) (resources.PodHistoryPage, error) {
	stub.collection, stub.uid, stub.cursor = collection, uid, cursor
	return resources.PodHistoryPage{Items: []resources.PodHistoryEntry{{ID: "event/next"}}, Next: "next-page"}, nil
}

func TestResourceHistoryRoutesBindUIDAndActiveScope(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, collection, namespace, query string
		status                             int
	}{
		{name: "pod", collection: "pods", namespace: "payments", query: "uid=pod-new&cursor=older", status: http.StatusOK},
		{name: "deployment", collection: "deployments", namespace: "payments", query: "uid=dep-new", status: http.StatusOK},
		{name: "missing uid", collection: "pods", namespace: "payments", query: "cursor=older", status: http.StatusBadRequest},
		{name: "duplicate uid", collection: "pods", namespace: "payments", query: "uid=one&uid=two", status: http.StatusBadRequest},
		{name: "outside scope", collection: "pods", namespace: "other", query: "uid=pod-new", status: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			service := &historyServiceStub{}
			selection := &resourceSelectionStub{
				binding:    namespaces.SelectionBinding{Context: "development", ClusterProfileID: 1, Generation: "gen"},
				resolution: namespaces.ScopeResolution{Namespaces: []string{"payments"}},
			}
			handler := NewResources(service, nil, selection, nil)
			request := httptest.NewRequest(http.MethodGet, "/history?"+test.query, nil)
			request.SetPathValue("namespace", test.namespace)
			request.SetPathValue("name", "api")
			response := httptest.NewRecorder()
			if test.collection == "pods" {
				handler.PodHistory(response, request)
			} else {
				handler.DeploymentHistory(response, request)
			}
			if response.Code != test.status {
				t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
			}
			if test.status != http.StatusOK {
				if service.collection != "" {
					t.Fatal("invalid history request reached backend")
				}
				return
			}
			if service.collection != test.collection || service.uid != request.URL.Query().Get("uid") || service.cursor != request.URL.Query().Get("cursor") {
				t.Fatalf("unexpected history request: %+v", service)
			}
			var body struct {
				Data resources.PodHistoryPage
				Meta struct{ Generation string }
			}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Meta.Generation != "gen" || body.Data.Next != "next-page" || len(body.Data.Items) != 1 {
				t.Fatalf("unexpected history response: %+v, %v", body, err)
			}
		})
	}
}
