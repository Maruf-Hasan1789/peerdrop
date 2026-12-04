package session

import (
	"bytes"
	"context"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	transport2 "github.com/Maruf-Hasan1789/peerdrop/internal/transport"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	tcp "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
)

// TestEndToEndTransfer sends a multi-chunk file and a nested folder from a
// real sender session to a real receiver session and compares the bytes.
func TestEndToEndTransfer(t *testing.T) {
	src := t.TempDir()
	dl := t.TempDir()
	rnd := rand.New(rand.NewSource(1))
	write := func(rel string, size int) []byte {
		data := make([]byte, size)
		rnd.Read(data)
		path := filepath.Join(src, rel)
		os.MkdirAll(filepath.Dir(path), 0755)
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
		return data
	}
	want := map[string][]byte{
		"video.bin":             write("video.bin", 1_300_000), // 3 chunks of 512 KB
		"Album/a.jpg":           write("Album/a.jpg", 70_000),
		"Album/trip/day1/b.jpg": write("Album/trip/day1/b.jpg", 600_000),
	}
	// The user already has a file with the same name: it must be kept.
	os.WriteFile(filepath.Join(dl, "video.bin"), []byte("mine"), 0644)

	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	cfg := transport2.DefaultConfig()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sender := NewPeerSession(ctx, tcp.NewTCPConnection(a, discovery.Peer{ID: "recv", Name: "recv"}, 1), cfg)
	receiver := NewPeerSession(ctx, tcp.NewTCPConnection(b, discovery.Peer{ID: "send", Name: "send"}, 0), cfg)
	noop := func(context.Context, string, ...interface{}) {}
	sender.emit, receiver.emit = noop, noop
	t.Cleanup(func() {
		for k := range incomingFiles {
			delete(incomingFiles, k)
		}
	})

	var wg sync.WaitGroup
	wg.Add(2) // two roots
	receiver.OnFileReceived(func(string, string, string) { wg.Done() })
	receiver.OnFileOffer(func(peerId, transferId string, roots []*pb.RootEntry, _ int64) {
		// What App.ReceiveFilePermission does when the user accepts all.
		receiver.AllowRoots(transferId, true, nil)
		go receiver.Send(&pb.Message{
			Version: int32(pb.Protocol_VERSION_V1),
			Type:    pb.MessageType_MESSAGE_TYPE_CONTROL,
			Id:      transferId,
			Payload: &pb.Message_Control{Control: &pb.Control{
				Action: pb.ControlAction_CONTROL_ACTION_HANDSHAKE_ACK,
				Mode:   pb.PermissionMode_PERMISSION_MODE_ALL,
			}},
		}, nil)
	})
	receiver.Start(dl)
	sender.Start(t.TempDir())

	if err := sender.SendToPeer("transfer-1", []string{
		filepath.Join(src, "video.bin"),
		filepath.Join(src, "Album"),
	}); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("transfer did not complete")
	}

	saved := map[string]string{
		"video.bin":             "video (1).bin",
		"Album/a.jpg":           "Album/a.jpg",
		"Album/trip/day1/b.jpg": "Album/trip/day1/b.jpg",
	}
	for rel, data := range want {
		got, err := os.ReadFile(filepath.Join(dl, filepath.FromSlash(saved[rel])))
		if err != nil {
			t.Errorf("%s: %v", rel, err)
			continue
		}
		if !bytes.Equal(got, data) {
			t.Errorf("%s: content differs (%d vs %d bytes)", rel, len(got), len(data))
		}
	}
	if mine, _ := os.ReadFile(filepath.Join(dl, "video.bin")); string(mine) != "mine" {
		t.Error("user's existing file was changed")
	}
}
