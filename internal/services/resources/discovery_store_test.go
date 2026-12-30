package resources

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type discoveryClock struct {
	mu  sync.Mutex
	now time.Time
}

func (clock *discoveryClock) Now() time.Time {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	return clock.now
}

func (clock *discoveryClock) Advance(delta time.Duration) {
	clock.mu.Lock()
	clock.now = clock.now.Add(delta)
	clock.mu.Unlock()
}

type memoryPersistence struct {
	mu    sync.Mutex
	saved map[string]DiscoveryCatalog
	saves atomic.Int32
}

func (store *memoryPersistence) Load(key string) (DiscoveryCatalog, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	catalog, ok := store.saved[key]
	return catalog, ok
}

func (store *memoryPersistence) Save(key string, catalog DiscoveryCatalog) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.saved == nil {
		store.saved = map[string]DiscoveryCatalog{}
	}
	store.saved[key] = catalog
	store.saves.Add(1)
	return nil
}

func (store *memoryPersistence) Remove(key string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	delete(store.saved, key)
}

func widget(resource, group string) DiscoveredResource {
	return DiscoveredResource{
		DynamicResource: DynamicResource{Group: group, Version: "v1", Resource: resource, Kind: "Widget", Namespaced: true},
		Verbs:           []string{"get", "list", "delete"},
	}
}

func newTestStore(t *testing.T, persistence DiscoveryPersistence) (*DiscoveryStore, *discoveryClock) {
	t.Helper()
	clock := &discoveryClock{now: time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)}
	store := NewDiscoveryStore(DiscoveryStoreConfig{Persistence: persistence, Now: clock.Now, Jitter: func() float64 { return 1 }})
	t.Cleanup(store.Close)
	return store, clock
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition was not met in time")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestDiscoveryStoreCoalescesConcurrentRequestsIntoOneSync(t *testing.T) {
	t.Parallel()
	store, _ := newTestStore(t, nil)
	var calls atomic.Int32
	release := make(chan struct{})
	loader := func(context.Context) (DiscoveryCatalog, error) {
		calls.Add(1)
		<-release
		return DiscoveryCatalog{Resources: []DiscoveredResource{widget("widgets", "a.test")}, Source: "aggregated"}, nil
	}
	var wg sync.WaitGroup
	var started atomic.Int32
	for range 20 {
		wg.Go(func() {
			started.Add(1)
			store.Ensure("k", loader)
			if _, err := store.Sync(t.Context(), "k", loader); err != nil {
				t.Error(err)
			}
		})
	}
	// A caller that arrives after the sync finished legitimately starts a new
	// one, so hold the loader until every caller is waiting on the shared sync.
	waitFor(t, func() bool { return calls.Load() == 1 && started.Load() == 20 })
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("loader calls = %d, want exactly 1 shared sync", got)
	}
	snapshot := store.Snapshot("k")
	if !snapshot.Loaded || !snapshot.Fresh || len(snapshot.Catalog.Resources) != 1 || snapshot.Origin != "memory" {
		t.Fatalf("snapshot after sync: %#v", snapshot)
	}
}

func TestDiscoveryStoreServesStaleCatalogImmediatelyAndRevalidates(t *testing.T) {
	t.Parallel()
	store, clock := newTestStore(t, nil)
	var calls atomic.Int32
	block := make(chan struct{})
	loader := func(context.Context) (DiscoveryCatalog, error) {
		if calls.Add(1) > 1 {
			<-block
		}
		return DiscoveryCatalog{Resources: []DiscoveredResource{widget("widgets", "a.test")}}, nil
	}
	if _, err := store.Sync(t.Context(), "k", loader); err != nil {
		t.Fatal(err)
	}
	clock.Advance(DefaultDiscoveryFreshFor + time.Second)
	started := time.Now()
	store.Ensure("k", loader)
	snapshot := store.Snapshot("k")
	if time.Since(started) > time.Second {
		t.Fatal("a stale read must not wait for the network")
	}
	if snapshot.Fresh || !snapshot.Loaded || len(snapshot.Catalog.Resources) != 1 {
		t.Fatalf("stale snapshot must keep data but not claim freshness: %#v", snapshot)
	}
	waitFor(t, func() bool { return store.Snapshot("k").Syncing })
	close(block)
	waitFor(t, func() bool { return store.Snapshot("k").Fresh })
}

