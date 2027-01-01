package session

import (
	"bytes"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// slowConn takes a moment for every chunk, so that a test can step in, and
// counts what is written.
type slowConn struct {
	net.Conn
	written atomic.Int64
}

func (c *slowConn) Write(b []byte) (int, error) {
	if len(b) > 100_000 {
		time.Sleep(5 * time.Millisecond)
	}
	c.written.Add(int64(len(b)))
	return c.Conn.Write(b)
}

func TestCancelFromEitherSide(t *testing.T) {
	for _, bySender := range []bool{true, false} {
		files := map[string][]byte{"big.bin": randomBytes(1, 40<<20), "other.bin": randomBytes(2, 3<<20)}
		src := writeFiles(t, files)
		sender, receiver := connectPeers(t, func(c net.Conn) net.Conn { return &slowConn{Conn: c} })
		receiver.KeepPartials(NewPartials())
		start(sender, receiver)
		send(t, sender, "t1", src, "big.bin", "other.bin")
		receiver.waitFor("receiving big.bin")

		by, other := sender, receiver
		if !bySender {
			by, other = receiver, sender
		}
		if !by.Cancel(by.id("big.bin")) {
			t.Fatal("nothing to cancel")
		}
		sender.waitFor("failed big.bin", "sent other.bin")
		receiver.waitFor("lost big.bin")
		if err := by.failure("big.bin"); !errors.Is(err, ErrCancelled) {
			t.Errorf("bySender=%v: who cancelled got %v", bySender, err)
		}
		if err := other.failure("big.bin"); !errors.Is(err, ErrPeerCancelled) {
			t.Errorf("bySender=%v: the other side got %v", bySender, err)
		}
		// The rest goes on, and a cancelled download is not kept.
		expectFiles(t, receiver, map[string][]byte{"other.bin": files["other.bin"]})
		if by.Cancel(by.id("big.bin")) || by.Cancel(by.id("other.bin")) || by.Cancel("nonsense") {
			t.Error("cancelled something that is not in progress")
		}
	}
}

// interrupted sends names from src until limit bytes are out, then loses the
// connection. It returns what the receiver kept, and its downloads.
func interrupted(t *testing.T, src string, limit int, names ...string) (*Partials, string) {
	t.Helper()
	partials := NewPartials()
	t.Cleanup(partials.Clear)
	sender, receiver := connectPeers(t, func(c net.Conn) net.Conn { return &cutConn{Conn: c, left: limit} })
	receiver.KeepPartials(partials)
	start(sender, receiver)
	send(t, sender, "t1", src, names...)
	receiver.waitFor("disconnected")
	sender.waitFor("disconnected")
	return partials, receiver.downloads
}

// again sends names on a new connection and returns how many bytes that took.
func again(t *testing.T, src string, partials *Partials, downloads string, names ...string) (*testPeer, *testPeer, *slowConn) {
	t.Helper()
	var conn *slowConn
	sender, receiver := connectPeers(t, func(c net.Conn) net.Conn { conn = &slowConn{Conn: c}; return conn })
	receiver.KeepPartials(partials)
	receiver.downloads = downloads
	start(sender, receiver)
	send(t, sender, "t2", src, names...)
	return sender, receiver, conn
}

func TestResumeSendsOnlyTheRest(t *testing.T) {
	files := map[string][]byte{"big.bin": randomBytes(1, 20<<20)}
	src := writeFiles(t, files)
	partials, dl := interrupted(t, src, 15<<20, "big.bin")
	if got := listDir(t, dl); len(got) != 1 || !strings.HasSuffix(got[0], stageSuffix) {
		t.Fatalf("after the interruption: %q", got)
	}

	sender, receiver, conn := again(t, src, partials, dl, "big.bin")
	sender.waitFor("sent big.bin")
	expectFiles(t, receiver, files)
	if n := conn.written.Load(); n > 8<<20 {
		t.Errorf("sent %d MB again, want about 5", n>>20)
	}
	if len(partials.kept) != 0 {
		t.Error("still kept after finishing")
	}
}

func TestResumeFolder(t *testing.T) {
	files := map[string][]byte{
		"Album/1.jpg": randomBytes(1, 4<<20), "Album/2/a.jpg": randomBytes(2, 4<<20), "Album/2/b.jpg": randomBytes(3, 4<<20),
		"Album/3.jpg": randomBytes(4, 4<<20), "Album/empty": nil,
	}
	src := writeFiles(t, files)
	os.Mkdir(filepath.Join(src, "Album", "hollow"), 0755)
	partials, dl := interrupted(t, src, 10<<20, "Album")
	sender, receiver, conn := again(t, src, partials, dl, "Album")
	sender.waitFor("sent Album")
	expectFiles(t, receiver, files, "Album/", "Album/2/", "Album/hollow/")
	if n := conn.written.Load(); n > 9<<20 {
		t.Errorf("sent %d MB again, want about 6", n>>20)
	}
}

func TestResumeSurvivesSeveralInterruptions(t *testing.T) {
	files := map[string][]byte{"big.bin": randomBytes(1, 20<<20)}
	src := writeFiles(t, files)
	partials, dl := interrupted(t, src, 6<<20, "big.bin")
	for range 2 {
		sender, receiver := connectPeers(t, func(c net.Conn) net.Conn { return &cutConn{Conn: c, left: 6 << 20} })
		receiver.KeepPartials(partials)
		receiver.downloads = dl
		start(sender, receiver)
		send(t, sender, "t", src, "big.bin")
		receiver.waitFor("disconnected")
	}
	sender, receiver, _ := again(t, src, partials, dl, "big.bin")
	sender.waitFor("sent big.bin")
	expectFiles(t, receiver, files)
}

func TestChangedFileStartsAgain(t *testing.T) {
	src := writeFiles(t, map[string][]byte{"big.bin": randomBytes(1, 20<<20)})
	partials, dl := interrupted(t, src, 15<<20, "big.bin")
	changed := randomBytes(2, 20<<20)
	os.WriteFile(filepath.Join(src, "big.bin"), changed, 0644)
	later := time.Now().Add(time.Minute)
	os.Chtimes(filepath.Join(src, "big.bin"), later, later)

	sender, receiver, conn := again(t, src, partials, dl, "big.bin")
	sender.waitFor("sent big.bin")
	if got, _ := os.ReadFile(filepath.Join(receiver.downloads, "big.bin")); !bytes.Equal(got, changed) {
		t.Error("old and new content were mixed")
	}
	if n := conn.written.Load(); n < 20<<20 {
		t.Errorf("sent only %d MB", n>>20)
	}
	partials.Clear() // the old one would otherwise stay for a while
	expectFiles(t, receiver, map[string][]byte{"big.bin": changed})
}

// Even if a change goes unnoticed, the hash of the whole file catches it.
func TestUnnoticedChangeIsNeverSaved(t *testing.T) {
	src := writeFiles(t, map[string][]byte{"big.bin": randomBytes(1, 20<<20)})
	path := filepath.Join(src, "big.bin")
	info, _ := os.Stat(path)
	partials, dl := interrupted(t, src, 15<<20, "big.bin")
	changed := randomBytes(2, 20<<20)
	os.WriteFile(path, changed, 0644)
	os.Chtimes(path, info.ModTime(), info.ModTime())

	sender, receiver, _ := again(t, src, partials, dl, "big.bin")
	sender.waitFor("failed big.bin")
	if err := sender.failure("big.bin"); !errors.Is(err, ErrDamaged) {
		t.Errorf("err = %v, want ErrDamaged", err)
	}
	expectFiles(t, receiver, nil)
	send(t, sender, "t3", src, "big.bin") // starts from the beginning
	sender.waitFor("sent big.bin")
	expectFiles(t, receiver, map[string][]byte{"big.bin": changed})
}

func TestTamperedPartialStartsAgain(t *testing.T) {
	files := map[string][]byte{"big.bin": randomBytes(1, 20<<20)}
	for name, tamper := range map[string]func(path string){
		"shorter": func(p string) { os.Truncate(p, 1000) },
		"deleted": func(p string) { os.Remove(p) },
		"symlink": func(p string) { os.Remove(p); os.Symlink(filepath.Join(filepath.Dir(p), "..", "elsewhere"), p) },
	} {
		t.Run(name, func(t *testing.T) {
			src := writeFiles(t, files)
			partials, dl := interrupted(t, src, 15<<20, "big.bin")
			tamper(filepath.Join(dl, "big.bin"+stageSuffix))
			sender, receiver, _ := again(t, src, partials, dl, "big.bin")
			sender.waitFor("sent big.bin")
			expectFiles(t, receiver, files)
		})
	}
}

func TestKeptDownloadsExpire(t *testing.T) {
	src := writeFiles(t, map[string][]byte{"big.bin": randomBytes(1, 20<<20)})
	partials := NewPartials()
	partials.keepFor = 50 * time.Millisecond
	sender, receiver := connectPeers(t, func(c net.Conn) net.Conn { return &cutConn{Conn: c, left: 6 << 20} })
	receiver.KeepPartials(partials)
	start(sender, receiver)
	send(t, sender, "t1", src, "big.bin")
	receiver.waitFor("disconnected")
	for deadline := time.Now().Add(5 * time.Second); len(receiver.files()) > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("still there: %q", receiver.files())
		}
	}
}

// Someone else sending the same item must not get at it.
func TestPartialsBelongToOnePeer(t *testing.T) {
	src := writeFiles(t, map[string][]byte{"a": []byte("x")})
	roots, _ := buildOffer([]string{filepath.Join(src, "a")})
	same, _ := buildOffer([]string{filepath.Join(src, "a")})
	if partialKey("eren", roots[0]) != partialKey("eren", same[0]) {
		t.Error("the same item is not recognized")
	}
	if partialKey("eren", roots[0]) == partialKey("mikasa", roots[0]) {
		t.Error("shared between peers")
	}
}
