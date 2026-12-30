package kubernetesruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fvmoraes/kubepeep/internal/adapters/discoverycache"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
	apidiscoveryv2 "k8s.io/api/apidiscovery/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const aggregatedContentType = "application/json;g=apidiscovery.k8s.io;v=v2;as=APIGroupDiscoveryList"

type clusterShape struct {
	groups   int
	latency  time.Duration
	requests *atomic.Int64
	// aggregated makes the fake API server answer Aggregated Discovery. When
	// false it behaves like a server without it and returns conventional
	// documents.
	aggregated bool
	// brokenGroup names a group whose own endpoint fails (legacy) or is marked
	// stale (aggregated).
	brokenGroup string
}

func (shape clusterShape) groupName(index int) string {
	return fmt.Sprintf("g%03d.example.test", index)
}

func (shape clusterShape) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		shape.requests.Add(1)
		if shape.latency > 0 {
			time.Sleep(shape.latency)
		}
		switch {
		case shape.aggregated && (r.URL.Path == "/api" || r.URL.Path == "/apis") && strings.Contains(r.Header.Get("Accept"), "apidiscovery.k8s.io;v=v2"):
			list := apidiscoveryv2.APIGroupDiscoveryList{TypeMeta: metav1.TypeMeta{APIVersion: "apidiscovery.k8s.io/v2", Kind: "APIGroupDiscoveryList"}}
			if r.URL.Path == "/api" {
				list.Items = append(list.Items, apidiscoveryv2.APIGroupDiscovery{Versions: []apidiscoveryv2.APIVersionDiscovery{{
					Version: "v1", Freshness: apidiscoveryv2.DiscoveryFreshnessCurrent,
					Resources: []apidiscoveryv2.APIResourceDiscovery{
						{Resource: "configmaps", Scope: apidiscoveryv2.ScopeNamespace, Verbs: []string{"get", "list", "delete"}, ShortNames: []string{"cm"}, ResponseKind: &metav1.GroupVersionKind{Version: "v1", Kind: "ConfigMap"},
							Subresources: []apidiscoveryv2.APISubresourceDiscovery{{Subresource: "status", Verbs: []string{"get"}, ResponseKind: &metav1.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}}}},
						{Resource: "nodes", Scope: apidiscoveryv2.ScopeCluster, Verbs: []string{"get", "list"}, ResponseKind: &metav1.GroupVersionKind{Version: "v1", Kind: "Node"}},
					},
				}}})
			} else {
				for index := range shape.groups {
					name := shape.groupName(index)
					freshness := apidiscoveryv2.DiscoveryFreshnessCurrent
					if name == shape.brokenGroup {
						freshness = apidiscoveryv2.DiscoveryFreshnessStale
					}
					group := apidiscoveryv2.APIGroupDiscovery{}
					group.Name = name
					group.Versions = []apidiscoveryv2.APIVersionDiscovery{{Version: "v1", Freshness: freshness, Resources: []apidiscoveryv2.APIResourceDiscovery{
						{Resource: "widgets", Scope: apidiscoveryv2.ScopeNamespace, Verbs: []string{"get", "list", "delete"}, ResponseKind: &metav1.GroupVersionKind{Group: name, Version: "v1", Kind: "Widget"}},
					}}}
					list.Items = append(list.Items, group)
				}
			}
			w.Header().Set("Content-Type", aggregatedContentType)
			_ = json.NewEncoder(w).Encode(list)
		case r.URL.Path == "/api":
			viewJSON(w, metav1.APIVersions{Versions: []string{"v1"}})
		case r.URL.Path == "/apis":
			list := metav1.APIGroupList{}
			for index := range shape.groups {
				name := shape.groupName(index)
				gv := metav1.GroupVersionForDiscovery{GroupVersion: name + "/v1", Version: "v1"}
				list.Groups = append(list.Groups, metav1.APIGroup{Name: name, PreferredVersion: gv, Versions: []metav1.GroupVersionForDiscovery{gv}})
			}
			viewJSON(w, list)
		case r.URL.Path == "/api/v1":
			viewJSON(w, metav1.APIResourceList{APIResources: []metav1.APIResource{{Name: "configmaps", Kind: "ConfigMap", Namespaced: true, Verbs: metav1.Verbs{"list", "get", "delete"}}}})
		case strings.HasPrefix(r.URL.Path, "/apis/"):
			group := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/apis/"), "/v1")
			if group == shape.brokenGroup {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			viewJSON(w, metav1.APIResourceList{APIResources: []metav1.APIResource{{Name: "widgets", Kind: "Widget", Namespaced: true, Verbs: metav1.Verbs{"list", "get", "delete"}}}})
		default:
			http.NotFound(w, r)
		}
	}
}

