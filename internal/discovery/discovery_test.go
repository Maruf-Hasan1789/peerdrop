package discovery

import (
	"context"
	"net"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Maruf-Hasan1789/peerdrop/internal/identity"
	"github.com/grandcat/zeroconf"
)

type log struct {
	mu     sync.Mutex
	events []string
}

func (l *log) add(e string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
}
func (l *log) OnPeerAdded(p Peer)   { l.add("+" + p.ID + " " + p.UserName) }
func (l *log) OnPeerRemoved(p Peer) { l.add("-" + p.ID) }
func (l *log) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.events
	l.events = nil
	return e
}

func expect(t *testing.T, l *log, want ...string) {
	t.Helper()
	if got := l.take(); !reflect.DeepEqual(got, want) {
		t.Errorf("observers got %q, want %q", got, want)
	}
}

func ip(s string) net.IP { return net.ParseIP(s) }

func TestPeersAreReportedOnceAndWhenTheyChange(t *testing.T) {
	d, l := New(Peer{ID: "me"}), &log{}
	d.AddObserver(l)
	now := time.Now()

	d.seen(Peer{ID: "me"}, now)
	expect(t, l)
	eren := Peer{ID: "a", UserName: "Eren", Port: 1, Addresses: []net.IP{ip("10.0.0.1"), ip("10.0.0.2")}}
	d.seen(eren, now)
	expect(t, l, "+a Eren")
	eren.Addresses = []net.IP{ip("10.0.0.2"), ip("10.0.0.1")}
	d.seen(eren, now)
	expect(t, l)
	eren.UserName = "Armin"
	d.seen(eren, now)
	expect(t, l, "+a Armin")
	eren.Port = 2 // restarted
	d.seen(eren, now)
	expect(t, l, "+a Armin")
	if p, _ := d.GetPeerById("a"); p.Port != 2 {
		t.Errorf("port %d, want the new one", p.Port)
	}
}

func TestSilentPeersAreRemovedUnlessConnected(t *testing.T) {
	d, l := New(Peer{ID: "me"}), &log{}
	d.AddObserver(l)
	connected := true
	d.InUse = func(id string) bool { return id == "busy" && connected }
	start := time.Now()
	for _, id := range []string{"busy", "gone", "here"} {
		d.seen(Peer{ID: id}, start)
	}
	d.seen(Peer{ID: "here"}, start.Add(time.Minute))
	l.take()

	d.expire(start.Add(30 * time.Second))
	expect(t, l, "-gone")
	connected = false
	d.expire(start.Add(30 * time.Second))
	expect(t, l, "-busy")
	if ps := d.GetPeers(); len(ps) != 1 || ps[0].ID != "here" {
		t.Errorf("left with %v", ps)
	}
	d.seen(Peer{ID: "gone", UserName: "x"}, start.Add(time.Minute))
	expect(t, l, "+gone x")
}

func TestRename(t *testing.T) {
	d := New(Peer{ID: "me", Name: "host", UserName: "Old"})
	d.SetUserName("New")
	d.SetUserName("Newer") // must not block without a reader
	if got := d.Self().UserName; got != "Newer" {
		t.Errorf("name %q", got)
	}
	d.SetUserName("")
	if got := d.Self().UserName; got != "host" {
		t.Errorf("empty name became %q, want the device name", got)
	}
}

