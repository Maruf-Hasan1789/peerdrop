package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
)

// testReceiver saves files without a connection.
type testReceiver struct {
	*receiver
	t *testing.T
}

func newTestReceiver(t *testing.T, downloads string) testReceiver {
	rcv := newReceiver(nil)
	rcv.downloadPath = downloads
	return testReceiver{rcv, t}
}

// create makes the file for path inside entry, registering it on first use.
func (r testReceiver) create(entry *pb.RootEntry, path string) (*os.File, string, error) {
	root := r.roots[entry.GetId()]
	if root == nil {
		root = &incomingRoot{entry: entry}
		r.roots[entry.GetId()] = root
	}
	return r.createFile(root, &pb.FileMeta{Path: path})
}

func fileRoot(name string) *pb.RootEntry {
	return &pb.RootEntry{Id: "r-" + name, Name: name, Type: pb.RootEntryType_ROOT_ENTRY_TYPE_FILE}
}

func dirRoot(name string) *pb.RootEntry {
	return &pb.RootEntry{Id: "d-" + name, Name: name, Type: pb.RootEntryType_ROOT_ENTRY_TYPE_DIRECTORY}
}

func rel(t *testing.T, base, path string) string {
	t.Helper()
	r, err := filepath.Rel(base, path)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.ToSlash(r)
}

func TestSingleFileSavedDirectlyInDownloads(t *testing.T) {
	dl := t.TempDir()
	p := newTestReceiver(t, dl)
	root := fileRoot("report.pdf")

	f, path, err := p.create(root, "report.pdf")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if got := rel(t, dl, path); got != "report.pdf" {
		t.Errorf("saved at %q, want report.pdf", got)
	}
}

func TestExistingFileIsKeptAndNewOneNumbered(t *testing.T) {
	dl := t.TempDir()
	existing := filepath.Join(dl, "report.pdf")
	os.WriteFile(existing, []byte("mine"), 0644)

	f, path, err := newTestReceiver(t, dl).create(fileRoot("report.pdf"), "report.pdf")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if got := rel(t, dl, path); got != "report (1).pdf" {
		t.Errorf("saved at %q, want report (1).pdf", got)
	}
	if data, _ := os.ReadFile(existing); string(data) != "mine" {
		t.Errorf("existing file was changed")
	}
}

func TestFolderSavedAsFolder(t *testing.T) {
	dl := t.TempDir()
	os.Mkdir(filepath.Join(dl, "Photos"), 0755) // already taken
	p := newTestReceiver(t, dl)
	root := dirRoot("Photos")

	var paths []string
	for _, rp := range []string{"a.jpg", "trip/b.jpg", `trip\c.jpg`} {
		f, path, err := p.create(root, rp)
		if err != nil {
			t.Fatalf("%s: %v", rp, err)
		}
		f.Close()
		paths = append(paths, rel(t, dl, path))
	}
	want := []string{"Photos (1)/a.jpg", "Photos (1)/trip/b.jpg", "Photos (1)/trip/c.jpg"}
	for i := range want {
		if paths[i] != want[i] {
			t.Errorf("file %d saved at %q, want %q", i, paths[i], want[i])
		}
	}
}

func TestHostileNamesStayInsideDownloads(t *testing.T) {
	parent := t.TempDir()
	dl := filepath.Join(parent, "Downloads")

	hostile := []struct {
		root *pb.RootEntry
		path string
	}{
		{fileRoot("../../escape.txt"), "escape.txt"},
		{fileRoot(".."), "x"},
		{fileRoot(""), "x"},
		{fileRoot("/etc/passwd"), "passwd"},
		{dirRoot("../Outside"), "a.txt"},
		{dirRoot("Inside"), "../../escape.txt"},
		{dirRoot("Inside"), "/abs.txt"},
		{dirRoot("Inside"), `C:\evil.txt`},
	}
	for _, h := range hostile {
		f, path, err := newTestReceiver(t, dl).create(h.root, h.path)
		if err == nil {
			f.Close()
			t.Errorf("root %q path %q: accepted at %q", h.root.Name, h.path, path)
		}
	}

	if leftovers, _ := os.ReadDir(dl); len(leftovers) != 0 {
		t.Errorf("rejected transfers left %d entries in Downloads", len(leftovers))
	}

	entries, _ := os.ReadDir(parent)
	for _, e := range entries {
		if e.Name() != "Downloads" {
			t.Errorf("created %q outside Downloads", e.Name())
		}
	}
}
