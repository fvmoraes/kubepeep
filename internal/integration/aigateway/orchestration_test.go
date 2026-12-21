package aigateway

import (
	"context"
	"errors"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/integration/aiollama"
	"github.com/fvmoraes/kubepeep/internal/services/diagnostic"
)

func localFindings() []diagnostic.Finding {
	return []diagnostic.Finding{
		{Rule: "W2", Domain: diagnostic.DomainWorkload, Subject: diagnostic.Subject{Kind: "Deployment", Namespace: "payments", Name: "api", UID: "uid-api"}, Code: "ReplicasUnavailable", Certainty: diagnostic.Confirmed, Impact: diagnostic.Critical},
	}
}

func newGateway(transport Transport) *Gateway {
	endpoint, _ := aiollama.ParseEndpoint("http://127.0.0.1:11434")
	return NewGateway(transport, aiollama.DefaultDescriptor, endpoint, CostBudget{})
}

func TestGatewayPreviewExposesConsentBindingHash(t *testing.T) {
	t.Parallel()
	gateway := newGateway(&fakeTransport{})
	report, err := gateway.Preview(localFindings())
	if err != nil {
		t.Fatal(err)
	}
	if report.SHA256 == "" || len(report.Preview.Findings) != 1 || len(report.Shared) == 0 || len(report.NotIncluded) == 0 {
		t.Fatalf("preview report must expose hash, alias-only findings and categories: %#v", report)
	}
}

func TestGatewayAnalyzeSendsTheExactConsentedPreview(t *testing.T) {
	t.Parallel()
	transport := &fakeTransport{responseBody: []byte(okResponse), status: 200}
	gateway := newGateway(transport)
	report, err := gateway.Preview(localFindings())
	if err != nil {
		t.Fatal(err)
	}
	consent := SendConsent{Provider: "ollama", PolicyVersion: aiollama.DefaultDescriptor.Revision, PayloadSHA256: report.SHA256, Accepted: true}
	result, err := gateway.Analyze(context.Background(), consent)
	if err != nil {
		t.Fatal(err)
	}
	if transport.calls != 1 || len(result.Envelope.Observed) != 1 {
		t.Fatalf("bound consent must send once and decode: calls=%d %#v", transport.calls, result.Envelope)
	}
}

func TestGatewayAnalyzeWithoutCachedPreviewHasZeroEgress(t *testing.T) {
	t.Parallel()
	transport := &fakeTransport{responseBody: []byte(okResponse), status: 200}
	gateway := newGateway(transport)
	// No preview was built; a consent for an unknown hash must block.
	consent := SendConsent{Provider: "ollama", PolicyVersion: aiollama.DefaultDescriptor.Revision, PayloadSHA256: "unknown-hash", Accepted: true}
	if _, err := gateway.Analyze(context.Background(), consent); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("unknown preview hash must block: %v", err)
	}
	if transport.calls != 0 {
		t.Fatalf("zero egress without a cached consented preview, got %d calls", transport.calls)
	}
}

func TestGatewayDiscardInvalidatesConsentedPreviews(t *testing.T) {
	t.Parallel()
	transport := &fakeTransport{responseBody: []byte(okResponse), status: 200}
	gateway := newGateway(transport)
	report, err := gateway.Preview(localFindings())
	if err != nil {
		t.Fatal(err)
	}
	gateway.Discard()
	consent := SendConsent{Provider: "ollama", PolicyVersion: aiollama.DefaultDescriptor.Revision, PayloadSHA256: report.SHA256, Accepted: true}
	if _, err := gateway.Analyze(context.Background(), consent); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("discarded preview must not be sendable: %v", err)
	}
	if transport.calls != 0 {
		t.Fatalf("zero egress after discard, got %d calls", transport.calls)
	}
}
