package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/services/aisettings"
)

// aiVaultStub is a minimal vault for the handler tests.
type aiVaultStub struct {
	items  map[string][]byte
	delErr error
}

func newAIVaultStub() *aiVaultStub { return &aiVaultStub{items: make(map[string][]byte)} }

func (vault *aiVaultStub) Put(_ context.Context, handle string, secret []byte) error {
	vault.items[handle] = append([]byte(nil), secret...)
	return nil
}

func (vault *aiVaultStub) Use(_ context.Context, handle string, consume func([]byte) error) error {
	secret, ok := vault.items[handle]
	if !ok {
		return aisettings.ErrNotFound
	}
	return consume(secret)
}

func (vault *aiVaultStub) Delete(_ context.Context, handle string) error {
	if vault.delErr != nil {
		return vault.delErr
	}
	delete(vault.items, handle)
	return nil
}

func (vault *aiVaultStub) Status(_ context.Context, handle string) (bool, error) {
	_, ok := vault.items[handle]
	return ok, nil
}

func aiRequest(method, path, body string) *http.Request {
	return httptest.NewRequest(method, path, strings.NewReader(body))
}

func enabledAISettings(t *testing.T, vault aisettings.Vault) *aisettings.Service {
	t.Helper()
	service := aisettings.NewService(vault, nil)
	if err := service.Enable("openai", "policy-1", true); err != nil {
		t.Fatal(err)
	}
	return service
}

func TestAISettingsStatusIsNoStoreAndNeverRevealsSecret(t *testing.T) {
	t.Parallel()
	service := enabledAISettings(t, newAIVaultStub())
	if _, err := service.StoreCredential(context.Background(), "openai", []byte("sk-canary-secret")); err != nil {
		t.Fatal(err)
	}
	handler := NewAISettings(service)
	response := httptest.NewRecorder()
	handler.Status(response, aiRequest(http.MethodGet, "/api/v1/ai-settings", ""))
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("credential surface must be no-store: %q", response.Header().Get("Cache-Control"))
	}
	if strings.Contains(response.Body.String(), "sk-canary") {
		t.Fatalf("status must never reveal the secret: %s", response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"enabled":true`) || !strings.Contains(response.Body.String(), `"credentialState":"Configured"`) {
		t.Fatalf("status must report enabled and Configured: %s", response.Body.String())
	}
}

func TestAISettingsEnableRequiresAcceptance(t *testing.T) {
	t.Parallel()
	handler := NewAISettings(aisettings.NewService(newAIVaultStub(), nil))
	response := httptest.NewRecorder()
	handler.Enable(response, aiRequest(http.MethodPost, "/api/v1/ai-settings/enable", `{"provider":"openai","policyVersion":"policy-1","accepted":false}`))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("enable without acceptance must be 400: %d %s", response.Code, response.Body.String())
	}
	response = httptest.NewRecorder()
	handler.Enable(response, aiRequest(http.MethodPost, "/api/v1/ai-settings/enable", `{"provider":"openai","policyVersion":"policy-1","accepted":true}`))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"enabled":true`) {
		t.Fatalf("explicit acceptance must enable: %d %s", response.Code, response.Body.String())
	}
}