// TestOnRealNetwork uses mDNS on this machine's network, so it only runs on
// request: PEERDROP_NET_TEST=1 go test ./internal/discovery -run RealNetwork -v
func TestOnRealNetwork(t *testing.T) {
	if os.Getenv("PEERDROP_NET_TEST") == "" {
		t.Skip("set PEERDROP_NET_TEST=1 to run")
	}
	before := runtime.NumGoroutine()
	device := func(name string, port int) (*Discovery, func()) {
		self, err := identity.New()
		if err != nil {
			t.Fatal(err)
		}
		d := New(Peer{ID: self.ID(), Name: name, UserName: name, Port: port, Version: "1"})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { d.Run(ctx); close(done) }()
		return d, func() { cancel(); <-done }
	}
	waitFor := func(what string, limit time.Duration, ok func() bool) {
		t.Helper()
		start := time.Now()
		for !ok() {
			if time.Since(start) > limit {
				t.Fatalf("%s: not within %v", what, limit)
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Logf("%s after %v", what, time.Since(start).Round(10*time.Millisecond))
	}
	a, stopA := device("peerdrop-test-a.local", 1001)
	b, stopB := device("peerdrop-test-b", 1002)
	name := func(d *Discovery, id string) string { p, _ := d.GetPeerById(id); return p.UserName }
	waitFor("found each other", 25*time.Second, func() bool {
		return name(a, b.Self().ID) != "" && name(b, a.Self().ID) != ""
	})
	b.SetUserName("Renamed")
	waitFor("new name", 5*time.Second, func() bool { return name(a, b.Self().ID) == "Renamed" })
	if testing.Short() {
		stopB()
		stopA()
		return
	}
	time.Sleep(scanTime + time.Second) // still there after another scan
	if name(a, b.Self().ID) == "" {
		t.Error("lost a device that is still there")
	}
	stopB()
	waitFor("noticed it left", silentFor+scanTime+5*time.Second, func() bool { return name(a, b.Self().ID) == "" })
	if name(a, a.Self().ID) != "" {
		t.Error("listed itself")
	}
	stopA()
	waitFor("cleaned up", 3*time.Second, func() bool { return runtime.NumGoroutine() <= before })
}

func TestHearingItself(t *testing.T) {
	self := Peer{ID: "me", Name: "here", Port: 5}
	d := New(self)
	d.seen(Peer{ID: "other", Port: 5}, time.Now())
	d.seen(Peer{ID: "me", Name: "a copy", Port: 6}, time.Now())
	if d.takeHeardSelf() {
		t.Error("mistook another device for this one")
	}
	d.seen(self, time.Now())
	if !d.takeHeardSelf() || d.takeHeardSelf() {
		t.Error("its own announcement must count once")
	}
}

// TestBlockedAnnouncementOnRealNetwork covers the first start on macOS: what
// is announced before the user allows local network access never gets out.
func TestBlockedAnnouncementOnRealNetwork(t *testing.T) {
	if os.Getenv("PEERDROP_NET_TEST") == "" {
		t.Skip("set PEERDROP_NET_TEST=1 to run")
	}
	real := announce
	t.Cleanup(func() { announce = real })
	var mu sync.Mutex
	calls := map[string]int{}
	announce = func(self Peer, ifaces []net.Interface) (*zeroconf.Server, error) {
		server, err := real(self, ifaces)
		mu.Lock()
		defer mu.Unlock()
		calls[self.Name]++
		if self.Name == "peerdrop-test-blocked" && calls[self.Name] == 1 && err == nil {
			server.Shutdown()
		}
		return server, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*scanTime+5*time.Second)
	defer cancel()
	blocked := New(Peer{ID: strings.Repeat("a", 32), Name: "peerdrop-test-blocked", Port: 1003, Version: "1"})
	working := New(Peer{ID: strings.Repeat("b", 32), Name: "peerdrop-test-working", Port: 1004, Version: "1"})
	var done sync.WaitGroup
	done.Go(func() { blocked.Run(ctx) })
	done.Go(func() { working.Run(ctx) })
	done.Wait()
	if _, ok := working.GetPeerById(blocked.Self().ID); !ok {
		t.Error("the blocked device was never found")
	}
	if calls["peerdrop-test-blocked"] != 2 || calls["peerdrop-test-working"] != 1 {
		t.Errorf("announced %v times, want blocked: 2 and working: 1", calls)
	}
}

func TestAnnouncedID(t *testing.T) {
	entry := func(text ...string) *zeroconf.ServiceEntry {
		e := zeroconf.NewServiceEntry("peerdrop-host", serviceType, serviceDomain)
		e.Text = text
		return e
	}
	const id = "00112233445566778899aabbccddeeff"
	p := NewPeerFromEntry(entry("version=3", "user_name=a=b", "id="+id))
	if p.ID != id || p.Version != "3" || p.UserName != "a=b" {
		t.Errorf("read as %+v", p)
	}
	// Older versions announce none, but must be listed as needing an update.
	old := NewPeerFromEntry(entry("version=1"))
	if old.ID == "" || identity.ValidID(old.ID) || old.UserName != "peerdrop-host" {
		t.Errorf("an old version was read as %+v", old)
	}
	if bad := NewPeerFromEntry(entry("id=<script>")); bad.ID != old.ID {
		t.Errorf("accepted the ID %q", bad.ID)
	}
}
