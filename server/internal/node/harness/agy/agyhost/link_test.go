package agyhost

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/managerconf"
)

func writeTimedFile(t *testing.T, path, content string, modTime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := managerconf.WriteFileAtomic(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatal(err)
	}
}

func TestDarwinProfileHealsAtomicTokenRefreshWithoutLosingCredentials(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	owner := filepath.Join(root, "owner")
	data := filepath.Join(root, "shared-data")
	cfg := Config{
		Home:     owner,
		Data:     data,
		Config:   filepath.Join(root, "xdg-config"),
		NodeHome: filepath.Join(root, "node-home"),
	}
	for _, folder := range []string{owner, data, cfg.Config, cfg.NodeHome} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	baseTime := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	sharedToken := filepath.Join(data, "antigravity-oauth-token")
	ownerCLIConfig := cliConfig(owner)
	writeTimedFile(t, sharedToken, "token-initial", baseTime)
	writeTimedFile(t, ownerCLIConfig, `{"theme":"owner"}`, baseTime)

	firstDir := filepath.Join(root, "hosts", "agy-first")
	if _, err := prepareProfile("darwin", firstDir, cfg); err != nil {
		t.Fatalf("initial prepareProfile failed: %v", err)
	}

	hostHome := filepath.Join(firstDir, "home")
	hostToken := filepath.Join(nativeData(hostHome), "antigravity-oauth-token")
	if got, err := os.Readlink(hostToken); err != nil || got != sharedToken {
		t.Fatalf("initial token link = %q (%v), want %q", got, err, sharedToken)
	}

	// Simulate atomic temp-file + rename writes performed by the CLI during a turn,
	// which replace the profile symlinks with regular files.
	writeTimedFile(t, hostToken, "token-refreshed", baseTime.Add(5*time.Minute))
	writeTimedFile(t, cliConfig(hostHome), `{"theme":"mutated"}`, baseTime.Add(5*time.Minute))
	if info, err := os.Lstat(hostToken); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("expected regular file after atomic refresh, got mode %v (%v)", info, err)
	}

	if _, err := prepareProfile("darwin", firstDir, cfg); err != nil {
		if errors.Is(err, syscall.EINVAL) {
			t.Fatalf("prepareProfile failed with EINVAL on regular token file: %v", err)
		}
		t.Fatalf("prepareProfile after atomic refresh failed: %v", err)
	}

	if got, err := os.Readlink(hostToken); err != nil || got != sharedToken {
		t.Fatalf("healed token link = %q (%v), want %q", got, err, sharedToken)
	}
	raw, err := os.ReadFile(sharedToken)
	if err != nil || string(raw) != "token-refreshed" {
		t.Fatalf("shared token = %q (%v), want refreshed credential", raw, err)
	}
	info, err := os.Stat(sharedToken)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("shared token mode = %v (%v), want 0600", info, err)
	}
	if got, err := os.Readlink(cliConfig(hostHome)); err != nil || got != ownerCLIConfig {
		t.Fatalf("healed config link = %q (%v), want %q", got, err, ownerCLIConfig)
	}
	if ownerConfig, err := os.ReadFile(ownerCLIConfig); err != nil || string(ownerConfig) != `{"theme":"owner"}` {
		t.Fatalf("owner config changed: %q (%v)", ownerConfig, err)
	}

	secondDir := filepath.Join(root, "hosts", "agy-second")
	if _, err := prepareProfile("darwin", secondDir, cfg); err != nil {
		t.Fatalf("second session prepareProfile failed: %v", err)
	}
	secondToken := filepath.Join(nativeData(filepath.Join(secondDir, "home")), "antigravity-oauth-token")
	if got, err := os.ReadFile(secondToken); err != nil || string(got) != "token-refreshed" {
		t.Fatalf("second session read token = %q (%v), want refreshed credential", got, err)
	}
}

