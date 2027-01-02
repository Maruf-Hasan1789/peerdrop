//go:build unix

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// info tells the sending half what it is talking to.
type info struct {
	PeerDropID   string
	PeerDropPort int
	LocalSend    string // version
	System       string
}

// result is one measured transfer.
type result struct {
	Seconds     float64 // until the app said that everything was received
	DiskSeconds float64 // until it was also written to the disk; 0 if unknown
	Files       int
	Fingerprint string
	Error       string
}

// stopwatch measures one transfer at a time, in the same way for both apps.
type stopwatch struct {
	dir string

	mu    sync.Mutex
	start time.Time
	end   time.Time
	disk  time.Time
	err   error
	ended chan struct{} // closed when the app is done; nil if nothing is measured
}

// arm prepares for the next transfer. The clock starts when the app creates
// the first file or folder.
func (w *stopwatch) arm() error {
	if err := empty(w.dir); err != nil {
		return err
	}
	flushDisk() // so that the last transfer does not slow down this one
	w.mu.Lock()
	defer w.mu.Unlock()
	w.start, w.end, w.disk, w.err = time.Time{}, time.Time{}, time.Time{}, nil
	w.ended = make(chan struct{})
	go w.watch(w.ended)
	return nil
}

func (w *stopwatch) watch(ended chan struct{}) {
	for {
		if f, err := os.Open(w.dir); err == nil {
			names, _ := f.Readdirnames(1)
			_ = f.Close()
			if len(names) > 0 {
				break
			}
		}
		select {
		case <-ended:
			return
		case <-time.After(time.Millisecond):
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ended == ended {
		w.start = time.Now()
	}
}

// done is called when an app reports that it has received everything.
func (w *stopwatch) done(err error) {
	now := time.Now()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ended == nil || !w.end.IsZero() {
		return
	}
	w.end, w.err = now, err
	if flushDisk() {
		w.disk = time.Now()
	}
	close(w.ended)
}

// result waits for the transfer to end and checks what arrived.
func (w *stopwatch) result(ctx context.Context) result {
	w.mu.Lock()
	ended := w.ended
	w.mu.Unlock()
	if ended == nil {
		return result{Error: "nothing is being measured"}
	}
	select {
	case <-ended:
	case <-time.After(30 * time.Second): // the sender has finished already
		return result{Error: "the receiving app never reported the end"}
	case <-ctx.Done():
		return result{Error: ctx.Err().Error()}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ended = nil
	switch {
	case w.err != nil:
		return result{Error: w.err.Error()}
	case w.start.IsZero():
		return result{Error: "the transfer was too short to measure"}
	}
	r := result{Seconds: w.end.Sub(w.start).Seconds()}
	if !w.disk.IsZero() {
		r.DiskSeconds = w.disk.Sub(w.start).Seconds()
	}
	var err error
	if r.Fingerprint, r.Files, err = fingerprint(w.dir); err != nil {
		r.Error = err.Error()
	}
	return r
}

// flushDisk writes everything to the disk, and reports whether it can tell
// when that is finished. Only Linux waits for it.
func flushDisk() bool {
	return exec.Command("sync").Run() == nil && runtime.GOOS == "linux"
}

func receive(ctx context.Context, cli, parent string) error {
	version, err := localSendVersion(cli)
	if err != nil {
		return err
	}
	if parent == "" {
		// Not the system's temporary folder, which can be in memory.
		if parent, err = os.UserHomeDir(); err != nil {
			return err
		}
	}
	base, err := os.MkdirTemp(parent, "speedtest-received-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(base)
	files, settings := filepath.Join(base, "files"), filepath.Join(base, "settings")
	for _, dir := range []string{files, settings} {
		if err := os.Mkdir(dir, 0700); err != nil {
			return err
		}
	}

	watch := &stopwatch{dir: files}
	id, port, err := servePeerDrop(ctx, files, watch.done)
	if err != nil {
		return err
	}
	if err := serveLocalSend(ctx, cli, files, settings, watch.done); err != nil {
		return err
	}
	server := &http.Server{
		Addr:              fmt.Sprint(":", controlPort),
		Handler:           handler(watch, info{PeerDropID: id, PeerDropPort: port, LocalSend: version, System: system()}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	context.AfterFunc(ctx, func() { _ = server.Close() })
	fmt.Println("Ready. While this runs, it accepts files from anyone on the network into a")
	fmt.Println("temporary folder. On the other computer, start: speedtest send -to <IP address of this one>")
	fmt.Println("Press Ctrl+C to stop.")
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// handler is how the sending half controls the measurement.
func handler(watch *stopwatch, about info) http.Handler {
	reply := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	mux := http.NewServeMux()
	mux.HandleFunc("GET /info", func(w http.ResponseWriter, _ *http.Request) { reply(w, about) })
	mux.HandleFunc("POST /arm", func(w http.ResponseWriter, _ *http.Request) {
		r := result{}
		if err := watch.arm(); err != nil {
			r.Error = err.Error()
		}
		reply(w, r)
	})
	mux.HandleFunc("POST /result", func(w http.ResponseWriter, r *http.Request) { reply(w, watch.result(r.Context())) })
	// What the network can do: bytes that are neither encrypted nor saved.
	mux.HandleFunc("POST /network", func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		_, err := io.CopyBuffer(struct{ io.Writer }{io.Discard}, r.Body, make([]byte, 512<<10))
		out := result{Seconds: time.Since(start).Seconds()}
		if err != nil {
			out.Error = err.Error()
		}
		reply(w, out)
	})
	return mux
}

func system() string {
	out, _ := exec.Command("uname", "-srm").Output()
	return string(out[:max(0, len(out)-1)])
}
