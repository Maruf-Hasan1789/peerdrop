package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/session"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
)

func entry(i int) transferHistory {
	return transferHistory{Peer: "p", FileName: fmt.Sprintf("%d.txt", i), TimeStamp: int64(i)}
}

func names(t *testing.T, h *history) []string {
	t.Helper()
	all, err := h.all()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range all {
		out = append(out, e.FileName)
	}
	return out
}

func TestHistoryKeepsEachTransferOnce(t *testing.T) {
	useTempConfig(t)
	h := &history{}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := h.add(entry(i)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	// Both the running app and the next start see exactly 20.
	for where, h := range map[string]*history{"running": h, "restarted": {}} {
		if n := len(names(t, h)); n != 20 {
			t.Errorf("%s: %d entries, want 20", where, n)
		}
	}
}

func TestHistoryDropsTheOldest(t *testing.T) {
	useTempConfig(t)
	h := &history{loaded: true}
	for i := 0; i < maxHistory; i++ {
		h.entries = append(h.entries, entry(i))
	}
	if err := h.add(entry(maxHistory)); err != nil {
		t.Fatal(err)
	}
	got := names(t, &history{})
	if len(got) != maxHistory || got[0] != "1.txt" || got[maxHistory-1] != fmt.Sprintf("%d.txt", maxHistory) {
		t.Errorf("%d entries from %s to %s", len(got), got[0], got[len(got)-1])
	}
}

func TestClearedHistoryStaysCleared(t *testing.T) {
	useTempConfig(t)
	h := &history{}
	_ = h.add(entry(1))
	if err := h.clear(); err != nil {
		t.Fatal(err)
	}
	_ = h.add(entry(2))
	if got := names(t, &history{}); len(got) != 1 || got[0] != "2.txt" {
		t.Errorf("after clearing: %v", got)
	}
}

func TestOldDuplicatedAndBrokenFiles(t *testing.T) {
	useTempConfig(t)
	path, err := historyFilePath()
	if err != nil {
		t.Fatal(err)
	}
	// What older versions wrote: the list repeated with every transfer.
	data, _ := json.Marshal([]transferHistory{entry(1), entry(1), entry(2), entry(1), entry(1), entry(2), entry(3)})
	os.WriteFile(path, data, 0644)
	if got := names(t, &history{}); len(got) != 3 {
		t.Errorf("repeats not removed: %v", got)
	}

	os.WriteFile(path, []byte("{broken"), 0644)
	h := &history{}
	if err := h.add(entry(4)); err != nil {
		t.Fatal(err)
	}
	if got := names(t, &history{}); len(got) != 1 {
		t.Errorf("after a broken file: %v", got)
	}
	if kept, _ := os.ReadFile(path + ".corrupt"); string(kept) != "{broken" {
		t.Error("the broken file was not kept")
	}
}

// statuses returns "name status" for every entry of an app's history.
func statuses(t *testing.T, a *App) map[string]int {
	t.Helper()
	all, err := a.GetTransferHistories()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, e := range all {
		out[e.TransferType+" "+e.FileName+" "+e.Status]++
	}
	return out
}

func TestFailuresAreRecordedOnceEach(t *testing.T) {
	useTempConfig(t)
	sender, _ := newTestApp(t, "sender", true)
	receiver, _ := newTestApp(t, "receiver", true)
	s := connectApps(t, sender, receiver)
	e := outgoingEvents{app: sender}
	for round := 1; round <= 2; round++ {
		for _, n := range []string{"a", "b", "c"} {
			e.SendStarted(s, session.Item{TransferID: "t", ID: n, Name: n})
		}
		for _, n := range []string{"a", "b", "c"} {
			e.SendFailed(s, session.Item{TransferID: "t", ID: n, Name: n}, os.ErrClosed)
		}
		for _, n := range []string{"a", "b", "c"} {
			if got := statuses(t, sender)["SENT "+n+" FAILED"]; got != round {
				t.Errorf("round %d: %s recorded %d times", round, n, got)
			}
		}
	}
}

func TestDeclinedItemsAreRecordedAsDeclined(t *testing.T) {
	useTempConfig(t)
	sender, _ := newTestApp(t, "sender", true)
	receiver, receiverUI := newTestApp(t, "receiver", true)
	s := connectApps(t, sender, receiver)
	dir := t.TempDir()
	var paths []string
	for _, n := range []string{"yes.txt", "no.txt"} {
		p := filepath.Join(dir, n)
		os.WriteFile(p, []byte("hello"), 0644)
		paths = append(paths, p)
	}
	go func() { _, _ = sender.SendFileToPeer(receiver.identity.ID(), paths) }()
	req := receiverUI.wait(t, "permission-request").(discovery.SenderInfo)
	receiver.ReceiveFilePermission(req.ID, req.TransferId, FileReceivePermissionResponse{
		Mode:  pb.PermissionMode_PERMISSION_MODE_PARTIAL,
		Files: map[string]bool{req.Files[0].ID: true, req.Files[1].ID: false},
	})
	receiverUI.wait(t, "file-received")
	_ = s.Close()
	time.Sleep(100 * time.Millisecond) // the receiver handles the lost connection

	got := statuses(t, receiver)
	if got["RECEIVED yes.txt COMPLETED"] != 1 || got["RECEIVED no.txt DECLINED"] != 1 {
		t.Errorf("history: %v", got)
	}
	if got["RECEIVED no.txt FAILED"] != 0 {
		t.Error("a declined file was later recorded as failed")
	}
}
