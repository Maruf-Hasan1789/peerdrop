package session

import (
	"context"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	transport2 "github.com/Maruf-Hasan1789/peerdrop/internal/transport"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	tcp "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
)

// This file is the only part of the end-to-end tests that knows how a
// session reports events. The tests themselves use testPeer and its log.

// testPeer is one side of a connection: a session, its download folder, and
// a log of what it reported ("sent a.txt", "received a.txt", ...).
type testPeer struct {
	*PeerSession
	t         *testing.T
	downloads string

	mu       sync.Mutex
	log      []string
	changed  chan struct{}
	failures map[string]error // why sending or receiving an item failed

	// accept decides which offered roots to take; nil takes everything.
	accept func(name string) bool
	silent bool // the user does not answer
}

func (p *testPeer) record(entry string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.log = append(p.log, entry)
	close(p.changed)
	p.changed = make(chan struct{})
}

func (p *testPeer) count(entry string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, e := range p.log {
		if e == entry {
			n++
		}
	}
	return n
}

// waitFor blocks until every entry has been logged.
func (p *testPeer) waitFor(entries ...string) {
	p.t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		p.mu.Lock()
		changed, log := p.changed, strings.Join(p.log, "\n")
		p.mu.Unlock()
		missing := ""
		for _, e := range entries {
			if p.count(e) == 0 {
				missing = e
			}
		}
		if missing == "" {
			return
		}
		select {
		case <-changed:
		case <-deadline:
			p.t.Fatalf("%s never reported %q; it reported:\n%s", p.peer.Name, missing, log)
		}
	}
}

// files lists the download folder as slash-separated relative paths.
func (p *testPeer) files() []string {
	p.t.Helper()
	var out []string
	err := filepath.WalkDir(p.downloads, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == p.downloads {
			return err
		}
		r := rel(p.t, p.downloads, path)
		if d.IsDir() {
			r += "/"
		}
		out = append(out, r)
		return nil
	})
	if err != nil {
		p.t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

// answer replies to an offer the way App.ReceiveFilePermission does.
func (p *testPeer) answer(transferId string, roots []*pb.RootEntry) {
	control := &pb.Control{Action: pb.ControlAction_CONTROL_ACTION_HANDSHAKE_ACK}
	var allowed []string
	p.mu.Lock()
	if p.silent {
		p.mu.Unlock()
		return
	}
	for _, r := range roots {
		ok := p.accept == nil || p.accept(r.GetName())
		if ok {
			allowed = append(allowed, r.GetId())
		}
		control.Files = append(control.Files, &pb.FileControl{FileId: r.GetId(), Allowed: ok})
	}
	p.mu.Unlock()

	switch len(allowed) {
	case 0:
		control.Mode = pb.PermissionMode_PERMISSION_MODE_NONE
	case len(roots):
		control.Mode = pb.PermissionMode_PERMISSION_MODE_ALL
		p.AllowRoots(transferId, true, nil)
	default:
		control.Mode = pb.PermissionMode_PERMISSION_MODE_PARTIAL
		p.AllowRoots(transferId, false, allowed)
	}
	// On its own goroutine, as in the app, where the user answers later.
	go func() {
		_ = p.Send(&pb.Message{
			Version: int32(pb.Protocol_VERSION_V1),
			Type:    pb.MessageType_MESSAGE_TYPE_CONTROL,
			Id:      transferId,
			Payload: &pb.Message_Control{Control: control},
		}, nil)
	}()
}

func (p *testPeer) failed(what, name string, err error) {
	p.mu.Lock()
	p.failures[name] = err
	p.mu.Unlock()
	p.record(what + " " + name)
}

// failure returns why an item failed.
func (p *testPeer) failure(name string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.failures[name]
}

// recorder forwards a session's events to its testPeer.
type recorder struct {
	NopEvents
	*testPeer
}

func (r recorder) FilesOffered(_ *PeerSession, transferId string, roots []*pb.RootEntry, _ int64) {
	r.answer(transferId, roots)
}
func (r recorder) ReceiveStarted(_ *PeerSession, i Item, _ int64) { r.record("receiving " + i.Name) }
func (r recorder) ReceiveCompleted(_ *PeerSession, i Item)        { r.record("received " + i.Name) }
func (r recorder) SendStarted(_ *PeerSession, i Item)             { r.record("sending " + i.Name) }
func (r recorder) SendCompleted(_ *PeerSession, i Item)           { r.record("sent " + i.Name) }
func (r recorder) SendFailed(_ *PeerSession, i Item, err error)   { r.failed("failed", i.Name, err) }
func (r recorder) SendDeclined(_ *PeerSession, transferId string, _ []*pb.RootEntry) {
	r.record("declined " + transferId)
}
func (r recorder) ReceiveFailed(_ *PeerSession, i Item, err error) {
	r.failed("lost", i.Name, err)
}
func (r recorder) Disconnected(s *PeerSession) {
	_ = s.Close() // as the app does
	r.record("disconnected")
}

// connectPeers returns two sessions joined by a real TCP connection. wrap,
// if set, can replace the first peer's side of it, e.g. to cut it off.
// Neither is started, so a test can set accept first.
func connectPeers(t *testing.T, wrap func(net.Conn) net.Conn) (*testPeer, *testPeer) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	a, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	b, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	if wrap != nil {
		a = wrap(a)
	}

	side := func(conn net.Conn, self, other string) *testPeer {
		p := &testPeer{
			t: t, downloads: t.TempDir(),
			changed: make(chan struct{}), failures: map[string]error{},
		}
		p.PeerSession = NewPeerSession(context.Background(),
			tcp.NewTCPConnection(conn, discovery.Peer{ID: other, Name: other}, 0),
			transport2.DefaultConfig(), recorder{testPeer: p})
		return p
	}
	first, second := side(a, "first", "second"), side(b, "second", "first")
	t.Cleanup(func() {
		for _, p := range []*testPeer{first, second} {
			if err := p.Close(); err == nil || p.ctx.Err() != nil {
				select {
				case <-p.Done():
				case <-time.After(5 * time.Second):
					t.Error("session did not stop")
				}
			}
		}
	})
	return first, second
}

func start(peers ...*testPeer) {
	for _, p := range peers {
		p.Start(p.downloads)
	}
}

// writeFiles creates files (slash-separated path -> content) in a new folder.
func writeFiles(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	for name, data := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}