func TestDiscoveryStoreKeepsLastValidCatalogWhenSyncFailsAndBacksOff(t *testing.T) {
	t.Parallel()
	store, clock := newTestStore(t, nil)
	var calls atomic.Int32
	fail := atomic.Bool{}
	loader := func(context.Context) (DiscoveryCatalog, error) {
		calls.Add(1)
		if fail.Load() {
			return DiscoveryCatalog{}, errors.New("api unavailable")
		}
		return DiscoveryCatalog{Resources: []DiscoveredResource{widget("widgets", "a.test")}}, nil
	}
	if _, err := store.Sync(t.Context(), "k", loader); err != nil {
		t.Fatal(err)
	}
	fail.Store(true)
	clock.Advance(DefaultDiscoveryFreshFor + time.Second)
	snapshot, err := store.Sync(t.Context(), "k", loader)
	if err == nil {
		t.Fatal("a failed sync must report its error")
	}
	if len(snapshot.Catalog.Resources) != 1 || snapshot.Fresh || snapshot.LastError == nil {
		t.Fatalf("last valid catalog must survive as stale with the error: %#v", snapshot)
	}
	before := calls.Load()
	store.Ensure("k", loader)
	time.Sleep(20 * time.Millisecond)
	if calls.Load() != before {
		t.Fatal("background retry ignored the failure backoff")
	}
	clock.Advance(discoveryBackoffBase + time.Second)
	fail.Store(false)
	store.Ensure("k", loader)
	waitFor(t, func() bool { return store.Snapshot("k").Fresh })
	if store.Snapshot("k").LastError != nil {
		t.Fatal("a successful sync must clear the error")
	}
}

func TestDiscoveryStoreCancellationIsNotAFailure(t *testing.T) {
	t.Parallel()
	store, _ := newTestStore(t, nil)
	started := make(chan struct{})
	loader := func(ctx context.Context) (DiscoveryCatalog, error) {
		close(started)
		<-ctx.Done()
		return DiscoveryCatalog{}, context.Canceled
	}
	store.Ensure("k", loader)
	<-started
	store.Close()
	snapshot := store.Snapshot("k")
	if snapshot.LastError != nil {
		t.Fatalf("a canceled sync must not be recorded as a failure: %#v", snapshot.LastError)
	}
	if store.InflightCount() != 0 {
		t.Fatal("sync leaked after Close")
	}
}

func TestDiscoveryStoreKeepsResourcesOfGroupVersionsThatFailToRefresh(t *testing.T) {
	t.Parallel()
	store, clock := newTestStore(t, nil)
	first := func(context.Context) (DiscoveryCatalog, error) {
		return DiscoveryCatalog{Resources: []DiscoveredResource{widget("widgets", "a.test"), widget("gadgets", "b.test")}}, nil
	}
	if _, err := store.Sync(t.Context(), "k", first); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Minute)
	partial := func(context.Context) (DiscoveryCatalog, error) {
		return DiscoveryCatalog{
			Resources: []DiscoveredResource{widget("widgets", "a.test")},
			Failures:  []DiscoveryFailure{{GroupVersion: "b.test/v1", Code: "CLUSTER_UNAVAILABLE", Message: "unavailable"}},
		}, nil
	}
	snapshot, err := store.Sync(t.Context(), "k", partial)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Catalog.Resources) != 2 || len(snapshot.Catalog.Failures) != 1 {
		t.Fatalf("a failed group-version must keep its last known resources and stay reported: %#v", snapshot.Catalog)
	}
	if snapshot.Removed != 0 {
		t.Fatalf("carried-over resources must not count as removed: %d", snapshot.Removed)
	}
	clock.Advance(DefaultDiscoveryPartialFreshFor + time.Second)
	if store.Snapshot("k").Fresh {
		t.Fatal("a partial catalog must go stale on the shorter window")
	}
}

