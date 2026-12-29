package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/Maruf-Hasan1789/peerdrop/internal/session"
	"github.com/google/uuid"
)

// maxHistory is how many entries are kept; the oldest are dropped first.
const maxHistory = 500

const (
	directionSent     = "SENT"
	directionReceived = "RECEIVED"

	statusCompleted = "COMPLETED"
	statusFailed    = "FAILED"
	statusDeclined  = "DECLINED"
	statusCancelled = "CANCELLED"
)

// transferHistory is one entry, as stored on disk and shown in the frontend.
type transferHistory struct {
	Peer         string `json:"peer"`
	TransferID   string `json:"transfer_id"`
	FileName     string `json:"file_name"`
	TransferType string `json:"transfer_type"` // SENT or RECEIVED
	Status       string `json:"status"`        // COMPLETED, FAILED, DECLINED or CANCELLED
	TimeStamp    int64  `json:"time_stamp"`

	// Only for received items that were saved. The ID is made here, because a
	// sender could use the same one twice.
	SavedID string `json:"saved_id,omitempty"`
	Path    string `json:"path,omitempty"`

	// Openable is set for the frontend, and not stored.
	Openable bool `json:"openable,omitempty"`
}

// history keeps past transfers, oldest first, in memory and on disk. The
// file is read once, on first use.
type history struct {
	mu      sync.Mutex
	loaded  bool
	entries []transferHistory
}

func historyFilePath() (string, error) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("cannot find the config folder: %w", err)
	}
	dir := filepath.Join(configDir, "PeerDrop", "transferHistory")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("cannot create the history folder: %w", err)
	}
	return filepath.Join(dir, "transfer_history.json"), nil
}

// load reads the file if that has not happened yet. mu must be held.
func (h *history) load() error {
	if h.loaded {
		return nil
	}
	path, err := historyFilePath()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var entries []transferHistory
	if len(data) > 0 {
		if err := json.Unmarshal(data, &entries); err != nil {
			// Keep the unreadable file, but do not let it block history.
			slog.Error("history is unreadable, starting a new one", "err", err)
			if err := os.Rename(path, path+".corrupt"); err != nil {
				return err
			}
			entries = nil
		}
	}
	h.entries = trimHistory(withoutRepeats(entries))
	h.loaded = true
	return nil
}

// withoutRepeats drops exact copies of earlier entries. Older versions saved
// the whole list again with every transfer.
func withoutRepeats(entries []transferHistory) []transferHistory {
	seen := make(map[transferHistory]bool, len(entries))
	var out []transferHistory
	for _, e := range entries {
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	return out
}

func trimHistory(entries []transferHistory) []transferHistory {
	if extra := len(entries) - maxHistory; extra > 0 {
		return append([]transferHistory(nil), entries[extra:]...)
	}
	return entries
}

// save replaces the file, so a crash cannot leave half of it. mu must be held.
func (h *history) save() error {
	path, err := historyFilePath()
	if err != nil {
		return err
	}
	entries := h.entries
	if entries == nil {
		entries = []transferHistory{}
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (h *history) add(e transferHistory) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.load(); err != nil {
		return err
	}
	h.entries = trimHistory(append(h.entries, e))
	return h.save()
}

func (h *history) all() ([]transferHistory, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.load(); err != nil {
		return nil, err
	}
	return append([]transferHistory{}, h.entries...), nil
}

func (h *history) clear() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.entries, h.loaded = nil, true
	return h.save()
}

// record adds a finished transfer of one item to the history.
func (a *App) record(peer discovery.Peer, transferId, name, direction, status string) {
	a.addHistory(transferHistory{
		Peer:         peer.UserName,
		TransferID:   transferId,
		FileName:     name,
		TransferType: direction,
		Status:       status,
	})
}

// recordSaved adds a received item, and returns the ID to open it with.
func (a *App) recordSaved(peer discovery.Peer, item session.Item) string {
	id := uuid.NewString()
	a.saved.Store(id, item.Path)
	a.addHistory(transferHistory{
		Peer:         peer.UserName,
		TransferID:   item.TransferID,
		FileName:     filepath.Base(item.Path),
		TransferType: directionReceived,
		Status:       statusCompleted,
		SavedID:      id,
		Path:         item.Path,
	})
	return id
}

func (a *App) addHistory(e transferHistory) {
	e.TimeStamp = time.Now().UnixMilli()
	if err := a.history.add(e); err != nil {
		slog.Error("cannot save transfer history", "err", err)
	}
}

func (a *App) GetTransferHistories() ([]transferHistory, error) {
	entries, err := a.history.all()
	for i, e := range entries {
		entries[i].Openable = e.Path != "" && canOpen(e.Path)
	}
	return entries, err
}

func (a *App) ClearTransferHistory() error {
	return a.history.clear()
}
