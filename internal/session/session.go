// Package session runs the transfer protocol on one connection to a peer.
//
// session.go owns the connection and its read loop, sender.go and offer.go
// send files, receiver.go saves them, and validate.go and paths.go check
// everything a peer sends. result.go lists how a transfer can fail. What happens is reported through Events.
package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"runtime/debug"
	"sync"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	transport2 "github.com/Maruf-Hasan1789/peerdrop/internal/transport"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	transport "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
	"google.golang.org/protobuf/proto"
)

// PeerSession is one connection to a peer. Either side can send files on it.
type PeerSession struct {
	ctx    context.Context
	cancel context.CancelFunc
	conn   transport.Connection
	peer   discovery.Peer
	events Events

	sender   *sender
	receiver *receiver

	done      chan struct{}
	closeOnce sync.Once
}

func NewPeerSession(ctx context.Context, conn transport.Connection, config transport2.SessionConfig, events Events) *PeerSession {
	ctx, cancel := context.WithCancel(ctx)
	s := &PeerSession{
		ctx:    ctx,
		cancel: cancel,
		conn:   conn,
		peer:   conn.PeerInfo(),
		events: events,
		done:   make(chan struct{}),
	}
	s.sender = newSender(s, config.ChunkSize)
	s.receiver = newReceiver(s)
	return s
}

// Start begins handling messages. Received files are saved in downloadPath.
func (s *PeerSession) Start(downloadPath string) {
	s.receiver.downloadPath = downloadPath
	go s.readLoop()
}

// Close ends the session without waiting: it cancels the context and
// closes the connection, which makes the read loop return. It is safe to
// call more than once and from any goroutine, including the session's own
// events.
func (s *PeerSession) Close() error {
	var err error
	s.closeOnce.Do(func() {
		s.cancel()
		err = s.conn.Close()
	})
	return err
}

// Stop closes the session and waits for its read loop to finish. Never call
// it from a session event (Disconnected, FilesOffered, ...): those run on
// the read loop, which would then wait for itself. Use Close there.
func (s *PeerSession) Stop() error {
	err := s.Close()
	<-s.done
	return err
}

// Done is closed when the read loop has finished.
func (s *PeerSession) Done() <-chan struct{} {
	return s.done
}

func (s *PeerSession) GetPeerInfo() discovery.Peer {
	return s.peer
}

// Send writes one message to the peer.
func (s *PeerSession) Send(msg *pb.Message, payload []byte) error {
	header, err := proto.Marshal(msg)
	if err != nil {
		return err
	}
	return s.conn.Send(header, payload)
}

// SendToPeer offers files and folders and waits for the peer's answer. The
// accepted ones are then sent in the background; Events reports the result.
// If nobody answers it returns ErrNoAnswer, and the session stays usable.
func (s *PeerSession) SendToPeer(transferId string, paths []string) error {
	return s.sender.offer(transferId, paths)
}

// AllowRoots records which roots of an offer the user accepted. Call it
// before telling the sender, so the first chunk is already allowed. With
// all set, every root of the transfer is accepted.
func (s *PeerSession) AllowRoots(transferId string, all bool, rootIds []string) {
	s.receiver.allow(transferId, all, rootIds)
}

func (s *PeerSession) readLoop() {
	defer close(s.done)
	defer s.receiver.connectionLost() // also when we ended the session
	// A bug in one connection must not take the whole app down: end only
	// this session and report it as a disconnect.
	defer func() {
		if r := recover(); r != nil {
			slog.Error("recovered from panic in session", "peer", s.peer.Name, "panic", r, "stack", string(debug.Stack()))
			_ = s.Close()
			s.disconnected(fmt.Errorf("internal error: %v", r))
		}
	}()

	for s.ctx.Err() == nil {
		header, payload, err := s.conn.Receive()
		if err != nil {
			// A closed context means we ended the session on purpose (Close
			// or Stop); only an unexpected loss is reported as a disconnect.
			if s.ctx.Err() == nil {
				slog.Debug("connection lost", "peer", s.peer.Name, "err", err)
				s.disconnected(err)
			}
			return
		}
		s.handleMessage(header, payload)
	}
}

func (s *PeerSession) handleMessage(header []byte, payload []byte) {
	msg := &pb.Message{}
	if err := proto.Unmarshal(header, msg); err != nil {
		s.events.Error(s, fmt.Errorf("invalid message: %w", err))
		return
	}

	switch msg.GetType() {
	case pb.MessageType_MESSAGE_TYPE_HANDSHAKE:
		s.receiver.handleOffer(msg)
	case pb.MessageType_MESSAGE_TYPE_CHUNK:
		s.receiver.handleChunk(msg, payload)
	case pb.MessageType_MESSAGE_TYPE_DONE:
		s.receiver.handleDone(msg)
	case pb.MessageType_MESSAGE_TYPE_RESULT:
		if !s.sender.handleResult(msg.GetResult()) {
			s.receiver.handleResult(msg)
		}
	case pb.MessageType_MESSAGE_TYPE_CONTROL:
		s.sender.handleControl(msg)
	default:
		s.events.Error(s, fmt.Errorf("unknown message type: %s", msg.GetType()))
	}
}

func (s *PeerSession) disconnected(err error) {
	s.receiver.connectionLost()
	s.events.Disconnected(s)
	if !errors.Is(err, io.EOF) {
		s.events.Error(s, err)
	}
}

// fail reports a fatal problem with the incoming stream and closes the
// connection. The read loop then ends, which cleans up unfinished downloads
// and reports a disconnect.
func (s *PeerSession) fail(err error) {
	slog.Warn("closing connection", "peer", s.peer.Name, "err", err)
	s.events.Error(s, err)
	_ = s.conn.Close()
}

func itemOf(transferId string, root *pb.RootEntry) Item {
	return Item{TransferID: transferId, ID: root.GetId(), Name: root.GetName()}
}
