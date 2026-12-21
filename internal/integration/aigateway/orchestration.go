package aigateway

import (
	"context"
	"sync"

	"github.com/fvmoraes/kubepeep/internal/integration/aiollama"
	"github.com/fvmoraes/kubepeep/internal/services/aiexport"
	"github.com/fvmoraes/kubepeep/internal/services/diagnostic"
)

// Gateway orchestrates one provider end to end: it builds the alias-only preview
// from local findings, exposes the preview report for the specific send consent,
// and performs the consent-bound analysis send. It holds the immutable provider
// descriptor, the loopback endpoint, the transport and the cost budget.
//
// Each preview generates a fresh ephemeral alias permutation, so the exact
// preview shown to the operator is cached in RAM by its consent-binding hash.
// Analyze sends THAT preview (looked up by the consented hash), never a rebuilt
// one and never a client-supplied payload: the alias map stays server-side and
// the consent binds the precise bytes the operator approved.
type Gateway struct {
	mu         sync.Mutex
	transport  Transport
	descriptor aiollama.Descriptor
	endpoint   aiollama.Endpoint
	budget     CostBudget
	previews   map[string]aiexport.Preview
}

// NewGateway builds the orchestration over an injected transport.
func NewGateway(transport Transport, descriptor aiollama.Descriptor, endpoint aiollama.Endpoint, budget CostBudget) *Gateway {
	return &Gateway{
		transport:  transport,
		descriptor: descriptor,
		endpoint:   endpoint,
		budget:     budget,
		previews:   make(map[string]aiexport.Preview),
	}
}

// Preview builds the alias-only preview report (payload, consent-binding hash,
// cost estimate, shared/not-included categories) from local findings and caches
// the exact preview by its hash. It performs no network I/O; prohibited findings
// are dropped.
func (gateway *Gateway) Preview(findings []diagnostic.Finding) (aiexport.PreviewReport, error) {
	report, err := aiexport.BuildPreviewReport(findings, gateway.descriptor.MaxOutputTokens)
	if err != nil {
		return aiexport.PreviewReport{}, err
	}
	gateway.mu.Lock()
	gateway.previews[report.SHA256] = report.Preview
	gateway.mu.Unlock()
	return report, nil
}

// Analyze sends the exact preview the operator consented to, looked up by the
// consented hash. Without a cached preview for that hash there is zero egress.
// The provider, policy and payload are all verified before sending.
func (gateway *Gateway) Analyze(ctx context.Context, consent SendConsent) (Result, error) {
	gateway.mu.Lock()
	preview, ok := gateway.previews[consent.PayloadSHA256]
	gateway.mu.Unlock()
	if !ok {
		return Result{}, ErrConsentRequired
	}
	return Send(ctx, gateway.transport, preview, gateway.descriptor, gateway.endpoint, consent, gateway.budget)
}

// Discard clears the cached previews (e.g. on disable or session change), so a
// stale consent can never send after the session is invalidated.
func (gateway *Gateway) Discard() {
	gateway.mu.Lock()
	gateway.previews = make(map[string]aiexport.Preview)
	gateway.mu.Unlock()
}
