package transport

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/labstack/gommon/log"
)

// maxPendingHandshakes bounds how many incoming connections may be in the
// hello exchange at once, so a flood of connections cannot pile up.
const maxPendingHandshakes = 16

type Listener struct {
	listener net.Listener
}

func NewListener() (*Listener, error) {
	listener, err := net.Listen("tcp", ":0")

	if err != nil {
		log.Printf("Couldn't listen to tcp %v\n", err.Error())
		return nil, err
	}

	return &Listener{listener: listener}, nil
}

// Serve accepts connections until the listener is closed. Each connection
// does its hello exchange on its own goroutine, so a slow or silent client
// never delays others; handle is called with every connection that
// completes the exchange.
func (listener *Listener) Serve(ctx context.Context, selfPeer *discovery.Peer, handle func(Connection)) {
	pending := make(chan struct{}, maxPendingHandshakes)
	backoff := 100 * time.Millisecond

	for {
		raw, err := listener.listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
				return
			}
			log.Printf("Accept failed, retrying in %v: %v\n", backoff, err)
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
			log.Printf("Too many connections waiting for hello; dropping %v\n", raw.RemoteAddr())
			_ = raw.Close()
			continue
		}

		go func() {
			conn, err := acceptHandshake(ctx, raw, selfPeer)
			<-pending
			if err != nil {
				log.Printf("Hello from %v failed: %v\n", raw.RemoteAddr(), err)
				return
			}
			handle(conn)
		}()
	}
}

// acceptHandshake runs the inbound hello exchange on raw. On failure the
// connection is closed and the hello error is returned.
func acceptHandshake(ctx context.Context, raw net.Conn, selfPeer *discovery.Peer) (Connection, error) {
	tcpConnection := &tcpConnection{
		conn: raw,
		role: inbound,
	}

	if err := handshake(ctx, tcpConnection, selfPeer); err != nil {
		_ = raw.Close()
		return nil, err
	}

	return NewTCPConnection(raw, tcpConnection.peer, inbound), nil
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
