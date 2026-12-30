package kubernetesruntime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	kubeadapter "github.com/fvmoraes/kubepeep/internal/adapters/kubernetes"
	"github.com/fvmoraes/kubepeep/internal/services/authorization"
	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

var viewFixture = resources.DynamicResource{Group: "example.test", Version: "v1", Resource: "widgets", Kind: "Widget", Namespaced: true}
var viewBinding = namespaces.SelectionBinding{ClusterProfileID: 1, Context: "dev", Cluster: "cluster", Generation: "view-gen"}
var viewScope = namespaces.ScopeResolution{ScopeName: "web", Namespaces: []string{"web"}}

func viewBackend(t testing.TB, serve http.HandlerFunc) *ResourceBackend {
	t.Helper()
	server := httptest.NewServer(serve)
	t.Cleanup(server.Close)
	path := filepath.Join(t.TempDir(), "config")
	config := fmt.Sprintf("apiVersion: v1\nkind: Config\ncurrent-context: dev\nclusters:\n- name: cluster\n  cluster:\n    server: %s\ncontexts:\n- name: dev\n  context:\n    cluster: cluster\n    user: test\nusers:\n- name: test\n  user: {}\n", server.URL)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	resolution, err := kubeadapter.NewLoader(kubeadapter.LoaderOptions{}).Resolve(t.Context(), kubeadapter.ResolveRequest{ExplicitPath: &path, FirstReconcile: true})
	if err != nil {
		t.Fatal(err)
	}
	factory, err := kubeadapter.NewClientFactory(kubeadapter.FactoryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	clients, err := factory.Build(t.Context(), resolution)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(clients.CloseIdleConnections)
	return &ResourceBackend{clients: fixedResourceClientProvider{resourceClientSet{views: clients.ResourceViews(), metadata: clients.UnaryMetadata()}}, authorizer: &allowResourceAuthorization{}, now: time.Now}
}
func viewJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
func viewDiscovery(w http.ResponseWriter, r *http.Request) bool {
	switch r.URL.Path {
	case "/api":
		viewJSON(w, metav1.APIVersions{Versions: []string{"v1"}})
	case "/apis":
		viewJSON(w, metav1.APIGroupList{Groups: []metav1.APIGroup{{Name: "example.test", PreferredVersion: metav1.GroupVersionForDiscovery{GroupVersion: "example.test/v1", Version: "v1"}, Versions: []metav1.GroupVersionForDiscovery{{GroupVersion: "example.test/v1", Version: "v1"}}}}})
	case "/api/v1":
		viewJSON(w, metav1.APIResourceList{APIResources: []metav1.APIResource{{Name: "secrets", Kind: "Secret", Namespaced: true, Verbs: metav1.Verbs{"list", "get"}}, {Name: "nodes", Kind: "Node", Verbs: metav1.Verbs{"list", "get"}}}})
	case "/apis/example.test/v1":
		viewJSON(w, metav1.APIResourceList{APIResources: []metav1.APIResource{{Name: "widgets", Kind: "Widget", Namespaced: true, ShortNames: []string{"wd"}, Verbs: metav1.Verbs{"list", "get"}}, {Name: "widgets/status", Kind: "Widget", Namespaced: true, Verbs: metav1.Verbs{"list", "get"}}, {Name: "writeonly", Kind: "WriteOnly", Verbs: metav1.Verbs{"create"}}}})
	default:
		return false
	}
	return true
}
func viewTable(namespace, name, next string) metav1.Table {
	raw, _ := json.Marshal(map[string]any{"apiVersion": "meta.k8s.io/v1", "kind": "PartialObjectMetadata", "metadata": map[string]any{"name": name, "namespace": namespace, "uid": "u1", "resourceVersion": "r1", "creationTimestamp": "2026-01-01T00:00:00Z", "annotations": map[string]any{"private": "not-in-dto"}}})
	return metav1.Table{TypeMeta: metav1.TypeMeta{APIVersion: "meta.k8s.io/v1", Kind: "Table"}, ListMeta: metav1.ListMeta{Continue: next, ResourceVersion: "r1"}, ColumnDefinitions: []metav1.TableColumnDefinition{{Name: "Name", Type: "string", Format: "name"}, {Name: "Ready", Type: "boolean"}, {Name: "Replicas", Type: "integer"}, {Name: "Message", Type: "string", Priority: 1}}, Rows: []metav1.TableRow{{Cells: []any{name, true, 3, "healthy"}, Object: runtime.RawExtension{Raw: raw}}}}
}

func TestDynamicViewsDiscoveryPaginationDetailAndExplicitDocument(t *testing.T) {
	t.Parallel()
	var discovered, documents atomic.Int32
	backend := viewBackend(t, func(w http.ResponseWriter, r *http.Request) {
		if viewDiscovery(w, r) {
			discovered.Add(1)
			return
		}
		if r.URL.Path != "/apis/example.test/v1/namespaces/web/widgets" && r.URL.Path != "/apis/example.test/v1/namespaces/web/widgets/first" {
			t.Errorf("unexpected path: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Accept") == "application/json" {
			documents.Add(1)
			_, _ = w.Write([]byte(`{"metadata":{"name":"first","namespace":"web","managedFields":[{}]},"spec":{"exact":9007199254740993,"encoded":"c2VjcmV0","text":"olá"}}`))
			return
		}
		if !strings.Contains(r.Header.Get("Accept"), "as=Table") || r.URL.Query().Get("includeObject") != "Metadata" {
			t.Error("full objects requested for inventory")
		}
		name, next := "first", ""
		if !strings.HasSuffix(r.URL.Path, "/first") {
			if r.URL.Query().Get("continue") == "" {
				next = "next"
			} else {
				name = "second"
			}
			if r.URL.Query().Get("fieldSelector") != "metadata.name=first" {
				t.Error("field selector lost")
			}
		}
		viewJSON(w, viewTable("web", name, next))
	})
	catalog, err := backend.DiscoverResources(t.Context(), viewBinding, false)
	if err != nil || len(catalog.Resources) != 3 {
		t.Fatalf("catalog: %#v / %v", catalog, err)
	}
	first, err := backend.ListDynamicResources(t.Context(), viewBinding, viewScope, viewFixture, resources.ListOptions{Limit: 1, FieldSelector: "metadata.name=first"}, nil)
	if err != nil || len(first.Items) != 1 || first.Cursor == nil {
		t.Fatalf("first: %#v / %v", first, err)
	}
	second, err := backend.ListDynamicResources(t.Context(), viewBinding, viewScope, viewFixture, resources.ListOptions{Limit: 1, FieldSelector: "metadata.name=first"}, first.Cursor)
	if err != nil || len(second.Items) != 1 || second.Items[0].Name != "second" {
		t.Fatalf("second: %#v / %v", second, err)
	}
	detail, err := backend.GetDynamicResource(t.Context(), viewBinding, viewScope, viewFixture, "web", "first")
	encoded, _ := json.Marshal(detail)
	if err != nil || detail.Cells[2] != "3" || detail.Columns[3].Priority != 1 || strings.Contains(string(encoded), "not-in-dto") {
		t.Fatalf("detail: %#v / %v", detail, err)
	}
	if documents.Load() != 0 || discovered.Load() != 4 {
		t.Fatalf("unexpected eager document or repeated discovery: %d / %d", documents.Load(), discovered.Load())
	}
	document, err := backend.GetDynamicYAML(t.Context(), viewBinding, viewScope, viewFixture, "web", "first")
	if err != nil || !strings.Contains(document.YAML, "9007199254740993") || !strings.Contains(document.YAML, "c2VjcmV0") || !strings.Contains(document.YAML, "olá") || strings.Contains(document.YAML, "managedFields") {
		t.Fatalf("document lost fields: %q / %v", document.YAML, err)
	}
	// The served API surface does not depend on the namespace scope, so a new
	// selection generation of the same cluster reuses the catalog.
	changed := viewBinding
	changed.Generation = "new-generation"
	reused, err := backend.DiscoverResources(t.Context(), changed, false)
	if err != nil || discovered.Load() != 4 || len(reused.Resources) != 3 {
		t.Fatalf("catalog was fetched again for the same cluster: %d requests / %v", discovered.Load(), err)
	}
	// A different context is a different environment and never shares it.
	otherContext := viewBinding
	otherContext.Context = "another-context"
	if _, err = backend.DiscoverResources(t.Context(), otherContext, false); err != nil || discovered.Load() != 8 {
		t.Fatalf("catalog leaked across contexts: %d requests / %v", discovered.Load(), err)
	}
}

func TestDynamicViewsAuthorizationScopeMetadataFallbackAndLimits(t *testing.T) {
	t.Parallel()
	t.Run("denied details never read object", func(t *testing.T) {
		var objects atomic.Int32
		backend := viewBackend(t, func(w http.ResponseWriter, r *http.Request) {
			if viewDiscovery(w, r) {
				return
			}
			objects.Add(1)
			http.Error(w, "unexpected", 500)
		})
		backend.authorizer = &selectiveResourceAuthorization{denied: map[string]authorization.Decision{"example.test/widgets/get": authorization.DecisionDenied}}
		_, err := backend.GetDynamicResource(t.Context(), viewBinding, viewScope, viewFixture, "web", "first")
		if resources.ErrorCodeOf(err) != resources.CodeForbidden || objects.Load() != 0 {
			t.Fatalf("denied read: %v / %d", err, objects.Load())
		}
	})
	t.Run("unsupported table falls back to metadata only", func(t *testing.T) {
		backend := viewBackend(t, func(w http.ResponseWriter, r *http.Request) {
			if viewDiscovery(w, r) {
				return
			}
			if strings.Contains(r.Header.Get("Accept"), "as=Table") {
				w.WriteHeader(406)
				viewJSON(w, metav1.Status{Status: "Failure", Code: 406, Reason: metav1.StatusReasonNotAcceptable})
				return
			}
			if !strings.Contains(r.Header.Get("Accept"), "PartialObjectMetadata") {
				t.Error("unsafe fallback")
			}
			viewJSON(w, map[string]any{"apiVersion": "meta.k8s.io/v1", "kind": "PartialObjectMetadataList", "metadata": map[string]any{"resourceVersion": "1"}, "items": []any{map[string]any{"apiVersion": "meta.k8s.io/v1", "kind": "PartialObjectMetadata", "metadata": map[string]any{"name": "first", "namespace": "web"}}}})
		})
		result, err := backend.ListDynamicResources(t.Context(), viewBinding, viewScope, viewFixture, resources.ListOptions{Limit: 10}, nil)
		if err != nil || len(result.Items) != 1 || len(result.Items[0].Cells) != 0 {
			t.Fatalf("metadata fallback: %#v / %v", result, err)
		}
	})
	t.Run("document bounded before decode", func(t *testing.T) {
		backend := viewBackend(t, func(w http.ResponseWriter, r *http.Request) {
			if viewDiscovery(w, r) {
				return
			}
			_, _ = w.Write([]byte(`{"spec":"` + strings.Repeat("x", 2<<20) + `"}`))
		})
		_, err := backend.GetDynamicYAML(t.Context(), viewBinding, viewScope, viewFixture, "web", "first")
		if resources.ErrorCodeOf(err) != resources.CodeLimitExceeded {
			t.Fatalf("oversized: %v", err)
		}
	})
	for _, code := range []int{401, 403} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			backend := viewBackend(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(code)
				reason := metav1.StatusReasonForbidden
				if code == 401 {
					reason = metav1.StatusReasonUnauthorized
				}
				viewJSON(w, metav1.Status{Status: "Failure", Code: int32(code), Reason: reason, Message: "private upstream text"})
			})
			_, err := backend.DiscoverResources(t.Context(), viewBinding, false)
			want := resources.CodeForbidden
			if code == 401 {
				want = resources.CodeAuthenticationUnavailable
			}
			if resources.ErrorCodeOf(err) != want || strings.Contains(resources.PublicMessage(err), "private upstream text") {
				t.Fatalf("classification: %v", err)
			}
		})
	}
}

