package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"sync"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	transport2 "github.com/Maruf-Hasan1789/peerdrop/internal/transport"
	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	transport "github.com/Maruf-Hasan1789/peerdrop/internal/transport/tcp"
	"github.com/google/uuid"
	"github.com/labstack/gommon/log"
	"github.com/wailsapp/wails/v2/pkg/runtime"
	"google.golang.org/protobuf/proto"
)

type chunkedFile struct {
	file           *os.File
	fileMeta       *pb.FileMeta
	totalChunks    int64
	chunkSize      int
	receivedCount  int64
	receivedChunks map[int]bool
	status         string
	lastEmit       time.Time
	rootId         string
	path           string // where the file is being saved
	done           bool   // all chunks written and the file closed
}

type PeerSession struct {
	ID     string
	ctx    context.Context
	cancel context.CancelFunc
	conn   transport.Connection
	peer   discovery.Peer
	config transport2.SessionConfig

	done      chan struct{}
	closeOnce sync.Once

	//session metadata
	connectedAt time.Time
	lastSeen    time.Time

	//event listeners
	onDisconnected        func(peer discovery.Peer)
	onError               func(err error)
	fileReceivedListeners []func(peerId string, rootId string, rootName string)

	onFileOffer                func(peerId string, transferId string, rootEntry []*pb.RootEntry, totalSize int64)
	onTransferStart            func(peerId string, transferId string, rootId string, rootName string)
	onTransferCompletion       func(peerId string, transferId string, rootId string, rootName string)
	onTransferProgress         func(peerId string, transferId, rootId string, rootName string, progress float64)
	onTransferError            func(peerId string, transferId string, rootId string, rootName string, err error)
	onTransferPermissionDenied func(peerId string, transferId string, rootEntries []*pb.RootEntry)

	//message handlers map
	handlers               map[pb.MessageType]func(msg *pb.Message, payload []byte, downloadPath string)
	fileSendingPermissions map[string]chan *pb.Control
	mu                     sync.Mutex
	activeTransfers        map[string]context.CancelFunc

	rootEntries           map[string]*pb.RootEntry
	rootReceivingProgress map[string]*RootProgress
	rootSendingProgress   map[string]*RootProgress // guarded by mu

	// incoming holds the files of every offer on this connection, keyed by
	// transfer|root|file.
	incoming   map[string]*chunkedFile
	incomingMu sync.Mutex

	// rootDirs maps a folder root ID to the directory it is being saved in.
	rootDirs map[string]string

	// created lists, per incoming root, every file and folder this session
	// created, so a failed transfer removes only those.
	created   map[string][]string
	createdMu sync.Mutex

	// allowedRoots holds incoming roots the user accepted; chunks for any
	// other root are refused. transferRoots lists each offer's root IDs.
	allowedRoots  map[string]bool
	transferRoots map[string][]string
	allowMu       sync.Mutex

	// emit sends an event to the UI. Tests replace it, because the Wails
	// runtime exits the process when called outside the app.
	emit func(ctx context.Context, name string, data ...interface{})
}

type RootProgress struct {
	RootID           string
	TotalBytes       int64
	TransferredBytes int64
	LastEmit         time.Time
	mu               sync.Mutex
}

func NewPeerSession(ctx context.Context, conn transport.Connection, config transport2.SessionConfig) *PeerSession {
	ctx, cancel := context.WithCancel(ctx)
	p := &PeerSession{
		ID:                     uuid.NewString(),
		ctx:                    ctx,
		cancel:                 cancel,
		conn:                   conn,
		peer:                   conn.PeerInfo(),
		config:                 config,
		done:                   make(chan struct{}),
		connectedAt:            time.Now(),
		handlers:               make(map[pb.MessageType]func(msg *pb.Message, payload []byte, downloadPath string)),
		lastSeen:               time.Now(),
		fileSendingPermissions: make(map[string]chan *pb.Control),
		rootEntries:            make(map[string]*pb.RootEntry),
		rootReceivingProgress:  make(map[string]*RootProgress),
		rootSendingProgress:    make(map[string]*RootProgress),
		rootDirs:               make(map[string]string),
		incoming:               make(map[string]*chunkedFile),
		created:                make(map[string][]string),
		allowedRoots:           make(map[string]bool),
		transferRoots:          make(map[string][]string),
		emit:                   runtime.EventsEmit,
	}

	p.handlers[pb.MessageType_MESSAGE_TYPE_CONTROL] = p.handleControl
	p.handlers[pb.MessageType_MESSAGE_TYPE_CHUNK] = p.handleChunk
	p.handlers[pb.MessageType_MESSAGE_TYPE_HANDSHAKE] = p.handleHandshake
	return p
}

