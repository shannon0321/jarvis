package agyhost

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// linkAccountFiles preserves atomic refreshes separately for both CLI sign-in
// modes. On Linux the original data directory is visible at the shared mount.
func linkAccountFiles(private, data, visible string) error {
	for _, name := range []string{oauthTokenFile, unifiedTokenFile, installationIDFile} {
		path := filepath.Join(private, name)
		if err := syncSharedFile(path, filepath.Join(data, name), name != installationIDFile); err != nil {
			return err
		}
		target := filepath.Join(visible, name)
		if visible == data {
			if err := linkIfPresent(path, target); err != nil {
				return err
			}
		} else if err := link(path, target); err != nil {
			return err
		}
	}
	return nil
}

// mirrorSignInMode mirrors only the presence of the account's mode marker.
// The CLI checks it relative to HOME even when ACP uses --gemini-dir.
func mirrorSignInMode(owner, home string) error {
	const marker = "antigravity-unified-session"
	path := filepath.Join(accountDir(home), marker)
	_, err := os.Stat(filepath.Join(accountDir(owner), marker))
	if errors.Is(err, os.ErrNotExist) {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err != nil {
		return err
	}
	return prepareMountFile(path, "")
}

// mapSignIn exposes the CLI's account selector in its platform configuration
// directory and the private XDG directory. Desktop state, caches, history and
// hooks are never imported. A previous directory link must be detached before
// creating a file under it, or the write would land in the owner's profile.
func mapSignIn(owner, config, home, xdg string) error {
	if owner == "" {
		return nil
	}
	if err := mirrorSignInMode(owner, home); err != nil {
		return err
	}
	const file = "credential-user-scope"
	freedesktop := filepath.Join(owner, ".config", "antigravity")
	app := filepath.Join(owner, "Library", "Application Support", "antigravity")
	desktop := filepath.Join(filepath.Dir(app), "Antigravity")
	if config == "" {
		config = filepath.Dir(freedesktop)
	}
	preferred := filepath.Join(config, "antigravity")
	source := ""
	for _, dir := range []string{preferred, freedesktop, app, desktop} {
		path := filepath.Join(dir, file)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("invalid Antigravity sign-in file %s", file)
		}
		source = path
		break
	}
	for _, dst := range []string{filepath.Join(home, ".config", "antigravity"), filepath.Join(home, "Library", "Application Support", "antigravity"), filepath.Join(xdg, "antigravity")} {
		if err := unlinkDirectoryAlias(dst); err != nil {
			return err
		}
		if err := linkIfPresent(filepath.Join(dst, file), source); err != nil {
			return err
		}
	}
	return nil
}

func unlinkDirectoryAlias(dir string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return os.Remove(dir)
	}
	return nil
}

// PrepareTemporaryHome gives noninteractive checks only the CLI assets and
// sign-in files. No global hooks, server settings or history are linked.
func PrepareTemporaryHome(dir, owner, data, config string) (string, error) {
	home := filepath.Join(dir, "agy-home")
	private := nativeData(home)
	if err := os.MkdirAll(private, 0o700); err != nil {
		return "", err
	}
	for _, name := range []string{oauthTokenFile, unifiedTokenFile, installationIDFile, "bin", "builtin"} {
		if err := linkIfPresent(filepath.Join(private, name), filepath.Join(data, name)); err != nil {
			return "", err
		}
	}
	// Install scripts can launch the vendor executable relative to HOME.
	if owner != "" {
		bin := filepath.Join(".local", "share", "antigravity-cli", "bin")
		if err := linkIfPresent(filepath.Join(home, bin), filepath.Join(owner, bin)); err != nil {
			return "", err
		}
	}
	if err := mapSignIn(owner, config, home, filepath.Join(home, ".config")); err != nil {
		return "", err
	}
	return home, nil
}