func TestAISettingsStoreCredentialNeverEchoesSecret(t *testing.T) {
	t.Parallel()
	service := enabledAISettings(t, nil)
	service.ConsentMemoryOnly(true)
	handler := NewAISettings(service)
	response := httptest.NewRecorder()
	handler.StoreCredential(response, aiRequest(http.MethodPost, "/api/v1/ai-settings/credential", `{"provider":"openai","secret":"sk-canary-secret"}`))
	if response.Code != http.StatusOK {
		t.Fatalf("store=%d body=%s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), "sk-canary") {
		t.Fatalf("the response must never echo the secret: %s", response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"state":"SessionOnly"`) {
		t.Fatalf("memory consent must yield SessionOnly: %s", response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("credential store must be no-store")
	}
}

func TestAISettingsStoreWithoutVaultOrConsentIsUnavailable(t *testing.T) {
	t.Parallel()
	handler := NewAISettings(enabledAISettings(t, nil))
	response := httptest.NewRecorder()
	handler.StoreCredential(response, aiRequest(http.MethodPost, "/api/v1/ai-settings/credential", `{"provider":"openai","secret":"sk-canary-secret"}`))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("without vault or memory consent the store must be 503: %d %s", response.Code, response.Body.String())
	}
}

func TestAISettingsStoreValidatesCredential(t *testing.T) {
	t.Parallel()
	handler := NewAISettings(enabledAISettings(t, newAIVaultStub()))
	response := httptest.NewRecorder()
	handler.StoreCredential(response, aiRequest(http.MethodPost, "/api/v1/ai-settings/credential", `{"provider":"openai","secret":""}`))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("empty credential must be 400: %d", response.Code)
	}
}

func TestAISettingsRemoveWorksWhileDisabledAndReportsPending(t *testing.T) {
	t.Parallel()
	vault := newAIVaultStub()
	service := enabledAISettings(t, vault)
	if _, err := service.StoreCredential(context.Background(), "openai", []byte("sk-canary-secret")); err != nil {
		t.Fatal(err)
	}
	service.Disable()
	handler := NewAISettings(service)
	response := httptest.NewRecorder()
	handler.RemoveCredentials(response, aiRequest(http.MethodPost, "/api/v1/ai-settings/credential/remove", `{"provider":"openai"}`))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"state":"Unavailable"`) {
		t.Fatalf("remove while disabled must succeed: %d %s", response.Code, response.Body.String())
	}
	// A failing vault deletion reports a pending removal, local revocation stands.
	service2 := enabledAISettings(t, vault)
	if _, err := service2.StoreCredential(context.Background(), "openai", []byte("sk-canary-secret")); err != nil {
		t.Fatal(err)
	}
	vault.delErr = errors.New("vault locked")
	handler2 := NewAISettings(service2)
	response = httptest.NewRecorder()
	handler2.RemoveCredentials(response, aiRequest(http.MethodPost, "/api/v1/ai-settings/credential/remove", `{"provider":"openai"}`))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"removalPending":true`) {
		t.Fatalf("a failed deletion must report removalPending: %d %s", response.Code, response.Body.String())
	}
}

func TestAISettingsRotateReportsPendingRemoval(t *testing.T) {
	t.Parallel()
	vault := newAIVaultStub()
	service := enabledAISettings(t, vault)
	if _, err := service.StoreCredential(context.Background(), "openai", []byte("sk-old-canary")); err != nil {
		t.Fatal(err)
	}
	vault.delErr = errors.New("vault locked")
	handler := NewAISettings(service)
	response := httptest.NewRecorder()
	handler.RotateCredential(response, aiRequest(http.MethodPost, "/api/v1/ai-settings/credential/rotate", `{"provider":"openai","secret":"sk-new-canary"}`))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"removalPending":true`) {
		t.Fatalf("rotation with a failed old removal must report pending: %d %s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), "sk-new-canary") || strings.Contains(response.Body.String(), "sk-old-canary") {
		t.Fatalf("rotation response must never echo secrets: %s", response.Body.String())
	}
}

func TestAISettingsNilServiceIsUnavailable(t *testing.T) {
	t.Parallel()
	var handler *AISettingsHandler
	response := httptest.NewRecorder()
	handler.Status(response, aiRequest(http.MethodGet, "/api/v1/ai-settings", ""))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil handler must be 503: %d", response.Code)
	}
	response = httptest.NewRecorder()
	NewAISettings(nil).Enable(response, aiRequest(http.MethodPost, "/api/v1/ai-settings/enable", `{}`))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil service must be 503: %d", response.Code)
	}
}

func TestAISettingsStatusRejectsQueryParameters(t *testing.T) {
	t.Parallel()
	handler := NewAISettings(aisettings.NewService(nil, nil))
	response := httptest.NewRecorder()
	handler.Status(response, aiRequest(http.MethodGet, "/api/v1/ai-settings?x=1", ""))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("query parameters must be rejected: %d", response.Code)
	}
}

func TestAISettingsAllowedMethods(t *testing.T) {
	t.Parallel()
	if allow, known := allowedMethods("/api/v1/ai-settings"); !known || allow != "GET, HEAD" {
		t.Fatalf("ai-settings status allow = %q, %v", allow, known)
	}
	for _, path := range []string{
		"/api/v1/ai-settings/enable", "/api/v1/ai-settings/disable", "/api/v1/ai-settings/memory-consent",
		"/api/v1/ai-settings/credential", "/api/v1/ai-settings/credential/rotate",
		"/api/v1/ai-settings/credential/remove", "/api/v1/ai-settings/reconcile",
	} {
		if allow, known := allowedMethods(path); !known || allow != "POST" {
			t.Fatalf("allowedMethods(%q) = %q, %v", path, allow, known)
		}
	}
}
