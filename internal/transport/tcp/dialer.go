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
)

const (
	// dialTimeout bounds the attempt on each address.
	dialTimeout = 5 * time.Second
	// dialStagger is the head start each address gets over the next.
	dialStagger = 250 * time.Millisecond
)

// ErrNoAddress is returned when a peer has no address to dial.
var ErrNoAddress = errors.New("peer has no address")

type Dialer struct{}

// Dial connects to the peer on whichever of its addresses answers first.
// Devices often announce addresses that cannot be reached, such as those of
// virtual machines.
func (dialer *Dialer) Dial(ctx context.Context, peer discovery.Peer, selfPeer *discovery.Peer) (Connection, error) {
	conn, err := dialAny(ctx, peer.Addresses, peer.Port)
	if err != nil {
		return nil, err
	}
	return Connect(ctx, conn, *selfPeer)
}

// Connect does the hello exchange on a connection this device opened, and
// closes it if that fails.
func Connect(ctx context.Context, conn net.Conn, self discovery.Peer) (Connection, error) {
	setKeepAlive(conn)
	tcpConnection := &tcpConnection{conn: conn, role: outbound}
	if err := handshake(ctx, tcpConnection, &self); err != nil {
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
