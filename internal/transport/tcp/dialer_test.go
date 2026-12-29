package transport

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
)

func TestDialFindsTheAddressThatWorks(t *testing.T) {
	l, _, got, _ := startServer(t)
	target := discovery.Peer{ID: serverKey.ID(), Port: l.GetPort(), Version: "1", Addresses: []net.IP{
		net.ParseIP("192.0.2.1"),   // reserved for documentation: never answers
		net.ParseIP("2001:db8::1"), // likewise
		net.ParseIP("127.0.0.1"),
	}}
	start := time.Now()
	conn, err := (&Dialer{Identity: clientKey}).Dial(context.Background(), target, &discovery.Peer{ID: "client", Version: "1"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("took %v because of the dead addresses", took)
	}
	select {
	case c := <-got:
		c.Close()
	case <-time.After(5 * time.Second):
		t.Fatal("not connected")
	}
}

func TestDialGivesUpWhenNothingAnswers(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close() // nothing listens here now
	_, err = (&Dialer{Identity: clientKey}).Dial(context.Background(),
		discovery.Peer{ID: serverKey.ID(), Port: port, Addresses: []net.IP{net.ParseIP("127.0.0.1")}}, &discovery.Peer{})
	if err == nil {
		t.Fatal("connected to nothing")
	}
}

// A peer that stops reading must not block a sender forever.
func TestSendToStalledPeerFails(t *testing.T) {
	a, b := net.Pipe() // unbuffered: a write waits for a read
	defer b.Close()
	c := &tcpConnection{conn: a, writeTimeout: 50 * time.Millisecond}
	done := make(chan error, 1)
	go func() { done <- c.Send([]byte("x"), make([]byte, 1024)) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("reported success")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting")
	}
	if _, _, err := c.Receive(); err == nil {
		t.Error("the connection is still open")
	}
}
