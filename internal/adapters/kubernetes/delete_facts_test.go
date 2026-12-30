package kubernetes

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/services/actions"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"
)

type recordedRequest struct {
	method, path, query, body, accept string
}

type apiServer struct {
	mu       sync.Mutex
	requests []recordedRequest
	handler  func(http.ResponseWriter, *http.Request)
}

func (s *apiServer) record(r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.requests = append(s.requests, recordedRequest{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, body: string(body), accept: r.Header.Get("Accept")})
	s.mu.Unlock()
}

func (s *apiServer) snapshot() []recordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recordedRequest(nil), s.requests...)
}

func newActionClientAgainst(t *testing.T, handler func(http.ResponseWriter, *http.Request)) (*ActionClient, *apiServer) {
	t.Helper()
	recorder := &apiServer{handler: handler}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.record(r)
		recorder.handler(w, r)
	}))
	t.Cleanup(server.Close)
	config := &rest.Config{Host: server.URL}
	dyn, err := dynamic.NewForConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := metadata.NewForConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	return &ActionClient{dynamic: dyn, metadata: meta}, recorder
}

func metadataObject(name, uid string, mutate func(*map[string]any)) map[string]any {
	metadataBlock := map[string]any{"name": name, "uid": uid}
	object := map[string]any{"apiVersion": "meta.k8s.io/v1", "kind": "PartialObjectMetadata", "metadata": metadataBlock}
	if mutate != nil {
		mutate(&metadataBlock)
	}
	return object
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func podRefs(count int) []actions.FactsRef {
	refs := make([]actions.FactsRef, count)
	for index := range refs {
		refs[index] = actions.FactsRef{Version: "v1", Resource: "pods", Namespaced: true, Namespace: "payments", Name: fmt.Sprintf("pod-%d", index)}
	}
	return refs
}

func TestReadFactsListsOnceInsteadOfOneRequestPerObject(t *testing.T) {
	t.Parallel()
	client, server := newActionClientAgainst(t, func(w http.ResponseWriter, r *http.Request) {
		items := make([]any, 0, 200)
		for index := range 200 {
			items = append(items, metadataObject(fmt.Sprintf("pod-%d", index), fmt.Sprintf("uid-%d", index), func(m *map[string]any) {
				(*m)["ownerReferences"] = []any{map[string]any{"apiVersion": "apps/v1", "kind": "ReplicaSet", "name": "rs", "uid": "rs-uid", "controller": true}}
			}))
		}
		writeJSON(w, 200, map[string]any{"apiVersion": "meta.k8s.io/v1", "kind": "PartialObjectMetadataList", "metadata": map[string]any{}, "items": items})
	})
	facts, err := client.ReadFacts(t.Context(), actions.MutationTarget{}, podRefs(100))
	if err != nil {
		t.Fatal(err)
	}
	requests := server.snapshot()
	if len(requests) != 1 || requests[0].method != http.MethodGet || !strings.HasSuffix(requests[0].path, "/namespaces/payments/pods") {
		t.Fatalf("100 objects must cost one LIST, got %+v", requests)
	}
	if !strings.Contains(requests[0].accept, "PartialObjectMetadata") {
		t.Fatalf("facts must be read as metadata only, accept=%q", requests[0].accept)
	}
	first := facts[actions.FactsKey{Resource: "pods", Namespace: "payments", Name: "pod-0"}]
	if !first.Known || !first.Exists || first.UID != "uid-0" || len(first.Owners) != 1 || !first.Owners[0].Controller || first.Owners[0].UID != "rs-uid" {
		t.Fatalf("facts = %+v", first)
	}
}

func TestReadFactsOfAFewObjectsUsesIndividualReadsAndMapsAbsence(t *testing.T) {
	t.Parallel()
	client, server := newActionClientAgainst(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/pod-0"):
			writeJSON(w, 200, metadataObject("pod-0", "u0", func(m *map[string]any) {
				(*m)["deletionTimestamp"] = "2026-01-01T00:00:00Z"
				(*m)["finalizers"] = []any{"example.com/hold"}
			}))
		case strings.HasSuffix(r.URL.Path, "/pod-1"):
			writeJSON(w, 404, metav1.Status{Status: "Failure", Code: 404, Reason: metav1.StatusReasonNotFound})
		default:
			writeJSON(w, 403, metav1.Status{Status: "Failure", Code: 403, Reason: metav1.StatusReasonForbidden})
		}
	})
	facts, err := client.ReadFacts(t.Context(), actions.MutationTarget{}, podRefs(3))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(server.snapshot()); got != 3 {
		t.Fatalf("requests = %d", got)
	}
	terminating := facts[actions.FactsKey{Resource: "pods", Namespace: "payments", Name: "pod-0"}]
	if !terminating.Terminating || len(terminating.Finalizers) != 1 {
		t.Fatalf("terminating = %+v", terminating)
	}
	if gone := facts[actions.FactsKey{Resource: "pods", Namespace: "payments", Name: "pod-1"}]; !gone.Known || gone.Exists {
		t.Fatalf("a 404 means the object is gone: %+v", gone)
	}
	if denied := facts[actions.FactsKey{Resource: "pods", Namespace: "payments", Name: "pod-2"}]; denied.Known {
		t.Fatalf("a 403 means the object cannot be inspected, which the policy treats as reinforced: %+v", denied)
	}
}

