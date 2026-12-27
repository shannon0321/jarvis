package node

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// fakeCLIHome is a home whose ~/.zshrc defines launchers that run a claude on its PATH, which does nothing.
func fakeCLIHome(t *testing.T) string {
	t.Helper()
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("no zsh")
	}
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	zshrc := `mine() { LAUNCHER_MODEL=model-of-mine command claude "$@" }
fixed() { LAUNCHER_MODEL=fixed-model command claude --model fixed-model "$@" }
`
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte(zshrc), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
	t.Setenv("ZDOTDIR", home)
	t.Setenv("PATH", strings.Join([]string{bin, filepath.Dir(zsh), "/usr/bin", "/bin"}, string(os.PathListSeparator)))
	// The probe's login shell inherits this process's environment, and a runner started from an agent has the
	// agent's model and effort there (Claude Code sets ANTHROPIC_MODEL, CLAUDE_CODE_EFFORT_LEVEL, ...): they would
	// decide the fixture's default model and effort (#9113). t.Setenv restores each one afterwards.
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "ANTHROPIC_") || strings.HasPrefix(name, "CLAUDE_") {
			t.Setenv(name, "")
			os.Unsetenv(name)
		}
	}
	launcherCache.Lock()
	oldAt, oldList, oldSettings := launcherCache.at, launcherCache.list, launcherCache.settings
	launcherCache.at, launcherCache.list, launcherCache.settings = time.Now(), []proto.Launcher{{Name: "mine"}, {Name: "fixed"}}, map[string]string{}
	launcherCache.Unlock()
	t.Cleanup(func() {
		launcherCache.Lock()
		launcherCache.at, launcherCache.list, launcherCache.settings = oldAt, oldList, oldSettings
		launcherCache.Unlock()
	})
	return home
}

// listingDriver is n's driver of the CLI kind, which answers launchers.models with what list gives for a launcher.
func listingDriver(t *testing.T, n *Node, kind string, list func(launcher string, refresh bool) (proto.LauncherModels, error)) *runtimeConn {
	t.Helper()
	n.runtimes = newRuntimeRegistry()
	n.runtimeHost = &RuntimeHost{reg: n.runtimes, autoCompanions: true}
	h := switchRuntimeFixture(t, n, kind, func(method string, request map[string]any) (any, error) {
		if method != "launchers.models" {
			return nil, &rpc.Error{Code: "unsupported"}
		}
		launcher, _ := request["launcher"].(string)
		refresh, _ := request["refresh"].(bool)
		return list(launcher, refresh)
	})
	h.hello.Caps.Models = true
	return h
}

// Every picker reads one list: the driver's of the CLI the launcher runs, for a new Agent and for the main chat, which
// runs outside the driver. It is asked once, and again only when somebody asks for that. A launcher that only hub.json
// names is asked of the CLI hub.json gives it.
func TestLauncherModelsAskTheDriverOnce(t *testing.T) {
	freshLaunchers(t, proto.Launcher{Name: "cx", Agent: "codex", Source: "zshrc"})
	probedLaunchers(t, map[string]string{"cx": "codex", "elsewhere": "codex"})
	n, _ := testNode(t)
	asked := make(chan string, 8)
	listingDriver(t, n, "codex", func(launcher string, refresh bool) (proto.LauncherModels, error) {
		asked <- fmt.Sprint(launcher, " ", refresh)
		return proto.LauncherModels{Models: []proto.AgentModel{{ID: "example-" + launcher}}, CatalogOrder: true}, nil
	})
	for _, ask := range []struct{ params, want, calls string }{
		{`{"name":"cx"}`, "example-cx", "cx false"},
		{`{"name":"cx","purpose":"assistant"}`, "example-cx", ""},
		{`{"name":"cx","purpose":"assistant","refresh":true}`, "example-cx", "cx true"},
		{`{"name":"elsewhere","agent_type":"codex"}`, "example-elsewhere", "elsewhere false"},
	} {
		got, err := n.handle(t.Context(), "launchers.models", json.RawMessage(ask.params))
		if err != nil {
			t.Fatalf("%s: %v", ask.params, err)
		}
		list := got.(proto.LauncherModels)
		if list.Agent != "codex" || len(list.Models) != 1 || list.Models[0].ID != ask.want || list.Locked != "" {
			t.Fatalf("%s = %+v", ask.params, list)
		}
		call := ""
		if len(asked) != 0 {
			call = <-asked
		}
		if call != ask.calls || len(asked) != 0 {
			t.Fatalf("%s asked the driver %q, want %q", ask.params, call, ask.calls)
		}
	}
}

