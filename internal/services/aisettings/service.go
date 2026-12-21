// Package aisettings holds the AI investigation settings core (5E): enablement
// consent bound to a provider and policy version, the credential lifecycle over
// a minimal vault contract (Put/Use/Delete/Status), and immediate local
// revocation. It performs no network I/O and never logs, returns or persists a
// secret outside the vault. Acceptance of the enablement dialog is NOT a send
// authorization; sending stays gated by the export gateway's specific consent.
package aisettings

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"
	"time"
)

// CredentialState is the visible credential state. It never reveals the key or
// any suffix of it.
type CredentialState string

const (
	// Unavailable means no usable credential (never stored, revoked, or the
	// vault is unavailable and memory-only was not consented).
	Unavailable CredentialState = "Unavailable"
	// SessionOnly means the credential lives in process memory only, with
	// explicit consent, and is cleared on disable/removal/idle/exit.
	SessionOnly CredentialState = "SessionOnly"
	// Configured means the credential is stored in the native vault.
	Configured CredentialState = "Configured"
)

// Sentinel errors. None of them ever carries secret material.
var (
	// ErrAcceptanceRequired is returned when enablement is attempted without
	// explicit acceptance of the BETA dialog.
	ErrAcceptanceRequired = errors.New("aisettings: explicit acceptance is required to enable AI")
	// ErrNotEnabled is returned when an operation requires AI to be enabled
	// with a valid consent.
	ErrNotEnabled = errors.New("aisettings: AI is not enabled")
	// ErrVaultUnavailable is returned when no vault is available and
	// memory-only storage was not consented; AI stays off.
	ErrVaultUnavailable = errors.New("aisettings: credential vault unavailable")
	// ErrNoCredential is returned when no usable credential exists for the
	// provider (never stored or revoked).
	ErrNoCredential = errors.New("aisettings: no credential for provider")
	// ErrNotFound is returned by a vault when the handle has no item.
	ErrNotFound = errors.New("aisettings: vault item not found")
)

// Vault is the minimal credential vault contract. Implementations are the
// native OS vaults (Secret Service/Keychain/Credential Manager) or the
// consented in-memory fallback. Use delivers the secret to a confined consumer
// callback so the secret is never returned to or retained by the caller.
// Implementations must never log or persist the secret outside the protected
// store, and must never place it in searchable attributes.
type Vault interface {
	Put(ctx context.Context, handle string, secret []byte) error
	Use(ctx context.Context, handle string, consume func(secret []byte) error) error
	Delete(ctx context.Context, handle string) error
	// Status reports whether an item exists for the handle. It never returns
	// the secret.
	Status(ctx context.Context, handle string) (bool, error)
}

// Consent is the enablement acceptance, bound to the provider and the policy
// version. It is not a send authorization. Changes of provider, policy, key,
// recorte or model invalidate the corresponding acceptance.
type Consent struct {
	Provider      string    `json:"provider"`
	PolicyVersion string    `json:"policyVersion"`
	AcceptedAt    time.Time `json:"acceptedAt"`
}

// Service is the settings core. It is safe for concurrent use. It loads nothing
// from the vault at startup: a disabled AI never reads credentials.
type Service struct {
	mu            sync.Mutex
	vault         Vault // nil means unavailable
	now           func() time.Time
	enabled       bool
	consent       Consent
	memoryConsent bool
	memory        *MemoryVault
	handles       map[string]string          // provider -> random handle
	states        map[string]CredentialState // provider -> visible state
}

// NewService creates the settings core. A nil vault means the native vault is
// unavailable; credentials then require explicit memory-only consent or AI
// stays off. Nothing is read from the vault at construction.
func NewService(vault Vault, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{
		vault:   vault,
		now:     now,
		handles: make(map[string]string),
		states:  make(map[string]CredentialState),
	}
}

