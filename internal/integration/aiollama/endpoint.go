// Package aiollama is the Ollama provider adapter (5F). Ollama is 100% local
// inference: no evidence leaves the machine, no API key, no external term. The
// attack surface moves to configuration, so the endpoint accepts ONLY loopback
// literals with an explicit port and never environment values; moving the host
// outside the loopback requires a rebuild, not configuration. This package builds
// pure requests and decodes responses; it performs no network I/O itself — the
// Gateway is the only place allowed to open a connection. Errors are distinct
// typed categories (auth, model deactivated, rate limit, timeout, refusal, quota,
// incompatibility); there is no downgrade to free text and no remote catalog at
// startup.
package aiollama

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Sentinel errors. None carries secret material or free text from the provider.
var (
	// ErrEndpointInvalid means the endpoint is not a loopback literal with port.
	ErrEndpointInvalid = errors.New("aiollama: endpoint must be a loopback literal with a port")
	// ErrAuth means the server rejected authentication (401/403).
	ErrAuth = errors.New("aiollama: authentication rejected")
	// ErrModelDeactivated means the model is unavailable or deactivated.
	ErrModelDeactivated = errors.New("aiollama: model deactivated or unavailable")
	// ErrRateLimited means the server returned 429.
	ErrRateLimited = errors.New("aiollama: rate limited")
	// ErrTimeout means the request exceeded its deadline.
	ErrTimeout = errors.New("aiollama: request timed out")
	// ErrRefusal means the model refused to answer.
	ErrRefusal = errors.New("aiollama: model refused")
	// ErrQuota means a generation or context quota was exceeded.
	ErrQuota = errors.New("aiollama: quota exceeded")
	// ErrIncompatible means the response or configuration is incompatible.
	ErrIncompatible = errors.New("aiollama: incompatible response or configuration")
)

// Endpoint is a validated loopback-only Ollama endpoint.
type Endpoint struct {
	Host string // loopback literal only
	Port int
}

// BaseURL returns the http base URL for the endpoint.
func (endpoint Endpoint) BaseURL() string {
	host := endpoint.Host
	if strings.Contains(host, ":") { // IPv6 literal
		host = "[" + host + "]"
	}
	return "http://" + host + ":" + strconv.Itoa(endpoint.Port)
}

// loopbackHosts are the only accepted host literals. "localhost" resolves to the
// loopback; no other hostname, environment value or remote address is accepted.
var loopbackHosts = map[string]bool{
	"127.0.0.1": true,
	"::1":       true,
	"localhost": true,
}

// ParseEndpoint validates a raw endpoint string. It accepts only an http URL
// whose host is a loopback literal and whose port is explicit and numeric. It
// never reads environment variables and never resolves DNS: a non-loopback host
// is rejected outright so configuration cannot redirect inference off-machine.
func ParseEndpoint(raw string) (Endpoint, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Endpoint{}, ErrEndpointInvalid
	}
	// Reject environment-value interpolation outright.
	if strings.Contains(raw, "$") || strings.Contains(raw, "%") {
		return Endpoint{}, ErrEndpointInvalid
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "http" {
		return Endpoint{}, ErrEndpointInvalid
	}
	host := parsed.Hostname()
	if !loopbackHosts[host] {
		// Also reject any other IP that is not loopback.
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			return Endpoint{}, ErrEndpointInvalid
		}
	}
	portText := parsed.Port()
	if portText == "" {
		return Endpoint{}, ErrEndpointInvalid
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return Endpoint{}, ErrEndpointInvalid
	}
	return Endpoint{Host: host, Port: port}, nil
}

// Descriptor is the immutable, homologated Ollama profile for one revision. It
// is fixed at build time; there is no remote catalog discovery at startup.
type Descriptor struct {
	Provider        string
	Model           string
	Revision        string
	NumCtx          int // homologated context window; validated before send
	MaxOutputTokens int
	LocalOnly       bool
}

// DefaultDescriptor is the homologated local profile. The model list is only
// refreshed under explicit user action (/api/tags), never at startup.
var DefaultDescriptor = Descriptor{
	Provider:        "ollama",
	Model:           "qwen3:8b",
	Revision:        "2026-01-beta",
	NumCtx:          8192,
	MaxOutputTokens: 1024,
	LocalOnly:       true,
}

// ValidateConfig checks a configuration against the immutable descriptor. The
// endpoint must be loopback-only and the requested context must not exceed the
// homologated window (an insufficient num_ctx truncates silently, so it is
// validated before any send).
func ValidateConfig(endpoint Endpoint, descriptor Descriptor, requestedCtx int) error {
	if !loopbackHosts[endpoint.Host] {
		if ip := net.ParseIP(endpoint.Host); ip == nil || !ip.IsLoopback() {
			return ErrEndpointInvalid
		}
	}
	if endpoint.Port < 1 || endpoint.Port > 65535 {
		return ErrEndpointInvalid
	}
	if descriptor.Model == "" || descriptor.NumCtx <= 0 {
		return fmt.Errorf("%w: descriptor", ErrIncompatible)
	}
	if requestedCtx > descriptor.NumCtx {
		return fmt.Errorf("%w: requested context %d exceeds homologated %d", ErrQuota, requestedCtx, descriptor.NumCtx)
	}
	return nil
}
