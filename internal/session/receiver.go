package session

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
)

// receiver saves what the peer sends, but only roots the user accepted.
//
// A root is received under a temporary name, checked against the hashes from
// the sender, and only then given its real name. The peer is told the
// outcome of each root; one that fails does not affect the others.
//
// work is held while handling a message or cancelling, and guards the state
// of each root and file. mu guards the maps and each root's allowed flag, for
// answers from other goroutines; it is never held while calling Events.
type receiver struct {
	session      *PeerSession
	downloadPath string
	partials     *Partials // may be nil: then nothing can be resumed

	work   sync.Mutex
	mu     sync.Mutex
	roots  map[string]*incomingRoot // by root ID
	offers map[string][]string      // transfer ID -> root IDs, nil once answered
}

// incomingRoot is an offered file or folder. Finished ones stay registered,
// so their IDs cannot be offered again.
type incomingRoot struct {
	item    Item
	entry   *pb.RootEntry
	files   map[string]*incomingFile // by file ID
	allowed bool                     // the user accepted it

	stage    string // temporary file or folder, once there is one
	missing  int    // files not verified yet
	received int64
	started  bool
	reported time.Time // when progress was last reported
	saved    bool
	failed   bool

	// created lists every file and folder made for this root, in order, so
	// a failed transfer removes exactly those.
	created []string

	// unflushed lists verified files that may not be on the disk yet.
	unflushed      []string
	unflushedBytes int64
}

type incomingFile struct {
	meta *pb.FileMeta

	path string   // empty until the file exists
	file *os.File // nil until the first data, also after resuming
	hash hash.Hash
	next int64 // offset of the next chunk
	done bool
}

func newReceiver(s *PeerSession) *receiver {
	return &receiver{session: s, roots: make(map[string]*incomingRoot), offers: make(map[string][]string)}
}

func newIncomingRoot(transferId string, r *pb.RootEntry) *incomingRoot {
	root := &incomingRoot{
		item:    itemOf(transferId, r),
		entry:   r,
		files:   make(map[string]*incomingFile, len(r.GetFiles())),
		missing: len(r.GetFiles()),
	}
	for _, meta := range r.GetFiles() {
		root.files[meta.GetId()] = &incomingFile{meta: meta}
	}
	return root
}

// handleOffer registers an offer and asks the user about it.
func (rcv *receiver) handleOffer(msg *pb.Message) {
	s := rcv.session
	offer, transferId := msg.GetHandshake(), msg.GetId()
	if err := validateHandshake(offer); err != nil {
		s.fail(err)
		return
	}
	if transferId == "" {
		s.fail(protocolErrorf("handshake without a transfer id"))
		return
	}
	if err := rcv.register(transferId, offer); err != nil {
		s.fail(err)
		return
	}
	s.events.FilesOffered(s, transferId, offer.GetRoots(), offer.GetTotalSize())
}

func (rcv *receiver) register(transferId string, offer *pb.Handshake) error {
	rcv.mu.Lock()
	defer rcv.mu.Unlock()

	// The user answers per transfer ID and acceptance is per root ID. The
	// sender picks both, so reusing either would skip the user.
	if _, known := rcv.offers[transferId]; known {
		return protocolErrorf("offer reuses transfer id %q", transferId)
	}
	for _, r := range offer.GetRoots() {
		if _, known := rcv.roots[r.GetId()]; known {
			return protocolErrorf("offer reuses root id %q", r.GetId())
		}
	}
	for _, r := range offer.GetRoots() {
		rcv.roots[r.GetId()] = newIncomingRoot(transferId, r)
		rcv.offers[transferId] = append(rcv.offers[transferId], r.GetId())
	}
	return nil
}

// allow accepts roots of an unanswered offer. IDs that are not part of that
// offer are ignored.
func (rcv *receiver) allow(transferId string, accepted []string) {
	rcv.mu.Lock()
	defer rcv.mu.Unlock()
	for _, id := range rcv.offers[transferId] {
		if root := rcv.roots[id]; root != nil && slices.Contains(accepted, id) {
			root.allowed = true
		}
	}
	if _, known := rcv.offers[transferId]; known {
		rcv.offers[transferId] = nil
	}
}

