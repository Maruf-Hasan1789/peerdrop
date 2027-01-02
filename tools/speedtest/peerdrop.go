//go:build unix

package main

import (
	"context"
	"net"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/identity"
	"github.com/Maruf-Hasan1789/peerdrop/internal/session"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	tcp "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
)

// This is PeerDrop without its window: the same encryption, sending and
// saving as in the app, and every offer is accepted.

type peerDropEvents struct {
	session.NopEvents
	received, sent func(error)
}

func (e peerDropEvents) FilesOffered(s *session.PeerSession, id string, roots []*pb.RootEntry, _ int64) {
	all := make([]string, len(roots))
	for i, r := range roots {
		all[i] = r.GetId()
	}
	go func() { _ = s.Answer(id, roots, all) }()
}
func (e peerDropEvents) ReceiveCompleted(*session.PeerSession, session.Item) { e.received(nil) }
func (e peerDropEvents) ReceiveFailed(_ *session.PeerSession, _ session.Item, err error) {
	e.received(err)
}
func (e peerDropEvents) SendCompleted(*session.PeerSession, session.Item)             { e.sent(nil) }
func (e peerDropEvents) SendFailed(_ *session.PeerSession, _ session.Item, err error) { e.sent(err) }
func (e peerDropEvents) Disconnected(s *session.PeerSession)                          { _ = s.Close() }

// servePeerDrop receives files into dir until ctx ends, and calls done after
// each item. It returns how to reach it.
func servePeerDrop(ctx context.Context, dir string, done func(error)) (id string, port int, err error) {
	key, err := identity.New()
	if err != nil {
		return "", 0, err
	}
	l, err := tcp.NewListener(key)
	if err != nil {
		return "", 0, err
	}
	context.AfterFunc(ctx, func() { _ = l.Close() })
	self := discovery.GetSelfPeer(key.ID(), l.GetPort())
	go l.Serve(ctx, func() discovery.Peer { return self }, func(c tcp.Connection) {
		session.NewPeerSession(ctx, c, transport.DefaultConfig(),
			peerDropEvents{received: done, sent: func(error) {}}).Start(dir)
	})
	return key.ID(), l.GetPort(), nil
}

// sendPeerDrop sends path and returns once the receiver has saved it.
func sendPeerDrop(ctx context.Context, ip net.IP, id string, port int, path string) error {
	key, err := identity.New()
	if err != nil {
		return err
	}
	self := discovery.GetSelfPeer(key.ID(), 0)
	conn, err := (&tcp.Dialer{Identity: key}).Dial(ctx, discovery.Peer{ID: id, Port: port, Addresses: []net.IP{ip}}, &self)
	if err != nil {
		return err
	}
	ended := make(chan error, 1)
	s := session.NewPeerSession(ctx, conn, transport.DefaultConfig(),
		peerDropEvents{received: func(error) {}, sent: func(err error) { ended <- err }})
	s.Start("")
	defer func() { _ = s.Stop() }()
	if err := s.SendToPeer("speedtest", []string{path}); err != nil {
		return err
	}
	select {
	case err := <-ended:
		return err
	case <-s.Done():
		return net.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}
