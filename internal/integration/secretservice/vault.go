package secretservice

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/fvmoraes/kubepeep/internal/services/aisettings"
	"github.com/godbus/dbus/v5"
)

// Sentinel errors. None carries secret material.
var (
	// ErrUnavailable means no session bus, Secret Service or secure collection
	// is reachable. The core should offer the consented memory-only fallback.
	ErrUnavailable = errors.New("secretservice: secret service unavailable")
	// ErrLocked means the collection is locked or an operation would require
	// an interactive prompt. The adapter never unlocks or prompts silently.
	ErrLocked = errors.New("secretservice: collection locked or prompt required")
)

const (
	serviceDest         = "org.freedesktop.secrets"
	servicePath         = dbus.ObjectPath("/org/freedesktop/secrets")
	defaultCollection   = dbus.ObjectPath("/org/freedesktop/secrets/aliases/default")
	collectionInterface = "org.freedesktop.Secret.Collection"
	itemInterface       = "org.freedesktop.Secret.Item"
	noPrompt            = dbus.ObjectPath("/")
)

// busObject is the minimal D-Bus object surface the adapter needs. It is
// satisfied by dbus.BusObject and by the offline fake in tests.
type busObject interface {
	Call(method string, flags dbus.Flags, args ...interface{}) *dbus.Call
}

// sessionBus is the minimal session-bus surface. Injectable for offline tests.
type sessionBus interface {
	Object(dest string, path dbus.ObjectPath) busObject
}

// realBus adapts a live dbus.Conn to sessionBus.
type realBus struct{ conn *dbus.Conn }

func (bus realBus) Object(dest string, path dbus.ObjectPath) busObject {
	return bus.conn.Object(dest, path)
}

// secretPayload is the Secret Service Secret struct (oayays).
type secretPayload struct {
	Session     dbus.ObjectPath
	Parameters  []byte
	Value       []byte
	ContentType string
}

// Vault implements aisettings.Vault over the Secret Service. It opens one
// protected DH session lazily and never unlocks collections silently.
type Vault struct {
	mu      sync.Mutex
	bus     sessionBus
	session dbus.ObjectPath
	dh      *dhSession
}

// New connects to the session bus and returns the adapter. A missing bus is
// reported as ErrUnavailable (no desktop required).
func New() (*Vault, error) {
	conn, err := dbus.SessionBus()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return NewWithBus(realBus{conn: conn}), nil
}

// NewWithBus builds the adapter over an injectable bus (offline tests).
func NewWithBus(bus sessionBus) *Vault {
	return &Vault{bus: bus}
}

// ensureSession opens the protected DH session once.
func (vault *Vault) ensureSession() error {
	if vault.dh != nil {
		return nil
	}
	private, public, err := newClientDH()
	if err != nil {
		return err
	}
	object := vault.bus.Object(serviceDest, servicePath)
	call := object.Call("org.freedesktop.Secret.Service.OpenSession", 0, dhAlgorithm, dbus.MakeVariant(public))
	if call.Err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, call.Err)
	}
	var output dbus.Variant
	var sessionPath dbus.ObjectPath
	if err := call.Store(&output, &sessionPath); err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	serverPublic, ok := output.Value().([]byte)
	if !ok {
		return fmt.Errorf("%w: unexpected session output", ErrUnavailable)
	}
	session, err := deriveSession(private, serverPublic)
	if err != nil {
		return err
	}
	vault.session = sessionPath
	vault.dh = session
	return nil
}

// collection returns the default collection object after verifying it is
// unlocked. It never calls Unlock.
func (vault *Vault) collection() (busObject, error) {
	object := vault.bus.Object(serviceDest, defaultCollection)
	call := object.Call("org.freedesktop.DBus.Properties.Get", 0, collectionInterface, "Locked")
	if call.Err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, call.Err)
	}
	var locked dbus.Variant
	if err := call.Store(&locked); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	isLocked, ok := locked.Value().(bool)
	if !ok {
		return nil, fmt.Errorf("%w: unexpected Locked property", ErrUnavailable)
	}
	if isLocked {
		return nil, ErrLocked
	}
	return object, nil
}

