package session

import (
	"errors"
	"os"
	"sync"
)

// Received files are flushed to disk in groups, because waiting for the disk
// after each one makes folders of small files very slow. These limits keep
// one flush short: no messages are handled during it.
const (
	maxUnflushedBytes = 64 << 20
	maxUnflushedFiles = 2000
	flushWorkers      = 16
)

// flush makes sure that every verified file of a root is really on the disk.
func (root *incomingRoot) flush() error {
	paths := root.unflushed
	root.unflushed, root.unflushedBytes = nil, 0
	return flushFiles(paths)
}

// flushFiles flushes several files at once, which lets the system combine
// the work.
func flushFiles(paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	// The last one goes last, as it may also flush the disk's own cache.
	last := paths[len(paths)-1]
	next := make(chan string)
	errs := make([]error, min(flushWorkers, len(paths)-1))
	var workers sync.WaitGroup
	for i := range errs {
		workers.Go(func() {
			for path := range next {
				errs[i] = errors.Join(errs[i], withFile(path, flushFile))
			}
		})
	}
	for _, path := range paths[:len(paths)-1] {
		next <- path
	}
	close(next)
	workers.Wait()
	return errors.Join(errors.Join(errs...), withFile(last, (*os.File).Sync))
}

func withFile(path string, do func(*os.File) error) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0) // Windows only flushes writable files
	if err != nil {
		return err
	}
	return errors.Join(do(f), f.Close())
}