func TestProfileLinkPreservesNewerSharedTokenAndAdoptsInitialSignIn(t *testing.T) {
	t.Parallel()
	baseTime := time.Date(2026, time.January, 2, 8, 0, 0, 0, time.UTC)

	t.Run("older_private_file_does_not_clobber_newer_shared_token", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		data := filepath.Join(root, "shared")
		home := filepath.Join(root, "host", "home")
		sharedToken := filepath.Join(data, "antigravity-oauth-token")
		hostToken := filepath.Join(nativeData(home), "antigravity-oauth-token")

		writeTimedFile(t, hostToken, "stale-private-token", baseTime)
		writeTimedFile(t, sharedToken, "newer-shared-token", baseTime.Add(10*time.Minute))

		if err := prepareDarwinData(home, data, ""); err != nil {
			t.Fatalf("prepareDarwinData failed: %v", err)
		}
		if got, err := os.Readlink(hostToken); err != nil || got != sharedToken {
			t.Fatalf("host token link = %q (%v), want %q", got, err, sharedToken)
		}
		if got, err := os.ReadFile(sharedToken); err != nil || string(got) != "newer-shared-token" {
			t.Fatalf("shared token = %q (%v), want newer-shared-token", got, err)
		}
	})

	t.Run("empty_private_file_never_overwrites_shared_token", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		data := filepath.Join(root, "shared")
		home := filepath.Join(root, "host", "home")
		sharedToken := filepath.Join(data, "antigravity-oauth-token")
		hostToken := filepath.Join(nativeData(home), "antigravity-oauth-token")

		writeTimedFile(t, sharedToken, "valid-shared-token", baseTime)
		writeTimedFile(t, hostToken, " \n\t ", baseTime.Add(10*time.Minute))

		if err := prepareDarwinData(home, data, ""); err != nil {
			t.Fatalf("prepareDarwinData failed: %v", err)
		}
		if got, err := os.Readlink(hostToken); err != nil || got != sharedToken {
			t.Fatalf("host token link = %q (%v), want %q", got, err, sharedToken)
		}
		if got, err := os.ReadFile(sharedToken); err != nil || string(got) != "valid-shared-token" {
			t.Fatalf("shared token = %q (%v), want valid-shared-token", got, err)
		}
	})

	t.Run("first_sign_in_in_private_profile_promotes_to_missing_shared_data", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		data := filepath.Join(root, "missing-shared-dir", "data")
		home := filepath.Join(root, "host", "home")
		sharedToken := filepath.Join(data, "antigravity-oauth-token")
		hostToken := filepath.Join(nativeData(home), "antigravity-oauth-token")

		writeTimedFile(t, hostToken, "first-login-token", baseTime)

		if err := prepareDarwinData(home, data, ""); err != nil {
			t.Fatalf("prepareDarwinData failed: %v", err)
		}
		if got, err := os.Readlink(hostToken); err != nil || got != sharedToken {
			t.Fatalf("host token link = %q (%v), want %q", got, err, sharedToken)
		}
		if got, err := os.ReadFile(sharedToken); err != nil || string(got) != "first-login-token" {
			t.Fatalf("shared token = %q (%v), want first-login-token", got, err)
		}
	})
}

