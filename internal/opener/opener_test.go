package opener

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestCanOpen(t *testing.T) {
	for _, name := range []string{"a.pdf", "Photo.JPG", "notes (1).txt", "a.exe.txt"} {
		if !CanOpen(name, false) {
			t.Errorf("%s is not opened", name)
		}
	}
	for _, name := range []string{"a.exe", "a.txt.exe", "run.sh", "x.command", "x.desktop", "x.lnk", "x.bat", "x.js",
		"x.html", "x.docm", "x.dmg", "x.url", "README", ".profile", "a.pdf.", "x"} {
		if CanOpen(name, false) {
			t.Errorf("%s is opened", name)
		}
	}
	if !CanOpen("Photos", true) || CanOpen("Game.app", true) || CanOpen("a.pdf", true) {
		t.Error("wrong answer for a folder")
	}
}

func TestOpenChecksWhatIsThere(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "a.sh")
	os.WriteFile(program, nil, 0644)
	bundle := filepath.Join(dir, "a.pdf") // a folder, whatever its name says
	os.Mkdir(bundle, 0755)
	for _, path := range []string{program, bundle} {
		if err := Open(path); !errors.Is(err, ErrUnsafe) {
			t.Errorf("Open(%s) = %v", filepath.Base(path), err)
		}
	}
	missing := filepath.Join(dir, "missing.txt")
	for _, err := range []error{Open(missing), Show(missing)} {
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("missing file: %v", err)
		}
	}
}
