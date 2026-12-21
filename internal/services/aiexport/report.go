package aiexport

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/fvmoraes/kubepeep/internal/services/diagnostic"
)

// PreviewHash returns the hex SHA-256 of the marshaled alias-only preview. The
// specific send consent must be bound to this exact value (anti-replay/tamper).
func PreviewHash(preview Preview) (string, error) {
	payload, err := json.Marshal(preview)
	if err != nil {
		return "", fmt.Errorf("aiexport: marshal preview: %w", err)
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}

// PreviewReport is the server-side preview shown before any send: the alias-only
// payload, its consent-binding hash, a bounded cost estimate, and the static
// categories of what will be shared and what is never included. It carries no
// real identity and performs no I/O.
type PreviewReport struct {
	Preview         Preview  `json:"preview"`
	SHA256          string   `json:"sha256"`
	EstimatedTokens int      `json:"estimatedTokens"`
	Shared          []string `json:"shared"`
	NotIncluded     []string `json:"notIncluded"`
}

// sharedCategories are the only data categories that may leave via the schema.
var sharedCategories = []string{
	"Known rule codes",
	"Relations between ephemeral aliases",
	"Certainty and impact states",
	"Bounded evidence and gap codes",
}

// notIncludedCategories are never exported, regardless of the local findings.
var notIncludedCategories = []string{
	"Resource names",
	"Namespaces",
	"UIDs",
	"Addresses and hostnames",
	"Secrets and credential material",
	"Messages and free text",
	"Precise dates and timestamps",
	"Full topology",
	"Exact counts",
}

// BuildPreviewReport constructs the alias-only preview plus its consent-binding
// hash, a rough token estimate (payload bytes/4 + max output) and the static
// shared/not-included categories. Prohibited findings are dropped by BuildPreview.
func BuildPreviewReport(findings []diagnostic.Finding, maxOutputTokens int) (PreviewReport, error) {
	preview, err := BuildPreview(findings)
	if err != nil {
		return PreviewReport{}, err
	}
	hash, err := PreviewHash(preview)
	if err != nil {
		return PreviewReport{}, err
	}
	payload, err := json.Marshal(preview)
	if err != nil {
		return PreviewReport{}, fmt.Errorf("aiexport: marshal preview: %w", err)
	}
	return PreviewReport{
		Preview:         preview,
		SHA256:          hash,
		EstimatedTokens: len(payload)/4 + maxOutputTokens,
		Shared:          append([]string(nil), sharedCategories...),
		NotIncluded:     append([]string(nil), notIncludedCategories...),
	}, nil
}
