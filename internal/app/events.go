package app

import (
	"errors"
	"log/slog"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/domain"
	"github.com/Maruf-Hasan1789/peerdrop/internal/session"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	"github.com/google/uuid"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// emit sends an event to the frontend.
func (a *App) emit(name string, data any) {
	if a.emitEvent != nil {
		a.emitEvent(name, data)
		return
	}
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, name, data)
	}
}

// connectionLost ends the session. The peer stays listed: it is often still
// there, and discovery removes it if it is not.
func (a *App) connectionLost(s *session.PeerSession) {
	peer := s.GetPeerInfo()
	// Close, not Stop: this runs on the session's read loop, and Stop would
	// wait for that loop to finish.
	if err := s.Close(); err != nil {
		slog.Warn("cannot close session", "peer", peer.Name, "err", err)
	}
}

// dropRequests closes the unanswered requests of a session that ended.
func (a *App) dropRequests(s *session.PeerSession) {
	a.mu.Lock()
	gone := make(map[string]pendingPermission)
	for id, request := range a.pendingPermissions {
		if request.session == s {
			gone[id] = request
			delete(a.pendingPermissions, id)
		}
	}
	a.mu.Unlock()
	for id, request := range gone {
		a.requestAnswered(id)
		a.requestGone(id, request, "disconnected")
	}
}

// failureReason says why a transfer failed, for the user. peer is the name of
// the other device.
func failureReason(err error, peer string, sending bool) string {
	switch {
	case errors.Is(err, session.ErrCancelled):
		return "You cancelled it"
	case errors.Is(err, session.ErrPeerCancelled):
		return "Cancelled on " + peer
	case errors.Is(err, session.ErrDiskFull) && sending:
		return "Not enough disk space on " + peer
	case errors.Is(err, session.ErrDiskFull):
		return "Not enough disk space"
	case errors.Is(err, session.ErrDamaged):
		return "The file arrived damaged. Try again"
	case errors.Is(err, session.ErrFileChanged):
		return "The file changed while it was being sent"
	case errors.Is(err, session.ErrUnreadable):
		return "The file can't be read"
	case errors.Is(err, session.ErrConnectionLost):
		return "The connection to " + peer + " was lost"
	default:
		return "Something went wrong on one of the devices"
	}
}

// failure describes how an item ended: the status for the history, and what
// the frontend needs to show it.
func failure(err error, peer discovery.Peer, sending bool) (status string, reason string, cancelled string) {
	reason = failureReason(err, displayName(peer), sending)
	switch {
	case errors.Is(err, session.ErrCancelled):
		return statusCancelled, reason, "here"
	case errors.Is(err, session.ErrPeerCancelled):
		return statusCancelled, reason, "there"
	default:
		return statusFailed, reason, ""
	}
}

// outgoingEvents handles sessions this device opened, which only send.
type outgoingEvents struct {
	session.NopEvents
	app *App
}

func sendPayload(s *session.PeerSession, item session.Item, nameKey string) map[string]string {
	return map[string]string{
		"id":         item.ID,
		"peerId":     s.GetPeerInfo().ID,
		nameKey:      item.Name,
		"transferId": item.TransferID + item.ID,
	}
}

func (e outgoingEvents) SendStarted(s *session.PeerSession, item session.Item) {
	e.app.itemStarted(s, item)
	payload := sendPayload(s, item, "fileName")
	payload["path"] = item.Path // to send it again
	e.app.emit("transfer-start", payload)
}

func (e outgoingEvents) SendProgress(s *session.PeerSession, item session.Item, sent, total int64) {
	payload := sendPayload(s, item, "file")
	payload["sent"], payload["total"] = strconv.FormatInt(sent, 10), strconv.FormatInt(total, 10)
	e.app.emit("transfer-progress", payload)
}

func (e outgoingEvents) SendCompleted(s *session.PeerSession, item session.Item) {
	e.app.itemEnded(item)
	peer := s.GetPeerInfo()
	slog.Info("sent", "name", item.Name, "peerId", peer.ID)
	e.app.record(peer, item.TransferID, item.Name, directionSent, statusCompleted)
	e.app.itemFinished(&outcome{name: item.Name, peer: displayName(peer), sending: true})
	e.app.emit("transfer-complete", sendPayload(s, item, "file"))
}

func (e outgoingEvents) SendFailed(s *session.PeerSession, item session.Item, err error) {
	e.app.itemEnded(item)
	peer := s.GetPeerInfo()
	slog.Warn("sending failed", "name", item.Name, "peerId", peer.ID, "err", err)
	status, reason, cancelled := failure(err, peer, true)
	e.app.itemFailed(outcome{name: item.Name, peer: displayName(peer), sending: true, reason: reason}, cancelled)
	e.app.record(peer, item.TransferID, item.Name, directionSent, status)
	payload := sendPayload(s, item, "file")
	payload["peer"] = displayName(peer)
	payload["reason"], payload["cancelled"] = reason, cancelled
	e.app.emit("transfer-failed", payload)
}

