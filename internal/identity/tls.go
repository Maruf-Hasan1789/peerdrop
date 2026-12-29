package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"math/big"
	"time"
)

// TLSConfig returns the configuration for both ends of a connection between
// devices. Each proves that it has its key. No authority vouches for the
// keys: check whose key it was with PeerID after the TLS handshake.
func (i *Identity) TLSConfig() (*tls.Config, error) {
	// The certificate only carries the key. It says nothing about the
	// device, and never expires, so a wrong clock does not matter.
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, i.key.Public(), i.key)
	if err != nil {
		return nil, fmt.Errorf("cannot create the device certificate: %w", err)
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: i.key}},
		ClientAuth:   tls.RequireAnyClientCert,
		// Skips only the check for an authority and a host name. TLS still
		// makes the other device prove that it has the key.
		InsecureSkipVerify:     true,
		SessionTicketsDisabled: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			_, err := PeerID(state)
			return err
		},
	}, nil
}

// PeerID returns the proven ID of the device at the other end.
func PeerID(state tls.ConnectionState) (string, error) {
	if len(state.PeerCertificates) == 0 {
		return "", errors.New("the peer did not show a key")
	}
	key, ok := state.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return "", fmt.Errorf("the peer has an unexpected key type %T", state.PeerCertificates[0].PublicKey)
	}
	return IDOf(key), nil
}
