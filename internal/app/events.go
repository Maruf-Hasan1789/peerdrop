package app

import (
	"fmt"
	"log/slog"
	"strconv"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/domain"
	"github.com/Maruf-Hasan1789/peerdrop/internal/session"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transfer"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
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

func saveHistory(peer discovery.Peer, name, direction, status, id string) {
	if err := addNewTransferFileHistory(peer.UserName, name, direction, status, id); err != nil {
		slog.Error("cannot save transfer history", "err", err)
	}
}

// peerGone tells the frontend a peer disconnected and ends its session.
func (a *App) peerGone(s *session.PeerSession) {
	peer := s.GetPeerInfo()
	a.discovery.RemovePeerById(peer.ID)
	a.emit("peer-disconnected", map[string]interface{}{
		"user_name": peer.UserName,
		"id":        peer.ID,
		"port":      peer.Port,
	})
	// Close, not Stop: this runs on the session's read loop, and Stop would
	// wait for that loop to finish.
	if err := s.Close(); err != nil {
		slog.Warn("cannot close session", "peer", peer.Name, "err", err)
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
	//need to update the transferred bytes and totalbytes in future
	e.app.transferRegistry.AddTransferredFile(s.GetPeerInfo().ID, item.TransferID, item.ID, item.Name, transfer.InProgress, 0, 0, transfer.Outgoing)
	e.app.emit("transfer-start", sendPayload(s, item, "fileName"))
}

func (e outgoingEvents) SendProgress(s *session.PeerSession, item session.Item, sent, total int64) {
	payload := sendPayload(s, item, "file")
	payload["progress"] = fmt.Sprintf("%.2f", float64(sent)/float64(total))
	e.app.emit("transfer-progress", payload)
}

func (e outgoingEvents) SendCompleted(s *session.PeerSession, item session.Item) {
	peer := s.GetPeerInfo()
	slog.Info("sent", "name", item.Name, "peerId", peer.ID)
	e.app.transferRegistry.RemoveFileRegistryUponCompletion(peer.ID, item.ID)
	saveHistory(peer, item.Name, "SENT", "COMPLETED", item.TransferID)
	e.app.emit("transfer-complete", sendPayload(s, item, "file"))
}

func (e outgoingEvents) SendFailed(s *session.PeerSession, item session.Item, err error) {
	peer := s.GetPeerInfo()
	slog.Warn("sending failed", "name", item.Name, "peerId", peer.ID, "err", err)
	e.app.removeSession(peer.ID, s)
	for _, t := range e.app.transferRegistry.GetAllTransfersByPeerId(peer.ID) {
		if (t.Status == transfer.InProgress || t.Status == transfer.Pending) && t.Direction == transfer.Outgoing {
			saveHistory(peer, t.RootName, "SENT", "FAILED", t.RootID)
		}
	}
	e.app.emit("transfer-failed", sendPayload(s, item, "file"))
}

func (e outgoingEvents) SendDeclined(s *session.PeerSession, transferId string, roots []*pb.RootEntry) {
	peerId := s.GetPeerInfo().ID
	slog.Info("receiver declined transfer", "peerId", peerId, "transferId", transferId)
	names := make([]string, 0, len(roots))
	for _, r := range roots {
		names = append(names, r.GetName())
	}
	e.app.emit("transfer-permission-denied", map[string]interface{}{
		"peerId":     peerId,
		"transferId": transferId,
		"files":      names,
	})
}

func (e outgoingEvents) Disconnected(s *session.PeerSession) {
	peer := s.GetPeerInfo()
	slog.Info("peer disconnected", "peer", peer.Name)
	e.app.removeSession(peer.ID, s)
	e.app.peerGone(s)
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
	for _, r := range roots {
		a.transferRegistry.AddTransferredFile(peer.ID, transferId, r.GetId(), r.GetName(), transfer.Pending, 0, r.GetSize(), transfer.Incoming)
		files = append(files, domain.FileMetadata{ID: r.GetId(), FileName: r.GetName(), FileSize: r.GetSize()})
	}

	a.mu.Lock()
	a.pendingPermissions[transferId] = pendingPermission{session: s}
	a.mu.Unlock()

	if a.currentSettings().IsPermissionRequiredToSendFiles {
		a.emit("permission-request", discovery.SenderInfo{
			ID:         peer.ID,
			TransferId: transferId,
			Name:       peer.Name,
			UserName:   peer.UserName,
			Files:      files,
		})
		return
	}

	all := make(map[string]bool, len(files))
	for _, f := range files {
		all[f.ID] = true
	}
	a.ReceiveFilePermission(peer.ID, transferId, FileReceivePermissionResponse{
		Mode:  pb.PermissionMode_PERMISSION_MODE_ALL,
		Files: all,
	})
}

func (e incomingEvents) ReceiveStarted(_ *session.PeerSession, item session.Item, total int64) {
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
	peer := s.GetPeerInfo()
	slog.Info("received", "name", item.Name, "peerId", peer.ID)
	e.app.transferRegistry.RemoveFileRegistryUponCompletion(peer.ID, item.ID)
	saveHistory(peer, item.Name, "RECEIVED", "COMPLETED", item.ID)
	e.app.emit("file-received", map[string]interface{}{
		"id":   item.ID,
		"file": item.Name,
		"peer": peer.UserName,
	})
}

func (e incomingEvents) Error(s *session.PeerSession, err error) {
	slog.Warn("session error", "peer", s.GetPeerInfo().Name, "err", err)
}

func (e incomingEvents) Disconnected(s *session.PeerSession) {
	peer := s.GetPeerInfo()
	slog.Info("peer disconnected", "peer", peer.Name)
	for _, t := range e.app.transferRegistry.GetAllTransfersByPeerId(peer.ID) {
		if (t.Status == transfer.InProgress || t.Status == transfer.Pending) && t.Direction == transfer.Incoming {
			slog.Warn("receiving failed", "name", t.RootName, "peerId", peer.ID)
			s.DiscardIncomingRoot(t.RootID)
			saveHistory(peer, t.RootName, "RECEIVED", "FAILED", t.RootID)
			e.app.emit("receiving-failed", map[string]interface{}{
				"peerId": peer.ID,
				"Id":     t.RootID,
				"file":   t.RootName,
			})
		}
	}
	e.app.peerGone(s)
}
