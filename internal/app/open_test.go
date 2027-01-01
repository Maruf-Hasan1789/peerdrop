package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Maruf-Hasan1789/peerdrop/internal/opener"
)

func TestOpenAndShowReceivedItems(t *testing.T) {
	useTempConfig(t)
	sender, senderUI := newTestApp(t, "sender", true)
	receiver, receiverUI := newTestApp(t, "receiver", false)
	var opened []string
	pretend := func(path string) error {
		if _, err := os.Lstat(path); err != nil {
			return err
		}
		opened = append(opened, path)
		return nil
	}
	receiver.openFile, receiver.showFile = pretend, pretend
	connectApps(t, sender, receiver)

	downloads := receiver.settings.DownloadPath
	os.WriteFile(filepath.Join(downloads, "notes.txt"), []byte("mine"), 0644)
	src := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(src, []byte("hello"), 0644)
	if _, err := sender.SendFileToPeer(receiver.identity.ID(), []string{src}); err != nil {
		t.Fatal(err)
	}
	got := receiverUI.wait(t, "file-received").(map[string]interface{})
	id, _ := got["savedId"].(string)
	saved := filepath.Join(downloads, "notes (1).txt") // not the user's own file
	if got["file"] != "notes (1).txt" || got["openable"] != true || id == "" || id == got["id"] {
		t.Fatalf("file-received: %v", got)
	}

	history, err := receiver.GetTransferHistories()
	if err != nil || len(history) == 0 || history[len(history)-1].SavedID != id || !history[len(history)-1].Openable {
		t.Fatalf("history: %+v, %v", history, err)
	}
	// Both apps use the same file in this test, so write the receiver's last.
	senderUI.wait(t, "transfer-complete")
	receiver.history.mu.Lock()
	err = receiver.history.save()
	receiver.history.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	// The history is enough after a restart, and the running app is enough
	// after the history was cleared.
	restarted, _ := newTestApp(t, "receiver", false)
	restarted.openFile, restarted.showFile = pretend, pretend
	for _, a := range []*App{receiver, restarted} {
		if err := a.OpenReceived(id); err != nil {
			t.Error(err)
		}
	}
	if err := receiver.ClearTransferHistory(); err != nil {
		t.Fatal(err)
	}
	if err := receiver.ShowReceived(id); err != nil {
		t.Error(err)
	}
	if len(opened) != 3 || opened[0] != saved || opened[1] != saved || opened[2] != saved {
		t.Errorf("opened %q, want 3 times %q", opened, saved)
	}

	for _, unknown := range []string{"", "nonsense", got["id"].(string), saved} {
		if receiver.OpenReceived(unknown) == nil {
			t.Errorf("opened %q", unknown)
		}
	}
	os.Remove(saved)
	if receiver.ShowReceived(id) == nil {
		t.Error("showed a deleted file")
	}
	receiver.openFile = func(string) error { return opener.ErrUnsafe }
	if receiver.OpenReceived(id) == nil {
		t.Error("no error for an unsafe file")
	}
}
