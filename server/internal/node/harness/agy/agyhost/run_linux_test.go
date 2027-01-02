package agyhost

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
	"golang.org/x/sys/unix"
)

func TestLinuxHostPreservesNodeEnvironmentAndScopesMCPMounts(t *testing.T) {
	root := t.TempDir()
	home, data := filepath.Join(root, "account"), filepath.Join(root, "custom-data")
	env := map[string]string{
		"PATH":                     filepath.Join(root, "tools") + ":/usr/bin:/bin",
		"XDG_RUNTIME_DIR":          filepath.Join(root, "user-runtime"),
		"XDG_CONFIG_HOME":          filepath.Join(root, "user-config"),
		"XDG_STATE_HOME":           filepath.Join(root, "user-state"),
		"XDG_CACHE_HOME":           filepath.Join(root, "user-cache"),
		"XDG_DATA_HOME":            filepath.Join(root, "user-data"),
		"DBUS_SESSION_BUS_ADDRESS": "unix:path=" + filepath.Join(root, "user-runtime", "bus"),
	}
	for name, value := range env {
		t.Setenv(name, value)
	}
	t.Setenv("PERSONA_TEST_SECRET", "fixture")
	m := New(Config{Home: home, Data: data, NodeHome: root})
	for _, name := range []string{"first", "second"} {
		dir := filepath.Join(root, name)
		if err := m.prepare(dir, home, Launch{Binary: "fixture"}, &Binding{SessionID: name, Ticket: name}, Profile{}); err != nil {
			t.Fatal(err)
		}
		var spec launchSpec
		if err := readJSON(filepath.Join(dir, "launch.json"), &spec); err != nil {
			t.Fatal(err)
		}
		base := []string{"HOME=/service/home", "PATH=/usr/bin:/bin", "XDG_RUNTIME_DIR=/service/runtime"}
		_, profile := spec.unixCommand("linux", dir)
		gotEnv := identity.Environment(identity.Environment(base, spec.Env...), profile...)
		values := make(map[string]string, len(gotEnv))
		for _, entry := range gotEnv {
			key, value, _ := strings.Cut(entry, "=")
			values[key] = value
		}
		if values["HOME"] != home || values["ANTIGRAVITY_CLI_CONFIG_DIR"] != nativeData(home) || values["PERSONA_TEST_SECRET"] != "" {
			t.Fatalf("host environment has wrong profile or persisted secret: %v", gotEnv)
		}
		for key, value := range env {
			if values[key] != value {
				t.Errorf("%s = %q, want %q", key, values[key], value)
			}
		}
		want := []bindMount{
			{filepath.Join(dir, "mcp_config.json"), mcpConfig(home), unix.MS_BIND},
			{data, sharedMount(dir), unix.MS_BIND | unix.MS_REC},
			{privateData(dir), nativeData(home), unix.MS_BIND},
		}
		for _, name := range sharedData {
			if target, err := os.Readlink(filepath.Join(privateData(dir), name)); err != nil || target != filepath.Join(sharedMount(dir), name) {
				t.Fatalf("private %s links to %q, %v", name, target, err)
			}
		}
		if _, err := os.Lstat(filepath.Join(privateData(dir), conversationSummaries)); !os.IsNotExist(err) {
			t.Fatalf("a server starts with conversation summaries: %v", err)
		}
		if got := profileMounts(dir, spec); !reflect.DeepEqual(got, want) {
			t.Fatalf("mounts = %v, want %v", got, want)
		}
		var private struct {
			MCPServers map[string]struct{ Args []string }
		}
		if err := readJSON(want[0].source, &private); err != nil {
			t.Fatal(err)
		}
		if len(private.MCPServers) != 1 || !reflect.DeepEqual(private.MCPServers["persona"].Args, []string{"node-agy-mcp", dir}) {
			t.Fatalf("private MCP config for %s = %+v", name, private)
		}
		if name == "first" {
			if got, err := os.ReadFile(mcpConfig(home)); err != nil || string(got) != "{\"mcpServers\":{}}\n" {
				t.Fatalf("new mount target = %q, %v", got, err)
			}
			if err := os.WriteFile(mcpConfig(home), []byte("owner config"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got, err := os.ReadFile(mcpConfig(home)); err != nil || string(got) != "owner config" {
		t.Fatalf("preparing another host overwrote the owner config: %q, %v", got, err)
	}
}

func TestLinuxHostSharesSignInTokenAndReplacesPrivateFiles(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	home, data := filepath.Join(root, "account"), filepath.Join(root, "shared-data")
	dir := filepath.Join(root, "session")
	private := privateData(dir)
	if err := os.MkdirAll(private, 0o700); err != nil {
		t.Fatal(err)
	}
	// Simulate an existing host created before sign-in files were shared.
	for _, name := range []string{"installation_id", "antigravity-oauth-token"} {
		if err := os.WriteFile(filepath.Join(private, name), []byte("stale-private"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := New(Config{Home: home, Data: data, NodeHome: root})
	if err := m.prepare(dir, home, Launch{Binary: "fixture"}, &Binding{SessionID: "s1", Ticket: "t1"}, Profile{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"antigravity-oauth-token", "installation_id"} {
		got, err := os.Readlink(filepath.Join(private, name))
		want := filepath.Join(sharedMount(dir), name)
		if err != nil || got != want {
			t.Fatalf("private %s link = %q (%v), want %q", name, got, err, want)
		}
		if info, err := os.Stat(filepath.Join(data, name)); err == nil && info.IsDir() {
			t.Fatalf("shared %s must not be created as a directory", name)
		}
	}
}

func TestLinuxHostPreservesRefreshedTokenBeforeRestoringSharedLink(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	home, data := filepath.Join(root, "account"), filepath.Join(root, "shared-data")
	dir := filepath.Join(root, "session")
	m := New(Config{Home: home, Data: data, NodeHome: root})

	baseTime := time.Date(2026, time.January, 4, 10, 0, 0, 0, time.UTC)
	sharedToken := filepath.Join(data, "antigravity-oauth-token")
	sharedInstall := filepath.Join(data, "installation_id")
	writeTimedFile(t, sharedToken, "linux-token-initial", baseTime)
	writeTimedFile(t, sharedInstall, "install-canonical", baseTime)

	if err := m.prepare(dir, home, Launch{Binary: "fixture"}, &Binding{SessionID: "s1", Ticket: "t1"}, Profile{}); err != nil {
		t.Fatal(err)
	}

	private := privateData(dir)
	privateToken := filepath.Join(private, "antigravity-oauth-token")
	privateInstall := filepath.Join(private, "installation_id")
	summaries := filepath.Join(private, conversationSummaries)

	// Simulate an atomic OAuth refresh inside the Linux host namespace and a leftover summary file.
	writeTimedFile(t, privateToken, "linux-token-refreshed", baseTime.Add(3*time.Minute))
	writeTimedFile(t, privateInstall, "install-overwritten", baseTime.Add(3*time.Minute))
	if err := os.WriteFile(summaries, []byte("summary"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := m.prepare(dir, home, Launch{Binary: "fixture"}, &Binding{SessionID: "s1", Ticket: "t2"}, Profile{}); err != nil {
		t.Fatal(err)
	}

	if got, err := os.Readlink(privateToken); err != nil || got != filepath.Join(sharedMount(dir), "antigravity-oauth-token") {
		t.Fatalf("private token link = %q (%v)", got, err)
	}
	if got, err := os.ReadFile(sharedToken); err != nil || string(got) != "linux-token-refreshed" {
		t.Fatalf("shared token = %q (%v), want linux-token-refreshed", got, err)
	}
	if got, err := os.ReadFile(sharedInstall); err != nil || string(got) != "install-canonical" {
		t.Fatalf("shared installation_id = %q (%v), want install-canonical", got, err)
	}
	if _, err := os.Lstat(summaries); !os.IsNotExist(err) {
		t.Fatalf("conversation summaries survived prepare: %v", err)
	}

	// Verify an older private regular file never clobbers a newer shared token on Linux either.
	writeTimedFile(t, privateToken, "linux-token-stale", baseTime.Add(time.Minute))
	writeTimedFile(t, sharedToken, "linux-token-newest", baseTime.Add(10*time.Minute))
	if err := m.prepare(dir, home, Launch{Binary: "fixture"}, &Binding{SessionID: "s1", Ticket: "t3"}, Profile{}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(sharedToken); err != nil || string(got) != "linux-token-newest" {
		t.Fatalf("shared token clobbered by older private file: %q (%v)", got, err)
	}
}

func TestServerEnvironmentStripsGatewayVarsForNonManagedOAuth(t *testing.T) {
	t.Setenv("AGY_LLM_GATEWAY_URL", "https://gw.example.com/v1")
	t.Setenv("AGY_LLM_GATEWAY_API_KEY", "sk-leak")
	directVars := strings.Fields(directEnvVarsRaw)
	for _, k := range directVars {
		t.Setenv(k, "stray-value")
	}

	dir := t.TempDir()
	nodeHome := t.TempDir()

	// Non-managed native OAuth launch (Invocation == "" && len(Args) == 0) strips gateway & direct-BYOK env vars.
	oauthEnv, err := serverEnvironment(dir, launchSpec{
		Launch:   Launch{Binary: "/example/agy"},
		Home:     t.TempDir(),
		NodeHome: nodeHome,
	}, nil)
	if err != nil {
		t.Fatalf("serverEnvironment(oauth): %v", err)
	}
	for _, k := range append([]string{"AGY_LLM_GATEWAY_URL", "AGY_LLM_GATEWAY_API_KEY"}, directVars...) {
		if got := shellcmd.EnvValue(oauthEnv, k); got != "" {
			t.Errorf("non-managed OAuth env leaked %s=%q", k, got)
		}
	}

	// Managed personad launch (len(Args) > 0) does NOT strip before personad launch resolves its own clear/env.
	managedEnv, err := serverEnvironment(dir, launchSpec{
		Launch:   Launch{Binary: "/example/personad", Args: []string{"launch", "agy-gw"}},
		Home:     t.TempDir(),
		NodeHome: nodeHome,
	}, nil)
	if err != nil {
		t.Fatalf("serverEnvironment(managed): %v", err)
	}
	if got := shellcmd.EnvValue(managedEnv, "AGY_LLM_GATEWAY_URL"); got != "https://gw.example.com/v1" {
		t.Errorf("managed launch env unexpectedly stripped AGY_LLM_GATEWAY_URL: %q", got)
	}
}
