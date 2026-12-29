package transport

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"math/big"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"google.golang.org/protobuf/encoding/protowire"
)

func dialRaw(t *testing.T, l *Listener) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", itoa(l.GetPort())))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	return c
}

func mustNotHandle(t *testing.T, got chan Connection) {
	t.Helper()
	select {
	case <-got:
		t.Error("the connection was let in")
	case <-time.After(200 * time.Millisecond):
	}
}

// tap records everything that crosses the network.
type tap struct {
	net.Conn
	mu   sync.Mutex
	seen bytes.Buffer
}

func (c *tap) keep(b []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seen.Write(b)
}
func (c *tap) Write(b []byte) (int, error) { c.keep(b); return c.Conn.Write(b) }
func (c *tap) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.keep(b[:n])
	return n, err
}

func TestNothingReadableOnTheNetwork(t *testing.T) {
	l, self, got, _ := startServer(t)
	wire := &tap{Conn: dialRaw(t, l)}
	conn, err := (&Dialer{Identity: clientKey}).Connect(context.Background(), wire, discovery.Peer{Name: "client", UserName: "Mikasa", Version: "1"}, serverKey.ID())
	if err != nil {
		t.Fatal(err)
	}
	server := <-got
	go func() { _ = server.Send([]byte("secret answer"), nil) }()
	if err := conn.Send([]byte("secret header"), []byte("secret payload")); err != nil {
		t.Fatal(err)
	}
	if h, p, err := server.Receive(); err != nil || string(h) != "secret header" || string(p) != "secret payload" {
		t.Fatalf("received %q %q %v", h, p, err)
	}
	if h, _, err := conn.Receive(); err != nil || string(h) != "secret answer" {
		t.Fatalf("received %q %v", h, err)
	}
	wire.mu.Lock()
	defer wire.mu.Unlock()
	for _, word := range []string{"secret", "Mikasa", self.UserName} {
		if bytes.Contains(wire.seen.Bytes(), []byte(word)) {
			t.Errorf("%q can be read on the network", word)
		}
	}
}

func TestBothSidesLearnTheProvenID(t *testing.T) {
	l, _, got, _ := startServer(t)
	conn, err := dialServer(t, l.GetPort()) // says its ID is "client"
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if id := conn.PeerInfo().ID; id != serverKey.ID() {
		t.Errorf("client sees %q", id)
	}
	server := <-got
	defer server.Close()
	if id := server.PeerInfo().ID; id != clientKey.ID() {
		t.Errorf("server sees %q", id)
	}
}

// Someone announces the ID of another device with their own address.
func TestImpostorIsNotTrusted(t *testing.T) {
	l, _, got, _ := startServer(t)
	victim := newKey()
	for _, id := range []string{victim.ID(), ""} {
		_, err := (&Dialer{Identity: clientKey}).Dial(context.Background(),
			discovery.Peer{ID: id, Port: l.GetPort(), Addresses: []net.IP{net.IPv4(127, 0, 0, 1)}},
			&discovery.Peer{Version: "1"})
		if !errors.Is(err, ErrWrongDevice) {
			t.Errorf("dialing %q: err = %v, want ErrWrongDevice", id, err)
		}
	}
	mustNotHandle(t, got)
}

// Showing someone's certificate is not enough without the key.
func TestStolenCertificateIsUseless(t *testing.T) {
	l, _, got, _ := startServer(t)
	victim, err := newKey().TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	mine, err := clientKey.TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	mine.Certificates[0].Certificate = victim.Certificates[0].Certificate
	c := tls.Client(dialRaw(t, l), mine)
	if err := c.Handshake(); err == nil { // the server answers after this
		if _, err := c.Read(make([]byte, 1)); err == nil {
			t.Error("the server accepted it")
		}
	}
	mustNotHandle(t, got)
}

func TestWeakTLSIsRefused(t *testing.T) {
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, ec.Public(), ec)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*tls.Config){
		"TLS 1.2":         func(c *tls.Config) { c.MinVersion, c.MaxVersion = tls.VersionTLS12, tls.VersionTLS12 },
		"no key":          func(c *tls.Config) { c.Certificates = nil },
		"unexpected type": func(c *tls.Config) { c.Certificates = []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: ec}} },
	} {
		t.Run(name, func(t *testing.T) {
			l, _, got, _ := startServer(t)
			config, err := clientKey.TLSConfig()
			if err != nil {
				t.Fatal(err)
			}
			change(config)
			c := tls.Client(dialRaw(t, l), config)
			if err := c.Handshake(); err == nil {
				if _, err := c.Read(make([]byte, 1)); err == nil {
					t.Error("the server accepted it")
				}
			}
			mustNotHandle(t, got)
		})
	}
}

