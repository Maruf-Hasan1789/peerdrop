package discovery

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/Maruf-Hasan1789/peerdrop/internal/identity"
	"github.com/Maruf-Hasan1789/peerdrop/internal/utils"
	"github.com/grandcat/zeroconf"
)

// ProtocolVersion is announced and exchanged when connecting. Devices only
// exchange files if it is the same on both.
const ProtocolVersion = "3"

type Peer struct {
	ID        string
	Name      string
	Addresses []net.IP
	Port      int
	Version   string
	UserName  string
}

type PeerDTO struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Addresses []string `json:"addresses"`
	Port      int      `json:"port"`
	Version   string   `json:"version"`
	UserName  string   `json:"user_name"`
	// Compatible is false if one of the devices must be updated first.
	Compatible bool `json:"compatible"`
	// Trusted is true if the user has paired with the device.
	Trusted bool `json:"trusted"`
	// Lookalike is true if it is not trusted but has the name of a device
	// that is.
	Lookalike bool `json:"lookalike"`
}

func ToPeerDTO(p Peer) PeerDTO {
	addrs := make([]string, len(p.Addresses))
	for i, ip := range p.Addresses {
		addrs[i] = ip.String()
	}

	return PeerDTO{
		ID:         p.ID,
		Name:       p.Name,
		Addresses:  addrs,
		Port:       p.Port,
		Version:    p.Version,
		UserName:   p.UserName,
		Compatible: p.Version == ProtocolVersion,
	}
}

// sameAs reports whether nothing the app uses has changed. The order of
// addresses varies between announcements.
func (p Peer) sameAs(q Peer) bool {
	if p.UserName != q.UserName || p.Port != q.Port || p.Version != q.Version || len(p.Addresses) != len(q.Addresses) {
		return false
	}
	for _, a := range p.Addresses {
		if !slices.ContainsFunc(q.Addresses, a.Equal) {
			return false
		}
	}
	return true
}

// OlderThan reports whether p uses an older protocol than version.
func (p Peer) OlderThan(version string) bool {
	a, errA := strconv.Atoi(p.Version)
	b, errB := strconv.Atoi(version)
	return errA != nil || errB == nil && a < b
}

func NewPeerFromEntry(e *zeroconf.ServiceEntry) Peer {
	userName := textValue(e.Text, "user_name=")
	if userName == "" {
		userName = e.Instance
	}
	version := textValue(e.Text, "version=")
	if version == "" {
		version = "unknown"
	}
	// Anyone can announce any ID. It is only proven when connecting.
	id := textValue(e.Text, "id=")
	if !identity.ValidID(id) {
		id = legacyID(e.Instance + e.Service + e.Domain)
	}
	return Peer{
		ID:        id,
		Name:      e.Instance,
		Addresses: append(e.AddrIPv4, e.AddrIPv6...),
		Port:      e.Port,
		Version:   version,
		UserName:  userName,
	}
}

// textValue returns what follows prefix in the announced text records.
func textValue(text []string, prefix string) string {
	for _, t := range text {
		if v, ok := strings.CutPrefix(t, prefix); ok {
			return v
		}
	}
	return ""
}

// legacyID lists devices with a version that has no permanent key yet. It
// never equals the ID of a key.
func legacyID(instanceName string) string {
	h := sha1.Sum([]byte(instanceName))
	return hex.EncodeToString(h[:8])
}

// GetSelfPeer describes this device. id comes from its identity.
func GetSelfPeer(id string, port int) Peer {
	instanceName := fmt.Sprintf("peerdrop-%s", utils.GetHostname())

	return Peer{
		ID:        id,
		Name:      instanceName,
		Addresses: utils.GetLocalIps(),
		Port:      port,
		Version:   ProtocolVersion,
	}
}
