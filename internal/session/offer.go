package session

import (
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
		root.Type = pb.RootEntryType_ROOT_ENTRY_TYPE_FILE
		add(root.Name, info)
		return root, nil
	}

	root.Type = pb.RootEntryType_ROOT_ENTRY_TYPE_DIRECTORY
	err = filepath.Walk(path, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, err := filepath.Rel(path, p)
		if err != nil {
			return err
		}
		add(rel, info)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return root, nil
}