func TestAggregatedDiscoveryBuildsTheCatalogWithTwoRequests(t *testing.T) {
	t.Parallel()
	var requests atomic.Int64
	backend := viewBackend(t, clusterShape{groups: 300, requests: &requests, aggregated: true}.handler())
	catalog, err := backend.DiscoverResources(t.Context(), viewBinding, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("API requests = %d, want exactly 2 (/api and /apis) for 300 CRD groups", got)
	}
	if catalog.Source != "aggregated" || len(catalog.Resources) != 302 || !catalog.Fresh || catalog.SyncedAt == nil || catalog.Origin != "memory" {
		t.Fatalf("catalog metadata: source=%s resources=%d fresh=%v origin=%s", catalog.Source, len(catalog.Resources), catalog.Fresh, catalog.Origin)
	}
	for _, resource := range catalog.Resources {
		if strings.Contains(resource.Resource, "/") {
			t.Fatalf("subresource leaked into the catalog: %s", resource.Resource)
		}
	}
	found, ok := backend.discoveryStore().Find(backend.discoveryKey(viewBinding), resources.DynamicResource{Version: "v1", Resource: "configmaps", Namespaced: true})
	if !ok || !found.CanDelete() || len(found.ShortNames) != 1 {
		t.Fatalf("verbs and short names must be kept: %#v / %v", found, ok)
	}
	if node, ok := backend.discoveryStore().Find(backend.discoveryKey(viewBinding), resources.DynamicResource{Version: "v1", Resource: "nodes"}); !ok || node.CanDelete() {
		t.Fatal("a resource without the delete verb must not be deletable")
	}
}

func TestAggregatedDiscoveryReportsStaleGroupVersionsAsPartialFailures(t *testing.T) {
	t.Parallel()
	var requests atomic.Int64
	backend := viewBackend(t, clusterShape{groups: 5, requests: &requests, aggregated: true, brokenGroup: "g002.example.test"}.handler())
	catalog, err := backend.DiscoverResources(t.Context(), viewBinding, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Failures) != 1 || catalog.Failures[0].GroupVersion != "g002.example.test/v1" || catalog.Fresh == false {
		t.Fatalf("failures: %#v", catalog.Failures)
	}
	if len(catalog.Resources) != 6 {
		t.Fatalf("the 4 healthy groups plus configmaps and nodes must still be listed: %d", len(catalog.Resources))
	}
}

func TestLegacyDiscoveryFallbackStillWorksAndIsolatesFailures(t *testing.T) {
	t.Parallel()
	var requests atomic.Int64
	backend := viewBackend(t, clusterShape{groups: 6, requests: &requests, brokenGroup: "g003.example.test"}.handler())
	catalog, err := backend.DiscoverResources(t.Context(), viewBinding, true)
	if err != nil {
		t.Fatal(err)
	}
	if catalog.Source != "legacy" || len(catalog.Resources) != 6 || len(catalog.Failures) != 1 || catalog.Failures[0].GroupVersion != "g003.example.test/v1" {
		t.Fatalf("legacy catalog: source=%s resources=%d failures=%#v", catalog.Source, len(catalog.Resources), catalog.Failures)
	}
	if strings.Contains(catalog.Failures[0].Message, "boom") {
		t.Fatal("upstream error text must not reach the catalog")
	}
}

