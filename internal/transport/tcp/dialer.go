package transport

import (
	"context"
	"errors"
	"net"
	"strconv"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/labstack/gommon/log"
)

// ErrNoAddress is returned when a peer has no address to dial.
var ErrNoAddress = errors.New("peer has no address")

type Dialer struct{}

func (dialer *Dialer) Dial(ctx context.Context, peer discovery.Peer, selfPeer *discovery.Peer) (Connection, error) {
	if len(peer.Addresses) == 0 {
		return nil, ErrNoAddress
	}

	// JoinHostPort brackets IPv6 addresses ("[fe80::1]:1234").
	address := net.JoinHostPort(peer.Addresses[0].String(), strconv.Itoa(peer.Port))
	conn, err := net.Dial("tcp", address)

	if err != nil {
		log.Printf("Error occurred while connecting %v\n", err)
		return nil, err
	}

	tcpConnection := &tcpConnection{
		conn: conn,
		peer: peer,
		role: outbound,
	}

	if err := handshake(ctx, tcpConnection, selfPeer); err != nil {
		_ = conn.Close()
		return nil, err
	}

	return tcpConnection, nil
}
