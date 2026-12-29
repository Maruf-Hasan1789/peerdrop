package transport

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/identity"
)

// maxPendingHandshakes bounds how many incoming connections may be in the
// hello exchange at once, so a flood of connections cannot pile up.
const maxPendingHandshakes = 16

type Listener struct {
	// OnIncompatible, if set before Serve, is told about peers that tried
	// to connect with another protocol version.
	OnIncompatible func(*IncompatibleError)

	listener net.Listener
	identity *identity.Identity
}

// NewListener listens on a free port. Connections are encrypted with the key
// of id.
func NewListener(id *identity.Identity) (*Listener, error) {
	listener, err := net.Listen("tcp", ":0")

	if err != nil {
		return nil, err
	}

	return &Listener{listener: listener, identity: id}, nil
}

// Serve accepts connections until the listener is closed. Each connection
// does its hello exchange on its own goroutine, so a slow or silent client
// never delays others; handle is called with every connection that
// completes the exchange. self is asked each time, so a new name is used at
// once.
func (listener *Listener) Serve(ctx context.Context, self func() discovery.Peer, handle func(Connection)) {
	pending := make(chan struct{}, maxPendingHandshakes)
	backoff := 100 * time.Millisecond

	for {
		raw, err := listener.listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
				return
			}
			slog.Warn("accept failed, retrying", "in", backoff, "err", err)
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return
			}
			if backoff *= 2; backoff > time.Second {
				backoff = time.Second
			}
			continue
		}
		backoff = 100 * time.Millisecond

		select {
		case pending <- struct{}{}:
		default:
			slog.Warn("too many connections waiting for hello, dropping one", "from", raw.RemoteAddr())
			_ = raw.Close()
			continue
		}

		go func() {
			selfPeer := self()
			conn, err := acceptHandshake(ctx, raw, listener.identity, &selfPeer)
			<-pending
			if err != nil {
				slog.Warn("hello failed", "from", raw.RemoteAddr(), "err", err)
				var incompatible *IncompatibleError
				if listener.OnIncompatible != nil && errors.As(err, &incompatible) {
					listener.OnIncompatible(incompatible)
				}
				return
			}
			handle(conn)
		}()
	}
}

// acceptHandshake encrypts raw and runs the inbound hello exchange. On failure the
// connection is closed and the hello error is returned.
func acceptHandshake(ctx context.Context, raw net.Conn, id *identity.Identity, selfPeer *discovery.Peer) (Connection, error) {
	setKeepAlive(raw)
	tcpConnection := &tcpConnection{
		conn: raw,
		role: inbound,
	}

	if err := handshake(ctx, tcpConnection, id, selfPeer, ""); err != nil {
		_ = raw.Close()
		return nil, err
	}

	return tcpConnection, nil
}

// Close stops the listener; Serve then returns.
func (listener *Listener) Close() error {
	return listener.listener.Close()
}

func (listener *Listener) GetPort() int {
	if listener.listener == nil {
		return -1
	}

	return listener.listener.Addr().(*net.TCPAddr).Port
}
