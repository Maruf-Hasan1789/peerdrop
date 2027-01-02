//go:build unix

package main

import (
	"context"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReadingLocalSend(t *testing.T) {
	question, done, rest, err := scan("R Mac\r\n  Files (1, 5 MB):\r\n  Accept? Y/N/P (P = accept and pair)\r\nnext")
	if !question || done || err != nil || rest != "\r\nnext" {
		t.Errorf("question: %v %v %v %q", question, done, err, rest)
	}
	for text, ok := range map[string]bool{
		"R Mac: Received 1 file (1.0 GB, took 9s)\r\n":            true,
		"R Mac: Received 1000 files (4 MB, took 1s)\r\n":          true,
		"R Mac: Received 999 files (4 MB, took 1s), 1 failed\r\n": false,
		"R Mac: Cancelled by sender (3 of 9 files received)\r\n":  false,
	} {
		if _, done, _, err := scan(text); !done || (err == nil) != ok {
			t.Errorf("%q: done %v, %v", text, done, err)
		}
	}
	// Half a line is not the end yet.
	if _, done, _, _ := scan("R Mac: Received 1 file (1.0 GB, took"); done {
		t.Error("done too early")
	}
}

func TestVerdict(t *testing.T) {
	for _, tt := range []struct {
		p, l []float64
		want string
	}{
		{[]float64{1, 1.1, 1.2}, []float64{2, 2.2, 2.4}, "PeerDrop was faster: 2.00"},
		{[]float64{2, 2.2, 2.4}, []float64{1, 1.1, 1.2}, "LocalSend was faster: 2.00"},
		{[]float64{1, 1.1, 2.1}, []float64{2, 2.2, 2.4}, "No clear"},
		{[]float64{1}, []float64{5}, "No clear"},
	} {
		if got := verdict(tt.p, tt.l); !strings.HasPrefix(got, tt.want) {
			t.Errorf("%v, %v: %s", tt.p, tt.l, got)
		}
	}
	if m := median([]float64{4, 1, 3, 2}); m != 2.5 {
		t.Errorf("median %v", m)
	}
}

// TestPeerDropIsMeasured runs both halves of a PeerDrop transfer.
func TestPeerDropIsMeasured(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, tests, err := createTests(t.TempDir(), options{sizeMB: 8, files: 50})
	if err != nil {
		t.Fatal(err)
	}
	watch := &stopwatch{dir: t.TempDir()}
	id, port, err := servePeerDrop(ctx, watch.dir, watch.done)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler(watch, info{}))
	defer server.Close()
	for _, tt := range tests {
		var r result
		if err := call(ctx, "POST", server.URL+"/arm", nil, &r); err != nil {
			t.Fatal(err)
		}
		if err := sendPeerDrop(ctx, net.IPv4(127, 0, 0, 1), id, port, tt.path); err != nil {
			t.Fatal(err)
		}
		if err := call(ctx, "POST", server.URL+"/result", nil, &r); err != nil {
			t.Fatal(err)
		}
		if r.Seconds <= 0 || r.Files != tt.files || r.Fingerprint != tt.fingerprint {
			t.Errorf("%s: %+v", tt.name, r)
		}
	}
}
