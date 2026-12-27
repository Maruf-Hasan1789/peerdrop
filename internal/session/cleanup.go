package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/labstack/gommon/log"
)

// trackCreated records paths this session created for an incoming root, in
// creation order, so a failed transfer can remove exactly those and nothing
// else.
func (p *PeerSession) trackCreated(rootId string, paths ...string) {
	p.createdMu.Lock()
	defer p.createdMu.Unlock()
	p.created[rootId] = append(p.created[rootId], paths...)
}

// forgetCreated drops the record for a root that finished successfully, so
// its files are never removed later.
func (p *PeerSession) forgetCreated(rootId string) {
	p.createdMu.Lock()
	defer p.createdMu.Unlock()
	delete(p.created, rootId)
}

// DiscardIncomingRoot abandons an incoming root: it closes its open files
// and removes only the files and folders this session created for it, newest
// first. Folders are removed with os.Remove, so a folder that now contains
// anything else is left alone. Nothing is ever deleted by a name supplied by
// the sender.
func (p *PeerSession) DiscardIncomingRoot(rootId string) {
	p.incomingMu.Lock()
	for key, f := range p.incoming {
		if f.rootId != rootId {
			continue
		}
		if f.file != nil {
			_ = f.file.Close()
		}
		delete(p.incoming, key)
	}
	p.incomingMu.Unlock()

	p.createdMu.Lock()
	paths := p.created[rootId]
	delete(p.created, rootId)
	p.createdMu.Unlock()

	for i := len(paths) - 1; i >= 0; i-- {
		err := os.Remove(paths[i])
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("Could not remove partial download %v: %v\n", paths[i], err)
		}
	}
}

// mkdirAllTracked creates dir and any missing parents below base, returning
// the directories it created, outermost first. dir must be inside base.
func mkdirAllTracked(base, dir string) ([]string, error) {
	rel, err := filepath.Rel(base, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("%w: %q is outside %q", ErrUnsafeName, dir, base)
	}
	if rel == "." {
		return nil, nil
	}

	var created []string
	cur := base
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		err := os.Mkdir(cur, 0755)
		if err == nil {
			created = append(created, cur)
			continue
		}
		if !errors.Is(err, os.ErrExist) {
			return created, err
		}
		if info, statErr := os.Lstat(cur); statErr != nil || !info.IsDir() {
			return created, fmt.Errorf("%q exists and is not a folder", cur)
		}
	}
	return created, nil
}
