package app

import (
	"os"
	"testing"
)

func TestNewSettingsAskBeforeReceiving(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("AppData", home)

	s, err := LoadOrCreateSettings()
	if err != nil {
		t.Fatal(err)
	}
	if !s.IsPermissionRequiredToSendFiles {
		t.Error("new installs must ask before receiving")
	}

	// Existing settings are kept as saved.
	path, _ := getSettingsFilePath()
	os.WriteFile(*path, []byte(`{"user_name":"x","download_path":"/tmp","is_permission_required_to_send_files":false}`), 0600)
	again, err := LoadOrCreateSettings()
	if err != nil {
		t.Fatal(err)
	}
	if again.IsPermissionRequiredToSendFiles {
		t.Error("an existing user's saved choice was overridden")
	}
}
