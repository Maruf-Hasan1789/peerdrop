package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/diskspace"
	"github.com/Maruf-Hasan1789/peerdrop/internal/identity"
	"github.com/Maruf-Hasan1789/peerdrop/internal/opener"
	"github.com/Maruf-Hasan1789/peerdrop/internal/session"
	transport2 "github.com/Maruf-Hasan1789/peerdrop/internal/transport"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	transport "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
	"github.com/Maruf-Hasan1789/peerdrop/internal/trust"
	"github.com/google/uuid"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

type App struct {
	ctx                context.Context
	discovery          *discovery.Discovery
	identity           *identity.Identity
	trusted            *trust.Store
	settings           *Settings // guarded by settingsMu
	settingsMu         sync.Mutex
	history            history
	pendingPermissions map[string]pendingPermission
	requestTimeout     time.Duration
	pairing            *activePairing // nil if there is none
	mu                 sync.Mutex     // guards pendingPermissions and pairing

	// sessions holds the outgoing session for each peer ID, incoming the one
	// each peer opened, and active the session of each running item.
	sessions   map[string]*session.PeerSession
	incoming   map[string]*session.PeerSession
	active     map[string]*session.PeerSession
	sessionsMu sync.Mutex

	// partials keeps interrupted downloads for resuming.
	partials *session.Partials

	// notifyMu guards these. notifier is nil without permission to notify.
	notifyMu      sync.Mutex
	notifier      notifier
	unfocused     bool
	outcomes      []outcome // ended, but not announced yet
	outcomesTimer *time.Timer

	// saved holds where received items are, by the ID given to them here. The
	// history has them too, but it can be cleared.
	saved sync.Map

	// These are diskspace.Free, opener.Open and opener.Show, except in tests.
	freeSpace func(dir string) (int64, error)
	openFile  func(path string) error
	showFile  func(path string) error

	// emitEvent replaces the Wails event call in tests.
	emitEvent func(name string, data any)
}

// requestTimeout is how long the user has to answer a file request.
const requestTimeout = 2 * time.Minute

// pendingPermission is a file request the user has not answered.
type pendingPermission struct {
	session *session.PeerSession
	roots   []*pb.RootEntry
}

type FileReceivePermissionResponse struct {
	Mode  pb.PermissionMode `json:"mode"`
	Files map[string]bool   `json:"files"`
}

func NewApp(d *discovery.Discovery, id *identity.Identity, trusted *trust.Store) *App {
	return &App{
		discovery:          d,
		identity:           id,
		trusted:            trusted,
		pendingPermissions: make(map[string]pendingPermission),
		requestTimeout:     requestTimeout,
		sessions:           make(map[string]*session.PeerSession),
		incoming:           make(map[string]*session.PeerSession),
		active:             make(map[string]*session.PeerSession),
		partials:           session.NewPartials(),
		freeSpace:          diskspace.Free,
		openFile:           opener.Open,
		showFile:           opener.Show,
	}
}

func (a *App) Startup(ctx context.Context, settings *Settings) {
	a.ctx = ctx
	a.settingsMu.Lock()
	a.settings = settings
	a.settingsMu.Unlock()
}

func (a *App) RegisterSession(peerSession *session.PeerSession) {
	a.sessionsMu.Lock()
	a.sessions[peerSession.GetPeerInfo().ID] = peerSession
	a.sessionsMu.Unlock()
}

func (a *App) getSession(peerId string) (*session.PeerSession, bool) {
	a.sessionsMu.Lock()
	defer a.sessionsMu.Unlock()
	s, ok := a.sessions[peerId]
	return s, ok
}

// HasSession reports whether there is an open connection to send to peerId.
func (a *App) HasSession(peerId string) bool {
	_, ok := a.getSession(peerId)
	return ok
}

// replaceIncoming registers a session a peer opened. A device only opens a
// new one when its old one is gone, which this side may not have noticed.
// Ending the old one makes its downloads resumable.
func (a *App) replaceIncoming(s *session.PeerSession) {
	peerId := s.GetPeerInfo().ID
	a.sessionsMu.Lock()
	old := a.incoming[peerId]
	a.incoming[peerId] = s
	a.sessionsMu.Unlock()
	if old != nil {
		_ = old.Stop()
	}
}

func (a *App) removeIncoming(s *session.PeerSession) {
	a.sessionsMu.Lock()
	defer a.sessionsMu.Unlock()
	if peerId := s.GetPeerInfo().ID; a.incoming[peerId] == s {
		delete(a.incoming, peerId)
	}
}

func (a *App) itemStarted(s *session.PeerSession, item session.Item) {
	a.sessionsMu.Lock()
	defer a.sessionsMu.Unlock()
	a.active[item.ID] = s
}

func (a *App) itemEnded(item session.Item) {
	a.sessionsMu.Lock()
	defer a.sessionsMu.Unlock()
	delete(a.active, item.ID)
}

