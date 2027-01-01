package session

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
)

// progressInterval limits how often progress is reported per item.
const progressInterval = time.Second / 2

// ErrNoAnswer is returned when nobody answered an offer in time.
var ErrNoAnswer = errors.New("no answer from the device")

// ErrDeclined is returned when the other user refused the whole offer.
var ErrDeclined = errors.New("the device declined the files")

// answerTimeout is how long to wait for the other user. It is a little
// longer than receivers wait before declining, so that their answer arrives
// first; it matters for older versions, which never give up.
const answerTimeout = 135 * time.Second

// sender offers files to the peer and sends the accepted ones.
type sender struct {
	session       *PeerSession
	chunkSize     int
	answerTimeout time.Duration

	// answers holds, per offered transfer, where to deliver the peer's reply.
	mu      sync.Mutex
	answers map[string]chan *pb.Control

	// ends holds, per root being sent, where to deliver what ends it: nil
	// once the receiver has saved it, or why it stopped.
	ends map[string]chan error
}

func newSender(s *PeerSession, chunkSize int) *sender {
	return &sender{
		session:       s,
		chunkSize:     chunkSize,
		answerTimeout: answerTimeout,
		answers:       make(map[string]chan *pb.Control),
		ends:          make(map[string]chan error),
	}
}

// offer sends the file list and waits for the answer, then starts sending
// each accepted root on its own goroutine.
func (snd *sender) offer(transferId string, paths []string) error {
	s := snd.session
	answer := snd.expectAnswer(transferId)
	defer snd.forgetAnswer(transferId)

	roots, rootPaths := buildOffer(paths)
	var totalSize int64
	for _, r := range roots {
		totalSize += r.GetSize()
	}
	err := s.Send(&pb.Message{
		Version: int32(pb.Protocol_VERSION_V3),
		Type:    pb.MessageType_MESSAGE_TYPE_HANDSHAKE,
		Id:      transferId,
		Payload: &pb.Message_Handshake{Handshake: &pb.Handshake{
			TotalSize: totalSize,
			ChunkSize: int32(snd.chunkSize),
			Roots:     roots,
		}},
	}, nil)
	if err != nil {
		return err
	}

	timeout := time.NewTimer(snd.answerTimeout)
	defer timeout.Stop()
	var control *pb.Control
	select {
	case control = <-answer:
	case <-s.ctx.Done():
		return s.ctx.Err()
	case <-timeout.C:
		return ErrNoAnswer
	}

	if control.GetMode() == pb.PermissionMode_PERMISSION_MODE_NONE {
		s.events.SendDeclined(s, transferId, roots)
		return ErrDeclined
	}
	all := control.GetMode() == pb.PermissionMode_PERMISSION_MODE_ALL
	allowed := make(map[string]bool)
	for _, f := range control.GetFiles() {
		allowed[f.GetFileId()] = f.GetAllowed()
	}
	resume := make(map[string]*pb.FileProgress)
	for _, p := range control.GetResume() {
		resume[p.GetFileId()] = p
	}
	for _, r := range roots {
		if all || allowed[r.GetId()] {
			go snd.sendRoot(transferId, r, rootPaths[r.GetId()], resume)
		}
	}
	return nil
}

func (snd *sender) expectAnswer(transferId string) <-chan *pb.Control {
	snd.mu.Lock()
	defer snd.mu.Unlock()
	ch := make(chan *pb.Control, 1)
	snd.answers[transferId] = ch
	return ch
}

func (snd *sender) forgetAnswer(transferId string) {
	snd.mu.Lock()
	defer snd.mu.Unlock()
	delete(snd.answers, transferId)
}

// handleControl delivers the peer's answer to an offer.
func (snd *sender) handleControl(msg *pb.Message) {
	control := msg.GetControl()
	if control.GetAction() != pb.ControlAction_CONTROL_ACTION_HANDSHAKE_ACK {
		return
	}

	snd.mu.Lock()
	ch, ok := snd.answers[msg.GetId()]
	delete(snd.answers, msg.GetId())
	snd.mu.Unlock()
	if !ok {
		slog.Warn("ignoring permission reply for unknown transfer", "transferId", msg.GetId())
		return
	}
	// The channel has room for one answer and is used once, so this never
	// blocks the read loop.
	ch <- control
}

// end stops a root that is being sent from here: with nil if the receiver has
// saved it, or with the reason. It reports false if there is no such root.
func (snd *sender) end(rootId string, reason error) bool {
	snd.mu.Lock()
	defer snd.mu.Unlock()
	ch, ok := snd.ends[rootId]
	if ok {
		delete(snd.ends, rootId)
		ch <- reason // has room, and is used once
	}
	return ok
}

// handleResult is the receiver's verdict on a root.
func (snd *sender) handleResult(result *pb.RootResult) bool {
	if result.GetStatus() == pb.RootStatus_ROOT_STATUS_SAVED {
		return snd.end(result.GetRootId(), nil)
	}
	return snd.end(result.GetRootId(), peerError{statusError(result.GetStatus())})
}