// attributes are the search attributes: no private data, no secret, no
// provider identity — only the application and the random opaque handle.
func attributes(handle string) map[string]string {
	return map[string]string{
		"application":     "kubepeep",
		"kubepeep-handle": handle,
	}
}

func (vault *Vault) search(collection busObject, handle string) ([]dbus.ObjectPath, error) {
	call := collection.Call("org.freedesktop.Secret.Collection.SearchItems", 0, attributes(handle))
	if call.Err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, call.Err)
	}
	var paths []dbus.ObjectPath
	if err := call.Store(&paths); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return paths, nil
}

// Put stores the secret encrypted under the protected session. An existing
// item for the handle is replaced.
func (vault *Vault) Put(ctx context.Context, handle string, secret []byte) error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if err := vault.ensureSession(); err != nil {
		return err
	}
	collection, err := vault.collection()
	if err != nil {
		return err
	}
	iv, ciphertext, err := vault.dh.encrypt(secret)
	if err != nil {
		return err
	}
	payload := secretPayload{Session: vault.session, Parameters: iv, Value: ciphertext, ContentType: "text/plain; charset=utf8"}
	paths, err := vault.search(collection, handle)
	if err != nil {
		return err
	}
	if len(paths) > 0 {
		item := vault.bus.Object(serviceDest, paths[0])
		if call := item.Call("org.freedesktop.Secret.Item.SetSecret", 0, payload); call.Err != nil {
			return fmt.Errorf("%w: %v", ErrUnavailable, call.Err)
		}
		return nil
	}
	properties := map[string]dbus.Variant{
		"org.freedesktop.Secret.Item.Label":      dbus.MakeVariant("KubePeep AI credential"),
		"org.freedesktop.Secret.Item.Attributes": dbus.MakeVariant(attributes(handle)),
	}
	var itemPath, prompt dbus.ObjectPath
	call := collection.Call("org.freedesktop.Secret.Collection.CreateItem", 0, properties, payload, true)
	if call.Err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, call.Err)
	}
	if err := call.Store(&itemPath, &prompt); err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if prompt != noPrompt {
		return ErrLocked // never prompt silently
	}
	return nil
}

// Use delivers the decrypted secret to the confined consumer. The secret is
// never returned, logged or placed in attributes.
func (vault *Vault) Use(ctx context.Context, handle string, consume func(secret []byte) error) error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if err := vault.ensureSession(); err != nil {
		return err
	}
	collection, err := vault.collection()
	if err != nil {
		return err
	}
	paths, err := vault.search(collection, handle)
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return aisettings.ErrNotFound
	}
	item := vault.bus.Object(serviceDest, paths[0])
	call := item.Call("org.freedesktop.Secret.Item.GetSecret", 0, vault.session)
	if call.Err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, call.Err)
	}
	var payload secretPayload
	if err := call.Store(&payload); err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	plaintext, err := vault.dh.decrypt(payload.Parameters, payload.Value)
	if err != nil {
		return err
	}
	return consume(plaintext)
}

// Delete removes the item. Deleting a missing item is not an error. A prompt
// requirement is reported as ErrLocked (never prompted silently).
func (vault *Vault) Delete(ctx context.Context, handle string) error {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if err := vault.ensureSession(); err != nil {
		return err
	}
	collection, err := vault.collection()
	if err != nil {
		return err
	}
	paths, err := vault.search(collection, handle)
	if err != nil {
		return err
	}
	for _, path := range paths {
		item := vault.bus.Object(serviceDest, path)
		var prompt dbus.ObjectPath
		call := item.Call("org.freedesktop.Secret.Item.Delete", 0)
		if call.Err != nil {
			return fmt.Errorf("%w: %v", ErrUnavailable, call.Err)
		}
		if err := call.Store(&prompt); err != nil {
			return fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		if prompt != noPrompt {
			return ErrLocked
		}
	}
	return nil
}

// Status reports presence without revealing the secret.
func (vault *Vault) Status(ctx context.Context, handle string) (bool, error) {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	if err := vault.ensureSession(); err != nil {
		return false, err
	}
	collection, err := vault.collection()
	if err != nil {
		return false, err
	}
	paths, err := vault.search(collection, handle)
	if err != nil {
		return false, err
	}
	return len(paths) > 0, nil
}

// Compile-time contract check.
var _ aisettings.Vault = (*Vault)(nil)