// A cold dynamic LIST used to sweep the whole API surface before it started:
// GET /api, GET /apis and one request per served group-version. The target
// names its own group-version, so resolution must cost exactly that one path.
func TestColdDynamicListResolvesTargetWithoutSweepingEveryGroupVersion(t *testing.T) {
	t.Parallel()
	var sweepRequests, targetRequests atomic.Int32
	backend := viewBackend(t, func(w http.ResponseWriter, r *http.Request) {
		if viewDiscovery(w, r) {
			if r.URL.Path == "/apis/example.test/v1" {
				targetRequests.Add(1)
			} else {
				sweepRequests.Add(1)
			}
			return
		}
		viewJSON(w, viewTable("web", "first", ""))
	})
	result, err := backend.ListDynamicResources(t.Context(), viewBinding, viewScope, viewFixture, resources.ListOptions{Limit: 10}, nil)
	if err != nil || len(result.Items) != 1 {
		t.Fatalf("cold dynamic list: %#v / %v", result, err)
	}
	if got := sweepRequests.Load(); got != 0 {
		t.Fatalf("sweep requests=%d, want none: the target already names its group-version", got)
	}
	if got := targetRequests.Load(); got != 1 {
		t.Fatalf("target group-version requests=%d, want exactly one", got)
	}
}