func (p *PeerSession) Start(downloadPath string) {
	go p.readLoop(downloadPath)
}

// Close ends the session without waiting: it cancels the context and
// closes the connection, which makes the read loop return. It is safe to
// call more than once and from any goroutine, including the session's own
// callbacks.
func (p *PeerSession) Close() error {
	var err error
	p.closeOnce.Do(func() {
		p.cancel()
		err = p.conn.Close()
	})
	return err
}

// Stop closes the session and waits for its read loop to finish. Never call
// it from a session callback (OnDisconnected, OnFileOffer, ...): those run
// on the read loop, which would then wait for itself. Use Close there.
func (p *PeerSession) Stop() error {
	err := p.Close()
	<-p.done
	return err
}

func (p *PeerSession) Done() <-chan struct{} {
	return p.done
}

func (p *PeerSession) OnDisconnected(fn func(peer discovery.Peer)) {
	p.onDisconnected = fn
}

func (p *PeerSession) OnError(fn func(err error)) {
	p.onError = fn
}

func (p *PeerSession) OnFileReceived(fn func(peerId string, rootId string, rootName string)) {
	p.fileReceivedListeners = append(p.fileReceivedListeners, fn)
}

func (p *PeerSession) OnFileOffer(fn func(peerId string, transferId string, rootEntries []*pb.RootEntry, totalSize int64)) {
	p.onFileOffer = fn
}

func (p *PeerSession) OnTransferStart(fn func(peerId string, transferId string, rootId string, rootName string)) {
	p.onTransferStart = fn
}

func (p *PeerSession) OnTransferCompletion(fn func(peerId string, transferId string, rootId string, rootName string)) {
	p.onTransferCompletion = fn
}

func (p *PeerSession) OnTransferProgress(fn func(peerId string, transferId, rootId string, rootName string, progress float64)) {
	p.onTransferProgress = fn
}
func (p *PeerSession) OnTransferError(fn func(peerId string, transferId string, rootId string, rootName string, err error)) {
	p.onTransferError = fn
}
func (p *PeerSession) OnTransferPermissionDenied(fn func(peerId string, transferId string, rootEntries []*pb.RootEntry)) {
	p.onTransferPermissionDenied = fn
}
func (p *PeerSession) readLoop(downloadPath string) {
	defer close(p.done)
	// A bug in one connection must not take the whole app down: end only
	// this session and report it as a disconnect.
	defer func() {
		if r := recover(); r != nil {
			log.Printf("Recovered from panic in session with %v: %v\n%s", p.peer.Name, r, debug.Stack())
			_ = p.Close()
			p.handleDisconnect(fmt.Errorf("internal error: %v", r))
		}
	}()

	for {
		if p.ctx.Err() != nil {
			return
		}
		header, payload, err := p.conn.Receive()
		if err != nil {
			// A closed context means we ended the session on purpose (Close
			// or Stop); only an unexpected loss is reported as a disconnect.
			if p.ctx.Err() == nil {
				log.Printf("Peer disconnected during reading %v\n", err)
				p.handleDisconnect(err)
			}
			return
		}

		p.handleMessage(header, payload, downloadPath)
	}
}

func (p *PeerSession) handleMessage(header []byte, payload []byte, downloadPath string) {
	msg := &pb.Message{}

	if err := proto.Unmarshal(header, msg); err != nil {
		if p.onError != nil {
			p.onError(fmt.Errorf("invalid message: %w", err))
		}
		return
	}

	handler, ok := p.handlers[msg.GetType()]

	if ok {
		handler(msg, payload, downloadPath)
	} else {
		if p.onError != nil {
			p.onError(fmt.Errorf("unknown message type: %s", msg.GetType()))
		}
	}
}

