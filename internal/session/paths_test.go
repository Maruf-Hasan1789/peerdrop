package session

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestSanitizeRootName(t *testing.T) {
	tests := []struct {
		in   string
		want string // "" means an error is expected
	}{
		{"report.pdf", "report.pdf"},
		{"Résumé.pdf", "Résumé.pdf"},
		{"フォルダ", "フォルダ"},
		{"a:b.txt", "a_b.txt"},
		{`what?"<>|*.txt`, "what______.txt"},
		{"tab\tname", "tab_name"},
		{"name. ", "name"},
		{"CON", "_CON"},
		{"con.txt", "_con.txt"},
		{"Lpt9.log", "_Lpt9.log"},
		{"console.txt", "console.txt"},
		{"", ""},
		{".", ""},
		{"..", ""},
		{"...", ""},
		{" . ", ""},
		{"a/b", ""},
		{`a\b`, ""},
		{"../x", ""},
		{"/etc/passwd", ""},
		{"bad\x00name", ""},
	}
	for _, tt := range tests {
		got, err := SanitizeRootName(tt.in)
		if tt.want == "" {
			if err == nil {
				t.Errorf("SanitizeRootName(%q) = %q, want error", tt.in, got)
			} else if !errors.Is(err, ErrUnsafeName) {
				t.Errorf("SanitizeRootName(%q) error %v is not ErrUnsafeName", tt.in, err)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("SanitizeRootName(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
		}
	}
}

func TestSanitizeRootNameTruncates(t *testing.T) {
	long := strings.Repeat("é", 200) + ".jpeg" // 405 bytes
	got, err := SanitizeRootName(long)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > maxNameBytes {
		t.Errorf("len = %d, want <= %d", len(got), maxNameBytes)
	}
	if !strings.HasSuffix(got, ".jpeg") {
		t.Errorf("extension lost: %q", got)
	}
	if !strings.HasPrefix(got, "é") || strings.ContainsRune(got, '\uFFFD') {
		t.Errorf("UTF-8 split: %q", got)
	}
}

func TestSanitizeRelPath(t *testing.T) {
	j := filepath.Join
	tests := []struct {
		in   string
		want string // "" means an error is expected
	}{
		{"a.txt", "a.txt"},
		{"sub/a.txt", j("sub", "a.txt")},
		{`sub\deep\a.txt`, j("sub", "deep", "a.txt")},
		{"./sub//a.txt", j("sub", "a.txt")},
		{"フォルダ/写真.jpg", j("フォルダ", "写真.jpg")},
		{"sub/con.txt", j("sub", "_con.txt")},
		{"", ""},
		{".", ""},
		{"./", ""},
		{"..", ""},
		{"../x", ""},
		{"a/../../b", ""},
		{"a/../b", ""},
		{`a\..\b`, ""},
		{"/etc/passwd", ""},
		{`\\server\share\x`, ""},
		{`C:\Windows\x`, ""},
		{"c:x", ""},
		{"a/\x00/b", ""},
	}
	for _, tt := range tests {
		got, err := SanitizeRelPath(tt.in)
		if tt.want == "" {
			if err == nil {
				t.Errorf("SanitizeRelPath(%q) = %q, want error", tt.in, got)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("SanitizeRelPath(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
		}
	}
}

func TestSafeJoin(t *testing.T) {
	base := t.TempDir()
	ok := []string{"a.txt", filepath.Join("sub", "a.txt")}
	for _, rel := range ok {
		got, err := SafeJoin(base, rel)
		if err != nil || got != filepath.Join(base, rel) {
			t.Errorf("SafeJoin(%q) = %q, %v", rel, got, err)
		}
	}
	bad := []string{"", ".", "..", filepath.Join("..", "x"), filepath.Join("a", "..", "..", "x")}
	for _, rel := range bad {
		if got, err := SafeJoin(base, rel); err == nil {
			t.Errorf("SafeJoin(%q) = %q, want error", rel, got)
		}
	}
}
