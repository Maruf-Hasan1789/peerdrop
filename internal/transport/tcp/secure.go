package transport

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/identity"
)

// What a connection is for. TLS agrees on it (ALPN) while encrypting.
const (
	protocolTransfer = "peerdrop"
	protocolPairing  = "peerdrop-pairing"
)

var (
	// ErrWrongDevice is returned when another device than the wanted one
	// answers at its address.
	ErrWrongDevice = errors.New("another device answered")

	// ErrCannotPair is returned when the peer has a version without pairing.
	ErrCannotPair = errors.New("the peer does not support pairing")

	errNotEncrypted = errors.New("the peer does not encrypt")
)

// secure encrypts raw and returns the proven ID of the other device. When
// connecting, conn.pairing says what for; when accepting, it is filled in.
func (c *tcpConnection) secure(ctx context.Context, raw net.Conn, id *identity.Identity) (net.Conn, string, error) {
	config, err := id.TLSConfig()
	if err != nil {
		return nil, "", err
	}
	var conn *tls.Conn
	if c.role == inbound {
		config.NextProtos = []string{protocolTransfer, protocolPairing}
		conn = tls.Server(raw, config)
	} else {
		config.NextProtos = []string{protocolTransfer}
		if c.pairing {
			config.NextProtos = []string{protocolPairing}
		}
		conn = tls.Client(raw, config)
	}
	if err := conn.HandshakeContext(ctx); err != nil {
		return nil, "", fmt.Errorf("cannot encrypt the connection: %w", err)
	}
	state := conn.ConnectionState()
	if c.role == inbound {
		c.pairing = state.NegotiatedProtocol == protocolPairing
	} else if c.pairing && state.NegotiatedProtocol != protocolPairing {
		return nil, "", ErrCannotPair
	}
	peerID, err := identity.PeerID(state)
	return conn, peerID, err
}

// peekedConn is a connection whose first byte was already read.
type peekedConn struct {
	net.Conn
	first []byte
}

func (c *peekedConn) Read(b []byte) (int, error) {
	if len(c.first) > 0 && len(b) > 0 {
		n := copy(b, c.first)
		c.first = c.first[n:]
		return n, nil
	}
	return c.Conn.Read(b)
}

// peek looks at the first byte of an incoming connection. Versions before 3
// do not encrypt: they start with the length of their hello, which is small,
// so the first byte is 0. TLS starts with 22.
func peek(raw net.Conn) (conn net.Conn, encrypted bool, err error) {
	first := make([]byte, 1)
	if _, err := io.ReadFull(raw, first); err != nil {
		return nil, false, err
	}
	return &peekedConn{Conn: raw, first: first}, first[0] != 0, nil
}

// refuseOldVersion tells a device without encryption which version this one
// has, so that both users learn that an update is needed. It never lets the
// device in: the result is always an error.
func refuseOldVersion(ctx context.Context, raw net.Conn, self *discovery.Peer) error {
	conn := &tcpConnection{conn: raw, role: inbound}
	err := exchangeHello(ctx, conn, self)
	var incompatible *IncompatibleError
	if errors.As(err, &incompatible) && incompatible.Peer.OlderThan(self.Version) {
		return err
	}
	return errNotEncrypted
}
