// Package discoverycache persists Kubernetes API discovery catalogs between
// sessions. A catalog holds only API resource names (group, version, resource,
// kind, scope, short names, verbs). It never holds credentials, tokens,
// kubeconfig content, object data or Secret content.
package discoverycache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fvmoraes/kubepeep/internal/securefs"
	"github.com/fvmoraes/kubepeep/internal/services/resources"
)

const (
	schemaVersion = 1
	// MaximumFileBytes bounds one persisted catalog; 4096 resources fit well
	// below this, so a larger file is corrupt or hostile.
	MaximumFileBytes = 4 << 20
	// MaximumAge is how long a persisted catalog stays usable as a last valid
	// catalog. Anything older is discarded instead of shown.
	MaximumAge = 30 * 24 * time.Hour
	// MaximumFiles bounds the number of cluster identities kept on disk.
	MaximumFiles = 32

	fileSuffix = ".json"
)

type fileEnvelope struct {
	Schema int `json:"schema"`
	// Identity binds the file to its cache key, so a file copied or renamed
	// onto another identity is rejected.
	Identity string                     `json:"identity"`
	Catalog  resources.DiscoveryCatalog `json:"catalog"`
}

// Disk implements resources.DiscoveryPersistence under one private directory.
type Disk struct {
	directory string
	now       func() time.Time
	mu        sync.Mutex
}

// NewDisk creates the private directory and returns the store.
func NewDisk(directory string) (*Disk, error) {
	if directory == "" || !filepath.IsAbs(directory) {
		return nil, errors.New("discovery cache directory must be absolute")
	}
	if err := securefs.EnsurePrivateDirectory(directory); err != nil {
		return nil, err
	}
	return &Disk{directory: directory, now: time.Now}, nil
}

func identityOf(key string) string {
	digest := sha256.Sum256([]byte("kubepeep-discovery-v1\x00" + key))
	return hex.EncodeToString(digest[:])
}

func (disk *Disk) path(key string) string {
	return filepath.Join(disk.directory, identityOf(key)+fileSuffix)
}

// Load returns a valid, recent catalog or false. A corrupt, oversized,
// foreign, unsafe or expired file is removed and reported as a miss, so a bad
// cache can never block discovery or show another environment's data.
func (disk *Disk) Load(key string) (resources.DiscoveryCatalog, bool) {
	path := disk.path(key)
	if err := securefs.ValidatePrivateFile(path); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(path)
		}
		return resources.DiscoveryCatalog{}, false
	}
	guard, err := securefs.OpenRegular(path, os.O_RDONLY)
	if err != nil {
		_ = os.Remove(path)
		return resources.DiscoveryCatalog{}, false
	}
	defer guard.Close()
	if guard.Validate() != nil {
		_ = os.Remove(path)
		return resources.DiscoveryCatalog{}, false
	}
	data, err := io.ReadAll(io.LimitReader(guard.File(), MaximumFileBytes+1))
	if err != nil || len(data) > MaximumFileBytes {
		_ = os.Remove(path)
		return resources.DiscoveryCatalog{}, false
	}
	var envelope fileEnvelope
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&envelope); err != nil || envelope.Schema != schemaVersion || envelope.Identity != identityOf(key) {
		_ = os.Remove(path)
		return resources.DiscoveryCatalog{}, false
	}
	if err := resources.ValidateDiscoveryCatalog(envelope.Catalog); err != nil || disk.now().Sub(envelope.Catalog.SyncedAt) > MaximumAge {
		_ = os.Remove(path)
		return resources.DiscoveryCatalog{}, false
	}
	return envelope.Catalog, true
}

// Save writes the catalog atomically with private permissions.
func (disk *Disk) Save(key string, catalog resources.DiscoveryCatalog) error {
	if err := resources.ValidateDiscoveryCatalog(catalog); err != nil {
		return err
	}
	data, err := json.Marshal(fileEnvelope{Schema: schemaVersion, Identity: identityOf(key), Catalog: catalog})
	if err != nil {
		return err
	}
	if len(data) > MaximumFileBytes {
		return errors.New("discovery catalog exceeds the cache file limit")
	}
	disk.mu.Lock()
	defer disk.mu.Unlock()
	if err := securefs.EnsurePrivateDirectory(disk.directory); err != nil {
		return err
	}
	temporary, err := securefs.CreateTemp(disk.directory, ".discovery-*.tmp")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Path()
	cleanup := func() { _ = temporary.Close(); _ = os.Remove(temporaryPath) }
	if _, err := temporary.File().Write(data); err != nil {
		cleanup()
		return err
	}
	if err := temporary.File().Sync(); err != nil {
		cleanup()
		return err
	}
	if err := temporary.Close(); err != nil {
		_ = os.Remove(temporaryPath)
		return err
	}
	if err := os.Rename(temporaryPath, disk.path(key)); err != nil {
		_ = os.Remove(temporaryPath)
		return err
	}
	_ = securefs.SyncDirectory(disk.directory)
	disk.pruneLocked()
	return nil
}

// Remove deletes the persisted catalog for one identity.
func (disk *Disk) Remove(key string) { _ = os.Remove(disk.path(key)) }

// pruneLocked keeps the most recent MaximumFiles catalogs and removes
// abandoned temporary files left by a crashed write.
func (disk *Disk) pruneLocked() {
	entries, err := os.ReadDir(disk.directory)
	if err != nil {
		return
	}
	type candidate struct {
		path     string
		modified time.Time
	}
	var catalogs []candidate
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		path := filepath.Join(disk.directory, entry.Name())
		switch {
		case strings.HasSuffix(entry.Name(), ".tmp"):
			if disk.now().Sub(info.ModTime()) > time.Hour {
				_ = os.Remove(path)
			}
		case strings.HasSuffix(entry.Name(), fileSuffix):
			catalogs = append(catalogs, candidate{path: path, modified: info.ModTime()})
		}
	}
	if len(catalogs) <= MaximumFiles {
		return
	}
	sort.Slice(catalogs, func(i, j int) bool { return catalogs[i].modified.After(catalogs[j].modified) })
	for _, stale := range catalogs[MaximumFiles:] {
		_ = os.Remove(stale.path)
	}
}

var _ resources.DiscoveryPersistence = (*Disk)(nil)
