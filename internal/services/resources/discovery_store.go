package resources

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
	"sync"
	"time"
)

const (
	// DefaultDiscoveryFreshFor is how long a fully successful catalog is
	// reported as current. Older catalogs are still served immediately, but
	// marked stale and revalidated in the background.
	DefaultDiscoveryFreshFor = 5 * time.Minute
	// DefaultDiscoveryPartialFreshFor shortens the window when some API groups
	// failed, so the missing groups are retried soon.
	DefaultDiscoveryPartialFreshFor = 30 * time.Second
	DefaultDiscoverySyncTimeout     = 60 * time.Second
	DefaultDiscoveryMaxEntries      = 8
	DefaultDiscoveryConcurrentSyncs = 2

	discoveryBackoffBase = 15 * time.Second
	discoveryBackoffMax  = 10 * time.Minute
)

var errDiscoveryClosed = errors.New("resource discovery store is closed")

// DiscoveredResource is one served API resource. Verbs stay internal: they let
// the backend refuse operations the API server does not offer, but they are not
// part of the catalog DTO.
type DiscoveredResource struct {
	DynamicResource
	Verbs []string `json:"verbs,omitempty"`
}

// CanDelete reports whether the API server advertises the delete verb.
func (resource DiscoveredResource) CanDelete() bool { return slices.Contains(resource.Verbs, "delete") }

// DiscoveryCatalog is the credential-free result of one discovery sync.
type DiscoveryCatalog struct {
	Resources []DiscoveredResource `json:"resources"`
	Failures  []DiscoveryFailure   `json:"failures"`
	Truncated bool                 `json:"truncated"`
	SyncedAt  time.Time            `json:"syncedAt"`
	// Source is "aggregated" (one /api and one /apis request) or "legacy".
	Source string `json:"source"`
}

const (
	MaximumDiscoveredResources = 4096
	MaximumDiscoveryFailures   = 64
)

// Valid applies the same identity rules as a pinned custom view, so a catalog
// read back from disk can never smuggle an identity the API layer would refuse.
func (resource DiscoveredResource) Valid() bool {
	if !resource.DynamicResource.Valid() || !dynamicKind.MatchString(resource.Kind) || len(resource.ShortNames) > 16 || len(resource.Verbs) > 16 {
		return false
	}
	for _, name := range resource.ShortNames {
		if !dynamicSegment.MatchString(name) {
			return false
		}
	}
	for _, verb := range resource.Verbs {
		if !dynamicSegment.MatchString(verb) {
			return false
		}
	}
	return true
}

// ValidateDiscoveryCatalog rejects a catalog that is out of bounds or holds an
// invalid identity. Persisted catalogs are untrusted input.
func ValidateDiscoveryCatalog(catalog DiscoveryCatalog) error {
	if len(catalog.Resources) > MaximumDiscoveredResources || len(catalog.Failures) > MaximumDiscoveryFailures || catalog.SyncedAt.IsZero() {
		return errors.New("discovery catalog is out of bounds")
	}
	if catalog.Source != "" && catalog.Source != "aggregated" && catalog.Source != "legacy" {
		return errors.New("discovery catalog source is invalid")
	}
	seen := make(map[Collection]bool, len(catalog.Resources))
	for _, resource := range catalog.Resources {
		if !resource.Valid() || seen[resource.Collection()] {
			return errors.New("discovery catalog holds an invalid or duplicate resource")
		}
		seen[resource.Collection()] = true
	}
	return nil
}

// DiscoveryLoader performs one remote discovery sync. It must honour ctx.
type DiscoveryLoader func(context.Context) (DiscoveryCatalog, error)

// DiscoveryPersistence stores catalogs between sessions. Implementations must
// not store credentials; a catalog contains only API resource names.
type DiscoveryPersistence interface {
	Load(key string) (DiscoveryCatalog, bool)
	Save(key string, catalog DiscoveryCatalog) error
	Remove(key string)
}

// DiscoverySnapshot is what a reader gets without any network call.
type DiscoverySnapshot struct {
	Catalog   DiscoveryCatalog
	Loaded    bool
	Origin    string
	Fresh     bool
	Syncing   bool
	Added     int
	Removed   int
	LastError *DiscoveryFailure
}

// DTO converts a snapshot into the public catalog shape.
func (snapshot DiscoverySnapshot) DTO() ResourceDiscoveryDTO {
	dto := ResourceDiscoveryDTO{
		Resources: make([]DynamicResource, 0, len(snapshot.Catalog.Resources)),
		Failures:  append([]DiscoveryFailure{}, snapshot.Catalog.Failures...),
		Truncated: snapshot.Catalog.Truncated,
		Fresh:     snapshot.Fresh,
		Syncing:   snapshot.Syncing,
		Origin:    snapshot.Origin,
		Source:    snapshot.Catalog.Source,
		Added:     snapshot.Added,
		Removed:   snapshot.Removed,
		LastError: snapshot.LastError,
	}
	if dto.Origin == "" {
		dto.Origin = "none"
	}
	for _, resource := range snapshot.Catalog.Resources {
		dto.Resources = append(dto.Resources, resource.DynamicResource)
	}
	if snapshot.Loaded && !snapshot.Catalog.SyncedAt.IsZero() {
		syncedAt := snapshot.Catalog.SyncedAt.UTC().Format(time.RFC3339)
		dto.SyncedAt = &syncedAt
	}
	return dto
}

