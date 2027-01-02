//go:build unix

package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// writeRandom fills a new file with random bytes, which cannot be compressed.
func writeRandom(path string, size int64) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	_, err = io.CopyN(f, rand.Reader, size)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// fingerprint summarizes the names and contents of all files below dir. It
// leaves out which folder they are in, because the LocalSend CLI receives the
// files of a folder without the folder.
func fingerprint(dir string) (sum string, files int, err error) {
	all := sha256.New()
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error { // in a fixed order
		if err != nil || d.IsDir() {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return err
		}
		files++
		fmt.Fprintf(all, "%q %x\n", d.Name(), h.Sum(nil))
		return nil
	})
	return hex.EncodeToString(all.Sum(nil)), files, err
}

// empty removes everything in dir, which this program has created.
func empty(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}
