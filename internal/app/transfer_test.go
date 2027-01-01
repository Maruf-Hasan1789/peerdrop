package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/identity"
	"github.com/Maruf-Hasan1789/peerdrop/internal/session"
	transport2 "github.com/Maruf-Hasan1789/peerdrop/internal/transport"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	transport "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
	"github.com/Maruf-Hasan1789/peerdrop/internal/trust"
)

type sentEvent struct {
	name string
	data any
}

// uiLog collects what an App sends to the frontend.
type uiLog struct {
	mu     sync.Mutex
	events []sentEvent
}

func (l *uiLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = nil
}

func (l *uiLog) wait(t *testing.T, name string) any {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		l.mu.Lock()
		for _, e := range l.events {
			if e.name == name {
				l.mu.Unlock()
				return e.data
			}
		}
		l.mu.Unlock()
	}
	t.Fatalf("the frontend never got %q", name)
	return nil
}

func newTestApp(t *testing.T, name string, ask bool) (*App, *uiLog) {
	t.Helper()
	id, err := identity.New()
	if err != nil {
		t.Fatal(err)
	}
	self := discovery.Peer{ID: id.ID(), Name: name, UserName: name + " name", Version: discovery.ProtocolVersion}
	trusted, err := trust.Load(filepath.Join(t.TempDir(), "trusted.json"))
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(discovery.New(self), id, trusted)
	a.ctx = context.Background()
	a.settings = &Settings{DownloadPath: t.TempDir(), IsPermissionRequiredToSendFiles: ask}
	l := &uiLog{}
	a.emitEvent = func(name string, data any) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.events = append(l.events, sentEvent{name, data})
	}
	return a, l
}

// connectApps connects sender to receiver over TCP, as SendFileToPeer does
// after discovery.
func connectApps(t *testing.T, sender, receiver *App) *session.PeerSession {
	t.Helper()
	return connectAppsVia(t, sender, receiver, func(c net.Conn) net.Conn { return c })
}

// throttled makes sending slow enough to step in.
type throttled struct{ net.Conn }

func (c throttled) Write(b []byte) (int, error) {
	if len(b) > 10_000 { // a full TLS record, 16 KB
		time.Sleep(200 * time.Microsecond)
	}
	return c.Conn.Write(b)
}

func connectAppsVia(t *testing.T, sender, receiver *App, wrap func(net.Conn) net.Conn) *session.PeerSession {
	t.Helper()
	l, err := transport.NewListener(receiver.identity)
	if err != nil {
		t.Fatal(err)
	}
	go l.Serve(context.Background(), receiver.discovery.Self, receiver.HandleConnection)
	t.Cleanup(func() { l.Close() })

	raw, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(l.GetPort())))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := (&transport.Dialer{Identity: sender.identity}).Connect(context.Background(), wrap(raw), sender.discovery.Self(), receiver.identity.ID())
	if err != nil {
		t.Fatal(err)
	}
	s := session.NewPeerSession(context.Background(), conn, transport2.DefaultConfig(), outgoingEvents{app: sender})
	s.Start(t.TempDir())
	sender.RegisterSession(s)
	t.Cleanup(func() { _ = s.Stop() })
	return s
}

func wantFields(t *testing.T, event string, data any, want map[string]string) {
	t.Helper()
	got := map[string]any{}
	switch d := data.(type) {
	case map[string]string:
		for k, v := range d {
			got[k] = v
		}
	case map[string]interface{}:
		got = d
	default:
		t.Fatalf("%s: unexpected payload %T", event, data)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %s = %v, want %q", event, k, got[k], v)
		}
	}
	for _, k := range []string{"id", "Id"} {
		if id, ok := got[k]; ok && id == "" {
			t.Errorf("%s: empty id", event)
		}
	}
}

