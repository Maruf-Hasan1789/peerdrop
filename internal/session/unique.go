package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// maxNameAttempts bounds how many "name (n)" variants are tried.
const maxNameAttempts = 1000

// multiExts are extensions kept together when numbering a duplicate name,
// so "a.tar.gz" becomes "a (1).tar.gz" rather than "a.tar (1).gz".
var multiExts = []string{".tar.gz", ".tar.bz2", ".tar.xz", ".tar.zst"}

// splitExt splits name into stem and extension for numbering duplicates.
// Dotfiles such as ".env" are treated as having no extension.
func splitExt(name string) (string, string) {
	lower := strings.ToLower(name)
	for _, ext := range multiExts {
		if strings.HasSuffix(lower, ext) && len(name) > len(ext) {
			return name[:len(name)-len(ext)], name[len(name)-len(ext):]
		}
	}
	ext := filepath.Ext(name)
	if ext == name {
		return name, ""
	}
	return name[:len(name)-len(ext)], ext
}

// numberedName returns name for n == 0, otherwise "stem (n).ext".
func numberedName(name string, n int) string {
	if n == 0 {
		return name
	}
	stem, ext := splitExt(name)
	return fmt.Sprintf("%s (%d)%s", stem, n, ext)
}

// createUniqueFile creates a new file named name inside dir, or the first
// free "name (n)" variant. It never opens an existing file or follows a
// symlink, because the create is exclusive.
func createUniqueFile(dir, name string) (*os.File, string, error) {
	for n := 0; n < maxNameAttempts; n++ {
		path, err := SafeJoin(dir, numberedName(name, n))
		if err != nil {
			return nil, "", err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0644)
		if err == nil {
			return f, path, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, "", err
		}
	}
	return nil, "", fmt.Errorf("no free name for %q in %q", name, dir)
}

// createUniqueDir creates a new directory named name inside dir, or the
// first free "name (n)" variant, and returns its path.
func createUniqueDir(dir, name string) (string, error) {
	for n := 0; n < maxNameAttempts; n++ {
		path, err := SafeJoin(dir, numberedName(name, n))
		if err != nil {
			return "", err
		}
		err = os.Mkdir(path, 0755)
		if err == nil {
			return path, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("no free name for folder %q in %q", name, dir)
}
