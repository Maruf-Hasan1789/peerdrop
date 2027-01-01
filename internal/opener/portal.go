//go:build !darwin && !windows

package opener

import (
	"context"
	"os"
	"time"

	"github.com/godbus/dbus/v5"
)

// A snap cannot start other programs. It asks the desktop to do it, through
// the portal that is made for sandboxed apps.
func usePortal() bool { return os.Getenv("SNAP_NAME") == "peerdrop" }

// callPortal passes an open file to a method of the OpenURI portal. Passing the
// file itself, not its path, shows the portal that this app may access it.
func callPortal(method, path string) error {
	conn, err := dbus.SessionBus()
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return conn.Object("org.freedesktop.portal.Desktop", "/org/freedesktop/portal/desktop").
		CallWithContext(ctx, "org.freedesktop.portal.OpenURI."+method, 0,
			"", dbus.UnixFD(f.Fd()), map[string]dbus.Variant{}).Err
}
