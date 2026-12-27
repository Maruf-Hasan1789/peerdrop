package app

import (
	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/domain"
	"github.com/Maruf-Hasan1789/peerdrop/internal/session"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transfer"
	transport2 "github.com/Maruf-Hasan1789/peerdrop/internal/transport"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	transport "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
	"github.com/wailsapp/wails/v2/pkg/runtime"
	"log/slog"
)

func (a *App) HandleConnection(conn transport.Connection) {
	defer conn.Close()
	config := transport2.DefaultConfig()
	peerSession := session.NewPeerSession(a.ctx, conn, config)

	peerSession.OnFileReceived(func(peerId string, rootId string, rootName string) {
		slog.Info("received", "name", rootName, "peerId", peerId)

		a.transferRegistry.RemoveFileRegistryUponCompletion(peerId, rootId)
		err := addNewTransferFileHistory(peerSession.GetPeerInfo().UserName, rootName, "RECEIVED", "COMPLETED", rootId)

		if err != nil {
			slog.Error("cannot save transfer history", "err", err)
		}

		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, "file-received", map[string]interface{}{
				"id":   rootId,
				"file": rootName,
				"peer": peerSession.GetPeerInfo().UserName,
			})
		}
	})

	peerSession.OnDisconnected(func(peer discovery.Peer) {
		slog.Info("peer disconnected", "peer", peer.Name)
		if a.ctx != nil {

			transferRegistry := a.transferRegistry.GetAllTransfersByPeerId(peer.ID)

			for _, t := range transferRegistry {
				if t.PeerId == peer.ID && (t.Status == transfer.InProgress || t.Status == transfer.Pending) && t.Direction == transfer.Incoming {
					slog.Warn("receiving failed", "name", t.RootName, "peerId", peer.ID)
					peerSession.DiscardIncomingRoot(t.RootID)
					err := addNewTransferFileHistory(peer.UserName, t.RootName, "RECEIVED", "FAILED", t.RootID)
					if err != nil {
						slog.Error("cannot save transfer history", "err", err)
					}

					runtime.EventsEmit(a.ctx, "receiving-failed", map[string]interface{}{
						"peerId": peer.ID,
						"Id":     t.RootID,
						"file":   t.RootName,
					})
				}
			}

			a.discovery.RemovePeerById(peer.ID)

			runtime.EventsEmit(a.ctx, "peer-disconnected", map[string]interface{}{
				"user_name": peer.UserName,
				"id":        peer.ID,
				"port":      peer.Port,
			})

			// Incoming sessions are not in a.sessions; nothing to remove.
			// Close, not Stop: this callback runs on the session's read loop,
			// and Stop would wait for that loop to finish.
			err := peerSession.Close()
			if err != nil {
				slog.Warn("cannot close session", "peer", peer.Name, "err", err)
				return
			}
		}
	})

	peerSession.OnError(func(err error) {
		slog.Warn("session error", "err", err)
	})

	peerSession.OnFileOffer(func(peerId string, transferId string, rootEntries []*pb.RootEntry, totalSize int64) {
		slog.Info("files offered", "peerId", peerId, "transferId", transferId, "items", len(rootEntries), "bytes", totalSize)

		var newFiles []domain.FileMetadata

		for _, rootEntry := range rootEntries {
			newFile := domain.FileMetadata{
				ID:       rootEntry.GetId(),
				FileName: rootEntry.GetName(),
				FileSize: rootEntry.GetSize(),
			}

			a.transferRegistry.AddTransferredFile(peerId, transferId, rootEntry.GetId(), rootEntry.Name, transfer.Pending, 0, rootEntry.Size, transfer.Incoming)
			newFiles = append(newFiles, newFile)
		}
		peer := peerSession.GetPeerInfo()

		senderInfo := discovery.SenderInfo{
			ID:         peerId,
			TransferId: transferId,
			Name:       peer.Name,
			UserName:   peer.UserName,
			Files:      newFiles,
		}

		a.mu.Lock()

		a.pendingPermissions[transferId] = pendingPermission{
			session: peerSession,
		}

		a.mu.Unlock()

		if a.currentSettings().IsPermissionRequiredToSendFiles {
			runtime.EventsEmit(a.ctx, "permission-request", senderInfo)
		} else {
			maap := make(map[string]bool)

			for _, file := range newFiles {
				maap[file.ID] = true
			}

			//allowing all files
			permissionResp := FileReceivePermissionResponse{
				Mode:  pb.PermissionMode_PERMISSION_MODE_ALL,
				Files: maap,
			}

			a.ReceiveFilePermission(peerId, transferId, permissionResp)
		}
	})

	peerSession.Start(a.currentSettings().DownloadPath)

	<-peerSession.Done()
}
