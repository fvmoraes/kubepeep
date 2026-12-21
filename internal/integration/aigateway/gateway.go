// Package aigateway is the single egress boundary for AI investigation (5D/5F).
// It is the only place allowed to open a connection to a provider. Before any
// send it requires a specific, payload-bound consent: acceptance of the
// enablement dialog is NOT enough. The consent is bound to the provider, the
// policy revision and the SHA-256 of the exact alias-only payload, so changing
// the body, session or model blocks the send (anti-replay/anti-tamper). It
// validates the minimized preview, enforces a cost ceiling, and normalizes
// provider errors. With no valid consent it performs zero egress. The transport
// is injected (consumer-defined); tests use a disconnected fake so no real
// network is touched.
package aigateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/fvmoraes/kubepeep/internal/integration/aiollama"
	"github.com/fvmoraes/kubepeep/internal/services/aiexport"
)

// Sentinel errors. None carries secret material or provider free text.
var (
	// ErrConsentRequired means there is no valid specific send consent.
	ErrConsentRequired = errors.New("aigateway: specific send consent is required")
	// ErrPayloadMismatch means the consent is bound to a different payload.
	ErrPayloadMismatch = errors.New("aigateway: consent does not match the payload")
	// ErrCostCeiling means the estimated cost exceeds the budget.
	ErrCostCeiling = errors.New("aigateway: estimated cost exceeds the ceiling")
)

// Transport is the consumer-defined egress interface. Only the real Gateway
// transport opens a connection; the disconnected fake proves zero egress.
type Transport interface {
	Send(ctx context.Context, url string, body []byte) (responseBody []byte, status int, err error)
}

// SendConsent is the specific, per-send authorization. It is bound to the exact
// alias-only payload hash, the provider and the policy revision. It is distinct
// from the enablement acceptance.
type SendConsent struct {
	Provider      string
	PolicyVersion string
	PayloadSHA256 string
	Accepted      bool
}

// CostBudget bounds the estimated generation cost of one send.
type CostBudget struct {
	MaxTokens int
}

// Result is the decoded analysis plus bounded usage metadata.
type Result struct {
	Envelope     aiollama.AnalysisEnvelope
	PromptTokens int
	OutputTokens int
}

// PayloadHash returns the hex SHA-256 of the marshaled alias-only preview. The
// consent must be bound to this exact value.
func PayloadHash(preview aiexport.Preview) (string, error) {
	payload, err := json.Marshal(preview)
	if err != nil {
		return "", fmt.Errorf("aigateway: marshal preview: %w", err)
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}

// Send validates, authorizes and performs one alias-only analysis send. Every
// gate before transport.Send guarantees zero egress without a valid consent.
func Send(ctx context.Context, transport Transport, preview aiexport.Preview, descriptor aiollama.Descriptor, endpoint aiollama.Endpoint, consent SendConsent, budget CostBudget) (Result, error) {
	// 1. Schema validation (pure, no I/O).
	if err := aiexport.ValidatePreview(preview); err != nil {
		return Result{}, err
	}
	// 2. Marshal the alias-only payload and bind the consent to its hash.
	payload, err := json.Marshal(preview)
	if err != nil {
		return Result{}, fmt.Errorf("aigateway: marshal preview: %w", err)
	}
	sum := sha256.Sum256(payload)
	hash := hex.EncodeToString(sum[:])
	if !consent.Accepted || consent.Provider != descriptor.Provider || consent.PolicyVersion != descriptor.Revision {
		return Result{}, ErrConsentRequired
	}
	if consent.PayloadSHA256 != hash {
		return Result{}, ErrPayloadMismatch
	}
	// 3. Configuration validation (loopback-only, homologated context).
	if err := aiollama.ValidateConfig(endpoint, descriptor, descriptor.NumCtx); err != nil {
		return Result{}, err
	}
	// 4. Cost ceiling (rough token estimate: payload bytes/4 + max output).
	estimated := len(payload)/4 + descriptor.MaxOutputTokens
	if budget.MaxTokens > 0 && estimated > budget.MaxTokens {
		return Result{}, fmt.Errorf("%w: estimated %d > %d", ErrCostCeiling, estimated, budget.MaxTokens)
	}
	// 5. Build the pure provider request and send through the transport.
	request := aiollama.BuildAnalysisRequest(descriptor, payload)
	body, err := request.Marshal()
	if err != nil {
		return Result{}, err
	}
	responseBody, status, err := transport.Send(ctx, endpoint.BaseURL()+"/api/chat", body)
	if err != nil {
		return Result{}, err
	}
	if err := aiollama.NormalizeStatus(status); err != nil {
		return Result{}, err
	}
	response, err := aiollama.DecodeChatResponse(responseBody)
	if err != nil {
		return Result{}, err
	}
	if err := aiollama.NormalizeDoneReason(response.DoneReason); err != nil {
		return Result{}, err
	}
	envelope, err := response.Analysis()
	if err != nil {
		return Result{}, err
	}
	return Result{Envelope: envelope, PromptTokens: response.PromptEvalCount, OutputTokens: response.EvalCount}, nil
}
