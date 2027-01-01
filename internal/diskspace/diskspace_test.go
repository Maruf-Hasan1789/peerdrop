package diskspace

import (
	"path/filepath"
	"testing"
)

func TestFree(t *testing.T) {
	dir := t.TempDir()
	here, err := Free(dir)
	if err != nil || here <= 0 {
		t.Fatalf("Free = %d, %v", here, err)
	}
	// A folder that does not exist yet is on the same disk.
	if later, err := Free(filepath.Join(dir, "not", "yet")); err != nil || later <= 0 {
		t.Errorf("Free of a missing folder = %d, %v", later, err)
	}
}
