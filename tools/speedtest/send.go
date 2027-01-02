//go:build unix

package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type options struct {
	to, cli, out        string
	runs, sizeMB, files int
}

// test is one set of files that both apps send.
type test struct {
	name, path  string
	bytes       int64
	files       int
	fingerprint string
}

const (
	network   = "Network"
	peerDrop  = "PeerDrop"
	localSend = "LocalSend"
)

// order says who goes first in a round. Alternating spreads changes of the
// network evenly.
func order(round int) []string {
	if round%2 == 0 {
		return []string{network, peerDrop, localSend}
	}
	return []string{network, localSend, peerDrop}
}

func send(ctx context.Context, o options) error {
	ip := net.ParseIP(o.to)
	if ip == nil {
		return fmt.Errorf("%q is not an IP address", o.to)
	}
	version, err := localSendVersion(o.cli)
	if err != nil {
		return err
	}
	control := "http://" + net.JoinHostPort(ip.String(), strconv.Itoa(controlPort))
	var other info
	if err := call(ctx, "GET", control+"/info", nil, &other); err != nil {
		return fmt.Errorf("cannot reach the other computer; is \"speedtest receive\" running there? %w", err)
	}
	if other.LocalSend != version {
		return fmt.Errorf("LocalSend is %s here and %s there; use the same version", version, other.LocalSend)
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	base, err := os.MkdirTemp(home, "speedtest-send-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(base)
	settings := filepath.Join(base, "settings")
	if err := os.Mkdir(settings, 0700); err != nil {
		return err
	}
	fmt.Println("Creating the test files...")
	warmUp, tests, err := createTests(base, o)
	if err != nil {
		return err
	}

	measure := func(app string, t test) (result, error) {
		var r result
		if app == network {
			err := call(ctx, "POST", control+"/network", io.LimitReader(rand.NewChaCha8([32]byte{}), t.bytes), &r)
			return r, err
		}
		if err := call(ctx, "POST", control+"/arm", nil, &r); err != nil {
			return r, err
		}
		var err error
		if app == peerDrop {
			err = sendPeerDrop(ctx, ip, other.PeerDropID, other.PeerDropPort, t.path)
		} else {
			err = sendLocalSend(ctx, o.cli, ip, settings, t.path)
		}
		if err != nil {
			return r, err
		}
		if err := call(ctx, "POST", control+"/result", nil, &r); err != nil {
			return r, err
		}
		if r.Fingerprint != t.fingerprint {
			return r, fmt.Errorf("the received files differ from the originals (%d of %d files)", r.Files, t.files)
		}
		return r, nil
	}

	// Not counted. LocalSend pairs the two computers here.
	for _, app := range order(0)[1:] {
		if _, err := measure(app, warmUp); err != nil {
			return fmt.Errorf("%s, warming up: %w", app, err)
		}
	}

	out, err := os.Create(o.out)
	if err != nil {
		return err
	}
	defer out.Close()
	table := csv.NewWriter(out)
	_ = table.Write([]string{"test", "round", "app", "seconds", "seconds_until_on_disk", "bytes"})
	var report strings.Builder
	fmt.Fprintf(&report, "\nFrom: %s\nTo:   %s\nLocalSend %s, %d runs each, all files verified\n", system(), other.System, version, o.runs)
	for _, t := range tests {
		times, disk := map[string][]float64{}, map[string][]float64{}
		for round := range o.runs {
			for _, app := range order(round) {
				r, err := measure(app, t)
				if err != nil {
					return fmt.Errorf("%s, %s, round %d: %w", app, t.name, round+1, err)
				}
				fmt.Printf("%s, round %d: %-9s %8.3f s\n", t.name, round+1, app, r.Seconds)
				times[app] = append(times[app], r.Seconds)
				onDisk := "" // unknown
				if r.DiskSeconds > 0 {
					disk[app] = append(disk[app], r.DiskSeconds)
					onDisk = fmt.Sprintf("%.4f", r.DiskSeconds)
				}
				_ = table.Write([]string{t.name, strconv.Itoa(round + 1), app,
					fmt.Sprintf("%.4f", r.Seconds), onDisk, strconv.FormatInt(t.bytes, 10)})
				table.Flush()
			}
		}
		report.WriteString(summary(t, times, disk))
	}
	fmt.Print(report.String())
	fmt.Println("\nEvery run is in", o.out)
	return errors.Join(table.Error(), ctx.Err())
}

// createTests creates the files below dir.
func createTests(dir string, o options) (warmUp test, tests []test, err error) {
	const small = 4 << 10
	sets := []struct {
		name  string
		files int
		size  int64
	}{
		{"Warm-up", 20, 256 << 10},
		{fmt.Sprintf("One file of %d MB", o.sizeMB), 1, int64(o.sizeMB) << 20},
		{fmt.Sprintf("Folder with %d files of 4 KB", o.files), o.files, small},
	}
	for i, set := range sets {
		parent := filepath.Join(dir, strconv.Itoa(i))
		t := test{name: set.name, files: set.files, bytes: int64(set.files) * set.size}
		if set.files == 1 {
			t.path = filepath.Join(parent, "big.bin")
			if err = os.Mkdir(parent, 0700); err == nil {
				err = writeRandom(t.path, set.size)
			}
		} else {
			t.path = filepath.Join(parent, "folder")
			err = os.MkdirAll(t.path, 0700)
			for n := 0; n < set.files && err == nil; n++ {
				err = writeRandom(filepath.Join(t.path, fmt.Sprintf("%06d.bin", n)), set.size)
			}
		}
		if err == nil {
			t.fingerprint, _, err = fingerprint(parent)
		}
		if err != nil {
			return test{}, nil, err
		}
		tests = append(tests, t)
	}
	return tests[0], tests[1:], nil
}

// summary is the result of one test as a Markdown table.
func summary(t test, times, disk map[string][]float64) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n## %s\n\n| | Median | Fastest | Slowest | Speed | Until on disk |\n|---|---|---|---|---|---|\n", t.name)
	for _, app := range order(0) {
		s, onDisk := times[app], "-"
		if len(disk[app]) > 0 {
			onDisk = fmt.Sprintf("%.3f s", median(disk[app]))
		}
		fmt.Fprintf(&b, "| %s | %.3f s | %.3f s | %.3f s | %.1f MB/s | %s |\n",
			app, median(s), slices.Min(s), slices.Max(s), float64(t.bytes)/1e6/median(s), onDisk)
	}
	fmt.Fprintf(&b, "\n%s\n", verdict(times[peerDrop], times[localSend]))
	return b.String()
}

// verdict only names a winner if its slowest run beat the fastest of the other.
func verdict(p, l []float64) string {
	name, fast, slow := peerDrop, p, l
	if median(l) < median(p) {
		name, fast, slow = localSend, l, p
	}
	if len(p) < 3 || slices.Max(fast) >= slices.Min(slow) {
		return "No clear difference: the runs overlap, or there are too few."
	}
	return fmt.Sprintf("%s was faster: %.2f times the speed.", name, median(slow)/median(fast))
}

func median(s []float64) float64 {
	s = slices.Sorted(slices.Values(s))
	n := len(s)
	return (s[(n-1)/2] + s[n/2]) / 2
}

// call asks the receiving half for something.
func call(ctx context.Context, method, url string, body io.Reader, answer any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(answer); err != nil {
		return err
	}
	if r, ok := answer.(*result); ok && r.Error != "" {
		return errors.New(r.Error)
	}
	return nil
}
