package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A session moves to the next generation at its turn's end: the draining runner refuses to let it go mid-turn, keeps
// no State of its own (the current generation's records stand), and releases it with its record once idle; the next
// generation adopts it with a quiet idle boundary (StopIdle) and resumes the same Claude session on the next message.
func TestGenerationHandoverMovesASessionAtItsTurnsEnd(t *testing.T) {
	t.Parallel()
	state := filepath.Join(t.TempDir(), "claude.json")
	var logMu sync.Mutex
	var logs []string
	old := connect(t, withState(state), func(c *Config) {
		c.Logf = func(format string, args ...any) {
			logMu.Lock()
			logs = append(logs, fmt.Sprintf(format, args...))
			logMu.Unlock()
		}
	})
	_ = take(t, old.ctx, old.hello)
	p := old.start(t, "Review the export layout", nil)
	_ = take(t, old.ctx, p.received)
	before := readStored(t, state)
	if len(before) != 1 {
		t.Fatalf("state %+v", before)
	}

	var drained struct{ Held int }
	old.call(t, "runtime.drain", map[string]any{"draining": true}, &drained)
	if drained.Held != 1 {
		t.Fatalf("a draining runner let its running session go: held %d", drained.Held)
	}
	var coded *rpc.Error
	if err := old.peer.Call(old.ctx, "runtime.prepare_release", map[string]any{"session_id": sid, "epoch": 1}, nil); err == nil ||
		!errors.As(err, &coded) || coded.Code != "agent_busy" {
		t.Fatalf("a session was released mid-turn: %v", err)
	}
	if err := old.peer.Call(old.ctx, "session.start", map[string]any{"session_id": "b1234567-1234-4234-8234-123456789abc",
		"launcher": "wrapped", "cwd": t.TempDir(), "text": "hi"}, nil); err == nil || !strings.Contains(err.Error(), "draining") {
		t.Fatalf("a draining runner started a session: %v", err)
	}
	p.emit(t, `{"type":"assistant","uuid":"a0000000-0000-4000-8000-000000000001","message":{"model":"opus","content":[{"type":"text","text":"Done"}]}}`,
		`{"type":"result","subtype":"success","result":"Done"}`)
	old.next(t, "runtime.sessions", has(`"status":"idle"`, `"last_text":"Done"`)) // this turn's end, not an idle row before it
	var offline []harness.OfflineTransfer
	old.call(t, "runtime.release_batch", harness.OfflineBatch{Entries: []harness.OfflineTransfer{{SessionID: sid, Epoch: 1}}}, &offline)
	if len(offline) != 1 || offline[0].Error == nil || offline[0].Error.Code != harness.ErrBusy.Code {
		t.Fatalf("offline release took a warm Claude worker: %+v", offline)
	}
	var released struct {
		Epoch  int64           `json:"epoch"`
		Record json.RawMessage `json:"record"`
	}
	old.call(t, "runtime.prepare_release", map[string]any{"session_id": sid, "epoch": 1}, &released)
	if released.Epoch != 1 || !strings.Contains(string(released.Record), sid) {
		t.Fatalf("release = %+v", released)
	}
	transfer := map[string]any{"session_id": sid, "epoch": 1, "record": released.Record}
	old.call(t, "runtime.seal", transfer, nil)
	old.call(t, "runtime.release", transfer, nil)
	old.next(t, "runtime.sessions", func(raw json.RawMessage) bool { return !strings.Contains(string(raw), sid) })
	if after := readStored(t, state); len(after) != 1 || after[0].Session != sid {
		t.Fatalf("a draining runner wrote State: %+v", after)
	}
	logMu.Lock()
	for _, entry := range logs {
		if strings.Contains(entry, "claude: stdout:") {
			logMu.Unlock()
			t.Fatalf("planned release logged unexpected stdout error: %q", entry)
		}
	}
	logMu.Unlock()

	next := connect(t, withState(state)) // the installed build's runner, which listed State's sessions when it started
	_ = take(t, next.ctx, next.hello)
	next.next(t, "runtime.sessions", has(`"session_id":"`+sid+`"`, `"transcript":"`+sid+`"`))
	next.call(t, "runtime.adopt", map[string]any{"session_id": sid, "epoch": 2, "record": released.Record}, nil)
	next.next(t, "runtime.sessions", func(raw json.RawMessage) bool {
		if !has(`"session_id":"`+sid+`"`, `"status":"offline"`, `"stop_cause":"idle"`, `"transcript":"`+sid+`"`)(raw) {
			return false
		}
		if strings.Contains(string(raw), `"turn_error"`) {
			t.Errorf("quiet handover fabricated a turn error: %s", raw)
		}
		return true
	})
	next.call(t, "session.send", map[string]any{"session_id": sid, "text": "Go on", "ownership_epoch": 2}, nil)
	child := take(t, next.ctx, next.process)
	if argv := strings.Join(child.spec.Args, " "); !strings.Contains(argv, "--resume "+sid) {
		t.Fatalf("the adopted session did not resume its Claude session: %q", argv)
	}
	next.next(t, "runtime.sessions", func(raw json.RawMessage) bool {
		if !has(`"session_id":"`+sid+`"`, `"status":"working"`)(raw) {
			return false
		}
		if strings.Contains(string(raw), `"stop_cause":"idle"`) {
			t.Errorf("resumed session retained stale idle stop cause: %s", raw)
		}
		return true
	})
}

