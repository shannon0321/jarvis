package assistant

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A runtime's launchers as a node lists them (node/runtimes_registry.go: the source is the runtime's id): agy, which
// can run the main chat, and a DSH one.
var (
	agyRuntimeLauncher = proto.Launcher{Name: "agy", Source: "antigravity", Agent: "agy", Assistant: true}
	dshRuntimeLauncher = proto.Launcher{Name: "dsh", Source: "dsh", Agent: "dsh"}
)

const agyRouteError = `API Error: 400 no account match for model example-model`

// launcherHealthRuntimeHub is launcherHealthHub whose machines also list agy and dsh, and whose main chat runs on agy.
func launcherHealthRuntimeHub(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	s, f := launcherHealthHub(t)
	f.mu.Lock()
	f.launcherList = []proto.Launcher{{Name: "work"}, agyRuntimeLauncher, dshRuntimeLauncher}
	f.mu.Unlock()
	setModel(t, s, "assistant", ModelBinding{Provider: "launcher.agy"})
	return s, f
}

// "Check now" of the main chat's runtime launcher (POST /api/v1/launchers/health/check?launcher=agy) checks it while it
// fails, with the periodic checks off as by default, and answers its new record; one that works is not checked, nor is
// another runtime's launcher, whatever its record.
func TestLauncherHealthCheckNowRechecksTheMainChatsRuntime(t *testing.T) {
	s, f := launcherHealthRuntimeHub(t)
	f.mu.Lock()
	f.hello.Agents.LauncherHealth.Enabled = nil
	f.mu.Unlock()
	ctx := context.Background()
	s.recordHealth(ctx, "server", "agy", healthResult{err: agyRouteError, source: healthSourceStart, at: time.Now().Add(-45 * time.Minute)})
	s.recordHealth(ctx, "server", "dsh", healthResult{err: agyRouteError, source: healthSourceStart})

	var out struct {
		Records []LauncherHealth `json:"records"`
	}
	if err := json.Unmarshal(postJSON(t, s, "/api/v1/launchers/health/check?machine=server&launcher=agy"), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Records) != 1 || out.Records[0].Launcher != "agy" || out.Records[0].State != healthOK {
		t.Fatalf("check now of agy: %+v", out.Records)
	}
	if r := healthState(s, "server", "agy"); r.State != healthOK {
		t.Fatalf("record after check now: %+v", r)
	}

	n := len(checkedNow(f))
	for _, launcher := range []string{"dsh"} {
		if err := json.Unmarshal(postJSON(t, s, "/api/v1/launchers/health/check?machine=server&launcher="+launcher), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Records) != 0 {
			t.Fatalf("check now of %s: %+v", launcher, out.Records)
		}
	}
	if got := checkedNow(f)[n:]; len(got) != 0 {
		t.Fatalf("checked %v: an unselected runtime launcher must not be checked", got)
	}
}

