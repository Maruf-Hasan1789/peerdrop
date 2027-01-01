package session

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	tcp "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
	"google.golang.org/protobuf/proto"
)

// testEvents calls the function fields that are set.
type testEvents struct {
	NopEvents
	disconnected func(*PeerSession)
	offered      func()
}

func (e *testEvents) Disconnected(s *PeerSession) {
	if e.disconnected != nil {
		e.disconnected(s)
	}
}

func (e *testEvents) FilesOffered(*PeerSession, string, []*pb.RootEntry, int64) {
	if e.offered != nil {
		e.offered()
	}
}

// pipeSession returns a started session and the raw other end of its
// connection.
func pipeSession(t *testing.T, events *testEvents) (*PeerSession, net.Conn) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	p := NewPeerSession(context.Background(), tcp.NewTCPConnection(a, discovery.Peer{ID: "peer", Name: "peer"}, 0), testConfig(), events)
	return p, b
}

func waitDone(t *testing.T, p *PeerSession, what string) {
	t.Helper()
	select {
	case <-p.Done():
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: session did not finish", what)
	}
}

func TestCloseFromDisconnectCallbackDoesNotHang(t *testing.T) {
	called := make(chan struct{})
	p, other := pipeSession(t, &testEvents{disconnected: func(s *PeerSession) {
		_ = s.Close() // what the app's disconnect handlers do
		close(called)
	}})
	p.Start(t.TempDir())

	other.Close() // the peer goes away

	select {
	case <-called:
	case <-time.After(5 * time.Second):
		t.Fatal("disconnect callback not called")
	}
	waitDone(t, p, "after disconnect")
	if err := p.Stop(); err != nil && err != net.ErrClosed {
		// Stop after the fact must return, not block; its error is irrelevant.
		t.Logf("Stop: %v", err)
	}
}

func TestStopIsSafeTwiceAndDoesNotReportDisconnect(t *testing.T) {
	disconnected := false
	p, _ := pipeSession(t, &testEvents{disconnected: func(*PeerSession) { disconnected = true }})
	p.Start(t.TempDir())

	_ = p.Stop()
	_ = p.Stop()
	waitDone(t, p, "after Stop")
	if disconnected {
		t.Error("a deliberate Stop was reported as a peer disconnect")
	}
}

func TestPermissionReplyForUnknownTransferDoesNotBlock(t *testing.T) {
	p, _ := pipeSession(t, &testEvents{})
	reply := &pb.Message{Id: "nobody-waiting", Payload: &pb.Message_Control{Control: &pb.Control{
		Action: pb.ControlAction_CONTROL_ACTION_HANDSHAKE_ACK,
	}}}

	done := make(chan struct{})
	go func() {
		p.sender.handleControl(reply)
		// A duplicate reply for a real transfer must not block either.
		p.sender.expectAnswer("t1")
		reply.Id = "t1"
		p.sender.handleControl(reply)
		p.sender.handleControl(reply)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("permission reply blocked the read loop")
	}
}

func TestPanicInHandlerEndsOnlyThatSession(t *testing.T) {
	disconnected := make(chan struct{})
	p, other := pipeSession(t, &testEvents{
		disconnected: func(*PeerSession) { close(disconnected) },
		offered:      func() { panic("boom") },
	})
	p.Start(t.TempDir())

	header, _ := proto.Marshal(&pb.Message{
		Type: pb.MessageType_MESSAGE_TYPE_HANDSHAKE, Id: "t1",
		Payload: &pb.Message_Handshake{Handshake: validOffer()},
	})
	go func() { _ = tcp.NewTCPConnection(other, discovery.Peer{}, 1).Send(header, nil) }()

	select {
	case <-disconnected:
	case <-time.After(5 * time.Second):
		t.Fatal("panic was not reported as a disconnect")
	}
	waitDone(t, p, "after panic")
}

func TestSendToPeerReturnsWhenSessionCloses(t *testing.T) {
	p, other := pipeSession(t, &testEvents{})
	p.Start(t.TempDir())

	// Drain whatever the sender writes, but never answer.
	go func() {
		buf := make([]byte, 64<<10)
		for {
			if _, err := other.Read(buf); err != nil {
				return
			}
		}
	}()

	src := filepath.Join(t.TempDir(), "a.txt")
	os.WriteFile(src, []byte("hello"), 0644)

	result := make(chan error, 1)
	go func() { result <- p.SendToPeer("t1", []string{src}) }()

	time.Sleep(100 * time.Millisecond)
	_ = p.Close()

	select {
	case err := <-result:
		if err == nil {
			t.Error("SendToPeer reported success on a closed session")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SendToPeer kept waiting after the session closed")
	}
}

// Older versions never answer if their user does not.
func TestUnansweredOfferTimesOutAndSessionStaysOpen(t *testing.T) {
	src := writeFiles(t, map[string][]byte{"a.txt": []byte("hello")})
	sender, receiver := connectPeers(t, nil)
	sender.sender.answerTimeout = 50 * time.Millisecond
	receiver.silent = true
	start(sender, receiver)
	if err := sender.SendToPeer("t1", []string{filepath.Join(src, "a.txt")}); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("err = %v, want ErrNoAnswer", err)
	}

	receiver.mu.Lock()
	receiver.silent = false
	receiver.mu.Unlock()
	sender.sender.answerTimeout = answerTimeout
	send(t, sender, "t2", src, "a.txt")
	receiver.waitFor("received a.txt")
}