// find returns an accepted root offered in this transfer.
func (rcv *receiver) find(transferId, rootId string) (*incomingRoot, error) {
	rcv.mu.Lock()
	defer rcv.mu.Unlock()
	root := rcv.roots[rootId]
	if root == nil || root.item.TransferID != transferId {
		return nil, protocolErrorf("data for %q, which was not offered", rootId)
	}
	if !root.allowed {
		return nil, protocolErrorf("data for %q before it was accepted", root.item.Name)
	}
	if root.saved {
		return nil, protocolErrorf("data for %q after it was finished", root.item.Name)
	}
	return root, nil
}

// findFile returns the unfinished file that a message is about.
func (root *incomingRoot) findFile(fileId string) (*incomingFile, error) {
	f := root.files[fileId]
	if f == nil {
		return nil, protocolErrorf("data for file %q, which was not offered", fileId)
	}
	if f.done {
		return nil, protocolErrorf("data for %q after its end", f.meta.GetPath())
	}
	return f, nil
}

// handleChunk checks a chunk against the offer and writes it.
func (rcv *receiver) handleChunk(msg *pb.Message, payload []byte) {
	rcv.work.Lock()
	defer rcv.work.Unlock()
	chunk := msg.GetChunk()
	root, err := rcv.find(msg.GetId(), chunk.GetRootId())
	if err != nil {
		rcv.session.fail(err)
		return
	}
	if root.failed {
		return // sent before the peer heard that it failed
	}
	f, err := root.findFile(chunk.GetFileId())
	if err == nil {
		err = f.validateChunk(chunk, len(payload))
	}
	if err != nil {
		rcv.session.fail(err)
		return
	}
	if err := rcv.write(root, f, payload); err != nil {
		rcv.failRoot(root, err, true)
	}
}

func (rcv *receiver) write(root *incomingRoot, f *incomingFile, data []byte) error {
	if err := rcv.open(root, f); err != nil {
		return err
	}
	if _, err := f.file.Write(data); err != nil {
		return diskError(err)
	}
	f.hash.Write(data)
	f.next += int64(len(data))
	root.received += int64(len(data))
	if time.Since(root.reported) >= progressInterval {
		root.reported = time.Now()
		s := rcv.session
		s.events.ReceiveProgress(s, root.item, root.received, root.entry.GetSize())
	}
	return nil
}

// open creates the temporary file for f, or opens it again when resuming.
func (rcv *receiver) open(root *incomingRoot, f *incomingFile) error {
	rcv.start(root)
	if f.file != nil {
		return nil
	}
	if f.path != "" {
		file, err := os.OpenFile(f.path, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			return diskError(err)
		}
		f.file = file
		return nil
	}
	file, err := rcv.createFile(root, f.meta)
	if err != nil {
		return diskError(err)
	}
	f.file, f.path, f.hash = file, file.Name(), sha256.New()
	return nil
}

func (rcv *receiver) start(root *incomingRoot) {
	if root.started {
		return
	}
	root.started = true
	root.reported = time.Now()
	s := rcv.session
	s.events.ReceiveStarted(s, root.item, root.entry.GetSize())
	if root.received > 0 {
		s.events.ReceiveProgress(s, root.item, root.received, root.entry.GetSize())
	}
}

// handleDone verifies a complete file, and saves the root after its last one.
func (rcv *receiver) handleDone(msg *pb.Message) {
	rcv.work.Lock()
	defer rcv.work.Unlock()
	done := msg.GetDone()
	root, err := rcv.find(msg.GetId(), done.GetRootId())
	if err != nil {
		rcv.session.fail(err)
		return
	}
	if root.failed {
		return
	}
	if len(root.files) == 0 && done.GetFileId() == "" {
		rcv.start(root)
		if err := rcv.stageFolder(root); err != nil {
			rcv.failRoot(root, diskError(err), true)
			return
		}
	} else {
		f, err := root.findFile(done.GetFileId())
		if err == nil && f.next != f.meta.GetSize() {
			err = protocolErrorf("%q ended at %d of %d bytes", f.meta.GetPath(), f.next, f.meta.GetSize())
		}
		if err != nil {
			rcv.session.fail(err)
			return
		}
		if err := rcv.verify(root, f, done.GetSha256()); err != nil {
			rcv.failRoot(root, err, true)
			return
		}
	}
	if root.missing == 0 {
		rcv.save(root)
	}
}

