//go:build linux || darwin

package nodecmd

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/noderunner"
)

func TestSupervisorStartsRunnersOnlyAfterReplacementCheck(t *testing.T) {
	t.Setenv(noderunner.Env, "codex")
	starts := runnerStarts
	runnerStarts = make(map[string]*runnerStart)
	t.Cleanup(func() { runnerStarts = starts })
	dir := t.TempDir()
	exe := filepath.Join(dir, "personad")
	if err := os.WriteFile(exe, []byte("serving"), 0o700); err != nil {
		t.Fatal(err)
	}
	serving, err := os.Stat(exe)
	if err != nil {
		t.Fatal(err)
	}
	next := exe + ".next"
	if err := os.WriteFile(next, []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, exe); err != nil {
		t.Fatal(err)
	}
	runners := noderunner.Dir(dir)
	ensureRunners(exe, runners, serving)
	if len(runnerStarts) != 0 {
		t.Fatal("the supervisor tried to start a runner from an unchecked image")
	}
	checked, err := os.Stat(exe)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := residentReplacementInfo(t.Context(), exe, "personad"); err == nil {
		t.Fatal("the non-executable replacement passed its check")
	}
	ensureRunners(exe, runners, checked)
	if start := runnerStarts["codex"]; start == nil || start.tries != 1 {
		t.Fatal("the supervisor did not try to start its runner after the failed check")
	}
}

func TestNodeAttachLogRotationKeepsAppendDescriptors(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "node-attach.log")
	const limit = 8
	rotate := func() {
		t.Helper()
		if err := rotateNodeAttachLog(path, limit); err != nil {
			t.Fatal(err)
		}
	}
	rotate() // The launcher's log does not necessarily exist when the service starts.
	writer, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	check := func(name, want string) {
		t.Helper()
		got, err := os.ReadFile(name)
		if err != nil || string(got) != want {
			t.Fatalf("log %q = %q, %v; want %q", filepath.Base(name), got, err, want)
		}
	}
	appendLog := func(text string) {
		t.Helper()
		if _, err := writer.WriteString(text); err != nil {
			t.Fatal(err)
		}
	}
	appendLog("last log")
	rotate()
	check(path, "last log")
	appendLog(" new log")
	rotate()
	check(path+".1", " new log")
	appendLog("latest log")
	check(path, "latest log")
	rotate()
	check(path+".1", "test log")
	check(path, "")
}

// A runner that does not come up, or ends soon after it registered, is started less and less often and never given up;
// one that ran for a while starts again at once.
func TestRunnerStartsArePaced(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_000_000, 0)
	s := newRunnerStart("build")
	step := func(what string, after, wait time.Duration) {
		t.Helper()
		if after > 0 && s.due(now.Add(after-time.Second), false) {
			t.Fatalf("%s: started before %s", what, after)
		}
		now = now.Add(after)
		if !s.due(now, false) {
			t.Fatalf("%s: not started after %s", what, after)
		}
		if got := s.started(now); got != wait {
			t.Fatalf("%s: the next in %s, want %s", what, got, wait)
		}
	}
	step("the first start", 0, 10*time.Second)
	step("it never registered", 10*time.Second, 20*time.Second)
	if now = now.Add(2 * time.Second); s.due(now, true) {
		t.Fatal("a second one beside the one running")
	}
	step("it registered and crashed", 18*time.Second, 40*time.Second)
	step("and again", 40*time.Second, 80*time.Second)
	for range 10 {
		now = s.next
		s.started(now)
	}
	if wait := s.next.Sub(now); wait != 10*time.Minute {
		t.Fatalf("the wait grew to %s, want ten minutes at most", wait)
	}
	now = now.Add(time.Hour)
	s.due(now, true)
	step("it ran for an hour", 0, 10*time.Second)
	if s.tries != 1 {
		t.Fatalf("%d tries counted after an hour up", s.tries)
	}
}

// A definition from before `node --service` runs as the service, on both systems, and only when launchd or systemd
// started this very process: what an Agent or a shell starts has their environment too.
func TestADefinitionFromBeforeTheServiceRunsAsOne(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, goos, key, value string
		ppid                   int
		want                   bool
	}{
		{"launchd's agent", "darwin", "XPC_SERVICE_NAME", "com.persona.node", 1, true},
		{"a shell below it", "darwin", "XPC_SERVICE_NAME", "com.persona.node", 500, false},
		{"a terminal", "darwin", "XPC_SERVICE_NAME", "application.com.apple.Terminal.123", 1, false},
		{"over ssh", "darwin", "", "", 500, false},
		{"systemd's unit", "linux", "SYSTEMD_EXEC_PID", "4242", 500, true},
		{"an Agent of the node", "linux", "SYSTEMD_EXEC_PID", "4000", 4100, false},
		{"by hand", "linux", "", "", 500, false},
	} {
		getenv := func(key string) string {
			if key == c.key {
				return c.value
			}
			return ""
		}
		if got := legacyService(c.goos, getenv, 4242, c.ppid); got != c.want {
			t.Errorf("%s: runs as the service: %v, want %v", c.name, got, c.want)
		}
	}
}
