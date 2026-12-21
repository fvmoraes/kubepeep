package aiollama

import (
	"errors"
	"testing"
)

func TestParseEndpointAcceptsOnlyLoopbackLiteralsWithPort(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"http://127.0.0.1:11434", "http://localhost:11434", "http://[::1]:11434"} {
		endpoint, err := ParseEndpoint(raw)
		if err != nil {
			t.Fatalf("loopback literal %q must be accepted: %v", raw, err)
		}
		if endpoint.Port != 11434 {
			t.Fatalf("port must be parsed: %#v", endpoint)
		}
	}
}

func TestParseEndpointRejectsNonLoopbackAndEnvironmentValues(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		"",
		"https://127.0.0.1:11434",      // only http local
		"http://example.com:11434",     // remote host
		"http://10.0.0.1:11434",        // non-loopback IP
		"http://192.168.1.10:11434",    // private but not loopback
		"http://127.0.0.1",             // missing port
		"http://127.0.0.1:0",           // invalid port
		"http://127.0.0.1:99999",       // port out of range
		"$OLLAMA_HOST",                 // environment value
		"http://127.0.0.1:11434/$PATH", // interpolation
		"%OLLAMA_HOST%",                // windows environment value
		"ftp://127.0.0.1:11434",        // wrong scheme
	} {
		if _, err := ParseEndpoint(raw); !errors.Is(err, ErrEndpointInvalid) {
			t.Fatalf("%q must be rejected as invalid endpoint: %v", raw, err)
		}
	}
}

func TestBaseURLFormatsIPv6WithBrackets(t *testing.T) {
	t.Parallel()
	endpoint, err := ParseEndpoint("http://[::1]:11434")
	if err != nil {
		t.Fatal(err)
	}
	if endpoint.BaseURL() != "http://[::1]:11434" {
		t.Fatalf("IPv6 base URL must bracket the host: %q", endpoint.BaseURL())
	}
	v4, _ := ParseEndpoint("http://127.0.0.1:11434")
	if v4.BaseURL() != "http://127.0.0.1:11434" {
		t.Fatalf("IPv4 base URL wrong: %q", v4.BaseURL())
	}
}

func TestValidateConfigEnforcesLoopbackAndHomologatedContext(t *testing.T) {
	t.Parallel()
	endpoint, _ := ParseEndpoint("http://127.0.0.1:11434")
	if err := ValidateConfig(endpoint, DefaultDescriptor, 4096); err != nil {
		t.Fatalf("valid config must pass: %v", err)
	}
	// Requesting more context than homologated would truncate silently → quota.
	if err := ValidateConfig(endpoint, DefaultDescriptor, DefaultDescriptor.NumCtx+1); !errors.Is(err, ErrQuota) {
		t.Fatalf("excess context must be ErrQuota: %v", err)
	}
	// A non-loopback endpoint is rejected even if constructed directly.
	if err := ValidateConfig(Endpoint{Host: "10.0.0.1", Port: 11434}, DefaultDescriptor, 4096); !errors.Is(err, ErrEndpointInvalid) {
		t.Fatalf("non-loopback endpoint must be rejected: %v", err)
	}
	// An empty model is incompatible.
	if err := ValidateConfig(endpoint, Descriptor{NumCtx: 8192}, 4096); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("empty model must be ErrIncompatible: %v", err)
	}
}

func TestDefaultDescriptorIsLocalOnly(t *testing.T) {
	t.Parallel()
	if !DefaultDescriptor.LocalOnly || DefaultDescriptor.Provider != "ollama" || DefaultDescriptor.NumCtx <= 0 {
		t.Fatalf("default descriptor must be local-only Ollama with a homologated context: %#v", DefaultDescriptor)
	}
}
