package transport

import (
	"bytes"
	"net"
	"testing"
	"time"
)

// readConn is a net.Conn that serves fixed bytes and records writes.
type readConn struct {
	net.Conn
	in  *bytes.Reader
	out bytes.Buffer
}

func (c *readConn) Read(b []byte) (int, error)       { return c.in.Read(b) }
func (c *readConn) Write(b []byte) (int, error)      { return c.out.Write(b) }
func (c *readConn) SetWriteDeadline(time.Time) error { return nil }

// FuzzReceive feeds raw bytes to the frame reader. It must never panic, and
// whatever it accepts must be exactly what Send would have written.
func FuzzReceive(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0, 0, 0, 4, 0, 0, 0, 0})
	f.Add([]byte{0, 0, 0, 7, 0, 0, 0, 2, 'h', 'i', '!'})
	f.Add([]byte{0, 0, 0, 5, 0, 0, 0, 2, 'x'})              // header longer than the frame
	f.Add([]byte{0, 0, 0, 3, 0, 0, 0})                      // too short to hold a header length
	f.Add([]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}) // 4 GB
	f.Fuzz(func(t *testing.T, data []byte) {
		header, payload, err := (&tcpConnection{conn: &readConn{in: bytes.NewReader(data)}}).receive(maxHelloBytes)
		if err != nil {
			return
		}
		w := &readConn{}
		if err := (&tcpConnection{conn: w}).Send(header, payload); err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(data, w.out.Bytes()) {
			t.Errorf("read %x as header %x and payload %x", data, header, payload)
		}
	})
}
