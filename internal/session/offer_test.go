package session

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Links to files are sent as those files. Links to folders, and anything
// that is not a file, are left out.
func TestLinksInFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating links needs extra rights on Windows")
	}
	big := randomBytes(1, 700_000)
	src := writeFiles(t, map[string][]byte{"Folder/a.txt": []byte("a"), "elsewhere/big.bin": big})
	for name, target := range map[string]string{
		"link.bin": "../elsewhere/big.bin", "dir": "../elsewhere", "loop": ".", "broken": "nowhere",
	} {
		if err := os.Symlink(target, filepath.Join(src, "Folder", name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("Folder", filepath.Join(src, "Shortcut")); err != nil {
		t.Fatal(err)
	}

	sender, receiver := connectPeers(t, nil)
	start(sender, receiver)
	send(t, sender, "t1", src, "Folder", "Shortcut")
	sender.waitFor("sent Folder", "sent Shortcut")
	expectFiles(t, receiver, map[string][]byte{
		"Folder/a.txt": []byte("a"), "Folder/link.bin": big,
		"Shortcut/a.txt": []byte("a"), "Shortcut/link.bin": big,
	}, "Folder/", "Shortcut/")
}

// A folder that clashes with a file must not replace it or be replaced.
func TestEmptyFolderNamedLikeFile(t *testing.T) {
	entry := dirRoot("Mix")
	entry.EmptyFolders = []string{"a.txt", "b", "b/c"}
	dl := t.TempDir()
	newTestReceiver(t, dl).save(entry, "a.txt", "b/d.txt")
	for _, want := range []string{"Mix/a.txt/", "Mix/a (1).txt", "Mix/b/c/", "Mix/b/d.txt"} {
		if _, err := os.Stat(filepath.Join(dl, filepath.FromSlash(want))); err != nil {
			t.Error(err)
		}
	}
}
