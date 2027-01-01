package session

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"testing"

	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
)

func TestFailuresKeepTheirMeaningOnTheOtherDevice(t *testing.T) {
	for _, want := range []error{ErrDiskFull, ErrDamaged, ErrUnreadable, ErrPeerFailed} {
		if got := statusError(errorStatus(fmt.Errorf("x: %w", want))); !errors.Is(got, want) {
			t.Errorf("%v became %v", want, got)
		}
	}
	if errorStatus(errors.New("anything")) != pb.RootStatus_ROOT_STATUS_FAILED {
		t.Error("an unknown error must still be reported as a failure")
	}
}

func TestDiskError(t *testing.T) {
	if err := diskError(&os.PathError{Op: "write", Err: os.ErrPermission}); errors.Is(err, ErrDiskFull) {
		t.Error("a permission problem was reported as a full disk")
	}
	if err := diskError(&os.PathError{Op: "write", Err: syscall.ENOSPC}); !errors.Is(err, ErrDiskFull) && os.PathSeparator == '/' {
		t.Error("a full disk was not recognized")
	}
}
