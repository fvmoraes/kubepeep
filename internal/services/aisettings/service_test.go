package aisettings

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeVault records vault operations and can fail Delete to prove local
// revocation stands even when the vault removal fails.
type fakeVault struct {
	mu        sync.Mutex
	items     map[string][]byte
	putCalls  int
	delCalls  int
	delErr    error
	statusErr error
	tamperUse bool // deliver wrong bytes to fail rotation read-back validation
}

func newFakeVault() *fakeVault {
	return &fakeVault{items: make(map[string][]byte)}
}

func (vault *fakeVault) Put(_ context.Context, handle string, secret []byte) error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	vault.putCalls++
	vault.items[handle] = append([]byte(nil), secret...)
	return nil
}

func (vault *fakeVault) Use(_ context.Context, handle string, consume func([]byte) error) error {
	vault.mu.Lock()
	secret, ok := vault.items[handle]
	tamper := vault.tamperUse
	vault.mu.Unlock()
	if !ok {
		return ErrNotFound
	}
	if tamper {
		return consume([]byte("tampered-read-back"))
	}
	return consume(secret)
}

func (vault *fakeVault) Delete(_ context.Context, handle string) error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	vault.delCalls++
	if vault.delErr != nil {
		return vault.delErr
	}
	delete(vault.items, handle)
	return nil
}

func (vault *fakeVault) Status(_ context.Context, handle string) (bool, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if vault.statusErr != nil {
		return false, vault.statusErr
	}
	_, ok := vault.items[handle]
	return ok, nil
}

func fixedNow() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }

func enabledService(t *testing.T, vault Vault) *Service {
	t.Helper()
	service := NewService(vault, fixedNow)
	if err := service.Enable("openai", "policy-1", true); err != nil {
		t.Fatal(err)
	}
	return service
}

func TestEnableRequiresExplicitAcceptance(t *testing.T) {
	t.Parallel()
	service := NewService(newFakeVault(), fixedNow)
	if err := service.Enable("openai", "policy-1", false); !errors.Is(err, ErrAcceptanceRequired) {
		t.Fatalf("enable without acceptance must fail: %v", err)
	}
	if service.Enabled() {
		t.Fatal("Cancel must keep AI off")
	}
	if err := service.Enable("openai", "policy-1", true); err != nil || !service.Enabled() {
		t.Fatalf("explicit acceptance must enable: %v", err)
	}
}

func TestEnableBindsConsentToProviderAndPolicyVersion(t *testing.T) {
	t.Parallel()
	service := enabledService(t, newFakeVault())
	consent, ok := service.CurrentConsent()
	if !ok || consent.Provider != "openai" || consent.PolicyVersion != "policy-1" || !consent.AcceptedAt.Equal(fixedNow()) {
		t.Fatalf("consent must be bound to provider and policy version: %#v ok=%v", consent, ok)
	}
	// Switching provider replaces the consent (never transfers acceptance).
	if err := service.Enable("anthropic", "policy-2", true); err != nil {
		t.Fatal(err)
	}
	consent, _ = service.CurrentConsent()
	if consent.Provider != "anthropic" || consent.PolicyVersion != "policy-2" {
		t.Fatalf("switching provider must replace consent: %#v", consent)
	}
	service.Disable()
	if _, ok := service.CurrentConsent(); ok {
		t.Fatal("disable must clear consent")
	}
}

