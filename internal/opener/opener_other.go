//go:build !darwin && !windows

package opener

import (
	"context"
	"log/slog"
	"net/url"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/godbus/dbus/v5"
)

func open(path string) error {
	if usePortal() {
		return callPortal("OpenFile", path)
	}
	cmd := exec.Command("xdg-open", path)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }() // may last as long as the program
	return nil
}

func show(path string) error {
	if usePortal() {
		return callPortal("OpenDirectory", path) // the folder that contains it
	}
	err := showItems(path)
	if err == nil {
		return nil
	}
	slog.Debug("no file manager to select a file with, opening its folder", "err", err)
	return open(filepath.Dir(path))
}

// showItems asks the file manager to select path.
func showItems(path string) error {
	conn, err := dbus.SessionBus()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	uri := (&url.URL{Scheme: "file", Path: path}).String()
	return conn.Object("org.freedesktop.FileManager1", "/org/freedesktop/FileManager1").
		CallWithContext(ctx, "org.freedesktop.FileManager1.ShowItems", 0, []string{uri}, "").Err
}