func (e outgoingEvents) SendDeclined(s *session.PeerSession, transferId string, roots []*pb.RootEntry) {
	peer := s.GetPeerInfo()
	slog.Info("receiver declined transfer", "peerId", peer.ID, "transferId", transferId)
	names := make([]string, 0, len(roots))
	for _, r := range roots {
		names = append(names, r.GetName())
		e.app.record(peer, transferId, r.GetName(), directionSent, statusDeclined)
	}
	e.app.notify(uuid.NewString(), displayName(peer)+" declined the files", itemCount(len(names)))
	e.app.emit("transfer-permission-denied", map[string]interface{}{
		"peerId":     peer.ID,
		"transferId": transferId,
		"files":      names,
	})
}

func (e outgoingEvents) Disconnected(s *session.PeerSession) {
	peer := s.GetPeerInfo()
	slog.Info("peer disconnected", "peer", peer.Name)
	e.app.removeSession(peer.ID, s)
	e.app.connectionLost(s)
}

// incomingEvents handles sessions a peer opened, which only receive.
type incomingEvents struct {
	session.NopEvents
	app *App
}

func (e incomingEvents) FilesOffered(s *session.PeerSession, transferId string, roots []*pb.RootEntry, totalSize int64) {
	a := e.app
	peer := s.GetPeerInfo()
	slog.Info("files offered", "peerId", peer.ID, "transferId", transferId, "items", len(roots), "bytes", totalSize)

	var files []domain.FileMetadata
	var names []string
	need := totalSize
	for _, r := range roots {
		names = append(names, r.GetName())
		received := s.Received(r)
		need -= received
		files = append(files, domain.FileMetadata{
			ID: r.GetId(), FileName: r.GetName(), FileSize: r.GetSize(), Received: received,
		})
	}
	settings := a.currentSettings()
	free, err := a.freeSpace(settings.DownloadPath)
	if err != nil {
		slog.Warn("cannot tell how much disk space is left", "err", err)
		free = -1
	}
	fits := free < 0 || need <= free

	a.mu.Lock()
	a.pendingPermissions[transferId] = pendingPermission{session: s, roots: roots}
	a.mu.Unlock()

	device, trusted := a.trusted.Get(peer.ID)
	ask := settings.IsPermissionRequiredToSendFiles && !device.AutoAccept
	// Never fill the disk without asking: the user may want only some items.
	if ask || !fits {
		time.AfterFunc(a.requestTimeout, func() { a.expireRequest(transferId) })
		a.emit("permission-request", discovery.SenderInfo{
			ID:         peer.ID,
			TransferId: transferId,
			Name:       peer.Name,
			UserName:   peer.UserName,
			Files:      files,
			Trusted:    trusted,
			Lookalike:  a.trusted.Lookalike(peer.ID, peer.UserName),
			FreeSpace:  free,
			Notified:   a.notifyRequest(transferId, peer, names),
		})
		return
	}

	a.ReceiveFilePermission(peer.ID, transferId, FileReceivePermissionResponse{
		Mode: pb.PermissionMode_PERMISSION_MODE_ALL,
	})
}

func (e incomingEvents) ReceiveStarted(s *session.PeerSession, item session.Item, total int64) {
	e.app.itemStarted(s, item)
	e.app.emit("receiving-started", map[string]string{
		"id":            item.ID,
		"file":          item.Name,
		"totalChunks":   strconv.FormatInt(total, 10),
		"totalReceived": "0",
	})
}

func (e incomingEvents) ReceiveProgress(_ *session.PeerSession, item session.Item, received, total int64) {
	e.app.emit("receiving-progress", map[string]string{
		"id":            item.ID,
		"file":          item.Name,
		"totalBytes":    strconv.FormatInt(total, 10),
		"totalReceived": strconv.FormatInt(received, 10),
	})
}

func (e incomingEvents) ReceiveCompleted(s *session.PeerSession, item session.Item) {
	e.app.itemEnded(item)
	peer := s.GetPeerInfo()
	slog.Info("received", "name", item.Name, "peerId", peer.ID)
	savedId := e.app.recordSaved(peer, item)
	e.app.itemFinished(&outcome{name: filepath.Base(item.Path), peer: displayName(peer)})
	e.app.emit("file-received", map[string]interface{}{
		"id":       item.ID,
		"file":     filepath.Base(item.Path), // it may have been numbered
		"peer":     peer.UserName,
		"savedId":  savedId,
		"openable": canOpen(item.Path),
	})
}

func (e incomingEvents) Error(s *session.PeerSession, err error) {
	slog.Warn("session error", "peer", s.GetPeerInfo().Name, "err", err)
}

func (e incomingEvents) ReceiveFailed(s *session.PeerSession, item session.Item, err error) {
	e.app.itemEnded(item)
	peer := s.GetPeerInfo()
	slog.Warn("receiving failed", "name", item.Name, "peerId", peer.ID, "err", err)
	status, reason, cancelled := failure(err, peer, false)
	e.app.itemFailed(outcome{name: item.Name, peer: displayName(peer), reason: reason}, cancelled)
	e.app.record(peer, item.TransferID, item.Name, directionReceived, status)
	e.app.emit("receiving-failed", map[string]interface{}{
		"peerId":    peer.ID,
		"id":        item.ID,
		"file":      item.Name,
		"reason":    reason,
		"cancelled": cancelled,
	})
}

func (e incomingEvents) Disconnected(s *session.PeerSession) {
	slog.Info("peer disconnected", "peer", s.GetPeerInfo().Name)
	e.app.dropRequests(s)
	e.app.connectionLost(s)
}