func TestClaudeReleaseGuardsActiveWorkAndPreservesUnexpectedCrash(t *testing.T) {
	t.Parallel()
	// Legacy stored records without LastStatus stay StopUnknown and never fabricate StopIdle.
	var diagnostic string
	r := NewRuntime(Config{Clock: fakeClock{}, Logf: func(format string, args ...any) {
		diagnostic = fmt.Sprintf(format, args...)
	}})
	legacy := r.restored(stored{Session: sid, Launcher: "wrapped", UpdatedAt: fakeClock{}.Now()})
	if legacy == nil || legacy.row.Status != proto.StatusOffline || legacy.row.Capabilities.StopCause != proto.StopUnknown || legacy.row.TurnError != "" {
		t.Fatalf("legacy record invented outcome: %+v", legacy)
	}

	// Active interaction cards refuse Release even if Status was momentarily idle.
	s := r.newSession(launch{ID: sid, Launcher: "wrapped"})
	s.worker = &worker{cards: map[string]context.CancelFunc{"req-1": func() {}}}
	r.sessions[sid] = s
	if _, err := r.Release(sid); !errors.Is(err, harness.ErrBusy) {
		t.Fatalf("active interaction card was released: %v", err)
	}
	if want := fmt.Sprintf("claude: handoff session_id=%q blocker=question_or_approval", sid); diagnostic != want {
		t.Fatalf("handoff diagnostic = %q, want %q", diagnostic, want)
	}
	clear(s.worker.cards)
	s.row.Background = []proto.BackgroundTask{{ID: "demo", Kind: proto.TaskKindShell}}
	if _, err := r.Release(sid); !errors.Is(err, harness.ErrBusy) {
		t.Fatalf("active background command was released: %v", err)
	}
	if want := fmt.Sprintf("claude: handoff session_id=%q blocker=command", sid); diagnostic != want {
		t.Fatalf("handoff diagnostic = %q, want %q", diagnostic, want)
	}

	// Unexpected worker crash mid-turn (without Release) MUST stay offline with StopUnknown and error metadata.
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	child := f.start(t, "Run build", nil)
	_ = take(t, f.ctx, child.received)
	child.Stop()
	f.next(t, "runtime.sessions", func(raw json.RawMessage) bool {
		if !has(`"session_id":"`+sid+`"`, `"status":"offline"`, `"claude_process_exited"`)(raw) {
			return false
		}
		if strings.Contains(string(raw), `"stop_cause":"idle"`) {
			t.Errorf("unexpected crash mid-turn was masked as idle stop: %s", raw)
		}
		return true
	})

	// Unexpected worker crash while idle (without Release) MUST stay StopUnknown and never be masked as StopIdle.
	fIdle := connect(t)
	_ = take(t, fIdle.ctx, fIdle.hello)
	idleChild := fIdle.start(t, "Quick check", nil)
	_ = take(t, fIdle.ctx, idleChild.received)
	idleChild.emit(t, `{"type":"assistant","uuid":"a0000000-0000-4000-8000-000000000002","message":{"model":"opus","content":[{"type":"text","text":"OK"}]}}`,
		`{"type":"result","subtype":"success","result":"OK"}`)
	fIdle.next(t, "runtime.sessions", has(`"session_id":"`+sid+`"`, `"status":"idle"`))
	idleChild.Stop()
	fIdle.next(t, "runtime.sessions", func(raw json.RawMessage) bool {
		if !has(`"session_id":"`+sid+`"`, `"status":"offline"`)(raw) {
			return false
		}
		if strings.Contains(string(raw), `"stop_cause":"idle"`) {
			t.Errorf("unexpected idle worker death was masked as planned idle handover: %s", raw)
		}
		return true
	})
}

