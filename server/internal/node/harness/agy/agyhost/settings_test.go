package agyhost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
)

func readSettings(t *testing.T, path string) map[string]any {
	t.Helper()
	var settings map[string]any
	if err := readJSON(path, &settings); err != nil {
		t.Fatal(err)
	}
	return settings
}

func TestServerSettingsKeepTheOwnersAndRouteApprovalsThroughPersona(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	owner := filepath.Join(dir, "owner.json")
	body := "\xEF\xBB\xBF" + `{"model":"fixture-model","agentMode":"auto","toolPermission":"always-proceed","permissions":{"allow":["command(git)"]}}`
	if err := os.WriteFile(owner, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "server.json")
	if err := writeSettings(path, owner, Profile{}); err != nil {
		t.Fatal(err)
	}
	got := readSettings(t, path)
	if got["model"] != "fixture-model" || got["agentMode"] != "" || got["toolPermission"] != "request-review" || got["permissions"] == nil {
		t.Fatalf("server settings = %v", got)
	}
	if _, set := got["contextWindow"]; set {
		t.Fatalf("an unset window replaced the owner's: %v", got)
	}
	if raw, err := os.ReadFile(owner); err != nil || string(raw) != body {
		t.Fatalf("the owner's settings changed: %q, %v", raw, err)
	}
}

