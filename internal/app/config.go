package app

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/user"
	"path/filepath"

	"github.com/Maruf-Hasan1789/peerdrop/internal/identity"
	"github.com/Maruf-Hasan1789/peerdrop/internal/trust"
)

type Settings struct {
	UserName                        string `json:"user_name"`
	DownloadPath                    string `json:"download_path"`
	IsPermissionRequiredToSendFiles bool   `json:"is_permission_required_to_send_files"`

	// ReceiveNoticeAnswered is set once the user has chosen whether to be
	// asked before receiving. Files written before that choice existed lack
	// it, and those users get a one-time notice if asking is off.
	ReceiveNoticeAnswered bool `json:"receive_notice_answered"`

	// DownloadBookmark gives the Mac App Store version access to DownloadPath.
	DownloadBookmark []byte `json:"download_bookmark,omitempty"`
}

func LoadOrCreateSettings() (*Settings, error) {
	settingsFile, err := getSettingsFilePath()

	if err != nil {
		return nil, err
	}

	var settings *Settings

	if _, err = os.Stat(*settingsFile); os.IsNotExist(err) {
		settings = &Settings{
			UserName:     getHostUserName(),
			DownloadPath: defaultDownloadFolder(),
			// Ask before receiving by default: otherwise anyone on the network
			// can write files to this disk without the user knowing.
			IsPermissionRequiredToSendFiles: true,
			// Already on, so there is nothing to warn about later.
			ReceiveNoticeAnswered: true,
		}

		data, err := json.MarshalIndent(settings, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("error while marshalling settings: %w", err)
		}

		err = os.WriteFile(*settingsFile, data, os.ModePerm)

		if err != nil {
			return nil, fmt.Errorf("error while writing settings: %w", err)
		}

		return settings, nil
	}

	settings, err = readSettingsFile(*settingsFile)

	if err != nil {
		return nil, err
	}

	return settings, nil
}

// LoadIdentity returns the permanent key of this device, creating it on the
// first start.
func LoadIdentity() (*identity.Identity, error) {
	settingsFile, err := getSettingsFilePath()
	if err != nil {
		return nil, err
	}
	return identity.Load(filepath.Join(filepath.Dir(*settingsFile), "device_key.pem"))
}

// LoadTrustedDevices returns the devices the user has paired with.
func LoadTrustedDevices() (*trust.Store, error) {
	settingsFile, err := getSettingsFilePath()
	if err != nil {
		return nil, err
	}
	return trust.Load(filepath.Join(filepath.Dir(*settingsFile), "trusted_devices.json"))
}

func getHostUserName() string {
	u, err := user.Current()
	if err != nil {
		slog.Warn("cannot look up the user name", "err", err)
		return "User"
	}

	return u.Username
}

func getSettingsFilePath() (*string, error) {
	userConfigDir, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("error while getting user Config: %w", err)
	}

	appConfigDir := filepath.Join(userConfigDir, "PeerDrop")

	err = os.MkdirAll(appConfigDir, os.ModePerm)

	if err != nil {
		return nil, fmt.Errorf("error while creating user Config: %w", err)
	}

	settingsFile := filepath.Join(appConfigDir, "settings.json")

	return &settingsFile, nil
}

func writeSettings(s *Settings) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	path, err := getSettingsFilePath()
	if err != nil {
		return err
	}
	return os.WriteFile(*path, data, 0600)
}

func readSettingsFile(settingsFile string) (*Settings, error) {
	var settings Settings
	data, err := os.ReadFile(settingsFile)

	if err != nil {
		return nil, fmt.Errorf("error while reading settings: %w", err)
	}

	err = json.Unmarshal(data, &settings)

	if err != nil {
		return nil, fmt.Errorf("error while unmarshalling settings: %w", err)
	}

	return &settings, nil
}
