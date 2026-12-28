package runnergen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/link"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var lineupStart = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func live(kind, gen, exe string, at time.Duration) noderunner.Entry {
	return noderunner.Entry{Record: noderunner.Record{Kind: kind, Gen: gen, Exe: exe, At: lineupStart.Add(at)}, Alive: true}
}

// Two generations of a kind run (the current one and one draining) and a third build is installed: its runner starts
// once the oldest has drained past DrainBound and not before.
func TestAThirdBuildStartsOnceTheOldestHasDrainedPastTheBound(t *testing.T) {
	t.Parallel()
	entries := []noderunner.Entry{live("agy", "build-1", "fp-1", 0), live("agy", "build-2", "fp-2", time.Hour)}
	secondBorn := lineupStart.Add(time.Hour)

	early := Lineup(entries, "fp-3", secondBorn.Add(DrainBound-time.Minute))
	if running, start := Admit(early, "agy", "fp-3"); running || start {
		t.Fatalf("within the bound: running %v start %v", running, start)
	}
	if early[0].Pinned || !early[1].Current || !early[0].DrainingSince.Equal(secondBorn) {
		t.Fatalf("within the bound: %+v", early)
	}

	late := Lineup(entries, "fp-3", secondBorn.Add(DrainBound+time.Minute))
	if !late[0].Pinned || late[1].Pinned {
		t.Fatalf("past the bound: %+v", late)
	}
	if _, start := Admit(late, "agy", "fp-3"); !start {
		t.Fatal("the installed build's runner was held back by a generation drained past the bound")
	}
	if _, start := Admit(late, "codex", "fp-3"); !start {
		t.Fatal("another kind was held back")
	}
}