func (p *PeerSession) handleControl(msg *pb.Message, payload []byte, downloadPath string) {

	//log.Printf("Handling Control %v\n", msg)
	control := msg.GetControl()
	action := control.GetAction()

	if action == pb.ControlAction_CONTROL_ACTION_HANDSHAKE_ACK {
		p.mu.Lock()
		ch, ok := p.fileSendingPermissions[msg.GetId()]
		delete(p.fileSendingPermissions, msg.GetId())
		p.mu.Unlock()

		if !ok {
			log.Printf("Ignoring permission reply for unknown transfer %v\n", msg.GetId())
			return
		}

		// The channel has room for one reply, so this never blocks the read
		// loop even if nobody is waiting any more.
		select {
		case ch <- control:
		default:
		}
	}
}

func (p *PeerSession) Send(msg *pb.Message, payload []byte) error {
	header, err := proto.Marshal(msg)

	if err != nil {
		log.Printf("Error while sending msg = %v %v\n", msg, err)
		return err
	}

	return p.conn.Send(header, payload)
}

type FileResult struct {
	FileId   string
	FileName string
	Error    error
}

func (p *PeerSession) SendToPeer(transferId string, filePaths []string) error {
	permCh := p.waitForPermission(transferId)
	rootEntries, rootPaths := getRootEntriesFromFilePaths(filePaths)

	for _, rootEntry := range rootEntries {
		files := rootEntry.GetFiles()
		for _, file := range files {
			log.Printf("Root Entry Name = %v FilePath %v\n", rootEntry.Name, file.Path)
		}
	}

	err := p.SendHandshakesForFiles(rootEntries, transferId)

	if err != nil {
		p.forgetPermission(transferId)
		log.Printf("Error sending handshake for files: %v\n", err)
		return err
	}

	ctx := p.ctx

	select {
	case control := <-permCh:
		if control.GetMode() == pb.PermissionMode_PERMISSION_MODE_NONE {
			//log.Printf("Permission is denied\n")

			if p.onTransferPermissionDenied != nil {
				p.onTransferPermissionDenied(p.peer.ID, transferId, rootEntries)
			}
		} else if control.GetMode() == pb.PermissionMode_PERMISSION_MODE_ALL {
			//var wg sync.WaitGroup
			//startingTime := time.Now()
			for _, rootEntry := range rootEntries {
				//wg.Add(1)
				rootPath := rootPaths[rootEntry.GetId()]
				go p.SendRootEntry(transferId, rootEntry, rootPath)
			}
			//wg.Wait()
			//totalTime := time.Since(startingTime).Seconds()
			//log.Printf("Here total time %v seconds\n", totalTime)
		} else {
			//log.Printf("Partial Permission is allowed\n")

			allowedRootID := make(map[string]bool)

			for _, file := range control.Files {
				if file.Allowed {
					allowedRootID[file.GetFileId()] = true
				} else {
					allowedRootID[file.GetFileId()] = false
				}
			}

			//var wg sync.WaitGroup
			//startingTime := time.Now()
			for _, rootEntry := range rootEntries {

				isAllowed, ok := allowedRootID[rootEntry.GetId()]
				if !ok || !isAllowed {
					continue
				}
				//wg.Add(1)
				rootPath := rootPaths[rootEntry.GetId()]
				go p.SendRootEntry(transferId, rootEntry, rootPath)
			}

			//wg.Wait()
			//totalTime := time.Since(startingTime).Seconds()
			//log.Printf("Here total time %v seconds\n", totalTime)
			//close(fileResultCh)
		}
	case <-ctx.Done():
		p.forgetPermission(transferId)
		return ctx.Err()
	}

	return nil
}

func (p *PeerSession) SendRootEntry(transferId string, rootEntry *pb.RootEntry, rootPath string) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("Recovered from panic sending %v: %v\n%s", rootEntry.GetName(), r, debug.Stack())
			p.reportTransferError(transferId, rootEntry, fmt.Errorf("internal error: %v", r))
		}
	}()

	for _, file := range rootEntry.Files {
		err := p.Sendfile(transferId, file, rootPath, rootEntry)
		if err != nil {
			log.Printf("Error sending file %v error : %v\n", file.Path, err)
			return
		}
	}
}

func (p *PeerSession) SendHandshakesForFiles(rootEntries []*pb.RootEntry, transferId string) error {
	var totalSize int64 = 0

	for _, rootEntry := range rootEntries {
		totalSize += rootEntry.Size
	}

	handshake := &pb.Handshake{
		TotalSize: totalSize,
		ChunkSize: int32(p.config.ChunkSize),
		Roots:     rootEntries,
	}

	fileOffer := &pb.Message{
		Version: int32(pb.Protocol_VERSION_V1),
		Type:    pb.MessageType_MESSAGE_TYPE_HANDSHAKE,
		Id:      transferId,
		Payload: &pb.Message_Handshake{
			Handshake: handshake,
		},
	}

	err := p.Send(fileOffer, nil)

	return err
}

