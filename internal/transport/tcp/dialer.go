package transport

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/identity"
)

const (
	// dialTimeout bounds the attempt on each address.
	dialTimeout = 5 * time.Second
	// dialStagger is the head start each address gets over the next.
	dialStagger = 250 * time.Millisecond
)

// ErrNoAddress is returned when a peer has no address to dial.
var ErrNoAddress = errors.New("peer has no address")

// Dialer connects to other devices as the one with the given identity.
type Dialer struct {
	Identity *identity.Identity
	// Pairing opens connections for pairing instead of files.
	Pairing bool
}

// Dial connects to the peer on whichever of its addresses answers first.
// Devices often announce addresses that cannot be reached, such as those of
// virtual machines. The connection is encrypted, and it fails with
// ErrWrongDevice if the device that answers does not have the key of peer.ID.
func (dialer *Dialer) Dial(ctx context.Context, peer discovery.Peer, selfPeer *discovery.Peer) (Connection, error) {
	conn, err := dialAny(ctx, peer.Addresses, peer.Port)
	if err != nil {
		return nil, err
	}
	return dialer.Connect(ctx, conn, *selfPeer, peer.ID)
}

// Connect encrypts a connection this device opened to peerID and does the
// hello exchange. It closes the connection if that fails.
func (dialer *Dialer) Connect(ctx context.Context, conn net.Conn, self discovery.Peer, peerID string) (Connection, error) {
	if peerID == "" {
		_ = conn.Close()
		return nil, ErrWrongDevice // never connect to just anyone
	}
	setKeepAlive(conn)
	tcpConnection := &tcpConnection{conn: conn, role: outbound, pairing: dialer.Pairing}
	if err := handshake(ctx, tcpConnection, dialer.Identity, &self, peerID); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return tcpConnection, nil
}

func dialAny(ctx context.Context, addresses []net.IP, port int) (net.Conn, error) {
	if len(addresses) == 0 {
		return nil, ErrNoAddress
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // abandons the slower attempts

	type result struct {
		conn net.Conn
		err  error
	}
	results := make(chan result, len(addresses))
	for i, ip := range addresses {
		go func() {
			select {
			case <-time.After(time.Duration(i) * dialStagger):
			case <-ctx.Done():
				results <- result{err: ctx.Err()}
				return
			}
			// JoinHostPort brackets IPv6 addresses ("[fd00::1]:1234").
			address := net.JoinHostPort(ip.String(), strconv.Itoa(port))
			conn, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "tcp", address)
			results <- result{conn, err}
		}()
	}

	var errs []error
	for n := 1; n <= len(addresses); n++ {
		r := <-results
		if r.err != nil {
			errs = append(errs, r.err)
			continue
		}
		// Close any other connection that still gets through.
		go func() {
			for ; n < len(addresses); n++ {
				if late := <-results; late.conn != nil {
					_ = late.conn.Close()
				}
			}
		}()
		return r.conn, nil
	}
	return nil, fmt.Errorf("no address of the device answers: %w", errors.Join(errs...))
}

// setKeepAlive makes the system probe an idle connection, so a device that
// vanished (lid closed, Wi-Fi lost) is noticed in about 35 seconds.
func setKeepAlive(conn net.Conn) {
	tcp, ok := conn.(*net.TCPConn)
	if !ok {
		return
	}
	err := tcp.SetKeepAliveConfig(net.KeepAliveConfig{
		Enable:   true,
		Idle:     15 * time.Second,
		Interval: 5 * time.Second,
		Count:    4,
	})
	if err != nil {
		slog.Debug("cannot configure keepalive", "err", err)
	}
}
