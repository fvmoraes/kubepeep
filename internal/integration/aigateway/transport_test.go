package aigateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fvmoraes/kubepeep/internal/integration/aiollama"
)

func chatServer(t *testing.T, status int, body string, delay time.Duration) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if delay > 0 {
			time.Sleep(delay)
		}
		_, _ = io.ReadAll(r.Body)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestHTTPTransportSendsToLoopbackAndReturnsResponse(t *testing.T) {
	t.Parallel()
	server := chatServer(t, http.StatusOK, okResponse, 0)
	transport := NewHTTPTransport(2 * time.Second)
	body, status, err := transport.Send(context.Background(), server.URL+"/api/chat", []byte(`{"model":"qwen3:8b"}`))
	if err != nil || status != http.StatusOK {
		t.Fatalf("loopback send must succeed: %v %d", err, status)
	}
	response, err := aiollama.DecodeChatResponse(body)
	if err != nil || response.Model != "qwen3:8b" {
		t.Fatalf("response must decode: %#v %v", response, err)
	}
}

func TestHTTPTransportRefusesNonLoopbackWithNoConnection(t *testing.T) {
	t.Parallel()
	transport := NewHTTPTransport(2 * time.Second)
	for _, url := range []string{"http://example.com/api/chat", "http://10.0.0.1:11434/api/chat", "https://127.0.0.1:11434/api/chat"} {
		if _, _, err := transport.Send(context.Background(), url, []byte(`{}`)); err == nil {
			t.Fatalf("non-loopback %q must be refused", url)
		}
	}
}

func TestHTTPTransportDeadlineBecomesTimeout(t *testing.T) {
	t.Parallel()
	server := chatServer(t, http.StatusOK, okResponse, 200*time.Millisecond)
	transport := NewHTTPTransport(30 * time.Millisecond)
	if _, _, err := transport.Send(context.Background(), server.URL+"/api/chat", []byte(`{}`)); !errors.Is(err, aiollama.ErrTimeout) {
		t.Fatalf("a deadline must be ErrTimeout: %v", err)
	}
}

// TestGatewayEndToEndOverSimulatedLoopback exercises the full offline path:
// preview -> payload-bound consent -> real HTTP transport -> simulated Ollama.
func TestGatewayEndToEndOverSimulatedLoopback(t *testing.T) {
	t.Parallel()
	server := chatServer(t, http.StatusOK, okResponse, 0)
	endpoint, err := aiollama.ParseEndpoint(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	preview := samplePreview(t)
	transport := NewHTTPTransport(2 * time.Second)
	result, err := Send(context.Background(), transport, preview, aiollama.DefaultDescriptor, endpoint, consentFor(t, preview), CostBudget{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Envelope.Observed) != 1 || result.Envelope.Recommendations[0] != "GetDeployment" {
		t.Fatalf("end-to-end envelope must decode: %#v", result.Envelope)
	}
}