// verify compares the hash of a complete file, and flushes now and then.
func (rcv *receiver) verify(root *incomingRoot, f *incomingFile, sum []byte) error {
	if err := rcv.open(root, f); err != nil { // an empty file has no chunks
		return err
	}
	f.done = true
	if err := f.file.Close(); err != nil {
		return diskError(err)
	}
	if !bytes.Equal(f.hash.Sum(nil), sum) {
		return fmt.Errorf("%q: %w", f.meta.GetPath(), ErrDamaged)
	}
	root.missing--
	root.unflushed = append(root.unflushed, f.path)
	root.unflushedBytes += f.meta.GetSize()
	if root.unflushedBytes >= maxUnflushedBytes || len(root.unflushed) >= maxUnflushedFiles {
		return diskError(root.flush())
	}
	return nil
}

// save gives a complete root its real name and tells the peer. Everything is
// on the disk before that, since the peer then counts it as sent.
func (rcv *receiver) save(root *incomingRoot) {
	if err := root.flush(); err != nil {
		rcv.failRoot(root, diskError(err), true)
		return
	}
	path, err := rcv.publish(root)
	if err != nil {
		rcv.failRoot(root, diskError(err), true)
		return
	}
	root.saved = true
	root.item.Path = path
	root.created = nil // from now on it belongs to the user
	slog.Debug("saved", "path", path)
	s := rcv.session
	s.sendResult(root.item, pb.RootStatus_ROOT_STATUS_SAVED)
	s.events.ReceiveCompleted(s, root.item)
}

// failRoot gives up on a root and removes what was received of it. tell says
// whether the peer needs to know.
func (rcv *receiver) failRoot(root *incomingRoot, err error, tell bool) {
	root.failed = true
	root.discard()
	s := rcv.session
	if tell {
		s.sendResult(root.item, errorStatus(err))
	}
	s.events.ReceiveFailed(s, root.item, err)
}

// handleResult is the sender reporting that it cannot finish a root.
func (rcv *receiver) handleResult(msg *pb.Message) {
	rcv.work.Lock()
	defer rcv.work.Unlock()
	result := msg.GetResult()
	root, err := rcv.find(msg.GetId(), result.GetRootId())
	if err != nil || root.failed || result.GetStatus() == pb.RootStatus_ROOT_STATUS_SAVED {
		slog.Debug("ignoring result", "rootId", result.GetRootId(), "status", result.GetStatus())
		return
	}
	rcv.failRoot(root, statusError(result.GetStatus()), false)
}

// connectionLost fails every accepted root that is not finished. It runs on
// the read loop, once no more messages are handled.
func (rcv *receiver) connectionLost() {
	rcv.work.Lock()
	defer rcv.work.Unlock()
	rcv.mu.Lock()
	var open []*incomingRoot
	for _, root := range rcv.roots {
		if root.allowed && !root.saved && !root.failed {
			open = append(open, root)
		}
	}
	rcv.mu.Unlock()
	for _, root := range open {
		if rcv.partials != nil && root.received > 0 {
			rcv.partials.keep(partialKey(rcv.session.peer.ID, root.entry), root.suspend())
		}
		rcv.failRoot(root, ErrConnectionLost, false)
	}
}

// cancel stops receiving a root because the user asked to. It reports false
// if the root is not being received.
func (rcv *receiver) cancel(rootId string) bool {
	rcv.work.Lock()
	defer rcv.work.Unlock()
	rcv.mu.Lock()
	root := rcv.roots[rootId]
	active := root != nil && root.allowed && !root.saved && !root.failed
	rcv.mu.Unlock()
	if active {
		rcv.failRoot(root, ErrCancelled, true)
	}
	return active
}

