package app

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/session"
	transport2 "github.com/Maruf-Hasan1789/peerdrop/internal/transport"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	transport "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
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
	self := discovery.Peer{ID: name + "-id", Name: name, UserName: name + " name", Version: discovery.ProtocolVersion}
	a := NewApp(discovery.New(self))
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
	l, err := transport.NewListener()
	if err != nil {
		t.Fatal(err)
	}
	go l.Serve(context.Background(), receiver.discovery.Self, receiver.HandleConnection)
	t.Cleanup(func() { l.Close() })

	target, self := receiver.discovery.Self(), sender.discovery.Self()
	target.Port = l.GetPort()
	target.Addresses = []net.IP{net.IPv4(127, 0, 0, 1)}
	conn, err := (&transport.Dialer{}).Dial(context.Background(), target, &self)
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
	go func() { sent <- sender.SendFileToPeer("receiver-id", []string{src}) }()

	// The receiver is asked first, and sees who is asking.
	req := receiverUI.wait(t, "permission-request").(discovery.SenderInfo)
	if req.ID != "sender-id" || req.UserName != "sender name" || len(req.Files) != 1 ||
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
	key := map[string]string{"id": id, "peerId": "receiver-id", "transferId": req.TransferId + id}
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
	if err := sender.SendFileToPeer("receiver-id", []string{src}); err != nil {
		t.Fatal(err)
	}
	receiverUI.wait(t, "file-received")
}

func TestDecliningTellsTheSender(t *testing.T) {
	useTempConfig(t)
	sender, senderUI := newTestApp(t, "sender", true)
	receiver, receiverUI := newTestApp(t, "receiver", true)
	connectApps(t, sender, receiver)

	src := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(src, []byte("hello"), 0644)
	go func() { _ = sender.SendFileToPeer("receiver-id", []string{src}) }()
	req := receiverUI.wait(t, "permission-request").(discovery.SenderInfo)
	receiver.ReceiveFilePermission(req.ID, req.TransferId, FileReceivePermissionResponse{
		Mode: pb.PermissionMode_PERMISSION_MODE_NONE,
	})
	wantFields(t, "transfer-permission-denied", senderUI.wait(t, "transfer-permission-denied"),
		map[string]string{"peerId": "receiver-id", "transferId": req.TransferId})
}

func TestUnansweredRequestIsDeclined(t *testing.T) {
	useTempConfig(t)
	sender, senderUI := newTestApp(t, "sender", true)
	receiver, receiverUI := newTestApp(t, "receiver", true)
	receiver.requestTimeout = 50 * time.Millisecond
	connectApps(t, sender, receiver)

	src := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(src, []byte("hello"), 0644)
	if err := sender.SendFileToPeer("receiver-id", []string{src}); err != nil {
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
	go func() { _ = sender.SendFileToPeer("receiver-id", []string{src}) }()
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
	go func() { _ = sender.SendFileToPeer("receiver-id", []string{src}) }()
	req := receiverUI.wait(t, "permission-request").(discovery.SenderInfo)
	os.Remove(src)
	receiver.ReceiveFilePermission(req.ID, req.TransferId, FileReceivePermissionResponse{
		Mode: pb.PermissionMode_PERMISSION_MODE_ALL,
	})
	want := map[string]string{"id": req.Files[0].ID, "file": "notes.txt", "reason": "The file can't be read"}
	wantFields(t, "transfer-failed", senderUI.wait(t, "transfer-failed"), want)
	wantFields(t, "receiving-failed", receiverUI.wait(t, "receiving-failed"), want)
}