func TestDiscoveryStoreReportsAddedAndRemovedResources(t *testing.T) {
	t.Parallel()
	store, clock := newTestStore(t, nil)
	_, _ = store.Sync(t.Context(), "k", func(context.Context) (DiscoveryCatalog, error) {
		return DiscoveryCatalog{Resources: []DiscoveredResource{widget("widgets", "a.test"), widget("gadgets", "b.test")}}, nil
	})
	clock.Advance(time.Second)
	snapshot, _ := store.Sync(t.Context(), "k", func(context.Context) (DiscoveryCatalog, error) {
		return DiscoveryCatalog{Resources: []DiscoveredResource{widget("widgets", "a.test"), widget("gizmos", "c.test"), widget("things", "d.test")}}, nil
	})
	if snapshot.Added != 2 || snapshot.Removed != 1 {
		t.Fatalf("added/removed = %d/%d, want 2/1", snapshot.Added, snapshot.Removed)
	}
}

func TestDiscoveryStorePersistsAndReloadsAsStaleDiskOrigin(t *testing.T) {
	t.Parallel()
	disk := &memoryPersistence{}
	store, clock := newTestStore(t, disk)
	if _, err := store.Sync(t.Context(), "k", func(context.Context) (DiscoveryCatalog, error) {
		return DiscoveryCatalog{Resources: []DiscoveredResource{widget("widgets", "a.test")}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return disk.saves.Load() == 1 })

	// A new process starts later. The persisted catalog is served at once, but
	// it is never presented as current once its window has passed.
	clock.Advance(time.Hour)
	reborn := NewDiscoveryStore(DiscoveryStoreConfig{Persistence: disk, Now: clock.Now})
	defer reborn.Close()
	snapshot := reborn.Snapshot("k")
	if !snapshot.Loaded || snapshot.Origin != "disk" || snapshot.Fresh || len(snapshot.Catalog.Resources) != 1 {
		t.Fatalf("persisted snapshot: %#v", snapshot)
	}
	if other := reborn.Snapshot("another-cluster"); other.Loaded {
		t.Fatal("a different cluster identity must never see this catalog")
	}
}

func TestDiscoveryStoreInvalidateKeepsCatalogButForcesRevalidation(t *testing.T) {
	t.Parallel()
	store, _ := newTestStore(t, nil)
	var calls atomic.Int32
	loader := func(context.Context) (DiscoveryCatalog, error) {
		calls.Add(1)
		return DiscoveryCatalog{Resources: []DiscoveredResource{widget("widgets", "a.test")}}, nil
	}
	_, _ = store.Sync(t.Context(), "k", loader)
	store.Ensure("k", loader)
	time.Sleep(10 * time.Millisecond)
	if calls.Load() != 1 {
		t.Fatal("a fresh catalog must not be resynced")
	}
	store.Invalidate("k")
	if snapshot := store.Snapshot("k"); snapshot.Fresh || len(snapshot.Catalog.Resources) != 1 {
		t.Fatalf("invalidated catalog must stay readable but stale: %#v", snapshot)
	}
	store.Ensure("k", loader)
	waitFor(t, func() bool { return calls.Load() == 2 && store.Snapshot("k").Fresh })
}

func TestDiscoveryStoreFindResolvesFromStaleCatalogWithoutNetwork(t *testing.T) {
	t.Parallel()
	store, clock := newTestStore(t, nil)
	_, _ = store.Sync(t.Context(), "k", func(context.Context) (DiscoveryCatalog, error) {
		return DiscoveryCatalog{Resources: []DiscoveredResource{widget("widgets", "a.test")}}, nil
	})
	clock.Advance(24 * time.Hour)
	found, ok := store.Find("k", DynamicResource{Group: "a.test", Version: "v1", Resource: "widgets", Namespaced: true})
	if !ok || found.Kind != "Widget" || !found.CanDelete() {
		t.Fatalf("find: %#v / %v", found, ok)
	}
	if _, ok := store.Find("k", DynamicResource{Group: "a.test", Version: "v1", Resource: "widgets", Namespaced: false}); ok {
		t.Fatal("scope is part of the identity")
	}
}

func TestDiscoveryStoreEvictsLeastRecentlyUsedIdentity(t *testing.T) {
	t.Parallel()
	clock := &discoveryClock{now: time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)}
	store := NewDiscoveryStore(DiscoveryStoreConfig{MaxEntries: 2, Now: clock.Now})
	defer store.Close()
	loader := func(context.Context) (DiscoveryCatalog, error) {
		return DiscoveryCatalog{Resources: []DiscoveredResource{widget("widgets", "a.test")}}, nil
	}
	for _, key := range []string{"one", "two"} {
		if _, err := store.Sync(t.Context(), key, loader); err != nil {
			t.Fatal(err)
		}
		clock.Advance(time.Second)
	}
	store.Snapshot("one")
	clock.Advance(time.Second)
	if _, err := store.Sync(t.Context(), "three", loader); err != nil {
		t.Fatal(err)
	}
	if !store.Snapshot("one").Loaded || !store.Snapshot("three").Loaded {
		t.Fatal("recently used identities must stay")
	}
	if store.Snapshot("two").Loaded {
		t.Fatal("the least recently used identity must be evicted")
	}
}