func TestBypassServersRunPersonasToolsWithoutAnApprovalRoundTrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	owner := filepath.Join(dir, "owner.json")
	body := `{"toolPermission":"always-proceed","permissions":{"allow":["command(git)"],"deny":["mcp(fixture/drop)"]}}`
	if err := os.WriteFile(owner, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	allowOf := func(settings map[string]any) []any {
		permissions, _ := settings["permissions"].(map[string]any)
		allow, _ := permissions["allow"].([]any)
		return allow
	}
	path := filepath.Join(dir, "server.json")
	if err := writeSettings(path, owner, Profile{Bypass: true}); err != nil {
		t.Fatal(err)
	}
	got := readSettings(t, path)
	// Commands and edits still ask the controller, which answers by the session's current mode.
	if got["toolPermission"] != "request-review" || got["agentMode"] != "" {
		t.Fatalf("bypass settings = %v", got)
	}
	if allow := allowOf(got); !slices.Equal(allow, []any{"command(git)", personaToolGrant}) {
		t.Fatalf("bypass allow rules = %v", allow)
	}
	if deny := got["permissions"].(map[string]any)["deny"]; !slices.Equal(deny.([]any), []any{"mcp(fixture/drop)"}) {
		t.Fatalf("the owner's deny rules changed: %v", deny)
	}
	// A server written again keeps one grant.
	if err := os.WriteFile(owner, []byte(`{"permissions":{"allow":["mcp(persona/*)"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeSettings(path, owner, Profile{Bypass: true}); err != nil {
		t.Fatal(err)
	}
	if allow := allowOf(readSettings(t, path)); !slices.Equal(allow, []any{personaToolGrant}) {
		t.Fatalf("repeated grant = %v", allow)
	}
	// Default and plan servers keep asking about Persona's tools.
	if err := writeSettings(path, filepath.Join(dir, "missing.json"), Profile{}); err != nil {
		t.Fatal(err)
	}
	if allow := allowOf(readSettings(t, path)); len(allow) != 0 {
		t.Fatalf("a default server was granted %v", allow)
	}
	if err := writeSettings(path, filepath.Join(dir, "missing.json"), Profile{ReadOnly: true, Bypass: true}); err != nil {
		t.Fatal(err)
	}
	if got := readSettings(t, path); len(allowOf(got)) != 0 || got["toolPermission"] != "strict" {
		t.Fatalf("a read-only server was granted %v", got)
	}
	if err := os.WriteFile(owner, []byte(`{"permissions":{"allow":"mcp(*)"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeSettings(path, owner, Profile{Bypass: true}); err == nil {
		t.Fatal("malformed allow rules were replaced")
	}
}

func TestReadOnlyServersAskBeforeEveryActionAndKeepTheirWindow(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "server.json")
	if err := writeSettings(path, filepath.Join(dir, "missing.json"), Profile{ReadOnly: true, Window: 900_000}); err != nil {
		t.Fatal(err)
	}
	got := readSettings(t, path)
	if got["toolPermission"] != "strict" || got["contextWindow"] != "900K" || got["agentMode"] != "" {
		t.Fatalf("read-only settings = %v", got)
	}
}

func TestAWindowBecomesTheSmallestCLIPresetThatHoldsIt(t *testing.T) {
	t.Parallel()
	for tokens, want := range map[uint32]string{
		0:         "",
		100_000:   "256K",
		256_000:   "256K",
		256_001:   "512K",
		512_000:   "512K",
		512_001:   "900K",
		800_000:   "900K",
		900_000:   "900K",
		1_000_000: "900K",
		1_900_000: "900K",
	} {
		if got := agy.ContextWindowPreset(tokens); got != want {
			t.Errorf("ContextWindowPreset(%d) = %q, want %q", tokens, got, want)
		}
	}
	dir := t.TempDir()
	owner := filepath.Join(dir, "owner.json")
	if err := os.WriteFile(owner, []byte(`{"contextWindow":"256K"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "server.json")
	if err := writeSettings(path, owner, Profile{Window: 1_000_000}); err != nil {
		t.Fatal(err)
	}
	if got := readSettings(t, path)["contextWindow"]; got != "900K" {
		t.Fatalf("a 1000000-token window wrote contextWindow %v, want the CLI's largest preset", got)
	}
	if err := writeSettings(path, owner, Profile{}); err != nil {
		t.Fatal(err)
	}
	if got := readSettings(t, path)["contextWindow"]; got != "256K" {
		t.Fatalf("an unset window replaced the owner's preset with %v", got)
	}
}

func TestTheSessionWindowReachesTheCLIAsItsExactAutoCompactThreshold(t *testing.T) {
	t.Setenv(AutoCompactOverrideEnv, "123K")
	override := func(env []string) []string {
		var found []string
		for _, entry := range env {
			if strings.HasPrefix(entry, AutoCompactOverrideEnv+"=") {
				found = append(found, entry)
			}
		}
		return found
	}
	if got := override(hostEnvironment(t.TempDir(), Profile{})); len(got) != 0 {
		t.Fatalf("a session with no window set %q", got)
	}
	env := hostEnvironment(t.TempDir(), Profile{Window: 1_000_000})
	if got := override(env); !slices.Equal(got, []string{AutoCompactOverrideEnv + "=1000000"}) {
		t.Fatalf("session override = %q", got)
	}
	// The launch environment replaces the value the node inherited.
	if got := override(identity.Environment(os.Environ(), env...)); !slices.Equal(got, []string{AutoCompactOverrideEnv + "=1000000"}) {
		t.Fatalf("server override = %q, want the session's over the node's", got)
	}

	root := t.TempDir()
	m := New(Config{Root: root, Data: filepath.Join(root, "data"), Home: filepath.Join(root, "home"), NodeHome: root})
	workspace := filepath.Join(root, "work")
	for _, tc := range []struct {
		name    string
		profile Profile
		want    []string
	}{
		{"agy-window", Profile{Window: 960_000}, []string{AutoCompactOverrideEnv + "=960000"}},
		{"agy-owner", Profile{}, nil},
	} {
		dir := filepath.Join(root, tc.name)
		if err := m.prepare(dir, workspace, Launch{Binary: "fixture"}, nil, tc.profile); err != nil {
			t.Fatal(err)
		}
		var spec launchSpec
		if err := readJSON(filepath.Join(dir, "launch.json"), &spec); err != nil {
			t.Fatal(err)
		}
		if got := override(spec.Env); !slices.Equal(got, tc.want) {
			t.Fatalf("launch.json override for %+v = %q, want %q", tc.profile, got, tc.want)
		}
		if got := spec.sessionEnvironment(); !slices.Equal(got, tc.want) {
			t.Fatalf("session environment for %+v = %q, want %q", tc.profile, got, tc.want)
		}
	}
}

func TestPrivateProfilesKeepSettingsOutOfTheSharedData(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	data := filepath.Join(root, "shared")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "settings.json"), []byte(`{"model":"owner"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "host", "home")
	if err := prepareDarwinData(home, data, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(nativeData(home), "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("the private profile links the owner's settings: %v", err)
	}
	if got := settingsPath("darwin", filepath.Join(root, "host")); got != filepath.Join(nativeData(home), "settings.json") {
		t.Fatalf("private settings path = %q", got)
	}
	if got := settingsPath("linux", filepath.Join(root, "host")); got != filepath.Join(root, "host", "data", "settings.json") {
		t.Fatalf("Linux settings path = %q", got)
	}
}

func TestRetiringLanguageServersRemovesOnlyTheirEndpoints(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	legacy, current := filepath.Join(root, "agy-legacy"), filepath.Join(root, "agy-current")
	for _, dir := range []string{legacy, current} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeJSON(filepath.Join(dir, "launch.json"), launchSpec{NodeHome: root}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"agy-ls.json", "csrf"} {
		if err := os.WriteFile(filepath.Join(legacy, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeJSON(filepath.Join(current, processRecord), record{PID: 1}); err != nil {
		t.Fatal(err)
	}
	var stopped []string
	stop := func(_ context.Context, gotRoot, id, dir string) error {
		if gotRoot != root || dir != filepath.Join(root, id) {
			t.Fatalf("stop(%q, %q, %q)", gotRoot, id, dir)
		}
		stopped = append(stopped, id)
		return nil
	}
	if err := retireLanguageServers(t.Context(), root, stop); err != nil {
		t.Fatal(err)
	}
	if len(stopped) != 1 || stopped[0] != "agy-legacy" {
		t.Fatalf("stopped = %q", stopped)
	}
	for _, name := range []string{"agy-ls.json", "csrf"} {
		if _, err := os.Stat(filepath.Join(legacy, name)); !os.IsNotExist(err) {
			t.Fatalf("%s survived retirement: %v", name, err)
		}
	}
	m := New(Config{Root: root})
	for _, path := range []string{filepath.Join(legacy, "launch.json"), filepath.Join(current, "launch.json"), filepath.Join(current, processRecord)} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("retirement removed %s: %v", path, err)
		}
	}
	for _, id := range []string{"agy-legacy", "agy-current"} {
		if owned, err := m.OwnsSession(id); err != nil || !owned {
			t.Fatalf("retired host %s lost its session ownership: %v", id, err)
		}
	}
}

// A start that brought up nothing takes its launch record back. A disk that cannot be read says nothing either way.
func TestAFailedStartTakesItsLaunchRecordBack(t *testing.T) {
	root := t.TempDir()
	m := New(Config{Root: root})
	const id = "agy-11111111-2222-4333-8444-555555555555"
	owned := func(m *Manager, want bool) {
		t.Helper()
		if got, err := m.OwnsSession(id); err != nil || got != want {
			t.Fatalf("owned = %t, %v; want %t", got, err, want)
		}
	}
	owned(m, false)
	if err := m.DisownSession(id); err != nil {
		t.Fatalf("a start that ended before its launch: %v", err)
	}
	launch := filepath.Join(root, id, "launch.json")
	if err := errors.Join(os.MkdirAll(filepath.Dir(launch), 0o700), os.WriteFile(launch, []byte("{}"), 0o600)); err != nil {
		t.Fatal(err)
	}
	owned(m, true)
	if err := m.DisownSession(id); err != nil {
		t.Fatal(err)
	}
	owned(m, false)
	if got, err := New(Config{Root: filepath.Join(root, "a file")}).OwnsSession(id); got || err != nil {
		t.Fatalf("no hosts at all: %t, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(root, "a file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Config{Root: filepath.Join(root, "a file")}).OwnsSession(id); err == nil {
		t.Fatal("a disk that cannot be read passed for one without a record")
	}
}
