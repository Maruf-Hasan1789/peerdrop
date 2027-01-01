package app

import (
	"path/filepath"
	"testing"
)

func TestDownloadsGoToTheRealHomeInASnap(t *testing.T) {
	tests := []struct {
		name, snap, real, wantHome, wantDialog string
	}{
		{"not a snap", "", "", "private", ""},
		{"our snap", "peerdrop", "real", "real", "real"},
		// For example, when started from the terminal of an editor's snap.
		{"another snap", "code", "real", "private", ""},
		{"old snapd", "peerdrop", "", "private", "private"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTempConfig(t)
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("HOME", filepath.Join(t.TempDir(), "private"))
			t.Setenv("SNAP_NAME", tt.snap)
			t.Setenv("SNAP_REAL_HOME", tt.real)
			if got := filepath.Base(homeDir()); got != tt.wantHome {
				t.Errorf("home is %q, want %q", got, tt.wantHome)
			}
			if got := dialogDir(); got != "" && filepath.Base(got) != tt.wantDialog || got == "" && tt.wantDialog != "" {
				t.Errorf("dialogs start in %q, want %q", got, tt.wantDialog)
			}
			s, err := LoadOrCreateSettings()
			if err != nil {
				t.Fatal(err)
			}
			if want := filepath.Join(homeDir(), "Downloads"); s.DownloadPath != want {
				t.Errorf("downloads go to %q, want %q", s.DownloadPath, want)
			}
		})
	}
}
