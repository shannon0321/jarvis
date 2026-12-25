package codex

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// steppingClock is a clock the test moves by hand.
type steppingClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *steppingClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *steppingClock) advance(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}

// Archiving a live, idle Codex session in Persona makes the app-server file the thread away and say so
// (thread/archived, then the thread unloads). None of that is the conversation's activity: stamped as its last change,
// the manager read the echo of its own archive as new activity and restored the session at once. The thread reporting
// it is idle again while it already was, or unloaded once it is closed, is not activity either. A real new turn on the thread still moves the row's
// time, which is what restores an archived session.
func TestArchivingALiveIdleCodexThreadKeepsItsLastActivity(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	clock := &steppingClock{at: time.Unix(1000, 0).UTC()}
	native, app := newAppFixture(t)
	r := NewRuntime(Config{
		Dialect: "codex", Clock: clock, PersonaExecutable: filepath.Join(string(filepath.Separator), "fixture", "personad"),
		Profiles: []Profile{{Name: "codex", Command: "codex"}}, TicketIssuer: ticketFixture{},
		Spawner: spawnFixture(func(context.Context, Launch) (io.ReadWriteCloser, error) { return native, nil }),
	})
	runtimeSide, nodeSide := net.Pipe()
	t.Cleanup(func() { _ = runtimeSide.Close(); _ = nodeSide.Close() })
	node := rpc.New("node", nodeSide)
	node.OnRequest = func(context.Context, string, json.RawMessage) (any, error) { return map[string]bool{"ok": true}, nil }
	rows := make(chan proto.Session, 64)
	node.OnEvent = func(event string, raw json.RawMessage) {
		if event != "runtime.sessions" {
			return
		}
		var listed struct {
			Sessions []proto.Session `json:"sessions"`
		}
		if json.Unmarshal(raw, &listed) == nil {
			for _, row := range listed.Sessions {
				rows <- row
			}
		}
	}
	go func() { _ = node.Serve(ctx, nodeSide) }()
	go func() { _ = r.Serve(ctx, runtimeSide) }()

	answered := make(chan struct{})
	go func() {
		defer close(answered)
		app.startedThread()
	}()
	var started struct{ Session proto.Session }
	callFixture(t, ctx, node, "session.start", map[string]string{"launcher": "codex"}, &started)
	<-answered
	id, last := started.Session.SessionID, started.Session.UpdatedAt
	if last.IsZero() || started.Session.Status != proto.StatusIdle {
		t.Fatalf("started row = %+v", started.Session)
	}

	clock.advance(time.Minute)
	archived := make(chan struct{})
	go func() {
		defer close(archived)
		app.answer(app.receive("thread/archive"), map[string]any{})
		app.onThread("thread/archived", map[string]any{})
		app.onThread("thread/status/changed", map[string]any{"status": map[string]string{"type": "notLoaded"}})
		app.onThread("thread/closed", map[string]any{})
	}()
	callFixture(t, ctx, node, "session.archive", map[string]string{"session_id": id}, nil)
	<-archived
	row := waitRow(t, ctx, rows, id, func(s proto.Session) bool { return s.Archived && s.Status == proto.StatusOffline })
	if !row.UpdatedAt.Equal(last) {
		t.Fatalf("archiving stamped new activity: updated_at %v, was %v", row.UpdatedAt, last)
	}

	// The app-server may report the closed thread unloaded after it closed it. That neither counts as activity nor
	// brings the row back from offline. (Restored in Codex, the next row shows that the report has been read.)
	clock.advance(time.Minute)
	app.onThread("thread/status/changed", map[string]any{"status": map[string]string{"type": "notLoaded"}})
	app.onThread("thread/unarchived", map[string]any{})
	row = waitRow(t, ctx, rows, id, func(s proto.Session) bool { return !s.Archived })
	if row.Status != proto.StatusOffline || !row.UpdatedAt.Equal(last) {
		t.Fatalf("an unloaded report after the close: status %s, updated_at %v (was %v)", row.Status, row.UpdatedAt, last)
	}

	clock.advance(time.Minute)
	app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "turn-after-archive"}})
	row = waitRow(t, ctx, rows, id, func(s proto.Session) bool { return s.Status == proto.StatusWorking })
	if want := clock.Now(); !row.UpdatedAt.Equal(want) {
		t.Fatalf("a new turn did not count as activity: updated_at %v, want %v", row.UpdatedAt, want)
	}
}

func waitRow(t *testing.T, ctx context.Context, rows <-chan proto.Session, id string, done func(proto.Session) bool) proto.Session {
	t.Helper()
	for {
		select {
		case row := <-rows:
			if row.SessionID == id && done(row) {
				return row
			}
		case <-ctx.Done():
			t.Fatalf("session %s never reached the expected state: %v", id, ctx.Err())
			return proto.Session{}
		}
	}
}
