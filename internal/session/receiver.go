package session

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
)

// receiver saves what the peer sends, but only roots the user accepted.
//
// Messages are handled one at a time on the session's read loop, which owns
// the state of each root and file. mu guards what other goroutines touch
// too: the maps, and each root's allowed flag and list of created paths. It
// is never held while calling Events.
type receiver struct {
	session      *PeerSession
	downloadPath string

	mu     sync.Mutex
	roots  map[string]*incomingRoot // by root ID
	offers map[string][]string      // transfer ID -> root IDs, nil once answered
}

// incomingRoot is an offered file or folder.
type incomingRoot struct {
	item    Item
	entry   *pb.RootEntry
	files   map[string]*incomingFile // by file ID
	allowed bool                     // the user accepted it

	dir      string // where a folder root is being saved
	started  bool
	received int64
	reported time.Time // when progress was last reported

	// created lists every file and folder made for this root, in order, so
	// a failed transfer removes exactly those.
	created []string
}

type incomingFile struct {
	meta        *pb.FileMeta
	chunkSize   int
	totalChunks int64

	file     *os.File
	path     string
	seen     map[int32]bool // chunks already written
	finished bool
}

func newReceiver(s *PeerSession) *receiver {
	return &receiver{session: s, roots: make(map[string]*incomingRoot), offers: make(map[string][]string)}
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
	chunkSize := int64(offer.GetChunkSize())
	for _, r := range offer.GetRoots() {
		root := &incomingRoot{
			item:  itemOf(transferId, r),
			entry: r,
			files: make(map[string]*incomingFile, len(r.GetFiles())),
		}
		for _, meta := range r.GetFiles() {
			root.files[meta.GetId()] = &incomingFile{
				meta:        meta,
				chunkSize:   int(chunkSize),
				totalChunks: (meta.GetSize() + chunkSize - 1) / chunkSize,
				seen:        make(map[int32]bool),
			}
		}
		rcv.roots[r.GetId()] = root
		rcv.offers[transferId] = append(rcv.offers[transferId], r.GetId())
	}
	return nil
}

// allow accepts roots of an unanswered offer. IDs that are not part of that
// offer are ignored.
func (rcv *receiver) allow(transferId string, all bool, rootIds []string) {
	rcv.mu.Lock()
	defer rcv.mu.Unlock()
	accepted := make(map[string]bool, len(rootIds))
	for _, id := range rootIds {
		accepted[id] = true
	}
	for _, id := range rcv.offers[transferId] {
		if root := rcv.roots[id]; root != nil && (all || accepted[id]) {
			root.allowed = true
		}
	}
	if _, known := rcv.offers[transferId]; known {
		rcv.offers[transferId] = nil
	}
}

// find returns the root and file a chunk belongs to, if it was offered in
// that transfer and accepted.
func (rcv *receiver) find(transferId string, chunk *pb.Chunk) (*incomingRoot, *incomingFile, error) {
	rcv.mu.Lock()
	defer rcv.mu.Unlock()
	root := rcv.roots[chunk.GetRootId()]
	if root == nil || root.item.TransferID != transferId || root.files[chunk.GetFileId()] == nil {
		return nil, nil, protocolErrorf("chunk for file %q that was not offered", chunk.GetFileId())
	}
	f := root.files[chunk.GetFileId()]
	if !root.allowed {
		return nil, nil, protocolErrorf("chunk for %q before it was accepted", f.meta.GetPath())
	}
	return root, f, nil
}

func (rcv *receiver) handleChunk(msg *pb.Message, payload []byte) {
	if err := rcv.saveChunk(msg.GetId(), msg.GetChunk(), payload); err != nil {
		// Closing the connection fails the transfer on both sides instead
		// of leaving it stuck.
		rcv.session.fail(err)
	}
}

