package migrations

import (
	"regexp"
	"testing"
)

func TestEmbeddedMigrationsAreOrderedAndChecksummed(t *testing.T) {
	loaded, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"initial", "expand_preferences", "namespace_scope_defaults", "context_view_preferences", "saved_port_forwards", "removed_cluster_profiles", "pod_history", "dismissed_kubeconfig_files", "pod_history_retention", "history_deployment_retirement", "all_scope_initial_namespace"}
	if len(loaded) != len(want) {
		t.Fatalf("unexpected migrations: %#v", loaded)
	}
	for index, name := range want {
		if loaded[index].Version != index+1 || loaded[index].Name != name {
			t.Fatalf("migration %d = %#v, want %s", index+1, loaded[index], name)
		}
	}
	for _, migration := range loaded {
		if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(migration.Checksum) {
			t.Fatalf("invalid checksum: %q", migration.Checksum)
		}
	}
	if loaded[0].Destructive {
		t.Fatal("initial migration must not be destructive")
	}
	if !loaded[1].Destructive {
		t.Fatal("preference table replacement requires a verified backup")
	}
	if !loaded[3].Destructive {
		t.Fatal("context preference table replacement requires a verified backup")
	}
}