func (p *PeerSession) Sendfile(transferId string, fileMeta *pb.FileMeta, rootPath string, rootEntry *pb.RootEntry) error {
	peerId := p.peer.ID
	filePath := rootPath

	if rootEntry.GetType() == pb.RootEntryType_ROOT_ENTRY_TYPE_DIRECTORY {
		filePath = filepath.Join(rootPath, fileMeta.Path)
	}

	//log.Printf("File Path of rootEntry Type = %v rootPath = %v FileMetaPath = %v\n filePath = %v\n", rootEntry.Type, rootPath, fileMeta.Path, filePath)
	f, err := os.Open(filePath)

	if err != nil {
		log.Printf("Error opening file %v: %v", fileMeta.Path, err)
		p.reportTransferError(transferId, rootEntry, err)
		return err
	}

	defer f.Close()

	// Send exactly the size announced in the offer, even if the file has
	// changed on disk since then.
	size := fileMeta.GetSize()
	chunkSize := p.config.ChunkSize
	totalChunks := (size + int64(chunkSize) - 1) / int64(chunkSize)

	rootId := rootEntry.GetId()

	p.mu.Lock()
	rootSendProgress, ok := p.rootSendingProgress[rootId]
	if !ok {
		rootSendProgress = &RootProgress{
			RootID:           rootId,
			TotalBytes:       rootEntry.GetSize(),
			TransferredBytes: 0,
			LastEmit:         time.Now(),
		}
		p.rootSendingProgress[rootId] = rootSendProgress
	}
	p.mu.Unlock()

	if !ok {
		if p.onTransferStart != nil {
			p.onTransferStart(peerId, transferId, rootId, rootEntry.Name)
		}
	}
	hash := sha256.New()
	err = forEachChunk(f, size, chunkSize, func(index int64, offset int64, data []byte) error {
		hash.Reset()
		hash.Write(data)
		chunk := &pb.Chunk{
			FileId:   fileMeta.GetId(),
			RootId:   rootEntry.GetId(),
			Index:    int32(index),
			Total:    int32(totalChunks),
			Offset:   offset,
			Size:     int64(len(data)),
			Checksum: hex.EncodeToString(hash.Sum(nil)),
		}

		msg := &pb.Message{
			Version: int32(pb.Protocol_VERSION_V1),
			Type:    pb.MessageType_MESSAGE_TYPE_CHUNK,
			Id:      transferId,
			Payload: &pb.Message_Chunk{
				Chunk: chunk,
			},
		}

		if err := p.Send(msg, data); err != nil {
			return err
		}

		rootSendProgress.mu.Lock()
		rootSendProgress.TransferredBytes += int64(len(data))
		rootSendProgress.mu.Unlock()

		if time.Since(rootSendProgress.LastEmit) > time.Second {
			rootSendProgress.LastEmit = time.Now()
			if p.onTransferProgress != nil {
				progress := float64(rootSendProgress.TransferredBytes) / float64(rootSendProgress.TotalBytes)
				p.onTransferProgress(peerId, transferId, rootId, rootEntry.Name, progress)
			}
		}
		return nil
	})
	if err != nil {
		log.Printf("Sending %v failed: %v\n", filePath, err)
		p.reportTransferError(transferId, rootEntry, err)
		return err
	}

	if rootSendProgress.TotalBytes == rootSendProgress.TransferredBytes {
		if p.onTransferCompletion != nil {
			p.onTransferCompletion(peerId, transferId, rootId, rootEntry.Name)
		}
	}

	return nil
}

// ErrFileChanged is returned when a file got shorter after it was offered.
var ErrFileChanged = errors.New("file changed while sending")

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

