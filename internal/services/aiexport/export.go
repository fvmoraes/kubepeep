// Package aiexport builds the minimized, alias-only export payload for the AI
// investigation gateway (5D). It is a pure leaf: it constructs the export DTO
// from scratch with typed fields, never marshals an existing Kubernetes object,
// never carries free text, names, addresses, precise dates, full topology or
// arbitrary maps, and performs no network I/O. Subject identities are replaced
// by ephemeral random aliases held only in RAM for the lifetime of one preview;
// every preview generates a fresh permutation, so two sends cannot be correlated
// by alias. The real subject map never leaves the local process.
package aiexport

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"

	"github.com/fvmoraes/kubepeep/internal/services/diagnostic"
)

// Classification is the origin classification of a datum. Unknown is prohibited.
type Classification string

const (
	// Prohibited data never leaves the process (unknown categories, free text,
	// names, addresses, secrets, messages, prompts).
	Prohibited Classification = "prohibited"
	// LocalOnly data stays local (subject identities, full topology).
	LocalOnly Classification = "local-only"
	// ExportableBySchema data may leave only through the typed export schema
	// (known rule codes, relations between aliases, states, evidence, impact,
	// certainty).
	ExportableBySchema Classification = "exportable-by-schema"
)

// ClassifyFinding classifies a finding at the origin. A finding with a known rule
// and code is exportable by schema (its subject identity is local-only and is
// replaced by an alias during preview). Anything without a rule/code is prohibited.
func ClassifyFinding(finding diagnostic.Finding) Classification {
	if finding.Rule == "" || finding.Code == "" {
		return Prohibited
	}
	return ExportableBySchema
}

// ExportFinding is the minimized export DTO. It carries only the schema fields:
// known rule, domain, an ephemeral subject alias, known code, certainty, impact
// and bounded evidence/gaps codes. It never carries names, addresses, counts,
// dates, topology or free text.
type ExportFinding struct {
	Rule         string   `json:"rule"`
	Domain       string   `json:"domain"`
	SubjectAlias string   `json:"subjectAlias"`
	Code         string   `json:"code"`
	Certainty    string   `json:"certainty"`
	Impact       string   `json:"impact"`
	Evidence     []string `json:"evidence,omitempty"`
	Gaps         []string `json:"gaps,omitempty"`
}

// Preview is one alias-only export payload. The alias map that produced it is
// discarded with the preview; it is never persisted or reused across previews.
type Preview struct {
	Findings []ExportFinding `json:"findings"`
}

// aliasMapper maps subject identities to ephemeral aliases in RAM only. A fresh
// mapper is created per preview so each preview is a new permutation.
type aliasMapper struct {
	aliases map[string]string
}

func newAliasMapper() *aliasMapper {
	return &aliasMapper{aliases: make(map[string]string)}
}

func (mapper *aliasMapper) alias(subject diagnostic.Subject) (string, error) {
	key := subject.Kind + "\x00" + subject.Namespace + "\x00" + subject.Name + "\x00" + subject.UID
	if alias, ok := mapper.aliases[key]; ok {
		return alias, nil
	}
	alias, err := randomAlias()
	if err != nil {
		return "", err
	}
	mapper.aliases[key] = alias
	return alias, nil
}

func randomAlias() (string, error) {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("aiexport: generate alias: %w", err)
	}
	return "subj_" + base64.RawURLEncoding.EncodeToString(buf), nil
}

// BuildPreview constructs one alias-only export payload from local findings. It
// drops prohibited findings, replaces every subject identity with a fresh
// ephemeral alias (consistent within the preview so relations are preserved),
// and omits all non-schema data. It performs no network I/O and persists nothing.
func BuildPreview(findings []diagnostic.Finding) (Preview, error) {
	mapper := newAliasMapper()
	exported := make([]ExportFinding, 0, len(findings))
	for _, finding := range findings {
		if ClassifyFinding(finding) == Prohibited {
			continue
		}
		alias, err := mapper.alias(finding.Subject)
		if err != nil {
			return Preview{}, err
		}
		exported = append(exported, ExportFinding{
			Rule:         finding.Rule,
			Domain:       string(finding.Domain),
			SubjectAlias: alias,
			Code:         finding.Code,
			Certainty:    string(finding.Certainty),
			Impact:       string(finding.Impact),
			Evidence:     finding.Evidence,
			Gaps:         finding.Gaps,
		})
	}
	return Preview{Findings: exported}, nil
}
