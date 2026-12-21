package secretservice

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/fvmoraes/kubepeep/internal/services/aisettings"
	"github.com/godbus/dbus/v5"
)

// fakeBus simulates the Secret Service on the session bus entirely offline. It
// performs the real DH key exchange (reusing the adapter's crypto helpers) so
// the protected-session round trip is exercised without a desktop or a bus.
type fakeBus struct {
	mu             sync.Mutex
	locked         bool
	noService      bool
	promptOnCreate bool
	badPublic      bool
	items          map[dbus.ObjectPath]map[string]string // path -> attributes
	secrets        map[dbus.ObjectPath][]byte            // path -> plaintext
	sessions       map[dbus.ObjectPath]*dhSession
	calls          []string
	wireSecrets    [][]byte
	wireAttrs      []map[string]string
	wireLabels     []string
	nextID         int
}

func newFakeBus() *fakeBus {
	return &fakeBus{
		items:    make(map[dbus.ObjectPath]map[string]string),
		secrets:  make(map[dbus.ObjectPath][]byte),
		sessions: make(map[dbus.ObjectPath]*dhSession),
	}
}

func (bus *fakeBus) Object(dest string, path dbus.ObjectPath) busObject {
	return &fakeObject{bus: bus, path: path}
}

type fakeObject struct {
	bus  *fakeBus
	path dbus.ObjectPath
}