func TestProfileLinkHealsStaleTargetsCreatesMissingParentsAndProtectsDirectories(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	oldTarget := filepath.Join(root, "old-target")
	newTarget := filepath.Join(root, "new-target")
	if err := os.WriteFile(oldTarget, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newTarget, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Parent directories do not exist yet.
	linkPath := filepath.Join(root, "nested", "profile", "entry")
	if err := link(linkPath, oldTarget); err != nil {
		t.Fatalf("create link in missing parent failed: %v", err)
	}
	if err := link(linkPath, oldTarget); err != nil {
		t.Fatalf("idempotent link check failed: %v", err)
	}

	// Retargeting an existing symlink updates the link without mutating oldTarget.
	if err := link(linkPath, newTarget); err != nil {
		t.Fatalf("retarget existing symlink failed: %v", err)
	}
	if got, err := os.Readlink(linkPath); err != nil || got != newTarget {
		t.Fatalf("retargeted link = %q (%v), want %q", got, err, newTarget)
	}
	if oldRaw, err := os.ReadFile(oldTarget); err != nil || string(oldRaw) != "old" {
		t.Fatalf("old target changed: %q (%v)", oldRaw, err)
	}

	// Removing an optional upstream file clears the stale link on the next prepare.
	optionalSource := filepath.Join(root, "optional-source")
	optionalLink := filepath.Join(root, "nested", "optional-link")
	if err := os.WriteFile(optionalSource, []byte("present"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := linkIfPresent(optionalLink, optionalSource); err != nil {
		t.Fatalf("linkIfPresent failed: %v", err)
	}
	if err := os.Remove(optionalSource); err != nil {
		t.Fatal(err)
	}
	if err := linkIfPresent(optionalLink, optionalSource); err != nil {
		t.Fatalf("linkIfPresent after source removal failed: %v", err)
	}
	if _, err := os.Lstat(optionalLink); !os.IsNotExist(err) {
		t.Fatalf("dangling optional link remained: %v", err)
	}

	// A real directory must never be deleted when a symlink is expected.
	realDir := filepath.Join(root, "real-directory")
	keepFile := filepath.Join(realDir, "transcript.jsonl")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keepFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := link(realDir, newTarget); err == nil {
		t.Fatal("expected error when replacing a real directory with a symlink")
	}
	if got, err := os.ReadFile(keepFile); err != nil || string(got) != "keep" {
		t.Fatalf("real directory content was damaged: %q (%v)", got, err)
	}
}

func TestConcurrentProfileWakeupsHealRefreshedTokensWithoutRaces(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	owner := filepath.Join(root, "owner")
	data := filepath.Join(root, "shared")
	cfg := Config{
		Home:     owner,
		Data:     data,
		Config:   filepath.Join(root, "config"),
		NodeHome: filepath.Join(root, "node"),
	}
	for _, folder := range []string{owner, data, cfg.Config, cfg.NodeHome} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	baseTime := time.Date(2026, time.January, 3, 9, 0, 0, 0, time.UTC)
	sharedToken := filepath.Join(data, "antigravity-oauth-token")
	writeTimedFile(t, sharedToken, "token-0", baseTime)

	const sessions = 12
	dirs := make([]string, sessions)
	newestIndex := sessions - 1
	wantToken := fmt.Sprintf("token-%d", newestIndex)

	for i := range sessions {
		dir := filepath.Join(root, "hosts", fmt.Sprintf("agy-session-%02d", i))
		dirs[i] = dir
		if _, err := prepareProfile("darwin", dir, cfg); err != nil {
			t.Fatalf("initial prepare %d: %v", i, err)
		}
		hostToken := filepath.Join(nativeData(filepath.Join(dir, "home")), "antigravity-oauth-token")
		switch {
		case i%3 == 0 || i == newestIndex:
			// Simulate concurrent sessions that refreshed at distinct instants.
			writeTimedFile(t, hostToken, fmt.Sprintf("token-%d", i), baseTime.Add(time.Duration(i+1)*time.Minute))
		case i%3 == 1:
			// Simulate a stale private regular file older than the initial token.
			writeTimedFile(t, hostToken, fmt.Sprintf("stale-%d", i), baseTime.Add(-time.Minute))
		default:
			// Keep as symlink, or retarget one to an outdated path.
			if err := os.Remove(hostToken); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(root, "obsolete-token"), hostToken); err != nil {
				t.Fatal(err)
			}
		}
	}

	start := make(chan struct{})
	errs := make(chan error, sessions+4)
	var wg sync.WaitGroup
	for i := range sessions {
		dir := dirs[i]
		wg.Go(func() {
			<-start
			_, err := prepareProfile("darwin", dir, cfg)
			errs <- err
		})
	}
	// Also exercise concurrent healing against the exact same host directory.
	for range 4 {
		wg.Go(func() {
			<-start
			_, err := prepareProfile("darwin", dirs[0], cfg)
			errs <- err
		})
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent prepareProfile failed: %v", err)
		}
	}

	gotShared, err := os.ReadFile(sharedToken)
	if err != nil || string(gotShared) != wantToken {
		t.Fatalf("shared token after concurrent wakeups = %q (%v), want %q", gotShared, err, wantToken)
	}
	for i, dir := range dirs {
		hostToken := filepath.Join(nativeData(filepath.Join(dir, "home")), "antigravity-oauth-token")
		if target, err := os.Readlink(hostToken); err != nil || target != sharedToken {
			t.Fatalf("session %d token link = %q (%v), want %q", i, target, err, sharedToken)
		}
	}
}

func TestDarwinProfilePreservesCLICreatedEntriesWhenOptionalOwnerPathsAreAbsent(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	owner := filepath.Join(root, "owner")
	data := filepath.Join(root, "shared-data")
	cfg := Config{
		Home:     owner,
		Data:     data,
		Config:   filepath.Join(root, "xdg-config"),
		NodeHome: filepath.Join(root, "node-home"),
	}
	for _, folder := range []string{owner, data, cfg.Config, cfg.NodeHome} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ownerGitconfig := filepath.Join(owner, ".gitconfig")
	if err := os.WriteFile(ownerGitconfig, []byte("[user]\n\tname = fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(root, "hosts", "agy-optional")
	if _, err := prepareProfile("darwin", dir, cfg); err != nil {
		t.Fatalf("initial prepareProfile failed: %v", err)
	}

	home := filepath.Join(dir, "home")
	privateFiles := map[string]string{
		filepath.Join(dir, "xdg", "antigravity", "state.json"):                             `{"xdg":true}`,
		filepath.Join(dir, "xdg-data", "antigravity-cli", "cache.json"):                    `{"xdgData":true}`,
		filepath.Join(nativeData(home), "builtin", "manifest.json"):                        `{"builtin":true}`,
		filepath.Join(home, "Library", "Application Support", "Antigravity", "prefs.json"): `{"prefs":true}`,
		filepath.Join(home, ".local", "share", "antigravity-cli", "runtime.json"):          `{"runtime":true}`,
		cliConfig(home): `{"createdBy":"cli"}`,
	}
	for path, body := range privateFiles {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Remove the owner's optional .gitconfig so only the symlinked entry becomes dangling.
	if err := os.Remove(ownerGitconfig); err != nil {
		t.Fatal(err)
	}

	if _, err := prepareProfile("darwin", dir, cfg); err != nil {
		t.Fatalf("second prepareProfile with CLI-created private entries failed: %v", err)
	}

	for path, want := range privateFiles {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("CLI-created entry %s = %q (%v), want %q", path, got, err, want)
		}
	}
	if _, err := os.Lstat(filepath.Join(home, ".gitconfig")); !os.IsNotExist(err) {
		t.Fatalf("dangling symlink for removed optional source remained: %v", err)
	}
}