// A warm catalog answers resolution from memory, so a second screen opened in
// the same selection spends no discovery request at all.
func TestWarmCatalogResolvesDynamicTargetWithoutAnyDiscoveryRequest(t *testing.T) {
	t.Parallel()
	var discoveryRequests atomic.Int32
	backend := viewBackend(t, func(w http.ResponseWriter, r *http.Request) {
		if viewDiscovery(w, r) {
			discoveryRequests.Add(1)
			return
		}
		viewJSON(w, viewTable("web", "first", ""))
	})
	if _, err := backend.DiscoverResources(t.Context(), viewBinding, false); err != nil {
		t.Fatal(err)
	}
	warmed := discoveryRequests.Load()
	if warmed == 0 {
		t.Fatal("the catalog dialog must still enumerate the cluster")
	}
	result, err := backend.ListDynamicResources(t.Context(), viewBinding, viewScope, viewFixture, resources.ListOptions{Limit: 10}, nil)
	if err != nil || len(result.Items) != 1 {
		t.Fatalf("warm dynamic list: %#v / %v", result, err)
	}
	if got := discoveryRequests.Load(); got != warmed {
		t.Fatalf("discovery requests grew from %d to %d on a warm catalog", warmed, got)
	}
}

// A served group-version that does not list the target is not proof the API is
// absent, so the full sweep stays as the fallback before refusing.
func TestUnservedDynamicTargetFallsBackToTheCatalogBeforeRefusing(t *testing.T) {
	t.Parallel()
	var sweepRequests atomic.Int32
	backend := viewBackend(t, func(w http.ResponseWriter, r *http.Request) {
		if viewDiscovery(w, r) {
			if r.URL.Path == "/api" || r.URL.Path == "/apis" {
				sweepRequests.Add(1)
			}
			return
		}
		t.Errorf("unexpected list for an unserved resource: %s", r.URL.Path)
		http.NotFound(w, r)
	})
	absent := resources.DynamicResource{Group: "example.test", Version: "v1", Resource: "gadgets", Kind: "Gadget", Namespaced: true}
	_, err := backend.ListDynamicResources(t.Context(), viewBinding, viewScope, absent, resources.ListOptions{Limit: 10}, nil)
	if resources.ErrorCodeOf(err) != resources.CodeFeatureUnavailable {
		t.Fatalf("error=%v, want the feature-unavailable refusal", err)
	}
	if got := sweepRequests.Load(); got == 0 {
		t.Fatal("the sweep fallback was skipped, so an aggregated API could be refused wrongly")
	}
}

