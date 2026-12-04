package transport

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"
)

func pipePair(t *testing.T) (*tcpConnection, net.Conn) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	_ = a.SetDeadline(time.Now().Add(5 * time.Second))
	_ = b.SetDeadline(time.Now().Add(5 * time.Second))
	return &tcpConnection{conn: a}, b
}

// writeRaw writes a frame with the given (possibly bogus) lengths.
func writeRaw(t *testing.T, w net.Conn, total, headerLen uint32, body []byte) {
	t.Helper()
	go func() {
		var prefix [8]byte
		binary.BigEndian.PutUint32(prefix[:4], total)
		binary.BigEndian.PutUint32(prefix[4:], headerLen)
		_, _ = w.Write(append(prefix[:], body...))
	}()
}

func TestRoundTrip(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	sender := &tcpConnection{conn: a}
	receiver := &tcpConnection{conn: b}

	header := []byte("header")
	payload := bytes.Repeat([]byte{7}, 512*1024)
	go func() { _ = sender.Send(header, payload) }()

	h, p, err := receiver.Receive()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(h, header) || !bytes.Equal(p, payload) {
		t.Errorf("frame changed in transit")
	}
}

func TestRejectsOversizedFrameBeforeAllocating(t *testing.T) {
	c, w := pipePair(t)
	writeRaw(t, w, 0xFFFFFFFF, 4, nil) // claims ~4 GB

	_, _, err := c.Receive()
	if !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("err = %v, want ErrFrameTooLarge", err)
	}
}

func TestRejectsHeaderLongerThanFrame(t *testing.T) {
	c, w := pipePair(t)
	// total 10 = 4 (header length) + 6 body bytes, but header claims 100.
	writeRaw(t, w, 10, 100, []byte("abcdef"))

	_, _, err := c.Receive()
	if !errors.Is(err, ErrMalformedFrame) {
		t.Fatalf("err = %v, want ErrMalformedFrame", err)
	}
}

func TestRejectsTooShortFrame(t *testing.T) {
	c, w := pipePair(t)
	go func() { _, _ = w.Write([]byte{0, 0, 0, 2, 0, 0}) }()

	_, _, err := c.Receive()
	if !errors.Is(err, ErrMalformedFrame) {
		t.Fatalf("err = %v, want ErrMalformedFrame", err)
	}
}

func TestHelloHasTighterLimit(t *testing.T) {
	c, w := pipePair(t)
	writeRaw(t, w, maxHelloBytes+1, 4, nil)

	if _, err := receiveHello(c); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("err = %v, want ErrFrameTooLarge", err)
	}
}

func TestSendRefusesOversizedFrame(t *testing.T) {
	c, _ := pipePair(t)
	err := c.Send(nil, make([]byte, maxFrameBytes))
	if !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("err = %v, want ErrFrameTooLarge", err)
	}
}
