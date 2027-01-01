package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A session moves to the next generation at its turn's end: the draining runner refuses to let it go mid-turn and to
// start another, writes no State (the current generation's records stand), and releases it with its record once
// idle; the next generation adopts it and resumes the same thread on the next message.
func TestGenerationHandoverMovesASessionAtItsTurnsEnd(t *testing.T) {
	t.Parallel()
	const mainThread = "thread-main" // the thread appFixture.onThread speaks for
	state := filepath.Join(t.TempDir(), "companions", "codex.json")
	old := newStoreFixture(t, Config{Dialect: "codex", State: state, Profiles: []Profile{{Name: "codex"}}})
	started := old.call("session.start", map[string]any{"launcher": "codex", "cwd": "/work/workspace", "prompt": "Fix the rows"})
	app := old.spawned()
	id := envOf(app.launch, "PERSONA_SESSION_ID")
	app.app.answer(app.app.receive("thread/start"), map[string]any{"thread": map[string]any{"id": mainThread, "cwd": "/work/workspace"}})
	turn := app.app.receive("turn/start")
	app.app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "turn-1"}})
	app.app.answer(turn, map[string]any{"turn": map[string]string{"id": "turn-1"}})
	<-started
	old.listed(func(r listedRow) bool { return r.SessionID == id && r.Status == proto.StatusWorking })
	kept, _ := os.ReadFile(state)

	var drained struct{ Held int }
	if err := old.node.Call(old.ctx, "runtime.drain", map[string]any{"draining": true}, &drained); err != nil || drained.Held != 1 {
		t.Fatalf("drain: held %d, %v", drained.Held, err)
	}
	var coded *rpc.Error
	if err := old.node.Call(old.ctx, "runtime.prepare_release", map[string]any{"session_id": id, "epoch": 3}, nil); !errors.As(err, &coded) || coded.Code != "agent_busy" {
		t.Fatalf("a session was released mid-turn: %v", err)
	}
	if err := old.node.Call(old.ctx, "session.start", map[string]any{"launcher": "codex", "cwd": "/work/other"}, nil); !errors.As(err, &coded) || coded.Code != "draining" {
		t.Fatalf("a draining runner started a session: %v", err)
	}
	app.app.onThread("turn/completed", map[string]any{"turn": map[string]string{"id": "turn-1", "status": "completed"}})
	old.listed(func(r listedRow) bool { return r.SessionID == id && r.Status != proto.StatusWorking })
	var offline []harness.OfflineTransfer
	batch := harness.OfflineBatch{Entries: []harness.OfflineTransfer{{SessionID: id, Epoch: 3}}}
	if err := old.node.Call(old.ctx, "runtime.release_batch", batch, &offline); err != nil ||
		len(offline) != 1 || offline[0].Error == nil || offline[0].Error.Code != harness.ErrBusy.Code {
		t.Fatalf("offline release took a warm app-server: %+v, %v", offline, err)
	}
	var released struct {
		Epoch  int64           `json:"epoch"`
		Record json.RawMessage `json:"record"`
	}
	if err := old.node.Call(old.ctx, "runtime.prepare_release", map[string]any{"session_id": id, "epoch": 3}, &released); err != nil || released.Epoch != 3 {
		t.Fatalf("release: %+v, %v", released, err)
	}
	for _, method := range []string{"runtime.seal", "runtime.release"} {
		if err := old.node.Call(old.ctx, method, map[string]any{"session_id": id, "epoch": 3, "record": released.Record}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if now, _ := os.ReadFile(state); !bytes.Equal(now, kept) {
		t.Fatalf("a draining runner wrote State:\n%s\nwas\n%s", now, kept)
	}

	next := newStoreFixture(t, Config{Dialect: "codex", State: filepath.Join(t.TempDir(), "next.json"), Profiles: []Profile{{Name: "codex"}}})
	if err := next.node.Call(next.ctx, "runtime.adopt", map[string]any{"session_id": id, "epoch": 4, "record": released.Record}, nil); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	off := next.listed(func(r listedRow) bool {
		return r.SessionID == id && r.Status == proto.StatusOffline && r.CodexThread == mainThread
	})
	if off.Capabilities.StopCause != proto.StopIdle || off.TurnError != "" {
		t.Fatalf("adopted turn: cause %q, error %q", off.Capabilities.StopCause, off.TurnError)
	}
	go func() {
		_ = next.node.Call(next.ctx, "session.send", map[string]any{"session_id": id, "text": "Go on", "ownership_epoch": 4}, nil)
	}()
	resumed := next.spawned()
	if envOf(resumed.launch, "PERSONA_SESSION_ID") != id {
		t.Fatalf("resumed as %q", envOf(resumed.launch, "PERSONA_SESSION_ID"))
	}
	var params map[string]any
	_ = json.Unmarshal(resumed.app.receive("thread/resume").Params, &params)
	if params["threadId"] != mainThread {
		t.Fatalf("thread/resume = %v", params)
	}
}

func TestOfflineCommitLeavesARecordChangedAfterPreparation(t *testing.T) {
	r := NewRuntime(Config{})
	entries := []harness.OfflineTransfer{{SessionID: "offline", Record: json.RawMessage(`{"session_id":"offline","thread":"thread"}`)}}
	if err := r.AdoptOffline(entries); err != nil || entries[0].Error != nil {
		t.Fatalf("seed: %v %+v", err, entries[0].Error)
	}
	r.Drain(true)
	entries[0].Record = nil
	if err := r.ReleaseOffline(entries, false); err != nil || entries[0].Error != nil || len(entries[0].Record) == 0 {
		t.Fatalf("prepare: %v %+v", err, entries[0])
	}
	r.mu.Lock()
	r.sessions["offline"].row.Title = "Updated"
	r.mu.Unlock()
	if err := r.ReleaseOffline(entries, true); err != nil || entries[0].Error == nil || entries[0].Error.Code != harness.ErrBusy.Code {
		t.Fatalf("commit accepted a stale record: %v %+v", err, entries[0])
	}
	if held, _ := r.Held(); held != 1 {
		t.Fatalf("commit dropped the record edited while offline: held=%d", held)
	}
}

func TestOfflineAdoptionReplayKeepsASuccessorEdit(t *testing.T) {
	r := NewRuntime(Config{})
	entry := harness.OfflineTransfer{SessionID: "offline", Record: json.RawMessage(`{"session_id":"offline","thread":"thread"}`)}
	if err := r.AdoptOffline([]harness.OfflineTransfer{entry}); err != nil {
		t.Fatal(err)
	}
	baseline := []harness.OfflineTransfer{{SessionID: "offline"}}
	if err := r.ReleaseOffline(baseline, false); err != nil || baseline[0].Error != nil || len(baseline[0].Record) == 0 {
		t.Fatalf("snapshot: %v %+v", err, baseline[0])
	}
	digest := harness.OfflineRecordFingerprint(baseline[0].Record)
	entry.Before = &digest
	entry.Record = json.RawMessage(`{"session_id":"offline","thread":"thread","title":"From predecessor"}`)
	first := []harness.OfflineTransfer{entry}
	if err := r.AdoptOffline(first); err != nil || first[0].Error != nil || r.sessions["offline"].row.Title != "From predecessor" {
		t.Fatalf("adopt: %v %+v", err, first[0])
	}
	r.sessions["offline"].row.Title = "Edited on successor"
	replay := []harness.OfflineTransfer{entry}
	if err := r.AdoptOffline(replay); err != nil || replay[0].Error != nil || r.sessions["offline"].row.Title != "Edited on successor" {
		t.Fatalf("replay replaced the newer title: %v %+v", err, replay[0])
	}
}

// A delivery nobody knows the fate of holds its session while a turn it started could still show, not for good. It moves
// with the session, however old that is, and a repeat is still answered as unknown.
func TestAnUnknownDeliveryMovesWithAnOldSession(t *testing.T) {
	r := NewRuntime(Config{})
	s := r.newSession(Profile{}, "")
	s.row.SessionID, s.row.SourceThreadID, s.ready = "worker", "thread", true
	s.row.UpdatedAt = r.cfg.Clock.Now().Add(-2 * storedFor)
	r.sessions["worker"] = s
	s.process = &companion{primary: s, threads: map[string]*companionSession{"thread": s}}
	now := r.cfg.Clock.Now()
	s.deliveries["message-1"] = delivery{unknown: true, until: now.Add(time.Minute)}
	if !s.busy(now) || s.busy(now.Add(time.Minute)) {
		t.Fatal("an unknown delivery holds its session until its time is up")
	}
	s.process = nil
	record, err := r.Release("worker")
	if err != nil {
		t.Fatal(err)
	}
	next := NewRuntime(Config{})
	if err := next.Adopt("worker", record); err != nil {
		t.Fatalf("refused: %v", err)
	}
	if !next.sessions["worker"].deliveries["message-1"].unknown {
		t.Fatal("the next runner would send the message again")
	}
}

func TestReleaseReportsAppServerWorkBlockers(t *testing.T) {
	for _, tc := range []struct {
		blocker string
		work    func(*companionSession)
	}{
		{"turn", func(s *companionSession) { s.turn = "turn-demo" }},
		{"command", func(s *companionSession) { s.processIDs["demo"] = "command-demo" }},
		{"child_question_or_approval", func(s *companionSession) {
			s.process.threads["child"] = &companionSession{cards: map[string]activeCard{"demo": {}}}
		}},
	} {
		t.Run(tc.blocker, func(t *testing.T) {
			var diagnostic string
			r := NewRuntime(Config{Clock: clockFixture{}, Logf: func(format string, args ...any) {
				diagnostic = fmt.Sprintf(format, args...)
			}})
			s := r.newSession(Profile{}, "")
			s.row.SessionID = "demo"
			r.sessions["demo"] = s
			s.process = &companion{threads: map[string]*companionSession{"demo": s}}
			tc.work(s)
			if _, err := r.Release("demo"); !errors.Is(err, harness.ErrBusy) {
				t.Fatalf("release = %v, want agent_busy", err)
			}
			if want := `codex: handoff session_id="demo" blocker=` + tc.blocker; diagnostic != want {
				t.Fatalf("handoff diagnostic = %q, want %q", diagnostic, want)
			}
		})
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
	_, err := r.request(t.Context(), "session.resume", json.RawMessage(`{"resume_session_id":"thread","ownership_epoch":3}`))
	var stale *rpc.Error
	if !errors.As(err, &stale) || stale.Code != "stale_epoch" {
		t.Fatalf("thread bypass: %v", err)
	}
	for _, epoch := range []int{3, 4} {
		raw, _ = json.Marshal(map[string]any{"session_id": id, "resume_session_id": "unrelated", "ownership_epoch": epoch})
		_, err := r.request(t.Context(), "session.close", raw)
		var refused *rpc.Error
		if epoch == 3 && (!errors.As(err, &refused) || refused.Code != "stale_epoch") || epoch == 4 && err != nil {
			t.Errorf("close at %d: %v", epoch, err)
		}
	}
	if _, err := harness.GenerationCall(r, "runtime.release", json.RawMessage(`{"session_id":"`+id+`","epoch":3}`)); err == nil {
		t.Fatal("stale release succeeded")
	}
}

func TestAdoptDoesNotOverwriteNewerOfflineSession(t *testing.T) {
	t.Parallel()
	r := NewRuntime(Config{State: filepath.Join(t.TempDir(), "state.json")})
	newer := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	older := newer.Add(-time.Hour)
	newRec, _ := json.Marshal(stored{Session: "dup", Thread: "t-new", Title: "newer", UpdatedAt: newer})
	oldRec, _ := json.Marshal(stored{Session: "dup", Thread: "t-old", Title: "older", UpdatedAt: older})
	if err := r.Adopt("dup", newRec); err != nil {
		t.Fatal(err)
	}
	if err := r.Adopt("dup", oldRec); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	got := r.sessions["dup"].row.Title
	r.mu.Unlock()
	if got != "newer" {
		t.Fatalf("single Adopt overwrote newer offline record: title=%q, want newer", got)
	}
}