func TestStoreCredentialConfiguredWithVaultAndUseIsConfined(t *testing.T) {
	t.Parallel()
	vault := newFakeVault()
	service := enabledService(t, vault)
	state, err := service.StoreCredential(context.Background(), "openai", []byte("sk-canary-secret"))
	if err != nil || state != Configured || service.CredentialStatus("openai") != Configured {
		t.Fatalf("vault store must be Configured: %v %v", state, err)
	}
	if vault.putCalls != 1 {
		t.Fatalf("expected one vault Put, got %d", vault.putCalls)
	}
	var consumed []byte
	if err := service.UseCredential(context.Background(), "openai", func(secret []byte) error {
		consumed = append([]byte(nil), secret...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if string(consumed) != "sk-canary-secret" {
		t.Fatalf("Use must deliver the credential to the confined consumer: %q", consumed)
	}
}

func TestVaultUnavailableWithoutMemoryConsentStaysOff(t *testing.T) {
	t.Parallel()
	service := enabledService(t, nil)
	state, err := service.StoreCredential(context.Background(), "openai", []byte("sk-canary-secret"))
	if !errors.Is(err, ErrVaultUnavailable) || state != Unavailable {
		t.Fatalf("without vault and without memory consent AI must stay off: %v %v", state, err)
	}
	if err := service.UseCredential(context.Background(), "openai", func([]byte) error { return nil }); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("nothing may be usable: %v", err)
	}
}

func TestVaultUnavailableWithMemoryConsentIsSessionOnlyAndClearedOnDisable(t *testing.T) {
	t.Parallel()
	service := enabledService(t, nil)
	service.ConsentMemoryOnly(true)
	state, err := service.StoreCredential(context.Background(), "openai", []byte("sk-canary-secret"))
	if err != nil || state != SessionOnly {
		t.Fatalf("consented memory fallback must be SessionOnly: %v %v", state, err)
	}
	if err := service.UseCredential(context.Background(), "openai", func([]byte) error { return nil }); err != nil {
		t.Fatalf("session credential must be usable: %v", err)
	}
	service.Disable()
	if service.CredentialStatus("openai") != Unavailable {
		t.Fatal("disable must clear the session secret immediately")
	}
	if err := service.UseCredential(context.Background(), "openai", func([]byte) error { return nil }); !errors.Is(err, ErrNotEnabled) {
		t.Fatalf("disabled AI must not use credentials: %v", err)
	}
}

func TestRemoveCredentialsRevokesImmediatelyEvenIfDeleteFails(t *testing.T) {
	t.Parallel()
	vault := newFakeVault()
	vault.delErr = errors.New("vault locked")
	service := enabledService(t, vault)
	if _, err := service.StoreCredential(context.Background(), "openai", []byte("sk-canary-secret")); err != nil {
		t.Fatal(err)
	}
	err := service.RemoveCredentials(context.Background(), "openai")
	if err == nil || !strings.Contains(err.Error(), "removal pending") {
		t.Fatalf("a failed deletion must be reported as pending removal: %v", err)
	}
	if service.CredentialStatus("openai") != Unavailable {
		t.Fatal("local revocation must stand even when the vault deletion fails")
	}
	if useErr := service.UseCredential(context.Background(), "openai", func([]byte) error { return nil }); !errors.Is(useErr, ErrNoCredential) {
		t.Fatalf("revoked credential must not be usable: %v", useErr)
	}
}

func TestRemoveCredentialsDeletesVaultItemAndWorksWhileDisabled(t *testing.T) {
	t.Parallel()
	vault := newFakeVault()
	service := enabledService(t, vault)
	if _, err := service.StoreCredential(context.Background(), "openai", []byte("sk-canary-secret")); err != nil {
		t.Fatal(err)
	}
	service.Disable() // Remove Credentials is available even disabled/offline.
	if err := service.RemoveCredentials(context.Background(), "openai"); err != nil {
		t.Fatalf("removal while disabled must succeed: %v", err)
	}
	if vault.delCalls != 1 || len(vault.items) != 0 {
		t.Fatalf("removal must delete the vault item: calls=%d items=%d", vault.delCalls, len(vault.items))
	}
}

func TestSwitchingProviderDoesNotTransferKey(t *testing.T) {
	t.Parallel()
	vault := newFakeVault()
	service := enabledService(t, vault)
	if _, err := service.StoreCredential(context.Background(), "openai", []byte("sk-canary-secret")); err != nil {
		t.Fatal(err)
	}
	if err := service.Enable("anthropic", "policy-1", true); err != nil {
		t.Fatal(err)
	}
	if err := service.UseCredential(context.Background(), "anthropic", func([]byte) error { return nil }); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("switching provider must never transfer the key: %v", err)
	}
	if service.CredentialStatus("anthropic") != Unavailable {
		t.Fatal("the new provider must start without a credential")
	}
}

func TestUseCredentialRequiresEnabledConsentForTheProvider(t *testing.T) {
	t.Parallel()
	vault := newFakeVault()
	service := enabledService(t, vault)
	if _, err := service.StoreCredential(context.Background(), "openai", []byte("sk-canary-secret")); err != nil {
		t.Fatal(err)
	}
	service.Disable()
	// The vault item may survive disable, but it must never be used while off.
	if err := service.UseCredential(context.Background(), "openai", func([]byte) error { return nil }); !errors.Is(err, ErrNotEnabled) {
		t.Fatalf("disabled AI must never use a vault credential: %v", err)
	}
	if len(vault.items) != 1 {
		t.Fatal("disable may preserve the vault item until removal")
	}
}

// TestSecretNeverLeaksInPublicSurface is the credential-leak canary: no error,
// status or consent returned by the service may carry the secret or a suffix.
func TestSecretNeverLeaksInPublicSurface(t *testing.T) {
	t.Parallel()
	const secret = "sk-canary-secret-0123456789"
	vault := newFakeVault()
	service := enabledService(t, vault)
	state, storeErr := service.StoreCredential(context.Background(), "openai", []byte(secret))
	consent, _ := service.CurrentConsent()
	removeErr := service.RemoveCredentials(context.Background(), "openai")
	useErr := service.UseCredential(context.Background(), "openai", func([]byte) error { return nil })
	surface, _ := json.Marshal(struct {
		State   CredentialState `json:"state"`
		Consent Consent         `json:"consent"`
		Errors  []string        `json:"errors"`
	}{state, consent, errorStrings(storeErr, removeErr, useErr)})
	for _, fragment := range []string{secret, "0123456789", "canary-secret"} {
		if strings.Contains(string(surface), fragment) {
			t.Fatalf("public surface leaked secret fragment %q: %s", fragment, surface)
		}
	}
}

func errorStrings(errs ...error) []string {
	var out []string
	for _, err := range errs {
		if err != nil {
			out = append(out, err.Error())
		}
	}
	return out
}

func TestMemoryVaultDeleteMissingIsNotErrorAndStatusHidesSecret(t *testing.T) {
	t.Parallel()
	vault := NewMemoryVault()
	if err := vault.Delete(context.Background(), "missing"); err != nil {
		t.Fatalf("deleting a missing item must not error: %v", err)
	}
	if err := vault.Put(context.Background(), "h", []byte("sk-canary-secret")); err != nil {
		t.Fatal(err)
	}
	present, err := vault.Status(context.Background(), "h")
	if err != nil || !present {
		t.Fatalf("status must report presence: %v %v", present, err)
	}
	if err := vault.Use(context.Background(), "missing", func([]byte) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing handle must be ErrNotFound: %v", err)
	}
}
