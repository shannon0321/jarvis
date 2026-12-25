package node

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestShellOnlyDefaultLaunchersAppearInDiscovery(t *testing.T) {
	parts := make([]string, 7)
	parts[4] = "claude\ncodex\nagy\n"
	list, _, _, _ := mergeLaunchers(launcherBegin + strings.Join(parts, "\x1d") + launcherEnd)
	for _, name := range []string{"claude", "codex", "agy"} {
		if !slices.ContainsFunc(list, func(entry proto.Launcher) bool { return entry.Name == name }) {
			t.Errorf("shell-only launcher %q absent from %+v", name, list)
		}
	}
}

func TestInteractiveLauncherPinsTheNativeExecutable(t *testing.T) {
	n := &Node{}
	for _, launcher := range []string{"claude", "codex", "agy"} {
		t.Run(launcher, func(t *testing.T) {
			fallback := "/example/bin/" + launcher
			want := "exec " + fallback + ` "$@"`
			if got := n.programScript(launcher, fallback); got != want {
				t.Fatalf("invocation = %q, want %q", got, want)
			}
		})
	}
}

func TestManagedCodexAssistantLaunchesTheSelectedProviderInAppServerMode(t *testing.T) {
	n := &Node{bin: "/example/personad"}
	n.managed.byID = map[string]proto.ManagedLauncher{
		"sample-provider": {Name: "sample-provider", Agent: "codex", BaseURL: "https://models.example.com/v1", APIKey: "fake-key"},
	}
	args := []string{"-c", `mcp_servers.persona.command="/example/personad"`}
	cmd := n.codexAssistantCommand("/bin/bash", "sample-provider", args)
	want := []string{"/bin/bash", "-ic", `exec /example/personad launch sample-provider "$@"`, "persona", args[0], args[1], "app-server"}
	if !slices.Equal(cmd.Args, want) || strings.Contains(strings.Join(cmd.Args, " "), "fake-key") {
		t.Fatalf("launch argv = %q, want %q", cmd.Args, want)
	}
}

func TestInstalledNativeNamesWinOverAliasesAndFunctions(t *testing.T) {
	parts := make([]string, 7)
	parts[1] = "claude\x1fclaude\x1f--settings\x1fwrong.json\x1f\x1e"
	parts[2] = "/example/bin/codex"
	parts[3] = "/example/bin/agy"
	parts[4] = "claude\ncodex\nagy"
	parts[6] = "/example/path with spaces/claude"
	output := launcherBegin + strings.Join(parts, "\x1d") + launcherEnd
	entries, _, settings, _ := mergeLaunchers(output)
	if settings["claude"] != "" {
		t.Fatal("native launcher inherited alias settings")
	}
	paths := nativePaths(output)
	for _, name := range []string{"claude", "codex", "agy"} {
		if paths[name] == "" || !byName(entries)[name].RuntimeFallback {
			t.Fatalf("%s not captured as a native launcher", name)
		}
	}
}

// Session runtimes can publish models without providing the separate
// assistant protocol. The native launcher must remain available to both.
func TestNativeCodexKeepsMainChatWhenAgentRuntimeListsModels(t *testing.T) {
	for _, shell := range []string{"plain", "function", "alias"} {
		t.Run(shell, func(t *testing.T) {
			parts := make([]string, 7)
			parts[2] = "/example/bin/codex"
			if shell == "function" {
				parts[4] = "codex"
			}
			if shell == "alias" {
				parts[1] = "codex\x1fcodex\x1f\x1e"
			}
			list, _, _, _ := mergeLaunchers(launcherBegin + strings.Join(parts, "\x1d") + launcherEnd)
			withShellLaunchers(t)
			launcherCache.Lock()
			launcherCache.list = list
			launcherCache.Unlock()
			hello := runtimeHello{Runtime: "codex", Agent: "codex", Launchers: []runtimeLauncher{{Name: "codex", Agent: "codex", PromptOptional: true}}}
			hello.Caps.Start = true
			hello.Caps.Models = true
			hello.Launchers[0].Models = []proto.AgentModel{{ID: "fixture-model"}}
			host := &runtimeConn{hello: hello, ready: true, builtin: "codex"}
			reg := newRuntimeRegistry()
			reg.conns[0] = host
			n := &Node{runtimes: reg, runtimeHost: &RuntimeHost{autoCompanions: true}}
			rows := reg.withShell(reg.launchers(), list)
			if len(rows) != 1 || rows[0].Source != "zshrc" || rows[0].Assistant || rows[0].Agent != "codex" {
				t.Fatalf("native entry replaced by an agent-only runtime: %+v", rows)
			}
			data, err := json.Marshal(typedLaunchers(rows, nil))
			if err != nil || strings.Contains(string(data), "/example/bin/") {
				t.Fatalf("launcher wire: %s %v", data, err)
			}
			if agent, err := n.assistantAgent(t.Context(), "codex"); err != nil || agent != "codex" {
				t.Fatalf("main chat route = %q, %v", agent, err)
			}
			models, ok := n.runtimeLauncherModelsIn(t.Context(), "codex")
			if !ok || len(models.Models) != 1 || models.Models[0].ID != "fixture-model" {
				t.Fatalf("agent models = %+v", models)
			}
			if h := n.runtimeOfIn(withLauncherPurpose(t.Context(), "assistant"), "codex"); h != nil {
				t.Fatal("agent-only runtime claimed assistant models")
			}
		})
	}
}
