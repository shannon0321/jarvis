package agyhost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

func TestStderrTailOnlyReadsThisLaunch(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "host.stderr")
	const old = "old startup failure\n"
	p := Process{stderr: path, stderrFrom: int64(len(old))}
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := p.StderrTail(); got != "" {
		t.Fatalf("read another launch's stderr: %q", got)
	}
	if err := os.WriteFile(path, []byte(old+strings.Repeat("a", 600)+"\ndemo host failed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := p.StderrTail(); got != "demo host failed" {
		t.Fatalf("last line of this launch: %q", got)
	}
}

func TestHostLaunchUsesTheOwnerShellBeforeApplyingThePrivateProfile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	profile := []string{"HOME=/private profile", "ANTIGRAVITY_CLI_CONFIG_DIR=/private's data"}
	const launcher = `builtin eval -- 'agy "$@"'`
	spec := launchSpec{Launch: Launch{Binary: "/example/zsh", Invocation: launcher}, Home: "/example/home"}
	argv, env := spec.command(dir, profile)
	wantScript := "export HOME=" + shellcmd.QuotePOSIX("/private profile") + "\nexport ANTIGRAVITY_CLI_CONFIG_DIR=" +
		shellcmd.QuotePOSIX("/private's data") + "\n" + launcher
	want := []string{"/example/zsh", "-ic", wantScript, "persona", "acp", "--log-file", filepath.Join(dir, "agy.log")}
	if !slices.Equal(argv, want) || !slices.Equal(env, []string{"HOME=/example/home"}) {
		t.Fatalf("launch argv = %q, env = %q", argv, env)
	}
}

func TestTheOwnerShellCannotReplaceTheSessionAutoCompactThreshold(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	profile := []string{"HOME=/private"}
	const launcher = `agy "$@"`
	spec := launchSpec{Launch: Launch{Binary: "/example/zsh", Invocation: launcher}, Home: "/example/home",
		Env: []string{"PATH=/usr/bin", AutoCompactOverrideEnv + "=1000000"}}
	argv, _ := spec.command(dir, profile)
	wantScript := "export HOME=" + shellcmd.QuotePOSIX("/private") + "\nexport " + AutoCompactOverrideEnv + "=" +
		shellcmd.QuotePOSIX("1000000") + "\n" + launcher
	if len(argv) < 3 || argv[2] != wantScript || !slices.Equal(profile, []string{"HOME=/private"}) {
		t.Fatalf("launch script = %q, profile = %q", argv, profile)
	}
}

func TestHostCanReadARecordedNativeExecutable(t *testing.T) {
	t.Parallel()
	var spec launchSpec
	if err := json.Unmarshal([]byte(`{"Binary":"/example/agy","Home":"/example/home"}`), &spec); err != nil {
		t.Fatal(err)
	}
	profile := []string{"HOME=/private"}
	if argv, env := spec.command(t.TempDir(), profile); argv[0] != "/example/agy" || argv[1] != "acp" || !slices.Equal(env, profile) {
		t.Fatalf("legacy launch argv = %q, env = %q", argv, env)
	}
}

func TestDarwinProfilesShareHistoryAndKeepCachePrivate(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	data := filepath.Join(root, "shared")
	a, b := filepath.Join(root, "first"), filepath.Join(root, "second")
	for _, home := range []string{a, b} {
		if err := prepareDarwinData(home, data, ""); err != nil {
			t.Fatal(err)
		}
	}
	profile := func(home, entry string) string {
		return filepath.Join(home, ".gemini", "antigravity-cli", entry)
	}
	shared := filepath.Join(profile(a, "conversations"), "fixture")
	if err := os.WriteFile(shared, []byte("cascade"), 0o600); err != nil {
		t.Fatal(err)
	}
	if history, err := os.ReadFile(filepath.Join(profile(b, "conversations"), "fixture")); err != nil || string(history) != "cascade" {
		t.Fatalf("the second host lost shared history: %q, %v", history, err)
	}
	if err := os.Mkdir(profile(a, "mcp"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(profile(b, "mcp")); !os.IsNotExist(err) {
		t.Fatalf("the first host's MCP cache is visible to the second: %v", err)
	}
}

func TestDarwinProfileLinksCommandConfigsAndKeepsMCPPrivate(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	owner := filepath.Join(root, "account")
	cfg := Config{
		Home: owner, Data: filepath.Join(root, "shared"), Config: filepath.Join(root, "config"),
		NodeHome: filepath.Join(root, "node"),
	}
	for _, target := range []string{filepath.Join(owner, ".ssh"), filepath.Join(owner, ".gemini", "config"), filepath.Join(owner, ".local", "share", "antigravity-cli"),
		filepath.Join(owner, "Library", "Application Support", "Antigravity"), cfg.NodeHome} {
		if err := os.MkdirAll(target, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{".gitconfig", ".gemini/config/config.json", ".gemini/config/mcp_config.json"} {
		if err := os.WriteFile(filepath.Join(owner, path), []byte("owner fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(root, "first")
	config, err := prepareProfile("darwin", dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home")
	for name, target := range map[string]string{
		".gitconfig": filepath.Join(owner, ".gitconfig"), ".ssh": filepath.Join(owner, ".ssh"),
		".persona": cfg.NodeHome, ".gemini/config/config.json": filepath.Join(owner, ".gemini", "config", "config.json"),
		".local/share/antigravity-cli": filepath.Join(owner, ".local", "share", "antigravity-cli"),
	} {
		if got, err := os.Readlink(filepath.Join(home, name)); err != nil || got != target {
			t.Errorf("%s points to %q, %v, want %q", name, got, err, target)
		}
	}
	if config != mcpConfig(home) {
		t.Fatalf("MCP config went to %q", config)
	}
	if _, err := os.Lstat(config); !os.IsNotExist(err) {
		t.Fatalf("the owner MCP config leaked into the private home: %v", err)
	}
}

func TestDarwinHostResolvesCLICommandsFromLaunchdPath(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	got := strings.Split(strings.TrimPrefix(darwinPath(home, "/usr/bin:/bin"), "PATH="), string(os.PathListSeparator))
	if len(got) != 4 || got[2] != filepath.Join(home, ".local", "bin") ||
		got[3] != filepath.Join(home, ".local", "share", "antigravity-cli", "bin") {
		t.Fatalf("Darwin launch path = %v", got)
	}
}
