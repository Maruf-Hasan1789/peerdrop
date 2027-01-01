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
	suffix := fmt.Sprintf(" (%d)%s", n, ext)
	if len(suffix) >= maxNameBytes {
		return truncateName(name, maxNameBytes-10) + fmt.Sprintf(" (%d)", n)
	}
	return truncateStem(stem, maxNameBytes-len(suffix)) + suffix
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

// stageSuffix marks files and folders that are still being received.
const stageSuffix = ".peerdrop-part"

// stageName is the temporary name for something called name, leaving room
// for a number.
func stageName(name string) string {
	return truncateStem(name, maxNameBytes-len(stageSuffix)-len(" (999)")) + stageSuffix
}

// moveToUniqueFile renames the file at from to name inside dir, or the first
// free "name (n)", never replacing anything.
func moveToUniqueFile(from, dir, name string) (string, error) {
	// Claim the name with an empty file, then replace that.
	f, path, err := createUniqueFile(dir, name)
	if err != nil {
		return "", err
	}
	_ = f.Close()
	if err := os.Rename(from, path); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// moveToUniqueDir does the same for a folder. Windows cannot rename onto an
// existing folder, so this takes the first name that does not exist. If one
// appears in between, the rename fails, or at worst replaces an empty folder.
func moveToUniqueDir(from, dir, name string) (string, error) {
	for n := 0; n < maxNameAttempts; n++ {
		path, err := SafeJoin(dir, numberedName(name, n))
		if err != nil {
			return "", err
		}
		if _, err := os.Lstat(path); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		return path, os.Rename(from, path)
	}
	return "", fmt.Errorf("no free name for folder %q in %q", name, dir)
}
