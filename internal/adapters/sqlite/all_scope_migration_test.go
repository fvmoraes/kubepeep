package sqlite

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/migrations"
)

func TestAllScopeMigrationPreservesExistingScopesAndItems(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "kubePeep.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dataSourceName(path, false))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := &Store{db: db, path: path}
	set, err := migrations.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ApplyMigrations(ctx, set[:10]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO cluster_profiles(id, name, is_default, created_at, updated_at) VALUES (1, 'Local', 1, 100, 100);
		INSERT INTO namespace_scopes(id, cluster_profile_id, context_name, name, mode, default_namespace, version, created_at, updated_at, is_default)
		VALUES (1, 1, 'dev', 'Manual', 'list', 'default', 3, 100, 100, 1),
		       (2, 1, 'dev', 'Everything', 'all', NULL, 1, 100, 100, 0);
		INSERT INTO namespace_scope_items(namespace_scope_id, namespace, position, created_at) VALUES (1, 'default', 0, 100);
	`); err != nil {
		t.Fatal(err)
	}
	if err := store.ApplyMigrations(ctx, set); err != nil {
		t.Fatal(err)
	}
	repository := NewNamespaceScopeRepository(store)
	saved, err := repository.Get(ctx, 1)
	if err != nil || !saved.IsDefault || saved.Version != 3 || len(saved.Namespaces) != 1 ||
		saved.Namespaces[0] != "default" || saved.DefaultNamespace == nil || *saved.DefaultNamespace != "default" {
		t.Fatalf("migration lost existing scope data: %+v, %v", saved, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE namespace_scopes SET default_namespace = 'billing' WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO namespace_scope_items(namespace_scope_id, namespace, position, created_at) VALUES (2, 'billing', 0, 100)`); err == nil {
		t.Fatal("all scope accepted a manual namespace item after migration")
	}
}
