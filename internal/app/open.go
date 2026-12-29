package app

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"

	"github.com/Maruf-Hasan1789/peerdrop/internal/opener"
)

// canOpen reports whether to offer opening a received item.
func canOpen(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && opener.CanOpen(path, info.IsDir())
}

// OpenReceived opens a received item with its usual program. The frontend only
// knows IDs, so it can never have anything else opened.
func (a *App) OpenReceived(savedId string) error {
	return a.withSaved(savedId, a.openFile)
}

// ShowReceived shows a received item in the file manager.
func (a *App) ShowReceived(savedId string) error {
	return a.withSaved(savedId, a.showFile)
}

func (a *App) withSaved(savedId string, do func(path string) error) error {
	path, ok := a.savedPath(savedId)
	if !ok {
		return userErrorf("PeerDrop no longer knows where this is.")
	}
	err := do(path)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrNotExist):
		return userErrorf("It is no longer there. It may have been moved, renamed or deleted.")
	case errors.Is(err, opener.ErrUnsafe):
		return userErrorf("PeerDrop doesn't open this type of file. Use Show in folder instead.")
	default:
		slog.Warn("cannot open received item", "err", err)
		return userErrorf("The system couldn't open it.")
	}
}

func (a *App) savedPath(savedId string) (string, bool) {
	if savedId == "" {
		return "", false
	}
	if path, ok := a.saved.Load(savedId); ok {
		return path.(string), true
	}
	entries, err := a.history.all()
	if err != nil {
		slog.Warn("cannot read transfer history", "err", err)
	}
	for _, e := range entries {
		if e.SavedID == savedId {
			return e.Path, true
		}
	}
	return "", false
}
