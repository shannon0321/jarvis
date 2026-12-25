package runnergen

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var lineupStart = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func live(kind, gen, exe string, at time.Duration) noderunner.Entry {
	return noderunner.Entry{Record: noderunner.Record{Kind: kind, Gen: gen, Exe: exe, At: lineupStart.Add(at)}, Alive: true}
}

// Two generations of a kind run (the current one and one draining) and a third build is installed: its runner starts
// once the oldest has drained past DrainBound and not before; MaxLive holds.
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

	// The third runs: it is current, and a fourth build waits whatever drains, MaxLive generations being alive.
	third := append(entries, live("agy", "build-3", "fp-3", 3*time.Hour))
	now := lineupStart.Add(30 * time.Hour)
	lineup := Lineup(third, "fp-3", now)
	if running, _ := Admit(lineup, "agy", "fp-3"); !running {
		t.Fatal("the installed build's runner is not seen running")
	}
	if !lineup[2].Current || !lineup[2].Installed || !lineup[0].Pinned || !lineup[1].Pinned {
		t.Fatalf("three generations: %+v", lineup)
	}
	if _, start := Admit(Lineup(third, "fp-4", now), "agy", "fp-4"); start {
		t.Fatalf("a fourth generation started beside %d live ones", MaxLive)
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
