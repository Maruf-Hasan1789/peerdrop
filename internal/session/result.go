package session

import (
	"errors"
	"runtime"
	"syscall"

	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
)

// Why a transfer of one item failed. SendFailed and ReceiveFailed report one
// of these, possibly wrapped.
var (
	// ErrFileChanged: a file got shorter after it was offered.
	ErrFileChanged = errors.New("file changed while sending")
	// ErrDiskFull: there is no space left on the receiving device.
	ErrDiskFull = errors.New("disk full")
	// ErrDamaged: a received file does not match what was sent.
	ErrDamaged = errors.New("file arrived damaged")
	// ErrConnectionLost: the connection ended before the item was finished.
	ErrConnectionLost = errors.New("connection lost")
	// ErrUnreadable: the sending device cannot read a file.
	ErrUnreadable = errors.New("file cannot be read")
	// ErrCancelled: the user of this device cancelled.
	ErrCancelled = errors.New("cancelled")
	// ErrPeerCancelled: the user of the other device cancelled.
	ErrPeerCancelled = errors.New("cancelled by the other device")
	// ErrPeerFailed: the other device could not finish, without saying why.
	ErrPeerFailed = errors.New("the other device reported a problem")
)

// statusError turns a failure reported by the peer into an error.
func statusError(status pb.RootStatus) error {
	switch status {
	case pb.RootStatus_ROOT_STATUS_DISK_FULL:
		return ErrDiskFull
	case pb.RootStatus_ROOT_STATUS_DAMAGED:
		return ErrDamaged
	case pb.RootStatus_ROOT_STATUS_UNREADABLE:
		return ErrUnreadable
	case pb.RootStatus_ROOT_STATUS_CANCELLED:
		return ErrPeerCancelled
	default:
		return ErrPeerFailed
	}
}

// peerError is a failure the peer reported, so it need not be told.
type peerError struct{ error }

func (e peerError) Unwrap() error { return e.error }

// errorStatus is what to tell the peer about a failure on this side.
func errorStatus(err error) pb.RootStatus {
	switch {
	case errors.Is(err, ErrDiskFull):
		return pb.RootStatus_ROOT_STATUS_DISK_FULL
	case errors.Is(err, ErrDamaged):
		return pb.RootStatus_ROOT_STATUS_DAMAGED
	case errors.Is(err, ErrFileChanged), errors.Is(err, ErrUnreadable):
		return pb.RootStatus_ROOT_STATUS_UNREADABLE
	case errors.Is(err, ErrCancelled):
		return pb.RootStatus_ROOT_STATUS_CANCELLED
	default:
		return pb.RootStatus_ROOT_STATUS_FAILED
	}
}

// diskError marks err as ErrDiskFull if that is what it means.
func diskError(err error) error {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return err
	}
	full := errno == syscall.ENOSPC || errno == syscall.EDQUOT
	if runtime.GOOS == "windows" {
		const handleDiskFull, diskFull = 39, 112
		full = errno == handleDiskFull || errno == diskFull
	}
	if full {
		return errors.Join(ErrDiskFull, err)
	}
	return err
}

// sendResult reports the end of a root to the peer. It does not wait: the
// read loop calls it, and must keep reading while a large chunk is being
// written, or two devices sending to each other could block for good.
func (s *PeerSession) sendResult(item Item, status pb.RootStatus) {
	go func() {
		_ = s.Send(&pb.Message{
			Version: int32(pb.Protocol_VERSION_V3),
			Type:    pb.MessageType_MESSAGE_TYPE_RESULT,
			Id:      item.TransferID,
			Payload: &pb.Message_Result{Result: &pb.RootResult{RootId: item.ID, Status: status}},
		}, nil)
	}()
}
