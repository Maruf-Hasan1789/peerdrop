package discovery

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"time"

	"github.com/grandcat/zeroconf"
)

const (
	serviceType   = "_peerdrop._tcp"
	serviceDomain = "local."

	// scanTime is how long one scan listens. Devices are reported as soon
	// as they answer; each new scan asks again, which shows who is still
	// there.
	scanTime = 10 * time.Second
	// silentFor is how long a peer may miss scans before it counts as gone.
	// Wi-Fi drops multicast packets, so one or two misses mean nothing.
	silentFor = 35 * time.Second
	// retryAfter is the wait when there is no usable network.
	retryAfter = 5 * time.Second
)

// Run announces this device and looks for others until ctx ends. It copes
// with the network being absent at first or changing later.
func (d *Discovery) Run(ctx context.Context) {
	var announced string // network and name of the current announcement
	stop := func() {}
	defer func() { stop() }()
	offline := false

	for ctx.Err() == nil {
		ifaces, err := getSecureLANInterfaces()
		if err != nil {
			if !offline {
				slog.Warn("no local network, will keep trying", "err", err)
				offline = true
			}
			d.expire(time.Now().Add(-silentFor))
			sleep(ctx, retryAfter)
			continue
		}
		offline = false

		select {
		case <-d.renamed: // the name is read next
		default:
		}
		self := d.Self()
		if key := networkKey(ifaces) + self.UserName; key != announced {
			stop()
			stop, announced = func() {}, ""
			if server, err := announce(self, ifaces); err != nil {
				slog.Error("cannot announce this device", "err", err)
			} else {
				stop, announced = server.Shutdown, key
			}
		}

		d.takeHeardSelf()
		started := time.Now()
		if err := d.scan(ctx, ifaces); err != nil {
			slog.Error("cannot browse for devices", "err", err)
			sleep(ctx, retryAfter)
		}
		d.expire(started.Add(scanTime - silentFor))

		// A working announcement also reaches this device. On macOS, one that
		// started before the user allowed local network access stays blocked
		// for good, so that others never see this device.
		if !d.takeHeardSelf() && announced != "" && time.Since(started) >= scanTime {
			slog.Debug("own announcement not heard, announcing again")
			stop()
			stop, announced = func() {}, ""
		}
	}
}

// announce is replaced in tests.
var announce = func(self Peer, ifaces []net.Interface) (*zeroconf.Server, error) {
	text := []string{"id=" + self.ID, "version=" + self.Version, "user_name=" + self.UserName}
	return zeroconf.Register(self.Name, serviceType, serviceDomain, self.Port, text, ifaces)
}

// scan asks who is there and reports answers for scanTime. It stops early
// when this device is renamed.
func (d *Discovery) scan(ctx context.Context, ifaces []net.Interface) error {
	ctx, cancel := context.WithTimeout(ctx, scanTime)
	defer cancel()

	resolver, err := zeroconf.NewResolver(zeroconf.SelectIfaces(ifaces))
	if err != nil {
		return err
	}
	entries := make(chan *zeroconf.ServiceEntry)
	if err := resolver.Browse(ctx, serviceType, serviceDomain, entries); err != nil {
		return err
	}
	renamed := d.renamed
	for {
		select {
		case e, ok := <-entries:
			if !ok {
				return nil // the resolver closes it when ctx ends
			}
			d.seen(NewPeerFromEntry(e), time.Now())
		case <-renamed:
			renamed = nil
			cancel() // then wait for entries to close
		}
	}
}

// networkKey changes when the interfaces or their addresses do.
func networkKey(ifaces []net.Interface) string {
	key := ""
	for _, i := range ifaces {
		addrs, _ := i.Addrs()
		key += fmt.Sprint(i.Index, i.Name, addrs, ";")
	}
	return key
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}
