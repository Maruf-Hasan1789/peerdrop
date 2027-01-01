package session

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDiscardRemovesOnlyWhatTransferCreated(t *testing.T) {
	dl := t.TempDir()
	// The user's own files, including ones that look like temporary files.
	mine := []string{"report.pdf", "report.pdf.peerdrop-part", "Photos/keep/old.jpg", "Photos.peerdrop-part/x.jpg"}
	for _, m := range mine {
		path := filepath.Join(dl, filepath.FromSlash(m))
		os.MkdirAll(filepath.Dir(path), 0755)
		os.WriteFile(path, []byte("mine"), 0644)
	}

	p := newTestReceiver(t, dl)
	file, err := p.create(fileRoot("report.pdf"), "report.pdf")
	if err != nil {
		t.Fatal(err)
	}
	folder, err := p.create(dirRoot("Photos"), "a.jpg", "trip/day1/b.jpg")
	if err != nil {
		t.Fatal(err)
	}
	file.discard()
	folder.discard()

	if got := listDir(t, dl); len(got) != 4 {
		t.Errorf("downloads contain %q, want only the user's 4", got)
	}
	for _, m := range mine {
		if data, _ := os.ReadFile(filepath.Join(dl, filepath.FromSlash(m))); string(data) != "mine" {
			t.Errorf("user's %s was changed or removed", m)
		}
	}
}

func TestDiscardKeepsFolderUserAddedTo(t *testing.T) {
	dl := t.TempDir()
	root, err := newTestReceiver(t, dl).create(dirRoot("Shared"), "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	userFile := filepath.Join(root.stage, "notes.txt")
	os.WriteFile(userFile, []byte("mine"), 0644)

	root.discard()

	if got := listDir(t, root.stage); len(got) != 1 || got[0] != "notes.txt" {
		t.Errorf("folder contains %q, want only the user's notes.txt", got)
	}
}

func TestMkdirAllTracked(t *testing.T) {
	base := t.TempDir()
	os.Mkdir(filepath.Join(base, "a"), 0755)
	created, err := mkdirAllTracked(base, filepath.Join(base, "a", "b", "c"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(base, "a", "b"), filepath.Join(base, "a", "b", "c")}
	if len(created) != 2 || created[0] != want[0] || created[1] != want[1] {
		t.Errorf("created %v, want %v", created, want)
	}
	if _, err := mkdirAllTracked(base, filepath.Dir(base)); err == nil {
		t.Errorf("accepted a folder outside base")
	}
}
