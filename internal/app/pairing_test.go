package app

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	transport "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
)

// startPairing connects a to b for pairing, as PairDevice does after
// discovery.
func startPairing(t *testing.T, a, b *App) {
	t.Helper()
	l, err := transport.NewListener(b.identity)
	if err != nil {
		t.Fatal(err)
	}
	go l.Serve(context.Background(), b.discovery.Self, b.HandleConnection)
	t.Cleanup(func() { l.Close() })
	raw, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(l.GetPort())))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := (&transport.Dialer{Identity: a.identity, Pairing: true}).Connect(context.Background(), raw, a.discovery.Self(), b.identity.ID())
	if err != nil {
		t.Fatal(err)
	}
	p := a.beginPairing()
	if p == nil {
		t.Fatal("already pairing")
	}
	go a.runPairing(p, conn, true)
}

func field(t *testing.T, l *uiLog, event, key string) any {
	t.Helper()
	return l.wait(t, event).(map[string]any)[key]
}

func isTrusted(a, b *App) bool {
	_, ok := a.trusted.Get(b.identity.ID())
	return ok
}

func pairApps(t *testing.T, a, b *App, aUI, bUI *uiLog) {
	t.Helper()
	startPairing(t, a, b)
	if x, y := field(t, aUI, "pairing-code", "code"), field(t, bUI, "pairing-code", "code"); x != y {
		t.Fatalf("codes %v and %v", x, y)
	}
	a.AnswerPairing(field(t, aUI, "pairing-code", "id").(string), true)
	if isTrusted(a, b) || isTrusted(b, a) {
		t.Error("trusted after one answer")
	}
	b.AnswerPairing(field(t, bUI, "pairing-code", "id").(string), true)
	for _, l := range []*uiLog{aUI, bUI} {
		if ok := field(t, l, "pairing-ended", "ok"); ok != true {
			t.Fatal("pairing failed")
		}
	}
}

func TestPairingMakesBothTrusted(t *testing.T) {
	a, aUI := newTestApp(t, "a", true)
	b, bUI := newTestApp(t, "b", true)
	pairApps(t, a, b, aUI, bUI)
	if !isTrusted(a, b) || !isTrusted(b, a) {
		t.Error("not trusted by both")
	}
	if field(t, aUI, "pairing-code", "incoming") != false || field(t, bUI, "pairing-code", "incoming") != true {
		t.Error("the wrong side is told that it is incoming")
	}
	if dto := a.peerDTO(b.discovery.Self()); !dto.Trusted || dto.Lookalike {
		t.Errorf("listed as %+v", dto)
	}
	// Someone else with the same name.
	if dto := a.peerDTO(discovery.Peer{ID: "x", UserName: "B NAME"}); dto.Trusted || !dto.Lookalike {
		t.Errorf("a lookalike is listed as %+v", dto)
	}
	if err := a.RemoveTrustedDevice(b.identity.ID()); err != nil || isTrusted(a, b) {
		t.Error("still trusted", err)
	}
}

func TestCancelledPairingTrustsNobody(t *testing.T) {
	a, aUI := newTestApp(t, "a", true)
	b, bUI := newTestApp(t, "b", true)
	startPairing(t, a, b)
	a.AnswerPairing(field(t, aUI, "pairing-code", "id").(string), true)
	b.AnswerPairing("another pairing", true) // ignored
	b.AnswerPairing(field(t, bUI, "pairing-code", "id").(string), false)
	if m := field(t, aUI, "pairing-ended", "message"); m != "Pairing was cancelled on b name." {
		t.Errorf("a is told %q", m)
	}
	if m := field(t, bUI, "pairing-ended", "message"); m != "" {
		t.Errorf("b is told %q", m)
	}
	if isTrusted(a, b) || isTrusted(b, a) {
		t.Error("trusted")
	}
	b.AnswerPairing(field(t, bUI, "pairing-code", "id").(string), true) // too late: must not block
}

func TestOnePairingAtATime(t *testing.T) {
	a, aUI := newTestApp(t, "a", true)
	b, _ := newTestApp(t, "b", true)
	other, otherUI := newTestApp(t, "other", true)
	startPairing(t, a, b)
	field(t, aUI, "pairing-code", "id")
	startPairing(t, other, b)
	if m := field(t, otherUI, "pairing-ended", "message"); m != "Another pairing is open on b name. Try again when it is finished." {
		t.Errorf("told %q", m)
	}
}

func TestTrustedDevicesCanSendWithoutAsking(t *testing.T) {
	useTempConfig(t)
	sender, senderUI := newTestApp(t, "sender", true)
	receiver, receiverUI := newTestApp(t, "receiver", true)
	pairApps(t, sender, receiver, senderUI, receiverUI)
	connectApps(t, sender, receiver)
	src := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(src, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}

	// Trusting alone is not a permission.
	go func() { _, _ = sender.SendFileToPeer(receiver.identity.ID(), []string{src}) }()
	req := receiverUI.wait(t, "permission-request").(discovery.SenderInfo)
	if !req.Trusted || req.Lookalike {
		t.Errorf("request %+v", req)
	}
	receiver.expireRequest(req.TransferId)
	senderUI.wait(t, "transfer-permission-denied")

	if err := receiver.SetAutoAccept(sender.identity.ID(), true); err != nil {
		t.Fatal(err)
	}
	receiverUI.reset()
	if _, err := sender.SendFileToPeer(receiver.identity.ID(), []string{src}); err != nil {
		t.Fatal(err)
	}
	receiverUI.wait(t, "file-received")

	// Removing the device ends it, even on the open connection.
	if err := receiver.RemoveTrustedDevice(sender.identity.ID()); err != nil {
		t.Fatal(err)
	}
	receiverUI.reset()
	go func() { _, _ = sender.SendFileToPeer(receiver.identity.ID(), []string{src}) }()
	if req := receiverUI.wait(t, "permission-request").(discovery.SenderInfo); req.Trusted {
		t.Error("still trusted")
	}
}

func TestTrustedDeviceKeepsItsCurrentName(t *testing.T) {
	useTempConfig(t)
	a, _ := newTestApp(t, "a", true)
	b, _ := newTestApp(t, "b", true)
	if err := b.trusted.Add(a.identity.ID(), "old name"); err != nil {
		t.Fatal(err)
	}
	connectApps(t, a, b)
	for deadline := time.Now().Add(5 * time.Second); b.trusted.All()[0].Name != "a name"; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("still called %q", b.trusted.All()[0].Name)
		}
	}
}