// saveChunk checks a chunk against the offer and writes it.
func (rcv *receiver) saveChunk(transferId string, chunk *pb.Chunk, payload []byte) error {
	s := rcv.session
	root, f, err := rcv.find(transferId, chunk)
	if err != nil {
		return err
	}
	if err := f.validateChunk(chunk, len(payload)); err != nil {
		return err
	}
	if f.finished || f.seen[chunk.GetIndex()] {
		return nil // duplicate: already written
	}
	// TCP already guarantees delivery, so a mismatch means a broken or
	// hostile sender.
	if sum := sha256.Sum256(payload); hex.EncodeToString(sum[:]) != chunk.GetChecksum() {
		return protocolErrorf("checksum mismatch in chunk %d of %q", chunk.GetIndex(), f.meta.GetPath())
	}

	if f.file == nil {
		if f.file, f.path, err = rcv.createFile(root, f.meta); err != nil {
			return fmt.Errorf("cannot save %q from %q: %w", f.meta.GetPath(), root.item.Name, err)
		}
	}
	if !root.started {
		root.started = true
		root.reported = time.Now()
		s.events.ReceiveStarted(s, root.item, root.entry.GetSize())
	}

	if _, err := f.file.WriteAt(payload, chunk.GetOffset()); err != nil {
		return fmt.Errorf("cannot write %q: %w", f.path, err)
	}
	f.seen[chunk.GetIndex()] = true
	root.received += int64(len(payload))
	if time.Since(root.reported) >= progressInterval {
		root.reported = time.Now()
		s.events.ReceiveProgress(s, root.item, root.received, root.entry.GetSize())
	}

	if int64(len(f.seen)) < f.totalChunks {
		return nil
	}
	if err := f.finish(); err != nil {
		return fmt.Errorf("cannot finish %q: %w", f.path, err)
	}
	slog.Debug("file saved", "path", f.path)
	if root.received == root.entry.GetSize() {
		rcv.keep(root)
		s.events.ReceiveCompleted(s, root.item)
	}
	return nil
}

// finish flushes and closes a completely received file. Its entry stays, so
// a late duplicate chunk is ignored rather than treated as unknown.
func (f *incomingFile) finish() error {
	err := errors.Join(f.file.Sync(), f.file.Close())
	f.finished = true
	f.seen = nil
	return err
}

// createFile creates the file an incoming chunk belongs to. A single-file
// root is saved as downloadPath/<name>; a folder root as
// downloadPath/<folder>/<path inside it>. Taken names get a " (n)" suffix.
// It returns the open file and the path it was created at.
func (rcv *receiver) createFile(root *incomingRoot, meta *pb.FileMeta) (*os.File, string, error) {
	rootName, err := SanitizeRootName(root.entry.GetName())
	if err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(rcv.downloadPath, 0755); err != nil {
		return nil, "", err
	}

	dir, name := rcv.downloadPath, rootName
	if root.entry.GetType() == pb.RootEntryType_ROOT_ENTRY_TYPE_DIRECTORY {
		rel, err := SanitizeRelPath(meta.GetPath())
		if err != nil {
			return nil, "", err
		}
		if root.dir == "" {
			if root.dir, err = createUniqueDir(rcv.downloadPath, rootName); err != nil {
				return nil, "", err
			}
			rcv.track(root, root.dir)
		}
		full, err := SafeJoin(root.dir, rel)
		if err != nil {
			return nil, "", err
		}
		dirs, err := mkdirAllTracked(root.dir, filepath.Dir(full))
		rcv.track(root, dirs...)
		if err != nil {
			return nil, "", err
		}
		dir, name = filepath.Dir(full), filepath.Base(full)
	}

	f, path, err := createUniqueFile(dir, name)
	if err != nil {
		return nil, "", err
	}
	rcv.track(root, path)
	return f, path, nil
}

func (rcv *receiver) track(root *incomingRoot, paths ...string) {
	rcv.mu.Lock()
	defer rcv.mu.Unlock()
	root.created = append(root.created, paths...)
}

// keep marks a root as finished, so its files are never removed later.
func (rcv *receiver) keep(root *incomingRoot) {
	rcv.mu.Lock()
	defer rcv.mu.Unlock()
	root.created = nil
}

// discard abandons an incoming root: it closes its open files and removes
// only the files and folders created for it, newest first. Folders are
// removed with os.Remove, so a folder that now contains anything else is
// left alone. Nothing is ever deleted by a name supplied by the sender.
func (rcv *receiver) discard(rootId string) {
	rcv.mu.Lock()
	root := rcv.roots[rootId]
	if root == nil {
		rcv.mu.Unlock()
		return
	}
	// The entry stays, so its ID cannot be offered again, but takes no more
	// chunks.
	root.allowed = false
	created := root.created
	root.created = nil
	rcv.mu.Unlock()

	for _, f := range root.files {
		if f.file != nil && !f.finished {
			_ = f.file.Close()
		}
	}
	for i := len(created) - 1; i >= 0; i-- {
		if err := os.Remove(created[i]); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("cannot remove partial download", "path", created[i], "err", err)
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
