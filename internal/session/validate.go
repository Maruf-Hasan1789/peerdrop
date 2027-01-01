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

		if !isDir && len(r.GetEmptyFolders()) != 0 {
			return protocolErrorf("file root %q lists folders", r.GetName())
		}

		files += len(r.GetFiles()) + len(r.GetEmptyFolders())
		if files > maxFilesPerTransfer {
			return protocolErrorf("more than %d files", maxFilesPerTransfer)
		}
		for _, f := range r.GetEmptyFolders() {
			if _, err := SanitizeRelPath(f); err != nil {
				return protocolErrorf("folder %q in %q: %v", f, r.GetName(), err)
			}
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

// validateChunk checks that a chunk continues the file where the last one
// ended and stays within its announced size.
func (f *incomingFile) validateChunk(c *pb.Chunk, payloadLen int) error {
	switch {
	case c.GetOffset() != f.next:
		return protocolErrorf("chunk of %q at offset %d, want %d", f.meta.GetPath(), c.GetOffset(), f.next)
	case payloadLen == 0:
		return protocolErrorf("empty chunk of %q", f.meta.GetPath())
	case int64(payloadLen) > f.meta.GetSize()-f.next:
		return protocolErrorf("chunk of %q goes past its size of %d", f.meta.GetPath(), f.meta.GetSize())
	}
	return nil
}
