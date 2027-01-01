package session

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// ErrUnsafeName is returned when a name or path received from a peer cannot
// be made safe to write under the download directory.
var ErrUnsafeName = errors.New("unsafe file name")

// maxNameBytes is the longest single path component most file systems accept.
const maxNameBytes = 255

// windowsReserved are device names Windows refuses as file names, with or
// without an extension (e.g. "CON", "con.txt").
var windowsReserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// SanitizeRootName validates the top-level name of an incoming file or
// folder. It must be a single path component; characters that are invalid on
// some platforms are replaced so a name from one OS still saves on another.
func SanitizeRootName(name string) (string, error) {
	if strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("%w: %q contains a path separator", ErrUnsafeName, name)
	}
	return sanitizeComponent(name)
}

// SanitizeRelPath validates a path inside an incoming folder. Both "/" and
// "\" are treated as separators. Absolute paths, drive letters, UNC paths and
// ".." components are rejected; "." and empty components are dropped.
// The result uses the local OS separator.
func SanitizeRelPath(p string) (string, error) {
	if p == "" {
		return "", fmt.Errorf("%w: empty path", ErrUnsafeName)
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return "", fmt.Errorf("%w: %q is absolute", ErrUnsafeName, p)
	}
	if hasDriveLetter(p) {
		return "", fmt.Errorf("%w: %q has a drive letter", ErrUnsafeName, p)
	}

	parts := strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' })
	clean := make([]string, 0, len(parts))
	for _, part := range parts {
		switch part {
		case ".":
			continue
		case "..":
			return "", fmt.Errorf("%w: %q leaves its folder", ErrUnsafeName, p)
		}
		c, err := sanitizeComponent(part)
		if err != nil {
			return "", err
		}
		clean = append(clean, c)
	}
	if len(clean) == 0 {
		return "", fmt.Errorf("%w: %q has no file name", ErrUnsafeName, p)
	}
	return filepath.Join(clean...), nil
}

// SafeJoin joins base and rel and verifies the result stays strictly inside
// base. rel should already have been through SanitizeRootName or
// SanitizeRelPath; this is the final containment check.
func SafeJoin(base, rel string) (string, error) {
	base = filepath.Clean(base)
	full := filepath.Join(base, rel)
	r, err := filepath.Rel(base, full)
	if err != nil || r == "." || r == ".." || filepath.IsAbs(r) ||
		strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q is outside %q", ErrUnsafeName, rel, base)
	}
	return full, nil
}

func sanitizeComponent(name string) (string, error) {
	if strings.IndexByte(name, 0) >= 0 {
		return "", fmt.Errorf("%w: %q contains a NUL byte", ErrUnsafeName, name)
	}
	if !utf8.ValidString(name) {
		name = strings.ToValidUTF8(name, "_")
	}
	if name == "" || name == "." || name == ".." {
		return "", fmt.Errorf("%w: %q", ErrUnsafeName, name)
	}

	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`<>:"|?*`, r) {
			b.WriteRune('_')
		} else {
			b.WriteRune(r)
		}
	}
	out := strings.TrimRight(b.String(), ". ")
	if out == "" {
		return "", fmt.Errorf("%w: %q is empty after cleaning", ErrUnsafeName, name)
	}

	stem := out
	if i := strings.IndexByte(out, '.'); i >= 0 {
		stem = out[:i]
	}
	if windowsReserved[strings.ToUpper(strings.TrimRight(stem, " "))] {
		out = "_" + out
	}

	return truncateName(out, maxNameBytes), nil
}

// truncateName shortens name to at most max bytes, keeping a short extension
// and never splitting a UTF-8 character.
func truncateName(name string, max int) string {
	if len(name) <= max {
		return name
	}
	ext := filepath.Ext(name)
	if len(ext) > 32 {
		ext = ""
	}
	return truncateStem(name[:len(name)-len(ext)], max-len(ext)) + ext
}

// truncateStem shortens s to at most max bytes without splitting a UTF-8
// character.
func truncateStem(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return strings.TrimRight(s[:max], ". ")
}

func hasDriveLetter(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	c := p[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