// Enable records the enablement acceptance. It requires explicit acceptance of
// the BETA dialog; Cancel/Escape keeps AI off. Acceptance is bound to the
// provider and policy version and is NOT a send authorization. Switching the
// provider replaces the consent and never transfers a key.
func (service *Service) Enable(provider, policyVersion string, accepted bool) error {
	if provider == "" || policyVersion == "" {
		return fmt.Errorf("aisettings: provider and policy version are required")
	}
	if !accepted {
		return ErrAcceptanceRequired
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	service.enabled = true
	service.consent = Consent{Provider: provider, PolicyVersion: policyVersion, AcceptedAt: service.now().UTC()}
	return nil
}

// Disable immediately cancels AI: it clears the consent and every volatile
// session secret without depending on Save. Vault items may survive until
// Remove Credentials, but they are never loaded at startup while disabled.
func (service *Service) Disable() {
	service.mu.Lock()
	defer service.mu.Unlock()
	service.enabled = false
	service.consent = Consent{}
	service.memoryConsent = false
	service.memory = nil
	for provider := range service.states {
		if service.states[provider] == SessionOnly {
			service.states[provider] = Unavailable
		}
	}
}

// Enabled reports whether AI is enabled with a valid consent.
func (service *Service) Enabled() bool {
	service.mu.Lock()
	defer service.mu.Unlock()
	return service.enabled
}

// CurrentConsent returns the enablement consent, if any.
func (service *Service) CurrentConsent() (Consent, bool) {
	service.mu.Lock()
	defer service.mu.Unlock()
	if !service.enabled {
		return Consent{}, false
	}
	return service.consent, true
}

// ConsentMemoryOnly records explicit consent to keep credentials in process
// memory when the native vault is unavailable. Without it, AI stays off.
func (service *Service) ConsentMemoryOnly(accepted bool) {
	service.mu.Lock()
	defer service.mu.Unlock()
	service.memoryConsent = accepted
	if !accepted {
		service.memory = nil
		for provider := range service.states {
			if service.states[provider] == SessionOnly {
				service.states[provider] = Unavailable
			}
		}
	}
}

// StoreCredential stores a credential for the consented provider. With a vault
// it becomes Configured; with a consented memory fallback it becomes
// SessionOnly; otherwise nothing is stored and AI stays off. The secret is
// handed to the vault and never retained, returned or logged by the service.
func (service *Service) StoreCredential(ctx context.Context, provider string, secret []byte) (CredentialState, error) {
	service.mu.Lock()
	defer service.mu.Unlock()
	if !service.enabled || service.consent.Provider != provider {
		return Unavailable, ErrNotEnabled
	}
	if len(secret) == 0 {
		return Unavailable, fmt.Errorf("aisettings: empty credential")
	}
	handle, ok := service.handles[provider]
	if !ok {
		var err error
		handle, err = newHandle()
		if err != nil {
			return Unavailable, err
		}
		service.handles[provider] = handle
	}
	if service.vault != nil {
		if err := service.vault.Put(ctx, handle, secret); err != nil {
			return Unavailable, fmt.Errorf("aisettings: vault put: %w", err)
		}
		service.states[provider] = Configured
		return Configured, nil
	}
	if service.memoryConsent {
		if service.memory == nil {
			service.memory = NewMemoryVault()
		}
		if err := service.memory.Put(ctx, handle, secret); err != nil {
			return Unavailable, err
		}
		service.states[provider] = SessionOnly
		return SessionOnly, nil
	}
	return Unavailable, ErrVaultUnavailable
}

// CredentialStatus returns the visible credential state for a provider. It
// never reveals the key or a suffix.
func (service *Service) CredentialStatus(provider string) CredentialState {
	service.mu.Lock()
	defer service.mu.Unlock()
	if state, ok := service.states[provider]; ok {
		return state
	}
	return Unavailable
}

// UseCredential delivers the credential to a confined consumer (the Gateway's
// authentication channel) only while AI is enabled with a valid consent for the
// provider and the credential has not been revoked. The secret is never
// returned to the caller.
func (service *Service) UseCredential(ctx context.Context, provider string, consume func(secret []byte) error) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	if !service.enabled || service.consent.Provider != provider {
		return ErrNotEnabled
	}
	state := service.states[provider]
	handle := service.handles[provider]
	if state == Unavailable || handle == "" {
		return ErrNoCredential
	}
	if state == Configured {
		if service.vault == nil {
			return ErrVaultUnavailable
		}
		return service.vault.Use(ctx, handle, consume)
	}
	if service.memory == nil {
		return ErrNoCredential
	}
	return service.memory.Use(ctx, handle, consume)
}

// RemoveCredentials revokes local use immediately and then deletes the vault
// item. Local revocation stands even if the deletion fails; the returned error
// reports a pending removal so the UI can inform the operator. Provider-side
// revocation is separate and never performed here.
func (service *Service) RemoveCredentials(ctx context.Context, provider string) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	// Revoke local use first, unconditionally.
	state := service.states[provider]
	handle := service.handles[provider]
	service.states[provider] = Unavailable
	if service.memory != nil && handle != "" {
		_ = service.memory.Delete(ctx, handle)
	}
	if state != Configured || service.vault == nil || handle == "" {
		return nil
	}
	if err := service.vault.Delete(ctx, handle); err != nil {
		return fmt.Errorf("aisettings: credential revoked locally, vault removal pending: %w", err)
	}
	delete(service.handles, provider)
	return nil
}

// newHandle generates a random opaque handle per installation/user/provider.
func newHandle() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("aisettings: generate handle: %w", err)
	}
	return "kpai_" + base64.RawURLEncoding.EncodeToString(buf), nil
}

// MemoryVault is the consented in-memory fallback. It holds secrets in RAM only
// for the session; it performs no I/O and never persists. Disable, removal,
// idle and exit discard it.
type MemoryVault struct {
	mu    sync.Mutex
	items map[string][]byte
}

// NewMemoryVault creates an empty in-memory vault.
func NewMemoryVault() *MemoryVault {
	return &MemoryVault{items: make(map[string][]byte)}
}

// Put stores a copy of the secret in RAM.
func (vault *MemoryVault) Put(_ context.Context, handle string, secret []byte) error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	vault.items[handle] = append([]byte(nil), secret...)
	return nil
}

// Use delivers the secret to the confined consumer without returning it.
func (vault *MemoryVault) Use(_ context.Context, handle string, consume func(secret []byte) error) error {
	vault.mu.Lock()
	secret, ok := vault.items[handle]
	vault.mu.Unlock()
	if !ok {
		return ErrNotFound
	}
	return consume(secret)
}

// Delete removes the item from RAM. Deleting a missing item is not an error.
func (vault *MemoryVault) Delete(_ context.Context, handle string) error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	delete(vault.items, handle)
	return nil
}

// Status reports presence without revealing the secret.
func (vault *MemoryVault) Status(_ context.Context, handle string) (bool, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	_, ok := vault.items[handle]
	return ok, nil
}
