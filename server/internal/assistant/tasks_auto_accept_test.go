package assistant

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The Agents Persona itself starts run with Allow all on Claude Code and on a provider whose approval is an Auto Accept
// switch (#8141). On a computer whose engine is Paseo the launchers are its providers (node/runtimes_registry.go):
// one running Claude Code (no agent), one running Codex, Grok over ACP with Auto Accept, and pi with neither modes nor
// the switch.
func paseoLaunchers() []proto.Launcher {
	return []proto.Launcher{
		{Name: "my-claude", Source: "paseo"},
		{Name: "my-codex", Agent: "codex", Source: "paseo"},
		{Name: "grok", Agent: "paseo", Source: "paseo", AutoAccept: true},
		{Name: "pi", Agent: "paseo", Source: "paseo"},
	}
}

// A writable planned task: its card shows the mode that runs, and the start runs in it. With the manager's default at
// Auto, Grok's card used to say Auto, a mode it never applies, and its Agent asked for every tool; now it is Allow all,
// as Claude Code's. Codex and pi take the settled mode, as they did.
func TestPlannedTaskOnAnAutoAcceptProviderAllowsAll(t *testing.T) {
	want := map[string]string{"my-claude": "bypassPermissions", "grok": "bypassPermissions", "my-codex": proto.ModeBypass, "pi": proto.ModeBypass}
	for _, launcher := range []string{"my-claude", "grok", "my-codex", "pi"} {
		t.Run(launcher, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, f := dispatchTestService(t)
				f.launcherList = paseoLaunchers()
				setSettings(t, s, func(v *Settings) { v.DefaultPermissionMode = "auto" })
				task := PlanTask{Title: "Fix login", Prompt: "Fix the login flow and add tests.", Machine: "box", Cwd: "/code/app", Launcher: launcher}
				if _, err := s.planTasksIn(context.Background(), "writable-chat", task); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				p := dispatchedFeedPlan(t, s, "writable-chat")
				if p.State != planStarted || p.Tasks[0].Permission != want[launcher] {
					t.Fatalf("dispatched plan = %+v; want permission %s", p, want[launcher])
				}
				f.mu.Lock()
				defer f.mu.Unlock()
				if len(f.starts) != 1 || f.starts[0]["launcher"] != launcher || f.starts[0]["permission_mode"] != want[launcher] {
					t.Fatalf("start = %v, want permission_mode %s", f.starts, want[launcher])
				}
			})
		})
	}
}

// A computer too busy to list its launchers at the start: the last list the hub saw there says the provider has Auto
// Accept, so the task still runs with Allow all (launcher_fit.go lastSeenAgent).
func TestTaskOnSlowListKeepsAutoAccept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := dispatchTestService(t)
		f.launcherList = nil // the live list can't be read
		lastSeen(t, s, map[string][]proto.Launcher{"box": paseoLaunchers()})
		task := inspectTestTask("")
		task.Launcher = "grok"
		if _, err := s.planTasksIn(context.Background(), "slow-chat", task); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(f.starts) != 1 || f.starts[0]["permission_mode"] != "bypassPermissions" {
			t.Fatalf("start = %v, want bypassPermissions", f.starts)
		}
	})
}

// An Agent a person starts from New Agent keeps the mode they chose, on an Auto Accept provider too: only the Agents
// Persona starts itself run with Allow all (agents.start_params leaves the mode alone).
func TestPersonsStartOnAnAutoAcceptProviderKeepsItsMode(t *testing.T) {
	f := newFakeHub()
	f.sessions["box"] = nil
	f.launcherList = paseoLaunchers()
	s := newTestService(t, f)
	for _, mode := range []string{"default", "acceptEdits", ""} {
		params := map[string]any{"cwd": "/code", "launcher": "grok", "launch": "engine"}
		if mode != "" {
			params["permission_mode"] = mode
		}
		p, err := s.AgentStartParams(context.Background(), AgentStartParams{MachineID: "box", Params: params})
		if err != nil {
			t.Fatal(err)
		}
		want := mode
		if want == "" {
			want = proto.ModeBypass
		}
		if got, _ := p["permission_mode"].(string); got != want || p["launcher"] != "grok" {
			t.Fatalf("mode %q: start params %v", mode, p)
		}
	}
}