// createIncomingFile creates the file an incoming chunk belongs to.
// A single-file root is saved as downloadPath/<name>; a folder root as
// downloadPath/<folder>/<path inside it>. Taken names get a " (n)" suffix.
// It returns the open file and the path it was created at.
func (p *PeerSession) createIncomingFile(root *pb.RootEntry, meta *pb.FileMeta, downloadPath string) (*os.File, string, error) {
	rootName, err := SanitizeRootName(root.GetName())
	if err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(downloadPath, 0755); err != nil {
		return nil, "", err
	}

	if root.GetType() != pb.RootEntryType_ROOT_ENTRY_TYPE_DIRECTORY {
		f, path, err := createUniqueFile(downloadPath, rootName)
		if err == nil {
			p.trackCreated(root.GetId(), path)
		}
		return f, path, err
	}

	rel, err := SanitizeRelPath(meta.GetPath())
	if err != nil {
		return nil, "", err
	}

	rootDir, ok := p.rootDirs[root.GetId()]
	if !ok {
		rootDir, err = createUniqueDir(downloadPath, rootName)
		if err != nil {
			return nil, "", err
		}
		p.rootDirs[root.GetId()] = rootDir
		p.trackCreated(root.GetId(), rootDir)
	}
	full, err := SafeJoin(rootDir, rel)
	if err != nil {
		return nil, "", err
	}
	dirs, err := mkdirAllTracked(rootDir, filepath.Dir(full))
	p.trackCreated(root.GetId(), dirs...)
	if err != nil {
		return nil, "", err
	}
	f, path, err := createUniqueFile(filepath.Dir(full), filepath.Base(full))
	if err == nil {
		p.trackCreated(root.GetId(), path)
	}
	return f, path, err
}

func (p *PeerSession) handleChunk(msg *pb.Message, payload []byte, downloadPath string) {
	chunk := msg.Payload.(*pb.Message_Chunk).Chunk
	incomingFileId := getIncomingFileId(msg.GetId(), chunk.GetRootId(), chunk.GetFileId())
	p.incomingMu.Lock()
	f, ok := p.incoming[incomingFileId]
	p.incomingMu.Unlock()

	if !ok {
		p.protocolError(protocolErrorf("chunk for file %q that was not offered", chunk.GetFileId()))
		return
	}
	if !p.isRootAllowed(f.rootId) {
		p.protocolError(protocolErrorf("chunk for %q before it was accepted", f.fileMeta.GetPath()))
		return
	}
	if err := f.validateChunk(chunk, len(payload)); err != nil {
		p.protocolError(err)
		return
	}
	if f.done || f.receivedChunks[int(chunk.GetIndex())] {
		return // duplicate chunk: already written
	}

	if f.file == nil {

		rootEntry, ok := p.rootEntries[f.rootId]
		if !ok {
			log.Printf("No root entry for file %v\n", f.fileMeta.Path)
			return
		}

		file, savedPath, err := p.createIncomingFile(rootEntry, f.fileMeta, downloadPath)
		if err != nil {
			// Closing the connection fails the transfer on both sides
			// instead of leaving it stuck.
			p.protocolError(fmt.Errorf("cannot save %q from %q: %w", f.fileMeta.GetPath(), rootEntry.GetName(), err))
			return
		}

		f.file = file
		f.path = savedPath

		rProgress, ok := p.rootReceivingProgress[rootEntry.GetId()]

		if !ok {
			log.Printf("Here rProgress not present")
			rProgress = &RootProgress{
				RootID:           rootEntry.GetId(),
				TotalBytes:       rootEntry.GetSize(),
				TransferredBytes: 0,
				LastEmit:         time.Now(),
			}
			p.rootReceivingProgress[rootEntry.GetId()] = rProgress

			p.emit(p.ctx, "receiving-started", map[string]string{
				"id":            f.rootId,
				"file":          p.rootEntries[f.rootId].GetName(),
				"totalChunks":   strconv.FormatInt(rProgress.TotalBytes, 10),
				"totalReceived": "0",
			})
		}
	}

	hash := sha256.New()
	hash.Write(payload)

	finalHash := hash.Sum(nil)
	receivedChecksum := hex.EncodeToString(finalHash)
	//log.Printf("Calculated CheckSum %v Received Checksum %v\n", receivedChecksum, chunk.GetChecksum())
	if receivedChecksum == chunk.GetChecksum() {
		offset := chunk.GetOffset()
		_, err := f.file.WriteAt(payload, offset)

		if err != nil {
			p.protocolError(fmt.Errorf("cannot write %q: %w", f.path, err))
			return
		}
		f.receivedChunks[int(chunk.GetIndex())] = true
		f.receivedCount++
	} else {
		// TCP already guarantees delivery, so a mismatch means a broken or
		// hostile sender. Fail instead of silently stalling the transfer.
		p.protocolError(protocolErrorf("checksum mismatch in chunk %d of %q", chunk.GetIndex(), f.fileMeta.GetPath()))
		return
	}

	rProgress := p.rootReceivingProgress[f.rootId]

	rProgress.mu.Lock()
	rProgress.TransferredBytes += int64(len(payload))
	rProgress.mu.Unlock()

	if time.Since(rProgress.LastEmit) >= time.Second {
		p.emit(p.ctx, "receiving-progress", map[string]string{
			"id":            rProgress.RootID,
			"file":          p.rootEntries[rProgress.RootID].Name,
			"totalBytes":    strconv.FormatInt(rProgress.TotalBytes, 10),
			"totalReceived": strconv.FormatInt(rProgress.TransferredBytes, 10),
		})
		rProgress.LastEmit = time.Now()
	}

	//check if all chunks received

	complete := false

	if f.receivedCount == f.totalChunks {
		complete = true
	}

	if complete {
		//log.Printf("File: %v is received successfully\n", fileName)
		fileInfo, err := f.file.Stat()
		if err != nil {
			log.Printf("Error getting file size %v\n", err)
		}

		err = f.file.Truncate(fileInfo.Size())

		if err != nil {
			log.Printf("Error truncating file %v: %v", f.fileMeta.Path, err)
			return
		}

		err = f.file.Sync()

		if err != nil {
			log.Printf("Error syncing file %v: %v", f.fileMeta.Path, err)
			return
		}

		err = f.file.Sync()
		if err != nil {
			log.Printf("Error syncing file %v: %v", f.fileMeta.Path, err)
			return
		}

		_ = f.file.Close()

		log.Printf("File received %v\n", f.path)

		if rProgress.TotalBytes == rProgress.TransferredBytes {
			p.forgetCreated(rProgress.RootID)
			for _, fn := range p.fileReceivedListeners {
				fn(p.peer.ID, rProgress.RootID, p.rootEntries[rProgress.RootID].Name)
			}
		}

		// Keep the entry, marked done, so a late duplicate chunk is ignored
		// rather than treated as a chunk for an unknown file.
		f.done = true
		f.receivedChunks = nil
	}
}