// registered puts a running runner in dir's registry, as if it had started at, and returns what ends it.
func registered(t *testing.T, dir, kind, gen, exe string, at time.Duration) (ends func()) {
	t.Helper()
	path := filepath.Join(dir, kind+"-"+gen)
	raw, err := json.Marshal(noderunner.Record{Kind: kind, Gen: gen, Exe: exe, At: lineupStart.Add(at),
		PID: os.Getpid(), Start: osproc.Identify(os.Getpid()).Start})
	if err == nil {
		err = os.WriteFile(path+".json", raw, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	lock, err := link.LockFileHandle(path+".lock", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	return func() {
		if err := os.Remove(path + ".json"); err != nil {
			t.Fatal(err)
		}
		_ = lock.Close()
	}
}

// The oldest runner's time runs from when it first had to drain. The runner that took its place then drains in turn and
// ends, and a host is replaced with every build: neither starts the hour again.
func TestAMiddleBuildThatEndsDoesNotRestartTheOldestOnesTime(t *testing.T) {
	t.Parallel()
	const kind = "agy"
	dir := t.TempDir()
	at := func(d time.Duration) time.Time { return lineupStart.Add(d) }
	oldest := func(installed string, now time.Duration) (Generation, bool) {
		t.Helper()
		entries, err := noderunner.List(dir)
		if err != nil {
			t.Fatal(err)
		}
		lineup := Lineup(entries, installed, at(now))
		if len(lineup) == 0 || lineup[0].Gen != "build-1" {
			t.Fatalf("lineup %+v", lineup)
		}
		_, start := Admit(lineup, kind, installed)
		return lineup[0], start
	}

	registered(t, dir, kind, "build-1", "fp-1", 0)
	endSecond := registered(t, dir, kind, "build-2", "fp-2", time.Hour)
	NewBuilds("fp-2", "build-2").Observe(dir, "fp-2", at(time.Hour+time.Second))
	if g, start := oldest("fp-3", 2*time.Hour+time.Minute); !g.Pinned || !start {
		t.Fatalf("past the bound: %+v, start %t", g, start)
	}

	endThird := registered(t, dir, kind, "build-3", "fp-3", 2*time.Hour+time.Minute)
	host := NewBuilds("fp-3", "build-3") // the next build's host
	host.Observe(dir, "fp-3", at(2*time.Hour+2*time.Minute))
	endSecond()
	report, _ := host.Observe(dir, "fp-3", at(2*time.Hour+3*time.Minute))
	if g := report.Runners[0]; !g.Pinned || g.DrainingSince == nil || !g.DrainingSince.Equal(at(time.Hour)) {
		t.Fatalf("the middle build ended: the host reports the oldest as %+v, want it pinned since %v", g, at(time.Hour))
	}
	if g, start := oldest("fp-4", 2*time.Hour+4*time.Minute); !g.Pinned || !start {
		t.Fatalf("the middle build ended: %+v, start %t; the next build's runner waits another hour", g, start)
	}

	// Alone it is current again and takes new sessions, so its next drain has a time of its own.
	endThird()
	host.Observe(dir, "fp-3", at(3*time.Hour))
	if g, _ := oldest("fp-3", 3*time.Hour); !g.Current || g.Pinned || !g.DrainingSince.IsZero() {
		t.Fatalf("left alone: %+v", g)
	}
	registered(t, dir, kind, "build-5", "fp-5", 4*time.Hour)
	host.Observe(dir, "fp-5", at(4*time.Hour+time.Second))
	if g, _ := oldest("fp-5", 4*time.Hour+time.Minute); g.Pinned || !g.DrainingSince.Equal(at(4*time.Hour)) {
		t.Fatalf("draining again: %+v, want since %v", g, at(4*time.Hour))
	}
}

func TestPinnedRunnersDoNotBlockNewGenerations(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"agy", "codex", "claude"} {
		t.Run(kind, func(t *testing.T) {
			entries := []noderunner.Entry{live(kind, "build-1", "fp-1", 0), live(kind, "build-2", "fp-2", time.Hour),
				live(kind, "build-3", "fp-3", 3*time.Hour)}
			now := lineupStart.Add(5 * time.Hour)
			for _, exe := range []string{"fp-4", "fp-5"} {
				lineup := Lineup(entries, exe, now)
				if !lineup[0].Pinned || !lineup[1].Pinned || !lineup[len(lineup)-1].Current {
					t.Fatalf("before %s: %+v", exe, lineup)
				}
				if running, start := Admit(lineup, kind, exe); running || !start {
					t.Fatalf("before %s: running %t, start %t", exe, running, start)
				}
				entries = append(entries, live(kind, exe, exe, now.Sub(lineupStart)))
				lineup = Lineup(entries, exe, now)
				if g := lineup[len(lineup)-1]; !g.Current || !g.Installed || g.Pinned {
					t.Fatalf("after %s: %+v", exe, lineup)
				}
				if running, start := Admit(lineup, kind, exe); !running || start {
					t.Fatalf("after %s: running %t, start %t", exe, running, start)
				}
				now = now.Add(DrainBound + time.Minute)
			}
		})
	}
}

// The current runner is the installed build's newest; with none of it up, the newest there is, so a build whose runner
// does not come up leaves the one before it serving.
func TestLineupCurrentIsTheInstalledBuildsRunner(t *testing.T) {
	t.Parallel()
	entries := []noderunner.Entry{live("codex", "build-2", "fp-2", time.Hour), live("codex", "build-1", "fp-1", 0)}
	for installed, current := range map[string]string{"fp-2": "build-2", "fp-1": "build-1", "fp-3": "build-2"} {
		for _, g := range Lineup(entries, installed, lineupStart.Add(3*time.Hour)) {
			if g.Current != (g.Gen == current) || g.Pinned == g.Current {
				t.Errorf("%s installed: %+v", installed, g)
			}
		}
	}
	gone := noderunner.Entry{Record: noderunner.Record{Kind: "codex", Gen: "build-0"}}
	if got := Lineup([]noderunner.Entry{gone}, "fp-2", lineupStart); len(got) != 0 {
		t.Fatalf("a runner that is gone is in the lineup: %+v", got)
	}
}

// The report says which generation each live runner runs, which is current, and which is pinned; it is sent again
// only when it changes, a generation passing the bound included.
func TestBuildsReportsPinnedGenerationsAndChanges(t *testing.T) {
	t.Parallel()
	lineup := Lineup([]noderunner.Entry{live("agy", "build-1", "fp-1", 0), live("agy", "build-2", "fp-2", time.Hour)},
		"fp-2", lineupStart.Add(time.Hour+DrainBound+time.Second))
	got := Report(lineup, "build-2")
	want := proto.RunnerBuilds{Installed: "build-2", Runners: []proto.RunnerGeneration{
		{Kind: "agy", Gen: "build-1", Pinned: true},
		{Kind: "agy", Gen: "build-2", Current: true, Installed: true},
	}}
	if got.Installed != want.Installed || len(got.Runners) != 2 || got.Runners[1] != want.Runners[1] ||
		got.Runners[0].Pinned != true || got.Runners[0].DrainingSince == nil || !got.Runners[0].DrainingSince.Equal(lineupStart.Add(time.Hour)) {
		t.Fatalf("report %+v", got)
	}

	dir := t.TempDir()
	b := NewBuilds("fp-served", "Build-2")
	if _, changed := b.Observe(dir, "fp-served", lineupStart); !changed {
		t.Fatal("the first report was not sent")
	}
	if r := b.Last(); r == nil || r.Installed != "build-2" || len(r.Runners) != 0 {
		t.Fatalf("an empty registry: %+v", r)
	}
	if _, changed := b.Observe(dir, "fp-served", lineupStart.Add(time.Minute)); changed {
		t.Fatal("an unchanged report was sent again")
	}
	if r, changed := b.Observe(dir, "fp-other", lineupStart.Add(2*time.Minute)); !changed || r.Installed != "" {
		t.Fatalf("another build installed with no runner of it: %+v changed %v", r, changed)
	}
	var none *Builds
	if r, changed := none.Observe(dir, "fp", lineupStart); changed || none.Last() != nil || r.Runners != nil {
		t.Fatal("a host with no report said something")
	}
	if err := os.WriteFile(filepath.Join(dir, "unrelated.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, changed := b.Observe(dir, "fp-other", lineupStart.Add(3*time.Minute)); changed {
		t.Fatal("a file that is no runner's record changed the report")
	}
}