// CancelTransfer stops an item that is being sent or received. The usual
// failed event follows, marked as cancelled.
func (a *App) CancelTransfer(itemId string) {
	a.sessionsMu.Lock()
	s := a.active[itemId]
	a.sessionsMu.Unlock()
	if s != nil {
		s.Cancel(itemId)
	}
}

// Shutdown ends receiving and removes unfinished downloads. Call it when the
// app exits.
func (a *App) Shutdown() {
	a.sessionsMu.Lock()
	open := make([]*session.PeerSession, 0, len(a.incoming))
	for _, s := range a.incoming {
		open = append(open, s)
	}
	a.sessionsMu.Unlock()
	for _, s := range open {
		_ = s.Stop()
	}
	a.partials.Clear()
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
		result = append(result, a.peerDTO(p))
	}
	return result
}

func (a *App) OnPeerAdded(peer discovery.Peer) {
	// 🔥 Notify frontend immediately
	if a.ctx != nil {
		slog.Debug("peer found", "peer", peer.Name)
		a.emit("peer-connected", a.peerDTO(peer))
	}
}

func (a *App) OnPeerRemoved(peer discovery.Peer) {
	if a.ctx != nil {
		a.emit("peer-disconnected", a.peerDTO(peer))
	}
}

// userError is a message written for the user, shown as it is.
type userError string

func (e userError) Error() string { return string(e) }

func userErrorf(format string, args ...any) error {
	return userError(fmt.Sprintf(format, args...))
}

func displayName(p discovery.Peer) string {
	if p.UserName != "" {
		return p.UserName
	}
	return "the device"
}

// updateNeeded explains which device has to be updated.
func updateNeeded(peer discovery.Peer, selfVersion string) error {
	if peer.OlderThan(selfVersion) {
		return userErrorf("%s has an older version of PeerDrop. Update it there, then try again.", displayName(peer))
	}
	return userErrorf("%s has a newer version of PeerDrop. Update PeerDrop on this device, then try again.", displayName(peer))
}

// OnIncompatiblePeer tells the user that someone could not connect to send
// files because the versions differ.
func (a *App) OnIncompatiblePeer(e *transport.IncompatibleError) {
	a.emit("peer-incompatible", map[string]string{"message": updateNeeded(e.Peer, e.SelfVersion).Error()})
}

// connectError explains why a peer could not be reached.
func connectError(err error, peer discovery.Peer) error {
	var incompatible *transport.IncompatibleError
	switch {
	case errors.As(err, &incompatible):
		return updateNeeded(incompatible.Peer, incompatible.SelfVersion)
	case errors.Is(err, transport.ErrCannotPair):
		return userErrorf("%s has a version of PeerDrop without pairing. Update it there, then try again.", displayName(peer))
	case errors.Is(err, transport.ErrWrongDevice):
		return userErrorf("Another device answered instead of %s, so nothing was sent. Wait a moment, then try again.", displayName(peer))
	default:
		return userErrorf("Couldn't reach %s. Check that both devices are on the same network.", displayName(peer))
	}
}

// How an offer was answered. The frontend knows these values.
const (
	offerAccepted   = "accepted"
	offerDeclined   = "declined"
	offerUnanswered = "unanswered"
)

// SendFileToPeer offers files to a peer and waits for the answer, which it
// returns. Errors are written for the user.
func (a *App) SendFileToPeer(peerId string, filePaths []string) (string, error) {
	slog.Debug("send requested", "peerId", peerId, "items", len(filePaths))

	selectedPeerSession, ok := a.getSession(peerId)
	if !ok {

		peerInfo, known := a.discovery.GetPeerById(peerId)
		if !known {
			return "", userErrorf("This device is no longer on the network.")
		}

		slog.Debug("connecting", "peer", peerInfo.Name)

		self := a.discovery.Self()
		if peerInfo.Version != self.Version {
			return "", updateNeeded(peerInfo, self.Version)
		}
		dialer := &transport.Dialer{Identity: a.identity}

		conn, err := dialer.Dial(a.ctx, peerInfo, &self)

		if err != nil {
			slog.Warn("cannot connect", "peer", peerInfo.Name, "err", err)
			return "", connectError(err, peerInfo)
		}
		a.noteName(conn.PeerInfo())
		config := transport2.DefaultConfig()

		selectedPeerSession = session.NewPeerSession(a.ctx, conn, config, outgoingEvents{app: a})

		selectedPeerSession.Start(a.currentSettings().DownloadPath)
		a.RegisterSession(selectedPeerSession)
	}

	transferId := uuid.NewString()

	return a.transferFileToPeer(selectedPeerSession, filePaths, transferId)
}

