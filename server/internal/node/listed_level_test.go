package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A level that only the CLI's catalog lists is taken on every way in: a start, a message to an assistant's conversation
// (the main chat, a scheduled one) and a one-question run. The manager saves it for all three.
func TestAListedLevelIsTakenOnEveryWayIn(t *testing.T) {
	freshLaunchers(t, proto.Launcher{Name: "cx", Agent: "codex"})
	probedLaunchers(t, map[string]string{"cx": "codex"})
	n, home := testNode(t)
	n.runtimes = newRuntimeRegistry()
	n.runtimeHost = &RuntimeHost{reg: n.runtimes, autoCompanions: true}
	h := switchRuntimeFixture(t, n, "codex", func(method string, request map[string]any) (any, error) {
		if method == "launchers.models" {
			return proto.LauncherModels{Models: []proto.AgentModel{{ID: "example", Efforts: []string{"high", "persistent"}}}}, nil
		}
		return nil, &rpc.Error{Code: "unsupported"}
	})
	h.hello.Caps.Models = true
	if _, err := n.launcherModels(t.Context(), "cx", "", false); err != nil {
		t.Fatal(err)
	}
	for level, taken := range map[string]bool{"persistent": true, "ultra": true, "huge": false} {
		run, _ := json.Marshal(proto.ModelRunParams{Launcher: "cx", Prompt: "x", Effort: level})
		_, _, start := n.checkStart(home, "cx", "", "", level, "")
		_, ask := n.modelRun(t.Context(), run)
		for way, err := range map[string]error{"a start": start, "assistant.send": n.validAssistantModes(t.Context(), "cx", "", level), "model.run": ask} {
			if refused := err != nil && strings.Contains(err.Error(), "effort"); refused == taken {
				t.Errorf("%s at %q: %v, want it taken: %v", way, level, err, taken)
			}
		}
	}
}

// "auto" is a running session's word for its model's own level: no CLI is started with it.
func TestAOneQuestionRunNamesNoLevelForAuto(t *testing.T) {
	for _, cli := range []string{"codex", "claude"} {
		args := filepath.Join(t.TempDir(), "args")
		fakeClaudeHomeBash(t, "")
		script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + shellQuote(args) + "\n"
		if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "bin", cli), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		withShellLaunchers(t)
		launcherCache.Lock()
		launcherCache.list = []proto.Launcher{{Name: cli, Source: "zshrc", Agent: cli}}
		launcherCache.Unlock()
		probedLaunchers(t, map[string]string{cli: cli})
		_, err := runModel(t, proto.ModelRunParams{Launcher: cli, Prompt: "ping", Effort: "auto"})
		got, _ := os.ReadFile(args)
		if len(got) == 0 {
			t.Fatalf("%s did not run: %v", cli, err)
		}
		if strings.Contains(string(got), "auto") {
			t.Errorf("%s runs with %q", cli, got)
		}
	}
}

// The start of a conversation's process knows the launcher's catalog too: it judged the level by the CLI's own alone, and
// so refused every message of a chat that was saved at a listed one.
func TestAProcessStartsAtAListedLevel(t *testing.T) {
	n, home := testNode(t)
	listing := func(kind string) {
		h := switchRuntimeFixture(t, n, kind, func(string, map[string]any) (any, error) {
			return proto.LauncherModels{Models: []proto.AgentModel{{ID: "example", Efforts: []string{"high", "persistent"}}}}, nil
		})
		h.hello.Caps.Models = true
	}
	n.runtimes = newRuntimeRegistry()
	n.runtimeHost = &RuntimeHost{reg: n.runtimes, autoCompanions: true}
	listing("codex")
	listing("claude")
	for level, taken := range map[string]bool{"persistent": true, "huge": false} {
		execution := modelExecution{Effort: level, Strict: true}
		for cli, start := range map[string]func(string, string, string, bool, ...modelExecution) (*assistantProc, error){"codex": n.spawnCodex, "claude": n.spawnClaude} {
			_, err := start(identity.NewUUID(), filepath.Join(home, "gone"), cli, false, execution) // the folder is refused next
			if err == nil || strings.Contains(err.Error(), "effort") == taken {
				t.Errorf("%s at %s: %v, want the level taken: %v", cli, level, err, taken)
			}
		}
	}
}

