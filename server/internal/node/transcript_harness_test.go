package node

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/node/dirmemo"
)

// countDBGlobs counts the Codex database lookups' globs under dir (codexAppDBGlob) until the test ends.
func countDBGlobs(t testing.TB, dir string) *atomic.Int64 {
	t.Helper()
	var globs atomic.Int64
	old := codexAppDBGlob
	codexAppDBGlob = func(pattern string) ([]string, error) {
		if strings.HasPrefix(pattern, dir) {
			globs.Add(1)
		}
		return old(pattern)
	}
	t.Cleanup(func() { codexAppDBGlob = old })
	return &globs
}

// withPaginatedHistory gives home a history database, as paginated Codex history keeps: a lookup of its threads globs
// the home for it and for the state database (none here, so nothing is read with sqlite3).
func withPaginatedHistory(t testing.TB, home string) {
	t.Helper()
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "thread_history_1.sqlite"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	codexPagedDBs.Forget(home)
	t.Cleanup(func() { codexPagedDBs.Forget(home) })
}

type lookClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *lookClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *lookClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// settledLooks gives the node the projects-directory memo New gives it, on a clock past the fixtures' directories.
func settledLooks(n *Node) *lookClock {
	clock := &lookClock{now: time.Now().Add(2 * time.Second)}
	n.pathLooks = dirmemo.New(clock, pathRecheck, time.Second)
	return clock
}

// Within codex.NativeDBRefresh a home's paginated history answers every row without a glob: 300 rows asking globbed the
// home twice each (the history and the state database) before the cache was looked at.
func TestPaginatedHistoryIsGlobbedOncePerRefreshNotPerRow(t *testing.T) {
	n, _ := testNode(t)
	home := n.codexHome()
	withPaginatedHistory(t, home)
	globs := countDBGlobs(t, home)
	for range 300 {
		if _, ok := codexPaginatedThreads(home)["0e000000-0000-4000-8000-0000000000d1"]; ok {
			t.Fatal("a thread of an empty history")
		}
	}
	if got := globs.Load(); got != 2 {
		t.Fatalf("300 asks within codex.NativeDBRefresh globbed the home %d times, want 2 (its two databases, once)", got)
	}
}

// A Claude session whose transcript is not there yet is looked for in the projects directories once while they stay as
// they were, not once a row a second; the transcript Claude then writes moves its directory and is found at the next
// look. A found transcript is looked for again (a newer copy elsewhere) only once the directories move too.
func TestAMissingTranscriptIsLookedForOncePerChangeOfTheProjects(t *testing.T) {
	n, home := testNode(t)
	n.pathsAt = map[string]time.Time{}
	writeTranscript(t, home, "/work/other", "0e000000-0000-4000-8000-0000000000e0", time.Now())
	clock := settledLooks(n)
	const id = "0e000000-0000-4000-8000-0000000000e1"
	n.agents[id] = host.Agent{Agent: "claude"}
	before := n.projectGlobs.Load()
	for range 100 {
		if got := n.transcriptPath(id); got != "" {
			t.Fatalf("a transcript before it was written: %q", got)
		}
	}
	if read := n.projectGlobs.Load() - before; read != 1 {
		t.Fatalf("100 lookups of a missing transcript read the projects directories %d times, want once", read)
	}
	path := writeTranscript(t, home, "/work/app", id, time.Now())
	clock.advance(2 * time.Second)
	if got := n.transcriptPath(id); got != path {
		t.Fatalf("the transcript written since: %q, want %q", got, path)
	}
	clock.advance(2 * time.Second) // its directory settled
	n.transcriptPath(id)
	before = n.projectGlobs.Load()
	for range 10 {
		age(n, id)
		if got := n.transcriptPath(id); got != path {
			t.Fatalf("looked again: %q, want %q", got, path)
		}
	}
	if read := n.projectGlobs.Load() - before; read != 0 {
		t.Fatalf("looking again with the projects as they were read them %d times, want 0", read)
	}
}

// What the poller fingerprints moves when a transcript grows, the hosts report another agent, or a transcript
// appears in the projects directories, and only then: an idle node skips its rebuilds (listpace).
func TestListInputsMoveOnlyWithWhatTheListReads(t *testing.T) {
	n, home := testNode(t)
	n.pathsAt = map[string]time.Time{}
	clock := settledLooks(n)
	const id = "0e000000-0000-4000-8000-0000000000f1"
	path := writeTranscript(t, home, "/work/app", id, time.Now())
	n.setPath(id, path)
	n.agents[id] = host.Agent{Agent: "claude", AgentStatus: "idle"}
	before := n.listInputs()
	if n.listInputs() != before {
		t.Fatal("the fingerprint moved with nothing changed")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("{}\n")
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	grown := n.listInputs()
	if grown == before {
		t.Fatal("a grown transcript left the fingerprint as it was")
	}
	n.mu.Lock()
	n.agents[id] = host.Agent{Agent: "claude", AgentStatus: "working"}
	n.mu.Unlock()
	working := n.listInputs()
	if working == grown {
		t.Fatal("an agent the hosts report anew left the fingerprint as it was")
	}
	writeTranscript(t, home, "/work/new", "0e000000-0000-4000-8000-0000000000f2", time.Now())
	clock.advance(time.Second)
	if n.listInputs() == working {
		t.Fatal("a new transcript in the projects directories left the fingerprint as it was")
	}
}

// BenchmarkTranscriptPathOfSessionsAtRest is a list pass's lookups for 200 Claude sessions past pathRecheck, with the
// projects directories at rest: no projects directory read per row.
func BenchmarkTranscriptPathOfSessionsAtRest(b *testing.B) {
	n, home := testNode(b)
	n.pathsAt = map[string]time.Time{}
	clock := &lookClock{now: time.Now().Add(2 * time.Second)}
	n.pathLooks = dirmemo.New(clock, time.Hour, time.Hour)
	var ids []string
	for i := range 200 {
		id := fmt.Sprintf("0e000000-0000-4000-8000-%012x", i)
		ids = append(ids, id)
		writeTranscript(b, home, fmt.Sprintf("/work/p%d", i%20), id, time.Now())
		n.agents[id] = host.Agent{Agent: "claude"}
	}
	clock.advance(2 * time.Second)
	for _, id := range ids {
		n.transcriptPath(id) // found once
	}
	globs := n.projectGlobs.Load()
	b.ReportAllocs()
	for b.Loop() {
		for _, id := range ids {
			age(n, id)
			n.transcriptPath(id)
		}
	}
	b.ReportMetric(float64(n.projectGlobs.Load()-globs)/float64(b.N), "projectglobs/op")
	if n.projectGlobs.Load() != globs {
		b.Fatalf("a pass at rest read the projects %d times", n.projectGlobs.Load()-globs)
	}
}
