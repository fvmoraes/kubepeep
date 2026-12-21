package aiexport

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/services/diagnostic"
)

func TestBuildPreviewReportBindsHashAndCarriesNoIdentity(t *testing.T) {
	t.Parallel()
	report, err := BuildPreviewReport(sampleFindings(), 1024)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := PreviewHash(report.Preview)
	if err != nil || hash != report.SHA256 {
		t.Fatalf("report hash must bind the exact preview: %q %q %v", hash, report.SHA256, err)
	}
	if report.EstimatedTokens <= 1024 {
		t.Fatalf("estimate must include payload plus output: %d", report.EstimatedTokens)
	}
	if len(report.Shared) == 0 || len(report.NotIncluded) == 0 {
		t.Fatal("report must list shared and not-included categories")
	}
	encoded, _ := json.Marshal(report)
	for _, prohibited := range []string{"payments", "secret-settings", "uid-api", "uid-cm"} {
		if strings.Contains(string(encoded), prohibited) {
			t.Fatalf("report leaked identity %q: %s", prohibited, encoded)
		}
	}
	// The not-included list must explicitly name the protected categories.
	joined := strings.Join(report.NotIncluded, "|")
	for _, category := range []string{"Namespaces", "UIDs", "Secrets", "free text"} {
		if !strings.Contains(joined, category) {
			t.Fatalf("not-included must name %q: %s", category, joined)
		}
	}
}

func TestBuildPreviewReportDropsProhibitedFindings(t *testing.T) {
	t.Parallel()
	findings := append(sampleFindings(), diagnostic.Finding{Rule: "", Code: "", Subject: diagnostic.Subject{Kind: "Pod", Name: "x"}})
	report, err := BuildPreviewReport(findings, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Preview.Findings) != 2 {
		t.Fatalf("prohibited findings must be dropped: %#v", report.Preview.Findings)
	}
}

func TestPreviewHashStableAndDistinct(t *testing.T) {
	t.Parallel()
	preview, err := BuildPreview(sampleFindings())
	if err != nil {
		t.Fatal(err)
	}
	first, _ := PreviewHash(preview)
	second, _ := PreviewHash(preview)
	if first != second || first == "" {
		t.Fatal("hash must be stable and non-empty")
	}
	other, _ := BuildPreview([]diagnostic.Finding{
		{Rule: "W1", Domain: diagnostic.DomainWorkload, Subject: diagnostic.Subject{Kind: "Pod", Namespace: "payments", Name: "api", UID: "uid"}, Code: "CrashLoopBackOff", Certainty: diagnostic.Confirmed, Impact: diagnostic.Warning},
	})
	otherHash, _ := PreviewHash(other)
	if otherHash == first {
		t.Fatal("a different payload must hash differently")
	}
}
