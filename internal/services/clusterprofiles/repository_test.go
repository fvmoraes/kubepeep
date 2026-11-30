package clusterprofiles

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/fvmoraes/kubepeep/internal/adapters/sqlite"
)

type fixedActiveProfile int64

func (profile fixedActiveProfile) ActiveProfileID() int64 { return int64(profile) }

func testRepository(t *testing.T) (*Repository, *sqlite.Store) {
	t.Helper()
	store, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "kubePeep.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	repository, err := NewRepository(store.SQLDB())
	if err != nil {
		t.Fatal(err)
	}
	repository.now = func() time.Time { return time.Date(2026, time.August, 10, 12, 0, 0, 0, time.UTC) }
	return repository, store
}

func TestRemovePreservesFileAndPreventsAutomaticReconcile(t *testing.T) {
	repository, store := testRepository(t)
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "config")
	const fileContent = "a configuration outside of the application database"
	if err := os.WriteFile(path, []byte(fileContent), 0o600); err != nil {
		t.Fatal(err)
	}
	created, _, err := repository.Reconcile(ctx, "Development", []string{path}, true)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := repository.Reconcile(ctx, "Other", []string{filepath.Join(t.TempDir(), "other")}, false)
	if err != nil {
		t.Fatal(err)
	}
	contextName := "development"
	if _, err := repository.SetContext(ctx, created.ID, &contextName, false); err != nil {
		t.Fatal(err)
	}
	if err := repository.Remove(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if bytes, err := os.ReadFile(path); err != nil || string(bytes) != fileContent {
		t.Fatalf("the source file changed: %v", err)
	}
	reopened, err := NewRepository(store.SQLDB())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Get(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed profile remained visible: %v", err)
	}
	if _, _, err := reopened.Reconcile(ctx, "Discovered again", []string{path}, false); !errors.Is(err, ErrRemoved) {
		t.Fatalf("removed profile was rediscovered: %v", err)
	}
	if current, err := reopened.Default(ctx); err != nil || current.ID != other.ID {
		t.Fatalf("default profile = %v, err=%v", current.ID, err)
	}
	if restored, _, err := reopened.reconcile(ctx, "Explicit re-import", []string{path}, false, true); err != nil || restored.ID != created.ID || restored.Context == nil || *restored.Context != contextName || restored.IsDefault {
		t.Fatalf("restored = %#v, err=%v", restored, err)
	}
}

