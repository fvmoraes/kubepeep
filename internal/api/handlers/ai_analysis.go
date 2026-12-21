package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/fvmoraes/kubepeep/internal/api"
	"github.com/fvmoraes/kubepeep/internal/services/aiexport"
	"github.com/fvmoraes/kubepeep/internal/services/diagnostic"
)

// Handler-local sentinels for the AI analysis flow. The application adapter
// translates the gateway's typed errors into these so handlers never import the
// integration layer. None carries provider free text or secret material.
var (
	ErrAIConsentRequired = errors.New("handlers: specific send consent is required")
	ErrAIPayloadMismatch = errors.New("handlers: consent does not match the preview")
	ErrAICostCeiling     = errors.New("handlers: estimated cost exceeds the ceiling")
)

// AIAnalysisConsent is the specific per-send authorization, bound to the exact
// alias-only preview hash. It is distinct from the enablement acceptance.
type AIAnalysisConsent struct {
	Provider      string `json:"provider"`
	PolicyVersion string `json:"policyVersion"`
	PayloadSHA256 string `json:"payloadSha256"`
	Accepted      bool   `json:"accepted"`
}

// AIAnalysisEnvelope is the structured AI output displayed locally with
// limitations; recommendations are read-only verification checks.
type AIAnalysisEnvelope struct {
	Observed        []string `json:"observed"`
	Inference       []string `json:"inference"`
	Hypotheses      []string `json:"hypotheses"`
	Recommendations []string `json:"recommendations"`
	Confidence      string   `json:"confidence"`
	Limitations     []string `json:"limitations"`
}

// AIAnalysisResult is the decoded analysis plus bounded usage.
type AIAnalysisResult struct {
	Envelope     AIAnalysisEnvelope `json:"envelope"`
	PromptTokens int                `json:"promptTokens"`
	OutputTokens int                `json:"outputTokens"`
}

// AIAnalysisService is the consumer-defined orchestration surface. The
// application adapter implements it over the egress gateway.
type AIAnalysisService interface {
	Preview(findings []diagnostic.Finding) (aiexport.PreviewReport, error)
	Analyze(ctx context.Context, consent AIAnalysisConsent) (AIAnalysisResult, error)
	Discard()
}

// RunReader reads a local investigation run by id (the shared coordinator).
type RunReader interface {
	Get(id string) (diagnostic.Run, bool)
}

// AIAnalysisHandler exposes the alias-only preview and the consent-bound analysis
// send for a local investigation run. Every response is no-store; the preview
// carries no real identity and the send performs zero egress without a valid
// payload-bound consent.
type AIAnalysisHandler struct {
	runs     RunReader
	analysis AIAnalysisService
}

// NewAIAnalysis builds the handler over the shared run reader and analysis service.
func NewAIAnalysis(runs RunReader, analysis AIAnalysisService) *AIAnalysisHandler {
	return &AIAnalysisHandler{runs: runs, analysis: analysis}
}

const aiAnalysisBodyLimit int64 = 4 << 10

// Preview returns the alias-only preview report for a run's findings: the
// payload, its consent-binding hash, the cost estimate and the shared/not-included
// categories. It performs no network I/O.
func (handler *AIAnalysisHandler) Preview(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.runs == nil || handler.analysis == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "AI analysis is unavailable.", nil, nil))
		return
	}
	run, ok := handler.runs.Get(r.PathValue("id"))
	if !ok {
		api.WriteError(w, r, api.NewHTTPError(http.StatusNotFound, api.CodeNotFound, "The investigation run was not found.", nil, nil))
		return
	}
	report, err := handler.analysis.Preview(run.Findings)
	if err != nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusInternalServerError, api.CodeInternal, "The preview could not be built.", nil, nil))
		return
	}
	handler.write(w, r, http.StatusOK, report)
}

// Analyze performs one consent-bound analysis send for a run. Without a valid
// payload-bound consent there is zero egress.
func (handler *AIAnalysisHandler) Analyze(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.runs == nil || handler.analysis == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "AI analysis is unavailable.", nil, nil))
		return
	}
	var consent AIAnalysisConsent
	if err := api.DecodeStrict(w, r, &consent, aiAnalysisBodyLimit); err != nil {
		api.WriteError(w, r, err)
		return
	}
	if _, ok := handler.runs.Get(r.PathValue("id")); !ok {
		api.WriteError(w, r, api.NewHTTPError(http.StatusNotFound, api.CodeNotFound, "The investigation run was not found.", nil, nil))
		return
	}
	result, err := handler.analysis.Analyze(r.Context(), consent)
	if err != nil {
		api.WriteError(w, r, aiAnalysisError(err))
		return
	}
	handler.write(w, r, http.StatusOK, result)
}

func (handler *AIAnalysisHandler) write(w http.ResponseWriter, r *http.Request, status int, value any) {
	payload, err := json.Marshal(value)
	if err != nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusInternalServerError, api.CodeInternal, "The AI analysis response could not be encoded.", nil, err))
		return
	}
	noStore(w)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

func aiAnalysisError(err error) *api.HTTPError {
	switch {
	case errors.Is(err, ErrAIConsentRequired):
		return api.NewHTTPError(http.StatusForbidden, api.CodeConflict, "A specific send consent bound to the preview is required.", nil, nil)
	case errors.Is(err, ErrAIPayloadMismatch):
		return api.NewHTTPError(http.StatusConflict, api.CodeConflict, "The consent does not match the preview.", nil, nil)
	case errors.Is(err, ErrAICostCeiling):
		return api.NewHTTPError(http.StatusConflict, api.CodeConflict, "The estimated cost exceeds the ceiling.", nil, nil)
	default:
		return api.NewHTTPError(http.StatusBadGateway, api.CodeInternal, "The AI provider request failed.", nil, nil)
	}
}
