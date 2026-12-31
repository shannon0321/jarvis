package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestForegroundCompletionIsUnreadAcrossSessionSources(t *testing.T) {
	ctx := context.Background()
	ft := newFleetTest(t)
	old := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	rows := []proto.Session{
		{SessionID: "claude", SourceKind: proto.SourceRuntime, Launcher: "claude"},
		{SessionID: "codex", SourceKind: proto.SourceRuntime, Launcher: "codex"},
		{SessionID: "agy", SourceKind: proto.SourceRuntime, Launcher: "agy", Background: []proto.BackgroundTask{{ID: "worker", Kind: "shell"}}},
		{SessionID: "omp", SourceKind: proto.SourceRuntime, Launcher: "omp"},
		{SessionID: "terminal", SpaceKind: "herdr", Launcher: "codex-relay"},
		{SessionID: "codex-app", SourceKind: "codex_app_server"},
		{SessionID: "claude-desktop", SourceKind: proto.SourceClaudeDesktop},
	}
	for i := range rows {
		rows[i].Status, rows[i].UpdatedAt = proto.StatusWorking, old
	}
	ft.sessions("mac", rows...)
	for i := range rows {
		// An older app's look during the turn, as well as its old transcript timestamp, must not count.
		ft.s.markSeen(ctx, "mac", rows[i].SessionID)
		rows[i].Status = proto.StatusIdle
	}
	ft.sessions("mac", rows...)
	for _, row := range ft.lastList("mac") {
		if row.State != proto.StateUnread || row.CompletedAt == nil || !row.CompletedAt.After(row.SeenAt) ||
			row.BackgroundWorking != (row.SessionID == "agy") || agentguard.ListStateLabel(row) != "finished, unseen" {
			t.Errorf("%s: status=%s state=%s completed=%v seen=%v background=%v label=%q",
				row.SessionID, row.Status, row.State, row.CompletedAt, row.SeenAt, row.BackgroundWorking, agentguard.ListStateLabel(row))
		}
	}

	reloaded := New(Options{Hub: ft.f, Store: func() Store { return ft.st }, Logf: testLogf(t), Devices: ft.d})
	if !reloaded.sessionReads.Load(ctx) {
		t.Fatal("failed to reload read and completion watermarks")
	}
	for _, row := range reloaded.decoratedUnarchived("mac") {
		if row.State != proto.StateUnread || row.CompletedAt == nil {
			t.Fatalf("reloaded %s lost unread completion", row.SessionID)
		}
		reloaded.markSessionSeen(ctx, "mac", row.SessionID, row.CompletedAt.Add(-time.Microsecond), managerstore.SessionView{})
		if !reloaded.sessionReads.SeenAt("mac", row.SessionID).Equal(row.SeenAt) {
			t.Errorf("stale receipt advanced %s", row.SessionID)
		}
		reloaded.markSessionSeen(ctx, "mac", row.SessionID, *row.CompletedAt, managerstore.SessionView{})
		if got := ft.stateOf("mac", row.SessionID); got != proto.StateIdle {
			t.Errorf("seen %s = %s, want idle", row.SessionID, got)
		}
	}
}

// flakySeenMem is the fleet's store whose first SeenTimes fails, as a database that blipped while the manager
// started.
type flakySeenMem struct {
	*fleetMem
	mu    sync.Mutex
	fails int // SeenTimes calls still to fail
	calls int
}

func (m *flakySeenMem) SeenTimes(ctx context.Context) (map[[2]string]managerstore.SessionView, error) {
	m.mu.Lock()
	m.calls++
	fail := m.fails > 0
	if fail {
		m.fails--
	}
	m.mu.Unlock()
	if fail {
		return nil, errors.New("connection refused")
	}
	return m.fleetMem.SeenTimes(ctx)
}

func (m *flakySeenMem) seenCalls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// newFlakySeenTest is newFleetTest on a store whose first SeenTimes fails, with a finished session the user looked
// at after it finished (seen in the table at seen).
func newFlakySeenTest(t *testing.T) (*fleetTest, *flakySeenMem, time.Time) {
	t.Helper()
	ft := newFleetTest(t)
	seen := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	ft.st.seen[[2]string{"mac", "s1"}] = managerstore.SessionView{SeenAt: seen}
	st := &flakySeenMem{fleetMem: ft.st, fails: 1}
	ft.s = New(Options{Hub: ft.f, Store: func() Store { return st }, Logf: t.Logf, Devices: ft.d})
	ft.d.setSessions("mac", []proto.Session{{SessionID: "s1", Status: proto.StatusDone, UpdatedAt: seen.Add(-time.Minute)}})
	return ft, st, seen
}

func (ft *fleetTest) stateOf(machine, session string) string {
	ft.t.Helper()
	for _, s := range ft.lastList(machine) {
		if s.SessionID == session {
			return s.State
		}
	}
	ft.t.Fatalf("%s/%s not in the hub's list", machine, session)
	return ""
}

