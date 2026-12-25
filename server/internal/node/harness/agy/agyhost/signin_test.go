//go:build linux || darwin

package agyhost

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPrivateSignInMapsOnlyThePlatformSelector(t *testing.T) {
	for _, layout := range []string{".config", "Library/Application Support", "custom-xdg"} {
		t.Run(layout, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			owner, home, xdg := filepath.Join(root, "owner"), filepath.Join(root, "private"), filepath.Join(root, "xdg")
			const name = "credential-user-scope"
			config := filepath.Join(owner, layout)
			src := filepath.Join(config, "antigravity")
			for _, dir := range []string{src, xdg, filepath.Join(home, "Library", "Application Support")} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			for _, file := range []string{name, "history.jsonl"} {
				if err := os.WriteFile(filepath.Join(src, file), []byte("fixture"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(src, filepath.Join(xdg, "antigravity")); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := mapSignIn(owner, config, home, xdg); err != nil {
					t.Fatal(err)
				}
			}
			for _, d := range []string{".config", "Library/Application Support", "../xdg"} {
				dst := filepath.Join(home, d, "antigravity")
				if link, err := os.Readlink(filepath.Join(dst, name)); err != nil || link != filepath.Join(src, name) {
					t.Fatalf("selector %s: %s %v", d, link, err)
				}
				if _, err := os.Stat(filepath.Join(dst, "history.jsonl")); !os.IsNotExist(err) {
					t.Fatal("history leaked")
				}
			}
			if err := os.Remove(filepath.Join(src, name)); err != nil {
				t.Fatal(err)
			}
			if err := mapSignIn(owner, config, home, xdg); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(filepath.Join(xdg, "antigravity", name)); !os.IsNotExist(err) {
				t.Fatal("stale account link")
			}
		})
	}
}

func TestNewSessionsUseManagedHistoryAndLeaveHostHistoryUntouched(t *testing.T) {
	for _, platform := range []string{"linux", "darwin"} {
		t.Run(platform, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			home := filepath.Join(root, "owner")
			cfg := Config{Home: home, Data: nativeData(home), History: filepath.Join(root, "managed"), Config: filepath.Join(home, ".config"), NodeHome: filepath.Join(root, "node")}
			dir := filepath.Join(root, "host")
			if _, err := prepareProfile(platform, dir, cfg); err != nil {
				t.Fatal(err)
			}
			data := privateData(dir)
			if platform == "darwin" {
				data = nativeData(filepath.Join(dir, "home"))
			}
			for _, key := range []string{"conversations", "brain", "presence"} {
				if err := os.WriteFile(filepath.Join(data, key, "new"), []byte("fixture"), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(filepath.Join(cfg.Data, key, "new")); !os.IsNotExist(err) {
					t.Fatal("session history reached the host")
				}
				if _, err := os.Stat(filepath.Join(cfg.History, key, "new")); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestServerEnvironmentProtectsTheHostHomeAndStripsInheritedProxies(t *testing.T) {
	root := t.TempDir()
	t.Setenv("http_proxy", "http://proxy.example.com")
	if err := os.WriteFile(filepath.Join(root, "launcher-environment.json"), []byte(`{"agy":{"strip_proxy_env":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	env, err := serverEnvironment(root, launchSpec{Home: "/owner", NodeHome: root}, []string{"HOME=/private"})
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, item := range env {
		switch item {
		case "HOME=/private", "PERSONA_REAL_HOME=/owner":
			found++
		case "http_proxy=http://proxy.example.com":
			t.Fatal("inherited proxy")
		}
	}
	if found != 2 {
		t.Fatal("lost home assignment")
	}
}

func TestTemporaryProfileKeepsWrapperAssetsButNoGlobalHooks(t *testing.T) {
	t.Parallel()
	owner := t.TempDir()
	bin := filepath.Join(".local", "share", "antigravity-cli", "bin")
	source := filepath.Join(owner, bin)
	if err := os.MkdirAll(source, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(mcpConfig(owner)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mcpConfig(owner), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	home, err := PrepareTemporaryHome(t.TempDir(), owner, nativeData(owner), filepath.Join(owner, ".config"))
	if err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(home, bin)); err != nil || target != source {
		t.Fatal(target, err)
	}
	if _, err := os.Stat(mcpConfig(home)); !os.IsNotExist(err) {
		t.Fatal("unexpected global tools")
	}
}

func TestUnifiedSignInFollowsTheAccountWithoutSharingHistory(t *testing.T) {
	t.Parallel()
	const marker = "antigravity-unified-session"
	const unified = "antigravity-oauth-token-unified"
	for _, platform := range []string{"darwin", "linux", "temporary"} {
		t.Run(platform, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			owner := filepath.Join(root, "owner")
			cfg := Config{Home: owner, Data: nativeData(owner), Config: filepath.Join(owner, ".config"), History: filepath.Join(root, "managed"), NodeHome: filepath.Join(root, "node")}
			if err := os.MkdirAll(cfg.Data, 0700); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{filepath.Join(accountDir(owner), marker), filepath.Join(cfg.Data, unified), filepath.Join(cfg.Data, "history.jsonl")} {
				if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			dir := filepath.Join(root, "host")
			home := filepath.Join(dir, "home")
			if platform == "temporary" {
				var err error
				home, err = PrepareTemporaryHome(dir, owner, cfg.Data, cfg.Config)
				if err != nil {
					t.Fatal(err)
				}
			} else if _, err := prepareProfile(platform, dir, cfg); err != nil {
				t.Fatal(err)
			}
			data, source := nativeData(home), cfg.Data
			if platform == "linux" {
				home, data, source = owner, privateData(dir), sharedMount(dir)
			}
			if _, err := os.Stat(filepath.Join(accountDir(home), marker)); err != nil {
				t.Errorf("unified sign-in selector: %v", err)
			}
			if got, err := os.Readlink(filepath.Join(data, unified)); err != nil || got != filepath.Join(source, unified) {
				t.Errorf("unified fallback: target %q, %v", got, err)
			}
			if _, err := os.Stat(filepath.Join(data, "history.jsonl")); !os.IsNotExist(err) {
				t.Fatal("history must remain private")
			}
		})
	}
}

func TestDarwinKeepsTheLoginHomeAndPinsThePrivateGeminiRoot(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "work tree's profile")
	private := filepath.Join(dir, "home")
	for _, launch := range []Launch{
		{Binary: "/example/bin/agy"},
		{Binary: "/example/bin/personad", Args: []string{"launch", "example"}},
		{Binary: "/bin/zsh", Invocation: `builtin eval -- 'example "$@"'`},
	} {
		spec := launchSpec{Launch: launch, Home: "/owner"}
		args, env := spec.unixCommand("darwin", dir)
		want := []string{"acp", "--log-file", filepath.Join(dir, "agy.log"), "--gemini-dir", accountDir(private)}
		if !slices.Equal(args[len(args)-len(want):], want) || !slices.Contains(env, "HOME=/owner") {
			t.Fatalf("profile for %s: %q, %q", launch.Binary, args, env)
		}
		for _, word := range append(args, env...) {
			if strings.Contains(word, "XDG_CONFIG_HOME=") || strings.Contains(word, "HOME="+private) {
				t.Fatalf("login domain replaced: %s", word)
			}
		}
		if launch.Invocation == "" && !slices.Contains(env, "ANTIGRAVITY_CLI_CONFIG_DIR="+nativeData(private)) {
			t.Fatal("missing private data root")
		}
	}
	spec := launchSpec{Launch: Launch{Binary: "/example/bin/agy"}, Home: "/owner", Mask: []string{"/owner/.agents/skills"}}
	_, env := spec.unixCommand("darwin", dir)
	if !slices.Contains(env, "HOME="+private) || !slices.Contains(env, "XDG_CONFIG_HOME="+filepath.Join(dir, "xdg")) {
		t.Fatalf("project scope leaked: %v", env)
	}
}

func TestPrivateHomeMirrorsModeChangesWithoutImportingMarkerContents(t *testing.T) {
	t.Parallel()
	owner := t.TempDir()
	dir := t.TempDir()
	marker := filepath.Join(accountDir(owner), "antigravity-unified-session")
	if err := os.MkdirAll(filepath.Dir(marker), 0700); err != nil {
		t.Fatal(err)
	}
	for _, present := range []bool{false, true, false} {
		if present {
			if err := os.WriteFile(marker, []byte("opaque"), 0600); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Remove(marker); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		home, err := PrepareTemporaryHome(dir, owner, nativeData(owner), filepath.Join(owner, ".config"))
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(filepath.Join(accountDir(home), filepath.Base(marker)))
		if present {
			if err != nil || !info.Mode().IsRegular() || info.Size() != 0 || info.Mode().Perm() != 0600 {
				t.Fatalf("mode marker = %v, %v", info, err)
			}
		} else if !os.IsNotExist(err) {
			t.Fatalf("stale marker: %v", err)
		}
	}
}

func TestUnifiedRefreshKeepsTheTwoSignInModesSeparate(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	data, private := filepath.Join(root, "data"), filepath.Join(root, "private")
	now := time.Unix(10, 0)
	for _, file := range []string{oauthTokenFile, unifiedTokenFile} {
		writeTimedFile(t, filepath.Join(data, file), file, now)
	}
	writeTimedFile(t, filepath.Join(private, unifiedTokenFile), "updated", now.Add(time.Minute))
	if err := linkAccountFiles(private, data, data); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{oauthTokenFile: oauthTokenFile, unifiedTokenFile: "updated"} {
		if data, err := os.ReadFile(filepath.Join(private, file)); err != nil || string(data) != want {
			t.Errorf("wrong sign-in mode for %s", file)
		}
	}
}