// While a CLI's driver is not connected there is nobody to ask: an error the pickers can show, and no program started
// beside it. What was read before is still offered.
func TestLauncherModelsWithoutADriver(t *testing.T) {
	freshLaunchers(t, proto.Launcher{Name: "cx", Agent: "codex", Source: "zshrc"})
	probedLaunchers(t, map[string]string{"cx": "codex"})
	n, _ := testNode(t)
	h := listingDriver(t, n, "codex", func(string, bool) (proto.LauncherModels, error) {
		return proto.LauncherModels{Models: []proto.AgentModel{{ID: "example"}}}, nil
	})
	if _, err := n.launcherModels(t.Context(), "cx", "", false); err != nil {
		t.Fatal(err)
	}
	n.runtimes.remove(h)
	if got, err := n.launcherModels(t.Context(), "cx", "", false); err != nil || len(got.Models) != 1 {
		t.Errorf("the list read before = %+v, %v", got, err)
	}
	for _, name := range []string{"cx", "claude"} {
		if _, err := n.launcherModels(t.Context(), name, "", true); rpcCode(err) != "runtime_away" {
			t.Errorf("%s asked anew without its driver: %v", name, err)
		}
	}
}

// A launcher that passes its own --model would start with it whatever is picked: the list says so.
func TestLauncherModelsLockedByFixedModel(t *testing.T) {
	home := fakeCLIHome(t)
	n, _ := testNode(t)
	n.home = home
	listingDriver(t, n, "claude", func(string, bool) (proto.LauncherModels, error) {
		return proto.LauncherModels{Models: []proto.AgentModel{{ID: "default"}}}, nil
	})
	for name, locked := range map[string]bool{"fixed": true, "mine": false} {
		res, err := n.launcherModels(t.Context(), name, "", true)
		if err != nil || (res.Locked != "") != locked || len(res.Models) != 1 {
			t.Errorf("%s: %+v %v, want it locked: %v", name, res, err, locked)
		}
	}
}

// Asking a launcher for its models runs it, so a name this machine does not offer as a launcher is not asked, unless the
// hub says its hub.json names it, or gives its CLI as an older one does.
func TestLauncherModelsOnlyAskKnownLaunchers(t *testing.T) {
	home := fakeCLIHome(t)
	n, _ := testNode(t)
	// A node directory of its own: the managed launcher's merged settings would otherwise land in the source tree.
	n.home, n.dir = home, filepath.Join(home, ".persona")
	withShellLaunchers(t, "mine", "claude")
	n.setManaged([]proto.ManagedLauncher{{Name: "managed"}})
	var asked []string
	listingDriver(t, n, "claude", func(launcher string, _ bool) (proto.LauncherModels, error) {
		asked = append(asked, launcher)
		return proto.LauncherModels{Models: []proto.AgentModel{{ID: "default"}}}, nil
	})
	for _, ask := range []struct {
		params string
		known  bool
	}{
		{`{"name":"notalauncher"}`, false}, {`{"name":"true"}`, false},
		{`{"name":"mine"}`, true}, {`{"name":"claude"}`, true}, {`{"name":"managed"}`, true},
		{`{"name":"notalauncher","agent_type":"claude"}`, true}, {`{"name":"another","agent_type":"claude","configured":true}`, true},
	} {
		asked = nil
		_, err := n.handle(t.Context(), "launchers.models", json.RawMessage(ask.params))
		if (err == nil) != ask.known || (len(asked) != 0) != ask.known {
			t.Errorf("%s: asked %q, %v; want it known: %v", ask.params, asked, err, ask.known)
		}
	}
}

// A runtime's launcher is a launcher too, though no shell lists it.
func TestLauncherModelsKnowsRuntimeLaunchers(t *testing.T) {
	n, _ := runtimeNode(t)
	dialRuntime(t, n, dshHello())
	var name string
	for _, l := range n.runtimes.launchers() {
		name = l.Name
	}
	if name == "" {
		t.Fatal("no runtime launcher")
	}
	params, _ := json.Marshal(map[string]any{"name": name})
	if _, err := n.handle(context.Background(), "launchers.models", params); err != nil && strings.Contains(err.Error(), "unknown launcher") {
		t.Fatalf("%s refused: %v", name, err)
	}
}

func TestLauncherModelsRejectsInvalidName(t *testing.T) {
	n, _ := testNode(t)
	if _, err := n.launcherModels(context.Background(), "bad name;", "", false); err == nil {
		t.Fatal("ran an invalid launcher name")
	}
}