func TestSendingAndReceivingUpdatesTheFrontend(t *testing.T) {
	useTempConfig(t)
	sender, senderUI := newTestApp(t, "sender", true)
	receiver, receiverUI := newTestApp(t, "receiver", true)
	connectApps(t, sender, receiver)

	src := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(src, []byte("hello"), 0644)
	sent := make(chan error, 1)
	go func() {
		answer, err := sender.SendFileToPeer(receiver.identity.ID(), []string{src})
		if err == nil && answer != offerAccepted {
			err = fmt.Errorf("answer %q", answer)
		}
		sent <- err
	}()

	// The receiver is asked first, and sees who is asking.
	req := receiverUI.wait(t, "permission-request").(discovery.SenderInfo)
	if req.ID != sender.identity.ID() || req.UserName != "sender name" || len(req.Files) != 1 ||
		req.Files[0].FileName != "notes.txt" || req.Files[0].FileSize != 5 {
		t.Fatalf("unexpected request %+v", req)
	}
	receiver.ReceiveFilePermission(req.ID, req.TransferId, FileReceivePermissionResponse{
		Mode: pb.PermissionMode_PERMISSION_MODE_ALL,
	})
	if err := <-sent; err != nil {
		t.Fatal(err)
	}

	id := req.Files[0].ID
	key := map[string]string{"id": id, "peerId": receiver.identity.ID(), "transferId": req.TransferId + id}
	wantFields(t, "transfer-start", senderUI.wait(t, "transfer-start"), key)
	wantFields(t, "transfer-start", senderUI.wait(t, "transfer-start"), map[string]string{"fileName": "notes.txt"})
	wantFields(t, "transfer-complete", senderUI.wait(t, "transfer-complete"), key)
	wantFields(t, "transfer-complete", senderUI.wait(t, "transfer-complete"), map[string]string{"file": "notes.txt"})
	wantFields(t, "receiving-started", receiverUI.wait(t, "receiving-started"), map[string]string{
		"id": id, "file": "notes.txt", "totalReceived": "0"})
	wantFields(t, "file-received", receiverUI.wait(t, "file-received"), map[string]string{
		"id": id, "file": "notes.txt", "peer": "sender name"})
	if got, err := os.ReadFile(filepath.Join(receiver.settings.DownloadPath, "notes.txt")); string(got) != "hello" {
		t.Errorf("received %q, %v", got, err)
	}
}

func TestFilesAreTakenWithoutAskingWhenAskingIsOff(t *testing.T) {
	useTempConfig(t)
	sender, _ := newTestApp(t, "sender", true)
	receiver, receiverUI := newTestApp(t, "receiver", false)
	connectApps(t, sender, receiver)

	src := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(src, []byte("hello"), 0644)
	if _, err := sender.SendFileToPeer(receiver.identity.ID(), []string{src}); err != nil {
		t.Fatal(err)
	}
	receiverUI.wait(t, "file-received")
}

// Without room for everything, the user is asked even if asking is off.
func TestLowDiskSpaceAlwaysAsks(t *testing.T) {
	useTempConfig(t)
	for _, test := range []struct {
		free int64
		err  error
		want string
	}{
		{4, nil, "permission-request"},
		{5, nil, "file-received"},
		{0, errors.New("unknown"), "file-received"},
	} {
		sender, _ := newTestApp(t, "sender", true)
		receiver, receiverUI := newTestApp(t, "receiver", false)
		receiver.freeSpace = func(string) (int64, error) { return test.free, test.err }
		connectApps(t, sender, receiver)
		src := filepath.Join(t.TempDir(), "notes.txt")
		os.WriteFile(src, []byte("hello"), 0644)
		go func() { _, _ = sender.SendFileToPeer(receiver.identity.ID(), []string{src}) }()
		data := receiverUI.wait(t, test.want)
		if req, asked := data.(discovery.SenderInfo); asked && req.FreeSpace != test.free {
			t.Errorf("the request says %d bytes are free, want %d", req.FreeSpace, test.free)
		}
	}
}

func TestDecliningTellsTheSender(t *testing.T) {
	useTempConfig(t)
	sender, senderUI := newTestApp(t, "sender", true)
	receiver, receiverUI := newTestApp(t, "receiver", true)
	connectApps(t, sender, receiver)

	src := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(src, []byte("hello"), 0644)
	go func() { _, _ = sender.SendFileToPeer(receiver.identity.ID(), []string{src}) }()
	req := receiverUI.wait(t, "permission-request").(discovery.SenderInfo)
	receiver.ReceiveFilePermission(req.ID, req.TransferId, FileReceivePermissionResponse{
		Mode: pb.PermissionMode_PERMISSION_MODE_NONE,
	})
	wantFields(t, "transfer-permission-denied", senderUI.wait(t, "transfer-permission-denied"),
		map[string]string{"peerId": receiver.identity.ID(), "transferId": req.TransferId})
}

