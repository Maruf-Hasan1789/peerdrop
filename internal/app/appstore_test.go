package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
)

// inFakeSandbox sets up the folders like the Mac App Store sandbox does, and
// bookmarks that just contain the path.
func inFakeSandbox(t *testing.T) (downloads string) {
	t.Helper()
	useTempConfig(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	downloads, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(downloads, filepath.Join(os.Getenv("HOME"), "Downloads")); err != nil {
		t.Skip("cannot create links here:", err)
	}
	realCreate, realOpen, realCheck := createBookmark, openBookmark, inAppSandbox
	t.Cleanup(func() { createBookmark, openBookmark, inAppSandbox = realCreate, realOpen, realCheck })
	inAppSandbox = func() bool { return true }
	createBookmark = func(path string) ([]byte, error) { return []byte(path), nil }
	openBookmark = func(b []byte) (string, error) {
		if len(b) == 0 {
			return "", errors.New("no bookmark")
		}
		return string(b), nil
	}
	return downloads
}

func loadSettings(t *testing.T) *Settings {
	t.Helper()
	s, err := LoadOrCreateSettings()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAppStoreVersionKeepsTheDownloadFolder(t *testing.T) {
	downloads := inFakeSandbox(t)
	s := loadSettings(t)
	if s.DownloadPath != downloads {
		t.Fatalf("the default is %q, want the real folder %q", s.DownloadPath, downloads)
	}
	a := &App{settings: s, discovery: discovery.New(discovery.Peer{})}

	chosen := *s
	chosen.DownloadPath = "/chosen"
	if err := a.SaveSettings(&chosen); err != nil {
		t.Fatal(err)
	}
	// The interface sends settings without a bookmark. It must not get lost.
	chosen.UserName, chosen.DownloadBookmark = "new name", nil
	if err := a.SaveSettings(&chosen); err != nil {
		t.Fatal(err)
	}
	s = loadSettings(t)
	RestoreDownloadFolder(s)
	if s.DownloadPath != "/chosen" || string(s.DownloadBookmark) != "/chosen" {
		t.Errorf("after a restart: %q, bookmark %q", s.DownloadPath, s.DownloadBookmark)
	}

	openBookmark = func([]byte) (string, error) { return "/moved", nil }
	RestoreDownloadFolder(s)
	if got := loadSettings(t).DownloadPath; got != "/moved" {
		t.Errorf("a moved folder is saved as %q", got)
	}

	openBookmark = func([]byte) (string, error) { return "", errors.New("gone") }
	RestoreDownloadFolder(s)
	if got := loadSettings(t); got.DownloadPath != downloads || got.DownloadBookmark != nil {
		t.Errorf("a deleted folder leaves %q, want Downloads", got.DownloadPath)
	}
}

func TestFolderWithoutBookmarkIsRefused(t *testing.T) {
	downloads := inFakeSandbox(t)
	createBookmark = func(string) ([]byte, error) { return nil, errors.New("no access") }
	a := &App{settings: loadSettings(t), discovery: discovery.New(discovery.Peer{})}
	chosen := a.currentSettings()
	chosen.DownloadPath = "/chosen"
	if err := a.SaveSettings(&chosen); err == nil {
		t.Error("no error for a folder that stops working after a restart")
	}
	if got := loadSettings(t).DownloadPath; got != downloads {
		t.Errorf("the folder changed to %q", got)
	}
}