// The probe, the gateway (quota) and the --model check run the launcher too: the same rule as its models. A word this
// machine does not offer as a launcher is not run, unless the hub's hub.json names it (#1185).
func TestLauncherProbesOnlyRunKnownLaunchers(t *testing.T) {
	home := fakeCLIHome(t)
	n, _ := testNode(t)
	n.home, n.dir = home, filepath.Join(home, ".persona")
	marker := filepath.Join(home, "ran")
	f, err := os.OpenFile(filepath.Join(home, ".zshrc"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("notalauncher() { echo ran >> " + marker + " }\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	probeCache.Lock()
	delete(probeCache.at, "notalauncher")
	probeCache.Unlock()
	ask := func(method, name string, configured bool) error {
		params, _ := json.Marshal(map[string]any{"name": name, "model": "claude-opus-5-5", "configured": configured})
		_, err := n.handle(context.Background(), method, params)
		return err
	}
	methods := []string{"launchers.probe", "launchers.http", "launchers.model.check"}
	for _, method := range methods {
		for _, name := range []string{"notalauncher", "true"} {
			if err := ask(method, name, false); err == nil || !strings.Contains(err.Error(), "unknown launcher") {
				t.Errorf("%s %s, not a launcher: %v", method, name, err)
			}
		}
	}
	if b, err := os.ReadFile(marker); err == nil {
		t.Fatalf("ran what is not a launcher: %s", b)
	}
	for _, method := range methods {
		if err := ask(method, "mine", false); err != nil && strings.Contains(err.Error(), "unknown launcher") {
			t.Errorf("%s of a launcher of this machine refused: %v", method, err)
		}
	}
	_ = ask("launchers.probe", "notalauncher", true) // the hub vouches for it: asked, whatever it answers
	if _, err := os.ReadFile(marker); err != nil {
		t.Fatalf("a launcher in hub.json was not probed: %v", err)
	}
}

func TestDeclaredLauncherCatalogReplay(t *testing.T) {
	n, home := testNode(t)
	n.dir = home
	withShellLaunchers(t, "claude")
	bin := filepath.Join(home, "mock-cli")
	inventory := filepath.Join(home, "models.json")
	declaration := map[string]any{"mock-cli": map[string]any{
		"display_name": "Mock CLI", "protocol_family": "app_server", "command": []string{bin},
		"catalog": map[string]any{"source": map[string]any{"kind": "file", "path": inventory}, "allow_typed_model": false},
	}}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	data, err := json.Marshal(declaration)
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(home, "launchers.json"), data)
	write(bin, []byte("version-a"))
	write(inventory, []byte(`[{"id":"model-a"}]`))
	stamp := time.Unix(100, 0)
	setTime := func(path string, at time.Time) {
		t.Helper()
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	setTime(bin, stamp)
	setTime(inventory, stamp)
	list, err := nodeCall(t, n, "launchers.list", map[string]any{"cache_only": true})
	if err != nil || !strings.Contains(string(list), "Mock CLI") {
		t.Fatalf("launcher discovery: %s, %v", list, err)
	}
	read := func(want string) string {
		t.Helper()
		params := map[string]any{"name": "mock-cli", "catalog_revision_only": true}
		raw, err := nodeCall(t, n, "launchers.list", params)
		var revisions struct {
			Values map[string]string `json:"catalog_revisions"`
		}
		if err != nil || json.Unmarshal(raw, &revisions) != nil || revisions.Values["mock-cli"] == "" {
			t.Fatalf("catalog revisions: %s, %v", raw, err)
		}
		raw, err = nodeCall(t, n, "launchers.models", map[string]any{"name": "mock-cli"})
		var rows proto.LauncherModels
		if err != nil || json.Unmarshal(raw, &rows) != nil || len(rows.Models) != 1 || rows.Models[0].ID != want ||
			rows.AllowTypedModel == nil || *rows.AllowTypedModel || rows.CatalogFingerprint != revisions.Values["mock-cli"] {
			t.Fatalf("catalog wants %s with current revision: %s, %v", want, raw, err)
		}
		return rows.CatalogFingerprint
	}
	before := read("model-a")
	execution := n.executionFingerprint("mock-cli", modelExecution{})
	write(inventory, []byte(`[{"id":"model-b"}]`))
	setTime(inventory, stamp) // Only the executable's metadata changes.
	write(bin, []byte("version-b"))
	setTime(bin, stamp.Add(time.Second))
	if after := read("model-b"); after == before {
		t.Fatal("the executable changed without changing the catalog revision")
	}
	if n.executionFingerprint("mock-cli", modelExecution{}) != execution {
		t.Fatal("a catalog change invalidated the execution fingerprint")
	}
}

func TestCatalogFingerprintTracksColdPATHLauncher(t *testing.T) {
	n, dir := testNode(t)
	withShellLaunchers(t, "claude")
	name := "wrapper-example"
	executable := filepath.Join(dir, name)
	t.Setenv("PATH", dir)
	if err := os.WriteFile(executable, []byte("version-a"), 0o700); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(100, 0)
	if err := os.Chtimes(executable, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	_, _, first := n.catalogSpec(name, "claude")
	if err := os.Chtimes(executable, stamp, stamp.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, _, next := n.catalogSpec(name, "claude"); next == first {
		t.Fatal("an executable on PATH kept its old catalog fingerprint")
	}
}

func TestUnsetEnvSetupFiltersUnsafeNames(t *testing.T) {
	if got := unsetEnvSetup([]string{"AGY_ENABLE_HUB", "BAD;rm -rf /", "1INVALID", "FOO_2"}); got != "unset AGY_ENABLE_HUB FOO_2; " {
		t.Fatalf("unsetEnvSetup = %q", got)
	}
	if got := unsetEnvSetup([]string{"", "a-b"}); got != "" {
		t.Fatalf("unsetEnvSetup unsafe only = %q", got)
	}
}