func TestUnansweredRequestIsDeclined(t *testing.T) {
	useTempConfig(t)
	sender, senderUI := newTestApp(t, "sender", true)
	receiver, receiverUI := newTestApp(t, "receiver", true)
	receiver.requestTimeout = 50 * time.Millisecond
	connectApps(t, sender, receiver)

	src := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(src, []byte("hello"), 0644)
	if _, err := sender.SendFileToPeer(receiver.identity.ID(), []string{src}); err != nil {
		t.Fatal(err)
	}
	req := receiverUI.wait(t, "permission-request").(discovery.SenderInfo)
	wantFields(t, "permission-expired", receiverUI.wait(t, "permission-expired"), map[string]string{
		"transfer_id": req.TransferId, "user_name": "sender name", "reason": "expired"})
	senderUI.wait(t, "transfer-permission-denied")

	// Answering too late does nothing.
	receiver.ReceiveFilePermission(req.ID, req.TransferId, FileReceivePermissionResponse{
		Mode: pb.PermissionMode_PERMISSION_MODE_ALL,
	})
	if got := statuses(t, receiver); got["RECEIVED notes.txt DECLINED"] != 1 {
		t.Errorf("history: %v", got)
	}
}

func TestRequestClosesWhenTheSenderLeaves(t *testing.T) {
	useTempConfig(t)
	sender, _ := newTestApp(t, "sender", true)
	receiver, receiverUI := newTestApp(t, "receiver", true)
	s := connectApps(t, sender, receiver)

	src := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(src, []byte("hello"), 0644)
	go func() { _, _ = sender.SendFileToPeer(receiver.identity.ID(), []string{src}) }()
	receiverUI.wait(t, "permission-request")
	_ = s.Close()
	wantFields(t, "permission-expired", receiverUI.wait(t, "permission-expired"), map[string]string{"reason": "disconnected"})
}

func TestFailuresReachBothUsersWithAReason(t *testing.T) {
	useTempConfig(t)
	sender, senderUI := newTestApp(t, "sender", true)
	receiver, receiverUI := newTestApp(t, "receiver", true)
	connectApps(t, sender, receiver)

	src := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(src, []byte("hello"), 0644)
	go func() { _, _ = sender.SendFileToPeer(receiver.identity.ID(), []string{src}) }()
	req := receiverUI.wait(t, "permission-request").(discovery.SenderInfo)
	os.Remove(src)
	receiver.ReceiveFilePermission(req.ID, req.TransferId, FileReceivePermissionResponse{
		Mode: pb.PermissionMode_PERMISSION_MODE_ALL,
	})
	want := map[string]string{"id": req.Files[0].ID, "file": "notes.txt", "reason": "The file can't be read"}
	wantFields(t, "transfer-failed", senderUI.wait(t, "transfer-failed"), want)
	wantFields(t, "receiving-failed", receiverUI.wait(t, "receiving-failed"), want)
}

// begin offers a 40 MB file, accepts it, and waits until it is under way.
func begin(t *testing.T, sender, receiver *App, senderUI, receiverUI *uiLog, path string) string {
	t.Helper()
	receiverUI.reset()
	senderUI.reset()
	go func() { _, _ = sender.SendFileToPeer(receiver.identity.ID(), []string{path}) }()
	req := receiverUI.wait(t, "permission-request").(discovery.SenderInfo)
	receiver.ReceiveFilePermission(req.ID, req.TransferId, FileReceivePermissionResponse{
		Mode: pb.PermissionMode_PERMISSION_MODE_ALL,
	})
	receiverUI.wait(t, "receiving-started")
	senderUI.wait(t, "transfer-start")
	return req.Files[0].ID
}

func bigFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(path, make([]byte, 40<<20), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCancelTransfer(t *testing.T) {
	useTempConfig(t)
	sender, senderUI := newTestApp(t, "sender", true)
	receiver, receiverUI := newTestApp(t, "receiver", true)
	connectAppsVia(t, sender, receiver, func(c net.Conn) net.Conn { return throttled{c} })
	path := bigFile(t)

	id := begin(t, sender, receiver, senderUI, receiverUI, path)
	total := strconv.Itoa(40 << 20)
	progress := senderUI.wait(t, "transfer-progress")
	wantFields(t, "transfer-progress", progress, map[string]string{"id": id, "total": total})
	if sent, _ := strconv.Atoi(progress.(map[string]string)["sent"]); sent <= 0 || sent >= 40<<20 {
		t.Errorf("progress says %d bytes are sent", sent)
	}
	wantFields(t, "receiving-progress", receiverUI.wait(t, "receiving-progress"), map[string]string{"id": id, "totalBytes": total})
	sender.CancelTransfer(id)
	wantFields(t, "transfer-failed", senderUI.wait(t, "transfer-failed"), map[string]string{"id": id, "cancelled": "here"})
	wantFields(t, "receiving-failed", receiverUI.wait(t, "receiving-failed"), map[string]string{
		"id": id, "cancelled": "there", "reason": "Cancelled on sender name"})

	id = begin(t, sender, receiver, senderUI, receiverUI, path)
	receiver.CancelTransfer(id)
	wantFields(t, "receiving-failed", receiverUI.wait(t, "receiving-failed"), map[string]string{"cancelled": "here"})
	wantFields(t, "transfer-failed", senderUI.wait(t, "transfer-failed"), map[string]string{"cancelled": "there"})
	if got := statuses(t, sender); got["SENT big.bin CANCELLED"] == 0 || got["SENT big.bin FAILED"] != 0 {
		t.Errorf("history: %v", got)
	}
	sender.CancelTransfer(id) // too late: nothing happens
}

// The sender is back before the receiver has noticed that the old connection
// is dead.
func TestReconnectingResumesAndExitCleansUp(t *testing.T) {
	useTempConfig(t)
	sender, senderUI := newTestApp(t, "sender", true)
	receiver, receiverUI := newTestApp(t, "receiver", true)
	slow := func(c net.Conn) net.Conn { return throttled{c} }
	connectAppsVia(t, sender, receiver, slow)
	path := bigFile(t)
	begin(t, sender, receiver, senderUI, receiverUI, path)
	time.Sleep(100 * time.Millisecond)

	connectAppsVia(t, sender, receiver, slow) // replaces the first one
	receiverUI.wait(t, "receiving-failed")
	receiverUI.reset()
	go func() { _, _ = sender.SendFileToPeer(receiver.identity.ID(), []string{path}) }()
	req := receiverUI.wait(t, "permission-request").(discovery.SenderInfo)
	if got := req.Files[0].Received; got <= 0 || got >= 40<<20 {
		t.Errorf("the request says %d bytes are here already", got)
	}
	receiver.ReceiveFilePermission(req.ID, req.TransferId, FileReceivePermissionResponse{
		Mode: pb.PermissionMode_PERMISSION_MODE_ALL,
	})
	receiverUI.wait(t, "receiving-progress")

	// Quitting now leaves nothing behind.
	receiver.Shutdown()
	if left, _ := os.ReadDir(receiver.currentSettings().DownloadPath); len(left) != 0 {
		t.Errorf("left %s behind", left[0].Name())
	}
}

func TestConnectErrorsAreExplained(t *testing.T) {
	eren := discovery.Peer{UserName: "Eren", Version: "2"}
	for want, err := range map[string]error{
		"older version":    &transport.IncompatibleError{Peer: eren, SelfVersion: "3"},
		"Another device":   fmt.Errorf("x: %w", transport.ErrWrongDevice),
		"Couldn't reach E": errors.New("refused"),
	} {
		if got := connectError(err, eren).Error(); !strings.Contains(got, want) || !strings.Contains(got, "Eren") {
			t.Errorf("%v is explained as %q", err, got)
		}
	}
}

func TestSenderLearnsThatAnOfferWasDeclined(t *testing.T) {
	useTempConfig(t)
	sender, _ := newTestApp(t, "sender", true)
	receiver, receiverUI := newTestApp(t, "receiver", true)
	connectApps(t, sender, receiver)
	src := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(src, []byte("hello"), 0644)

	type result struct {
		answer string
		err    error
	}
	sent := make(chan result, 1)
	go func() {
		answer, err := sender.SendFileToPeer(receiver.identity.ID(), []string{src})
		sent <- result{answer, err}
	}()
	req := receiverUI.wait(t, "permission-request").(discovery.SenderInfo)
	select {
	case r := <-sent:
		t.Fatalf("returned %+v before the answer", r)
	default:
	}
	receiver.ReceiveFilePermission(req.ID, req.TransferId, FileReceivePermissionResponse{
		Mode: pb.PermissionMode_PERMISSION_MODE_NONE,
	})
	if r := <-sent; r.err != nil || r.answer != offerDeclined {
		t.Errorf("got %+v, want %q", r, offerDeclined)
	}
}
