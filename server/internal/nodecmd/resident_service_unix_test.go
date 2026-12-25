//go:build linux || darwin

package nodecmd

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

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
