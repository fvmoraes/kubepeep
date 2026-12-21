package aisettings

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type mutableClock struct {
	mu sync.Mutex
	t  time.Time
}

func newMutableClock() *mutableClock {
	return &mutableClock{t: fixedNow()}
}

func (clock *mutableClock) Now() time.Time {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	return clock.t
}

func (clock *mutableClock) Advance(d time.Duration) {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	clock.t = clock.t.Add(d)
}

func sessionService(t *testing.T, clock *mutableClock) *Service {
	t.Helper()
	service := NewService(nil, clock.Now)
	if err := service.Enable("openai", "policy-1", true); err != nil {
		t.Fatal(err)
	}
	service.ConsentMemoryOnly(true)
	if _, err := service.StoreCredential(context.Background(), "openai", []byte("sk-canary-secret")); err != nil {
		t.Fatal(err)
	}
	return service
}

func TestSessionCredentialExpiresAfterIdleWindow(t *testing.T) {
	t.Parallel()
	clock := newMutableClock()
	service := sessionService(t, clock)
	clock.Advance(IdleTimeout + time.Second)
	service.SweepIdle()
	if service.CredentialStatus("openai") != Unavailable {
		t.Fatal("idle session credential must be eliminated")
	}
	if err := service.UseCredential(context.Background(), "openai", func([]byte) error { return nil }); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("expired session credential must not be usable: %v", err)
	}
}

func TestUseCredentialLazilySweepsExpiredSessionKey(t *testing.T) {
	t.Parallel()
	clock := newMutableClock()
	service := sessionService(t, clock)
	clock.Advance(IdleTimeout + time.Second)
	// No explicit SweepIdle: the access path must expire the key lazily.
	if err := service.UseCredential(context.Background(), "openai", func([]byte) error { return nil }); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("access after idle must refuse the expired key: %v", err)
	}
	if service.CredentialStatus("openai") != Unavailable {
		t.Fatal("lazy sweep must mark the session credential unavailable")
	}
}

func TestActivityResetsTheIdleWindow(t *testing.T) {
	t.Parallel()
	clock := newMutableClock()
	service := sessionService(t, clock)
	clock.Advance(14 * time.Minute)
	if err := service.UseCredential(context.Background(), "openai", func([]byte) error { return nil }); err != nil {
		t.Fatalf("credential within the window must be usable: %v", err)
	}
	// 16 more minutes: 16 > 15 since the last activity, so it expires.
	clock.Advance(16 * time.Minute)
	if err := service.UseCredential(context.Background(), "openai", func([]byte) error { return nil }); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("idle must be measured from the last activity: %v", err)
	}
}

func TestVaultCredentialIsNotVolatileAndSurvivesIdle(t *testing.T) {
	t.Parallel()
	clock := newMutableClock()
	vault := newFakeVault()
	service := NewService(vault, clock.Now)
	if err := service.Enable("openai", "policy-1", true); err != nil {
		t.Fatal(err)
	}
	if _, err := service.StoreCredential(context.Background(), "openai", []byte("sk-canary-secret")); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Hour)
	service.SweepIdle()
	if service.CredentialStatus("openai") != Configured {
		t.Fatal("vault credentials are not volatile and must survive idle")
	}
	if err := service.UseCredential(context.Background(), "openai", func([]byte) error { return nil }); err != nil {
		t.Fatalf("vault credential must remain usable after idle: %v", err)
	}
}

