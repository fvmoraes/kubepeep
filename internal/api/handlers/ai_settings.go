package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/fvmoraes/kubepeep/internal/api"
	"github.com/fvmoraes/kubepeep/internal/services/aisettings"
)

// AISettingsService is the consumer-defined settings core surface. The handler
// never receives, returns or logs a secret: credentials travel only in the
// request body to the core, which hands them to the vault. Responses carry
// states and consent metadata only.
type AISettingsService interface {
	Enabled() bool
	CurrentConsent() (aisettings.Consent, bool)
	Enable(provider, policyVersion string, accepted bool) error
	Disable()
	ConsentMemoryOnly(accepted bool)
	StoreCredential(ctx context.Context, provider string, secret []byte) (aisettings.CredentialState, error)
	CredentialStatus(provider string) aisettings.CredentialState
	RemoveCredentials(ctx context.Context, provider string) error
	RotateCredential(ctx context.Context, provider string, newSecret []byte) error
	ReconcilePendingRemovals(ctx context.Context) error
	PendingRemovals() int
}

// AISettingsHandler exposes the AI settings core over the local browser API.
// Every response is no-store; the credential surface never caches, never echoes
// the key and never reflects raw vault errors. POST controls are protected by
// the shared browser security chain (CSRF/origin) at the application level.
type AISettingsHandler struct {
	service AISettingsService
}

// NewAISettings builds the handler over the settings core.
func NewAISettings(service AISettingsService) *AISettingsHandler {
	return &AISettingsHandler{service: service}
}

// aiSettingsBodyLimit bounds the control bodies. A credential is a short API
// key; nothing here accepts free text or large payloads.
const aiSettingsBodyLimit int64 = 4 << 10

type aiSettingsStatus struct {
	Enabled         bool                       `json:"enabled"`
	Consent         *aisettings.Consent        `json:"consent"`
	CredentialState aisettings.CredentialState `json:"credentialState"`
	PendingRemovals int                        `json:"pendingRemovals"`
}

func (handler *AISettingsHandler) status() aiSettingsStatus {
	out := aiSettingsStatus{
		Enabled:         handler.service.Enabled(),
		CredentialState: aisettings.Unavailable,
		PendingRemovals: handler.service.PendingRemovals(),
	}
	if consent, ok := handler.service.CurrentConsent(); ok {
		out.Consent = &consent
		out.CredentialState = handler.service.CredentialStatus(consent.Provider)
	}
	return out
}

// Status returns the enablement/credential state. It never reveals a secret.
func (handler *AISettingsHandler) Status(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.service == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "AI settings are unavailable.", nil, nil))
		return
	}
	if r.URL.RawQuery != "" {
		api.WriteError(w, r, api.NewHTTPError(http.StatusBadRequest, api.CodeValidationFailed, "The AI settings endpoint does not accept query parameters.", nil, nil))
		return
	}
	handler.write(w, r, http.StatusOK, handler.status())
}

type aiEnableRequest struct {
	Provider      string `json:"provider"`
	PolicyVersion string `json:"policyVersion"`
	Accepted      bool   `json:"accepted"`
}

// Enable records the explicit enablement acceptance (not a send authorization).
func (handler *AISettingsHandler) Enable(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.service == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "AI settings are unavailable.", nil, nil))
		return
	}
	var request aiEnableRequest
	if err := api.DecodeStrict(w, r, &request, aiSettingsBodyLimit); err != nil {
		api.WriteError(w, r, err)
		return
	}
	provider, policyVersion := strings.TrimSpace(request.Provider), strings.TrimSpace(request.PolicyVersion)
	if provider == "" || policyVersion == "" || len(provider) > 64 || len(policyVersion) > 64 {
		api.WriteError(w, r, api.NewHTTPError(http.StatusBadRequest, api.CodeValidationFailed, "A provider and policy version are required.", nil, nil))
		return
	}
	if err := handler.service.Enable(provider, policyVersion, request.Accepted); err != nil {
		api.WriteError(w, r, aiSettingsError(err))
		return
	}
	handler.write(w, r, http.StatusOK, handler.status())
}

// Disable immediately cancels AI and clears volatile secrets.
func (handler *AISettingsHandler) Disable(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.service == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "AI settings are unavailable.", nil, nil))
		return
	}
	var request struct{}
	if err := api.DecodeStrict(w, r, &request, aiSettingsBodyLimit); err != nil {
		api.WriteError(w, r, err)
		return
	}
	handler.service.Disable()
	handler.write(w, r, http.StatusOK, handler.status())
}

type aiMemoryConsentRequest struct {
	Accepted bool `json:"accepted"`
}

// MemoryConsent records explicit consent for the memory-only fallback.
func (handler *AISettingsHandler) MemoryConsent(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.service == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "AI settings are unavailable.", nil, nil))
		return
	}
	var request aiMemoryConsentRequest
	if err := api.DecodeStrict(w, r, &request, aiSettingsBodyLimit); err != nil {
		api.WriteError(w, r, err)
		return
	}
	handler.service.ConsentMemoryOnly(request.Accepted)
	handler.write(w, r, http.StatusOK, handler.status())
}

type aiCredentialRequest struct {
	Provider string `json:"provider"`
	Secret   string `json:"secret"`
}