// A conversation of the assistant's on Antigravity runs on Antigravity's companion, and takes each level Antigravity has or
// a model of its lists; it was judged as Claude Code's.
func TestAConversationOnACompanionTakesItsCLIsLevels(t *testing.T) {
	for level, taken := range map[string]bool{"high": true, "minimal": true, "persistent": false, "ultra": false} {
		n := codexTestNode(t)
		n.runtimes = newRuntimeRegistry()
		n.runtimeHost = &RuntimeHost{reg: n.runtimes, autoCompanions: true}
		sent := make(chan any, 1)
		h := switchRuntimeFixture(t, n, agyAgent, func(method string, request map[string]any) (any, error) {
			switch method {
			case "launchers.models":
				return proto.LauncherModels{Models: []proto.AgentModel{{ID: "example", Efforts: []string{"minimal", "high"}}}}, nil
			case "session.start":
				return map[string]any{"session": proto.Session{SessionID: "agy-1", Status: proto.StatusIdle, Agent: agyAgent}}, nil
			case "session.send":
				sent <- request["effort"]
				return map[string]any{}, nil
			}
			return nil, &rpc.Error{Code: "unsupported"}
		})
		h.hello.Caps.Assistant, h.hello.Caps.Models, h.builtinAgy = true, true, true
		withFakeHub(t, n)
		_, err := n.assistantSend(t.Context(), "", t.TempDir(), agyAgent, "hello", nil, proto.ModeBypass, level, modelExecution{Effort: level, UseEffort: true, Fingerprint: "configured"})
		if (err == nil) != taken {
			t.Errorf("a message at %s: %v, want it taken: %v", level, err, taken)
		} else if taken {
			if got := <-sent; got != level {
				t.Errorf("sent at %v, want %s", got, level)
			}
		}
	}
}

// A runtime's own agent runs the assistant at what the runtime lists for it, and one that runs a CLI at that CLI's levels:
// neither is Claude Code.
func TestAConversationOnARuntimeTakesWhatItLists(t *testing.T) {
	for _, agent := range []string{"demo", "codex"} {
		t.Run(agent, func(t *testing.T) {
			n := codexTestNode(t)
			n.runtimes = newRuntimeRegistry()
			n.runtimeHost = &RuntimeHost{reg: n.runtimes, autoCompanions: true}
			started := make(chan any, 1)
			h := switchRuntimeFixture(t, n, "demo", func(method string, request map[string]any) (any, error) {
				switch method {
				case "launchers.models":
					efforts := []string{"high"}
					if request["launcher"] == "demo" {
						efforts = append(efforts, "deep")
					}
					return proto.LauncherModels{Agent: agent, Models: []proto.AgentModel{{ID: "example", Efforts: efforts}}}, nil
				case "session.start":
					started <- request["effort"]
					return map[string]any{"session": proto.Session{SessionID: "demo-" + identity.NewUUID(), Status: proto.StatusIdle, Agent: agent}}, nil
				}
				return map[string]any{}, nil
			})
			h.builtin, h.hello.Agent, h.hello.Caps.Assistant, h.hello.Caps.Models = "", agent, true, true
			h.hello.Launchers = []runtimeLauncher{{Name: "other-demo"}}
			withFakeHub(t, n)
			for _, tc := range []struct {
				launcher, level string
				taken           bool
			}{
				{"demo", "deep", true},
				{"demo", "high", true},
				{"other-demo", "deep", false},
				{"demo", "huge", false},
				{"demo", "low", agent == "codex"},
				{"demo", "ultra", agent == "codex"},
			} {
				execution := modelExecution{Effort: tc.level, UseEffort: true, Fingerprint: "configured"}
				_, err := n.assistantSend(t.Context(), "", t.TempDir(), tc.launcher, "hello", nil, proto.ModeBypass, tc.level, execution)
				if tc.taken {
					if err != nil || len(started) != 1 {
						t.Fatalf("%s with %q: start = %v, requests = %d", tc.launcher, tc.level, err, len(started))
					}
					if got := <-started; got != tc.level {
						t.Fatalf("%s started with %q, want %q", tc.launcher, got, tc.level)
					}
				} else if rpcCode(err) != "invalid_argument" || len(started) != 0 {
					t.Fatalf("%s with undeclared effort %q: start = %v, requests = %d", tc.launcher, tc.level, err, len(started))
				}
			}
		})
	}
}
