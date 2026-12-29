// Package opener opens received files, and shows them in the file manager.
package opener

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// ErrUnsafe is returned for files that could run something when opened.
var ErrUnsafe = errors.New("this type of file is not opened directly")

// safeTypes are the only files that are opened. Anything else could be a
// program or a script on some system, and received files carry no mark that
// would make the system warn about them.
var safeTypes = types(`
	txt md log csv
	pdf docx xlsx pptx odt ods odp epub
	jpg jpeg png gif webp bmp tif tiff heic heif avif
	mp3 m4a aac wav flac ogg opus
	mp4 m4v mov mkv webm avi mpg mpeg`)

func types(list string) map[string]bool {
	m := make(map[string]bool)
	for _, t := range strings.Fields(list) {
		m["."+t] = true
	}
	return m
}

// CanOpen reports whether Open accepts path, going by its name and whether it
// is a folder. Folders with an extension are left out, because on macOS they
// can be programs.
func CanOpen(path string, isDir bool) bool {
	ext := strings.ToLower(filepath.Ext(path))
	if isDir {
		return ext == ""
	}
	return safeTypes[ext]
}

// Open opens a file with its usual program, or a folder in the file manager.
func Open(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() && !info.Mode().IsRegular() || !CanOpen(path, info.IsDir()) {
		return ErrUnsafe
	}
	return open(path)
}

// Show opens the folder that contains path, with path selected if the file
// manager can do that.
func Show(path string) error {
	if _, err := os.Lstat(path); err != nil {
		return err
	}
	return show(path)
}
