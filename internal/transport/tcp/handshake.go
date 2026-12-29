package transport

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/identity"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	"google.golang.org/protobuf/proto"
)

// IncompatibleError means the devices speak different protocol versions.
type IncompatibleError struct {
	Peer        discovery.Peer
	SelfVersion string
}

func (e *IncompatibleError) Error() string {
	return fmt.Sprintf("version mismatch: peer has %q, this device %q", e.Peer.Version, e.SelfVersion)
}

// handshake encrypts conn, exchanges hellos and fills in conn.peer. wantID is
// the device this one means to reach; empty accepts any.
func handshake(ctx context.Context, conn *tcpConnection, id *identity.Identity, self *discovery.Peer, wantID string) error {
	raw := conn.conn
	_ = raw.SetDeadline(time.Now().Add(30 * time.Second))
	defer raw.SetDeadline(time.Time{})

	if conn.role == inbound {
		peeked, encrypted, err := peek(raw)
		if err != nil {
			return err
		}
		if !encrypted {
			return refuseOldVersion(ctx, peeked, self)
		}
		conn.conn = peeked
	}
	secured, peerID, err := secure(ctx, conn.conn, id, conn.role)
	if err != nil {
		return err
	}
	if wantID != "" && peerID != wantID {
		return fmt.Errorf("%w: %s instead of %s", ErrWrongDevice, peerID, wantID)
	}
	conn.conn = secured
	if err := exchangeHello(ctx, conn, self); err != nil {
		return err
	}
	conn.peer.ID = peerID
	slog.Info("connected", "peer", conn.peer.Name, "peerId", peerID)
	return nil
}

// exchangeHello fills in what the peer says about itself. Both sides always
// send theirs, so that each learns the other's version if they do not match.
func exchangeHello(ctx context.Context, conn *tcpConnection, self *discovery.Peer) error {
	if conn.role == outbound {
		if err := sendHello(ctx, conn, self); err != nil {
			return err
		}
	}
	hello, err := receiveHello(conn)
	if err != nil {
		return err
	}
	if conn.role == inbound {
		if err := sendHello(ctx, conn, self); err != nil {
			return err
		}
	}

	conn.peer = discovery.Peer{
		Name:     hello.GetName(),
		Port:     int(hello.GetPort()),
		Version:  hello.GetVersion(),
		UserName: hello.GetUserName(),
	}
	if conn.peer.Version != self.Version {
		return &IncompatibleError{Peer: conn.peer, SelfVersion: self.Version}
	}
	return nil
}

func sendHello(ctx context.Context, conn Connection, peer *discovery.Peer) error {
	hello := &pb.Hello{
		Name:     peer.Name,
		Port:     int32(peer.Port),
		Version:  peer.Version,
		UserName: peer.UserName,
	}

	msg := &pb.Message{
		Payload: &pb.Message_Hello{
			Hello: hello,
		},
	}

	data, err := proto.Marshal(msg)

	if err != nil {
		return err
	}

	return conn.Send(data, nil)
}

func receiveHello(conn *tcpConnection) (*pb.Hello, error) {
	header, _, err := conn.receive(maxHelloBytes)

	if err != nil {
		return nil, err
	}

	msg := &pb.Message{}

	if err = proto.Unmarshal(header, msg); err != nil {
		return nil, err
	}

	hello := msg.GetHello()
	if hello == nil {
		return nil, fmt.Errorf("%w: first message is not a hello", ErrMalformedFrame)
	}

	return hello, nil
}
