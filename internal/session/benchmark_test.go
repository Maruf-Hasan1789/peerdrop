package session

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/identity"
	transport2 "github.com/Maruf-Hasan1789/peerdrop/internal/transport"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	tcp "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
)

// benchEvents accepts everything and reports how each item ended.
type benchEvents struct {
	NopEvents
	ended chan error
}

func (e benchEvents) FilesOffered(s *PeerSession, transferId string, roots []*pb.RootEntry, _ int64) {
	ids := make([]string, len(roots))
	for i, r := range roots {
		ids[i] = r.GetId()
	}
	go func() { _ = s.Answer(transferId, roots, ids) }()
}
func (e benchEvents) SendCompleted(*PeerSession, Item)             { e.ended <- nil }
func (e benchEvents) SendFailed(_ *PeerSession, _ Item, err error) { e.ended <- err }

// benchPeers returns a sender connected to a receiver as in the app, with
// encryption, and the receiver's download folder.
func benchPeers(b *testing.B, ended chan error) (*PeerSession, string) {
	b.Helper()
	serverID, err := identity.New()
	if err != nil {
		b.Fatal(err)
	}
	clientID, err := identity.New()
	if err != nil {
		b.Fatal(err)
	}
	l, err := tcp.NewListener(serverID)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { l.Close() })
	accepted := make(chan tcp.Connection, 1)
	go l.Serve(context.Background(), func() discovery.Peer { return discovery.Peer{} }, func(c tcp.Connection) { accepted <- c })
	conn, err := (&tcp.Dialer{Identity: clientID}).Dial(context.Background(), discovery.Peer{
		ID: serverID.ID(), Port: l.GetPort(), Addresses: []net.IP{net.IPv4(127, 0, 0, 1)},
	}, &discovery.Peer{})
	if err != nil {
		b.Fatal(err)
	}

	downloads := b.TempDir()
	receiver := NewPeerSession(context.Background(), <-accepted, transport2.DefaultConfig(), benchEvents{ended: ended})
	sender := NewPeerSession(context.Background(), conn, transport2.DefaultConfig(), benchEvents{ended: ended})
	receiver.Start(downloads)
	sender.Start(b.TempDir())
	b.Cleanup(func() { _ = sender.Stop(); _ = receiver.Stop() })
	return sender, downloads
}

// BenchmarkTransfer sends files from disk to disk: reading, hashing,
// encrypting, and verifying and saving them on the other side. The network is
// this computer's own, so the result is how fast PeerDrop itself can go.
func BenchmarkTransfer(b *testing.B) {
	for _, bm := range []struct {
		name  string
		files int
		size  int
	}{
		{"OneFile256MB", 1, 256 << 20},
		{"Folder1000x4KB", 1000, 4 << 10},
	} {
		b.Run(bm.name, func(b *testing.B) {
			src := filepath.Join(b.TempDir(), "item")
			if bm.files == 1 {
				if err := os.WriteFile(src, randomBytes(1, bm.size), 0644); err != nil {
					b.Fatal(err)
				}
			} else {
				if err := os.Mkdir(src, 0755); err != nil {
					b.Fatal(err)
				}
				for i := range bm.files {
					name := filepath.Join(src, fmt.Sprintf("%04d.bin", i))
					if err := os.WriteFile(name, randomBytes(int64(i), bm.size), 0644); err != nil {
						b.Fatal(err)
					}
				}
			}
			ended := make(chan error, 1)
			sender, downloads := benchPeers(b, ended)
			b.SetBytes(int64(bm.files) * int64(bm.size))

			for i := 0; b.Loop(); i++ {
				if err := sender.SendToPeer(fmt.Sprint("t", i), []string{src}); err != nil {
					b.Fatal(err)
				}
				if err := <-ended; err != nil {
					b.Fatal(err)
				}
				// Don't fill the disk, and don't time the removal.
				b.StopTimer()
				if err := os.RemoveAll(filepath.Join(downloads, "item")); err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
			}
		})
	}
}
