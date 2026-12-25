// Package launchkey is the machine's launch key (node/launchkey.go's launcher.env).
package launchkey

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The launch key (#5588): a random value the node keeps in a 0600 file beside its socket (nodeclient.LaunchKeyPath).
// A managed launcher's settings hold its provider key in plain text, and every agent's hooks and MCP servers must be
// able to reach node.sock, so being able to connect cannot be what lets a caller have them. `personad launch` reads
// the key wherever it runs: started by the node, typed into a herdr pane, run again from herdr's resume_argv after a
// herdr restart, or typed by the user in a terminal. A process that cannot read the data directory (an agent in a
// sandbox that hides it) cannot. The key stays across node restarts: a launch that read it just before one still
// gets its answer.

// Len is the key's length: 32 random bytes in hex.
const Len = 64

// ErrMalformed: the file does not hold a key.
var ErrMalformed = errors.New("malformed launch key")

// Read is the launch key in path; an error for a missing file or one that does not hold a key.
func Read(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	k := strings.TrimSpace(string(b))
	if _, err := hex.DecodeString(k); err != nil || len(k) != Len {
		return "", fmt.Errorf("%w in %s", ErrMalformed, path)
	}
	return k, nil
}

// Ensure is the launch key in path, written (0600) when the file is missing or does not hold one. Any other
// error is returned as is: a key the node failed to read is not replaced under a launch that has just read it.
func Ensure(path string) (string, error) {
	k, err := Read(path)
	if err == nil {
		return k, nil
	}
	if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, ErrMalformed) {
		return "", err
	}
	b := make([]byte, Len/2)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	k = hex.EncodeToString(b)
	if err := writeAtomic(path, []byte(k+"\n")); err != nil {
		return "", err
	}
	return k, nil
}

// writeAtomic replaces path whole (0600): a reader sees the old key or the new one.
func writeAtomic(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}
