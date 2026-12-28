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
const progressInterval = time.Second

// ErrNoAnswer is returned when nobody answered an offer in time.
var ErrNoAnswer = errors.New("no answer from the device")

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

	// results holds, per root being sent, where to deliver its outcome.
	results map[string]chan pb.RootStatus
}

func newSender(s *PeerSession, chunkSize int) *sender {
	return &sender{
		session:       s,
		chunkSize:     chunkSize,
		answerTimeout: answerTimeout,
		answers:       make(map[string]chan *pb.Control),
		results:       make(map[string]chan pb.RootStatus),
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
		Version: int32(pb.Protocol_VERSION_V2),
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
		return nil
	}
	all := control.GetMode() == pb.PermissionMode_PERMISSION_MODE_ALL
	allowed := make(map[string]bool)
	for _, f := range control.GetFiles() {
		allowed[f.GetFileId()] = f.GetAllowed()
	}
	for _, r := range roots {
		if all || allowed[r.GetId()] {
			go snd.sendRoot(transferId, r, rootPaths[r.GetId()])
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

// handleResult delivers the receiver's verdict on a root. It reports false if
// the root is not being sent from here.
func (snd *sender) handleResult(result *pb.RootResult) bool {
	snd.mu.Lock()
	defer snd.mu.Unlock()
	ch, ok := snd.results[result.GetRootId()]
	if ok {
		delete(snd.results, result.GetRootId())
		ch <- result.GetStatus() // has room, and is used once
	}
	return ok
}

// sendRoot sends one accepted root and reports how it went. It counts as sent
// only once the receiver has verified and saved it.
func (snd *sender) sendRoot(transferId string, root *pb.RootEntry, rootPath string) {
	s := snd.session
	item := itemOf(transferId, root)
	result := make(chan pb.RootStatus, 1)
	snd.mu.Lock()
	snd.results[item.ID] = result
	snd.mu.Unlock()
	defer func() {
		snd.mu.Lock()
		delete(snd.results, item.ID)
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
	err := snd.sendFiles(item, root, rootPath, result)
	switch {
	case err == nil:
		select {
		case status := <-result:
			err = verdict(status)
		case <-s.done:
			err = ErrConnectionLost
			select {
			case status := <-result: // it arrived just before the end
				err = verdict(status)
			default:
			}
		}
	case !errors.Is(err, errStopped) && !errors.Is(err, ErrConnectionLost):
		// A problem on this side: the receiver is still waiting for data.
		s.sendResult(item, errorStatus(err))
	}
	var stopped stoppedError
	if errors.As(err, &stopped) {
		err = stopped.reason
	}
	if err != nil {
		s.events.SendFailed(s, item, err)
		return
	}
	s.events.SendCompleted(s, item)
}

// errStopped matches a stoppedError.
var errStopped = errors.New("stopped by the receiver")

// stoppedError means the receiver gave up on a root while it was being sent.
type stoppedError struct{ reason error }

func (e stoppedError) Error() string        { return e.reason.Error() }
func (e stoppedError) Is(target error) bool { return target == errStopped }

// verdict is nil if the receiver saved the root.
func verdict(status pb.RootStatus) error {
	if status == pb.RootStatus_ROOT_STATUS_SAVED {
		return nil
	}
	return statusError(status)
}

// sendFiles sends every file of a root, in order. It stops early if the
// receiver reports a problem on result.
func (snd *sender) sendFiles(item Item, root *pb.RootEntry, rootPath string, result <-chan pb.RootStatus) error {
	s := snd.session
	if len(root.GetFiles()) == 0 {
		return snd.sendDone(item, "", nil)
	}

	var sent int64
	lastReport := time.Now()
	progress := func(n int) error {
		sent += int64(n)
		if sent == root.GetSize() || time.Since(lastReport) > progressInterval {
			lastReport = time.Now()
			s.events.SendProgress(s, item, sent, root.GetSize())
		}
		select {
		case status := <-result:
			if err := verdict(status); err != nil {
				return stoppedError{err}
			}
			return stoppedError{protocolErrorf("%q confirmed before it was sent", item.Name)}
		default:
			return nil
		}
	}

	for _, meta := range root.GetFiles() {
		path := rootPath
		if root.GetType() == pb.RootEntryType_ROOT_ENTRY_TYPE_DIRECTORY {
			path = filepath.Join(rootPath, meta.GetPath())
		}
		if err := snd.sendFile(item, meta, path, progress); err != nil {
			return err
		}
	}
	return nil
}

// sendFile sends exactly the size announced in the offer, even if the file
// has changed on disk since then, followed by the hash of what was sent.
func (snd *sender) sendFile(item Item, meta *pb.FileMeta, path string, progress func(n int) error) error {
	f, err := os.Open(path)
	if err != nil {
		return errors.Join(ErrUnreadable, err)
	}
	defer f.Close()

	hash := sha256.New()
	err = forEachChunk(f, meta.GetSize(), snd.chunkSize, func(offset int64, data []byte) error {
		hash.Write(data)
		err := snd.session.Send(&pb.Message{
			Version: int32(pb.Protocol_VERSION_V2),
			Type:    pb.MessageType_MESSAGE_TYPE_CHUNK,
			Id:      item.TransferID,
			Payload: &pb.Message_Chunk{Chunk: &pb.Chunk{RootId: item.ID, FileId: meta.GetId(), Offset: offset}},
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
		Version: int32(pb.Protocol_VERSION_V2),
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