func TestReadFactsFallsBackToReadsWhenListIsForbiddenAndStaysBounded(t *testing.T) {
	t.Parallel()
	client, server := newActionClientAgainst(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/pods") {
			writeJSON(w, 403, metav1.Status{Status: "Failure", Code: 403, Reason: metav1.StatusReasonForbidden})
			return
		}
		name := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		writeJSON(w, 200, metadataObject(name, "uid-"+name, nil))
	})
	facts, err := client.ReadFacts(t.Context(), actions.MutationTarget{}, podRefs(80))
	if err != nil {
		t.Fatal(err)
	}
	requests := server.snapshot()
	if len(requests) > 1+factsGetFallbackLimit {
		t.Fatalf("requests = %d, the per-object fallback must be bounded to %d", len(requests), factsGetFallbackLimit)
	}
	known, unknown := 0, 0
	for _, entry := range facts {
		if entry.Known {
			known++
		} else {
			unknown++
		}
	}
	if known != factsGetFallbackLimit || unknown != 30 {
		t.Fatalf("known=%d unknown=%d: objects past the bound must be unknown, not assumed safe", known, unknown)
	}
}

func TestReadFactsNeverFetchesSecretContent(t *testing.T) {
	t.Parallel()
	client, server := newActionClientAgainst(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, metadataObject("token", "u", nil))
	})
	if _, err := client.ReadFacts(t.Context(), actions.MutationTarget{}, []actions.FactsRef{{Version: "v1", Resource: "secrets", Namespaced: true, Namespace: "payments", Name: "token"}}); err != nil {
		t.Fatal(err)
	}
	for _, request := range server.snapshot() {
		if !strings.Contains(request.accept, "as=PartialObjectMetadata") {
			t.Fatalf("a Secret must be read as PartialObjectMetadata so its data is never returned: accept=%q", request.accept)
		}
	}
}

func TestReadFactsReadsAServiceSelectorOnly(t *testing.T) {
	t.Parallel()
	client, _ := newActionClientAgainst(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"apiVersion": "v1", "kind": "Service", "metadata": map[string]any{"name": "api", "uid": "s"}, "spec": map[string]any{"selector": map[string]any{"app": "api"}}})
	})
	facts, err := client.ReadFacts(t.Context(), actions.MutationTarget{}, []actions.FactsRef{{Version: "v1", Resource: "services", Namespaced: true, Namespace: "payments", Name: "api", WantSelector: true}})
	if err != nil {
		t.Fatal(err)
	}
	if got := facts[actions.FactsKey{Resource: "services", Namespace: "payments", Name: "api"}]; !got.Known || !got.ServiceHasSelector {
		t.Fatalf("facts = %+v", got)
	}
}

func TestReadFactsRejectsAMalformedReference(t *testing.T) {
	t.Parallel()
	client, server := newActionClientAgainst(t, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, map[string]any{}) })
	for _, ref := range []actions.FactsRef{
		{Version: "v1", Resource: "pods", Namespaced: true, Namespace: "ns", Name: "../x"},
		{Version: "v1", Resource: "pods", Namespaced: true, Namespace: "", Name: "x"},
		{Version: "v1", Resource: "nodes", Namespaced: false, Namespace: "ns", Name: "x"},
		{Version: "", Resource: "pods", Namespaced: true, Namespace: "ns", Name: "x"},
	} {
		if _, err := client.ReadFacts(t.Context(), actions.MutationTarget{}, []actions.FactsRef{ref}); err == nil {
			t.Errorf("%+v was accepted", ref)
		}
	}
	if len(server.snapshot()) != 0 {
		t.Fatal("a malformed reference must never reach the API server")
	}
}