// A version without encryption is told to update, but never let in, whatever
// version it claims to be.
func TestUnencryptedDevices(t *testing.T) {
	l, err := NewListener(serverKey)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	reported := make(chan *IncompatibleError, 3)
	l.OnIncompatible = func(e *IncompatibleError) { reported <- e }
	got := make(chan Connection, 3)
	go l.Serve(context.Background(),
		func() discovery.Peer { return discovery.Peer{UserName: "Eren", Version: "3"} },
		func(c Connection) { got <- c })

	for _, version := range []string{"1", "3", "4"} {
		c := &tcpConnection{conn: dialRaw(t, l), role: outbound}
		// As older versions sent it, with the ID in field 1.
		hello := protowire.AppendTag(nil, 1, protowire.BytesType)
		hello = protowire.AppendString(hello, "old-id")
		hello = protowire.AppendTag(hello, 4, protowire.BytesType)
		hello = protowire.AppendString(hello, version)
		hello = protowire.AppendTag(hello, 5, protowire.BytesType)
		hello = protowire.AppendString(hello, "Mikasa")
		msg := protowire.AppendTag(nil, 5, protowire.BytesType)
		if err := c.Send(protowire.AppendBytes(msg, hello), nil); err != nil {
			t.Fatal(err)
		}
		answer, err := receiveHello(c)
		if err != nil || answer.GetVersion() != "3" {
			t.Errorf("version %s got the answer %v, %v", version, answer, err)
		}
		if _, _, err := c.Receive(); !errors.Is(err, io.EOF) {
			t.Errorf("version %s: the connection is still open: %v", version, err)
		}
	}
	mustNotHandle(t, got)
	if len(reported) != 1 {
		t.Fatalf("%d reports, want only the old version", len(reported))
	}
	if e := <-reported; e.Peer.Version != "1" || e.Peer.UserName != "Mikasa" {
		t.Errorf("reported %+v", e.Peer)
	}
}

func BenchmarkEncryptedTransfer(b *testing.B) {
	l, err := NewListener(serverKey)
	if err != nil {
		b.Fatal(err)
	}
	defer l.Close()
	go l.Serve(context.Background(), func() discovery.Peer { return discovery.Peer{} }, func(c Connection) {
		for {
			if _, _, err := c.Receive(); err != nil {
				return
			}
		}
	})
	conn, err := (&Dialer{Identity: clientKey}).Dial(context.Background(),
		discovery.Peer{ID: serverKey.ID(), Port: l.GetPort(), Addresses: []net.IP{net.IPv4(127, 0, 0, 1)}}, &discovery.Peer{})
	if err != nil {
		b.Fatal(err)
	}
	defer conn.Close()
	chunk := make([]byte, 512*1024)
	b.SetBytes(int64(len(chunk)))
	for b.Loop() {
		if err := conn.Send([]byte("header"), chunk); err != nil {
			b.Fatal(err)
		}
	}
}

func TestConnectionsKnowWhatTheyAreFor(t *testing.T) {
	l, _, got, _ := startServer(t)
	target := discovery.Peer{ID: serverKey.ID(), Port: l.GetPort(), Addresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	for _, pairing := range []bool{true, false} {
		conn, err := (&Dialer{Identity: clientKey, Pairing: pairing}).Dial(context.Background(), target, &discovery.Peer{Version: "1"})
		if err != nil {
			t.Fatal(err)
		}
		server := <-got
		if conn.ForPairing() != pairing || server.ForPairing() != pairing {
			t.Errorf("pairing %v: client says %v, server %v", pairing, conn.ForPairing(), server.ForPairing())
		}
		conn.Close()
		server.Close()
	}
}

// A device that knows nothing about pairing must not take it for files.
func TestPairingNeedsSupport(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	config, err := serverKey.TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		if c, err := l.Accept(); err == nil {
			_ = tls.Server(c, config).Handshake()
		}
	}()
	_, err = (&Dialer{Identity: clientKey, Pairing: true}).Dial(context.Background(),
		discovery.Peer{ID: serverKey.ID(), Port: l.Addr().(*net.TCPAddr).Port, Addresses: []net.IP{net.IPv4(127, 0, 0, 1)}},
		&discovery.Peer{Version: "1"})
	if !errors.Is(err, ErrCannotPair) {
		t.Errorf("err = %v, want ErrCannotPair", err)
	}
}
