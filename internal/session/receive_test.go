package session

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	transport2 "github.com/Maruf-Hasan1789/peerdrop/internal/transport"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
)

const testChunk = 4 << 10

// fakeConn records whether the session closed the connection.
type fakeConn struct{ closed bool }

// Results are sent from another goroutine; nothing reads them here.

func (c *fakeConn) Send([]byte, []byte) error        { return nil }
func (c *fakeConn) Receive() ([]byte, []byte, error) { select {} }
func (c *fakeConn) Close() error                     { c.closed = true; return nil }
func (*fakeConn) ForPairing() bool                   { return false }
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

func chunkMsg(offset int64) *pb.Message {
	return &pb.Message{Id: "t1", Payload: &pb.Message_Chunk{Chunk: &pb.Chunk{
		RootId: "root-1", FileId: "file-1", Offset: offset,
	}}}
}

func doneMsg(data []byte) *pb.Message {
	sum := sha256.Sum256(data)
	return &pb.Message{Id: "t1", Payload: &pb.Message_Done{Done: &pb.FileDone{
		RootId: "root-1", FileId: "file-1", Sha256: sum[:],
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
		"dir with bad folder": func(h *pb.Handshake) {
			h.Roots[0].Type = pb.RootEntryType_ROOT_ENTRY_TYPE_DIRECTORY
			h.Roots[0].EmptyFolders = []string{"ok", "../../escape"}
		},
		"file with folders": func(h *pb.Handshake) { h.Roots[0].EmptyFolders = []string{"a"} },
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

	p.receiver.handleChunk(chunkMsg(0), make([]byte, testChunk))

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
	p.receiver.allow("t1", nil) // user unticked everything

	p.receiver.handleChunk(chunkMsg(0), make([]byte, testChunk))

	if !conn.closed {
		t.Error("chunk for a declined root did not close the connection")
	}
	if entries, _ := os.ReadDir(dl); len(entries) != 0 {
		t.Errorf("wrote %d entries for a declined root", len(entries))
	}
}

// acceptedSession is a session whose user has accepted validOffer.
func acceptedSession(t *testing.T) (*PeerSession, *fakeConn, *outcome, string) {
	t.Helper()
	dl := t.TempDir()
	p, conn := newReceiveSession(t, dl)
	offer(p, validOffer())
	p.receiver.allow("t1", []string{"root-1", "root-2"})
	o := &outcome{}
	p.events = o
	return p, conn, o, dl
}

// outcome records how receiving ended.
type outcome struct {
	NopEvents
	completed int
	failed    []error
}

func (o *outcome) ReceiveCompleted(*PeerSession, Item)           { o.completed++ }
func (o *outcome) ReceiveFailed(_ *PeerSession, _ Item, e error) { o.failed = append(o.failed, e) }

// listDir returns the names in a folder.
func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestFileHasATemporaryNameUntilVerified(t *testing.T) {
	p, conn, o, dl := acceptedSession(t)
	data := randomBytes(1, 10_000)
	for from := 0; from < len(data); from += testChunk {
		part := data[from:min(from+testChunk, len(data))]
		p.receiver.handleChunk(chunkMsg(int64(from)), part)
	}
	if got := listDir(t, dl); !reflect.DeepEqual(got, []string{"notes.txt.peerdrop-part"}) || o.completed != 0 {
		t.Errorf("before verification: %q, completed %d", got, o.completed)
	}

	p.receiver.handleDone(doneMsg(data))
	if got := listDir(t, dl); !reflect.DeepEqual(got, []string{"notes.txt"}) || o.completed != 1 {
		t.Errorf("after verification: %q, completed %d", got, o.completed)
	}
	if got, _ := os.ReadFile(filepath.Join(dl, "notes.txt")); !bytes.Equal(got, data) {
		t.Error("content differs")
	}
	if conn.closed {
		t.Error("connection closed")
	}
}

func TestDamagedFileIsRemovedAndReported(t *testing.T) {
	p, conn, o, dl := acceptedSession(t)
	data := randomBytes(1, 10_000)
	damaged := bytes.Clone(data)
	damaged[5_000] ^= 1
	for from := 0; from < len(data); from += testChunk {
		p.receiver.handleChunk(chunkMsg(int64(from)), damaged[from:min(from+testChunk, len(data))])
	}
	p.receiver.handleDone(doneMsg(data))

	if len(o.failed) != 1 || !errors.Is(o.failed[0], ErrDamaged) || o.completed != 0 {
		t.Errorf("failed %v, completed %d", o.failed, o.completed)
	}
	if got := listDir(t, dl); len(got) != 0 {
		t.Errorf("left %q behind", got)
	}
	if conn.closed {
		t.Error("one damaged file ended the whole connection")
	}
	// The sender may not have heard yet.
	p.receiver.handleChunk(chunkMsg(0), data[:testChunk])
	if conn.closed || len(listDir(t, dl)) != 0 || len(o.failed) != 1 {
		t.Error("late data for a failed file was not ignored")
	}
}

func TestMalformedDataClosesConnection(t *testing.T) {
	full := make([]byte, testChunk)
	other := func(m *pb.Message, rootId, fileId string) *pb.Message {
		m.GetChunk().RootId, m.GetChunk().FileId = rootId, fileId
		return m
	}
	cases := map[string]func(rcv *receiver){
		"gap":            func(r *receiver) { r.handleChunk(chunkMsg(testChunk), full) },
		"far offset":     func(r *receiver) { r.handleChunk(chunkMsg(1<<40), full) },
		"negative":       func(r *receiver) { r.handleChunk(chunkMsg(-1), full) },
		"empty chunk":    func(r *receiver) { r.handleChunk(chunkMsg(0), nil) },
		"too long":       func(r *receiver) { r.handleChunk(chunkMsg(0), make([]byte, 10_001)) },
		"repeated chunk": func(r *receiver) { r.handleChunk(chunkMsg(0), full); r.handleChunk(chunkMsg(0), full) },
		"unknown file":   func(r *receiver) { r.handleChunk(other(chunkMsg(0), "root-1", "nope"), full) },
		"unknown root":   func(r *receiver) { r.handleChunk(other(chunkMsg(0), "nope", "file-1"), full) },
		"early end":      func(r *receiver) { r.handleChunk(chunkMsg(0), full); r.handleDone(doneMsg(full)) },
		"end without id": func(r *receiver) {
			r.handleDone(&pb.Message{Id: "t1", Payload: &pb.Message_Done{Done: &pb.FileDone{RootId: "root-1"}}})
		},
		"data after the end": func(r *receiver) {
			data := make([]byte, 10_000)
			r.handleChunk(chunkMsg(0), data)
			r.handleDone(doneMsg(data))
			r.handleChunk(chunkMsg(0), data)
		},
	}
	for name, play := range cases {
		t.Run(name, func(t *testing.T) {
			p, conn, _, _ := acceptedSession(t)
			play(p.receiver)
			if !conn.closed {
				t.Error("connection left open")
			}
		})
	}
}

func TestSenderGivingUpFailsTheRoot(t *testing.T) {
	p, conn, o, dl := acceptedSession(t)
	p.receiver.handleChunk(chunkMsg(0), make([]byte, testChunk))
	p.receiver.handleResult(&pb.Message{Id: "t1", Payload: &pb.Message_Result{Result: &pb.RootResult{
		RootId: "root-1", Status: pb.RootStatus_ROOT_STATUS_UNREADABLE,
	}}})
	if len(o.failed) != 1 || !errors.Is(o.failed[0], ErrUnreadable) || len(listDir(t, dl)) != 0 || conn.closed {
		t.Errorf("failed %v, left %q, closed %v", o.failed, listDir(t, dl), conn.closed)
	}
}

func testConfig() transport2.SessionConfig { return transport2.SessionConfig{ChunkSize: testChunk} }

// IDs are chosen by the sender, so accepting one offer must not carry over
// to a later offer that reuses its root ID.
func TestReusedRootIdIsRefused(t *testing.T) {
	dl := t.TempDir()
	p, conn := newReceiveSession(t, dl)
	offer(p, validOffer())
	p.receiver.allow("t1", []string{"root-1", "root-2"})

	second := validOffer()
	second.Roots[0].Name = "sneaky.txt"
	p.receiver.handleOffer(&pb.Message{Id: "t2", Payload: &pb.Message_Handshake{Handshake: second}})
	data := make([]byte, testChunk)
	msg := chunkMsg(0)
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
			p.receiver.allow("t1", []string{"root-1", "root-2"})
		}
		second := validOffer()
		second.Roots[0].Id = "root-2"
		if offer(p, second) {
			t.Errorf("answered=%v: the second offer was shown", answered)
		}
		p.receiver.allow("t1", []string{"root-1", "root-2"})

		data := make([]byte, testChunk)
		msg := chunkMsg(0)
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
