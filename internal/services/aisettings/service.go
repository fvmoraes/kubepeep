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
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"
	"time"
)

// IdleTimeout is the proposed in-memory inactivity window. Volatile session
// keys are eliminated after this much idle time. Expiry is lazy (checked on
// access and via SweepIdle) so a disabled AI runs no timers, workers or
// recurring cost.
const IdleTimeout = 15 * time.Minute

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
	// ErrRemovalPending reports that a rotation or removal succeeded locally
	// but an old vault item could not be deleted yet. It never carries secret
	// material; reconciliation retries the deletion without transmitting.
	ErrRemovalPending = errors.New("aisettings: old credential removal pending")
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
	lastActivity  time.Time                  // last volatile-credential activity
	pending       []string                   // old handles awaiting removal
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

// sweepIdleLocked eliminates volatile session keys after the inactivity window.
// Vault items are not volatile and survive; only the in-memory fallback is
// discarded. Caller must hold the mutex.
func (service *Service) sweepIdleLocked(now time.Time) {
	if service.memory == nil || service.lastActivity.IsZero() {
		return
	}
	if now.Sub(service.lastActivity) <= IdleTimeout {
		return
	}
	service.memory = nil
	service.lastActivity = time.Time{}
	for provider := range service.states {
		if service.states[provider] == SessionOnly {
			service.states[provider] = Unavailable
		}
	}
}

// SweepIdle eliminates volatile session keys if the inactivity window has
// elapsed. It is lazy: no timers run while AI is off. The application may call
// it on focus/heartbeat; access paths also sweep before use.
func (service *Service) SweepIdle() {
	service.mu.Lock()
	defer service.mu.Unlock()
	service.sweepIdleLocked(service.now())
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
		err := service.vault.Put(ctx, handle, secret)
		if err == nil {
			service.states[provider] = Configured
			return Configured, nil
		}
		// An unavailable vault falls back to consented memory; any other vault
		// error is reported without storing.
		if !(errors.Is(err, ErrVaultUnavailable) && service.memoryConsent) {
			return Unavailable, fmt.Errorf("aisettings: vault put: %w", err)
		}
	}
	if service.memoryConsent {
		if service.memory == nil {
			service.memory = NewMemoryVault()
		}
		if err := service.memory.Put(ctx, handle, secret); err != nil {
			return Unavailable, err
		}
		service.states[provider] = SessionOnly
		service.lastActivity = service.now()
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
	service.sweepIdleLocked(service.now())
	state := service.states[provider]
	handle := service.handles[provider]
	if state == Unavailable || handle == "" {
		return ErrNoCredential
	}
	if state == Configured {
		if service.vault == nil {
			return ErrVaultUnavailable
		}
		if err := service.vault.Use(ctx, handle, consume); err != nil {
			return err
		}
		service.lastActivity = service.now()
		return nil
	}
	if service.memory == nil {
		return ErrNoCredential
	}
	if err := service.memory.Use(ctx, handle, consume); err != nil {
		return err
	}
	service.lastActivity = service.now()
	return nil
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

// RotateCredential replaces a credential transactionally: write the new
// protected item, validate the local read-back (constant-time compare, never
// transmitted), swap the reference atomically, then remove the old item. A
// failure before the swap leaves the old credential intact and cleans up the
// new item best-effort. A failure removing the old item keeps the new
// credential active and reports a pending removal for local reconciliation.
func (service *Service) RotateCredential(ctx context.Context, provider string, newSecret []byte) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	if !service.enabled || service.consent.Provider != provider {
		return ErrNotEnabled
	}
	service.sweepIdleLocked(service.now())
	state := service.states[provider]
	oldHandle := service.handles[provider]
	if state == Unavailable || oldHandle == "" {
		return ErrNoCredential
	}
	if len(newSecret) == 0 {
		return fmt.Errorf("aisettings: empty credential")
	}
	var target Vault
	if state == Configured {
		if service.vault == nil {
			return ErrVaultUnavailable
		}
		target = service.vault
	} else {
		if service.memory == nil {
			return ErrNoCredential
		}
		target = service.memory
	}
	newHandle, err := newHandle()
	if err != nil {
		return err
	}
	// 1. Write the new protected item.
	if err := target.Put(ctx, newHandle, newSecret); err != nil {
		return fmt.Errorf("aisettings: rotation put: %w", err)
	}
	// 2. Validate the local read-back without transmitting anything.
	if err := target.Use(ctx, newHandle, func(stored []byte) error {
		if subtle.ConstantTimeCompare(stored, newSecret) != 1 {
			return errors.New("aisettings: rotation read-back mismatch")
		}
		return nil
	}); err != nil {
		_ = target.Delete(ctx, newHandle) // best-effort cleanup; old credential intact
		return fmt.Errorf("aisettings: rotation validation failed: %w", err)
	}
	// 3. Swap the reference atomically (under the mutex).
	service.handles[provider] = newHandle
	if state == SessionOnly {
		service.lastActivity = service.now()
	}
	// 4. Remove the old item; a failure becomes a pending removal.
	if err := target.Delete(ctx, oldHandle); err != nil {
		service.pending = append(service.pending, oldHandle)
		return fmt.Errorf("%w: %v", ErrRemovalPending, err)
	}
	return nil
}