// Seen times that could not be read when the manager started are read on the hub's next connection: the session
// the user had looked at is idle again, not unread until opened once more.
func TestSeenTimesReadAgainOnFleetUp(t *testing.T) {
	ft, st, seen := newFlakySeenTest(t)
	ft.s.FleetUp(context.Background())
	if got := ft.s.sessionReads.SeenAt("mac", "s1"); !got.IsZero() {
		t.Fatalf("seenAt after the failed read = %v", got)
	}
	if got := ft.stateOf("mac", "s1"); got != proto.StateUnread {
		t.Fatalf("state after the failed read = %q", got)
	}

	ft.s.FleetUp(context.Background())
	if got := ft.s.sessionReads.SeenAt("mac", "s1"); !got.Equal(seen) {
		t.Fatalf("seenAt = %v, want %v", got, seen)
	}
	if got := ft.stateOf("mac", "s1"); got != proto.StateIdle {
		t.Fatalf("state = %q, want idle", got)
	}

	ft.s.FleetUp(context.Background()) // read once they could be
	if n := st.seenCalls(); n != 2 {
		t.Fatalf("SeenTimes called %d times, want 2", n)
	}
}

// The expire loop's retry (retrySeen) reads them without a new connection to the hub, keeps a time marked
// meanwhile, and tells the hub the lists with the states it now knows.
func TestSeenTimesRetryKeepsMarkedMeanwhile(t *testing.T) {
	ft, _, seen := newFlakySeenTest(t)
	ft.s.FleetUp(context.Background())
	newer := time.Now().UTC()
	ft.s.sessionReads.Mark(context.Background(), "mac", "s2", time.Time{}, managerstore.SessionView{SeenAt: newer})
	ft.s.sessionReads.Mark(context.Background(), "mac", "s1", time.Time{}, managerstore.SessionView{SeenAt: newer})
	delete(ft.st.seen, [2]string{"mac", "s2"})
	ft.st.seen[[2]string{"mac", "s1"}] = managerstore.SessionView{SeenAt: seen}

	ft.s.retrySeen(context.Background())
	if got := ft.s.sessionReads.SeenAt("mac", "s1"); !got.Equal(newer) || got.Equal(seen) {
		t.Fatalf("s1 seenAt = %v, want the newer %v", got, newer)
	}
	if got := ft.s.sessionReads.SeenAt("mac", "s2"); !got.Equal(newer) {
		t.Fatalf("s2 seenAt = %v, want %v", got, newer)
	}
	if got := ft.stateOf("mac", "s1"); got != proto.StateIdle {
		t.Fatalf("state = %q, want idle", got)
	}
}

// A store that does not keep seen times (errNoTable) is not asked again.
func TestSeenTimesNoTableNotRetried(t *testing.T) {
	ft := newFleetTest(t)
	st := &noSeenMem{fleetMem: ft.st}
	ft.s = New(Options{Hub: ft.f, Store: func() Store { return st }, Logf: t.Logf, Devices: ft.d})
	ft.s.FleetUp(context.Background())
	ft.s.FleetUp(context.Background())
	if st.calls != 1 {
		t.Fatalf("SeenTimes called %d times, want 1", st.calls)
	}
}

type noSeenMem struct {
	*fleetMem
	calls int
}

func (m *noSeenMem) SeenTimes(context.Context) (map[[2]string]managerstore.SessionView, error) {
	m.calls++
	return nil, errNoTable
}

// A runtime's session the user saw is told to its node (#6299), so a runtime keeping an unread mark of its own (Paseo)
// clears it: only while its node lists it as unread (done), and only a runtime's.
func TestSeenToldToTheRuntimesNode(t *testing.T) {
	ft := newFleetTest(t)
	ft.d.setSessions("mac", []proto.Session{
		{SessionID: "paseo-1", Status: proto.StatusDone, SourceKind: proto.SourceRuntime},
		{SessionID: "paseo-2", Status: proto.StatusIdle, SourceKind: proto.SourceRuntime},
		{SessionID: "11111111-2222-4333-8444-555555555555", Status: proto.StatusDone},
	})
	for _, id := range []string{"paseo-2", "11111111-2222-4333-8444-555555555555", "paseo-1"} {
		ft.s.markSeen(context.Background(), "mac", id)
	}
	waitFor(t, "the node told", func() bool { return len(ft.d.callsTo("mac", deviceSessionSeen)) == 1 })
	if got := string(ft.d.callsTo("mac", deviceSessionSeen)[0]); got != `{"session_id":"paseo-1"}` {
		t.Fatalf("told %s", got)
	}
}

func TestSeenReceiptPreservesMessagePositionAcrossCompletions(t *testing.T) {
	ft := newFleetTest(t)
	row := proto.Session{SessionID: "chat", Status: proto.StatusWorking, Assistant: true}
	ft.sessions("mac", row)
	row.Status = proto.StatusIdle
	ft.sessions("mac", row)
	first := ft.lastList("mac")[0].CompletedAt
	post := func(seq string) {
		path := "/api/v1/sessions/mac/chat/seen?completed_at=" + url.QueryEscape(first.Format(time.RFC3339Nano)) + "&last_read_seq=" + seq + "&history=history-a"
		w := httptest.NewRecorder()
		ft.s.fleetHandler(http.NotFoundHandler()).ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, nil))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	post("7")
	ft.s.sessionReads.Complete("mac", "chat", first.Add(time.Second))
	post("99")
	restarted := New(Options{Hub: ft.f, Store: func() Store { return ft.st }, Logf: testLogf(t), Devices: ft.d})
	restarted.sessionReads.Load(t.Context())
	next := restarted.decoratedUnarchived("mac")[0]
	raw, err := json.Marshal(next)
	var wire struct {
		Seq     int64  `json:"last_read_seq"`
		History string `json:"last_read_history"`
	}
	if err != nil || json.Unmarshal(raw, &wire) != nil || wire.Seq != 7 || wire.History != "history-a" || next.State != proto.StateUnread {
		t.Fatalf("reopened state=%s cursor=%+v err=%v", next.State, wire, err)
	}
}
