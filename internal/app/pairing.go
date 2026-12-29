package app

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/pairing"
	transport "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
	"github.com/Maruf-Hasan1789/peerdrop/internal/trust"
	"github.com/google/uuid"
)

// pairingTimeout is how long the users have to compare the codes.
const pairingTimeout = 2 * time.Minute

// activePairing is the one pairing that can take place at a time.
type activePairing struct {
	id      string
	answers chan bool
	done    chan struct{}
}

// beginPairing returns nil if another pairing is taking place.
func (a *App) beginPairing() *activePairing {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pairing != nil {
		return nil
	}
	a.pairing = &activePairing{id: uuid.NewString(), answers: make(chan bool), done: make(chan struct{})}
	return a.pairing
}

func (a *App) endPairing(p *activePairing) {
	a.mu.Lock()
	defer a.mu.Unlock()
	close(p.done)
	a.pairing = nil
}

// PairDevice starts pairing with a peer. The events pairing-code and
// pairing-ended follow. Errors are written for the user.
func (a *App) PairDevice(peerId string) error {
	peer, known := a.discovery.GetPeerById(peerId)
	if !known {
		return userErrorf("This device is no longer on the network.")
	}
	self := a.discovery.Self()
	if peer.Version != self.Version {
		return updateNeeded(peer, self.Version)
	}
	p := a.beginPairing()
	if p == nil {
		return userErrorf("Finish the other pairing first.")
	}
	conn, err := (&transport.Dialer{Identity: a.identity, Pairing: true}).Dial(a.ctx, peer, &self)
	if err != nil {
		a.endPairing(p)
		slog.Warn("cannot connect to pair", "peer", peer.Name, "err", err)
		return connectError(err, peer)
	}
	go a.runPairing(p, conn, true)
	return nil
}

// acceptPairing handles a connection from a device that wants to pair.
func (a *App) acceptPairing(conn transport.Connection) {
	p := a.beginPairing()
	if p == nil {
		pairing.Refuse(conn)
		return
	}
	a.runPairing(p, conn, false)
}

func (a *App) runPairing(p *activePairing, conn transport.Connection, first bool) {
	defer a.endPairing(p)
	peer := conn.PeerInfo()
	ctx, cancel := context.WithTimeout(a.ctx, pairingTimeout)
	defer cancel()

	shown := false
	err := pairing.Run(ctx, conn, a.identity.ID(), first, func(code string) <-chan bool {
		shown = true
		a.emit("pairing-code", map[string]any{
			"id":        p.id,
			"peer_id":   peer.ID,
			"user_name": displayName(peer),
			"code":      code,
			"incoming":  !first,
			"lookalike": a.trusted.Lookalike(peer.ID, displayName(peer)),
		})
		return p.answers
	})
	if err == nil {
		slog.Info("paired", "peer", peer.Name, "peerId", peer.ID)
		if err = a.trusted.Add(peer.ID, displayName(peer)); err != nil {
			slog.Error("cannot save the trusted device", "err", err)
			err = userErrorf("Couldn't save %s as a trusted device. Try again.", displayName(peer))
		}
		a.emit("trust-changed", nil)
	} else {
		slog.Info("pairing ended", "peer", peer.Name, "peerId", peer.ID, "err", err)
	}
	if !shown && !first {
		return // the user never heard of it
	}
	a.emit("pairing-ended", map[string]any{
		"id":        p.id,
		"user_name": displayName(peer),
		"ok":        err == nil,
		"message":   pairingFailure(err, displayName(peer)),
	})
}

// pairingFailure explains to the user why pairing ended. It is empty if they
// know: it worked, or they cancelled.
func pairingFailure(err error, peer string) string {
	var forUser userError
	switch {
	case err == nil, errors.Is(err, pairing.ErrCancelled):
		return ""
	case errors.As(err, &forUser):
		return forUser.Error()
	case errors.Is(err, pairing.ErrPeerCancelled):
		return "Pairing was cancelled on " + peer + "."
	case errors.Is(err, pairing.ErrBusy):
		return "Another pairing is open on " + peer + ". Try again when it is finished."
	case errors.Is(err, context.DeadlineExceeded):
		return "The codes were not confirmed in time."
	default:
		return "The connection to " + peer + " was lost."
	}
}

// AnswerPairing says whether the user sees the same code on both devices.
// They can still cancel after confirming, until the other user has too.
func (a *App) AnswerPairing(pairingId string, matches bool) {
	a.mu.Lock()
	p := a.pairing
	a.mu.Unlock()
	if p == nil || p.id != pairingId {
		return
	}
	select {
	case p.answers <- matches:
	case <-p.done:
	}
}

// GetTrustedDevices lists the devices the user has paired with.
func (a *App) GetTrustedDevices() []trust.Device {
	return a.trusted.All()
}

// RemoveTrustedDevice stops trusting a device, with immediate effect.
func (a *App) RemoveTrustedDevice(id string) error {
	if err := a.trusted.Remove(id); err != nil {
		return err
	}
	a.emit("trust-changed", nil)
	return nil
}

// SetAutoAccept chooses whether files from a trusted device are saved
// without asking.
func (a *App) SetAutoAccept(id string, on bool) error {
	return a.trusted.SetAutoAccept(id, on)
}

// noteName remembers the current name of a trusted device. The peer must
// come from a connection, where its ID is proven.
func (a *App) noteName(peer discovery.Peer) {
	changed, err := a.trusted.Rename(peer.ID, peer.UserName)
	if err != nil {
		slog.Warn("cannot save the new name of a trusted device", "err", err)
	} else if changed {
		a.emit("trust-changed", nil)
	}
}

// peerDTO adds what this device knows about a peer.
func (a *App) peerDTO(peer discovery.Peer) discovery.PeerDTO {
	dto := discovery.ToPeerDTO(peer)
	_, dto.Trusted = a.trusted.Get(peer.ID)
	dto.Lookalike = a.trusted.Lookalike(peer.ID, peer.UserName)
	return dto
}
