package pairing

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	transport "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
	"google.golang.org/protobuf/proto"
)

// connect returns both ends of a connection between devices a and b, as each
// sees it. The IDs stand for what TLS has proven.
func connect(t *testing.T, a, b string) (atA, atB transport.Connection) {
	t.Helper()
	x, y := net.Pipe()
	t.Cleanup(func() { x.Close(); y.Close() })
	return transport.NewTCPConnection(x, discovery.Peer{ID: b}, 0), transport.NewTCPConnection(y, discovery.Peer{ID: a}, 0)
}

// user is one device with someone in front of it.
type user struct {
	code    chan string
	answers chan bool
	result  chan error
}

func pair(ctx context.Context, conn transport.Connection, self string, first bool) *user {
	u := &user{code: make(chan string, 1), answers: make(chan bool), result: make(chan error, 1)}
	go func() {
		u.result <- Run(ctx, conn, self, first, func(code string) <-chan bool {
			u.code <- code
			return u.answers
		})
	}()
	return u
}

func get[T any](t *testing.T, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting")
		panic("unreachable")
	}
}

func couple(t *testing.T, ctx context.Context) (a, b *user) {
	t.Helper()
	atA, atB := connect(t, "a", "b")
	a, b = pair(ctx, atA, "a", true), pair(ctx, atB, "b", false)
	if x, y := get(t, a.code), get(t, b.code); x != y || len(x) != 6 {
		t.Fatalf("codes %q and %q", x, y)
	}
	return a, b
}

func TestBothMustConfirm(t *testing.T) {
	a, b := couple(t, context.Background())
	a.answers <- true
	select {
	case err := <-a.result:
		t.Fatalf("finished with one answer: %v", err)
	case err := <-b.result:
		t.Fatalf("finished without an answer: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	b.answers <- true
	if x, y := get(t, a.result), get(t, b.result); x != nil || y != nil {
		t.Errorf("results %v and %v", x, y)
	}
}

func TestEitherCanCancel(t *testing.T) {
	a, b := couple(t, context.Background())
	b.answers <- false
	if x, y := get(t, a.result), get(t, b.result); !errors.Is(x, ErrPeerCancelled) || !errors.Is(y, ErrCancelled) {
		t.Errorf("results %v and %v", x, y)
	}
	// Also after confirming.
	a, b = couple(t, context.Background())
	a.answers <- true
	a.answers <- false
	if x, y := get(t, a.result), get(t, b.result); !errors.Is(x, ErrCancelled) || !errors.Is(y, ErrPeerCancelled) {
		t.Errorf("results %v and %v", x, y)
	}
}

func TestNoAnswerEnds(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	a, b := couple(t, ctx)
	if x, y := get(t, a.result), get(t, b.result); x == nil || y == nil {
		t.Errorf("results %v and %v", x, y)
	}
}

func TestLostConnectionIsNotSuccess(t *testing.T) {
	atA, atB := connect(t, "a", "b")
	a, b := pair(context.Background(), atA, "a", true), pair(context.Background(), atB, "b", false)
	get(t, a.code)
	get(t, b.code)
	a.answers <- true
	atA.Close()
	if x, y := get(t, a.result), get(t, b.result); x == nil || y == nil {
		t.Errorf("results %v and %v", x, y)
	}
}

func TestBusy(t *testing.T) {
	atA, atB := connect(t, "a", "b")
	a := pair(context.Background(), atA, "a", true)
	go Refuse(atB)
	if err := get(t, a.result); !errors.Is(err, ErrBusy) {
		t.Errorf("err = %v", err)
	}
}

// Someone in between has to use their own key with each side.
func TestSomeoneInBetweenCausesDifferentCodes(t *testing.T) {
	same := 0
	for range 20 {
		atA, m1 := connect(t, "a", "m")
		m2, atB := connect(t, "m", "b")
		a, b := pair(context.Background(), atA, "a", true), pair(context.Background(), atB, "b", false)
		x := pair(context.Background(), m1, "m", false)
		y := pair(context.Background(), m2, "m", true)
		if get(t, a.code) == get(t, b.code) {
			same++
		}
		for _, u := range []*user{a, b} {
			u.answers <- false
		}
		get(t, x.result)
		get(t, y.result)
	}
	if same > 1 { // by chance once in 50,000 runs
		t.Errorf("%d of 20 codes were equal", same)
	}
}

// Relaying the messages unchanged does not help either: the IDs differ.
func TestCodeDependsOnTheDevices(t *testing.T) {
	n := make([]byte, nonceSize)
	base := code("a", "b", n, n)
	for _, other := range []string{code("a", "m", n, n), code("m", "b", n, n), code("b", "a", n, n)} {
		if other == base {
			t.Error("equal codes for different devices")
		}
	}
}

func TestBadMessagesAreRefused(t *testing.T) {
	other := make([]byte, nonceSize)
	other[0] = 1
	for name, messages := range map[string][]*pb.Pairing{
		"nonce before commitment": {{Nonce: other}},
		"short commitment":        {{Commitment: []byte("x")}},
		"another nonce":           {{Commitment: commit("a", "b", make([]byte, nonceSize))}, {Nonce: other}},
		"commitment to other IDs": {{Commitment: commit("x", "b", other)}, {Nonce: other}},
		"short nonce":             {{Commitment: commit("a", "b", nil)}, {Nonce: nil}},
		"confirming too early":    {{Answer: pb.PairingAnswer_PAIRING_ANSWER_CONFIRMED}},
	} {
		t.Run(name, func(t *testing.T) {
			atA, atB := connect(t, "a", "b")
			b := pair(context.Background(), atB, "b", false)
			go func() { // drain B's nonce
				for {
					if _, _, err := atA.Receive(); err != nil {
						return
					}
				}
			}()
			for _, m := range messages {
				_ = send(atA, m)
			}
			if err := get(t, b.result); !errors.Is(err, errProtocol) {
				t.Errorf("err = %v, want errProtocol", err)
			}
			if len(b.code) != 0 {
				t.Error("showed a code")
			}
		})
	}
	t.Run("not about pairing", func(t *testing.T) {
		atA, atB := connect(t, "a", "b")
		b := pair(context.Background(), atB, "b", false)
		data, _ := proto.Marshal(&pb.Message{Payload: &pb.Message_Handshake{Handshake: &pb.Handshake{}}})
		go func() { _ = atA.Send(data, nil) }()
		if err := get(t, b.result); !errors.Is(err, errProtocol) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("with itself", func(t *testing.T) {
		atA, _ := connect(t, "a", "a")
		if err := get(t, pair(context.Background(), atA, "a", true).result); err == nil {
			t.Error("no error")
		}
	})
}