// A core-group target resolves through /api/{version}, not /apis/{group}/{version}.
// The three tests above all use example.test/v1, so the core shape was never
// exercised and an empty group would have produced "/apis//v1".
func TestColdDynamicListResolvesCoreGroupThroughTheVersionedCorePath(t *testing.T) {
	t.Parallel()
	var corePath, sweepRequests, malformed atomic.Int32
	backend := viewBackend(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/apis//") {
			malformed.Add(1)
		}
		if viewDiscovery(w, r) {
			switch r.URL.Path {
			case "/api/v1":
				corePath.Add(1)
			default:
				sweepRequests.Add(1)
			}
			return
		}
		viewJSON(w, viewTable("web", "first", ""))
	})
	core := resources.DynamicResource{Group: "", Version: "v1", Resource: "configmaps", Kind: "ConfigMap", Namespaced: true}
	// The fixture's /api/v1 lists secrets and nodes, so configmaps is absent
	// and resolution ends in the catalog fallback. The sweep legitimately
	// re-requests /api/v1 while enumerating, so the count is not the point:
	// the point is that the core group never produced a malformed path.
	_, _ = backend.ListDynamicResources(t.Context(), viewBinding, viewScope, core, resources.ListOptions{Limit: 10}, nil)
	if corePath.Load() == 0 {
		t.Fatal("/api/v1 was never requested for a core-group target")
	}
	if malformed.Load() != 0 {
		t.Fatalf("a core group produced %d request(s) under an /apis prefix", malformed.Load())
	}
	if sweepRequests.Load() == 0 {
		t.Fatal("the catalog fallback was skipped for an unserved core resource")
	}
}

