package aiexport

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/services/diagnostic"
)

// disconnectedTransport simulates a closed network: it records the payload it was
// asked to send and returns a disconnected error. It never opens a connection, so
// any test using it proves no real egress occurs.
type disconnectedTransport struct {
	calls   int
	payload []byte
}

func (transport *disconnectedTransport) Send(_ context.Context, payload []byte) error {
	transport.calls++
	transport.payload = append([]byte(nil), payload...)
	return errors.New("disconnected: network egress is closed")
}

func validPreview(t *testing.T) Preview {
	t.Helper()
	preview, err := BuildPreview([]diagnostic.Finding{
		{Rule: "W2", Domain: diagnostic.DomainWorkload, Subject: diagnostic.Subject{Kind: "Deployment", Namespace: "payments", Name: "api", UID: "uid-api"}, Code: "ReplicasUnavailable", Certainty: diagnostic.Confirmed, Impact: diagnostic.Critical},
	})
	if err != nil {
		t.Fatal(err)
	}
	return preview
}

func TestValidatePreviewAcceptsAliasOnlyPayload(t *testing.T) {
	t.Parallel()
	if err := ValidatePreview(validPreview(t)); err != nil {
		t.Fatalf("valid alias-only preview must validate: %v", err)
	}
}

func TestValidatePreviewRejectsMissingAlias(t *testing.T) {
	t.Parallel()
	preview := Preview{Findings: []ExportFinding{{Rule: "W2", Code: "ReplicasUnavailable", SubjectAlias: "payments/api", Certainty: "Confirmed", Impact: "Critical"}}}
	if err := ValidatePreview(preview); err == nil {
		t.Fatal("a real identity instead of an ephemeral alias must be rejected")
	}
}

func TestSendPreviewDisconnectedTransportNoRealEgress(t *testing.T) {
	t.Parallel()
	transport := &disconnectedTransport{}
	err := SendPreview(context.Background(), transport, validPreview(t))
	if err == nil {
		t.Fatal("disconnected transport must report the closed network")
	}
	if transport.calls != 1 {
		t.Fatalf("expected one send attempt through the fake, got %d", transport.calls)
	}
	// The payload handed to the (closed) transport must carry no real identity.
	for _, prohibited := range []string{"payments", "uid-api", "Deployment"} {
		if strings.Contains(string(transport.payload), prohibited) {
			t.Fatalf("payload leaked identity %q: %s", prohibited, transport.payload)
		}
	}
	var decoded Preview
	if jsonErr := json.Unmarshal(transport.payload, &decoded); jsonErr != nil || len(decoded.Findings) != 1 {
		t.Fatalf("payload must be the alias-only preview: %v %s", jsonErr, transport.payload)
	}
}

func TestSendPreviewRejectsInvalidBeforeAnySend(t *testing.T) {
	t.Parallel()
	transport := &disconnectedTransport{}
	invalid := Preview{Findings: []ExportFinding{{Rule: "W2", Code: "ReplicasUnavailable", SubjectAlias: "payments/api", Certainty: "Confirmed", Impact: "Critical"}}}
	if err := SendPreview(context.Background(), transport, invalid); err == nil {
		t.Fatal("invalid preview must be rejected")
	}
	if transport.calls != 0 {
		t.Fatalf("validation must reject before any send attempt (zero egress), got %d calls", transport.calls)
	}
}