// ReconcilePendingRemovals retries deleting old vault items whose removal
// failed, locally and without transmitting. It reports any removal still
// pending. It works even while AI is disabled.
func (service *Service) ReconcilePendingRemovals(ctx context.Context) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.vault == nil {
		service.pending = nil
		return nil
	}
	var remaining []string
	var firstErr error
	for _, handle := range service.pending {
		if err := service.vault.Delete(ctx, handle); err != nil {
			remaining = append(remaining, handle)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	service.pending = remaining
	if firstErr != nil {
		return fmt.Errorf("%w: %v", ErrRemovalPending, firstErr)
	}
	return nil
}

// PendingRemovals reports how many old vault items still await removal.
func (service *Service) PendingRemovals() int {
	service.mu.Lock()
	defer service.mu.Unlock()
	return len(service.pending)
}

// ResolveVault probes vault availability and returns the vault when usable, or
// nil when it is unavailable or locked so the caller can offer the consented
// memory-only fallback. The probe is a local read-only Status with a random
// handle; it never unlocks, prompts or transmits.
func ResolveVault(ctx context.Context, vault Vault) Vault {
	if vault == nil {
		return nil
	}
	handle, err := newHandle()
	if err != nil {
		return nil
	}
	if _, err := vault.Status(ctx, handle); err != nil {
		return nil
	}
	return vault
}

// LazyVault defers vault resolution to the first credential operation so a
// disabled AI performs no vault reads at startup (zero recurring cost). The
// probe builds the native adapter; ResolveVault then checks availability. When
// unavailable it reports ErrVaultUnavailable so the core can offer the consented
// memory-only fallback. Resolution is cached for the process lifetime.
type LazyVault struct {
	mu       sync.Mutex
	probe    func(ctx context.Context) Vault
	resolved Vault
	done     bool
}

// NewLazyVault wraps a vault probe for deferred resolution.
func NewLazyVault(probe func(ctx context.Context) Vault) *LazyVault {
	return &LazyVault{probe: probe}
}

func (vault *LazyVault) resolve(ctx context.Context) (Vault, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if !vault.done {
		var candidate Vault
		if vault.probe != nil {
			candidate = vault.probe(ctx)
		}
		vault.resolved = ResolveVault(ctx, candidate)
		vault.done = true
	}
	if vault.resolved == nil {
		return nil, ErrVaultUnavailable
	}
	return vault.resolved, nil
}

// Put delegates to the resolved vault.
func (vault *LazyVault) Put(ctx context.Context, handle string, secret []byte) error {
	resolved, err := vault.resolve(ctx)
	if err != nil {
		return err
	}
	return resolved.Put(ctx, handle, secret)
}

// Use delegates to the resolved vault.
func (vault *LazyVault) Use(ctx context.Context, handle string, consume func([]byte) error) error {
	resolved, err := vault.resolve(ctx)
	if err != nil {
		return err
	}
	return resolved.Use(ctx, handle, consume)
}

// Delete delegates to the resolved vault.
func (vault *LazyVault) Delete(ctx context.Context, handle string) error {
	resolved, err := vault.resolve(ctx)
	if err != nil {
		return err
	}
	return resolved.Delete(ctx, handle)
}

// Status delegates to the resolved vault.
func (vault *LazyVault) Status(ctx context.Context, handle string) (bool, error) {
	resolved, err := vault.resolve(ctx)
	if err != nil {
		return false, err
	}
	return resolved.Status(ctx, handle)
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
