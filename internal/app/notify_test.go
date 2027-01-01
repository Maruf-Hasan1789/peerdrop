package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
)

type fakeNotifier struct {
	mu  sync.Mutex
	log []string
	err error
}

func (f *fakeNotifier) add(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, s)
}
func (f *fakeNotifier) send(_, title, body string) error {
	f.add(title + " | " + body)
	return f.err
}
func (f *fakeNotifier) remove(string) { f.add("removed") }
func (f *fakeNotifier) raise()        { f.add("raised") }

func (f *fakeNotifier) entries() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.log...)
}

func (f *fakeNotifier) wait(t *testing.T, want ...string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		all := "\n" + strings.Join(f.entries(), "\n") + "\n"
		missing := false
		for _, w := range want {
			missing = missing || !strings.Contains(all, "\n"+w+"\n")
		}
		if !missing {
			return
		}
	}
	t.Fatalf("got %q, want %q", f.entries(), want)
}

func TestNotifications(t *testing.T) {
	useTempConfig(t)
	sender, senderUI := newTestApp(t, "sender", true)
	receiver, receiverUI := newTestApp(t, "receiver", true)
	out, in := &fakeNotifier{}, &fakeNotifier{}
	sender.notifier, receiver.notifier = out, in
	receiver.SetWindowFocused(false) // the sender's window stays in use
	connectApps(t, sender, receiver)

	dir := t.TempDir()
	var paths []string
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		paths = append(paths, filepath.Join(dir, name))
		os.WriteFile(paths[len(paths)-1], []byte(name), 0644)
	}
	offer := func(paths ...string) discovery.SenderInfo {
		receiverUI.reset()
		go func() { _, _ = sender.SendFileToPeer(receiver.identity.ID(), paths) }()
		return receiverUI.wait(t, "permission-request").(discovery.SenderInfo)
	}
	answer := func(req discovery.SenderInfo, mode pb.PermissionMode) {
		receiver.ReceiveFilePermission(req.ID, req.TransferId, FileReceivePermissionResponse{Mode: mode})
	}

	req := offer(paths...)
	if !req.Notified {
		t.Error("the window comes to the front in spite of the notification")
	}
	in.wait(t, "sender name wants to send you files | 3 items")
	answer(req, pb.PermissionMode_PERMISSION_MODE_ALL)
	in.wait(t, "removed", "Received from sender name | 3 items") // one for all three
	senderUI.wait(t, "transfer-complete")
	time.Sleep(finishedDelay + 200*time.Millisecond)
	if got := out.entries(); len(got) != 0 {
		t.Errorf("notified while the window is in use: %q", got)
	}
	if got := in.entries(); len(got) != 3 {
		t.Errorf("notifications: %q", got)
	}

	// The other way round.
	receiver.SetWindowFocused(true)
	sender.SetWindowFocused(false)
	req = offer(paths[0])
	if req.Notified {
		t.Error("notified about a request that is on screen")
	}
	answer(req, pb.PermissionMode_PERMISSION_MODE_NONE)
	out.wait(t, "receiver name declined the files | 1 item")

	// If the system refuses, the window has to do.
	receiver.SetWindowFocused(false)
	in.err = errors.New("no")
	answer(offer(paths[0]), pb.PermissionMode_PERMISSION_MODE_NONE)
	in.wait(t, "raised")
}

func TestSummarize(t *testing.T) {
	ok := outcome{name: "a.txt", peer: "Eren"}
	sent := outcome{name: "b.txt", peer: "Eren", sending: true}
	bad := outcome{name: "c.txt", peer: "Eren", reason: "Not enough disk space"}
	badSent := outcome{name: "d.txt", peer: "Eren", sending: true, reason: "The file can't be read"}
	for want, outcomes := range map[string][]outcome{
		"Received from Eren | a.txt":                                {ok},
		"Sent to Eren | 2 items":                                    {sent, sent},
		"Couldn't receive from Eren | c.txt: Not enough disk space": {bad},
		"Couldn't send to Eren | 2 items":                           {badSent, badSent},
		"Transfers finished | 1 received · 2 sent":                  {ok, sent, sent},
		"Some transfers failed | 1 received · 1 failed":             {ok, bad},
	} {
		if title, body := summarize(outcomes); title+" | "+body != want {
			t.Errorf("got %q, want %q", title+" | "+body, want)
		}
	}
}

// Names come from other devices.
func TestNotificationTextIsHarmless(t *testing.T) {
	for in, want := range map[string]string{
		"holiday 👨‍👩‍👧.jpg":               "holiday 👨‍👩‍👧.jpg",
		"R&D.pdf":                         "R&D.pdf",
		`]]></text><action x="calc">.txt`: `)))(/text)(action x="calc").txt`,
		"a\nb\x00c\r.txt":                 "a b c .txt",
		"photo\u202egpj.exe":              "photogpj.exe",
		"\xff.txt":                        "?.txt",
	} {
		if got := notificationText(in, 80); got != want {
			t.Errorf("%q becomes %q, want %q", in, got, want)
		}
	}
	if got := []rune(notificationText(strings.Repeat("é", 100), 80)); len(got) != 80 || got[79] != '…' {
		t.Errorf("long text has %d characters", len(got))
	}
}