type discoveryEntry struct {
	catalog     DiscoveryCatalog
	loaded      bool
	origin      string
	invalidated bool
	added       int
	removed     int
	lastError   *DiscoveryFailure
	failures    int
	retryAfter  time.Time
	touched     time.Time
	index       map[Collection]int
}

type discoverySync struct {
	done   chan struct{}
	cancel context.CancelFunc
	err    error
}

// DiscoveryStoreConfig tunes the store. Zero values select the defaults.
type DiscoveryStoreConfig struct {
	Persistence DiscoveryPersistence
	FreshFor    time.Duration
	SyncTimeout time.Duration
	MaxEntries  int
	Concurrency int
	Now         func() time.Time
	// Jitter returns a multiplier in [0.8, 1.2] applied to retry backoff.
	Jitter func() float64
}

// DiscoveryStore keeps one API catalog per cluster identity. It is the single
// owner of discovery state: readers never wait for the network, a miss starts
// at most one coalesced sync per identity, and a failed sync never discards the
// last valid catalog. Identity must already include the cluster, context and
// credential identity, but not the selection generation, because the set of
// served APIs does not change when the user changes namespace scope.
type DiscoveryStore struct {
	mu          sync.Mutex
	entries     map[string]*discoveryEntry
	inflight    map[string]*discoverySync
	persistence DiscoveryPersistence
	freshFor    time.Duration
	syncTimeout time.Duration
	maxEntries  int
	slots       chan struct{}
	now         func() time.Time
	jitter      func() float64
	root        context.Context
	cancelRoot  context.CancelFunc
	wg          sync.WaitGroup
	closed      bool
}

