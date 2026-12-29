// Package pairing lets two people check that their devices are talking to
// each other and not to someone in between. Both devices show a 6-digit
// code, and the users compare them.
//
// The code depends on the proven IDs of both devices, so someone in between
// would cause two different codes. Six digits are few enough to search for
// keys that happen to give equal codes. To prevent that, both sides add a
// random number, and the first is only revealed after the second is known:
//
//	A → B  hash of A's number
//	A ← B  B's number
//	A → B  A's number
//
// Nobody can then choose anything to steer the code, and an attacker is left
// with one guess in a million, each time the users pair.
package pairing

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	transport "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
	"google.golang.org/protobuf/proto"
)

const nonceSize = 32

// exchangeTime bounds everything before the code is shown, which needs no user.
const exchangeTime = 10 * time.Second

var (
	// ErrCancelled means that the user of this device cancelled.
	ErrCancelled = errors.New("cancelled")
	// ErrPeerCancelled means that the other user cancelled.
	ErrPeerCancelled = errors.New("cancelled by the other device")
	// ErrBusy means that the other device is already pairing.
	ErrBusy = errors.New("the other device is busy")

	errProtocol = errors.New("unexpected pairing message")
)

// Run pairs with the device at the other end of conn, and closes conn. first
// is true on the device that connected. ask shows the code and returns the
// channel for the user's answers: true if the codes match, false to cancel,
// which is still possible after true. The result is nil only if both users
// confirmed.
func Run(ctx context.Context, conn transport.Connection, selfID string, first bool, ask func(code string) <-chan bool) error {
	defer conn.Close() // also ends the reader
	peerID := conn.PeerInfo().ID
	if peerID == "" || peerID == selfID {
		return fmt.Errorf("cannot pair with %q", peerID)
	}
	p := &exchange{ctx: ctx, conn: conn, in: make(chan incoming)}
	done := make(chan struct{})
	defer close(done)
	go p.read(done)

	idA, idB := selfID, peerID
	if !first {
		idA, idB = peerID, selfID
	}
	exchangeCtx, cancel := context.WithTimeout(ctx, exchangeTime)
	defer cancel()
	nonceA, nonceB, err := p.nonces(exchangeCtx, first, idA, idB)
	if err != nil {
		return err
	}
	return p.compare(ask(code(idA, idB, nonceA, nonceB)))
}

// Refuse tells a device that this one is busy, and closes conn.
func Refuse(conn transport.Connection) {
	// Read what the device has sent: closing with unread data can discard
	// the answer.
	timeout := time.AfterFunc(exchangeTime, func() { _ = conn.Close() })
	defer timeout.Stop()
	_, _, _ = conn.Receive()
	_ = send(conn, &pb.Pairing{Answer: pb.PairingAnswer_PAIRING_ANSWER_BUSY})
	_ = conn.Close()
}

type incoming struct {
	msg *pb.Pairing
	err error
}

type exchange struct {
	ctx  context.Context
	conn transport.Connection
	in   chan incoming
}

func (p *exchange) read(done <-chan struct{}) {
	for {
		var i incoming
		header, _, err := p.conn.Receive()
		if err == nil {
			msg := &pb.Message{}
			if err = proto.Unmarshal(header, msg); err == nil {
				if i.msg = msg.GetPairing(); i.msg == nil {
					err = errProtocol
				}
			}
		}
		i.err = err
		select {
		case p.in <- i:
		case <-done:
			return
		}
		if err != nil {
			return
		}
	}
}

func send(conn transport.Connection, m *pb.Pairing) error {
	data, err := proto.Marshal(&pb.Message{
		Version: int32(pb.Protocol_VERSION_V3),
		Type:    pb.MessageType_MESSAGE_TYPE_PAIRING,
		Payload: &pb.Message_Pairing{Pairing: m},
	})
	if err != nil {
		return err
	}
	return conn.Send(data, nil)
}

