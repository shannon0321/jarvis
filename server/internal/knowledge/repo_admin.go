package knowledge

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func managedPath(name string) bool {
	return fs.ValidPath(name) && !strings.Contains(name, "\\") &&
		(pagePath(name) || strings.HasPrefix(name, registryRoot+"/") || strings.HasPrefix(name, "benchmarks/"))
}

func (e *Engine) RepoRead(ctx context.Context, operation string, paths []string) (string, error) {
	var args []string
	switch operation {
	case "status":
		args = []string{"status", "--short", "--branch"}
	case "diff":
		args = append([]string{"diff", "--"}, paths...)
	default:
		return "", errors.New("unsupported repository read")
	}
	for _, name := range paths {
		if !managedPath(name) {
			return "", errors.New("path is outside the knowledge files")
		}
	}
	out := ""
	err := e.view(ctx, func(r repo) error {
		raw, err := r.call(ctx, args...)
		if err == nil {
			out = redact(raw, r.Path)
		}
		return err
	})
	return out, err
}

func (e *Engine) RepoStage(ctx context.Context, paths []string, commit bool, message string) (string, error) {
	if len(paths) == 0 || commit && !validMessage(message) {
		return "", errors.New("select repository-relative files and a commit message")
	}
	for _, name := range paths {
		if !managedPath(name) {
			return "", errors.New("path is outside the knowledge files")
		}
	}
	var id string
	err := e.local(ctx, e.open, func(ctx context.Context, r repo) error {
		root, err := os.OpenRoot(r.Path)
		if err != nil {
			return errors.New("could not open knowledge checkout")
		}
		defer root.Close()
		if redact(message, r.Path) != message {
			return errors.New("commit message contains sensitive data")
		}
		for _, name := range paths {
			raw, _, err := readManagedFile(root, name)
			if err != nil {
				return err
			}
			if raw != nil && redact(string(raw), r.Path) != string(raw) {
				return errors.New("knowledge file contains sensitive data")
			}
		}
		if _, err := r.call(ctx, append([]string{"add", "-A", "--"}, paths...)...); err != nil {
			return err
		}
		if !commit {
			return nil
		}
		if _, err := r.call(ctx, append([]string{"commit", "--only", "-m", message, "--"}, paths...)...); err != nil {
			return err
		}
		raw, err := r.call(ctx, "rev-parse", "--verify", "HEAD")
		id = strings.TrimSpace(raw)
		return err
	})
	return id, err
}

func (e *Engine) RepoRecover(ctx context.Context, operation string) (string, error) {
	var flag string
	switch operation {
	case "rebase-continue":
		flag = "--continue"
	case "abort-rebase":
		flag = "--abort"
	default:
		return "", errors.New("unsupported repository recovery operation")
	}
	out := ""
	err := e.local(ctx, e.checkout, func(ctx context.Context, r repo) error {
		if !rebaseForBranch(r) {
			return errors.New("the mounted branch has no rebase to recover")
		}
		if operation == "rebase-continue" {
			// Git reads the user's resolved index. Leave unrelated and
			// unresolved paths for the user to inspect rather than staging them.
			paths, err := r.call(ctx, "diff", "--cached", "--name-only", "--diff-filter=ACMR", "-z")
			if err != nil {
				return err
			}
			for _, name := range strings.Split(strings.TrimSuffix(paths, "\x00"), "\x00") {
				if name == "" {
					continue
				}
				if !managedPath(name) {
					return errors.New("rebase contains staged paths outside knowledge")
				}
				raw, err := r.call(ctx, "show", ":"+name)
				if err != nil {
					return err
				}
				if redact(raw, r.Path) != raw {
					return errors.New("resolved index contains sensitive data")
				}
			}
		}
		raw, err := r.call(ctx, "-c", "core.editor=true", "rebase", flag)
		if err == nil {
			out = redact(raw, r.Path)
		}
		return err
	})
	return out, err
}

func rebaseForBranch(r repo) bool {
	gitDir := filepath.Dir(r.lock)
	for _, kind := range []string{"rebase-merge", "rebase-apply"} {
		name, err := os.ReadFile(filepath.Join(gitDir, kind, "head-name"))
		if err == nil && strings.TrimSpace(string(name)) == "refs/heads/"+r.Branch {
			return true
		}
	}
	return false
}
