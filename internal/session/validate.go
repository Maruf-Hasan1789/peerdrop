package session

import (
	"errors"
	"fmt"

	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
)

// Limits on what a sender may announce in one handshake.
const (
	minChunkSize        = 4 << 10
	maxChunkSize        = 16 << 20
	maxRootsPerTransfer = 10_000
	maxFilesPerTransfer = 200_000
)

// ErrProtocol marks a message that breaks the transfer protocol. The
// connection is closed when one is received.
var ErrProtocol = errors.New("protocol violation")

func protocolErrorf(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrProtocol}, args...)...)
}

// validateHandshake checks a file offer before anything is registered or
// shown to the user: sizes are sane and add up, IDs are unique, and every
// name and path can be saved safely.
func validateHandshake(h *pb.Handshake) error {
	if h == nil {
		return protocolErrorf("empty handshake")
	}
	cs := int64(h.GetChunkSize())
	if cs < minChunkSize || cs > maxChunkSize {
		return protocolErrorf("chunk size %d outside %d..%d", cs, minChunkSize, maxChunkSize)
	}
	roots := h.GetRoots()
	if len(roots) == 0 || len(roots) > maxRootsPerTransfer {
		return protocolErrorf("%d roots", len(roots))
	}

	var total int64
	files := 0
	rootIDs := make(map[string]bool, len(roots))
	for _, r := range roots {
		if r.GetId() == "" || rootIDs[r.GetId()] {
			return protocolErrorf("missing or duplicate root id %q", r.GetId())
		}
		rootIDs[r.GetId()] = true
		if _, err := SanitizeRootName(r.GetName()); err != nil {
			return protocolErrorf("root %q: %v", r.GetName(), err)
		}

		isDir := r.GetType() == pb.RootEntryType_ROOT_ENTRY_TYPE_DIRECTORY
		if !isDir && r.GetType() != pb.RootEntryType_ROOT_ENTRY_TYPE_FILE {
			return protocolErrorf("root %q has unknown type %v", r.GetName(), r.GetType())
		}
		if !isDir && len(r.GetFiles()) != 1 {
			return protocolErrorf("file root %q lists %d files", r.GetName(), len(r.GetFiles()))
		}

		files += len(r.GetFiles())
		if files > maxFilesPerTransfer {
			return protocolErrorf("more than %d files", maxFilesPerTransfer)
		}

		var rootSize int64
		fileIDs := make(map[string]bool, len(r.GetFiles()))
		for _, f := range r.GetFiles() {
			if f.GetId() == "" || fileIDs[f.GetId()] {
				return protocolErrorf("missing or duplicate file id %q in %q", f.GetId(), r.GetName())
			}
			fileIDs[f.GetId()] = true
			if f.GetSize() < 0 {
				return protocolErrorf("negative size for %q", f.GetPath())
			}
			if isDir {
				if _, err := SanitizeRelPath(f.GetPath()); err != nil {
					return protocolErrorf("path %q in %q: %v", f.GetPath(), r.GetName(), err)
				}
			}
			rootSize += f.GetSize()
			if rootSize < 0 {
				return protocolErrorf("size overflow in %q", r.GetName())
			}
		}
		if rootSize != r.GetSize() {
			return protocolErrorf("root %q announces %d bytes but its files add up to %d", r.GetName(), r.GetSize(), rootSize)
		}
		total += rootSize
		if total < 0 {
			return protocolErrorf("total size overflow")
		}
	}
	if total != h.GetTotalSize() {
		return protocolErrorf("announced total %d but roots add up to %d", h.GetTotalSize(), total)
	}
	return nil
}

// validateChunk checks that a chunk lands exactly where the handshake said
// chunk number index of this file must go, with the expected length.
func (f *chunkedFile) validateChunk(c *pb.Chunk, payloadLen int) error {
	idx := int64(c.GetIndex())
	if idx < 0 || idx >= f.totalChunks {
		return protocolErrorf("chunk %d of %q outside 0..%d", idx, f.fileMeta.GetPath(), f.totalChunks-1)
	}
	offset := idx * int64(f.chunkSize)
	if c.GetOffset() != offset {
		return protocolErrorf("chunk %d of %q at offset %d, want %d", idx, f.fileMeta.GetPath(), c.GetOffset(), offset)
	}
	want := f.fileMeta.GetSize() - offset
	if want > int64(f.chunkSize) {
		want = int64(f.chunkSize)
	}
	if int64(payloadLen) != want || c.GetSize() != want {
		return protocolErrorf("chunk %d of %q has %d bytes (declared %d), want %d",
			idx, f.fileMeta.GetPath(), payloadLen, c.GetSize(), want)
	}
	return nil
}
