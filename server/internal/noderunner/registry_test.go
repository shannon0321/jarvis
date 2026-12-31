package noderunner

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/link"
	"github.com/shannon0321/jarvis/server/internal/osproc"
)

// A registered runner is listed alive and found by its instance; a second one of its generation is refused, and once
// it lets go its record is stale and Reap clears it.
func TestRegistryListsFindsAndClearsRunners(t *testing.T) {
	dir := t.TempDir()
	lease, err := Register(dir, Record{Kind: "codex", Gen: "v2", Instance: "secret-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Register(dir, Record{Kind: "codex", Gen: "v2", Instance: "secret-2"}); !errors.Is(err, ErrRunning) {
		t.Fatalf("a second runner of the generation was registered: %v", err)
	}
	entries, err := List(dir)
	if err != nil || len(entries) != 1 || !entries[0].Alive || entries[0].PID != os.Getpid() {
		t.Fatalf("entries %+v (%v)", entries, err)
	}
	if Find(dir, "codex", "secret-1") == nil || Find(dir, "codex", "secret-2") != nil || Find(dir, "claude", "secret-1") != nil {
		t.Fatal("Find matched the wrong runner")
	}
	lease.Close()
	if Find(dir, "codex", "secret-1") != nil {
		t.Fatal("a runner that let go was still found")
	}
	Reap(dir, nil)
	if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) != 0 {
		t.Fatalf("Reap left %v", left)
	}
}

// The host notes in a runner's record when it began to drain. The rest is the runner's: the next host finds it by its
// instance as before, with that time.
func TestADrainNotedByTheHostKeepsTheRunnersOwnRecord(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	lease, err := Register(dir, Record{Kind: "codex", Gen: "v1", Instance: "secret", Exe: "fp-1"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lease.Close)
	own, began := *Find(dir, "codex", "secret"), time.Date(2026, 12, 1, 9, 0, 0, 5, time.UTC)
	for _, at := range []time.Time{began, {}} {
		if err := KeepDrainStart(dir, own, at); err != nil {
			t.Fatal(err)
		}
		want := own
		want.DrainStarted = at
		if got := Find(dir, "codex", "secret"); got == nil || *got != want {
			t.Fatalf("after a drain noted at %v: %+v, want %+v", at, got, want)
		}
	}
}

func TestRetiredKindCanRejoinWithItsOriginalLease(t *testing.T) {
	root := t.TempDir()
	dir := Dir(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	rec := Record{Kind: "retired", Gen: "v1", Instance: "fixture", PID: os.Getpid(), Start: osproc.Identify(os.Getpid()).Start}
	if Valid(rec.Kind, rec.Gen) {
		t.Fatal("the current build must not start a retired kind")
	}
	path := filepath.Join(dir, rec.Kind+"-"+rec.Gen)
	lease, err := link.LockFileHandle(path+".lock", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lease.Close() })
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".json", raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := Verify(root, rec.Kind, rec.Instance, rec.PID); got == nil || got.Gen != rec.Gen {
		t.Fatalf("verified %+v", got)
	}
	if Verify(root, rec.Kind, "another instance", rec.PID) != nil || Verify(root, rec.Kind, rec.Instance, rec.PID+1) != nil {
		t.Fatal("a connection without the original instance and PID claimed the runner")
	}
}

// Reap stops a live runner the host does not keep (its process group), never a pid another process reused.
func TestReapStopsUnwantedRunnersByIdentity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows runs no runners (Enabled)")
	}
	dir := t.TempDir()
	child := exec.Command("sleep", "30")
	child.SysProcAttr = osproc.DetachedAttr() // a process group of its own, as the service starts a runner
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	until := time.Now().Add(2 * time.Second)
	id := osproc.Identify(child.Process.Pid)
	for id.Start == "" && time.Now().Before(until) {
		time.Sleep(10 * time.Millisecond)
		id = osproc.Identify(child.Process.Pid)
	}
	write := func(name string, rec Record) {
		raw, _ := json.Marshal(rec)
		if err := os.WriteFile(filepath.Join(dir, name+".json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		lock, err := link.LockFileHandle(filepath.Join(dir, name+".lock"), false)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { lock.Close() })
	}
	write("codex-old", Record{Kind: "codex", Gen: "old", PID: child.Process.Pid, Start: id.Start})
	write("agy-reused", Record{Kind: "agy", Gen: "reused", PID: child.Process.Pid, Start: "not-its-start"})
	stopped := Reap(dir, func(r Record) bool { return false })
	if len(stopped) != 1 || stopped[0].Gen != "old" {
		t.Fatalf("stopped %+v", stopped)
	}
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the unwanted runner was not stopped")
	}
}