// The main chat's "Test" (readiness ?probe=1) on a launcher whose health record fails (#10369): one timeout leaves the
// record (the round's rule), another failure refreshes it, so it says the launcher fails now; a pass clears it, and the
// setup card with it, on that same answer and on the next read without a probe.
func TestReadinessProbeRefreshesTheMainChatsHealthRecord(t *testing.T) {
	f, s, _ := readyMachine(t)
	f.mu.Lock()
	f.launcherList = []proto.Launcher{agyRuntimeLauncher}
	f.mu.Unlock()
	setModel(t, s, "assistant", ModelBinding{Provider: "launcher.agy"})
	ctx := context.Background()
	s.recordHealth(ctx, "server", "agy", healthResult{err: agyRouteError, source: healthSourceStart, at: time.Now().Add(-45 * time.Minute)})
	if r := getReadiness(t, s, "", "en"); r.Mode != ReadinessSetup || readinessStep(t, r, StepModel).Code != proto.TurnErrorModelRoute {
		t.Fatalf("before: %+v", r)
	}

	old := readinessProbeReuse
	readinessProbeReuse = 0
	t.Cleanup(func() { readinessProbeReuse = old })
	f.mu.Lock()
	f.checks = map[string]proto.LauncherCheck{"server/agy": {Agent: "agy", Kind: "timeout", Error: "context deadline exceeded"}}
	f.mu.Unlock()
	getReadiness(t, s, "probe=1", "en")
	if h := healthState(s, "server", "agy"); h.Fails != 1 || h.Kind != errKindModelRoute || h.Source != healthSourceStart {
		t.Fatalf("one timeout should leave the record as it was: %+v", h)
	}

	f.mu.Lock()
	f.checks = map[string]proto.LauncherCheck{"server/agy": {Agent: "agy", Error: agyRouteError}}
	f.mu.Unlock()
	if r := getReadiness(t, s, "probe=1", "en"); r.Probe == nil || r.Probe.OK || r.Mode != ReadinessSetup {
		t.Fatalf("failing test: %+v", r)
	}
	if h := healthState(s, "server", "agy"); !h.Unusable(time.Now()) || h.Fails != 2 || h.Source != healthSourceCheck || time.Since(h.CheckedAt) > time.Minute {
		t.Fatalf("a failing test should say the launcher fails now: %+v", h)
	}

	f.mu.Lock()
	f.checks = nil
	f.mu.Unlock()
	r := getReadiness(t, s, "probe=1", "en")
	if r.Probe == nil || !r.Probe.OK || r.Mode != ReadinessFull || readinessStep(t, r, StepModel).State != StepOK {
		t.Fatalf("passing test: %+v", r)
	}
	if h := healthState(s, "server", "agy"); h.State != healthOK || h.Fails != 0 {
		t.Fatalf("a passing test should clear the record: %+v", h)
	}
	if r := getReadiness(t, s, "", "en"); r.Mode != ReadinessFull {
		t.Fatalf("after: %+v", r)
	}
}

// A test of a launcher with no health record keeps none, and a failing one never starts a record (Test's rule).
func TestReadinessProbeKeepsNoNewHealthRecord(t *testing.T) {
	f, s, _ := readyMachine(t)
	f.mu.Lock()
	f.checks = map[string]proto.LauncherCheck{"server/claude": {Error: agyRouteError}}
	f.mu.Unlock()
	getReadiness(t, s, "probe=1", "")
	if r, ok := s.launcherHealth(context.Background(), "server", "claude"); ok {
		t.Fatalf("a failing test started a record: %+v", r)
	}
}

// Only a runtime's own launchers take the main chat's and Agents' recheck: not the desktop apps' (their check runs no
// prompt and always fails, so it would keep a failure alive for good), an external source's, or the shell's and
// Persona's own (checked every interval anyway).
func TestRuntimeLauncherForHealth(t *testing.T) {
	for _, tc := range []struct {
		l    proto.Launcher
		want bool
	}{
		{agyRuntimeLauncher, true},
		{dshRuntimeLauncher, true},
		{proto.Launcher{Name: "grok", Source: "paseo", Agent: "grok"}, true},
		{proto.Launcher{Name: "claude-desktop", Source: proto.SourceClaudeDesktop}, false},
		{proto.Launcher{Name: "codex-app", Source: "codex_app", Agent: "codex"}, false},
		{proto.Launcher{Name: "external_example", Source: proto.ExternalLauncherSource}, false},
		{proto.Launcher{Name: "work", Source: "zshrc"}, false},
		{proto.Launcher{Name: "wrap", Source: "path"}, false},
		{proto.Launcher{Name: "gw", Source: "persona"}, false},
		{proto.Launcher{Name: "claude", Source: "builtin"}, false},
		{proto.Launcher{Name: "old"}, false},
	} {
		if got := runtimeLauncher(tc.l); got != tc.want {
			t.Errorf("%+v: %v, want %v", tc.l, got, tc.want)
		}
	}
}
