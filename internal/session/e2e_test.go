package session

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func randomBytes(seed int64, size int) []byte {
	data := make([]byte, size)
	rand.New(rand.NewSource(seed)).Read(data)
	return data
}

// expectFiles checks that the downloads are exactly these files and folders,
// with this content.
func expectFiles(t *testing.T, p *testPeer, want map[string][]byte, folders ...string) {
	t.Helper()
	names := map[string]bool{}
	for name, data := range want {
		names[name] = true
		got, err := os.ReadFile(filepath.Join(p.downloads, filepath.FromSlash(name)))
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if !bytes.Equal(got, data) {
			t.Errorf("%s: content differs (%d vs %d bytes)", name, len(got), len(data))
		}
	}
	for _, f := range folders {
		names[f] = true
	}
	for _, f := range p.files() {
		if !names[f] {
			t.Errorf("unexpected %s in downloads", f)
		}
	}
}

func send(t *testing.T, from *testPeer, transferId, dir string, names ...string) {
	t.Helper()
	paths := make([]string, len(names))
	for i, n := range names {
		paths[i] = filepath.Join(dir, n)
	}
	if err := from.SendToPeer(transferId, paths); err != nil && !errors.Is(err, ErrDeclined) {
		t.Errorf("SendToPeer(%s): %v", transferId, err)
	}
}

func TestEndToEndTransfer(t *testing.T) {
	files := map[string][]byte{
		"video.bin":             randomBytes(1, 1_300_000), // 3 chunks of 512 KB
		"Album/a.jpg":           randomBytes(2, 70_000),
		"Album/trip/day1/b.jpg": randomBytes(3, 600_000),
	}
	src := writeFiles(t, files)
	sender, receiver := connectPeers(t, nil)
	// The user already has a file with the same name: it must be kept.
	os.WriteFile(filepath.Join(receiver.downloads, "video.bin"), []byte("mine"), 0644)
	start(sender, receiver)

	send(t, sender, "t1", src, "video.bin", "Album")
	receiver.waitFor("receiving video.bin", "received video.bin", "receiving Album", "received Album")
	sender.waitFor("sending video.bin", "sent video.bin", "sending Album", "sent Album")

	expectFiles(t, receiver, map[string][]byte{
		"video.bin":             []byte("mine"),
		"video (1).bin":         files["video.bin"],
		"Album/a.jpg":           files["Album/a.jpg"],
		"Album/trip/day1/b.jpg": files["Album/trip/day1/b.jpg"],
	}, "Album/", "Album/trip/", "Album/trip/day1/")
}

func TestOnlyAcceptedItemsArrive(t *testing.T) {
	files := map[string][]byte{
		"yes.txt":     randomBytes(1, 9_000),
		"no.txt":      randomBytes(2, 9_000),
		"Docs/a.txt":  randomBytes(3, 600_000),
		"Junk/b.txt":  randomBytes(4, 600_000),
		"Docs/c/d.md": randomBytes(5, 10),
	}
	src := writeFiles(t, files)
	sender, receiver := connectPeers(t, nil)
	receiver.accept = func(name string) bool { return name == "yes.txt" || name == "Docs" }
	start(sender, receiver)

	send(t, sender, "t1", src, "yes.txt", "no.txt", "Docs", "Junk")
	receiver.waitFor("received yes.txt", "received Docs")
	sender.waitFor("sent yes.txt", "sent Docs")

	for _, name := range []string{"no.txt", "Junk"} {
		if sender.count("sending "+name) > 0 {
			t.Errorf("%s was sent without being accepted", name)
		}
	}
	expectFiles(t, receiver, map[string][]byte{
		"yes.txt": files["yes.txt"], "Docs/a.txt": files["Docs/a.txt"], "Docs/c/d.md": files["Docs/c/d.md"],
	}, "Docs/", "Docs/c/")
}

func TestDeclinedTransferSendsNothingAndSessionStaysUsable(t *testing.T) {
	files := map[string][]byte{"a.txt": randomBytes(1, 9_000), "b.txt": randomBytes(2, 9_000)}
	src := writeFiles(t, files)
	sender, receiver := connectPeers(t, nil)
	receiver.accept = func(name string) bool { return name == "b.txt" }
	start(sender, receiver)

	if err := sender.SendToPeer("t1", []string{filepath.Join(src, "a.txt")}); !errors.Is(err, ErrDeclined) {
		t.Errorf("got %v, want ErrDeclined", err)
	}
	sender.waitFor("declined t1")
	send(t, sender, "t2", src, "b.txt")
	receiver.waitFor("received b.txt")

	if sender.count("sending a.txt") > 0 {
		t.Error("a declined file was sent")
	}
	expectFiles(t, receiver, map[string][]byte{"b.txt": files["b.txt"]})
}

