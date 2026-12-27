package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"sync"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/session"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transfer"
	transport2 "github.com/Maruf-Hasan1789/peerdrop/internal/transport"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	transport "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
	"github.com/google/uuid"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

type App struct {
	ctx                context.Context
	discovery          *discovery.Discovery
	settings           *Settings // guarded by settingsMu
	settingsMu         sync.Mutex
	transferRegistry   *transfer.Registry
	pendingPermissions map[string]pendingPermission
	mu                 sync.Mutex
	selfPeer           *discovery.Peer

	// sessions holds the outgoing session for each peer ID.
	sessions   map[string]*session.PeerSession
	sessionsMu sync.Mutex
}

type pendingPermission struct {
	session *session.PeerSession
}

type FileReceivePermissionResponse struct {
	Mode  pb.PermissionMode `json:"mode"`
	Files map[string]bool   `json:"files"`
}

func NewApp(d *discovery.Discovery, registry *transfer.Registry, selfPeer *discovery.Peer) *App {
	return &App{
		discovery:          d,
		transferRegistry:   registry,
		pendingPermissions: make(map[string]pendingPermission),
		selfPeer:           selfPeer,
		sessions:           make(map[string]*session.PeerSession),
	}
}

func (a *App) Startup(ctx context.Context, settings *Settings) {
	a.ctx = ctx
	a.settingsMu.Lock()
	a.settings = settings
	a.settingsMu.Unlock()
	_, err := loadOrCreateTransferHistory()

	if err != nil {
		slog.Error("cannot load transfer history", "err", err)
	}
}

func (a *App) bindSession(p *session.PeerSession) {
	p.OnFileReceived(func(peerId string, rootId string, rootName string) {
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, "file-received", map[string]interface{}{
				"id":       rootId,
				"fileName": rootName,
				"peer":     p.GetPeerInfo().UserName,
			})
		}
	})

	p.OnDisconnected(func(peer discovery.Peer) {
		a.removeSession(peer.ID, p)
		slog.Info("peer disconnected", "peer", peer.Name)
		if a.ctx != nil {
			a.discovery.RemovePeerById(peer.ID)

			runtime.EventsEmit(a.ctx, "peer-disconnected", map[string]interface{}{
				"user_name": peer.UserName,
				"id":        peer.ID,
				"port":      peer.Port,
			})

			// Close, not Stop: this callback runs on the session's read loop,
			// and Stop would wait for that loop to finish.
			err := p.Close()

			if err != nil {
				slog.Warn("cannot close session", "peer", peer.Name, "err", err)
				return
			}
		}

		a.removeSession(peer.ID, p)
	})

	p.OnTransferStart(func(peerId string, transferId string, rootId string, rootName string) {
		//need to update the transferred bytes and totalbytes in future
		a.transferRegistry.AddTransferredFile(peerId, transferId, rootId, rootName, transfer.InProgress, 0, 0, transfer.Outgoing)
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, "transfer-start", map[string]string{
				"id":         rootId,
				"peerId":     peerId,
				"fileName":   rootName,
				"transferId": transferId + rootId,
			})
		}
	})

	p.OnTransferCompletion(func(peerId string, transferId string, rootId string, rootName string) {

		a.transferRegistry.RemoveFileRegistryUponCompletion(peerId, rootId)
		slog.Info("sent", "name", rootName, "peerId", peerId)

		err := addNewTransferFileHistory(p.GetPeerInfo().UserName, rootName, "SENT", "COMPLETED", transferId)

		if err != nil {
			slog.Error("cannot save transfer history", "err", err)
		}

		runtime.EventsEmit(a.ctx, "transfer-complete", map[string]string{
			"id":         rootId,
			"peerId":     peerId,
			"file":       rootName,
			"transferId": transferId + rootId,
		})
	})

	p.OnTransferProgress(func(peerId string, transferId string, rootId string, rootName string, progress float64) {
		runtime.EventsEmit(a.ctx, "transfer-progress", map[string]string{
			"id":         rootId,
			"peerId":     peerId,
			"file":       rootName,
			"progress":   fmt.Sprintf("%.2f", progress),
			"transferId": transferId + rootId,
		})
	})

	p.OnTransferError(func(peerId string, transferId string, rootId string, rootName string, err error) {
		slog.Warn("sending failed", "name", rootName, "peerId", peerId, "err", err)
		a.removeSession(peerId, p)

		transferRegistry := a.transferRegistry.GetAllTransfersByPeerId(peerId)

		for _, t := range transferRegistry {
			if t.PeerId == peerId && (t.Status == transfer.InProgress || t.Status == transfer.Pending) &&
				t.Direction == transfer.Outgoing {
				err := addNewTransferFileHistory(p.GetPeerInfo().UserName, t.RootName, "SENT", "FAILED", t.RootID)
				if err != nil {
					slog.Error("cannot save transfer history", "err", err)
				}

			}
		}

		runtime.EventsEmit(a.ctx, "transfer-failed", map[string]string{
			"id":         rootId,
			"peerId":     peerId,
			"file":       rootName,
			"transferId": transferId + rootId,
		})
	})

	p.OnTransferPermissionDenied(func(peerId string, transferId string, rootEntries []*pb.RootEntry) {
		rootNames := make([]string, 0)

		for _, entry := range rootEntries {
			rootNames = append(rootNames, entry.GetName())
		}
		slog.Info("receiver declined transfer", "peerId", peerId, "transferId", transferId)

		runtime.EventsEmit(a.ctx, "transfer-permission-denied", map[string]interface{}{
			"peerId":     peerId,
			"transferId": transferId,
			"files":      rootNames,
		})
	})
}