func (p *PeerSession) GetPeerInfo() discovery.Peer {
	return p.peer
}

func (p *PeerSession) handleDisconnect(err error) {
	//log.Printf("Peer disconnected during reading %v %v\n", p.peer.Name, err)

	if p.onDisconnected != nil {
		log.Printf("Peer On Disconnected Provided: %v\n", p.peer.Name)
		p.onDisconnected(p.peer)
	}

	if p.onError != nil && err != io.EOF {
		p.onError(err)
	}
}

func (p *PeerSession) handleHandshake(msg *pb.Message, payload []byte, path string) {
	handshake := msg.GetHandshake()
	if err := validateHandshake(handshake); err != nil {
		p.protocolError(err)
		return
	}
	if msg.GetId() == "" {
		p.protocolError(protocolErrorf("handshake without a transfer id"))
		return
	}
	roots := handshake.GetRoots()
	chunkSize := int64(handshake.GetChunkSize())

	rootIDs := make([]string, 0, len(roots))
	p.incomingMu.Lock()
	for _, rootEntry := range roots {
		p.rootEntries[rootEntry.GetId()] = rootEntry
		rootIDs = append(rootIDs, rootEntry.GetId())

		for _, file := range rootEntry.Files {
			incomingFileId := getIncomingFileId(msg.GetId(), rootEntry.GetId(), file.GetId())
			p.incoming[incomingFileId] = &chunkedFile{
				totalChunks:    (file.GetSize() + chunkSize - 1) / chunkSize,
				chunkSize:      int(chunkSize),
				fileMeta:       file,
				receivedCount:  0,
				receivedChunks: make(map[int]bool),
				status:         "Initiated",
				lastEmit:       time.Now(),
				rootId:         rootEntry.GetId(),
			}
		}
	}

	p.incomingMu.Unlock()

	p.allowMu.Lock()
	p.transferRoots[msg.GetId()] = rootIDs
	p.allowMu.Unlock()

	if p.onFileOffer != nil {
		p.onFileOffer(p.peer.ID, msg.GetId(), roots, handshake.GetTotalSize())
	}
}

