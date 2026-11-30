package sqlite

import (
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/migrations"
)

func TestKubeconfigDismissalMigrationKeepsFilesUsedByVisibleProfiles(t *testing.T) {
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
	migration, err := migrations.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ApplyMigrations(ctx, migration[:7]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO cluster_profiles(id, name, is_default, created_at, updated_at, removed_at)
		VALUES (1, 'Removed', 0, 100, 101, 101), (2, 'Visible', 1, 100, 100, NULL);
		INSERT INTO cluster_profile_kubeconfig_files(cluster_profile_id, position, path, created_at)
		VALUES (1, 0, '/removed', 100), (1, 1, '/shared', 100), (2, 0, '/shared', 100);
	`); err != nil {
		t.Fatal(err)
	}
	if err := store.ApplyMigrations(ctx, migration[:8]); err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, `SELECT path FROM dismissed_kubeconfig_files ORDER BY path`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(paths, []string{"/removed"}) {
		t.Fatalf("migrated dismissals = %v", paths)
	}
}