func TestDiscoveryStoreDoesNotLeakGoroutines(t *testing.T) {
	before := runtime.NumGoroutine()
	for range 5 {
		store := NewDiscoveryStore(DiscoveryStoreConfig{})
		for key := range 10 {
			name := string(rune('a' + key))
			store.Ensure(name, func(ctx context.Context) (DiscoveryCatalog, error) {
				select {
				case <-ctx.Done():
				case <-time.After(10 * time.Millisecond):
				}
				return DiscoveryCatalog{}, nil
			})
		}
		store.Close()
	}
	time.Sleep(50 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > before+2 {
		t.Fatalf("goroutines grew from %d to %d", before, after)
	}
}

func TestDiscoveryStoreSurvivesPanickingLoader(t *testing.T) {
	t.Parallel()
	store, _ := newTestStore(t, nil)
	_, err := store.Sync(t.Context(), "k", func(context.Context) (DiscoveryCatalog, error) { panic("boom") })
	if err == nil {
		t.Fatal("a panicking loader must become an error")
	}
	if store.InflightCount() != 0 {
		t.Fatal("the failed sync must be released")
	}
}

func TestDiscoverySnapshotDTOReportsAgeAndHidesVerbs(t *testing.T) {
	t.Parallel()
	store, _ := newTestStore(t, nil)
	_, _ = store.Sync(t.Context(), "k", func(context.Context) (DiscoveryCatalog, error) {
		return DiscoveryCatalog{Resources: []DiscoveredResource{widget("widgets", "a.test")}, Source: "aggregated"}, nil
	})
	dto := store.Snapshot("k").DTO()
	if dto.SyncedAt == nil || !dto.Fresh || dto.Origin != "memory" || dto.Source != "aggregated" || len(dto.Resources) != 1 {
		t.Fatalf("dto: %#v", dto)
	}
	empty := store.Snapshot("nothing").DTO()
	if empty.SyncedAt != nil || empty.Origin != "none" || empty.Resources == nil {
		t.Fatalf("empty dto must be explicit, not null: %#v", empty)
	}
}
