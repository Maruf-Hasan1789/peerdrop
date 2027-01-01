package transport

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
)

// Frame limits. A frame is: total length (4 bytes) | header length (4 bytes)
// | header | payload, where total length covers everything after itself.
const (
	// maxHeaderBytes allows the file list of a folder with ~100k files.
	maxHeaderBytes = 16 << 20
	// maxFrameBytes bounds one frame: a header plus a chunk payload.
	maxFrameBytes = 32 << 20
	// maxHelloBytes bounds frames read before the peer has said hello.
	maxHelloBytes = 64 << 10
)

var (
	// ErrFrameTooLarge is returned when a peer announces a frame above the limit.
	ErrFrameTooLarge = errors.New("frame too large")
	// ErrMalformedFrame is returned when a frame's lengths are inconsistent.
	ErrMalformedFrame = errors.New("malformed frame")
)

// writeTimeout is how long one frame may take to send. Keepalive does not
// notice a dead peer while data is waiting to be delivered to it. A chunk is
// half a megabyte, so only a stalled connection gets here.
const writeTimeout = 60 * time.Second

type connRole int

const (
	inbound connRole = iota
	outbound
)

type Connection interface {
	Send([]byte, []byte) error
	Receive() ([]byte, []byte, error)
	Close() error
	PeerInfo() discovery.Peer
	// ForPairing reports whether this connection is for pairing, not files.
	ForPairing() bool
}

type tcpConnection struct {
	conn net.Conn
	peer discovery.Peer
	mu   sync.Mutex
	role connRole

	pairing bool

	writeTimeout time.Duration // 0 means the default
}

func NewTCPConnection(conn net.Conn, peer discovery.Peer, role connRole) Connection {
	return &tcpConnection{conn: conn, peer: peer, role: role}
}

func (conn *tcpConnection) Send(header []byte, payload []byte) error {
	conn.mu.Lock()
	defer conn.mu.Unlock()

	headerLen := len(header)
	payloadLen := len(payload)

	totalLen := 4 + headerLen + payloadLen // headerLength + Header + payloadLength (needed for framing)
	if headerLen > maxHeaderBytes || totalLen > maxFrameBytes {
		return fmt.Errorf("%w: header %d bytes, frame %d bytes", ErrFrameTooLarge, headerLen, totalLen)
	}

	// One write for both, as each write is encrypted and sent separately.
	head := make([]byte, 0, 8+headerLen)
	head = binary.BigEndian.AppendUint32(head, uint32(totalLen))
	head = binary.BigEndian.AppendUint32(head, uint32(headerLen))
	head = append(head, header...)
	buffers := net.Buffers{head}
	if payloadLen > 0 {
		buffers = append(buffers, payload)
	}

	timeout := conn.writeTimeout
	if timeout == 0 {
		timeout = writeTimeout
	}
	_ = conn.conn.SetWriteDeadline(time.Now().Add(timeout))
	if _, err := buffers.WriteTo(conn.conn); err != nil {
		// Part of the frame may be out, so nothing after it would make
		// sense. Closing also ends the read loop.
		_ = conn.conn.Close()
		return err
	}
	return nil
}

func (conn *tcpConnection) Receive() ([]byte, []byte, error) {
	return conn.receive(maxFrameBytes)
}

// receive reads one frame of at most maxTotal bytes. A frame that is too
// large or internally inconsistent returns an error before any large
// allocation; the caller should then close the connection.
func (conn *tcpConnection) receive(maxTotal uint32) ([]byte, []byte, error) {
	var totalLengthBuf [4]byte

	if _, err := io.ReadFull(conn.conn, totalLengthBuf[:]); err != nil {
		return nil, nil, err
	}

	totalLength := binary.BigEndian.Uint32(totalLengthBuf[:])
	if totalLength < 4 {
		return nil, nil, fmt.Errorf("%w: length %d", ErrMalformedFrame, totalLength)
	}
	if totalLength > maxTotal {
		return nil, nil, fmt.Errorf("%w: %d bytes (limit %d)", ErrFrameTooLarge, totalLength, maxTotal)
	}

	//we can use pre-allocated buffer pool here (need to read about it)
	buf := make([]byte, totalLength)
	if _, err := io.ReadFull(conn.conn, buf); err != nil {
		return nil, nil, err
	}

	headerLen := binary.BigEndian.Uint32(buf[:4])
	if headerLen > totalLength-4 || headerLen > maxHeaderBytes {
		return nil, nil, fmt.Errorf("%w: header %d bytes in a %d-byte frame", ErrMalformedFrame, headerLen, totalLength)
	}
	header := buf[4 : 4+headerLen]
	payload := buf[4+headerLen:]

	return header, payload, nil
}

func (conn *tcpConnection) Close() error {
	return conn.conn.Close()
}

func (conn *tcpConnection) ForPairing() bool {
	return conn.pairing
}

func (conn *tcpConnection) PeerInfo() discovery.Peer {
	return conn.peer
}