func (request aiCredentialRequest) validate() (string, []byte, bool) {
	provider := strings.TrimSpace(request.Provider)
	if provider == "" || len(provider) > 64 || request.Secret == "" || len(request.Secret) > 2048 {
		return "", nil, false
	}
	return provider, []byte(request.Secret), true
}

type aiCredentialResponse struct {
	State          aisettings.CredentialState `json:"state"`
	RemovalPending bool                       `json:"removalPending"`
}

// StoreCredential stores a credential. The secret is never echoed or cached.
func (handler *AISettingsHandler) StoreCredential(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.service == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "AI settings are unavailable.", nil, nil))
		return
	}
	var request aiCredentialRequest
	if err := api.DecodeStrict(w, r, &request, aiSettingsBodyLimit); err != nil {
		api.WriteError(w, r, err)
		return
	}
	provider, secret, ok := request.validate()
	if !ok {
		api.WriteError(w, r, api.NewHTTPError(http.StatusBadRequest, api.CodeValidationFailed, "A provider and a non-empty credential are required.", nil, nil))
		return
	}
	state, err := handler.service.StoreCredential(r.Context(), provider, secret)
	if err != nil {
		api.WriteError(w, r, aiSettingsError(err))
		return
	}
	handler.write(w, r, http.StatusOK, aiCredentialResponse{State: state})
}

// RotateCredential replaces a credential transactionally.
func (handler *AISettingsHandler) RotateCredential(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.service == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "AI settings are unavailable.", nil, nil))
		return
	}
	var request aiCredentialRequest
	if err := api.DecodeStrict(w, r, &request, aiSettingsBodyLimit); err != nil {
		api.WriteError(w, r, err)
		return
	}
	provider, secret, ok := request.validate()
	if !ok {
		api.WriteError(w, r, api.NewHTTPError(http.StatusBadRequest, api.CodeValidationFailed, "A provider and a non-empty credential are required.", nil, nil))
		return
	}
	err := handler.service.RotateCredential(r.Context(), provider, secret)
	if err != nil && !errors.Is(err, aisettings.ErrRemovalPending) {
		api.WriteError(w, r, aiSettingsError(err))
		return
	}
	handler.write(w, r, http.StatusOK, aiCredentialResponse{
		State:          handler.service.CredentialStatus(provider),
		RemovalPending: errors.Is(err, aisettings.ErrRemovalPending),
	})
}

type aiProviderRequest struct {
	Provider string `json:"provider"`
}

// RemoveCredentials revokes local use immediately and deletes the vault item,
// reporting a pending removal when the deletion fails. Available even disabled.
func (handler *AISettingsHandler) RemoveCredentials(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.service == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "AI settings are unavailable.", nil, nil))
		return
	}
	var request aiProviderRequest
	if err := api.DecodeStrict(w, r, &request, aiSettingsBodyLimit); err != nil {
		api.WriteError(w, r, err)
		return
	}
	provider := strings.TrimSpace(request.Provider)
	if provider == "" || len(provider) > 64 {
		api.WriteError(w, r, api.NewHTTPError(http.StatusBadRequest, api.CodeValidationFailed, "A provider is required.", nil, nil))
		return
	}
	err := handler.service.RemoveCredentials(r.Context(), provider)
	handler.write(w, r, http.StatusOK, aiCredentialResponse{
		State:          aisettings.Unavailable,
		RemovalPending: err != nil,
	})
}

// Reconcile retries pending vault removals locally, without transmitting.
func (handler *AISettingsHandler) Reconcile(w http.ResponseWriter, r *http.Request) {
	if handler == nil || handler.service == nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "AI settings are unavailable.", nil, nil))
		return
	}
	var request struct{}
	if err := api.DecodeStrict(w, r, &request, aiSettingsBodyLimit); err != nil {
		api.WriteError(w, r, err)
		return
	}
	_ = handler.service.ReconcilePendingRemovals(r.Context())
	handler.write(w, r, http.StatusOK, handler.status())
}

func (handler *AISettingsHandler) write(w http.ResponseWriter, r *http.Request, status int, value any) {
	payload, err := json.Marshal(value)
	if err != nil {
		api.WriteError(w, r, api.NewHTTPError(http.StatusInternalServerError, api.CodeInternal, "The AI settings response could not be encoded.", nil, err))
		return
	}
	noStore(w)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

// aiSettingsError maps core errors to the public JSON contract without ever
// reflecting raw vault errors or secret material.
func aiSettingsError(err error) *api.HTTPError {
	switch {
	case errors.Is(err, aisettings.ErrAcceptanceRequired):
		return api.NewHTTPError(http.StatusBadRequest, api.CodeValidationFailed, "Explicit acceptance is required to enable AI.", nil, nil)
	case errors.Is(err, aisettings.ErrNotEnabled):
		return api.NewHTTPError(http.StatusConflict, api.CodeConflict, "AI is not enabled with a valid consent.", nil, nil)
	case errors.Is(err, aisettings.ErrVaultUnavailable):
		return api.NewHTTPError(http.StatusServiceUnavailable, api.CodeFeatureUnavailable, "The credential vault is unavailable.", nil, nil)
	case errors.Is(err, aisettings.ErrNoCredential):
		return api.NewHTTPError(http.StatusConflict, api.CodeConflict, "No credential is available for the provider.", nil, nil)
	default:
		return api.NewHTTPError(http.StatusBadRequest, api.CodeValidationFailed, "The AI settings request is invalid.", nil, nil)
	}
}
