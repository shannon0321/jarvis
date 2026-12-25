package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// CheckWorkdir refuses to start an agent in a folder that is not there, such as the worktree of a finished task. The
// system reports that as the program missing ("fork/exec /bin/zsh: no such file or directory"), which sends the reader
// after a shell that is fine.
func CheckWorkdir(dir string) error {
	if dir == "" {
		return nil
	}
	if info, err := os.Stat(dir); err == nil && info.IsDir() || err != nil && !os.IsNotExist(err) {
		return nil // there, or not ours to judge: the start says what is wrong
	}
	return &rpc.Error{Code: proto.CodeNoFolder, Message: i18n.T(i18n.Default, "rpc-errors.workdir_gone", i18n.Args{"path": dir}),
		Data: json.RawMessage(`{"delivered":"none"}`)}
}

// StartDirectoryOptions configures controlled start-directory validation and optional single-level creation.
type StartDirectoryOptions struct {
	Home                string
	StateDir            string
	WorktreeRoots       []string
	CreateDir           bool
	Resuming            bool
	Lang                i18n.Lang
	CheckParentReadable func(parent string) error
}

func startDirRefusal(code, message string, fields map[string]string) error {
	payload := map[string]string{"delivered": "none"}
	for k, v := range fields {
		if v != "" {
			payload[k] = v
		}
	}
	data, _ := json.Marshal(payload)
	return &rpc.Error{Code: code, Message: message, Data: data}
}

// MissingDirectoryError returns a structured refusal for a missing start or resume working directory.
func MissingDirectoryError(lang i18n.Lang, dir string, resuming bool) error {
	if lang == "" {
		lang = i18n.Default
	}
	if resuming {
		return startDirRefusal(proto.CodeWorkdirGone,
			i18n.T(lang, "apierr-apierr.workdir_gone_here", i18n.Args{"path": dir}),
			map[string]string{"path": dir})
	}
	return startDirRefusal(proto.CodeNoFolder,
		i18n.T(lang, "apierr-apierr.no_folder_here", i18n.Args{"path": dir}),
		map[string]string{"path": dir})
}

// ResolveStartDirectory validates an agent start/resume directory and enforces the four safety guardrails for
// controlled single-level directory creation:
//  1. Only for new sessions (!Resuming).
//  2. Only when the immediate parent directory already exists (single-level os.Mkdir, never os.MkdirAll).
//  3. Never inside managed or reserved paths (.herdr/worktrees, .persona/assistant, tracks, .worktrees, .git).
//  4. Only when explicitly requested (CreateDir == true).
func ResolveStartDirectory(dir string, opts StartDirectoryOptions) (string, error) {
	lang := opts.Lang
	if lang == "" {
		lang = i18n.Default
	}
	cwd := proto.ExpandHome(strings.TrimSpace(dir), opts.Home)
	if cwd == "" {
		cwd = opts.Home
	}
	if cwd == "" {
		return "", MissingDirectoryError(lang, dir, opts.Resuming)
	}
	cwd = filepath.Clean(cwd)
	if !filepath.IsAbs(cwd) {
		return "", MissingDirectoryError(lang, cwd, opts.Resuming)
	}
	if st, err := os.Stat(cwd); err == nil {
		if !st.IsDir() {
			return "", MissingDirectoryError(lang, cwd, opts.Resuming)
		}
		return cwd, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if opts.Resuming {
		return "", MissingDirectoryError(lang, cwd, true)
	}
	if !opts.CreateDir {
		return "", MissingDirectoryError(lang, cwd, false)
	}
	if identity.IsManagedOrReservedStartDir(cwd, opts.Home, opts.StateDir, opts.WorktreeRoots...) {
		return "", startDirRefusal(proto.CodeNoFolder,
			i18n.T(lang, "rpc-errors.create_dir_reserved", i18n.Args{"path": cwd}),
			map[string]string{"path": cwd, "reason": "reserved"})
	}
	parent := filepath.Dir(cwd)
	if parent == "" || parent == cwd {
		return "", startDirRefusal(proto.CodeNoFolder,
			i18n.T(lang, "rpc-errors.create_dir_parent_missing", i18n.Args{"path": cwd, "parent": parent}),
			map[string]string{"path": cwd, "parent": parent, "reason": "parent_missing"})
	}
	if opts.CheckParentReadable != nil {
		if err := opts.CheckParentReadable(parent); err != nil {
			return "", err
		}
	}
	pst, perr := os.Stat(parent)
	if perr != nil || !pst.IsDir() {
		if perr != nil && !errors.Is(perr, fs.ErrNotExist) {
			return "", perr
		}
		return "", startDirRefusal(proto.CodeNoFolder,
			i18n.T(lang, "rpc-errors.create_dir_parent_missing", i18n.Args{"path": cwd, "parent": parent}),
			map[string]string{"path": cwd, "parent": parent, "reason": "parent_missing"})
	}
	if realParent, err := filepath.EvalSymlinks(parent); err == nil {
		resolved := filepath.Join(realParent, filepath.Base(cwd))
		if identity.IsManagedOrReservedStartDir(resolved, opts.Home, opts.StateDir, opts.WorktreeRoots...) {
			return "", startDirRefusal(proto.CodeNoFolder,
				i18n.T(lang, "rpc-errors.create_dir_reserved", i18n.Args{"path": cwd}),
				map[string]string{"path": cwd, "reason": "reserved"})
		}
	}
	switch err := os.Mkdir(cwd, 0o755); {
	case errors.Is(err, fs.ErrNotExist):
		return "", startDirRefusal(proto.CodeNoFolder,
			i18n.T(lang, "rpc-errors.create_dir_parent_missing", i18n.Args{"path": cwd, "parent": parent}),
			map[string]string{"path": cwd, "parent": parent, "reason": "parent_missing"})
	case err != nil && !errors.Is(err, fs.ErrExist):
		return "", err
	}
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("%s is not a directory", cwd)
	}
	return cwd, nil
}
