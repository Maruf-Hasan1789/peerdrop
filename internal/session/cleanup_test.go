package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
)

func TestDiscardRemovesOnlyWhatTransferCreated(t *testing.T) {
	dl := t.TempDir()
	// The user's own files that share names with the incoming transfer.
	mine := filepath.Join(dl, "report.pdf")
	os.WriteFile(mine, []byte("mine"), 0644)
	os.MkdirAll(filepath.Join(dl, "Photos", "keep"), 0755)
	os.WriteFile(filepath.Join(dl, "Photos", "keep", "old.jpg"), []byte("mine"), 0644)

	p := newTestReceiver()
	file := fileRoot("report.pdf")
	folder := dirRoot("Photos")

	for _, c := range []struct {
		root *pb.RootEntry
		path string
	}{
		{file, "report.pdf"},
		{folder, "a.jpg"},
		{folder, "trip/day1/b.jpg"},
	} {
		f, _, err := p.createIncomingFile(c.root, &pb.FileMeta{Path: c.path}, dl)
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
	}

	p.DiscardIncomingRoot(file.Id)
	p.DiscardIncomingRoot(folder.Id)

	for _, gone := range []string{"report (1).pdf", "Photos (1)"} {
		if _, err := os.Stat(filepath.Join(dl, gone)); !os.IsNotExist(err) {
			t.Errorf("%s was not removed", gone)
		}
	}
	for _, kept := range []string{"report.pdf", "Photos/keep/old.jpg"} {
		if _, err := os.Stat(filepath.Join(dl, kept)); err != nil {
			t.Errorf("user's %s was removed: %v", kept, err)
		}
	}
}

func TestDiscardKeepsFolderUserAddedTo(t *testing.T) {
	dl := t.TempDir()
	p := newTestReceiver()
	folder := dirRoot("Shared")
	f, _, err := p.createIncomingFile(folder, &pb.FileMeta{Path: "a.txt"}, dl)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()

	userFile := filepath.Join(dl, "Shared", "notes.txt")
	os.WriteFile(userFile, []byte("mine"), 0644)

	p.DiscardIncomingRoot(folder.Id)

	if _, err := os.Stat(userFile); err != nil {
		t.Errorf("user's file inside the folder was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dl, "Shared", "a.txt")); !os.IsNotExist(err) {
		t.Errorf("transferred file was not removed")
	}
}

func TestCompletedRootIsNeverDiscarded(t *testing.T) {
	dl := t.TempDir()
	p := newTestReceiver()
	root := fileRoot("done.txt")
	f, path, err := p.createIncomingFile(root, &pb.FileMeta{Path: "done.txt"}, dl)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()

	p.forgetCreated(root.Id)
	p.DiscardIncomingRoot(root.Id)

	if _, err := os.Stat(path); err != nil {
		t.Errorf("completed file was removed: %v", err)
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