// sendRoot sends one accepted root and reports how it went. It counts as sent
// only once the receiver has verified and saved it.
func (snd *sender) sendRoot(transferId string, root *pb.RootEntry, rootPath string, resume map[string]*pb.FileProgress) {
	s := snd.session
	item := itemOf(transferId, root)
	item.Path = rootPath
	ended := make(chan error, 1)
	snd.mu.Lock()
	snd.ends[item.ID] = ended
	snd.mu.Unlock()
	defer func() {
		snd.mu.Lock()
		delete(snd.ends, item.ID)
		snd.mu.Unlock()
	}()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("recovered from panic while sending", "name", item.Name, "panic", r, "stack", string(debug.Stack()))
			s.sendResult(item, pb.RootStatus_ROOT_STATUS_FAILED)
			s.events.SendFailed(s, item, fmt.Errorf("internal error: %v", r))
		}
	}()

	s.events.SendStarted(s, item)
	err := snd.sendFiles(item, root, resume, ended)
	if err == nil {
		select {
		case err = <-ended:
		case <-s.done:
			select {
			case err = <-ended: // it arrived just before the end
			default:
				err = ErrConnectionLost
			}
		}
	}
	if err == nil {
		s.events.SendCompleted(s, item)
		return
	}
	var fromPeer peerError
	if !errors.As(err, &fromPeer) && !errors.Is(err, ErrConnectionLost) {
		// The reason is on this side: the receiver still waits for data.
		s.sendResult(item, errorStatus(err))
	}
	s.events.SendFailed(s, item, err)
}

// sendFiles sends what the receiver does not have yet of every file of a
// root, in order. It stops early if something arrives on ended.
func (snd *sender) sendFiles(item Item, root *pb.RootEntry, resume map[string]*pb.FileProgress, ended <-chan error) error {
	s := snd.session
	if len(root.GetFiles()) == 0 {
		return snd.sendDone(item, "", nil)
	}

	var sent int64
	for _, meta := range root.GetFiles() {
		p := resume[meta.GetId()]
		if p.GetOffset() < 0 || p.GetOffset() > meta.GetSize() || p.GetComplete() && p.GetOffset() != meta.GetSize() {
			return protocolErrorf("cannot resume %q at %d of %d", meta.GetPath(), p.GetOffset(), meta.GetSize())
		}
		sent += p.GetOffset()
	}
	if sent > 0 {
		s.events.SendProgress(s, item, sent, root.GetSize())
	}

	stopped := func() error {
		select {
		case reason := <-ended:
			if reason == nil {
				reason = protocolErrorf("%q confirmed before it was sent", item.Name)
			}
			return reason
		default:
			return nil
		}
	}
	lastReport := time.Now()
	progress := func(n int) error {
		sent += int64(n)
		if sent == root.GetSize() || time.Since(lastReport) > progressInterval {
			lastReport = time.Now()
			s.events.SendProgress(s, item, sent, root.GetSize())
		}
		return stopped()
	}

	for _, meta := range root.GetFiles() {
		p := resume[meta.GetId()]
		if p.GetComplete() {
			continue
		}
		path := item.Path
		if root.GetType() == pb.RootEntryType_ROOT_ENTRY_TYPE_DIRECTORY {
			path = filepath.Join(path, meta.GetPath())
		}
		if err := snd.sendFile(item, meta, path, p.GetOffset(), stopped, progress); err != nil {
			return err
		}
	}
	return stopped()
}

// sendFile sends a file from offset to exactly the size announced in the
// offer, even if it has changed on disk since then, followed by the hash of
// the whole file.
func (snd *sender) sendFile(item Item, meta *pb.FileMeta, path string, offset int64, stopped func() error, progress func(n int) error) error {
	f, err := os.Open(path)
	if err != nil {
		return errors.Join(ErrUnreadable, err)
	}
	defer f.Close()

	// The receiver has the start already, but the hash covers it too.
	hash := sha256.New()
	err = forEachChunk(f, offset, snd.chunkSize, func(_ int64, data []byte) error {
		hash.Write(data)
		return stopped()
	})
	if err != nil {
		return err
	}

	err = forEachChunk(f, meta.GetSize()-offset, snd.chunkSize, func(o int64, data []byte) error {
		hash.Write(data)
		err := snd.session.Send(&pb.Message{
			Version: int32(pb.Protocol_VERSION_V3),
			Type:    pb.MessageType_MESSAGE_TYPE_CHUNK,
			Id:      item.TransferID,
			Payload: &pb.Message_Chunk{Chunk: &pb.Chunk{RootId: item.ID, FileId: meta.GetId(), Offset: offset + o}},
		}, data)
		if err != nil {
			return errors.Join(ErrConnectionLost, err)
		}
		return progress(len(data))
	})
	if err != nil {
		return err
	}
	return snd.sendDone(item, meta.GetId(), hash.Sum(nil))
}

func (snd *sender) sendDone(item Item, fileId string, sum []byte) error {
	err := snd.session.Send(&pb.Message{
		Version: int32(pb.Protocol_VERSION_V3),
		Type:    pb.MessageType_MESSAGE_TYPE_DONE,
		Id:      item.TransferID,
		Payload: &pb.Message_Done{Done: &pb.FileDone{RootId: item.ID, FileId: fileId, Sha256: sum}},
	}, nil)
	if err != nil {
		return errors.Join(ErrConnectionLost, err)
	}
	return nil
}

// forEachChunk reads exactly size bytes from r in chunks of chunkSize (the
// last one may be shorter) and calls fn with each chunk's offset and data.
// If r ends early, it returns ErrFileChanged; bytes beyond size are never
// read.
func forEachChunk(r io.Reader, size int64, chunkSize int, fn func(offset int64, data []byte) error) error {
	buf := make([]byte, min(size, int64(chunkSize)))
	for offset := int64(0); offset < size; {
		data := buf[:min(size-offset, int64(len(buf)))]
		if _, err := io.ReadFull(r, data); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return fmt.Errorf("%w: ended at %d of %d bytes", ErrFileChanged, offset, size)
			}
			return errors.Join(ErrUnreadable, err)
		}
		if err := fn(offset, data); err != nil {
			return err
		}
		offset += int64(len(data))
	}
	return nil
}
