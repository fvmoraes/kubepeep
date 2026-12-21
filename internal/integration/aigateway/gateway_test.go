package aigateway

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/integration/aiollama"
	"github.com/fvmoraes/kubepeep/internal/services/aiexport"
	"github.com/fvmoraes/kubepeep/internal/services/diagnostic"
)

type fakeTransport struct {
	calls        int
	url          string
	body         []byte
	responseBody []byte
	status       int
	err          error
}

func (transport *fakeTransport) Send(_ context.Context, url string, body []byte) ([]byte, int, error) {
	transport.calls++
	transport.url = url
	transport.body = append([]byte(nil), body...)
	return transport.responseBody, transport.status, transport.err
}

func samplePreview(t *testing.T) aiexport.Preview {
	t.Helper()
	preview, err := aiexport.BuildPreview([]diagnostic.Finding{
		{Rule: "W2", Domain: diagnostic.DomainWorkload, Subject: diagnostic.Subject{Kind: "Deployment", Namespace: "payments", Name: "api", UID: "uid-api"}, Code: "ReplicasUnavailable", Certainty: diagnostic.Confirmed, Impact: diagnostic.Critical},
	})
	if err != nil {
		t.Fatal(err)
	}
	return preview
}

func consentFor(t *testing.T, preview aiexport.Preview) SendConsent {
	t.Helper()
	hash, err := PayloadHash(preview)
	if err != nil {
		t.Fatal(err)
	}
	return SendConsent{Provider: "ollama", PolicyVersion: aiollama.DefaultDescriptor.Revision, PayloadSHA256: hash, Accepted: true}
}

func loopbackEndpoint(t *testing.T) aiollama.Endpoint {
	t.Helper()
	endpoint, err := aiollama.ParseEndpoint("http://127.0.0.1:11434")
	if err != nil {
		t.Fatal(err)
	}
	return endpoint
}

const okResponse = `{"model":"qwen3:8b","message":{"role":"assistant","content":"{\"observed\":[\"ReplicasUnavailable\"],\"inference\":[],\"hypotheses\":[],\"recommendations\":[\"GetDeployment\"],\"confidence\":\"low\",\"limitations\":[\"alias-only\"]}"},"done":true,"done_reason":"stop","prompt_eval_count":10,"eval_count":20}`

func TestSendRequiresSpecificConsentWithZeroEgress(t *testing.T) {
	t.Parallel()
	preview := samplePreview(t)
	transport := &fakeTransport{responseBody: []byte(okResponse), status: 200}
	// No consent at all.
	if _, err := Send(context.Background(), transport, preview, aiollama.DefaultDescriptor, loopbackEndpoint(t), SendConsent{}, CostBudget{}); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("missing consent must be ErrConsentRequired: %v", err)
	}
	if transport.calls != 0 {
		t.Fatalf("zero egress before consent, got %d calls", transport.calls)
	}
	// Enablement-style acceptance without payload binding is not enough.
	if _, err := Send(context.Background(), transport, preview, aiollama.DefaultDescriptor, loopbackEndpoint(t), SendConsent{Provider: "ollama", PolicyVersion: aiollama.DefaultDescriptor.Revision, Accepted: true}, CostBudget{}); !errors.Is(err, ErrPayloadMismatch) {
		t.Fatalf("unbound consent must be ErrPayloadMismatch: %v", err)
	}
	if transport.calls != 0 {
		t.Fatalf("zero egress without payload-bound consent, got %d calls", transport.calls)
	}
}

func TestSendBlocksTamperedPayloadWithZeroEgress(t *testing.T) {
	t.Parallel()
	preview := samplePreview(t)
	consent := consentFor(t, preview)
	// A different payload (extra finding) must not reuse the consent.
	tampered := samplePreview(t)
	tampered.Findings = append(tampered.Findings, aiexport.ExportFinding{Rule: "W1", Domain: "Workload", SubjectAlias: "subj_x", Code: "CrashLoopBackOff", Certainty: "Confirmed", Impact: "Warning"})
	transport := &fakeTransport{responseBody: []byte(okResponse), status: 200}
	if _, err := Send(context.Background(), transport, tampered, aiollama.DefaultDescriptor, loopbackEndpoint(t), consent, CostBudget{}); !errors.Is(err, ErrPayloadMismatch) {
		t.Fatalf("tampered payload must be blocked: %v", err)
	}
	if transport.calls != 0 {
		t.Fatalf("zero egress on payload mismatch, got %d calls", transport.calls)
	}
}

