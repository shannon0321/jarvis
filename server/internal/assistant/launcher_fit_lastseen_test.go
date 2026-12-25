package assistant

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A Claude wrapper (a relay script on PATH) whose computer is too slow to list its launchers at start still starts
// its task in bypassPermissions, from the last list the hub saw there; it used to fall to "default" and stop on the
// first Bash approval. A Codex alias in that list is not made a Claude start.
func TestTaskOnSlowListUsesLastSeenAgent(t *testing.T) {
	for _, tc := range []struct {
		name, agent, want string
	}{
		{"relay", "", "bypassPermissions"},
		{"relay", "claude", "bypassPermissions"},
		{"cx", "codex", proto.ModeBypass},
	} {
		t.Run(tc.name+"/"+tc.agent, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, f := dispatchTestService(t)
				f.launcherList = nil // the live list can't be read
				lastSeen(t, s, map[string][]proto.Launcher{"box": {{Name: tc.name, Agent: tc.agent, Source: "path"}}})
				task := inspectTestTask("")
				task.Launcher = tc.name
				if _, err := s.planTasksIn(context.Background(), "slow-chat", task); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if len(f.starts) != 1 || f.starts[0]["permission_mode"] != tc.want {
					t.Fatalf("start = %v, want permission_mode %s", f.starts, tc.want)
				}
			})
		})
	}
}

// Nothing is guessed when the last seen list does not name the launcher either.
func TestLastSeenLaunchersGuessNothing(t *testing.T) {
	s, _ := dispatchTestService(t)
	lastSeen(t, s, map[string][]proto.Launcher{"box": {{Name: "relay"}}})
	for _, tc := range []struct{ machine, name, want string }{
		{"box", "relay", "claude"}, {"box", "other", ""}, {"elsewhere", "relay", ""},
	} {
		if l, _ := launcherNamed(s.lastSeenLaunchers(t.Context(), tc.machine), tc.name); l.AgentType != tc.want {
			t.Errorf("%s on %s starts %q, want %q", tc.name, tc.machine, l.AgentType, tc.want)
		}
	}
}