// servedGroupVersionPath is the one place the target's identity becomes a URL,
// and an empty group must not yield "/apis//v1".
func TestServedGroupVersionPathSeparatesCoreFromGroupedAPIs(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		resource resources.DynamicResource
		want     string
	}{
		{resource: resources.DynamicResource{Group: "", Version: "v1", Resource: "configmaps"}, want: "/api/v1"},
		{resource: resources.DynamicResource{Group: "apps", Version: "v1", Resource: "deployments"}, want: "/apis/apps/v1"},
		{resource: resources.DynamicResource{Group: "example.test", Version: "v1beta1", Resource: "widgets"}, want: "/apis/example.test/v1beta1"},
	} {
		if got := servedGroupVersionPath(test.resource); got != test.want {
			t.Fatalf("servedGroupVersionPath(%q/%q) = %q, want %q", test.resource.Group, test.resource.Version, got, test.want)
		}
	}
}

// With the catalog already warm, an absent target costs the single
// group-version probe and nothing more: the fallback re-reads the same cached
// catalog that already missed, so the sweep must not run a second time.
func TestWarmCatalogMissingTargetDoesNotReRunTheSweep(t *testing.T) {
	t.Parallel()
	var sweepRequests, targetRequests atomic.Int32
	backend := viewBackend(t, func(w http.ResponseWriter, r *http.Request) {
		if viewDiscovery(w, r) {
			if r.URL.Path == "/apis/example.test/v1" {
				targetRequests.Add(1)
			} else {
				sweepRequests.Add(1)
			}
			return
		}
		t.Errorf("unexpected list for an absent resource: %s", r.URL.Path)
		http.NotFound(w, r)
	})
	if _, err := backend.DiscoverResources(t.Context(), viewBinding, false); err != nil {
		t.Fatal(err)
	}
	warmedSweep, warmedTarget := sweepRequests.Load(), targetRequests.Load()

	absent := resources.DynamicResource{Group: "example.test", Version: "v1", Resource: "gadgets", Kind: "Gadget", Namespaced: true}
	_, err := backend.ListDynamicResources(t.Context(), viewBinding, viewScope, absent, resources.ListOptions{Limit: 10}, nil)
	if resources.ErrorCodeOf(err) != resources.CodeFeatureUnavailable {
		t.Fatalf("error=%v, want the feature-unavailable refusal", err)
	}
	if got := sweepRequests.Load(); got != warmedSweep {
		t.Fatalf("sweep requests grew from %d to %d on a warm catalog", warmedSweep, got)
	}
	if got := targetRequests.Load(); got != warmedTarget+1 {
		t.Fatalf("target group-version requests = %d, want exactly one more than %d", got, warmedTarget)
	}
}
