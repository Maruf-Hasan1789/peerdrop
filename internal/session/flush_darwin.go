package session

import (
	"os"

	"golang.org/x/sys/unix"
)

// flushFile hands a file to the disk. Unlike Sync, it leaves the disk's own
// cache alone: that is slow, and syncing one more file afterwards empties it
// for all of them.
func flushFile(f *os.File) error {
	return unix.Fsync(int(f.Fd()))
}
