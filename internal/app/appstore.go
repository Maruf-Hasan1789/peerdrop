package app

import (
	"log/slog"
	"path/filepath"

	"github.com/Maruf-Hasan1789/peerdrop/internal/bookmark"
)

// Replaced in tests, as they don't run in a sandbox.
var (
	createBookmark = bookmark.Create
	openBookmark   = bookmark.Open

	// inAppSandbox reports whether this is the Mac App Store version, which
	// can only use Downloads and folders that the user has chosen.
	inAppSandbox = bookmark.InSandbox
)

// defaultDownloadFolder returns the Downloads folder of the user.
func defaultDownloadFolder() string {
	dir := filepath.Join(homeDir(), "Downloads")
	if inAppSandbox() {
		// The sandbox has a private home folder, with a link to the real one.
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return real
		}
	}
	return dir
}

// bookmarkFor returns what is needed to use a download folder after a restart.
func bookmarkFor(path string) ([]byte, error) {
	if !inAppSandbox() || path == defaultDownloadFolder() {
		return nil, nil
	}
	return createBookmark(path)
}

// RestoreDownloadFolder regains access to a folder chosen earlier. If that
// fails, for example because it was deleted, files go to Downloads again:
// otherwise nothing could be received.
func RestoreDownloadFolder(s *Settings) {
	if !inAppSandbox() || s.DownloadPath == defaultDownloadFolder() {
		return
	}
	path, err := openBookmark(s.DownloadBookmark)
	if err == nil && path == s.DownloadPath {
		return
	}
	if err != nil {
		slog.Warn("no access to the download folder, using Downloads", "err", err)
		path, s.DownloadBookmark = defaultDownloadFolder(), nil
	}
	s.DownloadPath = path
	if err := writeSettings(s); err != nil {
		slog.Error("cannot save the new download folder", "err", err)
	}
}