func TestRotationSwapsReferenceAndRemovesOldItem(t *testing.T) {
	t.Parallel()
	vault := newFakeVault()
	service := enabledService(t, vault)
	if _, err := service.StoreCredential(context.Background(), "openai", []byte("sk-old-canary")); err != nil {
		t.Fatal(err)
	}
	if err := service.RotateCredential(context.Background(), "openai", []byte("sk-new-canary")); err != nil {
		t.Fatalf("rotation must succeed: %v", err)
	}
	var consumed []byte
	if err := service.UseCredential(context.Background(), "openai", func(secret []byte) error {
		consumed = append([]byte(nil), secret...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if string(consumed) != "sk-new-canary" {
		t.Fatalf("rotation must deliver the new credential: %q", consumed)
	}
	if len(vault.items) != 1 || vault.delCalls != 1 {
		t.Fatalf("rotation must remove the old item: items=%d delCalls=%d", len(vault.items), vault.delCalls)
	}
	for _, secret := range vault.items {
		if string(secret) == "sk-old-canary" {
			t.Fatal("the old credential must be gone from the vault")
		}
	}
}

func TestRotationValidationFailureKeepsOldCredentialIntact(t *testing.T) {
	t.Parallel()
	vault := newFakeVault()
	service := enabledService(t, vault)
	if _, err := service.StoreCredential(context.Background(), "openai", []byte("sk-old-canary")); err != nil {
		t.Fatal(err)
	}
	vault.tamperUse = true
	err := service.RotateCredential(context.Background(), "openai", []byte("sk-new-canary"))
	if err == nil || !strings.Contains(err.Error(), "validation failed") {
		t.Fatalf("a failed read-back must fail the rotation: %v", err)
	}
	if strings.Contains(err.Error(), "sk-new-canary") || strings.Contains(err.Error(), "sk-old-canary") {
		t.Fatalf("rotation error must never carry secret material: %v", err)
	}
	vault.tamperUse = false
	var consumed []byte
	if err := service.UseCredential(context.Background(), "openai", func(secret []byte) error {
		consumed = append([]byte(nil), secret...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if string(consumed) != "sk-old-canary" {
		t.Fatalf("a failed rotation must leave the old credential intact: %q", consumed)
	}
	if len(vault.items) != 1 {
		t.Fatalf("the failed new item must be cleaned up: items=%d", len(vault.items))
	}
}

func TestRotationOldRemovalFailureReportsPendingAndReconciles(t *testing.T) {
	t.Parallel()
	vault := newFakeVault()
	service := enabledService(t, vault)
	if _, err := service.StoreCredential(context.Background(), "openai", []byte("sk-old-canary")); err != nil {
		t.Fatal(err)
	}
	vault.delErr = errors.New("vault locked")
	err := service.RotateCredential(context.Background(), "openai", []byte("sk-new-canary"))
	if !errors.Is(err, ErrRemovalPending) {
		t.Fatalf("a failed old removal must report pending: %v", err)
	}
	if service.PendingRemovals() != 1 {
		t.Fatalf("expected one pending removal, got %d", service.PendingRemovals())
	}
	// The new credential is active despite the pending old removal.
	var consumed []byte
	if err := service.UseCredential(context.Background(), "openai", func(secret []byte) error {
		consumed = append([]byte(nil), secret...)
		return nil
	}); err != nil || string(consumed) != "sk-new-canary" {
		t.Fatalf("the new credential must be active: %q %v", consumed, err)
	}
	// Reconciliation retries locally, without transmitting, even while disabled.
	service.Disable()
	vault.delErr = nil
	if err := service.ReconcilePendingRemovals(context.Background()); err != nil {
		t.Fatalf("reconciliation must succeed once the vault is writable: %v", err)
	}
	if service.PendingRemovals() != 0 {
		t.Fatal("reconciliation must clear pending removals")
	}
	for _, secret := range vault.items {
		if string(secret) == "sk-old-canary" {
			t.Fatal("reconciliation must delete the old item")
		}
	}
}

func TestRotationRequiresConsentAndExistingCredential(t *testing.T) {
	t.Parallel()
	vault := newFakeVault()
	service := enabledService(t, vault)
	if err := service.RotateCredential(context.Background(), "openai", []byte("sk-new-canary")); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("rotation without an existing credential must fail: %v", err)
	}
	if _, err := service.StoreCredential(context.Background(), "openai", []byte("sk-old-canary")); err != nil {
		t.Fatal(err)
	}
	service.Disable()
	if err := service.RotateCredential(context.Background(), "openai", []byte("sk-new-canary")); !errors.Is(err, ErrNotEnabled) {
		t.Fatalf("rotation while disabled must fail: %v", err)
	}
}

func TestRotationSessionOnlyFallback(t *testing.T) {
	t.Parallel()
	clock := newMutableClock()
	service := sessionService(t, clock)
	if err := service.RotateCredential(context.Background(), "openai", []byte("sk-new-canary")); err != nil {
		t.Fatalf("session rotation must succeed: %v", err)
	}
	var consumed []byte
	if err := service.UseCredential(context.Background(), "openai", func(secret []byte) error {
		consumed = append([]byte(nil), secret...)
		return nil
	}); err != nil || string(consumed) != "sk-new-canary" {
		t.Fatalf("session rotation must deliver the new credential: %q %v", consumed, err)
	}
	if service.CredentialStatus("openai") != SessionOnly || service.PendingRemovals() != 0 {
		t.Fatal("session rotation must stay SessionOnly with no pending removals")
	}
}

func TestResolveVaultProbesAvailabilityWithoutUnlocking(t *testing.T) {
	t.Parallel()
	if ResolveVault(context.Background(), nil) != nil {
		t.Fatal("a nil vault must resolve to nil")
	}
	available := newFakeVault()
	if ResolveVault(context.Background(), available) != available {
		t.Fatal("an available vault must be returned")
	}
	locked := newFakeVault()
	locked.statusErr = errors.New("collection locked")
	if ResolveVault(context.Background(), locked) != nil {
		t.Fatal("an unavailable/locked vault must resolve to nil so memory fallback can be offered")
	}
}

func TestLazyVaultDefersResolutionAndCachesIt(t *testing.T) {
	t.Parallel()
	probeCalls := 0
	vault := newFakeVault()
	lazy := NewLazyVault(func(context.Context) Vault { probeCalls++; return vault })
	service := NewService(lazy, fixedNow)
	if probeCalls != 0 {
		t.Fatal("a disabled AI must perform no vault reads at startup")
	}
	if err := service.Enable("openai", "policy-1", true); err != nil {
		t.Fatal(err)
	}
	state, err := service.StoreCredential(context.Background(), "openai", []byte("sk-canary-secret"))
	if err != nil || state != Configured || probeCalls != 1 {
		t.Fatalf("first store must resolve the vault once: %v %v calls=%d", state, err, probeCalls)
	}
	if _, err := service.StoreCredential(context.Background(), "openai", []byte("sk-canary-secret")); err != nil || probeCalls != 1 {
		t.Fatalf("resolution must be cached: %v calls=%d", err, probeCalls)
	}
}

func TestLazyVaultUnavailableFallsBackToConsentedMemory(t *testing.T) {
	t.Parallel()
	lazy := NewLazyVault(func(context.Context) Vault { return nil })
	service := NewService(lazy, fixedNow)
	if err := service.Enable("openai", "policy-1", true); err != nil {
		t.Fatal(err)
	}
	// Without memory consent, an unavailable vault keeps AI off.
	if _, err := service.StoreCredential(context.Background(), "openai", []byte("sk-canary-secret")); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("unavailable vault without consent must stay off: %v", err)
	}
	// With explicit memory consent, the credential becomes SessionOnly.
	service.ConsentMemoryOnly(true)
	state, err := service.StoreCredential(context.Background(), "openai", []byte("sk-canary-secret"))
	if err != nil || state != SessionOnly {
		t.Fatalf("consented memory fallback must be SessionOnly: %v %v", state, err)
	}
}
