package aiexport

import (
	"github.com/fvmoraes/kubepeep/internal/services/diagnostic"
)

// Edge is a typed local relationship between two subjects. The Toolset aliases
// both endpoints; the real identities never leave the process.
type Edge struct {
	From diagnostic.Subject
	To   diagnostic.Subject
	Type string
}

// ExportEdge is an alias-only typed relationship.
type ExportEdge struct {
	FromAlias string `json:"fromAlias"`
	ToAlias   string `json:"toAlias"`
	Type      string `json:"type"`
}

// Toolset serves the pure investigation tools (GetResourceHealth /
// GetResourceRelationships) over alias-only data. It holds the ephemeral alias
// map (forward and reverse) in RAM for one preview; it never persists identities
// and performs no I/O. Local content (names, messages) is never returned — only
// known codes, states and relations between aliases.
type Toolset struct {
	byAlias map[string]diagnostic.Subject
	health  map[string][]ExportFinding
	edges   []ExportEdge
}

func subjectKey(subject diagnostic.Subject) string {
	return subject.Kind + "\x00" + subject.Namespace + "\x00" + subject.Name + "\x00" + subject.UID
}

// NewToolset builds one alias-only toolset from local findings and typed edges.
// Prohibited findings are dropped; every subject and edge endpoint is replaced by
// a fresh ephemeral alias. It performs no network I/O.
func NewToolset(findings []diagnostic.Finding, edges []Edge) (Toolset, error) {
	mapper := newAliasMapper()
	toolset := Toolset{
		byAlias: make(map[string]diagnostic.Subject),
		health:  make(map[string][]ExportFinding),
	}
	aliasFor := func(subject diagnostic.Subject) (string, error) {
		alias, err := mapper.alias(subject)
		if err != nil {
			return "", err
		}
		toolset.byAlias[alias] = subject
		return alias, nil
	}
	for _, finding := range findings {
		if ClassifyFinding(finding) == Prohibited {
			continue
		}
		alias, err := aliasFor(finding.Subject)
		if err != nil {
			return Toolset{}, err
		}
		key := subjectKey(finding.Subject)
		toolset.health[key] = append(toolset.health[key], ExportFinding{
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
	for _, edge := range edges {
		fromAlias, err := aliasFor(edge.From)
		if err != nil {
			return Toolset{}, err
		}
		toAlias, err := aliasFor(edge.To)
		if err != nil {
			return Toolset{}, err
		}
		toolset.edges = append(toolset.edges, ExportEdge{FromAlias: fromAlias, ToAlias: toAlias, Type: edge.Type})
	}
	return toolset, nil
}

// GetResourceHealth returns the alias-only findings for the subject behind an
// alias. An unknown alias yields nothing (never a real identity).
func (toolset Toolset) GetResourceHealth(alias string) ([]ExportFinding, bool) {
	subject, ok := toolset.byAlias[alias]
	if !ok {
		return nil, false
	}
	return toolset.health[subjectKey(subject)], true
}

// GetResourceRelationships returns the alias-only typed edges touching an alias.
// An unknown alias yields no edges.
func (toolset Toolset) GetResourceRelationships(alias string) []ExportEdge {
	if _, ok := toolset.byAlias[alias]; !ok {
		return nil
	}
	var edges []ExportEdge
	for _, edge := range toolset.edges {
		if edge.FromAlias == alias || edge.ToAlias == alias {
			edges = append(edges, edge)
		}
	}
	return edges
}

// Aliases exposes the ephemeral aliases for preview rendering. The reverse map
// stays internal; callers only ever see aliases.
func (toolset Toolset) Aliases() []string {
	aliases := make([]string, 0, len(toolset.byAlias))
	for alias := range toolset.byAlias {
		aliases = append(aliases, alias)
	}
	return aliases
}
