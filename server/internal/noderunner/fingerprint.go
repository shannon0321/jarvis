package noderunner

import (
	"fmt"
	"os"
)

// Fingerprint names the program at path as installed now: a new build installed over it (a rename onto the path)
// has another one. "" when it cannot be read.
func Fingerprint(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x-%x-%x", fileID(st), st.Size(), st.ModTime().UnixNano())
}

// Installed is the Fingerprint of the build installed where this process runs from: a runner of another drains.
func Installed() string {
	exe, _ := os.Executable()
	return Fingerprint(exe)
}