// AllowRoots records which roots of an offer the user accepted. Call it
// before telling the sender, so the first chunk is already allowed. With
// all set, every root of the transfer is accepted.
func (p *PeerSession) AllowRoots(transferId string, all bool, rootIds []string) {
	p.allowMu.Lock()
	defer p.allowMu.Unlock()
	offered := p.transferRoots[transferId]
	inOffer := make(map[string]bool, len(offered))
	for _, id := range offered {
		inOffer[id] = true
	}
	if all {
		rootIds = offered
	}
	for _, id := range rootIds {
		if inOffer[id] {
			p.allowedRoots[id] = true
		}
	}
	delete(p.transferRoots, transferId)
}

func (p *PeerSession) isRootAllowed(rootId string) bool {
	p.allowMu.Lock()
	defer p.allowMu.Unlock()
	return p.allowedRoots[rootId]
}

// protocolError reports a fatal problem with the incoming stream and closes
// the connection. The read loop then ends and the disconnect handlers clean
// up any partial downloads.
func (p *PeerSession) protocolError(err error) {
	log.Printf("Closing connection to %v: %v\n", p.peer.Name, err)
	if p.onError != nil {
		p.onError(err)
	}
	if p.conn != nil {
		_ = p.conn.Close()
	}
}

func getIncomingFileId(transferId string, rootId string, fileId string) string {
	return fmt.Sprintf("%v|%v|%v", transferId, rootId, fileId)
}

func (p *PeerSession) waitForPermission(transferId string) <-chan *pb.Control {
	p.mu.Lock()
	defer p.mu.Unlock()
	ch := make(chan *pb.Control, 1)
	p.fileSendingPermissions[transferId] = ch
	return ch
}

// forgetPermission stops waiting for a reply to transferId.
func (p *PeerSession) forgetPermission(transferId string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.fileSendingPermissions, transferId)
}

func (p *PeerSession) reportTransferError(transferId string, rootEntry *pb.RootEntry, err error) {
	if p.onTransferError != nil {
		p.onTransferError(p.peer.ID, transferId, rootEntry.GetId(), rootEntry.GetName(), err)
	}
}

// getRootEntriesFromFilePaths builds the offer for paths and returns, per
// root ID, the local path it was read from.
func getRootEntriesFromFilePaths(paths []string) ([]*pb.RootEntry, map[string]string) {
	var rootEntries []*pb.RootEntry
	rootPaths := make(map[string]string, len(paths))
	for _, path := range paths {
		rootEntry, err := getRootEntryFromPath(path)
		if err != nil {
			log.Printf("Error getting file info: %v\n", err)
			continue
		}

		rootPaths[rootEntry.GetId()] = path
		rootEntries = append(rootEntries, rootEntry)
	}

	return rootEntries, rootPaths
}

func getRootEntryFromPath(path string) (*pb.RootEntry, error) {
	fileInfo, err := os.Stat(path)

	if err != nil {
		log.Printf("Error stating file %v: %v", path, err)
		return nil, err
	}

	rootId := uuid.NewString()

	if !fileInfo.IsDir() {
		fileName := filepath.Base(path)
		fileId := fmt.Sprintf("%v_%v", filepath.Base(path), time.Now().UnixNano())
		fileSize := fileInfo.Size()

		return &pb.RootEntry{
			Id:   rootId,
			Name: fileName,
			Type: pb.RootEntryType_ROOT_ENTRY_TYPE_FILE,
			Size: fileSize,
			Files: []*pb.FileMeta{{
				Id:   fileId,
				Path: fileName,
				Size: fileSize},
			},
		}, nil
	}

	rootEntry := &pb.RootEntry{
		Id:    rootId,
		Name:  filepath.Base(path),
		Type:  pb.RootEntryType_ROOT_ENTRY_TYPE_DIRECTORY,
		Files: []*pb.FileMeta{},
	}

	root := path
	var totalSize int64 = 0

	err = filepath.Walk(root, func(dirPath string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		if info.IsDir() {
			return nil
		}

		relativePath, err := filepath.Rel(root, dirPath)

		if err != nil {
			return err
		}

		rootEntry.Files = append(rootEntry.Files, &pb.FileMeta{
			Id:   fmt.Sprintf("%v_%v", filepath.Base(relativePath), time.Now().UnixNano()),
			Path: relativePath,
			Size: info.Size(),
		})
		totalSize += info.Size()

		return nil
	})

	rootEntry.Size = totalSize

	return rootEntry, err
}