func NewDiscoveryStore(config DiscoveryStoreConfig) *DiscoveryStore {
	if config.FreshFor <= 0 {
		config.FreshFor = DefaultDiscoveryFreshFor
	}
	if config.SyncTimeout <= 0 {
		config.SyncTimeout = DefaultDiscoverySyncTimeout
	}
	if config.MaxEntries <= 0 {
		config.MaxEntries = DefaultDiscoveryMaxEntries
	}
	if config.Concurrency <= 0 {
		config.Concurrency = DefaultDiscoveryConcurrentSyncs
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	if config.Jitter == nil {
		config.Jitter = func() float64 { return 0.8 + rand.Float64()*0.4 }
	}
	root, cancel := context.WithCancel(context.Background())
	return &DiscoveryStore{
		entries:     make(map[string]*discoveryEntry),
		inflight:    make(map[string]*discoverySync),
		persistence: config.Persistence,
		freshFor:    config.FreshFor,
		syncTimeout: config.SyncTimeout,
		maxEntries:  config.MaxEntries,
		slots:       make(chan struct{}, config.Concurrency),
		now:         config.Now,
		jitter:      config.Jitter,
		root:        root,
		cancelRoot:  cancel,
	}
}

// Snapshot returns the best catalog available without touching the network:
// memory first, then the persisted catalog from a previous session.
func (store *DiscoveryStore) Snapshot(key string) DiscoverySnapshot {
	store.ensureEntry(key)
	store.mu.Lock()
	defer store.mu.Unlock()
	entry := store.entries[key]
	if entry == nil {
		return DiscoverySnapshot{Origin: "none"}
	}
	return store.snapshotLocked(key, entry)
}

// Ensure starts a background sync when the catalog is missing or stale. It
// returns immediately and is a no-op while a sync is running, while the
// catalog is fresh, or while a recent failure's backoff has not elapsed.
func (store *DiscoveryStore) Ensure(key string, loader DiscoveryLoader) {
	store.ensureEntry(key)
	store.mu.Lock()
	defer store.mu.Unlock()
	entry := store.entries[key]
	if store.closed || entry == nil || store.freshLocked(entry) || store.inflight[key] != nil || store.now().Before(entry.retryAfter) {
		return
	}
	store.startLocked(key, loader)
}

// Sync forces a refresh and waits for it, joining a running sync instead of
// starting a second one. On failure the returned snapshot still holds the last
// valid catalog, so a caller can keep showing it as stale.
func (store *DiscoveryStore) Sync(ctx context.Context, key string, loader DiscoveryLoader) (DiscoverySnapshot, error) {
	store.ensureEntry(key)
	store.mu.Lock()
	if store.closed {
		snapshot := DiscoverySnapshot{Origin: "none"}
		store.mu.Unlock()
		return snapshot, errDiscoveryClosed
	}
	call := store.inflight[key]
	if call == nil {
		call = store.startLocked(key, loader)
	}
	store.mu.Unlock()
	select {
	case <-call.done:
	case <-ctx.Done():
		return store.Snapshot(key), ctx.Err()
	}
	return store.Snapshot(key), call.err
}

// Invalidate marks the catalog stale without discarding it, so the next
// Ensure revalidates while readers keep getting the last valid catalog.
func (store *DiscoveryStore) Invalidate(key string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if entry := store.entries[key]; entry != nil {
		entry.invalidated = true
		entry.retryAfter = time.Time{}
	}
}

// Find resolves a resource identity from the best available catalog without
// any network call. The result may come from a stale catalog.
func (store *DiscoveryStore) Find(key string, target DynamicResource) (DiscoveredResource, bool) {
	store.ensureEntry(key)
	store.mu.Lock()
	defer store.mu.Unlock()
	entry := store.entries[key]
	if entry == nil || !entry.loaded {
		return DiscoveredResource{}, false
	}
	entry.touched = store.now()
	if entry.index == nil {
		entry.index = make(map[Collection]int, len(entry.catalog.Resources))
		for index, resource := range entry.catalog.Resources {
			entry.index[resource.Collection()] = index
		}
	}
	index, ok := entry.index[target.Collection()]
	if !ok {
		return DiscoveredResource{}, false
	}
	return entry.catalog.Resources[index], true
}

// InflightCount reports running syncs; tests use it to prove nothing leaks.
func (store *DiscoveryStore) InflightCount() int {
	store.mu.Lock()
	defer store.mu.Unlock()
	return len(store.inflight)
}

// Close cancels running syncs and waits for their goroutines.
func (store *DiscoveryStore) Close() {
	store.mu.Lock()
	store.closed = true
	store.mu.Unlock()
	store.cancelRoot()
	store.wg.Wait()
}

func (store *DiscoveryStore) ensureEntry(key string) {
	store.mu.Lock()
	_, ok := store.entries[key]
	store.mu.Unlock()
	if ok {
		return
	}
	var persisted DiscoveryCatalog
	var found bool
	if store.persistence != nil {
		persisted, found = store.persistence.Load(key)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if _, ok := store.entries[key]; ok {
		return
	}
	entry := &discoveryEntry{touched: store.now()}
	if found {
		entry.catalog, entry.loaded, entry.origin = persisted, true, "disk"
	}
	store.entries[key] = entry
	store.evictLocked(key)
}

// evictLocked drops the least recently used identities beyond the bound. An
// identity with a running sync is never evicted.
func (store *DiscoveryStore) evictLocked(keep string) {
	for len(store.entries) > store.maxEntries {
		oldestKey, oldest := "", time.Time{}
		for key, entry := range store.entries {
			if key == keep || store.inflight[key] != nil {
				continue
			}
			if oldestKey == "" || entry.touched.Before(oldest) {
				oldestKey, oldest = key, entry.touched
			}
		}
		if oldestKey == "" {
			return
		}
		delete(store.entries, oldestKey)
	}
}

func (store *DiscoveryStore) freshLocked(entry *discoveryEntry) bool {
	if !entry.loaded || entry.invalidated || entry.catalog.SyncedAt.IsZero() {
		return false
	}
	window := store.freshFor
	if len(entry.catalog.Failures) > 0 {
		window = min(window, DefaultDiscoveryPartialFreshFor)
	}
	return store.now().Sub(entry.catalog.SyncedAt) < window
}

func (store *DiscoveryStore) snapshotLocked(key string, entry *discoveryEntry) DiscoverySnapshot {
	entry.touched = store.now()
	snapshot := DiscoverySnapshot{
		Loaded:  entry.loaded,
		Origin:  "none",
		Fresh:   store.freshLocked(entry),
		Syncing: store.inflight[key] != nil,
		Added:   entry.added,
		Removed: entry.removed,
	}
	if entry.lastError != nil {
		failure := *entry.lastError
		snapshot.LastError = &failure
	}
	if entry.loaded {
		snapshot.Origin = entry.origin
		// The catalog is immutable once published, so sharing it is safe.
		snapshot.Catalog = entry.catalog
	}
	return snapshot
}

func (store *DiscoveryStore) startLocked(key string, loader DiscoveryLoader) *discoverySync {
	ctx, cancel := context.WithTimeout(store.root, store.syncTimeout)
	call := &discoverySync{done: make(chan struct{}), cancel: cancel}
	store.inflight[key] = call
	store.wg.Add(1)
	go store.run(ctx, key, call, loader)
	return call
}

func (store *DiscoveryStore) run(ctx context.Context, key string, call *discoverySync, loader DiscoveryLoader) {
	defer store.wg.Done()
	defer call.cancel()
	var catalog DiscoveryCatalog
	var err error
	select {
	case store.slots <- struct{}{}:
		catalog, err = loadRecovering(ctx, loader)
		<-store.slots
	case <-ctx.Done():
		err = ctx.Err()
	}
	store.finish(key, call, catalog, err)
}

func loadRecovering(ctx context.Context, loader DiscoveryLoader) (catalog DiscoveryCatalog, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("resource discovery loader panicked")
		}
	}()
	return loader(ctx)
}

