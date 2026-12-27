package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	transport2 "github.com/Maruf-Hasan1789/peerdrop/internal/transport"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
)

const testChunk = 4 << 10

// fakeConn records whether the session closed the connection.
type fakeConn struct{ closed bool }

func (c *fakeConn) Send([]byte, []byte) error        { return nil }
func (c *fakeConn) Receive() ([]byte, []byte, error) { select {} }
func (c *fakeConn) Close() error                     { c.closed = true; return nil }
func (c *fakeConn) PeerInfo() discovery.Peer         { return discovery.Peer{Name: "test"} }

func newReceiveSession(t *testing.T, downloads string) (*PeerSession, *fakeConn) {
	t.Helper()
	conn := &fakeConn{}
	p := NewPeerSession(context.Background(), conn, testConfig(), NopEvents{})
	p.receiver.downloadPath = downloads
	return p, conn
}

func validOffer() *pb.Handshake {
	return &pb.Handshake{
		ChunkSize: testChunk,
		TotalSize: 10_000,
		Roots: []*pb.RootEntry{{
			Id: "root-1", Name: "notes.txt", Type: pb.RootEntryType_ROOT_ENTRY_TYPE_FILE, Size: 10_000,
			Files: []*pb.FileMeta{{Id: "file-1", Path: "notes.txt", Size: 10_000}},
		}},
	}
}

type offerFlag struct {
	NopEvents
	offered bool
}

func (o *offerFlag) FilesOffered(*PeerSession, string, []*pb.RootEntry, int64) { o.offered = true }

func offer(p *PeerSession, h *pb.Handshake) bool {
	flag := &offerFlag{}
	p.events = flag
	p.receiver.handleOffer(&pb.Message{Id: "t1", Payload: &pb.Message_Handshake{Handshake: h}})
	return flag.offered
}

func chunkMsg(index int32, offset int64, data []byte) *pb.Message {
	sum := sha256.Sum256(data)
	return &pb.Message{Id: "t1", Payload: &pb.Message_Chunk{Chunk: &pb.Chunk{
		RootId: "root-1", FileId: "file-1", Index: index, Offset: offset,
		Size: int64(len(data)), Checksum: hex.EncodeToString(sum[:]),
	}}}
}

