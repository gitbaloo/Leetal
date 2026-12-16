package ai

import (
	"errors"
	"os"
	"sync"

	"github.com/zalando/go-keyring"
)

const service = "Leetal"

// Keys stores API keys in the operating system's keychain. If there is none,
// keys are kept in memory until the app closes; they are never written to a
// plain file.
type Keys struct {
	mu   sync.Mutex
	temp map[Kind]string
}

// NewKeys returns access to the stored keys.
func NewKeys() *Keys { return &Keys{temp: map[Kind]string{}} }

// Source says where a key came from.
type Source int

const (
	NoKey Source = iota
	FromKeychain
	FromMemory
	FromEnvironment
)

// Get finds the key for a vendor.
func (k *Keys) Get(kind Kind) (string, Source) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if key := k.temp[kind]; key != "" {
		return key, FromMemory
	}
	if key, err := keyring.Get(service, string(kind)); err == nil && key != "" {
		return key, FromKeychain
	}
	if name := VendorOf(kind).EnvKey; name != "" {
		if key := os.Getenv(name); key != "" {
			return key, FromEnvironment
		}
	}
	return "", NoKey
}

// Set saves a key; an empty one is removed. It reports where the key now is.
func (k *Keys) Set(kind Kind, key string) (Source, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if key == "" {
		delete(k.temp, kind)
		if err := keyring.Delete(service, string(kind)); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return NoKey, err
		}
		return NoKey, nil
	}
	if err := keyring.Set(service, string(kind), key); err != nil {
		k.temp[kind] = key
		return FromMemory, nil
	}
	delete(k.temp, kind)
	return FromKeychain, nil
}
