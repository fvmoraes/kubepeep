package buildinfo

import (
	"runtime/debug"
	"strings"
)

// Release builds inject every value through -ldflags (see the Makefile and
// release workflow). A binary built directly from source keeps the "dev"
// default and derives its identity from the embedded VCS information instead,
// so `version`, `doctor`, the UI and the update check agree without promoting
// a development build to a release version.
var (
	Version   = "dev"
	Commit    = "unknown"
	BuildDate = "unknown"
)

func init() {
	settings := map[string]string{}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			settings[setting.Key] = setting.Value
		}
	}
	Version, Commit, BuildDate = Resolve(Version, Commit, BuildDate, settings)
}

// Resolve fills the development identity from toolchain VCS metadata. An
// injected release version is never rewritten; "dev" without VCS information
// stays an unambiguous "dev", which the update checker treats as a
// non-release and never offers a version comparison for.
func Resolve(version, commit, buildDate string, settings map[string]string) (string, string, string) {
	if version != "dev" {
		return version, commit, buildDate
	}
	revision := settings["vcs.revision"]
	if commit == "unknown" && revision != "" {
		commit = ShortRevision(revision)
	}
	// Keep the development version and the reported commit from the same
	// source: an injected commit wins over the embedded revision.
	if commit != "unknown" {
		version = "dev-" + commit
	}
	if buildDate == "unknown" && settings["vcs.time"] != "" {
		buildDate = settings["vcs.time"]
	}
	return version, commit, buildDate
}

// ShortRevision keeps the conventional twelve-character prefix.
func ShortRevision(revision string) string {
	if len(revision) > 12 {
		return revision[:12]
	}
	return strings.TrimSpace(revision)
}
