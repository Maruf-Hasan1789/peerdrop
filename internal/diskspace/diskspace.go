// Package diskspace tells how much room there is for new files.
package diskspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Free returns how many bytes this user can still write in dir. If dir does
// not exist yet, it looks at the folder it would be created in.
func Free(dir string) (int64, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return 0, err
	}
	for {
		_, err := os.Stat(dir)
		if err == nil {
			return free(dir)
		}
		parent := filepath.Dir(dir)
		if !errors.Is(err, fs.ErrNotExist) || parent == dir {
			return 0, err
		}
		dir = parent
	}
}
