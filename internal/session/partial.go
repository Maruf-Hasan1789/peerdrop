package session

import (
	"crypto/sha256"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
)

// keepFor is how long an interrupted download is kept for resuming.
const keepFor = time.Hour

// Partials keeps interrupted downloads, so that sending the same item again
// continues where it stopped. The app shares one between all sessions, since
// resuming happens on a new connection. It does not outlive the app.
type Partials struct {
	keepFor time.Duration

	mu   sync.Mutex
	kept map[string]*partial
}

type partial struct {
	root   *incomingRoot
	expiry *time.Timer
}

func NewPartials() *Partials {
	return &Partials{keepFor: keepFor, kept: make(map[string]*partial)}
}

// partialKey identifies an item by who sends it and exactly what is in it.
// A file that changed since has another size or time, and starts again.
func partialKey(peerId string, r *pb.RootEntry) string {
	h := sha256.New()
	fmt.Fprintf(h, "%q %d %q\n", peerId, r.GetType(), r.GetName())
	for _, f := range r.GetFiles() {
		fmt.Fprintf(h, "%q %d %d\n", f.GetPath(), f.GetSize(), f.GetModified())
	}
	for _, f := range r.GetEmptyFolders() {
		fmt.Fprintf(h, "%q\n", f)
	}
	return string(h.Sum(nil))
}

func (p *Partials) keep(key string, root *incomingRoot) {
	p.take(key).discard() // an older one of the same item
	p.mu.Lock()
	defer p.mu.Unlock()
	p.kept[key] = &partial{root: root, expiry: time.AfterFunc(p.keepFor, func() {
		p.mu.Lock()
		expired := p.kept[key] != nil && p.kept[key].root == root
		if expired {
			delete(p.kept, key)
		}
		p.mu.Unlock()
		if expired {
			root.discard()
		}
	})}
}

// take removes and returns what is kept, or nil.
func (p *Partials) take(key string) *incomingRoot {
	p.mu.Lock()
	defer p.mu.Unlock()
	k := p.kept[key]
	if k == nil {
		return nil
	}
	k.expiry.Stop()
	delete(p.kept, key)
	return k.root
}

func (p *Partials) received(key string) int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if k := p.kept[key]; k != nil {
		return k.root.received
	}
	return 0
}

// Clear removes every kept download. Call it when the app exits.
func (p *Partials) Clear() {
	p.mu.Lock()
	kept := p.kept
	p.kept = make(map[string]*partial)
	p.mu.Unlock()
	for _, k := range kept {
		k.expiry.Stop()
		k.root.discard()
	}
}

// suspend moves what has been received out of root, with its files closed.
func (root *incomingRoot) suspend() *incomingRoot {
	kept := &incomingRoot{
		item: root.item, entry: root.entry, files: root.files,
		stage: root.stage, missing: root.missing, received: root.received, created: root.created,
		unflushed: root.unflushed, unflushedBytes: root.unflushedBytes,
	}
	for _, f := range kept.files {
		if f.file != nil && !f.done {
			_ = f.file.Close()
			f.file = nil
		}
	}
	root.files, root.created, root.stage = nil, nil, ""
	return kept
}

// adopt continues root from what was kept of the same item. It reports false
// if the files on disk are no longer as they were left.
func (root *incomingRoot) adopt(kept *incomingRoot) bool {
	files := make(map[string]*incomingFile, len(root.files))
	for i, meta := range root.entry.GetFiles() {
		f := kept.files[kept.entry.GetFiles()[i].GetId()]
		if f.path != "" {
			info, err := os.Lstat(f.path)
			if err != nil || !info.Mode().IsRegular() || info.Size() != f.next {
				return false
			}
		}
		files[meta.GetId()] = f
	}
	for _, meta := range root.entry.GetFiles() {
		files[meta.GetId()].meta = meta // it has a new ID
	}
	root.files, root.stage, root.missing = files, kept.stage, kept.missing
	root.received, root.created = kept.received, kept.created
	root.unflushed, root.unflushedBytes = kept.unflushed, kept.unflushedBytes
	return true
}

// resumePoints tells the sender what is already here.
func (root *incomingRoot) resumePoints() []*pb.FileProgress {
	var out []*pb.FileProgress
	for _, meta := range root.entry.GetFiles() {
		if f := root.files[meta.GetId()]; f.done || f.next > 0 {
			out = append(out, &pb.FileProgress{FileId: meta.GetId(), Offset: f.next, Complete: f.done})
		}
	}
	return out
}