func TestDeleteObjectSendsOneDeleteWithUIDPreconditionAndBackgroundPropagation(t *testing.T) {
	t.Parallel()
	client, server := newActionClientAgainst(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, metav1.Status{Status: "Success", Code: 200})
	})
	err := client.DeleteObject(t.Context(), actions.DeleteObjectCommand{
		Target:      actions.MutationTarget{Namespace: "payments", Name: "api"},
		Resource:    actions.DeleteResource{Group: "apps", Version: "v1", Resource: "deployments", Namespaced: true},
		ExpectedUID: "the-uid",
	})
	if err != nil {
		t.Fatal(err)
	}
	requests := server.snapshot()
	if len(requests) != 1 || requests[0].method != http.MethodDelete || requests[0].path != "/apis/apps/v1/namespaces/payments/deployments/api" {
		t.Fatalf("requests = %+v", requests)
	}
	var options map[string]any
	if err := json.Unmarshal([]byte(requests[0].body), &options); err != nil {
		t.Fatal(err)
	}
	preconditions, _ := options["preconditions"].(map[string]any)
	if preconditions["uid"] != "the-uid" {
		t.Fatalf("the UID precondition is what stops the delete of a recreated object: %s", requests[0].body)
	}
	if options["propagationPolicy"] != "Background" {
		t.Fatalf("propagation = %v", options["propagationPolicy"])
	}
	for _, forbidden := range []string{"gracePeriodSeconds", "orphanDependents", "dryRun"} {
		if _, present := options[forbidden]; present {
			t.Fatalf("%s must never be set: forcing a delete is not the default", forbidden)
		}
	}
	if requests[0].query != "" {
		t.Fatalf("no query (no DeleteCollection selectors): %q", requests[0].query)
	}
}

func TestDeleteObjectNeverIssuesDeleteCollectionPatchOrFinalizerUpdates(t *testing.T) {
	t.Parallel()
	client, server := newActionClientAgainst(t, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, metav1.Status{Status: "Success"}) })
	for _, command := range []actions.DeleteObjectCommand{
		{Target: actions.MutationTarget{Name: "node-1"}, Resource: actions.DeleteResource{Version: "v1", Resource: "nodes"}, ExpectedUID: "u"},
		{Target: actions.MutationTarget{Namespace: "p", Name: "x"}, Resource: actions.DeleteResource{Group: "example.com", Version: "v1", Resource: "things", Namespaced: true}, ExpectedUID: "u"},
	} {
		if err := client.DeleteObject(t.Context(), command); err != nil {
			t.Fatal(err)
		}
	}
	for _, request := range server.snapshot() {
		if request.method != http.MethodDelete {
			t.Fatalf("only DELETE is allowed, got %s %s", request.method, request.path)
		}
		if strings.HasSuffix(request.path, "/nodes") || strings.HasSuffix(request.path, "/things") {
			t.Fatalf("a collection delete was issued: %s", request.path)
		}
	}
}

func TestDeleteObjectRefusesToDeleteWithoutAUIDOrWithAMalformedTarget(t *testing.T) {
	t.Parallel()
	client, server := newActionClientAgainst(t, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, metav1.Status{Status: "Success"}) })
	for name, command := range map[string]actions.DeleteObjectCommand{
		"no uid":            {Target: actions.MutationTarget{Namespace: "p", Name: "x"}, Resource: actions.DeleteResource{Version: "v1", Resource: "pods", Namespaced: true}},
		"bad name":          {Target: actions.MutationTarget{Namespace: "p", Name: "../x"}, Resource: actions.DeleteResource{Version: "v1", Resource: "pods", Namespaced: true}, ExpectedUID: "u"},
		"namespace on node": {Target: actions.MutationTarget{Namespace: "p", Name: "x"}, Resource: actions.DeleteResource{Version: "v1", Resource: "nodes"}, ExpectedUID: "u"},
		"no namespace":      {Target: actions.MutationTarget{Name: "x"}, Resource: actions.DeleteResource{Version: "v1", Resource: "pods", Namespaced: true}, ExpectedUID: "u"},
	} {
		if err := client.DeleteObject(t.Context(), command); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if len(server.snapshot()) != 0 {
		t.Fatal("an invalid delete must never reach the API server")
	}
}

func TestDeleteObjectReportsAFailedPreconditionAsAConflict(t *testing.T) {
	t.Parallel()
	client, _ := newActionClientAgainst(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 409, metav1.Status{Status: "Failure", Code: 409, Reason: metav1.StatusReasonConflict, Message: "Precondition failed: UID in precondition: a, UID in object meta: b"})
	})
	err := client.DeleteObject(t.Context(), actions.DeleteObjectCommand{Target: actions.MutationTarget{Namespace: "p", Name: "x"}, Resource: actions.DeleteResource{Version: "v1", Resource: "pods", Namespaced: true}, ExpectedUID: "a"})
	if err == nil || strings.Contains(err.Error(), "UID in object meta") {
		t.Fatalf("a replaced object must surface as a conflict without upstream text: %v", err)
	}
}
