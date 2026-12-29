// Package trust remembers the devices the user has paired with.
package trust

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Maruf-Hasan1789/peerdrop/internal/identity"
)

// Device is a paired device. Its ID is derived from its key, so nobody else
// can use it.
type Device struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	PairedAt int64  `json:"paired_at"` // unix milliseconds
	// AutoAccept saves files from this device without asking.
	AutoAccept bool `json:"auto_accept"`
}

// ErrUnknown is returned for a device that is not trusted.
var ErrUnknown = errors.New("not a trusted device")

// Store keeps the trusted devices in memory and in a file.
type Store struct {
	path    string
	mu      sync.Mutex
	devices []Device
}

// Load reads the devices saved at path. If the file makes no sense it is
// kept under another name, and no device is trusted.
func Load(path string) (*Store, error) {
	s := &Store{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read the trusted devices: %w", err)
	}
	if err := json.Unmarshal(data, &s.devices); err != nil {
		slog.Error("the trusted devices are unreadable, starting a new list", "err", err)
		s.devices = nil
		return s, os.Rename(path, path+".corrupt")
	}
	s.devices = slices.DeleteFunc(s.devices, func(d Device) bool { return !identity.ValidID(d.ID) })
	return s, nil
}

// All lists the devices by name.
func (s *Store) All() []Device {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := append([]Device{}, s.devices...) // never nil, for the frontend
	slices.SortStableFunc(list, func(a, b Device) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return list
}

func (s *Store) Get(id string) (Device, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.index(id); i >= 0 {
		return s.devices[i], true
	}
	return Device{}, false
}

func (s *Store) index(id string) int {
	return slices.IndexFunc(s.devices, func(d Device) bool { return d.ID == id })
}

// Add trusts a device. Its other choices stay if it already was.
func (s *Store) Add(id, name string) error {
	if !identity.ValidID(id) {
		return fmt.Errorf("invalid device ID %q", id)
	}
	return s.change(func(list []Device) ([]Device, error) {
		i := slices.IndexFunc(list, func(d Device) bool { return d.ID == id })
		if i < 0 {
			i, list = len(list), append(list, Device{ID: id})
		}
		list[i].Name, list[i].PairedAt = name, time.Now().UnixMilli()
		return list, nil
	})
}

func (s *Store) Remove(id string) error {
	return s.change(func(list []Device) ([]Device, error) {
		return slices.DeleteFunc(list, func(d Device) bool { return d.ID == id }), nil
	})
}

func (s *Store) SetAutoAccept(id string, on bool) error {
	return s.update(id, func(d *Device) { d.AutoAccept = on })
}

// Rename records the name a device has now. Only call it with a name that
// came over a connection to that device. It reports whether anything changed.
func (s *Store) Rename(id, name string) (bool, error) {
	if d, ok := s.Get(id); !ok || name == "" || d.Name == name {
		return false, nil
	}
	return true, s.update(id, func(d *Device) { d.Name = name })
}

func (s *Store) update(id string, f func(*Device)) error {
	return s.change(func(list []Device) ([]Device, error) {
		for i := range list {
			if list[i].ID == id {
				f(&list[i])
				return list, nil
			}
		}
		return nil, ErrUnknown
	})
}

// change applies f to a copy of the list, and uses it once it is saved. The
// file is replaced in one step, so a crash cannot leave half of it.
func (s *Store) change(f func([]Device) ([]Device, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := f(slices.Clone(s.devices))
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(append([]Device{}, list...), "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	s.devices = list
	return nil
}

// Lookalike reports whether a device that is not trusted has the name of one
// that is.
func (s *Store) Lookalike(id, name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.index(id) >= 0 {
		return false
	}
	name = simplify(name)
	return name != "" && slices.ContainsFunc(s.devices, func(d Device) bool { return simplify(d.Name) == name })
}

// simplify removes differences that are easy to miss: case, spaces,
// punctuation and invisible characters.
func simplify(name string) string {
	plain := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, name)
	if plain == "" {
		return strings.TrimSpace(name) // for example only an emoji
	}
	return plain
}