func TestDiscoveryReadPathNeverWaitsForTheCluster(t *testing.T) {
	t.Parallel()
	var requests atomic.Int64
	release := make(chan struct{})
	shape := clusterShape{groups: 3, requests: &requests, aggregated: true}
	inner := shape.handler()
	backend := viewBackend(t, func(w http.ResponseWriter, r *http.Request) {
		<-release
		inner(w, r)
	})
	started := time.Now()
	cold := backend.CachedDiscovery(t.Context(), viewBinding)
	if time.Since(started) > 500*time.Millisecond {
		t.Fatal("the cached read path blocked on the cluster")
	}
	if len(cold.Resources) != 0 || cold.Origin != "none" || cold.SyncedAt != nil || !cold.Syncing {
		t.Fatalf("a cold read must say nothing is cached and a sync is running: %#v", cold)
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for !backend.CachedDiscovery(t.Context(), viewBinding).Fresh {
		if time.Now().After(deadline) {
			t.Fatal("the background warm-up never completed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := backend.CachedDiscovery(t.Context(), viewBinding); len(got.Resources) != 5 || got.Syncing {
		t.Fatalf("warm read: %#v", got)
	}
}

func TestDiscoverySurvivesRestartThroughThePersistentCache(t *testing.T) {
	var requests atomic.Int64
	directory := filepath.Join(t.TempDir(), "discovery")
	disk, err := discoverycache.NewDisk(directory)
	if err != nil {
		t.Fatal(err)
	}
	first := viewBackend(t, clusterShape{groups: 4, requests: &requests, aggregated: true}.handler())
	first.discovery = resources.NewDiscoveryStore(resources.DiscoveryStoreConfig{Persistence: disk})
	if _, err := first.DiscoverResources(t.Context(), viewBinding, true); err != nil {
		t.Fatal(err)
	}
	first.discoveryStore().Close()
	entries, _ := os.ReadDir(directory)
	if len(entries) != 1 {
		t.Fatalf("expected one persisted catalog, got %d", len(entries))
	}

	// A new process opens the screen while the API server is unreachable.
	var offlineRequests atomic.Int64
	second := viewBackend(t, func(w http.ResponseWriter, _ *http.Request) {
		offlineRequests.Add(1)
		http.Error(w, "down", http.StatusServiceUnavailable)
	})
	// Ten minutes later the persisted catalog is past its freshness window.
	later := func() time.Time { return time.Now().Add(10 * time.Minute) }
	second.discovery = resources.NewDiscoveryStore(resources.DiscoveryStoreConfig{Persistence: disk, Now: later})
	started := time.Now()
	catalog := second.CachedDiscovery(t.Context(), viewBinding)
	if time.Since(started) > 200*time.Millisecond {
		t.Fatalf("opening from the disk cache took %s, want under 200ms", time.Since(started))
	}
	if catalog.Origin != "disk" || len(catalog.Resources) != 6 || catalog.SyncedAt == nil {
		t.Fatalf("persisted catalog: origin=%s resources=%d", catalog.Origin, len(catalog.Resources))
	}
	// The last valid catalog is kept while the API is down and never claims to
	// be current once its window has passed.
	deadline := time.Now().Add(5 * time.Second)
	for second.discoveryStore().Snapshot(second.discoveryKey(viewBinding)).LastError == nil {
		if time.Now().After(deadline) {
			t.Fatal("the failed revalidation was never recorded")
		}
		time.Sleep(5 * time.Millisecond)
	}
	after := second.CachedDiscovery(t.Context(), viewBinding)
	if len(after.Resources) != 6 || after.LastError == nil || after.Origin == "none" {
		t.Fatalf("last valid catalog must survive an outage: %#v", after)
	}
	forced, err := second.DiscoverResources(t.Context(), viewBinding, true)
	if err != nil || len(forced.Resources) != 6 || forced.LastError == nil {
		t.Fatalf("a failed manual sync must keep the last valid catalog and report the error: %#v / %v", forced, err)
	}
}

func TestCatalogDoesNotSurviveAChangeOfIdentity(t *testing.T) {
	t.Parallel()
	var requests atomic.Int64
	backend := viewBackend(t, clusterShape{groups: 2, requests: &requests, aggregated: true}.handler())
	if _, err := backend.DiscoverResources(t.Context(), viewBinding, true); err != nil {
		t.Fatal(err)
	}
	other := viewBinding
	other.Cluster = "another-cluster"
	if snapshot := backend.CachedDiscovery(t.Context(), other); len(snapshot.Resources) != 0 {
		t.Fatalf("another cluster must not see this catalog: %d resources", len(snapshot.Resources))
	}
}

func TestInvalidateDiscoveryRevalidatesInTheBackgroundKeepingTheCatalogReadable(t *testing.T) {
	t.Parallel()
	var requests atomic.Int64
	backend := viewBackend(t, clusterShape{groups: 2, requests: &requests, aggregated: true}.handler())
	if _, err := backend.DiscoverResources(t.Context(), viewBinding, true); err != nil {
		t.Fatal(err)
	}
	before := requests.Load()
	backend.InvalidateDiscovery(viewBinding)
	if got := backend.CachedDiscovery(t.Context(), viewBinding); len(got.Resources) != 4 {
		t.Fatal("an invalidated catalog must stay readable")
	}
	deadline := time.Now().Add(5 * time.Second)
	for requests.Load() == before {
		if time.Now().After(deadline) {
			t.Fatal("invalidation did not trigger a revalidation")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestConcurrentDiscoveryRequestsShareOneSync(t *testing.T) {
	t.Parallel()
	var requests atomic.Int64
	backend := viewBackend(t, clusterShape{groups: 20, latency: 10 * time.Millisecond, requests: &requests, aggregated: true}.handler())
	done := make(chan error, 30)
	for range 30 {
		go func() {
			_, err := backend.DiscoverResources(context.Background(), viewBinding, true)
			done <- err
		}()
	}
	for range 30 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if got := requests.Load(); got > 4 {
		t.Fatalf("30 concurrent syncs issued %d API requests, want one shared sync (2 requests)", got)
	}
}

func TestDiscoveryDoesNotLeakGoroutines(t *testing.T) {
	var requests atomic.Int64
	before := runtime.NumGoroutine()
	for range 3 {
		backend := viewBackend(t, clusterShape{groups: 10, requests: &requests, aggregated: true}.handler())
		_, _ = backend.DiscoverResources(t.Context(), viewBinding, true)
		backend.WarmDiscovery(viewBinding)
		backend.discoveryStore().Close()
	}
	time.Sleep(200 * time.Millisecond)
	// The fake API servers of viewBackend close with the test, so only the
	// goroutines owned by the discovery store are counted.
	buffer := make([]byte, 1<<20)
	stacks := string(buffer[:runtime.Stack(buffer, true)])
	if owned := strings.Count(stacks, "DiscoveryStore).run"); owned != 0 {
		t.Fatalf("%d discovery sync goroutines leaked after Close (total goroutines %d -> %d)", owned, before, runtime.NumGoroutine())
	}
}

func BenchmarkColdDiscovery300CRDGroups(b *testing.B) {
	for _, mode := range []struct {
		name       string
		aggregated bool
	}{{"legacy_sweep", false}, {"aggregated", true}} {
		b.Run(mode.name, func(b *testing.B) {
			var requests atomic.Int64
			backend := viewBackend(b, clusterShape{groups: 300, latency: 5 * time.Millisecond, requests: &requests, aggregated: mode.aggregated}.handler())
			b.ResetTimer()
			for range b.N {
				backend.discovery = resources.NewDiscoveryStore(resources.DiscoveryStoreConfig{})
				if _, err := backend.DiscoverResources(b.Context(), viewBinding, true); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(requests.Load())/float64(b.N), "api_requests/sync")
		})
	}
}

func BenchmarkWarmDiscoveryLookup(b *testing.B) {
	var requests atomic.Int64
	backend := viewBackend(b, clusterShape{groups: 300, requests: &requests, aggregated: true}.handler())
	if _, err := backend.DiscoverResources(b.Context(), viewBinding, true); err != nil {
		b.Fatal(err)
	}
	target := resources.DynamicResource{Group: "g150.example.test", Version: "v1", Resource: "widgets", Namespaced: true}
	b.ResetTimer()
	for range b.N {
		if _, err := backend.resolveDynamicResource(b.Context(), viewBinding, target); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(requests.Load()-2), "extra_api_requests")
}