// Several transfers in both directions share one connection.
func TestTransfersAtOnceInBothDirections(t *testing.T) {
	const n = 4
	files := map[string][]byte{}
	for i := 0; i < n; i++ {
		files[fmt.Sprintf("%d.bin", i)] = randomBytes(int64(i), 1_200_000+i)
	}
	src := writeFiles(t, files)
	first, second := connectPeers(t, nil)
	start(first, second)

	var wg sync.WaitGroup
	for _, from := range []*testPeer{first, second} {
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(from *testPeer, i int) {
				defer wg.Done()
				send(t, from, fmt.Sprintf("%s-%d", from.peer.Name, i), src, fmt.Sprintf("%d.bin", i))
			}(from, i)
		}
	}
	wg.Wait()
	for _, p := range []*testPeer{first, second} {
		for i := 0; i < n; i++ {
			p.waitFor(fmt.Sprintf("received %d.bin", i), fmt.Sprintf("sent %d.bin", i))
		}
		expectFiles(t, p, files)
	}
}

func TestLargeFile(t *testing.T) {
	files := map[string][]byte{"big.bin": randomBytes(1, 32<<20+123)}
	src := writeFiles(t, files)
	sender, receiver := connectPeers(t, nil)
	start(sender, receiver)

	send(t, sender, "t1", src, "big.bin")
	receiver.waitFor("received big.bin")
	expectFiles(t, receiver, files)
}

// cutConn drops the connection once more than limit bytes have been written.
type cutConn struct {
	net.Conn
	mu   sync.Mutex
	left int
}

func (c *cutConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.left -= len(b); c.left < 0 {
		_ = c.Close()
	}
	return c.Conn.Write(b)
}

func TestDisconnectMidTransferCleansUp(t *testing.T) {
	src := writeFiles(t, map[string][]byte{
		"done.txt":         randomBytes(1, 1_000),
		"video.bin":        randomBytes(2, 8<<20),
		"Album/1/a.jpg":    randomBytes(3, 4<<20),
		"Album/2/b/c.jpg":  randomBytes(4, 4<<20),
		"Album/2/b/c2.jpg": randomBytes(5, 4<<20),
	})
	sender, receiver := connectPeers(t, func(c net.Conn) net.Conn { return &cutConn{Conn: c, left: 6 << 20} })
	os.WriteFile(filepath.Join(receiver.downloads, "video.bin"), []byte("mine"), 0644)
	start(sender, receiver)

	send(t, sender, "t1", src, "done.txt")
	receiver.waitFor("received done.txt")
	send(t, sender, "t2", src, "video.bin", "Album")
	receiver.waitFor("receiving video.bin", "receiving Album", "lost video.bin", "lost Album", "disconnected")
	sender.waitFor("failed video.bin", "failed Album", "disconnected")

	// Only the finished file and the user's own file are left.
	expectFiles(t, receiver, map[string][]byte{
		"done.txt": randomBytes(1, 1_000), "video.bin": []byte("mine"),
	})
	for _, name := range []string{"video.bin", "Album"} {
		if sender.count("sent "+name) > 0 || receiver.count("received "+name) > 0 {
			t.Errorf("%s was reported as finished", name)
		}
	}
}

// Each file of a folder used to be able to report the whole folder as sent.
func TestFolderIsReportedOnce(t *testing.T) {
	src := writeFiles(t, map[string][]byte{"Mix/a.txt": randomBytes(1, 5_000), "Mix/x.txt": nil, "Mix/y.txt": nil})
	sender, receiver := connectPeers(t, nil)
	start(sender, receiver)

	send(t, sender, "t1", src, "Mix")
	sender.waitFor("sent Mix")
	if n, m := sender.count("sent Mix"), receiver.count("received Mix"); n != 1 || m != 1 {
		t.Errorf("reported as sent %d and received %d times", n, m)
	}
}

func TestEmptyFilesAndFoldersArrive(t *testing.T) {
	files := map[string][]byte{"empty.txt": nil, "Mix/empty.txt": nil, "Mix/full.txt": randomBytes(1, 100)}
	src := writeFiles(t, files)
	os.MkdirAll(filepath.Join(src, "Nothing"), 0755)
	os.MkdirAll(filepath.Join(src, "Mix", "sub", "hollow"), 0755)
	os.MkdirAll(filepath.Join(src, "Hollow", "a", "b"), 0755)
	sender, receiver := connectPeers(t, nil)
	start(sender, receiver)

	send(t, sender, "t1", src, "empty.txt", "Mix", "Nothing", "Hollow")
	sender.waitFor("sent empty.txt", "sent Mix", "sent Nothing", "sent Hollow")
	expectFiles(t, receiver, files, "Mix/", "Mix/sub/", "Mix/sub/hollow/", "Nothing/", "Hollow/", "Hollow/a/", "Hollow/a/b/")
}

