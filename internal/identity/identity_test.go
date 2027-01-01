package identity

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func load(t *testing.T, path string) *Identity {
	t.Helper()
	id, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !ValidID(id.ID()) {
		t.Errorf("invalid ID %q", id.ID())
	}
	return id
}

func TestIdentityIsPermanentAndPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device_key.pem")
	first := load(t, path)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if again := load(t, path); again.ID() != first.ID() {
		t.Error("the ID changed after a restart")
	}
	if info, _ := os.Stat(path); runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Errorf("others can read the key: %v", info.Mode())
	}
	if other := load(t, filepath.Join(t.TempDir(), "device_key.pem")); other.ID() == first.ID() {
		t.Error("two devices have the same ID")
	}
	if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 1 {
		t.Errorf("%d files, want only the key", len(left))
	}
}

func TestUnreadableKeyIsReplacedButKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device_key.pem")
	if err := os.WriteFile(path, []byte("nonsense"), 0600); err != nil {
		t.Fatal(err)
	}
	if id := load(t, path); load(t, path).ID() != id.ID() {
		t.Error("the new key was not saved")
	}
	if old, _ := os.ReadFile(path + ".corrupt"); string(old) != "nonsense" {
		t.Error("the old file is gone")
	}
}

// Without a saved key the ID would change at every start.
func TestUnsavableKeyIsAnError(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "missing", "device_key.pem")); err == nil {
		t.Error("no error")
	}
}

func TestValidID(t *testing.T) {
	for id, want := range map[string]bool{
		"00112233445566778899aabbccddeeff":   true,
		"00112233445566778899AABBCCDDEEFF":   false,
		"00112233445566778899aabbccddee":     false,
		"00112233445566778899aabbccddeeff00": false,
		"zz112233445566778899aabbccddeeff":   false,
		"":                                   false,
	} {
		if ValidID(id) != want {
			t.Errorf("ValidID(%q) = %v", id, !want)
		}
	}
}