// resume continues accepted roots from what was kept of them, and returns
// where the sender should continue. Call it before answering the offer.
func (rcv *receiver) resume(rootIds []string) []*pb.FileProgress {
	if rcv.partials == nil {
		return nil
	}
	rcv.work.Lock()
	defer rcv.work.Unlock()
	var points []*pb.FileProgress
	for _, id := range rootIds {
		rcv.mu.Lock()
		root := rcv.roots[id]
		rcv.mu.Unlock()
		if root == nil || !root.allowed {
			continue
		}
		kept := rcv.partials.take(partialKey(rcv.session.peer.ID, root.entry))
		if kept == nil {
			continue
		}
		if !root.adopt(kept) {
			slog.Info("cannot resume, starting again", "name", root.item.Name)
			kept.discard()
			continue
		}
		slog.Info("resuming", "name", root.item.Name, "received", root.received)
		points = append(points, root.resumePoints()...)
	}
	return points
}

// createFile creates the temporary file for one file of a root. For a
// single-file root that is the root's stage; the files of a folder are
// created inside its stage, under their own names.
func (rcv *receiver) createFile(root *incomingRoot, meta *pb.FileMeta) (*os.File, error) {
	if root.entry.GetType() != pb.RootEntryType_ROOT_ENTRY_TYPE_DIRECTORY {
		name, err := SanitizeRootName(root.entry.GetName())
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(rcv.downloadPath, 0755); err != nil {
			return nil, err
		}
		f, path, err := createUniqueFile(rcv.downloadPath, stageName(name))
		if err != nil {
			return nil, err
		}
		root.stage = path
		root.created = append(root.created, path)
		return f, nil
	}

	rel, err := SanitizeRelPath(meta.GetPath())
	if err != nil {
		return nil, err
	}
	if err := rcv.stageFolder(root); err != nil {
		return nil, err
	}
	full, err := SafeJoin(root.stage, rel)
	if err != nil {
		return nil, err
	}
	dirs, err := mkdirAllTracked(root.stage, filepath.Dir(full))
	root.created = append(root.created, dirs...)
	if err != nil {
		return nil, err
	}
	f, path, err := createUniqueFile(filepath.Dir(full), filepath.Base(full))
	if err != nil {
		return nil, err
	}
	root.created = append(root.created, path)
	return f, nil
}

// stageFolder creates the temporary folder of a folder root, with the empty
// folders in it.
func (rcv *receiver) stageFolder(root *incomingRoot) error {
	if root.stage != "" {
		return nil
	}
	name, err := SanitizeRootName(root.entry.GetName())
	if err != nil {
		return err
	}
	if err := os.MkdirAll(rcv.downloadPath, 0755); err != nil {
		return err
	}
	path, err := createUniqueDir(rcv.downloadPath, stageName(name))
	if err != nil {
		return err
	}
	root.stage = path
	root.created = append(root.created, path)
	for _, folder := range root.entry.GetEmptyFolders() {
		rel, err := SanitizeRelPath(folder)
		if err != nil {
			return err
		}
		full, err := SafeJoin(root.stage, rel)
		if err != nil {
			return err
		}
		dirs, err := mkdirAllTracked(root.stage, full)
		root.created = append(root.created, dirs...)
		if err != nil {
			return err
		}
	}
	return nil
}

// publish moves a complete stage to <name> in the same folder, or the first
// free "name (n)", and returns that path.
func (rcv *receiver) publish(root *incomingRoot) (string, error) {
	name, err := SanitizeRootName(root.entry.GetName())
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(root.stage)
	if root.entry.GetType() == pb.RootEntryType_ROOT_ENTRY_TYPE_DIRECTORY {
		return moveToUniqueDir(root.stage, dir, name)
	}
	return moveToUniqueFile(root.stage, dir, name)
}

// discard removes only the files and folders created for this root, newest
// first. Folders are removed with os.Remove, so a folder that now contains
// anything else is left alone. Nothing is ever deleted by a name supplied by
// the sender.
func (root *incomingRoot) discard() {
	if root == nil {
		return
	}
	for _, f := range root.files {
		if f.file != nil && !f.done {
			_ = f.file.Close()
		}
	}
	for i := len(root.created) - 1; i >= 0; i-- {
		if err := os.Remove(root.created[i]); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("cannot remove partial download", "path", root.created[i], "err", err)
		}
	}
	root.created = nil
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
