package session

import (
	"crypto/sha256"
	"encoding/hex"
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

// ErrFileChanged is returned when a file got shorter after it was offered.
var ErrFileChanged = errors.New("file changed while sending")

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
}

func newSender(s *PeerSession, chunkSize int) *sender {
	return &sender{
		session:       s,
		chunkSize:     chunkSize,
		answerTimeout: answerTimeout,
		answers:       make(map[string]chan *pb.Control),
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
		Version: int32(pb.Protocol_VERSION_V1),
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

// sendRoot sends every file of one accepted root, in order, and reports how
// it went.
func (snd *sender) sendRoot(transferId string, root *pb.RootEntry, rootPath string) {
	s := snd.session
	item := itemOf(transferId, root)
	defer func() {
		if r := recover(); r != nil {
			slog.Error("recovered from panic while sending", "name", item.Name, "panic", r, "stack", string(debug.Stack()))
			s.events.SendFailed(s, item, fmt.Errorf("internal error: %v", r))
		}
	}()
	if len(root.GetFiles()) == 0 {
		return
	}

	var sent int64
	lastReport := time.Now()
	progress := func(n int) {
		sent += int64(n)
		if time.Since(lastReport) > progressInterval {
			lastReport = time.Now()
			s.events.SendProgress(s, item, sent, root.GetSize())
		}
	}

	for i, meta := range root.GetFiles() {
		path := rootPath
		if root.GetType() == pb.RootEntryType_ROOT_ENTRY_TYPE_DIRECTORY {
			path = filepath.Join(rootPath, meta.GetPath())
		}
		f, err := os.Open(path)
		if err == nil {
			if i == 0 {
				s.events.SendStarted(s, item)
			}
			err = snd.sendFile(transferId, root.GetId(), meta, f, progress)
			_ = f.Close()
		}
		if err != nil {
			s.events.SendFailed(s, item, err)
			return
		}
	}
	s.events.SendCompleted(s, item)
}

// sendFile sends exactly the size announced in the offer, even if the file
// has changed on disk since then.
func (snd *sender) sendFile(transferId, rootId string, meta *pb.FileMeta, r io.Reader, progress func(n int)) error {
	totalChunks := (meta.GetSize() + int64(snd.chunkSize) - 1) / int64(snd.chunkSize)
	return forEachChunk(r, meta.GetSize(), snd.chunkSize, func(index int64, offset int64, data []byte) error {
		sum := sha256.Sum256(data)
		err := snd.session.Send(&pb.Message{
			Version: int32(pb.Protocol_VERSION_V1),
			Type:    pb.MessageType_MESSAGE_TYPE_CHUNK,
			Id:      transferId,
			Payload: &pb.Message_Chunk{Chunk: &pb.Chunk{
				FileId:   meta.GetId(),
				RootId:   rootId,
				Index:    int32(index),
				Total:    int32(totalChunks),
				Offset:   offset,
				Size:     int64(len(data)),
				Checksum: hex.EncodeToString(sum[:]),
			}},
		}, data)
		if err != nil {
			return err
		}
		progress(len(data))
		return nil
	})
}

// forEachChunk reads exactly size bytes from r in chunks of chunkSize (the
// last one may be shorter) and calls fn with each chunk's index, offset and
// data. Short reads are retried with io.ReadFull, so offsets always match
// what the receiver expects. If r ends early, it returns ErrFileChanged;
// bytes beyond size are never read.
func forEachChunk(r io.Reader, size int64, chunkSize int, fn func(index int64, offset int64, data []byte) error) error {
	buf := make([]byte, chunkSize)
	r = io.LimitReader(r, size)
	for index, offset := int64(0), int64(0); offset < size; index++ {
		n := int64(chunkSize)
		if rest := size - offset; rest < n {
			n = rest
		}
		if _, err := io.ReadFull(r, buf[:n]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return fmt.Errorf("%w: ended at %d of %d bytes", ErrFileChanged, offset, size)
			}
			return err
		}
		if err := fn(index, offset, buf[:n]); err != nil {
			return err
		}
		offset += n
	}
	return nil
}
