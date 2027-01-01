package session

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	"github.com/google/uuid"
)

// buildOffer describes the files and folders at paths, and returns the local
// path of each root by ID. Items that cannot be read are skipped.
func buildOffer(paths []string) ([]*pb.RootEntry, map[string]string) {
	var roots []*pb.RootEntry
	rootPaths := make(map[string]string, len(paths))
	for _, path := range paths {
		root, err := describeRoot(path)
		if err != nil {
			slog.Warn("cannot read item to send, skipping it", "path", path, "err", err)
			continue
		}
		rootPaths[root.GetId()] = path
		roots = append(roots, root)
	}
	return roots, rootPaths
}

func describeRoot(path string) (*pb.RootEntry, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}

	root := &pb.RootEntry{Id: uuid.NewString(), Name: filepath.Base(path)}
	add := func(rel string, info os.FileInfo) {
		root.Files = append(root.Files, &pb.FileMeta{
			Id:       uuid.NewString(),
			Path:     rel,
			Size:     info.Size(),
			Modified: info.ModTime().UnixMilli(),
		})
		root.Size += info.Size()
	}

	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%q is not a file or folder", path)
		}
		root.Type = pb.RootEntryType_ROOT_ENTRY_TYPE_FILE
		add(root.Name, info)
		return root, nil
	}

	root.Type = pb.RootEntryType_ROOT_ENTRY_TYPE_DIRECTORY
	// Walk does not follow links, not even for the folder itself.
	top := path
	if link, err := os.Lstat(path); err == nil && link.Mode()&os.ModeSymlink != 0 {
		if top, err = filepath.EvalSymlinks(path); err != nil {
			return nil, err
		}
	}
	var folders []string
	used := make(map[string]bool) // folders with something in them
	err = filepath.Walk(top, func(p string, info os.FileInfo, err error) error {
		if err != nil || p == top {
			return err
		}
		rel, err := filepath.Rel(top, p)
		if err != nil {
			return err
		}
		if info.IsDir() {
			folders = append(folders, rel)
			used[filepath.Dir(rel)] = true
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			// Offer the file it points to, with the size of that file.
			if info, err = os.Stat(p); err != nil {
				slog.Warn("skipping broken link", "path", p, "err", err)
				return nil
			}
		}
		if !info.Mode().IsRegular() {
			// Links to folders can go in circles; the rest has no content.
			slog.Warn("skipping something that is not a file", "path", p, "type", info.Mode().Type())
			return nil
		}
		add(rel, info)
		used[filepath.Dir(rel)] = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, f := range folders {
		if !used[f] {
			root.EmptyFolders = append(root.EmptyFolders, f)
		}
	}
	return root, nil
}