func TestValidNames(t *testing.T) {
	for _, c := range []struct {
		kind, gen string
		ok        bool
	}{{"codex", "v1.2.3", true}, {"agy", "abc123", true}, {"shell", "v1", false}, {"codex", "../x", false}, {"codex", "", false}} {
		if Valid(c.kind, c.gen) != c.ok {
			t.Errorf("Valid(%q, %q) != %v", c.kind, c.gen, c.ok)
		}
	}
}

// A build is known by its fingerprint: another file installed over the path has another.
func TestFingerprintNamesTheInstalledBuild(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "personad")
	if err := os.WriteFile(exe, []byte("one"), 0o700); err != nil {
		t.Fatal(err)
	}
	first := Fingerprint(exe)
	next := filepath.Join(dir, "personad.new")
	if err := os.WriteFile(next, []byte("two builds"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, exe); err != nil {
		t.Fatal(err)
	}
	if second := Fingerprint(exe); first == "" || second == "" || second == first {
		t.Fatalf("fingerprints %q %q", first, second)
	}
}

// A runner has an elder while one of its kind and another generation runs: not itself, not another kind's, and not one
// that has ended.
func TestElderIsALiveRunnerOfAnotherGeneration(t *testing.T) {
	dir, mine := t.TempDir(), Record{Kind: "agy", Gen: "v2", Instance: "mine"}
	register := func(rec Record) *Lease {
		lease, err := Register(dir, rec)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(lease.Close)
		return lease
	}
	register(mine)
	register(Record{Kind: "claude", Gen: "v1", Instance: "other-kind"})
	if Elder(dir, mine) {
		t.Fatal("an elder with no older runner of its kind")
	}
	older := register(Record{Kind: "agy", Gen: "v1", Instance: "older"})
	if !Elder(dir, mine) {
		t.Fatal("no elder beside an older runner of its kind")
	}
	older.Close()
	if Elder(dir, mine) {
		t.Fatal("an elder that has ended")
	}
}

// A runner whose record cannot be written is not registered, and gives its lock back: one that held it with no record
// kept every later start of its generation out while no host could find it.
func TestARunnerWhoseRecordCannotBeWrittenLetsGo(t *testing.T) {
	dir, rec := t.TempDir(), Record{Kind: "agy", Gen: "v1", Instance: "secret"}
	blocked := filepath.Join(dir, "agy-v1.json.tmp") // a directory where the record is written
	if err := os.Mkdir(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	if lease, err := Register(dir, rec); err == nil {
		lease.Close()
		t.Fatal("a runner with no record was registered")
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	lease, err := Register(dir, rec)
	if err != nil {
		t.Fatalf("its next start: %v", err)
	}
	lease.Close()
}

func TestGoneRequiresCompleteLeaseEvidence(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	lease, err := Register(dir, Record{Kind: "codex", Gen: "v2", Instance: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	born := Find(dir, "codex", "fixture").At.UnixNano()
	if Gone(dir, "codex", born) || !Gone(dir, "codex", born-1) {
		t.Fatal("wrong generation")
	}
	if err := os.Remove(lease.path + ".json"); err != nil {
		t.Fatal(err)
	}
	if Gone(dir, "codex", born) {
		t.Fatal("missing record counted as a release")
	}
	lease.Close()
	if !Gone(dir, "codex", born) {
		t.Fatal("released registration still present")
	}
}
