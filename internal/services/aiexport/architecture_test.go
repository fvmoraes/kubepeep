package aiexport

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// forbiddenAIImports lists package path fragments the AI export module must never
// import. The export leaf builds the alias-only DTO from pure data; it must not
// reach Kubernetes clients, concrete adapters/integration, actions, or any
// external transport. Network egress belongs exclusively to the Gateway, which
// lives outside this leaf and is the only place allowed to open a connection.
var forbiddenAIImports = []string{
	"k8s.io/client-go",
	"/internal/adapters/",
	"/internal/integration/",
	"/internal/services/actions",
	"net/http",
}

func aiExportRoot(t *testing.T) string {
	t.Helper()
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate aiexport sources")
	}
	return filepath.Dir(currentFile)
}

func TestAIExportModuleHasNoKubernetesClientActionOrTransportDependencies(t *testing.T) {
	t.Parallel()
	directory := aiExportRoot(t)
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
			for _, forbidden := range forbiddenAIImports {
				if strings.Contains(path, forbidden) {
					t.Fatalf("%s imports forbidden %q; the AI export leaf must stay free of Kubernetes clients, actions and external transport (egress belongs to the Gateway)", entry.Name(), path)
				}
			}
		}
	}
}
