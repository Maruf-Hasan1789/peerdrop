// Package identity gives this device a permanent key. The device ID is
// derived from it, so only the device that has the key can use the ID.
package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
)

const (
	pemType = "PRIVATE KEY"
	// idBytes is how much of the hash the ID keeps. Finding another key with
	// the same ID takes about 2^128 attempts.
	idBytes = 16
)

// Identity is the permanent key of this device.
type Identity struct {
	key ed25519.PrivateKey
}

// New creates an identity that is not saved anywhere.
func New() (*Identity, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("cannot create the device key: %w", err)
	}
	return &Identity{key: key}, nil
}

// Load reads the identity saved at path, or creates it there. Others know
// this device by its key, so it is only replaced if the file makes no sense,
// and then the old file is kept.
func Load(path string) (*Identity, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		key, err := parse(data)
		if err == nil {
			// The key must stay private, even if the file was copied around.
			if err := os.Chmod(path, 0600); err != nil {
				slog.Warn("cannot restrict access to the device key", "err", err)
			}
			return &Identity{key: key}, nil
		}
		slog.Error("the device key is unreadable, creating a new one", "err", err)
		if err := os.Rename(path, path+".corrupt"); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("cannot read the device key: %w", err)
	}

	id, err := New()
	if err != nil {
		return nil, err
	}
	if err := id.save(path); err != nil {
		return nil, fmt.Errorf("cannot save the device key: %w", err)
	}
	return id, nil
}

func parse(data []byte) (ed25519.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil || block.Type != pemType {
		return nil, errors.New("not a PEM private key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("unexpected key type %T", parsed)
	}
	return key, nil
}

// save writes the key in one step, so a crash cannot leave half of it.
func (i *Identity) save(path string) error {
	der, err := x509.MarshalPKCS8PrivateKey(i.key)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "device_key-*.tmp") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // fails after the rename, as it should
	_, err = tmp.Write(pem.EncodeToMemory(&pem.Block{Type: pemType, Bytes: der}))
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ID identifies this device to others.
func (i *Identity) ID() string {
	return IDOf(i.key.Public().(ed25519.PublicKey))
}

// IDOf returns the ID of the device that has the given public key.
func IDOf(key ed25519.PublicKey) string {
	h := sha256.Sum256(key)
	return hex.EncodeToString(h[:idBytes])
}

// ValidID reports whether id looks like one from IDOf.
func ValidID(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == idBytes && hex.EncodeToString(b) == id
}
