package assistant

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// companionLaunchers is a computer whose Antigravity companion is connected: its launcher list names the companion's
// own agy launcher (source agy) beside Claude Code's.
func companionLaunchers() []proto.Launcher {
	return []proto.Launcher{{Name: "claude", Agent: "claude"}, {Name: "agy", Agent: "agy", Source: "agy", BuiltinCompanion: true}}
}

// paneLaunchers is the same computer with its companion away: agy is the login shell's CLI, which runs in a pane.
func paneLaunchers() []proto.Launcher {
	return []proto.Launcher{{Name: "claude", Agent: "claude"}, {Name: "agy", Agent: "agy", Source: "zshrc"}}
}

// startHosts is the host each session.start f saw named, "" for none.
func startHosts(f *fakeHub) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var hosts []string
	for _, start := range f.starts {
		host, _ := start["host"].(string)
		hosts = append(hosts, host)
	}
	return hosts
}

var companionAwayErr = &rpc.Error{Code: proto.CodeAgyCompanionOffline, Message: "the companion is not connected"}

// An agy task starts on the computer's Antigravity companion while that is connected, in the default host (a herdr
// pane) while it is not, and in the default host again when the companion the hub picked went away before the start
// reached it; a companion that is away fails the start with the node's reason. Other launchers never get a host (#13447).
func TestTaskPlanStartHost(t *testing.T) {
	for _, tc := range []struct {
		name, launcher string
		launchers      []proto.Launcher
		away           bool     // the node answers a start naming agy with agy_companion_offline
		want           []string // each session.start's host
		failed         string   // the task's error code
	}{
		{name: "companion connected", launcher: "agy", launchers: companionLaunchers(), want: []string{"agy"}},
		{name: "no companion", launcher: "agy", launchers: paneLaunchers(), want: []string{""}},
		{name: "companion went away", launcher: "agy", launchers: companionLaunchers(), away: true, want: []string{"agy"}, failed: proto.CodeAgyCompanionOffline},
		{name: "claude", launcher: "claude", launchers: companionLaunchers(), want: []string{""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, f := dispatchTestService(t)
				f.launcherList = tc.launchers
				if tc.away {
					f.refuseHost = map[string]error{proto.HostAgy: companionAwayErr}
				}
				ctx := context.Background()
				task := inspectTestTask("")
				task.Launcher = tc.launcher
				if _, err := s.planTasksIn(ctx, "host-chat", task); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if got := startHosts(f); !slices.Equal(got, tc.want) {
					t.Fatalf("session.start hosts = %q, want %q", got, tc.want)
				}
				got := dispatchedFeedPlan(t, s, "host-chat").Tasks[0]
				if got.ErrorCode != tc.failed || (tc.failed == "") != (got.Error == "") {
					t.Fatalf("task = %+v, want error code %q", got, tc.failed)
				}
			})
		})
	}
}