func (a *App) RegisterSession(peerSession *session.PeerSession) {
	a.sessionsMu.Lock()
	a.sessions[peerSession.GetPeerInfo().ID] = peerSession
	a.sessionsMu.Unlock()
	a.bindSession(peerSession)
}

func (a *App) getSession(peerId string) (*session.PeerSession, bool) {
	a.sessionsMu.Lock()
	defer a.sessionsMu.Unlock()
	s, ok := a.sessions[peerId]
	return s, ok
}

// removeSession forgets the session for peerId, but only if it is still s,
// so a newer session to the same peer is never dropped by an old one.
func (a *App) removeSession(peerId string, s *session.PeerSession) {
	a.sessionsMu.Lock()
	defer a.sessionsMu.Unlock()
	if a.sessions[peerId] == s {
		delete(a.sessions, peerId)
	}
}

func (a *App) ListPeers() []discovery.PeerDTO {
	peers := a.discovery.GetPeers() // internal Peer
	result := make([]discovery.PeerDTO, 0, len(peers))

	for _, p := range peers {
		result = append(result, discovery.ToPeerDTO(*p))
	}
	return result
}

func (a *App) OnPeerAdded(peer discovery.Peer) {
	// 🔥 Notify frontend immediately
	if a.ctx != nil {
		slog.Debug("peer found", "peer", peer.Name)
		runtime.EventsEmit(a.ctx, "peer-connected", discovery.ToPeerDTO(peer))
	}
}

func (a *App) OnPeerRemoved(peer discovery.Peer) {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "peer-disconnected", discovery.ToPeerDTO(peer))
	}
}

func (a *App) SendFileToPeer(peerId string, filePaths []string) error {
	slog.Debug("send requested", "peerId", peerId, "items", len(filePaths))

	selectedPeerSession, ok := a.getSession(peerId)
	if !ok {

		peerInfo := a.discovery.GetPeerById(peerId)
		if peerInfo == nil {
			return fmt.Errorf("peer %v not found", peerId)
		}

		slog.Debug("connecting", "peer", peerInfo.Name)

		dialer := &transport.Dialer{}

		conn, err := dialer.Dial(a.ctx, *peerInfo, a.selfPeer)

		if err != nil {
			slog.Warn("cannot connect", "peer", peerInfo.Name, "err", err)
			return fmt.Errorf("peer %v dial error: %w", peerId, err)
		}
		config := transport2.DefaultConfig()

		selectedPeerSession = session.NewPeerSession(a.ctx, conn, config)

		selectedPeerSession.Start(a.currentSettings().DownloadPath)
		a.RegisterSession(selectedPeerSession)
	}

	transferId := uuid.NewString()

	err := a.transferFileToPeer(selectedPeerSession, filePaths, transferId)

	return err
}

func (a *App) transferFileToPeer(peerSession *session.PeerSession, filePaths []string, transferId string) error {

	peerId := peerSession.GetPeerInfo().ID
	err := peerSession.SendToPeer(transferId, filePaths)

	if err != nil {
		_ = peerSession.Stop()
		a.removeSession(peerId, peerSession)

		slog.Warn("cannot offer files", "peerId", peerId, "err", err)
		a.discovery.RemovePeerById(peerId)
		return err
	}

	return nil
}

func (a *App) PickFiles() ([]string, error) {
	paths, err := runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Select files to send",
		Filters: []runtime.FileFilter{
			{DisplayName: "File", Pattern: "*.*"},
		},
	})

	if err != nil {
		return nil, err
	}

	if len(paths) == 0 {
		return nil, fmt.Errorf("no file selected")
	}

	return paths, nil
}

func (a *App) PickFolder() ([]string, error) {
	path, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Select a folders to send",
	})

	if err != nil {
		slog.Error("cannot open folder dialog", "err", err)
		return nil, err
	}

	if len(path) == 0 {
		return nil, fmt.Errorf("no folders selected")
	}

	return []string{path}, nil
}

func (a *App) GetSettings() (*Settings, error) {
	settingsFile, err := getSettingsFilePath()

	if err != nil {
		return nil, err
	}

	var settings *Settings
	settings, err = readSettingsFile(*settingsFile)

	if err != nil {
		return nil, err
	}

	return settings, nil
}

// updateSettings applies change to the saved settings, writes them, and makes
// them current for the running app, so a change takes effect without a
// restart.
func (a *App) updateSettings(change func(*Settings)) error {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()

	settings, err := a.GetSettings()
	if err != nil {
		return err
	}
	change(settings)

	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	settingsFilePath, err := getSettingsFilePath()
	if err != nil {
		return err
	}
	if err := os.WriteFile(*settingsFilePath, data, 0600); err != nil {
		slog.Error("cannot write settings", "err", err)
		return err
	}

	a.settings = settings
	return nil
}

