package session

import (
	"bytes"
	"fmt"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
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
	if err := from.SendToPeer(transferId, paths); err != nil {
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

	send(t, sender, "t1", src, "a.txt")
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
	receiver.waitFor("receiving video.bin", "receiving Album", "disconnected")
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
	receiver.waitFor("received Mix")
	sender.waitFor("sent Mix")
	send(t, sender, "t2", src, "Mix") // by the time this arrives, the first has settled
	receiver.waitFor("receiving Mix")

	time.Sleep(100 * time.Millisecond)
	if n := sender.count("sent Mix"); n != 2 {
		t.Errorf("2 sends were reported as sent %d times", n)
	}
}
