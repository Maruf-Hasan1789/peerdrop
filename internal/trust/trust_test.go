package trust

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const (
	eren   = "00112233445566778899aabbccddeeff"
	mikasa = "ff112233445566778899aabbccddeeff"
)

func load(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestDevicesAreRemembered(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trusted.json")
	s := load(t, path)
	if s.All() == nil {
		t.Error("the frontend needs a list, not null")
	}
	must(t, s.Add(mikasa, "Mikasa"))
	must(t, s.Add(eren, "Eren"))
	must(t, s.SetAutoAccept(eren, true))
	if changed, err := s.Rename(eren, "Armin"); !changed || err != nil {
		t.Error("not renamed", err)
	}
	must(t, s.Add(eren, "Armin")) // paired again

	s = load(t, path)
	all := s.All()
	if len(all) != 2 || all[0].Name != "Armin" || !all[0].AutoAccept || all[1].AutoAccept || all[1].PairedAt == 0 {
		t.Errorf("after a restart: %+v", all)
	}
	must(t, s.Remove(eren))
	if _, ok := load(t, path).Get(eren); ok {
		t.Error("still trusted after removing")
	}
	// Pairing again later must not bring the old permission back.
	must(t, s.Add(eren, "Eren"))
	if d, _ := s.Get(eren); d.AutoAccept {
		t.Error("accepts without asking right after pairing")
	}
}

func TestUnknownDevicesCannotBeChanged(t *testing.T) {
	s := load(t, filepath.Join(t.TempDir(), "trusted.json"))
	if err := s.SetAutoAccept(eren, true); !errors.Is(err, ErrUnknown) {
		t.Errorf("err = %v", err)
	}
	if err := s.Add("legacy", "x"); err == nil {
		t.Error("trusted a device without a key")
	}
	if len(s.All()) != 0 {
		t.Error("something was added")
	}
}

func TestFailedSaveChangesNothing(t *testing.T) {
	s := load(t, filepath.Join(t.TempDir(), "missing", "trusted.json"))
	if err := s.Add(eren, "Eren"); err == nil {
		t.Error("no error")
	}
	if _, ok := s.Get(eren); ok {
		t.Error("trusted, but only until the next start")
	}
}

func TestUnreadableFileTrustsNobody(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trusted.json")
	must(t, os.WriteFile(path, []byte(`[{"id": "`+eren), 0600))
	if n := len(load(t, path).All()); n != 0 {
		t.Errorf("%d devices", n)
	}
	if _, err := os.Stat(path + ".corrupt"); err != nil {
		t.Error("the old file is gone")
	}
}

func TestLookalikes(t *testing.T) {
	s := load(t, filepath.Join(t.TempDir(), "trusted.json"))
	must(t, s.Add(eren, "Eren's Mac"))
	for name, want := range map[string]bool{
		"Eren's Mac": true, "erens mac": true, " Eren’s  Mac\u200b": true, "Eren": false, "": false, "...": false,
	} {
		if s.Lookalike(mikasa, name) != want {
			t.Errorf("Lookalike(%q) = %v", name, !want)
		}
	}
	if s.Lookalike(eren, "Eren's Mac") {
		t.Error("a trusted device looks like itself")
	}
}
