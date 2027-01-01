package app

import (
	"github.com/Maruf-Hasan1789/peerdrop/internal/session"
	transport2 "github.com/Maruf-Hasan1789/peerdrop/internal/transport"
	transport "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
)

// HandleConnection receives from a peer that connected to this device, or
// pairs with it, until the connection ends.
func (a *App) HandleConnection(conn transport.Connection) {
	if conn.ForPairing() {
		a.acceptPairing(conn)
		return
	}
	defer conn.Close()
	a.noteName(conn.PeerInfo())
	s := session.NewPeerSession(a.ctx, conn, transport2.DefaultConfig(), incomingEvents{app: a})
	s.KeepPartials(a.partials)
	a.replaceIncoming(s)
	defer a.removeIncoming(s)
	s.Start(a.currentSettings().DownloadPath)
	<-s.Done()
}