// currentSettings returns a copy of the settings in effect.
func (a *App) currentSettings() Settings {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	return *a.settings
}

func (a *App) SaveSettings(updatedSettings *Settings) error {
	return a.updateSettings(func(s *Settings) {
		if s.IsPermissionRequiredToSendFiles != updatedSettings.IsPermissionRequiredToSendFiles {
			// Changing it in Settings is a deliberate choice: no notice needed.
			s.ReceiveNoticeAnswered = true
		}
		s.DownloadPath = updatedSettings.DownloadPath
		s.UserName = updatedSettings.UserName
		s.IsPermissionRequiredToSendFiles = updatedSettings.IsPermissionRequiredToSendFiles
	})
}

// AnswerReceiveNotice records the user's answer to the one-time notice about
// receiving without being asked, turning "Ask before receiving" on if they
// chose to.
func (a *App) AnswerReceiveNotice(askBeforeReceiving bool) error {
	return a.updateSettings(func(s *Settings) {
		s.ReceiveNoticeAnswered = true
		if askBeforeReceiving {
			s.IsPermissionRequiredToSendFiles = true
		}
	})
}

func (a *App) PickDownloadFolder() (string, error) {
	dialog, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Select a folder to set as download directory",
	})

	if err != nil {
		return "", err
	}
	return dialog, err
}

func (a *App) GetTransferHistories() []transferHistory {
	sentHistories, err := loadOrCreateTransferHistory()
	if err != nil {
		slog.Error("cannot load transfer history", "err", err)
		return nil
	}

	return sentHistories
}

func (a *App) ReceiveFilePermission(peerId string, transferId string, permResp FileReceivePermissionResponse) {

	filePermissionControl := &pb.Control{
		Action:  pb.ControlAction_CONTROL_ACTION_HANDSHAKE_ACK,
		Details: "Files permission",
	}

	if permResp.Mode == pb.PermissionMode_PERMISSION_MODE_ALL {
		filePermissionControl.Mode = pb.PermissionMode_PERMISSION_MODE_ALL
		for rootId := range permResp.Files {
			a.transferRegistry.UpdateTransferRegistryStatusByRootId(rootId, transfer.InProgress)
		}

	} else if permResp.Mode == pb.PermissionMode_PERMISSION_MODE_NONE {
		filePermissionControl.Mode = pb.PermissionMode_PERMISSION_MODE_NONE
		for rootId := range permResp.Files {
			a.transferRegistry.UpdateTransferRegistryStatusByRootId(rootId, transfer.Rejected)
		}
	} else {
		filePermissionControl.Mode = pb.PermissionMode_PERMISSION_MODE_PARTIAL
		var controls []*pb.FileControl

		for rootId, isAllowed := range permResp.Files {
			var transferStatus transfer.Status

			if isAllowed {
				transferStatus = transfer.InProgress
			} else {
				transferStatus = transfer.Rejected
			}

			a.transferRegistry.UpdateTransferRegistryStatusByRootId(rootId, transferStatus)

			controls = append(controls, &pb.FileControl{
				FileId:  rootId,
				Allowed: isAllowed,
			})
		}

		filePermissionControl.Files = controls
	}

	permissionResponse := &pb.Message{
		Version: int32(pb.Protocol_VERSION_V1),
		Type:    pb.MessageType_MESSAGE_TYPE_CONTROL,
		Id:      transferId,
		Payload: &pb.Message_Control{
			Control: filePermissionControl,
		},
	}

	a.mu.Lock()
	p, ok := a.pendingPermissions[transferId]
	delete(a.pendingPermissions, transferId)
	a.mu.Unlock()

	if !ok {
		slog.Warn("no pending request for this answer", "transferId", transferId)
		return
	}

	// Let the session accept chunks only for what the user allowed, before
	// the sender is told it may start.
	switch filePermissionControl.Mode {
	case pb.PermissionMode_PERMISSION_MODE_ALL:
		p.session.AllowRoots(transferId, true, nil)
	case pb.PermissionMode_PERMISSION_MODE_PARTIAL:
		var allowed []string
		for rootId, isAllowed := range permResp.Files {
			if isAllowed {
				allowed = append(allowed, rootId)
			}
		}
		p.session.AllowRoots(transferId, false, allowed)
	}

	err := p.session.Send(permissionResponse, nil)
	slog.Debug("answered file request", "transferId", transferId, "mode", filePermissionControl.Mode)
	if err != nil {
		slog.Error("cannot answer file request", "transferId", transferId, "err", err)
		return
	}
}

func (a *App) ClearTransferHistory() {
	err := clearTransferHistories()

	if err != nil {
		slog.Error("cannot clear transfer history", "err", err)
	}
}

func (a *App) DisconnectPeer(peerId string) {
	peerSession, ok := a.getSession(peerId)
	if !ok {
		return
	}
	_ = peerSession.Stop()
	a.removeSession(peerId, peerSession)
	slog.Debug("closed session", "peerId", peerId)
}