// flipConn damages one byte of the first large write.
type flipConn struct {
	net.Conn
	once sync.Once
}

func (c *flipConn) Write(b []byte) (int, error) {
	if len(b) > 100_000 {
		c.once.Do(func() {
			b = bytes.Clone(b)
			b[len(b)/2] ^= 1
		})
	}
	return c.Conn.Write(b)
}

func TestDamageOnTheWayFailsOnlyThatFile(t *testing.T) {
	files := map[string][]byte{"big.bin": randomBytes(1, 1_000_000), "small.txt": randomBytes(2, 1_000)}
	src := writeFiles(t, files)
	sender, receiver := connectPeers(t, func(c net.Conn) net.Conn { return &flipConn{Conn: c} })
	start(sender, receiver)

	send(t, sender, "t1", src, "big.bin", "small.txt")
	sender.waitFor("failed big.bin", "sent small.txt")
	receiver.waitFor("lost big.bin", "received small.txt")
	for _, p := range []*testPeer{sender, receiver} {
		if err := p.failure("big.bin"); !errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %v, want ErrDamaged", p.peer.Name, err)
		}
	}
	expectFiles(t, receiver, map[string][]byte{"small.txt": files["small.txt"]})

	// The connection still works, so trying again does too.
	send(t, sender, "t2", src, "big.bin")
	sender.waitFor("sent big.bin")
	expectFiles(t, receiver, files)
}

func TestUnreadableFileFailsOnlyThatItem(t *testing.T) {
	src := writeFiles(t, map[string][]byte{
		"Docs/a.txt": randomBytes(1, 600_000), "Docs/b.txt": randomBytes(2, 10), "ok.txt": randomBytes(3, 10)})
	sender, receiver := connectPeers(t, nil)
	// It disappears between the offer and the answer.
	receiver.accept = func(string) bool { os.Remove(filepath.Join(src, "Docs", "b.txt")); return true }
	start(sender, receiver)

	send(t, sender, "t1", src, "Docs", "ok.txt")
	sender.waitFor("failed Docs", "sent ok.txt")
	receiver.waitFor("lost Docs")
	for _, p := range []*testPeer{sender, receiver} {
		if err := p.failure("Docs"); !errors.Is(err, ErrUnreadable) {
			t.Errorf("%s: %v, want ErrUnreadable", p.peer.Name, err)
		}
	}
	expectFiles(t, receiver, map[string][]byte{"ok.txt": randomBytes(3, 10)})
}

func TestReceiverThatCannotSaveTellsTheSender(t *testing.T) {
	src := writeFiles(t, map[string][]byte{"big.bin": randomBytes(1, 20<<20)})
	sender, receiver := connectPeers(t, nil)
	blocked := filepath.Join(receiver.downloads, "blocked")
	os.WriteFile(blocked, nil, 0644)
	receiver.downloads = filepath.Join(blocked, "downloads") // cannot be created
	start(sender, receiver)

	send(t, sender, "t1", src, "big.bin")
	sender.waitFor("failed big.bin")
	if err := sender.failure("big.bin"); !errors.Is(err, ErrPeerFailed) {
		t.Errorf("sender got %v, want ErrPeerFailed", err)
	}
	if sender.count("disconnected")+receiver.count("disconnected") > 0 {
		t.Error("the connection was dropped")
	}
}

// "Sent" must mean that the file is there, whole and under its real name.
func TestSentMeansSaved(t *testing.T) {
	files := map[string][]byte{}
	var names []string
	for i := range 30 {
		name := fmt.Sprintf("%d.bin", i)
		files[name] = randomBytes(int64(i), 1000*i)
		names = append(names, name)
	}
	src := writeFiles(t, files)
	sender, receiver := connectPeers(t, nil)
	start(sender, receiver)
	send(t, sender, "t1", src, names...)
	for _, name := range names {
		sender.waitFor("sent " + name)
		if got, err := os.ReadFile(filepath.Join(receiver.downloads, name)); err != nil || !bytes.Equal(got, files[name]) {
			t.Errorf("%s was reported as sent but is not there: %v", name, err)
		}
	}
}
