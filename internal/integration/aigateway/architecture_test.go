package aigateway

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// forbiddenAIIntegrationImports lists package path fragments the AI provider
// adapter and egress gateway must never import. They build pure requests and
// decode responses over alias-only data; they must not reach Kubernetes clients,
// actions or concrete resource adapters. Network egress is confined to the
// gateway transport (net/http is allowed there and for status constants only).
var forbiddenAIIntegrationImports = []string{
	"k8s.io/client-go",
	"/internal/services/actions",
	"/internal/adapters/",
}

func aiIntegrationRoots(t *testing.T) []string {
	t.Helper()
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate aigateway sources")
	}
	gatewayDir := filepath.Dir(currentFile)
	integrationDir := filepath.Dir(gatewayDir)
	return []string{filepath.Join(integrationDir, "aiollama"), gatewayDir}
}

func TestAIIntegrationHasNoKubernetesClientOrActionDependencies(t *testing.T) {
	t.Parallel()
	fileSet := token.NewFileSet()
	for _, directory := range aiIntegrationRoots(t) {
		entries, err := os.ReadDir(directory)
		if err != nil {
			t.Fatal(err)
		}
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
				for _, forbidden := range forbiddenAIIntegrationImports {
					if strings.Contains(path, forbidden) {
						t.Fatalf("%s imports forbidden %q; AI adapters/gateway must stay free of Kubernetes clients and actions", entry.Name(), path)
					}
				}
			}
		}
	}
}
