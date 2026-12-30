package discoverycache

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/fvmoraes/kubepeep/internal/services/resources"
)

func sampleCatalog(now time.Time) resources.DiscoveryCatalog {
	return resources.DiscoveryCatalog{
		Resources: []resources.DiscoveredResource{{
			DynamicResource: resources.DynamicResource{Group: "example.test", Version: "v1", Resource: "widgets", Kind: "Widget", Namespaced: true, ShortNames: []string{"wd"}},
			Verbs:           []string{"get", "list", "delete"},
		}},
		SyncedAt: now,
		Source:   "aggregated",
	}
}

func newDisk(t *testing.T) (*Disk, string) {
	t.Helper()
	directory := filepath.Join(t.TempDir(), "discovery")
	disk, err := NewDisk(directory)
	if err != nil {
		t.Fatal(err)
	}
	return disk, directory
}

func TestDiskRoundTripsAndKeepsCatalogsIsolatedPerIdentity(t *testing.T) {
	disk, _ := newDisk(t)
	now := time.Now().UTC().Truncate(time.Second)
	if err := disk.Save("cluster-a", sampleCatalog(now)); err != nil {
		t.Fatal(err)
	}
	loaded, ok := disk.Load("cluster-a")
	if !ok || len(loaded.Resources) != 1 || loaded.Resources[0].Kind != "Widget" || !loaded.Resources[0].CanDelete() || !loaded.SyncedAt.Equal(now) {
		t.Fatalf("round trip: %#v / %v", loaded, ok)
	}
	if _, ok := disk.Load("cluster-b"); ok {
		t.Fatal("another cluster identity must never read this catalog")
	}
}

func TestDiskFilesAndDirectoryArePrivateAndNameHashed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits")
	}
	disk, directory := newDisk(t)
	if err := disk.Save("my-secret-cluster-name", sampleCatalog(time.Now())); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(directory)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode: %v / %v", info, err)
	}
	entries, _ := os.ReadDir(directory)
	if len(entries) != 1 {
		t.Fatalf("expected exactly one file, got %d (temporary files must not linger)", len(entries))
	}
	file, _ := entries[0].Info()
	if file.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v, want 0600", file.Mode().Perm())
	}
	if strings.Contains(entries[0].Name(), "my-secret-cluster-name") {
		t.Fatal("the identity must not appear in the file name")
	}
	content, _ := os.ReadFile(filepath.Join(directory, entries[0].Name()))
	if strings.Contains(string(content), "my-secret-cluster-name") {
		t.Fatal("the raw identity must not be stored in the file")
	}
}

func TestDiskDiscardsCorruptOversizedForeignAndExpiredFiles(t *testing.T) {
	now := time.Now().UTC()
	write := func(t *testing.T, directory, key string, data []byte) string {
		t.Helper()
		path := filepath.Join(directory, identityOf(key)+fileSuffix)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	valid := func(key string, mutate func(*fileEnvelope)) []byte {
		envelope := fileEnvelope{Schema: schemaVersion, Identity: identityOf(key), Catalog: sampleCatalog(now)}
		if mutate != nil {
			mutate(&envelope)
		}
		data, _ := json.Marshal(envelope)
		return data
	}
	cases := map[string][]byte{
		"truncated json":     []byte(`{"schema":1,"identity":"`),
		"not json":           []byte("\x00\x01garbage"),
		"unknown field":      []byte(`{"schema":1,"identity":"x","extra":true}`),
		"wrong schema":       valid("k", func(e *fileEnvelope) { e.Schema = 99 }),
		"foreign identity":   valid("k", func(e *fileEnvelope) { e.Identity = identityOf("other") }),
		"expired":            valid("k", func(e *fileEnvelope) { e.Catalog.SyncedAt = now.Add(-MaximumAge - time.Hour) }),
		"zero sync time":     valid("k", func(e *fileEnvelope) { e.Catalog.SyncedAt = time.Time{} }),
		"invalid resource":   valid("k", func(e *fileEnvelope) { e.Catalog.Resources[0].Resource = "../../etc/passwd" }),
		"invalid kind":       valid("k", func(e *fileEnvelope) { e.Catalog.Resources[0].Kind = "bad kind" }),
		"duplicate resource": valid("k", func(e *fileEnvelope) { e.Catalog.Resources = append(e.Catalog.Resources, e.Catalog.Resources[0]) }),
		"unknown source":     valid("k", func(e *fileEnvelope) { e.Catalog.Source = "attacker" }),
		"oversized":          []byte(strings.Repeat("a", MaximumFileBytes+10)),
		"too many failures": valid("k", func(e *fileEnvelope) {
			e.Catalog.Failures = make([]resources.DiscoveryFailure, resources.MaximumDiscoveryFailures+1)
		}),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			disk, directory := newDisk(t)
			path := write(t, directory, "k", data)
			if _, ok := disk.Load("k"); ok {
				t.Fatal("a bad file must be treated as a cache miss")
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("a bad file must be removed so it is not parsed again")
			}
		})
	}
}

func TestDiskRejectsSymlinkAndNonPrivateFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits and symlinks")
	}
	disk, directory := newDisk(t)
	target := filepath.Join(t.TempDir(), "elsewhere.json")
	data, _ := json.Marshal(fileEnvelope{Schema: schemaVersion, Identity: identityOf("k"), Catalog: sampleCatalog(time.Now())})
	if err := os.WriteFile(target, data, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(directory, identityOf("k")+fileSuffix)
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, ok := disk.Load("k"); ok {
		t.Fatal("a symlinked cache file must be refused")
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal("the symlink target must never be removed")
	}
	_ = os.Remove(link)
	if err := os.WriteFile(link, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := disk.Load("k"); ok {
		t.Fatal("a world-readable cache file must be refused")
	}
}

func TestDiskPrunesToTheMostRecentFiles(t *testing.T) {
	disk, directory := newDisk(t)
	now := time.Now()
	for index := range MaximumFiles + 5 {
		key := "cluster-" + string(rune('a'+index%26)) + string(rune('a'+index/26))
		if err := disk.Save(key, sampleCatalog(now)); err != nil {
			t.Fatal(err)
		}
		mtime := now.Add(time.Duration(index) * time.Second)
		_ = os.Chtimes(filepath.Join(directory, identityOf(key)+fileSuffix), mtime, mtime)
	}
	_ = disk.Save("final", sampleCatalog(now))
	entries, _ := os.ReadDir(directory)
	if len(entries) > MaximumFiles {
		t.Fatalf("%d files kept, want at most %d", len(entries), MaximumFiles)
	}
}

func TestDiskRefusesToSaveAnInvalidCatalog(t *testing.T) {
	disk, directory := newDisk(t)
	bad := sampleCatalog(time.Now())
	bad.Resources[0].Version = "not a segment"
	if err := disk.Save("k", bad); err == nil {
		t.Fatal("an invalid catalog must not be persisted")
	}
	if entries, _ := os.ReadDir(directory); len(entries) != 0 {
		t.Fatal("a refused save must leave nothing behind")
	}
}

func TestNewDiskRequiresAnAbsoluteDirectory(t *testing.T) {
	if _, err := NewDisk("relative/path"); err == nil {
		t.Fatal("a relative cache path must be refused")
	}
}