func TestSendBlocksProviderOrPolicyMismatch(t *testing.T) {
	t.Parallel()
	preview := samplePreview(t)
	consent := consentFor(t, preview)
	transport := &fakeTransport{responseBody: []byte(okResponse), status: 200}
	wrongProvider := consent
	wrongProvider.Provider = "openai"
	if _, err := Send(context.Background(), transport, preview, aiollama.DefaultDescriptor, loopbackEndpoint(t), wrongProvider, CostBudget{}); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("provider mismatch must be blocked: %v", err)
	}
	wrongPolicy := consent
	wrongPolicy.PolicyVersion = "other"
	if _, err := Send(context.Background(), transport, preview, aiollama.DefaultDescriptor, loopbackEndpoint(t), wrongPolicy, CostBudget{}); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("policy mismatch must be blocked: %v", err)
	}
	if transport.calls != 0 {
		t.Fatalf("zero egress on mismatch, got %d calls", transport.calls)
	}
}

func TestSendSuccessDecodesEnvelopeAndUsesLoopback(t *testing.T) {
	t.Parallel()
	preview := samplePreview(t)
	transport := &fakeTransport{responseBody: []byte(okResponse), status: 200}
	result, err := Send(context.Background(), transport, preview, aiollama.DefaultDescriptor, loopbackEndpoint(t), consentFor(t, preview), CostBudget{})
	if err != nil {
		t.Fatal(err)
	}
	if transport.calls != 1 || transport.url != "http://127.0.0.1:11434/api/chat" {
		t.Fatalf("one send to the loopback chat endpoint: calls=%d url=%q", transport.calls, transport.url)
	}
	if len(result.Envelope.Observed) != 1 || result.Envelope.Recommendations[0] != "GetDeployment" || result.OutputTokens != 20 {
		t.Fatalf("envelope/usage must decode: %#v", result)
	}
	// The sent body must carry no real identity.
	for _, prohibited := range []string{"payments", "uid-api"} {
		if strings.Contains(string(transport.body), prohibited) {
			t.Fatalf("sent body leaked identity %q: %s", prohibited, transport.body)
		}
	}
}

func TestSendEnforcesCostCeilingWithZeroEgress(t *testing.T) {
	t.Parallel()
	preview := samplePreview(t)
	transport := &fakeTransport{responseBody: []byte(okResponse), status: 200}
	if _, err := Send(context.Background(), transport, preview, aiollama.DefaultDescriptor, loopbackEndpoint(t), consentFor(t, preview), CostBudget{MaxTokens: 1}); !errors.Is(err, ErrCostCeiling) {
		t.Fatalf("cost ceiling must block: %v", err)
	}
	if transport.calls != 0 {
		t.Fatalf("zero egress over cost ceiling, got %d calls", transport.calls)
	}
}

func TestSendNormalizesProviderErrors(t *testing.T) {
	t.Parallel()
	preview := samplePreview(t)
	transport := &fakeTransport{responseBody: []byte(`{}`), status: 429}
	if _, err := Send(context.Background(), transport, preview, aiollama.DefaultDescriptor, loopbackEndpoint(t), consentFor(t, preview), CostBudget{}); !errors.Is(err, aiollama.ErrRateLimited) {
		t.Fatalf("429 must normalize to ErrRateLimited: %v", err)
	}
}

func TestSendRejectsInvalidPreviewWithZeroEgress(t *testing.T) {
	t.Parallel()
	invalid := aiexport.Preview{Findings: []aiexport.ExportFinding{{Rule: "W2", Code: "ReplicasUnavailable", SubjectAlias: "payments/api", Certainty: "Confirmed", Impact: "Critical"}}}
	transport := &fakeTransport{responseBody: []byte(okResponse), status: 200}
	if _, err := Send(context.Background(), transport, invalid, aiollama.DefaultDescriptor, loopbackEndpoint(t), SendConsent{Accepted: true}, CostBudget{}); err == nil {
		t.Fatal("invalid preview must be rejected")
	}
	if transport.calls != 0 {
		t.Fatalf("zero egress on invalid preview, got %d calls", transport.calls)
	}
}

func TestPayloadHashBindsExactPayload(t *testing.T) {
	t.Parallel()
	preview := samplePreview(t)
	first, err := PayloadHash(preview)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := PayloadHash(preview)
	if first != second {
		t.Fatal("hash must be stable for the same payload")
	}
	other := samplePreview(t)
	other.Findings[0].Code = "CrashLoopBackOff"
	otherHash, _ := PayloadHash(other)
	if otherHash == first {
		t.Fatal("a different payload must produce a different hash")
	}
}
