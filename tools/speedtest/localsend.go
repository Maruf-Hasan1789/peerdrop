//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/creack/pty"
)

// This drives the official LocalSend CLI. It shares its core with the LocalSend
// app, but sends one file at a time, and the app two. It gets its own settings folder, so the user's devices
// and settings stay as they are.

var (
	// escapes are the color and cursor codes in the output.
	escapes = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")
	// localSendDone is what the receiving CLI prints after a transfer.
	localSendDone   = regexp.MustCompile(`: Received \d+ files? \([^\r\n]*\)([^\r\n]*)\r?\n`)
	localSendFailed = regexp.MustCompile(`: (Cancelled by sender[^\r\n]*)\r?\n`)
)

const localSendQuestion = "(P = accept and pair)"

// scan looks for the next thing of interest in the output of the receiving
// CLI, and returns what is left to read after it.
func scan(text string) (question, done bool, rest string, err error) {
	if i := strings.Index(text, localSendQuestion); i >= 0 {
		return true, false, text[i+len(localSendQuestion):], nil
	}
	if m := localSendDone.FindStringSubmatchIndex(text); m != nil {
		if extra := text[m[2]:m[3]]; strings.Contains(extra, "failed") {
			err = errors.New("LocalSend could not save every file")
		}
		return false, true, text[m[1]:], err
	}
	if m := localSendFailed.FindStringSubmatchIndex(text); m != nil {
		return false, true, text[m[1]:], errors.New("LocalSend: " + text[m[2]:m[3]])
	}
	return false, false, text, nil
}

func localSendVersion(cli string) (string, error) {
	out, err := exec.Command(cli, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("cannot run the LocalSend CLI (%w); install it with: brew install localsend-cli", err)
	}
	return strings.TrimSpace(strings.TrimPrefix(string(out), "localsend-cli")), nil
}

// serveLocalSend receives files into dir until ctx ends, and calls done after
// each transfer. The first sender is paired, as a user would do with P; the
// CLI then accepts its files without asking.
func serveLocalSend(ctx context.Context, cli, dir, settings string, done func(error)) error {
	if l, err := net.Listen("tcp", fmt.Sprint(":", localSendPort)); err != nil {
		return fmt.Errorf("port %d is taken; quit the LocalSend app first: %w", localSendPort, err)
	} else {
		_ = l.Close()
	}
	cmd := exec.CommandContext(ctx, cli, "--alias", "speedtest receiver", "--port", fmt.Sprint(localSendPort), "--destination", dir)
	cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+settings)
	// It asks its questions only in a terminal.
	terminal, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 50, Cols: 200})
	if err != nil {
		return fmt.Errorf("cannot start the LocalSend CLI: %w", err)
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		defer terminal.Close()
		text, buf := "", make([]byte, 32<<10)
		for {
			n, err := terminal.Read(buf)
			text = escapes.ReplaceAllString(text+string(buf[:n]), "")
			for {
				question, finished, rest, failure := scan(text)
				if question {
					_, _ = terminal.Write([]byte("p"))
				}
				if finished {
					done(failure)
				}
				if !question && !finished {
					break
				}
				text = rest
			}
			if len(text) > 64<<10 { // progress only; keep the end
				text = text[len(text)-4<<10:]
			}
			if err != nil {
				_ = cmd.Wait()
				return
			}
		}
	}()
	// Wait until it listens.
	for deadline := time.Now().Add(15 * time.Second); ; {
		c, err := net.DialTimeout("tcp", fmt.Sprint("127.0.0.1:", localSendPort), time.Second)
		if err == nil {
			_ = c.Close()
			return nil
		}
		select {
		case <-stopped:
			return errors.New("the LocalSend CLI stopped at once")
		case <-time.After(100 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return errors.New("the LocalSend CLI does not listen")
		}
	}
}

// sendLocalSend sends path and returns once the receiver has confirmed it.
func sendLocalSend(ctx context.Context, cli string, ip net.IP, settings, path string) error {
	// Another port than the default, so that both halves can run on one computer.
	cmd := exec.CommandContext(ctx, cli, "--alias", "speedtest sender", "--port", fmt.Sprint(localSendPort+1),
		"send", "--to", ip.String(), path)
	cmd.Env = append(os.Environ(), "XDG_CONFIG_HOME="+settings)
	out, err := cmd.CombinedOutput()
	if err != nil {
		lines := strings.Split(strings.TrimSpace(escapes.ReplaceAllString(string(out), "")), "\n")
		return fmt.Errorf("LocalSend: %w: %s", err, strings.Join(lines[max(0, len(lines)-3):], " | "))
	}
	return nil
}
