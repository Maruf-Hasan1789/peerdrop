package session

import (
	"os"
	"path/filepath"
	"strings"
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

// create makes the temporary files for paths inside entry.
func (r testReceiver) create(entry *pb.RootEntry, paths ...string) (*incomingRoot, error) {
	root := newIncomingRoot("t", entry)
	for _, p := range paths {
		f, err := r.createFile(root, &pb.FileMeta{Path: p})
		if err != nil {
			return root, err
		}
		f.Close()
	}
	return root, nil
}

// save creates the files and gives the root its real name, relative to the
// downloads.
func (r testReceiver) save(entry *pb.RootEntry, paths ...string) string {
	r.t.Helper()
	root, err := r.create(entry, paths...)
	if err != nil {
		r.t.Fatal(err)
	}
	path, err := r.publish(root)
	if err != nil {
		r.t.Fatal(err)
	}
	return rel(r.t, r.downloadPath, path)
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
	if got := newTestReceiver(t, dl).save(fileRoot("report.pdf"), "report.pdf"); got != "report.pdf" {
		t.Errorf("saved at %q, want report.pdf", got)
	}
	if got := listDir(t, dl); len(got) != 1 {
		t.Errorf("downloads contain %q", got)
	}
}

func TestExistingFileIsKeptAndNewOneNumbered(t *testing.T) {
	dl := t.TempDir()
	existing := filepath.Join(dl, "report.pdf")
	os.WriteFile(existing, []byte("mine"), 0644)

	if got := newTestReceiver(t, dl).save(fileRoot("report.pdf"), "report.pdf"); got != "report (1).pdf" {
		t.Errorf("saved at %q, want report (1).pdf", got)
	}
	if data, _ := os.ReadFile(existing); string(data) != "mine" {
		t.Errorf("existing file was changed")
	}
}

func TestFolderSavedAsFolder(t *testing.T) {
	dl := t.TempDir()
	os.Mkdir(filepath.Join(dl, "Photos"), 0755) // already taken
	got := newTestReceiver(t, dl).save(dirRoot("Photos"), "a.jpg", "trip/b.jpg", `trip\c.jpg`)
	if got != "Photos (1)" {
		t.Errorf("saved at %q, want Photos (1)", got)
	}
	for _, f := range []string{"a.jpg", "trip/b.jpg", "trip/c.jpg"} {
		if _, err := os.Stat(filepath.Join(dl, got, filepath.FromSlash(f))); err != nil {
			t.Error(err)
		}
	}
}

// A name of the longest allowed length must still fit with a suffix.
func TestLongestNameCanBeStagedAndNumbered(t *testing.T) {
	dl := t.TempDir()
	name := strings.Repeat("a", maxNameBytes-4) + ".txt"
	for range 2 {
		if got := newTestReceiver(t, dl).save(fileRoot(name), name); len(got) > maxNameBytes || !strings.HasSuffix(got, ".txt") {
			t.Errorf("saved with a name of %d bytes", len(got))
		}
	}
	if got := listDir(t, dl); len(got) != 2 {
		t.Errorf("%d files, want 2", len(got))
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
		root, err := newTestReceiver(t, dl).create(h.root, h.path)
		if err == nil {
			t.Errorf("root %q path %q: accepted at %q", h.root.Name, h.path, root.stage)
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
