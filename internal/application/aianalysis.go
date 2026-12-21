package application

import (
	"context"
	"errors"

	"github.com/fvmoraes/kubepeep/internal/api/handlers"
	"github.com/fvmoraes/kubepeep/internal/integration/aigateway"
	"github.com/fvmoraes/kubepeep/internal/services/aiexport"
	"github.com/fvmoraes/kubepeep/internal/services/diagnostic"
)

// aiAnalysisAdapter implements the handler-facing AIAnalysisService over the
// egress gateway, translating integration types and typed errors into the
// handler contract so handlers never import the integration layer.
type aiAnalysisAdapter struct {
	gateway *aigateway.Gateway
}

func newAIAnalysisAdapter(gateway *aigateway.Gateway) handlers.AIAnalysisService {
	return aiAnalysisAdapter{gateway: gateway}
}

func (adapter aiAnalysisAdapter) Preview(findings []diagnostic.Finding) (aiexport.PreviewReport, error) {
	return adapter.gateway.Preview(findings)
}

func (adapter aiAnalysisAdapter) Analyze(ctx context.Context, consent handlers.AIAnalysisConsent) (handlers.AIAnalysisResult, error) {
	result, err := adapter.gateway.Analyze(ctx, aigateway.SendConsent{
		Provider:      consent.Provider,
		PolicyVersion: consent.PolicyVersion,
		PayloadSHA256: consent.PayloadSHA256,
		Accepted:      consent.Accepted,
	})
	if err != nil {
		switch {
		case errors.Is(err, aigateway.ErrConsentRequired):
			return handlers.AIAnalysisResult{}, handlers.ErrAIConsentRequired
		case errors.Is(err, aigateway.ErrPayloadMismatch):
			return handlers.AIAnalysisResult{}, handlers.ErrAIPayloadMismatch
		case errors.Is(err, aigateway.ErrCostCeiling):
			return handlers.AIAnalysisResult{}, handlers.ErrAICostCeiling
		default:
			return handlers.AIAnalysisResult{}, err
		}
	}
	return handlers.AIAnalysisResult{
		Envelope: handlers.AIAnalysisEnvelope{
			Observed:        result.Envelope.Observed,
			Inference:       result.Envelope.Inference,
			Hypotheses:      result.Envelope.Hypotheses,
			Recommendations: result.Envelope.Recommendations,
			Confidence:      result.Envelope.Confidence,
			Limitations:     result.Envelope.Limitations,
		},
		PromptTokens: result.PromptTokens,
		OutputTokens: result.OutputTokens,
	}, nil
}

func (adapter aiAnalysisAdapter) Discard() {
	adapter.gateway.Discard()
}
