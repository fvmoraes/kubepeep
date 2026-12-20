package buildinfo

import (
	"os"
	"strings"
	"testing"
)

func TestResolveKeepsInjectedReleaseMetadataUntouched(t *testing.T) {
	settings := map[string]string{"vcs.revision": "abc123def456abc123def456", "vcs.time": "2026-01-01T00:00:00Z"}
	version, commit, buildDate := Resolve("0.14.0", "ede1689ff8f3", "2026-12-19T00:00:00Z", settings)
	if version != "0.14.0" || commit != "ede1689ff8f3" || buildDate != "2026-12-19T00:00:00Z" {
		t.Fatalf("injected metadata rewritten: %s %s %s", version, commit, buildDate)
	}
}

func TestResolveDerivesDevelopmentIdentityFromVCSMetadata(t *testing.T) {
	revision := "ede1689ff8f3f26203d8898b0f37a046d1fd3dcf"
	version, commit, buildDate := Resolve("dev", "unknown", "unknown", map[string]string{"vcs.revision": revision, "vcs.time": "2026-12-19T17:03:39Z"})
	if version != "dev-"+ShortRevision(revision) {
		t.Fatalf("source build must identify its revision: %q", version)
	}
	if commit != ShortRevision(revision) {
		t.Fatalf("commit must derive from VCS metadata: %q", commit)
	}
	if buildDate != "2026-12-19T17:03:39Z" {
		t.Fatalf("build date must derive from VCS metadata: %q", buildDate)
	}
}

func TestResolveKeepsUnambiguousDevWithoutVCSInformation(t *testing.T) {
	version, commit, buildDate := Resolve("dev", "unknown", "unknown", map[string]string{})
	if version != "dev" || commit != "unknown" || buildDate != "unknown" {
		t.Fatalf("dev fallback changed: %q %q %q", version, commit, buildDate)
	}
}

func TestResolveKeepsInjectedCommitAndDateWhileDerivingVersion(t *testing.T) {
	revision := strings.Repeat("a", 40)
	version, commit, buildDate := Resolve("dev", "ede1689ff8f3", "unknown", map[string]string{"vcs.revision": revision})
	if version != "dev-ede1689ff8f3" || commit != "ede1689ff8f3" || buildDate != "unknown" {
		t.Fatalf("mixed identity resolved incorrectly: %q %q %q", version, commit, buildDate)
	}
}

func TestShortRevisionTrimsToTwelveCharacters(t *testing.T) {
	full := "ede1689ff8f3f26203d8898b0f37a046d1fd3dcf"
	if ShortRevision(full) != "ede1689ff8f3" {
		t.Fatalf("short revision mismatch: %q", ShortRevision(full))
	}
	if ShortRevision("abc") != "abc" {
		t.Fatalf("short revisions must be preserved: %q", ShortRevision("abc"))
	}
}

// The refresh cadence text regressed before (README promised 10 s while the
// inventory refresh runs every 5 s and row metrics every 15 s); this guard
// keeps the documented contract aligned with autoRefresh.ts.
func TestReadmeDoesNotReintroduceTheTenSecondRefreshClaim(t *testing.T) {
	const readme = "../../README.md"
	content, err := os.ReadFile(readme)
	if err != nil {
		t.Skipf("README not available in this environment: %v", err)
	}
	if strings.Contains(string(content), "every 10 seconds") {
		t.Fatalf("%s reintroduces the removed 10-second refresh claim", readme)
	}
}
