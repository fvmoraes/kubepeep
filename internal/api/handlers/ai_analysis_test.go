package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/services/aiexport"
	"github.com/fvmoraes/kubepeep/internal/services/diagnostic"
)

type runReaderStub struct {
	run diagnostic.Run
	ok  bool
}

func (stub runReaderStub) Get(string) (diagnostic.Run, bool) { return stub.run, stub.ok }

type aiAnalysisStub struct {
	report       aiexport.PreviewReport
	result       AIAnalysisResult
	err          error
	analyzeCalls int
}

func (stub *aiAnalysisStub) Preview([]diagnostic.Finding) (aiexport.PreviewReport, error) {
	return stub.report, nil
}

func (stub *aiAnalysisStub) Analyze(context.Context, AIAnalysisConsent) (AIAnalysisResult, error) {
	stub.analyzeCalls++
	return stub.result, stub.err
}

func (stub *aiAnalysisStub) Discard() {}

func aiFindings() []diagnostic.Finding {
	return []diagnostic.Finding{
		{Rule: "W2", Domain: diagnostic.DomainWorkload, Subject: diagnostic.Subject{Kind: "Deployment", Namespace: "payments", Name: "api", UID: "uid-api"}, Code: "ReplicasUnavailable", Certainty: diagnostic.Confirmed, Impact: diagnostic.Critical},
	}
}

func aiRequestWithID(method, path, body, id string) *http.Request {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.SetPathValue("id", id)
	return request
}

func TestAIPreviewReturnsAliasOnlyReportNoStore(t *testing.T) {
	t.Parallel()
	report, err := aiexport.BuildPreviewReport(aiFindings(), 1024)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewAIAnalysis(runReaderStub{run: diagnostic.Run{ID: "run_1", Findings: aiFindings()}, ok: true}, &aiAnalysisStub{report: report})
	response := httptest.NewRecorder()
	handler.Preview(response, aiRequestWithID(http.MethodGet, "/api/v1/investigations/run_1/ai-preview", "", "run_1"))
	if response.Code != http.StatusOK {
		t.Fatalf("preview=%d body=%s", response.Code, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("preview must be no-store")
	}
	if strings.Contains(response.Body.String(), "payments") || strings.Contains(response.Body.String(), "uid-api") {
		t.Fatalf("preview must carry no real identity: %s", response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "sha256") || !strings.Contains(response.Body.String(), "notIncluded") {
		t.Fatalf("preview must expose hash and categories: %s", response.Body.String())
	}
}

func TestAIPreviewMissingRunIsNotFound(t *testing.T) {
	t.Parallel()
	handler := NewAIAnalysis(runReaderStub{ok: false}, &aiAnalysisStub{})
	response := httptest.NewRecorder()
	handler.Preview(response, aiRequestWithID(http.MethodGet, "/api/v1/investigations/missing/ai-preview", "", "missing"))
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing run must be 404: %d", response.Code)
	}
}

func TestAIAnalyzeSuccessAndErrorMapping(t *testing.T) {
	t.Parallel()
	runs := runReaderStub{run: diagnostic.Run{ID: "run_1", Findings: aiFindings()}, ok: true}
	result := AIAnalysisResult{Envelope: AIAnalysisEnvelope{Observed: []string{"ReplicasUnavailable"}, Confidence: "low"}, OutputTokens: 20}
	stub := &aiAnalysisStub{result: result}
	handler := NewAIAnalysis(runs, stub)
	response := httptest.NewRecorder()
	handler.Analyze(response, aiRequestWithID(http.MethodPost, "/api/v1/investigations/run_1/ai-analyze", `{"provider":"ollama","policyVersion":"2026-01-beta","payloadSha256":"h","accepted":true}`, "run_1"))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "ReplicasUnavailable") {
		t.Fatalf("analyze success=%d body=%s", response.Code, response.Body.String())
	}
	if stub.analyzeCalls != 1 {
		t.Fatalf("expected one analyze call, got %d", stub.analyzeCalls)
	}
	// Error mapping: consent required -> 403, mismatch/cost -> 409.
	for _, tc := range []struct {
		err  error
		code int
	}{
		{ErrAIConsentRequired, http.StatusForbidden},
		{ErrAIPayloadMismatch, http.StatusConflict},
		{ErrAICostCeiling, http.StatusConflict},
	} {
		stub := &aiAnalysisStub{err: tc.err}
		handler := NewAIAnalysis(runs, stub)
		response := httptest.NewRecorder()
		handler.Analyze(response, aiRequestWithID(http.MethodPost, "/api/v1/investigations/run_1/ai-analyze", `{"provider":"ollama","policyVersion":"v","payloadSha256":"h","accepted":true}`, "run_1"))
		if response.Code != tc.code {
			t.Fatalf("error %v must map to %d, got %d", tc.err, tc.code, response.Code)
		}
	}
}

func TestAIAnalyzeMissingRunIsNotFoundAndNilIsUnavailable(t *testing.T) {
	t.Parallel()
	handler := NewAIAnalysis(runReaderStub{ok: false}, &aiAnalysisStub{})
	response := httptest.NewRecorder()
	handler.Analyze(response, aiRequestWithID(http.MethodPost, "/api/v1/investigations/missing/ai-analyze", `{}`, "missing"))
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing run must be 404: %d", response.Code)
	}
	var nilHandler *AIAnalysisHandler
	response = httptest.NewRecorder()
	nilHandler.Preview(response, aiRequestWithID(http.MethodGet, "/api/v1/investigations/x/ai-preview", "", "x"))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil handler must be 503: %d", response.Code)
	}
}

func TestAIAnalysisAllowedMethods(t *testing.T) {
	t.Parallel()
	if allow, known := allowedMethods("/api/v1/investigations/run_1/ai-preview"); !known || allow != "GET, HEAD" {
		t.Fatalf("ai-preview allow = %q, %v", allow, known)
	}
	if allow, known := allowedMethods("/api/v1/investigations/run_1/ai-analyze"); !known || allow != "POST" {
		t.Fatalf("ai-analyze allow = %q, %v", allow, known)
	}
}