func (object *fakeObject) Call(method string, _ dbus.Flags, args ...interface{}) *dbus.Call {
	bus := object.bus
	bus.mu.Lock()
	defer bus.mu.Unlock()
	bus.calls = append(bus.calls, method)
	switch method {
	case "org.freedesktop.Secret.Service.OpenSession":
		if bus.noService {
			return &dbus.Call{Err: errors.New("org.freedesktop.secrets was not provided")}
		}
		serverPrivate, serverPublic, err := newClientDH()
		if err != nil {
			return &dbus.Call{Err: err}
		}
		clientPublic := args[1].(dbus.Variant).Value().([]byte)
		session, err := deriveSession(serverPrivate, clientPublic)
		if err != nil {
			return &dbus.Call{Err: err}
		}
		bus.nextID++
		sessionPath := dbus.ObjectPath("/org/freedesktop/secrets/session/fake" + itoa(bus.nextID))
		bus.sessions[sessionPath] = session
		if bus.badPublic {
			serverPublic = []byte{1} // invalid small-subgroup value
		}
		return &dbus.Call{Body: []interface{}{dbus.MakeVariant(serverPublic), sessionPath}}
	case "org.freedesktop.DBus.Properties.Get":
		if object.path != defaultCollection {
			return &dbus.Call{Err: errors.New("unknown collection")}
		}
		return &dbus.Call{Body: []interface{}{dbus.MakeVariant(bus.locked)}}
	case "org.freedesktop.Secret.Collection.SearchItems":
		want := args[0].(map[string]string)
		var paths []dbus.ObjectPath
		for path, attrs := range bus.items {
			match := true
			for key, value := range want {
				if attrs[key] != value {
					match = false
					break
				}
			}
			if match {
				paths = append(paths, path)
			}
		}
		return &dbus.Call{Body: []interface{}{paths}}
	case "org.freedesktop.Secret.Collection.CreateItem":
		properties := args[0].(map[string]dbus.Variant)
		payload := args[1].(secretPayload)
		bus.wireSecrets = append(bus.wireSecrets, payload.Value)
		attrs := properties["org.freedesktop.Secret.Item.Attributes"].Value().(map[string]string)
		bus.wireAttrs = append(bus.wireAttrs, attrs)
		bus.wireLabels = append(bus.wireLabels, properties["org.freedesktop.Secret.Item.Label"].Value().(string))
		bus.nextID++
		itemPath := dbus.ObjectPath("/org/freedesktop/secrets/collection/fake/item" + itoa(bus.nextID))
		if bus.promptOnCreate {
			return &dbus.Call{Body: []interface{}{itemPath, dbus.ObjectPath("/org/freedesktop/secrets/prompt/fake")}}
		}
		session := bus.sessions[payload.Session]
		plaintext, err := session.decrypt(payload.Parameters, payload.Value)
		if err != nil {
			return &dbus.Call{Err: err}
		}
		bus.items[itemPath] = attrs
		bus.secrets[itemPath] = plaintext
		return &dbus.Call{Body: []interface{}{itemPath, noPrompt}}
	case "org.freedesktop.Secret.Item.GetSecret":
		sessionPath := args[0].(dbus.ObjectPath)
		session := bus.sessions[sessionPath]
		iv, ciphertext, err := session.encrypt(bus.secrets[object.path])
		if err != nil {
			return &dbus.Call{Err: err}
		}
		return &dbus.Call{Body: []interface{}{secretPayload{Session: sessionPath, Parameters: iv, Value: ciphertext, ContentType: "text/plain; charset=utf8"}}}
	case "org.freedesktop.Secret.Item.SetSecret":
		payload := args[0].(secretPayload)
		session := bus.sessions[payload.Session]
		plaintext, err := session.decrypt(payload.Parameters, payload.Value)
		if err != nil {
			return &dbus.Call{Err: err}
		}
		bus.secrets[object.path] = plaintext
		bus.wireSecrets = append(bus.wireSecrets, payload.Value)
		return &dbus.Call{}
	case "org.freedesktop.Secret.Item.Delete":
		delete(bus.items, object.path)
		delete(bus.secrets, object.path)
		return &dbus.Call{Body: []interface{}{noPrompt}}
	case "org.freedesktop.Secret.Service.Unlock", "org.freedesktop.Secret.Prompt.Prompt":
		return &dbus.Call{Err: errors.New("silent unlock/prompt is forbidden")}
	default:
		return &dbus.Call{Err: errors.New("unexpected method: " + method)}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func TestPutUseRoundTripIsEncryptedOnTheWire(t *testing.T) {
	t.Parallel()
	bus := newFakeBus()
	vault := NewWithBus(bus)
	secret := []byte("sk-canary-secret")
	if err := vault.Put(context.Background(), "handle-1", secret); err != nil {
		t.Fatal(err)
	}
	var consumed []byte
	if err := vault.Use(context.Background(), "handle-1", func(value []byte) error {
		consumed = append([]byte(nil), value...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if string(consumed) != string(secret) {
		t.Fatalf("round trip must deliver the secret: %q", consumed)
	}
	if len(bus.wireSecrets) != 1 || string(bus.wireSecrets[0]) == string(secret) {
		t.Fatal("the secret must travel encrypted under the protected session, never in plaintext")
	}
}

func TestAttributesAndLabelCarryNoPrivateData(t *testing.T) {
	t.Parallel()
	bus := newFakeBus()
	vault := NewWithBus(bus)
	if err := vault.Put(context.Background(), "handle-1", []byte("sk-canary-secret")); err != nil {
		t.Fatal(err)
	}
	attrs := bus.wireAttrs[0]
	if len(attrs) != 2 || attrs["application"] != "kubepeep" || attrs["kubepeep-handle"] != "handle-1" {
		t.Fatalf("attributes must carry only application and the opaque handle: %#v", attrs)
	}
	for key, value := range attrs {
		if strings.Contains(value, "sk-canary") || strings.Contains(key, "provider") {
			t.Fatalf("attribute %q must not carry private data: %q", key, value)
		}
	}
	if strings.Contains(bus.wireLabels[0], "sk-canary") {
		t.Fatalf("label must not carry the secret: %q", bus.wireLabels[0])
	}
}

func TestLockedCollectionNeverUnlocksSilently(t *testing.T) {
	t.Parallel()
	bus := newFakeBus()
	bus.locked = true
	vault := NewWithBus(bus)
	err := vault.Put(context.Background(), "handle-1", []byte("sk-canary-secret"))
	if !errors.Is(err, ErrLocked) {
		t.Fatalf("a locked collection must be ErrLocked: %v", err)
	}
	for _, call := range bus.calls {
		if strings.Contains(call, "Unlock") || strings.Contains(call, "Prompt") {
			t.Fatalf("the adapter must never unlock or prompt silently: %s", call)
		}
	}
}

func TestMissingServiceIsUnavailable(t *testing.T) {
	t.Parallel()
	bus := newFakeBus()
	bus.noService = true
	vault := NewWithBus(bus)
	if err := vault.Put(context.Background(), "handle-1", []byte("sk-canary-secret")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("a missing service must be ErrUnavailable: %v", err)
	}
}

func TestCreatePromptRequiredIsLocked(t *testing.T) {
	t.Parallel()
	bus := newFakeBus()
	bus.promptOnCreate = true
	vault := NewWithBus(bus)
	if err := vault.Put(context.Background(), "handle-1", []byte("sk-canary-secret")); !errors.Is(err, ErrLocked) {
		t.Fatalf("a required prompt must be ErrLocked (never prompted silently): %v", err)
	}
}

func TestInvalidServerPublicIsRejected(t *testing.T) {
	t.Parallel()
	bus := newFakeBus()
	bus.badPublic = true
	vault := NewWithBus(bus)
	if err := vault.Put(context.Background(), "handle-1", []byte("sk-canary-secret")); err == nil {
		t.Fatal("an invalid server public value must be rejected")
	}
}

func TestDeleteRemovesAndMissingIsNotError(t *testing.T) {
	t.Parallel()
	bus := newFakeBus()
	vault := NewWithBus(bus)
	if err := vault.Put(context.Background(), "handle-1", []byte("sk-canary-secret")); err != nil {
		t.Fatal(err)
	}
	if err := vault.Delete(context.Background(), "handle-1"); err != nil {
		t.Fatal(err)
	}
	present, err := vault.Status(context.Background(), "handle-1")
	if err != nil || present {
		t.Fatalf("deleted item must be gone: %v %v", present, err)
	}
	if err := vault.Delete(context.Background(), "handle-1"); err != nil {
		t.Fatalf("deleting a missing item must not error: %v", err)
	}
}

func TestStatusReportsPresenceWithoutRevealingSecret(t *testing.T) {
	t.Parallel()
	bus := newFakeBus()
	vault := NewWithBus(bus)
	present, err := vault.Status(context.Background(), "handle-1")
	if err != nil || present {
		t.Fatalf("missing item must be absent: %v %v", present, err)
	}
	if err := vault.Put(context.Background(), "handle-1", []byte("sk-canary-secret")); err != nil {
		t.Fatal(err)
	}
	present, err = vault.Status(context.Background(), "handle-1")
	if err != nil || !present {
		t.Fatalf("stored item must be present: %v %v", present, err)
	}
}

func TestUseMissingHandleIsNotFound(t *testing.T) {
	t.Parallel()
	vault := NewWithBus(newFakeBus())
	err := vault.Use(context.Background(), "missing", func([]byte) error { return nil })
	if !errors.Is(err, aisettings.ErrNotFound) {
		t.Fatalf("a missing handle must be ErrNotFound: %v", err)
	}
}

func TestPutReplacesExistingItem(t *testing.T) {
	t.Parallel()
	bus := newFakeBus()
	vault := NewWithBus(bus)
	if err := vault.Put(context.Background(), "handle-1", []byte("sk-old-canary")); err != nil {
		t.Fatal(err)
	}
	if err := vault.Put(context.Background(), "handle-1", []byte("sk-new-canary")); err != nil {
		t.Fatal(err)
	}
	if len(bus.items) != 1 {
		t.Fatalf("replace must keep a single item: %d", len(bus.items))
	}
	var consumed []byte
	if err := vault.Use(context.Background(), "handle-1", func(value []byte) error {
		consumed = append([]byte(nil), value...)
		return nil
	}); err != nil || string(consumed) != "sk-new-canary" {
		t.Fatalf("replace must deliver the new secret: %q %v", consumed, err)
	}
}

func TestErrorsNeverCarrySecretMaterial(t *testing.T) {
	t.Parallel()
	bus := newFakeBus()
	bus.locked = true
	vault := NewWithBus(bus)
	err := vault.Put(context.Background(), "handle-1", []byte("sk-canary-secret"))
	if err == nil || strings.Contains(err.Error(), "sk-canary") {
		t.Fatalf("errors must never carry the secret: %v", err)
	}
}
