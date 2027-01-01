//go:build !darwin

package session

import "os"

func flushFile(f *os.File) error { return f.Sync() }
