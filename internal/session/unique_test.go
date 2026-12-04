package session

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNumberedName(t *testing.T) {
	tests := []struct {
		name string
		n    int
		want string
	}{
		{"report.pdf", 0, "report.pdf"},
		{"report.pdf", 1, "report (1).pdf"},
		{"archive.tar.gz", 2, "archive (2).tar.gz"},
		{"Photos", 1, "Photos (1)"},
		{".env", 1, ".env (1)"},
		{"a.b.c", 1, "a.b (1).c"},
	}
	for _, tt := range tests {
		if got := numberedName(tt.name, tt.n); got != tt.want {
			t.Errorf("numberedName(%q, %d) = %q, want %q", tt.name, tt.n, got, tt.want)
		}
	}
}

func TestCreateUniqueFileKeepsExisting(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "report.pdf")
	if err := os.WriteFile(existing, []byte("mine"), 0644); err != nil {
		t.Fatal(err)
	}

	for i, want := range []string{"report (1).pdf", "report (2).pdf"} {
		f, path, err := createUniqueFile(dir, "report.pdf")
		if err != nil {
			t.Fatalf("attempt %d: %v", i, err)
		}
		f.Close()
		if filepath.Base(path) != want {
			t.Errorf("attempt %d: got %q, want %q", i, filepath.Base(path), want)
		}
	}

	data, err := os.ReadFile(existing)
	if err != nil || string(data) != "mine" {
		t.Errorf("existing file changed: %q, %v", data, err)
	}
}

func TestCreateUniqueFileRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "target.txt")
	if err := os.Symlink(outside, filepath.Join(dir, "link.txt")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	f, path, err := createUniqueFile(dir, "link.txt")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if filepath.Base(path) != "link (1).txt" {
		t.Errorf("wrote through symlink name: %q", path)
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Errorf("symlink target was created")
	}
}

func TestCreateUniqueDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "Photos"), 0755); err != nil {
		t.Fatal(err)
	}
	// A file with the folder's name must not block the folder either.
	if err := os.WriteFile(filepath.Join(dir, "Photos (1)"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	path, err := createUniqueDir(dir, "Photos")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "Photos (2)" {
		t.Errorf("got %q, want Photos (2)", filepath.Base(path))
	}
}
