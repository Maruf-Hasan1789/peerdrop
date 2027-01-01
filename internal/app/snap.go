package app

import "os"

// inSnap reports whether the app runs from the Snap Store package.
func inSnap() bool { return os.Getenv("SNAP_NAME") == "peerdrop" }

// homeDir returns the user's home folder. In a snap, HOME is a private folder
// that is replaced with each update, so received files must not end up there.
func homeDir() string {
	if real := os.Getenv("SNAP_REAL_HOME"); inSnap() && real != "" {
		return real
	}
	return os.Getenv("HOME")
}

// dialogDir returns the folder that file dialogs start in. Empty leaves it to
// the system, which only gets it wrong in a snap.
func dialogDir() string {
	if inSnap() {
		return homeDir()
	}
	return ""
}