// next returns the next message, or the reason why there is none.
func (p *exchange) next(ctx context.Context) (*pb.Pairing, error) {
	select {
	case i := <-p.in:
		return check(i)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func check(i incoming) (*pb.Pairing, error) {
	if i.err != nil {
		return nil, i.err
	}
	switch i.msg.GetAnswer() {
	case pb.PairingAnswer_PAIRING_ANSWER_REJECTED:
		return nil, ErrPeerCancelled
	case pb.PairingAnswer_PAIRING_ANSWER_BUSY:
		return nil, ErrBusy
	}
	return i.msg, nil
}

// nonces exchanges the random numbers in the order described above.
func (p *exchange) nonces(ctx context.Context, first bool, idA, idB string) (nonceA, nonceB []byte, err error) {
	own := make([]byte, nonceSize)
	if _, err := rand.Read(own); err != nil {
		return nil, nil, err
	}
	if first {
		if err := send(p.conn, &pb.Pairing{Commitment: commit(idA, idB, own)}); err != nil {
			return nil, nil, err
		}
		m, err := p.next(ctx)
		if err != nil {
			return nil, nil, err
		}
		if len(m.GetNonce()) != nonceSize {
			return nil, nil, errProtocol
		}
		return own, m.GetNonce(), send(p.conn, &pb.Pairing{Nonce: own})
	}

	m, err := p.next(ctx)
	if err != nil {
		return nil, nil, err
	}
	commitment := m.GetCommitment()
	if len(commitment) != sha256.Size {
		return nil, nil, errProtocol
	}
	if err := send(p.conn, &pb.Pairing{Nonce: own}); err != nil {
		return nil, nil, err
	}
	if m, err = p.next(ctx); err != nil {
		return nil, nil, err
	}
	if len(m.GetNonce()) != nonceSize ||
		subtle.ConstantTimeCompare(commit(idA, idB, m.GetNonce()), commitment) != 1 {
		return nil, nil, errProtocol
	}
	return m.GetNonce(), own, nil
}

// compare waits until both users have confirmed.
func (p *exchange) compare(answers <-chan bool) error {
	mine, theirs := false, false
	for !mine || !theirs {
		select {
		case yes := <-answers:
			if !yes {
				_ = send(p.conn, &pb.Pairing{Answer: pb.PairingAnswer_PAIRING_ANSWER_REJECTED})
				return ErrCancelled
			}
			if mine {
				continue
			}
			if err := send(p.conn, &pb.Pairing{Answer: pb.PairingAnswer_PAIRING_ANSWER_CONFIRMED}); err != nil {
				return err
			}
			mine = true
		case i := <-p.in:
			m, err := check(i)
			if err != nil {
				return err
			}
			if theirs || m.GetAnswer() != pb.PairingAnswer_PAIRING_ANSWER_CONFIRMED {
				return errProtocol
			}
			theirs = true
		case <-p.ctx.Done():
			_ = send(p.conn, &pb.Pairing{Answer: pb.PairingAnswer_PAIRING_ANSWER_REJECTED})
			return p.ctx.Err()
		}
	}
	return nil
}

// digest hashes the parts with their lengths, so that they cannot be shifted
// into one another.
func digest(label string, parts ...[]byte) []byte {
	h := sha256.New()
	for _, part := range append([][]byte{[]byte(label)}, parts...) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(part)))
		h.Write(n[:])
		h.Write(part)
	}
	return h.Sum(nil)
}

func commit(idA, idB string, nonce []byte) []byte {
	return digest("peerdrop pairing commitment", []byte(idA), []byte(idB), nonce)
}

func code(idA, idB string, nonceA, nonceB []byte) string {
	h := digest("peerdrop pairing code", []byte(idA), []byte(idB), nonceA, nonceB)
	return fmt.Sprintf("%06d", binary.BigEndian.Uint64(h)%1_000_000)
}
