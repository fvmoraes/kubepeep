package aiexport

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/services/diagnostic"
)

func sampleFindings() []diagnostic.Finding {
	return []diagnostic.Finding{
		{Rule: "W2", Domain: diagnostic.DomainWorkload, Subject: diagnostic.Subject{Kind: "Deployment", Namespace: "payments", Name: "api", UID: "uid-api"}, Code: "ReplicasUnavailable", Certainty: diagnostic.Confirmed, Impact: diagnostic.Critical, Evidence: []string{"AvailableBelowDesired"}},
		{Rule: "C2", Domain: diagnostic.DomainConfig, Subject: diagnostic.Subject{Kind: "ConfigMap", Namespace: "payments", Name: "secret-settings", UID: "uid-cm"}, Code: "ConfigMapPending", Certainty: diagnostic.Potential, Impact: diagnostic.Warning, Gaps: []string{"ConfigMapsIncomplete"}},
	}
}

func TestPreviewReplacesSubjectsWithAliasesAndLeaksNoIdentity(t *testing.T) {
	t.Parallel()
	preview, err := BuildPreview(sampleFindings())
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Findings) != 2 {
		t.Fatalf("expected 2 export findings: %#v", preview.Findings)
	}
	encoded, _ := json.Marshal(preview)
	for _, prohibited := range []string{"payments", "secret-settings", "uid-api", "uid-cm"} {
		if strings.Contains(string(encoded), prohibited) {
			t.Fatalf("preview leaked identity %q: %s", prohibited, encoded)
		}
	}
	for _, finding := range preview.Findings {
		if !strings.HasPrefix(finding.SubjectAlias, "subj_") {
			t.Fatalf("subject must be an ephemeral alias: %#v", finding)
		}
	}
}

func TestPreviewNewPermutationPerPreview(t *testing.T) {
	t.Parallel()
	first, err := BuildPreview(sampleFindings())
	if err != nil {
		t.Fatal(err)
	}
	second, err := BuildPreview(sampleFindings())
	if err != nil {
		t.Fatal(err)
	}
	if first.Findings[0].SubjectAlias == second.Findings[0].SubjectAlias {
		t.Fatalf("each preview must generate a fresh alias permutation: %s", first.Findings[0].SubjectAlias)
	}
}

func TestPreviewConsistentAliasWithinPreview(t *testing.T) {
	t.Parallel()
	subject := diagnostic.Subject{Kind: "Pod", Namespace: "payments", Name: "api", UID: "uid"}
	findings := []diagnostic.Finding{
		{Rule: "W1", Domain: diagnostic.DomainWorkload, Subject: subject, Code: "CrashLoopBackOff", Certainty: diagnostic.Confirmed, Impact: diagnostic.Warning},
		{Rule: "W4", Domain: diagnostic.DomainWorkload, Subject: subject, Code: "ResourcesUnset", Certainty: diagnostic.Potential, Impact: diagnostic.Info},
	}
	preview, err := BuildPreview(findings)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Findings[0].SubjectAlias != preview.Findings[1].SubjectAlias {
		t.Fatalf("the same subject must keep one alias within a preview so relations hold: %#v", preview.Findings)
	}
}

func TestPreviewDropsProhibitedFindings(t *testing.T) {
	t.Parallel()
	findings := []diagnostic.Finding{
		{Rule: "", Code: "", Subject: diagnostic.Subject{Kind: "Pod", Name: "x"}},
		{Rule: "W2", Code: "", Subject: diagnostic.Subject{Kind: "Pod", Name: "y"}},
		{Rule: "W2", Domain: diagnostic.DomainWorkload, Subject: diagnostic.Subject{Kind: "Pod", Namespace: "payments", Name: "ok"}, Code: "ReplicasUnavailable", Certainty: diagnostic.Confirmed, Impact: diagnostic.Critical},
	}
	preview, err := BuildPreview(findings)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Findings) != 1 || preview.Findings[0].Code != "ReplicasUnavailable" {
		t.Fatalf("prohibited findings must be dropped: %#v", preview.Findings)
	}
}

func TestClassifyFindingUnknownIsProhibited(t *testing.T) {
	t.Parallel()
	if ClassifyFinding(diagnostic.Finding{}) != Prohibited {
		t.Fatal("unknown finding must be prohibited")
	}
	if ClassifyFinding(diagnostic.Finding{Rule: "W2", Code: "ReplicasUnavailable"}) != ExportableBySchema {
		t.Fatal("known rule/code finding must be exportable by schema")
	}
}
