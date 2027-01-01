package opener

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
)

// fakePortal stands in for the desktop, and records what it is asked to open.
type fakePortal struct{ calls chan string }

func (p fakePortal) record(method string, fd dbus.UnixFD) (dbus.ObjectPath, *dbus.Error) {
	f := os.NewFile(uintptr(fd), "")
	defer f.Close()
	content, err := io.ReadAll(f)
	if err != nil {
		content = []byte("a folder")
	}
	p.calls <- method + ": " + string(content)
	return "/request", nil
}

func (p fakePortal) OpenFile(_ string, fd dbus.UnixFD, _ map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	return p.record("OpenFile", fd)
}

func (p fakePortal) OpenDirectory(_ string, fd dbus.UnixFD, _ map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	return p.record("OpenDirectory", fd)
}

func TestSnapUsesThePortal(t *testing.T) {
	daemon := exec.Command("dbus-daemon", "--session", "--nofork", "--print-address")
	out, err := daemon.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := daemon.Start(); err != nil {
		t.Skip("no dbus-daemon here:", err)
	}
	t.Cleanup(func() { _ = daemon.Process.Kill(); _ = daemon.Wait() })
	address, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	address = strings.TrimSpace(address)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", address)
	t.Setenv("SNAP_NAME", "peerdrop")

	desktop, err := dbus.Connect(address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { desktop.Close() })
	portal := fakePortal{make(chan string, 1)}
	if err := desktop.Export(portal, "/org/freedesktop/portal/desktop", "org.freedesktop.portal.OpenURI"); err != nil {
		t.Fatal(err)
	}
	if _, err := desktop.RequestName("org.freedesktop.portal.Desktop", 0); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(file, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		do         func(string) error
		path, want string
	}{
		{Open, file, "OpenFile: hello"},
		{Open, dir, "OpenFile: a folder"},
		{Show, file, "OpenDirectory: hello"},
	} {
		// The test's folder has a dot-free name, so it counts as a folder.
		if err := tt.do(tt.path); err != nil {
			t.Fatal(err)
		}
		if got := <-portal.calls; got != tt.want {
			t.Errorf("got %q, want %q", got, tt.want)
		}
	}
}