func TestRemoveFilePreservesRemainingSourcesAndPositionAcrossReopen(t *testing.T) {
	repository, store := testRepository(t)
	ctx := t.Context()
	directory := t.TempDir()
	removed, remaining := filepath.Join(directory, "old.yaml"), filepath.Join(directory, "new.yaml")
	const original = "original kubeconfig contents"
	if err := os.WriteFile(removed, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	combined, _, err := repository.Reconcile(ctx, "Combined", []string{removed, remaining}, true)
	if err != nil {
		t.Fatal(err)
	}
	duplicate, _, err := repository.Reconcile(ctx, "Same file", []string{removed}, false)
	if err != nil {
		t.Fatal(err)
	}
	oldContext := "host-from-the-removed-file"
	if _, err := repository.SetContext(ctx, combined.ID, &oldContext, false); err != nil {
		t.Fatal(err)
	}
	if err := repository.RemoveFile(ctx, combined.ID, 0); err != nil {
		t.Fatal(err)
	}
	if err := repository.RemoveFile(ctx, combined.ID, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a stale file position could remove the remaining file: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sqlite.Open(ctx, store.Path())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	repository, err = NewRepository(reopened.SQLDB())
	if err != nil {
		t.Fatal(err)
	}
	current, err := repository.Default(ctx)
	if err != nil || current.ID != combined.ID || !slices.Equal(current.Paths, []string{remaining}) || current.Context != nil {
		t.Fatalf("the remaining default profile was not preserved: %+v, %v", current, err)
	}
	if files := ToDTO(current, "").KubeconfigFiles; len(files) != 1 || files[0].Position != 1 {
		t.Fatalf("visible file position changed: %+v", files)
	}
	if _, err := repository.Get(ctx, duplicate.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the same path remained visible in another profile: %v", err)
	}
	if got, _, err := repository.Reconcile(ctx, "Remaining discovered config", []string{remaining}, false); err != nil || got.ID != combined.ID {
		t.Fatalf("remaining files lost the existing profile: %+v, %v", got, err)
	}
	if _, _, err := repository.Reconcile(ctx, "Reordered discovery", []string{remaining, removed}, false); !errors.Is(err, ErrRemoved) {
		t.Fatalf("a reordered source rediscovered a dismissed path: %v", err)
	}
	if got, _, err := repository.reconcile(ctx, "Explicit re-import", []string{removed}, false, true); err != nil || got.ID != duplicate.ID {
		t.Fatalf("explicit re-add did not restore the existing source: %+v, %v", got, err)
	}
	if data, err := os.ReadFile(removed); err != nil || string(data) != original {
		t.Fatalf("the kubeconfig file on disk changed: %v", err)
	}
}

func TestReconcileUsesOrderedPathIdentityAndNeverStoresFingerprint(t *testing.T) {
	repository, store := testRepository(t)
	ctx := context.Background()
	root := t.TempDir()
	first := filepath.Join(root, "first")
	second := filepath.Join(root, "second")

	created, wasCreated, err := repository.Reconcile(ctx, "Development", []string{first, second}, true)
	if err != nil || !wasCreated || !created.IsDefault {
		t.Fatalf("created=%#v wasCreated=%v err=%v", created, wasCreated, err)
	}
	reused, wasCreated, err := repository.Reconcile(ctx, "Ignored", []string{first, second}, false)
	if err != nil || wasCreated || reused.ID != created.ID {
		t.Fatalf("reused=%#v wasCreated=%v err=%v", reused, wasCreated, err)
	}
	reordered, wasCreated, err := repository.Reconcile(ctx, "Development", []string{second, first}, false)
	if err != nil || !wasCreated || reordered.ID == created.ID {
		t.Fatalf("reordered=%#v wasCreated=%v err=%v", reordered, wasCreated, err)
	}

	rows, err := store.SQLDB().QueryContext(ctx, `SELECT path FROM cluster_profile_kubeconfig_files ORDER BY cluster_profile_id, position`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var stored string
		if err := rows.Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if stored != first && stored != second {
			t.Fatalf("unexpected persisted value %q", stored)
		}
	}
}

func TestReconcileSerializesConcurrentOrderedPathIdentity(t *testing.T) {
	repository, _ := testRepository(t)
	paths := []string{filepath.Join(t.TempDir(), "first"), filepath.Join(t.TempDir(), "second")}
	const callers = 12
	type result struct {
		profile Profile
		created bool
		err     error
	}
	results := make(chan result, callers)
	start := make(chan struct{})
	var group sync.WaitGroup
	for index := 0; index < callers; index++ {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			profile, created, err := repository.Reconcile(context.Background(), "Concurrent", paths, false)
			results <- result{profile: profile, created: created, err: err}
		}()
	}
	close(start)
	group.Wait()
	close(results)
	var id int64
	createdCount := 0
	for item := range results {
		if item.err != nil {
			t.Fatal(item.err)
		}
		if id == 0 {
			id = item.profile.ID
		}
		if item.profile.ID != id {
			t.Fatalf("profile ids diverged: got %d want %d", item.profile.ID, id)
		}
		if item.created {
			createdCount++
		}
	}
	if createdCount != 1 {
		t.Fatalf("created count = %d, want 1", createdCount)
	}
}

func TestSetContextChangesDefaultAtomically(t *testing.T) {
	repository, _ := testRepository(t)
	ctx := context.Background()
	one, _, err := repository.Reconcile(ctx, "One", []string{filepath.Join(t.TempDir(), "one")}, true)
	if err != nil {
		t.Fatal(err)
	}
	two, _, err := repository.Reconcile(ctx, "Two", []string{filepath.Join(t.TempDir(), "two")}, false)
	if err != nil {
		t.Fatal(err)
	}
	selected := "staging"
	two, err = repository.SetContext(ctx, two.ID, &selected, true)
	if err != nil {
		t.Fatal(err)
	}
	if !two.IsDefault || two.Context == nil || *two.Context != selected {
		t.Fatalf("selected profile = %#v", two)
	}
	one, err = repository.Get(ctx, one.ID)
	if err != nil {
		t.Fatal(err)
	}
	if one.IsDefault {
		t.Fatal("previous profile remained default")
	}
	active, err := repository.Default(ctx)
	if err != nil || active.ID != two.ID {
		t.Fatalf("default=%#v err=%v", active, err)
	}
}

func TestServiceActiveUsesCoordinatorSelectionWithoutChangingDefault(t *testing.T) {
	repository, _ := testRepository(t)
	ctx := context.Background()
	defaultProfile, _, err := repository.Reconcile(ctx, "Default", []string{filepath.Join(t.TempDir(), "default")}, true)
	if err != nil {
		t.Fatal(err)
	}
	selectedProfile, _, err := repository.Reconcile(ctx, "Selected", []string{filepath.Join(t.TempDir(), "selected")}, false)
	if err != nil {
		t.Fatal(err)
	}
	selectedContext := "development"
	if _, err := repository.SetContext(ctx, selectedProfile.ID, &selectedContext, false); err != nil {
		t.Fatal(err)
	}
	service, err := NewService(repository, "", fixedActiveProfile(selectedProfile.ID))
	if err != nil {
		t.Fatal(err)
	}
	active, err := service.Active(ctx)
	if err != nil || active.ID != selectedProfile.ID || active.IsDefault {
		t.Fatalf("active=%#v err=%v", active, err)
	}
	persistedDefault, err := repository.Default(ctx)
	if err != nil || persistedDefault.ID != defaultProfile.ID {
		t.Fatalf("default=%#v err=%v", persistedDefault, err)
	}
}

func TestDTOOnlyExposesSanitizedDisplayPaths(t *testing.T) {
	home := filepath.Join(string(filepath.Separator), "users", "someone")
	profile := Profile{ID: 1, Name: "Local", Paths: []string{
		filepath.Join(home, ".kube", "config"),
		filepath.Join(string(filepath.Separator), "private", "clusters", "other.yaml"),
	}}
	dto := ToDTO(profile, home)
	if dto.KubeconfigFiles[0].DisplayPath != "~/.kube/config" {
		t.Fatalf("home display = %q", dto.KubeconfigFiles[0].DisplayPath)
	}
	if dto.KubeconfigFiles[1].DisplayPath != "other.yaml" {
		t.Fatalf("external display = %q", dto.KubeconfigFiles[1].DisplayPath)
	}
}

func TestRepositoryRejectsInvalidReferencesAndMissingProfiles(t *testing.T) {
	repository, _ := testRepository(t)
	ctx := context.Background()
	for _, paths := range [][]string{nil, {"relative"}, {"/same", "/same"}} {
		if _, _, err := repository.Reconcile(ctx, "Invalid", paths, false); err == nil {
			t.Fatalf("accepted invalid paths %#v", paths)
		}
	}
	if _, err := repository.Get(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing profile error = %v", err)
	}
}
