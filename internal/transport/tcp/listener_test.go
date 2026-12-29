package transport

import (
	"context"
	"errors"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/identity"
)

// Keys of the two devices in these tests.
var serverKey, clientKey = newKey(), newKey()

func newKey() *identity.Identity {
	id, err := identity.New()
	if err != nil {
		panic(err)
	}
	return id
}

func startServer(t *testing.T) (*Listener, *discovery.Peer, chan Connection, chan struct{}) {
	t.Helper()
	l, err := NewListener(serverKey)
	if err != nil {
		t.Fatal(err)
	}
	self := &discovery.Peer{ID: "server", Name: "server", UserName: "Eren", Port: l.GetPort(), Version: "1"}
	got := make(chan Connection, 4)
	stopped := make(chan struct{})
	go func() {
		l.Serve(context.Background(), func() discovery.Peer { return *self }, func(c Connection) {
			if c == nil {
				t.Error("handle called with a nil connection")
			}
			got <- c
		})
		close(stopped)
	}()
	t.Cleanup(func() { l.Close() })
	return l, self, got, stopped
}

func dialServer(t *testing.T, port int) (Connection, error) {
	t.Helper()
	server := discovery.Peer{ID: serverKey.ID(), Addresses: []net.IP{net.ParseIP("127.0.0.1")}, Port: port, Version: "1"}
	client := &discovery.Peer{ID: "client", Name: "client", Version: "1", UserName: "Mikasa"}
	return (&Dialer{Identity: clientKey}).Dial(context.Background(), server, client)
}

func TestSilentClientDoesNotBlockOthers(t *testing.T) {
	l, _, got, _ := startServer(t)

	// A client that connects and never says hello.
	silent, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", itoa(l.GetPort())))
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	time.Sleep(50 * time.Millisecond)

	conn, err := dialServer(t, l.GetPort())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	select {
	case c := <-got:
		if c.PeerInfo().ID != clientKey.ID() {
			t.Errorf("handled peer %q, want client", c.PeerInfo().ID)
		}
		c.Close()
	case <-time.After(5 * time.Second):
		t.Fatal("a silent client blocked a real one")
	}
}

// The display name is what the receiver shows in the request dialog.
func TestHelloCarriesDisplayNames(t *testing.T) {
	l, _, got, _ := startServer(t)
	conn, err := dialServer(t, l.GetPort())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if name := conn.PeerInfo().UserName; name != "Eren" {
		t.Errorf("client sees server as %q, want Eren", name)
	}
	select {
	case c := <-got:
		defer c.Close()
		if name := c.PeerInfo().UserName; name != "Mikasa" {
			t.Errorf("server sees client as %q, want Mikasa", name)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("connection was not handled")
	}
}

func TestFailedHelloIsNotHandled(t *testing.T) {
	l, _, got, _ := startServer(t)

	bad, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", itoa(l.GetPort())))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = bad.Write([]byte{0, 0, 0, 6, 0, 0, 0, 2, 0xff, 0xff}) // not a hello
	bad.Close()
	garbage, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", itoa(l.GetPort())))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = garbage.Write([]byte("GET / HTTP/1.1\r\n\r\n"))
	garbage.Close()

	select {
	case <-got:
		t.Fatal("a failed hello was handed to the app")
	case <-time.After(300 * time.Millisecond):
	}
}

func TestServeStopsWhenClosed(t *testing.T) {
	l, _, _, stopped := startServer(t)
	l.Close()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Serve kept running after Close")
	}
}

func TestDialWithoutAddress(t *testing.T) {
	_, err := (&Dialer{Identity: clientKey}).Dial(context.Background(), discovery.Peer{ID: "x"}, &discovery.Peer{})
	if !errors.Is(err, ErrNoAddress) {
		t.Fatalf("err = %v, want ErrNoAddress", err)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestDifferentVersionsTellBothSides(t *testing.T) {
	l, err := NewListener(serverKey)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	reported := make(chan *IncompatibleError, 1)
	l.OnIncompatible = func(e *IncompatibleError) { reported <- e }
	go l.Serve(context.Background(),
		func() discovery.Peer { return discovery.Peer{ID: "server", UserName: "Eren", Version: "2"} },
		func(Connection) { t.Error("an incompatible peer was let in") })

	_, err = (&Dialer{Identity: clientKey}).Dial(context.Background(),
		discovery.Peer{ID: serverKey.ID(), Port: l.GetPort(), Addresses: []net.IP{net.IPv4(127, 0, 0, 1)}},
		&discovery.Peer{ID: "client", UserName: "Mikasa", Version: "1"})
	var mine *IncompatibleError
	if !errors.As(err, &mine) || mine.Peer.UserName != "Eren" || mine.Peer.Version != "2" {
		t.Errorf("client got %v", err)
	}
	select {
	case e := <-reported:
		if e.Peer.UserName != "Mikasa" || !e.Peer.OlderThan(e.SelfVersion) {
			t.Errorf("server got %+v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server was not told")
	}
}