func (a *App) transferFileToPeer(peerSession *session.PeerSession, filePaths []string, transferId string) (string, error) {

	peerId := peerSession.GetPeerInfo().ID
	err := peerSession.SendToPeer(transferId, filePaths)
	if errors.Is(err, session.ErrNoAnswer) {
		slog.Info("no answer to the offer", "peerId", peerId, "transferId", transferId)
		a.notify(uuid.NewString(), "No answer from "+displayName(peerSession.GetPeerInfo()), "Nobody accepted the files.")
		a.emit("transfer-unanswered", map[string]string{"peerId": peerId, "transferId": transferId})
		return offerUnanswered, nil
	}
	if errors.Is(err, session.ErrDeclined) {
		return offerDeclined, nil
	}

	if err != nil {
		_ = peerSession.Stop()
		a.removeSession(peerId, peerSession)

		slog.Warn("cannot offer files", "peerId", peerId, "err", err)
		return "", userErrorf("The connection to %s was lost before the transfer started.", displayName(peerSession.GetPeerInfo()))
	}

	return offerAccepted, nil
}

func (a *App) PickFiles() ([]string, error) {
	paths, err := runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{
		// No filter: on macOS "*.*" matches nothing, and on Linux it hides
		// files without an extension.
		Title:            "Select files to send",
		DefaultDirectory: dialogDir(),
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
		Title:            "Select a folders to send",
		DefaultDirectory: dialogDir(),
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

	if err := writeSettings(settings); err != nil {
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
	folder := updatedSettings.DownloadPath
	newFolder := folder != a.currentSettings().DownloadPath
	var folderBookmark []byte
	if newFolder {
		var err error
		if folderBookmark, err = bookmarkFor(folder); err != nil {
			slog.Error("cannot keep access to the download folder", "err", err)
			return userErrorf("PeerDrop can't save files in this folder. Please choose another one.")
		}
	}
	err := a.updateSettings(func(s *Settings) {
		if s.IsPermissionRequiredToSendFiles != updatedSettings.IsPermissionRequiredToSendFiles {
			// Changing it in Settings is a deliberate choice: no notice needed.
			s.ReceiveNoticeAnswered = true
		}
		if newFolder {
			s.DownloadPath, s.DownloadBookmark = folder, folderBookmark
		}
		s.UserName = updatedSettings.UserName
		s.IsPermissionRequiredToSendFiles = updatedSettings.IsPermissionRequiredToSendFiles
	})
	if err != nil {
		return err
	}
	a.discovery.SetUserName(updatedSettings.UserName)
	return nil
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
		Title:            "Select a folder to set as download directory",
		DefaultDirectory: dialogDir(),
	})

	if err != nil {
		return "", err
	}
	return dialog, err
}

// ReceiveFilePermission answers a file request. Files says which items are
// accepted when only some are; anything left out is declined.
func (a *App) ReceiveFilePermission(peerId string, transferId string, permResp FileReceivePermissionResponse) {
	request, ok := a.takeRequest(transferId)
	if !ok {
		slog.Warn("no pending request for this answer", "transferId", transferId)
		return
	}
	a.answerRequest(transferId, request, permResp)
}

// takeRequest removes an unanswered request, so it is answered only once.
func (a *App) takeRequest(transferId string) (pendingPermission, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	request, ok := a.pendingPermissions[transferId]
	delete(a.pendingPermissions, transferId)
	if ok {
		a.requestAnswered(transferId)
	}
	return request, ok
}

// expireRequest declines a request the user did not answer in time.
func (a *App) expireRequest(transferId string) {
	request, ok := a.takeRequest(transferId)
	if !ok {
		return
	}
	slog.Info("request expired", "transferId", transferId)
	a.requestGone(transferId, request, "expired")
	a.answerRequest(transferId, request, FileReceivePermissionResponse{
		Mode: pb.PermissionMode_PERMISSION_MODE_NONE,
	})
}

// requestGone closes the request in the frontend. reason is "expired" or
// "disconnected".
func (a *App) requestGone(transferId string, request pendingPermission, reason string) {
	a.emit("permission-expired", map[string]string{
		"transfer_id": transferId,
		"user_name":   request.session.GetPeerInfo().UserName,
		"reason":      reason,
	})
}

func (a *App) answerRequest(transferId string, request pendingPermission, permResp FileReceivePermissionResponse) {
	peer := request.session.GetPeerInfo()
	var accepted []string
	for _, r := range request.roots {
		if permResp.Mode == pb.PermissionMode_PERMISSION_MODE_ALL ||
			permResp.Mode == pb.PermissionMode_PERMISSION_MODE_PARTIAL && permResp.Files[r.GetId()] {
			accepted = append(accepted, r.GetId())
		} else {
			a.record(peer, transferId, r.GetName(), directionReceived, statusDeclined)
		}
	}
	if err := request.session.Answer(transferId, request.roots, accepted); err != nil {
		slog.Error("cannot answer file request", "transferId", transferId, "err", err)
		return
	}
	slog.Debug("answered file request", "transferId", transferId, "accepted", len(accepted))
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