// A stored session's conversation is its transcript's: asked for its items before anything runs it (a session that
// just moved here from another runner), the driver reads them from the transcript.
func TestStoredSessionItemsComeFromItsTranscript(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	transcript := filepath.Join(dir, sid+".jsonl")
	line := `{"type":"assistant","uuid":"a0000000-0000-4000-8000-000000000009","sessionId":"` + sid +
		`","message":{"role":"assistant","model":"opus","content":[{"type":"text","text":"Kept reply"}]}}`
	if err := os.WriteFile(transcript, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := connect(t, func(c *Config) {
		c.Transcript = func(id string) string { return map[bool]string{true: transcript}[id == sid] }
	})
	_ = take(t, f.ctx, f.hello)
	record, _ := json.Marshal(stored{Session: sid, Launcher: "wrapped", Cwd: dir, Title: "Kept", UpdatedAt: fakeClock{}.Now()})
	f.call(t, "runtime.adopt", map[string]any{"session_id": sid, "epoch": 1, "record": json.RawMessage(record)}, nil)
	var pg page
	f.call(t, "session.items", map[string]any{"session_id": sid}, &pg)
	if len(pg.Items) == 0 || !strings.Contains(pg.Items[len(pg.Items)-1].Text, "Kept reply") {
		t.Fatalf("items %+v", pg.Items)
	}
}

// A session unused for longer than State lists one still moves: refused by the next runner for its age it belonged to
// none, and the runner it left waited for it for good.
func TestAnOldSessionMovesToTheNextRunner(t *testing.T) {
	t.Parallel()
	old, next := NewRuntime(Config{Clock: fakeClock{}}), NewRuntime(Config{Clock: fakeClock{}, State: filepath.Join(t.TempDir(), "claude.json")})
	s := old.newSession(launch{ID: sid, Launcher: "wrapped"})
	s.row.UpdatedAt = fakeClock{}.Now().Add(-2 * storedFor)
	old.sessions[sid] = s
	record, err := old.Release(sid)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.Adopt(sid, record); err != nil {
		t.Fatalf("refused: %v", err)
	}
	if held, _ := next.Held(); held != 1 {
		t.Fatalf("the next runner holds %d", held)
	}
	if again := NewRuntime(Config{Clock: fakeClock{}, State: next.cfg.State}); len(again.sessions) != 0 {
		t.Fatal("a restart lists a session older than the list keeps")
	}
}

// An input whose write failed midway holds its session for a while, not for good, and the next runner still answers a
// repeat of it as uncertain instead of sending it as new.
func TestAnUncertainInputMovesWithItsSession(t *testing.T) {
	t.Parallel()
	r := NewRuntime(Config{Clock: fakeClock{}})
	s := r.newSession(launch{ID: sid, Launcher: "wrapped"})
	in := &input{id: "input", client: "message-1", uncertain: errUncertain, uncertainAt: fakeClock{}.Now()}
	s.sent[in.id], s.worker = in, &worker{}
	if s.quiet(fakeClock{}.Now().Add(uncertainFor - time.Second)) {
		t.Fatal("let go while its process may still take the input")
	}
	if !s.quiet(fakeClock{}.Now().Add(uncertainFor)) {
		t.Fatal("an uncertain input held its session for good")
	}
	s.worker = nil
	if !s.quiet(fakeClock{}.Now()) {
		t.Fatal("held for an input whose process is gone")
	}
	adopted := r.restored(s.record())
	if got := adopted.findInput("message-1"); got == nil || !errors.Is(got.uncertain, errUncertain) {
		t.Fatalf("the next runner would send the message again: %+v", got)
	}
}

// A draining runner with zero child processes (s.worker == nil) must release offline sessions even if stale
// background/subagent/compaction metadata lingered on the row, so Held() reaches zero and the runner steps aside.
func TestOfflineSessionWithStaleWorkStillReleasesAndDrains(t *testing.T) {
	t.Parallel()
	r := NewRuntime(Config{Clock: fakeClock{}})
	r.Drain(true)
	s := r.newSession(launch{ID: sid, Launcher: "wrapped"})
	s.row.Status = proto.StatusOffline
	s.row.Background = []proto.BackgroundTask{{ID: "bg-stale"}}
	s.row.BackgroundWorking = true
	s.row.Subagents = []proto.Subagent{{ID: "sub-stale", Running: true, Status: proto.StatusWorking}}
	s.row.Compaction = &proto.Compaction{State: proto.CompactionRunning}
	r.sessions[sid] = s

	if !s.quiet(fakeClock{}.Now()) {
		t.Fatal("offline session without a worker process was treated as busy")
	}
	if _, err := r.Release(sid); err != nil {
		t.Fatalf("release offline session with stale work: %v", err)
	}
	if held, draining := r.Held(); held != 0 || !draining {
		t.Fatalf("after release: held=%d draining=%v; want 0, true", held, draining)
	}
}

func TestGenerationRejectsStaleNativeWrites(t *testing.T) {
	t.Parallel()
	r := NewRuntime(Config{})
	const id = "a1234567-1234-4234-8234-123456789abc"
	record := map[string]string{"session_id": id, "thread": "thread", "agy_conversation": "conversation", "title": "kept"}
	raw, _ := json.Marshal(map[string]any{"session_id": id, "epoch": 4, "record": record})
	if _, err := harness.GenerationCall(r, "runtime.adopt", raw); err != nil {
		t.Fatal(err)
	}
	for _, epoch := range []int{3, 4} {
		raw, _ = json.Marshal(map[string]any{"session_id": id, "resume_session_id": "unrelated", "ownership_epoch": epoch, "title": "edit"})
		_, err := r.newConnection(t.Context()).request(t.Context(), "session.rename", raw)
		var refused *rpc.Error
		if epoch == 3 && (!errors.As(err, &refused) || refused.Code != "stale_epoch") || epoch == 4 && err != nil {
			t.Errorf("rename at %d: %v", epoch, err)
		}
	}
	if _, err := harness.GenerationCall(r, "runtime.release", json.RawMessage(`{"session_id":"`+id+`","epoch":3}`)); err == nil {
		t.Fatal("stale release succeeded")
	}
}

func TestLegacyHostCanUseAnAdoptedSession(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	f.call(t, "runtime.adopt", map[string]any{"session_id": sid, "epoch": 5, "record": stored{Session: sid, Launcher: "wrapped", Cwd: t.TempDir()}}, nil)
	f.call(t, "session.rename", map[string]any{"session_id": sid, "title": "legacy"}, nil)
}

func TestAdoptDoesNotOverwriteNewerOfflineSession(t *testing.T) {
	t.Parallel()
	r := NewRuntime(Config{State: filepath.Join(t.TempDir(), "state.json")})
	newer := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	older := newer.Add(-time.Hour)
	dir := t.TempDir()
	newRec, _ := json.Marshal(stored{Session: sid, Launcher: "wrapped", Cwd: dir, Title: "newer", UpdatedAt: newer})
	oldRec, _ := json.Marshal(stored{Session: sid, Launcher: "wrapped", Cwd: dir, Title: "older", UpdatedAt: older})
	if err := r.Adopt(sid, newRec); err != nil {
		t.Fatal(err)
	}
	if err := r.Adopt(sid, oldRec); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	got := r.sessions[sid].row.Title
	r.mu.Unlock()
	if got != "newer" {
		t.Fatalf("single Adopt overwrote newer offline record: title=%q, want newer", got)
	}
}