func TestValidateHandshakeRejectsBadOffers(t *testing.T) {
	mutate := map[string]func(h *pb.Handshake){
		"tiny chunk":        func(h *pb.Handshake) { h.ChunkSize = 1 },
		"huge chunk":        func(h *pb.Handshake) { h.ChunkSize = 1 << 30 },
		"no roots":          func(h *pb.Handshake) { h.Roots = nil },
		"wrong total":       func(h *pb.Handshake) { h.TotalSize = 1 },
		"wrong root size":   func(h *pb.Handshake) { h.Roots[0].Size = 5 },
		"negative file":     func(h *pb.Handshake) { h.Roots[0].Files[0].Size = -1; h.Roots[0].Size = -1; h.TotalSize = -1 },
		"traversal name":    func(h *pb.Handshake) { h.Roots[0].Name = "../../x" },
		"empty name":        func(h *pb.Handshake) { h.Roots[0].Name = "" },
		"missing root id":   func(h *pb.Handshake) { h.Roots[0].Id = "" },
		"two files in file": func(h *pb.Handshake) { h.Roots[0].Files = append(h.Roots[0].Files, &pb.FileMeta{Id: "f2"}) },
		"unknown type":      func(h *pb.Handshake) { h.Roots[0].Type = pb.RootEntryType_ROOT_ENTRY_TYPE_UNSPECIFIED },
		"dir with bad path": func(h *pb.Handshake) {
			h.Roots[0].Type = pb.RootEntryType_ROOT_ENTRY_TYPE_DIRECTORY
			h.Roots[0].Files[0].Path = "../../escape"
		},
	}
	if err := validateHandshake(validOffer()); err != nil {
		t.Fatalf("valid offer rejected: %v", err)
	}
	for name, m := range mutate {
		h := validOffer()
		m(h)
		if err := validateHandshake(h); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestBadHandshakeClosesConnectionWithoutOffer(t *testing.T) {
	dl := t.TempDir()
	p, conn := newReceiveSession(t, dl)
	h := validOffer()
	h.Roots[0].Name = ".."
	if offer(p, h) {
		t.Error("bad offer was shown to the user")
	}
	if !conn.closed {
		t.Error("connection left open")
	}
}

func TestChunksRefusedUntilAccepted(t *testing.T) {
	dl := t.TempDir()
	p, conn := newReceiveSession(t, dl)
	if !offer(p, validOffer()) {
		t.Fatal("valid offer not shown")
	}

	p.receiver.handleChunk(chunkMsg(0, 0, make([]byte, testChunk)), make([]byte, testChunk))

	if !conn.closed {
		t.Error("chunk before acceptance did not close the connection")
	}
	if entries, _ := os.ReadDir(dl); len(entries) != 0 {
		t.Errorf("wrote %d entries before the user accepted", len(entries))
	}
}

func TestDeclinedRootIsNeverWritten(t *testing.T) {
	dl := t.TempDir()
	p, conn := newReceiveSession(t, dl)
	offer(p, validOffer())
	p.AllowRoots("t1", false, nil) // user unticked everything

	p.receiver.handleChunk(chunkMsg(0, 0, make([]byte, testChunk)), make([]byte, testChunk))

	if !conn.closed {
		t.Error("chunk for a declined root did not close the connection")
	}
	if entries, _ := os.ReadDir(dl); len(entries) != 0 {
		t.Errorf("wrote %d entries for a declined root", len(entries))
	}
}

func TestAcceptedFileIsWrittenCorrectly(t *testing.T) {
	dl := t.TempDir()
	p, conn := newReceiveSession(t, dl)
	offer(p, validOffer())
	p.AllowRoots("t1", true, nil)

	data := make([]byte, 10_000)
	for i := range data {
		data[i] = byte(i)
	}
	// Send out of order, with a duplicate, as a sender might.
	parts := []struct {
		i    int32
		from int
		to   int
	}{{2, 8192, 10_000}, {0, 0, 4096}, {1, 4096, 8192}, {1, 4096, 8192}}
	for _, part := range parts {
		chunk := data[part.from:part.to]
		p.receiver.handleChunk(chunkMsg(part.i, int64(part.from), chunk), chunk)
	}

	if conn.closed {
		t.Fatal("valid transfer closed the connection")
	}
	got, err := os.ReadFile(filepath.Join(dl, "notes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(data) {
		t.Error("received file differs from what was sent")
	}
}

func TestMalformedChunksCloseConnection(t *testing.T) {
	cases := map[string]func() (*pb.Message, []byte){
		"index out of range": func() (*pb.Message, []byte) {
			d := make([]byte, 100)
			return chunkMsg(9, 9*testChunk, d), d
		},
		"wrong offset": func() (*pb.Message, []byte) {
			d := make([]byte, testChunk)
			return chunkMsg(0, 1<<40, d), d
		},
		"too long": func() (*pb.Message, []byte) {
			d := make([]byte, testChunk+1)
			return chunkMsg(0, 0, d), d
		},
		"short middle chunk": func() (*pb.Message, []byte) {
			d := make([]byte, 10)
			return chunkMsg(0, 0, d), d
		},
		"bad checksum": func() (*pb.Message, []byte) {
			d := make([]byte, testChunk)
			m := chunkMsg(0, 0, d)
			m.GetChunk().Checksum = "00"
			return m, d
		},
		"unknown file": func() (*pb.Message, []byte) {
			d := make([]byte, testChunk)
			m := chunkMsg(0, 0, d)
			m.GetChunk().FileId = "nope"
			return m, d
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			dl := t.TempDir()
			p, conn := newReceiveSession(t, dl)
			offer(p, validOffer())
			p.AllowRoots("t1", true, nil)

			msg, payload := build()
			p.receiver.handleChunk(msg, payload)

			if !conn.closed {
				t.Error("connection left open")
			}
			info, err := os.Stat(filepath.Join(dl, "notes.txt"))
			if err == nil && info.Size() > 10_000 {
				t.Errorf("file grew to %d bytes", info.Size())
			}
		})
	}
}

func testConfig() transport2.SessionConfig { return transport2.SessionConfig{ChunkSize: testChunk} }

// IDs are chosen by the sender, so accepting one offer must not carry over
// to a later offer that reuses its root ID.
func TestReusedRootIdIsRefused(t *testing.T) {
	dl := t.TempDir()
	p, conn := newReceiveSession(t, dl)
	offer(p, validOffer())
	p.AllowRoots("t1", true, nil)

	second := validOffer()
	second.Roots[0].Name = "sneaky.txt"
	p.receiver.handleOffer(&pb.Message{Id: "t2", Payload: &pb.Message_Handshake{Handshake: second}})
	data := make([]byte, testChunk)
	msg := chunkMsg(0, 0, data)
	msg.Id = "t2"
	p.receiver.handleChunk(msg, data)

	if !conn.closed {
		t.Error("an offer reusing a root ID did not close the connection")
	}
	if entries, _ := os.ReadDir(dl); len(entries) != 0 {
		t.Errorf("wrote %q, which the user never accepted", entries[0].Name())
	}
}

// The user answers per transfer ID, so a second offer must not slip in under
// one that is still open, or was already answered.
func TestReusedTransferIdIsRefused(t *testing.T) {
	for _, answered := range []bool{false, true} {
		dl := t.TempDir()
		p, conn := newReceiveSession(t, dl)
		offer(p, validOffer())
		if answered {
			p.AllowRoots("t1", true, nil)
		}
		second := validOffer()
		second.Roots[0].Id = "root-2"
		if offer(p, second) {
			t.Errorf("answered=%v: the second offer was shown", answered)
		}
		p.AllowRoots("t1", true, nil)

		data := make([]byte, testChunk)
		msg := chunkMsg(0, 0, data)
		msg.GetChunk().RootId = "root-2"
		p.receiver.handleChunk(msg, data)
		if !conn.closed {
			t.Errorf("answered=%v: connection left open", answered)
		}
		if entries, _ := os.ReadDir(dl); len(entries) != 0 {
			t.Errorf("answered=%v: wrote a file the user never saw", answered)
		}
	}
}
