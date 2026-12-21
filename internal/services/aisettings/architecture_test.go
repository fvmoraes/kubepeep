package aisettings

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// forbiddenSettingsImports lists package path fragments the settings core must
// never import. The core is pure state over the Vault contract; native vault
// adapters live outside it, and network egress belongs exclusively to the
// Gateway. No Kubernetes client, action or HTTP transport may leak in here.
var forbiddenSettingsImports = []string{
	"k8s.io/client-go",
	"/internal/adapters/",
	"/internal/integration/",
	"/internal/services/actions",
	"net/http",
}

func settingsRoot(t *testing.T) string {
	t.Helper()
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate aisettings sources")
	}
	return filepath.Dir(currentFile)
}

func TestSettingsCoreHasNoNetworkOrKubernetesDependencies(t *testing.T) {
	t.Parallel()
	directory := settingsRoot(t)
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	fileSet := token.NewFileSet()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fileSet, filepath.Join(directory, entry.Name()), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", entry.Name(), err)
		}
		for _, imported := range file.Imports {
			path := strings.Trim(imported.Path.Value, `"`)
			for _, forbidden := range forbiddenSettingsImports {
				if strings.Contains(path, forbidden) {
					t.Fatalf("%s imports forbidden %q; the settings core must stay pure (native vault adapters live outside it, egress belongs to the Gateway)", entry.Name(), path)
				}
			}
		}
	}
}
