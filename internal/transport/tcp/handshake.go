package transport

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	"google.golang.org/protobuf/proto"
)

func handshake(ctx context.Context, conn *tcpConnection, peer *discovery.Peer) error {
	_ = conn.conn.SetDeadline(time.Now().Add(30 * time.Second))

	defer conn.conn.SetDeadline(time.Time{})

	//send hello
	if conn.role == outbound {
		if err := sendHello(ctx, conn, peer); err != nil {
			return err
		}
	}

	//receive hello
	remoteHello, err := receiveHello(conn)

	if err != nil {
		return err
	}

	if remoteHello.GetVersion() != peer.Version {
		return fmt.Errorf("version mismatch: peer has %q, this device %q", remoteHello.GetVersion(), peer.Version)
	}

	if conn.role == inbound {
		if err := sendHello(ctx, conn, peer); err != nil {
			return err
		}
	}

	remotePeer := discovery.Peer{
		ID:       remoteHello.GetId(),
		Name:     remoteHello.GetName(),
		Port:     int(remoteHello.GetPort()),
		Version:  remoteHello.GetVersion(),
		UserName: remoteHello.GetUserName(),
	}

	conn.peer = remotePeer

	slog.Info("connected", "peer", remotePeer.Name, "peerId", remotePeer.ID)

	return nil
}

func sendHello(ctx context.Context, conn Connection, peer *discovery.Peer) error {
	hello := &pb.Hello{
		Id:       peer.ID,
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