func (store *DiscoveryStore) finish(key string, call *discoverySync, catalog DiscoveryCatalog, err error) {
	now := store.now()
	var persist *DiscoveryCatalog
	store.mu.Lock()
	entry := store.entries[key]
	if entry == nil {
		entry = &discoveryEntry{touched: now}
		store.entries[key] = entry
	}
	switch {
	case err == nil:
		catalog = carryOverFailedGroupVersions(entry, catalog)
		catalog.SyncedAt = now.UTC()
		sortCatalog(&catalog)
		entry.added, entry.removed = diffCatalogs(entry, catalog)
		entry.catalog, entry.loaded, entry.origin = catalog, true, "memory"
		entry.index = nil
		entry.invalidated = false
		entry.lastError = nil
		entry.failures = 0
		entry.retryAfter = time.Time{}
		copied := catalog
		persist = &copied
	case errors.Is(err, context.Canceled):
		// A canceled sync (selection change, shutdown) says nothing about the
		// cluster, so it neither counts as a failure nor delays a retry.
	default:
		entry.failures++
		entry.lastError = &DiscoveryFailure{Code: string(ErrorCodeOf(err)), Message: PublicMessage(err)}
		entry.retryAfter = now.Add(store.backoff(entry.failures))
	}
	delete(store.inflight, key)
	store.evictLocked(key)
	store.mu.Unlock()
	call.err = err
	close(call.done)
	if persist != nil && store.persistence != nil {
		_ = store.persistence.Save(key, *persist)
	}
}

func (store *DiscoveryStore) backoff(failures int) time.Duration {
	delay := discoveryBackoffBase
	for range failures - 1 {
		delay *= 2
		if delay >= discoveryBackoffMax {
			delay = discoveryBackoffMax
			break
		}
	}
	return time.Duration(float64(delay) * store.jitter())
}

// resourceGroupVersion matches the GroupVersion text of DiscoveryFailure.
func resourceGroupVersion(resource DynamicResource) string {
	if resource.Group == "" {
		return resource.Version
	}
	return resource.Group + "/" + resource.Version
}

// carryOverFailedGroupVersions keeps the last known resources of every group
// version that failed in this sync, so one broken aggregated API never makes a
// previously discovered resource disappear. The failure stays reported.
func carryOverFailedGroupVersions(previous *discoveryEntry, next DiscoveryCatalog) DiscoveryCatalog {
	if !previous.loaded || len(next.Failures) == 0 {
		return next
	}
	failed := make(map[string]bool, len(next.Failures))
	for _, failure := range next.Failures {
		failed[failure.GroupVersion] = true
	}
	present := make(map[Collection]bool, len(next.Resources))
	for _, resource := range next.Resources {
		present[resource.Collection()] = true
	}
	for _, resource := range previous.catalog.Resources {
		if failed[resourceGroupVersion(resource.DynamicResource)] && !present[resource.Collection()] {
			next.Resources = append(next.Resources, resource)
		}
	}
	return next
}

func diffCatalogs(previous *discoveryEntry, next DiscoveryCatalog) (added, removed int) {
	if !previous.loaded {
		return 0, 0
	}
	old := make(map[Collection]bool, len(previous.catalog.Resources))
	for _, resource := range previous.catalog.Resources {
		old[resource.Collection()] = true
	}
	current := make(map[Collection]bool, len(next.Resources))
	for _, resource := range next.Resources {
		identity := resource.Collection()
		current[identity] = true
		if !old[identity] {
			added++
		}
	}
	for identity := range old {
		if !current[identity] {
			removed++
		}
	}
	return added, removed
}

// sortCatalog orders by resource name, then preferred version first, so the
// presentation is deterministic and the preferred version leads its group.
func sortCatalog(catalog *DiscoveryCatalog) {
	sort.SliceStable(catalog.Resources, func(i, j int) bool {
		a, b := catalog.Resources[i], catalog.Resources[j]
		if a.Resource != b.Resource {
			return a.Resource < b.Resource
		}
		if a.Group != b.Group {
			return a.Group < b.Group
		}
		if a.Preferred != b.Preferred {
			return a.Preferred
		}
		return a.Version > b.Version
	})
}
