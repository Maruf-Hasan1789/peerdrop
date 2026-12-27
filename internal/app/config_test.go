package app

import (
	"fmt"
	"os"
	"testing"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
)

// useTempConfig points the settings file at a temporary folder.
func useTempConfig(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("AppData", home)
}

// appWithOldSettings returns an app whose settings file predates the notice.
func appWithOldSettings(t *testing.T, ask bool) *App {
	t.Helper()
	useTempConfig(t)
	path, err := getSettingsFilePath()
	if err != nil {
		t.Fatal(err)
	}
	old := fmt.Sprintf(`{"user_name":"x","download_path":"/tmp","is_permission_required_to_send_files":%v}`, ask)
	if err := os.WriteFile(*path, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := LoadOrCreateSettings()
	if err != nil {
		t.Fatal(err)
	}
	if s.ReceiveNoticeAnswered {
		t.Fatal("old settings must count as unanswered")
	}
	return &App{settings: s, discovery: discovery.New(discovery.Peer{UserName: "x"})}
}

// check compares both the running app and the file on disk.
func check(t *testing.T, a *App, ask, answered bool) {
	t.Helper()
	saved, err := a.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	for where, s := range map[string]Settings{"running app": a.currentSettings(), "file": *saved} {
		if s.IsPermissionRequiredToSendFiles != ask || s.ReceiveNoticeAnswered != answered {
			t.Errorf("%s: ask=%v answered=%v, want ask=%v answered=%v", where,
				s.IsPermissionRequiredToSendFiles, s.ReceiveNoticeAnswered, ask, answered)
		}
	}
}

func TestNoticeTurnsAskingOnImmediately(t *testing.T) {
	a := appWithOldSettings(t, false)
	if err := a.AnswerReceiveNotice(true); err != nil {
		t.Fatal(err)
	}
	check(t, a, true, true)
}

func TestNoticeDeclinedStaysOffAndAnswered(t *testing.T) {
	a := appWithOldSettings(t, false)
	if err := a.AnswerReceiveNotice(false); err != nil {
		t.Fatal(err)
	}
	check(t, a, false, true)

	// Saving other settings (the UI sends no notice field) keeps the answer.
	if err := a.SaveSettings(&Settings{UserName: "new", DownloadPath: "/tmp"}); err != nil {
		t.Fatal(err)
	}
	check(t, a, false, true)
	if got := a.currentSettings().UserName; got != "new" {
		t.Errorf("user name %q, want new", got)
	}
	if got := a.discovery.Self().UserName; got != "new" {
		t.Errorf("announced as %q, want new", got)
	}
}

func TestChangingTheSettingCountsAsAnswer(t *testing.T) {
	a := appWithOldSettings(t, true)
	if err := a.SaveSettings(&Settings{UserName: "x", DownloadPath: "/tmp"}); err != nil {
		t.Fatal(err)
	}
	check(t, a, false, true)
}

func TestSavingOtherSettingsKeepsNoticePending(t *testing.T) {
	a := appWithOldSettings(t, false)
	if err := a.SaveSettings(&Settings{UserName: "new", DownloadPath: "/tmp"}); err != nil {
		t.Fatal(err)
	}
	check(t, a, false, false)
}

func TestNewSettingsAskBeforeReceiving(t *testing.T) {
	useTempConfig(t)

	s, err := LoadOrCreateSettings()
	if err != nil {
		t.Fatal(err)
	}
	if !s.IsPermissionRequiredToSendFiles {
		t.Error("new installs must ask before receiving")
	}
	if !s.ReceiveNoticeAnswered {
		t.Error("new installs must not get the notice")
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
