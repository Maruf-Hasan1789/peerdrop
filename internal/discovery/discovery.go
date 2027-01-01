// Package discovery finds other PeerDrop devices on the local network with
// mDNS, and announces this one.
package discovery

import (
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/domain"
)

type SenderInfo struct {
	ID         string                `json:"id"`
	TransferId string                `json:"transfer_id"`
	Name       string                `json:"name"`
	Addresses  []string              `json:"addresses"`
	Port       string                `json:"port"`
	UserName   string                `json:"user_name"`
	Files      []domain.FileMetadata `json:"files"`
	Trusted    bool                  `json:"trusted"`
	Lookalike  bool                  `json:"lookalike"` // see PeerDTO

	// FreeSpace is the room left for downloads in bytes, or -1 if unknown.
	FreeSpace int64 `json:"free_space"`

	// Notified means that the user gets a system notification about this, so
	// the window need not come to the front.
	Notified bool `json:"notified"`
}

// Discovery knows this device and the peers currently on the network.
type Discovery struct {
	// InUse, if set before Run, reports whether there is a connection to a
	// peer. Such a peer stays listed even if its announcements get lost.
	InUse func(peerId string) bool

	mu        sync.Mutex
	self      Peer
	peers     map[string]*knownPeer
	observers []PeerObserver
	renamed   chan struct{} // signals Run to announce the new name

	warnedCopy bool // about another device with this ID
	heardSelf  bool // our own announcement arrived
}

type knownPeer struct {
	Peer
	lastSeen time.Time
}

func New(self Peer) *Discovery {
	return &Discovery{
		self:    self,
		peers:   make(map[string]*knownPeer),
		renamed: make(chan struct{}, 1),
	}
}

// Self returns this device as others should see it.
func (d *Discovery) Self() Peer {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.self
}

// SetUserName changes the display name and announces it. An empty name
// falls back to the device name.
func (d *Discovery) SetUserName(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if name == "" {
		name = d.self.Name
	}
	if name == d.self.UserName {
		return
	}
	d.self.UserName = name
	select {
	case d.renamed <- struct{}{}:
	default: // already signalled
	}
}

// GetPeers lists the devices on the network by display name.
func (d *Discovery) GetPeers() []Peer {
	d.mu.Lock()
	defer d.mu.Unlock()
	list := make([]Peer, 0, len(d.peers))
	for _, p := range d.peers {
		list = append(list, p.Peer)
	}
	slices.SortFunc(list, func(a, b Peer) int {
		if c := strings.Compare(strings.ToLower(a.UserName), strings.ToLower(b.UserName)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return list
}

// takeHeardSelf reports whether our own announcement arrived since the last
// call.
func (d *Discovery) takeHeardSelf() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	heard := d.heardSelf
	d.heardSelf = false
	return heard
}

func (d *Discovery) GetPeerById(peerId string) (Peer, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.peers[peerId]
	if !ok {
		return Peer{}, false
	}
	return p.Peer, true
}

// AddObserver must be called before Run.
func (d *Discovery) AddObserver(observer PeerObserver) {
	d.observers = append(d.observers, observer)
}

// seen records an announcement and tells observers if the peer is new or
// has changed.
func (d *Discovery) seen(p Peer, now time.Time) {
	d.mu.Lock()
	if p.ID == d.self.ID {
		if p.Port == d.self.Port {
			d.heardSelf = true
		}
		other := p.Name != d.self.Name && !d.warnedCopy
		d.warnedCopy = d.warnedCopy || other
		d.mu.Unlock()
		if other {
			// Happens after copying a user folder to a new computer.
			slog.Warn("another device announces the ID of this one, and is not listed", "name", p.Name)
		}
		return
	}
	known, ok := d.peers[p.ID]
	changed := !ok || !known.sameAs(p)
	d.peers[p.ID] = &knownPeer{Peer: p, lastSeen: now}
	d.mu.Unlock()

	if changed {
		for _, o := range d.observers {
			o.OnPeerAdded(p)
		}
	}
}

// expire drops peers that have not announced themselves since before.
func (d *Discovery) expire(before time.Time) {
	d.mu.Lock()
	var silent []Peer
	for _, p := range d.peers {
		if p.lastSeen.Before(before) {
			silent = append(silent, p.Peer)
		}
	}
	d.mu.Unlock()

	for _, p := range silent {
		if d.InUse != nil && d.InUse(p.ID) {
			continue
		}
		d.mu.Lock()
		delete(d.peers, p.ID)
		d.mu.Unlock()
		for _, o := range d.observers {
			o.OnPeerRemoved(p)
		}
	}
}
