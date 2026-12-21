package aigateway

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/fvmoraes/kubepeep/internal/integration/aiollama"
)

// maxResponseBytes bounds the provider response read.
const maxResponseBytes int64 = 1 << 20

// HTTPTransport is the real egress transport. It is the only place that opens a
// connection, and it refuses any non-loopback destination (defense in depth on
// top of the endpoint guard). It performs no retries, no discovery and no
// telemetry; a deadline becomes a distinct timeout error.
type HTTPTransport struct {
	client *http.Client
}

// NewHTTPTransport builds the transport with a fixed per-request timeout.
func NewHTTPTransport(timeout time.Duration) *HTTPTransport {
	return &HTTPTransport{client: &http.Client{Timeout: timeout}}
}

// Send posts the body to a loopback-only URL and returns the bounded response
// body and status. A non-loopback URL is refused before any connection.
func (transport *HTTPTransport) Send(ctx context.Context, rawURL string, body []byte) ([]byte, int, error) {
	if _, err := aiollama.ParseEndpoint(rawURL); err != nil {
		return nil, 0, fmt.Errorf("aigateway: refusing non-loopback egress: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		return nil, 0, fmt.Errorf("aigateway: build request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := transport.client.Do(request)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			return nil, 0, aiollama.ErrTimeout
		}
		return nil, 0, fmt.Errorf("aigateway: transport: %w", err)
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	if err != nil {
		return nil, 0, fmt.Errorf("aigateway: read response: %w", err)
	}
	return responseBody, response.StatusCode, nil
}
