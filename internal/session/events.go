package session

import "github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"

// Item is one top-level file or folder in a transfer.
type Item struct {
	TransferID string
	ID         string
	Name       string
	Path       string // where it is on this device; when receiving, once it is saved
}

// Events is told what happens on a session. The app turns these into UI
// updates and history; tests record them. Embed NopEvents to handle only
// some of them.
//
// Offers, receive events, Error and Disconnected arrive on the session's
// read loop, so they must not block it or call Stop (use Close) or Cancel.
// Send events arrive on the goroutine sending that item.
type Events interface {
	// FilesOffered asks for a decision: call Answer.
	FilesOffered(s *PeerSession, transferId string, roots []*pb.RootEntry, totalSize int64)
	ReceiveStarted(s *PeerSession, item Item, total int64)
	ReceiveProgress(s *PeerSession, item Item, received, total int64)
	// ReceiveCompleted means the item is verified and has its real name.
	ReceiveCompleted(s *PeerSession, item Item)
	// ReceiveFailed means the item was removed, or kept for a while if the
	// connection was lost.
	ReceiveFailed(s *PeerSession, item Item, err error)

	SendStarted(s *PeerSession, item Item)
	SendProgress(s *PeerSession, item Item, sent, total int64)
	// SendCompleted means the receiver has verified and saved the item.
	SendCompleted(s *PeerSession, item Item)
	SendFailed(s *PeerSession, item Item, err error)
	// SendDeclined means the receiver refused the whole transfer.
	SendDeclined(s *PeerSession, transferId string, roots []*pb.RootEntry)

	Error(s *PeerSession, err error)
	// Disconnected means the connection was lost, not closed by us.
	Disconnected(s *PeerSession)
}

// NopEvents ignores every event.
type NopEvents struct{}

var _ Events = NopEvents{}

func (NopEvents) FilesOffered(*PeerSession, string, []*pb.RootEntry, int64) {}
func (NopEvents) ReceiveStarted(*PeerSession, Item, int64)                  {}
func (NopEvents) ReceiveProgress(*PeerSession, Item, int64, int64)          {}
func (NopEvents) ReceiveCompleted(*PeerSession, Item)                       {}
func (NopEvents) ReceiveFailed(*PeerSession, Item, error)                   {}
func (NopEvents) SendStarted(*PeerSession, Item)                            {}
func (NopEvents) SendProgress(*PeerSession, Item, int64, int64)             {}
func (NopEvents) SendCompleted(*PeerSession, Item)                          {}
func (NopEvents) SendFailed(*PeerSession, Item, error)                      {}
func (NopEvents) SendDeclined(*PeerSession, string, []*pb.RootEntry)        {}
func (NopEvents) Error(*PeerSession, error)                                 {}
func (NopEvents) Disconnected(*PeerSession)                                 {}
