package files

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Where a client may change files (uploads into a folder, and later renames, moves, deletes; AGENTS/protocol/protocol.md
// "Changing files"): inside the user's home only, once the read guard (pathguard.go) has followed every link, and never in
// the folders that run Persona and the Mac itself. Outside the home everything stays read-only.

// noWriteDirs are folders under the home that are never written to, whole: the hub's and the node's own state, and
// the Mac's Library (preferences, keychains, app data) that nothing here should edit by hand.
var noWriteDirs = []string{".persona", compat.StateDir, "Library"}

func errManagerReadOnly(path string) error {
	return &rpc.Error{Code: proto.CodeReadOnly, Message: fmt.Sprintf("%s is in a manager's folder, which is read-only from the phone", path)}
}

func ReadOnlyError(path string) error {
	return &rpc.Error{Code: proto.CodeReadOnly, Message: fmt.Sprintf("%s is read-only from the phone (only folders in the home are writable)", path)}
}

// writable says whether real (absolute, clean, links already followed) is a place a client may change.
func (s *Service) Writable(real string) error {
	if err := s.config.OffLimits(real); err != nil {
		return err
	}
	// A manager's own folder wherever its --dir put it (#5877), whole, as the data folder: its extensions' programs,
	// its configuration are the manager's to change. With --dir the home itself, the home stays
	// writable (as with PERSONA_HOME=~). Only real folders are looked into: real's last component may be a name to
	// write (an upload's) or a link, which is not followed.
	start := filepath.Dir(real)
	if st, err := os.Lstat(real); err == nil && st.IsDir() {
		start = real
	}
	for d := start; d != filepath.Dir(d); d = filepath.Dir(d) {
		if isManagerDir(d) && !isHome(fold(d), s.config.Home) {
			return errManagerReadOnly(real)
		}
	}
	// Nor is a manager.json written by a client: one naming a hub and a token would make a folder a manager's, its
	// credentials refused and the folder read-only, with nothing the client could undo.
	if strings.HasPrefix(fold(filepath.Base(real)), "manager.json") {
		return ReadOnlyError(real)
	}
	if s.config.Home == "" {
		return ReadOnlyError(real)
	}
	p := fold(real)
	rel, ok := homeRel(p, s.config.Home)
	if !ok {
		if isHome(p, s.config.Home) {
			return nil
		}
		return ReadOnlyError(real)
	}
	for _, d := range noWriteDirs {
		if d = strings.ToLower(d); rel == d || strings.HasPrefix(rel, d+"/") {
			return ReadOnlyError(real)
		}
	}
	// The data folder wherever PERSONA_HOME puts it (its extensions, managers), as the read guard
	// finds it (#5694). With PERSONA_HOME=~ it is the home itself, which stays writable.
	for _, dir := range s.dataDirs() {
		if !isHome(dir, s.config.Home) && (p == dir || strings.HasPrefix(p, dir+"/")) {
			return ReadOnlyError(real)
		}
	}
	return nil
}

// isHome: the folded path p is the home itself, as written or with its links followed.
func isHome(p, home string) bool {
	home = filepath.Clean(home)
	if p == fold(home) {
		return true
	}
	real, err := filepath.EvalSymlinks(home)
	return err == nil && p == fold(real)
}

// writableDir resolves a folder to write into like a listing does (~/, relative to cwd) and checks it is an
// existing directory a client may change. shown is the path as the app knows it, real the one behind its links.
func (s *Service) WritableDir(path, cwd string) (shown, real string, err error) {
	if strings.TrimSpace(path) == "" {
		return "", "", errors.New("empty path")
	}
	shown, real, err = s.ResolveDir(path, cwd)
	if err != nil {
		return "", "", err
	}
	if err := s.Writable(real); err != nil {
		return "", "", err
	}
	st, err := os.Stat(real)
	if err != nil {
		return "", "", s.config.ExplainDenied(shown, err)
	}
	if !st.IsDir() {
		return "", "", fmt.Errorf("%s is not a folder", shown)
	}
	return shown, real, nil
}

// errExists: a file of that name is already in the folder; the app asks to replace it or keep both.
func ExistsError(name string) error {
	data, _ := json.Marshal(map[string]any{"name": name})
	return &rpc.Error{Code: proto.CodeExists, Message: fmt.Sprintf("%s already exists", name), Data: data}
}
