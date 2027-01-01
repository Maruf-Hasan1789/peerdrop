package session

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestFlushFilesReportsAFileItCannotFlush(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	for i := range 40 {
		p := filepath.Join(dir, fmt.Sprint(i))
		if err := os.WriteFile(p, []byte("data"), 0644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	for _, n := range []int{0, 1, 2, 40} {
		if err := flushFiles(paths[:n]); err != nil {
			t.Errorf("%d files: %v", n, err)
		}
	}
	for _, gone := range []int{0, 20, 39} {
		withMissing := append([]string{}, paths...)
		withMissing[gone] = filepath.Join(dir, "missing")
		if err := flushFiles(withMissing); err == nil {
			t.Errorf("no error when file %d is missing", gone)
		}
	}
}

// A file that disappears before it is flushed must not be reported as saved.
func TestRootIsNotSavedIfFlushingFails(t *testing.T) {
	root := &incomingRoot{unflushed: []string{filepath.Join(t.TempDir(), "missing")}}
	if err := root.flush(); err == nil {
		t.Error("flush of a missing file succeeded")
	}
}

// Files verified before an interruption may still need flushing after it.
func TestUnflushedFilesSurviveAnInterruption(t *testing.T) {
	root := &incomingRoot{unflushed: []string{"a", "b"}, unflushedBytes: 7}
	kept := root.suspend()
	resumed := &incomingRoot{}
	kept.entry = nil
	if !resumed.adopt(kept) {
		t.Fatal("cannot resume")
	}
	if len(resumed.unflushed) != 2 || resumed.unflushedBytes != 7 {
		t.Errorf("got %v, %d bytes", resumed.unflushed, resumed.unflushedBytes)
	}
}
