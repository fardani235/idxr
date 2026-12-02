package llm

import (
	"errors"
	"strings"
	"time"

	"github.com/zalando/go-keyring"
)

// KeyEnvVar is the environment variable read when no keyring holds the key.
const KeyEnvVar = "IDXR_API_KEY"

// Keyring identity of the API key.
const (
	KeyringService = "idxr"
	KeyringAccount = "api-key"
)

// ErrNoSecret is returned when the store holds no key.
var ErrNoSecret = errors.New("no API key is stored")

// ErrNoKeyring is returned when the operating system offers no keyring.
var ErrNoKeyring = errors.New("no operating system keyring is available")

// SecretStore keeps the API key outside the configuration file.
type SecretStore interface {
	Get() (string, error)
	Set(key string) error
	Delete() error
}

// OSKeyring stores the key in the operating system keyring: Secret Service
// over D-Bus on Linux, Keychain on macOS, Credential Manager on Windows.
type OSKeyring struct {
	Service string
	Account string
}

// NewOSKeyring returns the store for idxr's key. Empty values select the
// default identity.
func NewOSKeyring(service, account string) OSKeyring {
	if service == "" {
		service = KeyringService
	}
	if account == "" {
		account = KeyringAccount
	}
	return OSKeyring{Service: service, Account: account}
}

// keyringTimeout bounds a keyring call. A keyring daemon that never answers
// must not hang the interface.
const keyringTimeout = 15 * time.Second

func withTimeout[T any](fn func() (T, error)) (T, error) {
	type result struct {
		v   T
		err error
	}
	ch := make(chan result, 1)
	go func() {
		v, err := fn()
		ch <- result{v, err}
	}()
	select {
	case r := <-ch:
		return r.v, r.err
	case <-time.After(keyringTimeout):
		var zero T
		return zero, ErrNoKeyring
	}
}

func mapKeyringErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, keyring.ErrNotFound):
		return ErrNoSecret
	default:
		// The cause (no D-Bus session, no Secret Service, a locked
		// collection) is not something the tool can fix; report it as an
		// absent keyring and fall back to the environment variable.
		return ErrNoKeyring
	}
}

func (k OSKeyring) Get() (string, error) {
	v, err := withTimeout(func() (string, error) { return keyring.Get(k.Service, k.Account) })
	return v, mapKeyringErr(err)
}

func (k OSKeyring) Set(key string) error {
	_, err := withTimeout(func() (struct{}, error) { return struct{}{}, keyring.Set(k.Service, k.Account, key) })
	return mapKeyringErr(err)
}

func (k OSKeyring) Delete() error {
	_, err := withTimeout(func() (struct{}, error) { return struct{}{}, keyring.Delete(k.Service, k.Account) })
	if errors.Is(mapKeyringErr(err), ErrNoSecret) {
		return nil
	}
	return mapKeyringErr(err)
}

// Key sources reported by ResolveKey.
const (
	KeyFromKeyring = "keyring"
	KeyFromEnv     = "environment"
)

// ResolveKey finds the API key: the keyring when it holds one, otherwise the
// environment variable. source says where the key came from and is "" when
// there is none.
func ResolveKey(store SecretStore, getenv func(string) string, envVar string) (key, source string) {
	if store != nil {
		if k, err := store.Get(); err == nil && strings.TrimSpace(k) != "" {
			return strings.TrimSpace(k), KeyFromKeyring
		}
	}
	if envVar == "" {
		envVar = KeyEnvVar
	}
	if getenv != nil {
		if k := strings.TrimSpace(getenv(envVar)); k != "" {
			return k, KeyFromEnv
		}
	}
	return "", ""
}

// MemorySecrets is an in-memory SecretStore for tests. Unavailable makes it
// behave like a machine without a keyring.
type MemorySecrets struct {
	Value       string
	Unavailable bool
}

func (m *MemorySecrets) Get() (string, error) {
	if m.Unavailable {
		return "", ErrNoKeyring
	}
	if m.Value == "" {
		return "", ErrNoSecret
	}
	return m.Value, nil
}

func (m *MemorySecrets) Set(key string) error {
	if m.Unavailable {
		return ErrNoKeyring
	}
	m.Value = key
	return nil
}

func (m *MemorySecrets) Delete() error {
	if m.Unavailable {
		return ErrNoKeyring
	}
	m.Value = ""
	return nil
}
