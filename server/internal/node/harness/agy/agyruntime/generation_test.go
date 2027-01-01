package agyruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestIdleSendAfterHandoverReopensAClosedPipeOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old := newFixture(t, nil)
		defer old.close()
		id, first := old.started(t, nil)
		old.turned(t, first, id)
		old.stored(t)
		next := old.beside(t)
		defer next.close()
		entries := []harness.OfflineTransfer{{SessionID: id}}
		if err := old.r.ReleaseOffline(entries, false); err != nil || entries[0].Error == nil || entries[0].Error.Code != harness.ErrBusy.Code ||
			stopped(first) || slices.Contains(old.r.OfflineSessions(), id) {
			t.Fatalf("offline release took a warm Antigravity server: %+v (%v)", entries, err)
		}
		record, err := old.r.Release(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := next.r.Adopt(id, record); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(next.r.OfflineSessions(), id) {
			t.Fatal("the adopted idle session has no native process yet")
		}
		if !stopped(first) {
			t.Fatal("old generation kept the host")
		}

		owner := next.call(t, "session.send", id, map[string]any{"text": "demo", "client_msg_id": "owner"})
		warm := next.agent(t)
		warm.open(t, acp.MethodSessionResume)
		frame := warm.expect(t, acp.MethodSessionPrompt)
		warm.reply(t, frame.ID, map[string]any{"stopReason": "end_turn"})
		if err := owner.wait(t); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		// Keep stdout open so the connection still looks alive at attachment.
		if err := warm.clientW.Close(); err != nil {
			t.Fatal(err)
		}
		routine := next.call(t, "session.send", id, map[string]any{
			"text": "demo routine", "client_msg_id": "routine", "supervision_delivery": true, "wait_for_idle": true,
		})
		synctest.Wait()
		select {
		case err := <-routine.done:
			t.Fatalf("routine failed before opening its replacement: %v", err)
		default:
		}
		fresh := next.agent(t)
		opened := fresh.open(t, acp.MethodSessionResume)
		if p := decode[acp.SessionRequest](t, opened.Params); p.SessionID != fixtureConversation {
			t.Fatalf("replacement resumed %q", p.SessionID)
		}
		frame = fresh.expect(t, acp.MethodSessionPrompt)
		if p := decode[acp.PromptRequest](t, frame.Params); len(p.Prompt) != 1 || p.Prompt[0].Text != "demo routine" {
			t.Fatalf("wrong routine prompt: %s", frame.Params)
		}
		fresh.reply(t, frame.ID, map[string]any{"stopReason": "end_turn"})
		if err := routine.wait(t); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !stopped(warm) || next.session(id).Status != proto.StatusIdle {
			t.Fatal("replacement did not finish the turn or retire the broken host")
		}

		// An EOF after the pipe accepted a prompt cannot authorize replay.
		uncertain := next.call(t, "session.send", id, map[string]any{"text": "demo uncertain", "client_msg_id": "uncertain"})
		fresh.expect(t, acp.MethodSessionPrompt)
		_ = fresh.Stop()
		var wire *rpc.Error
		if err := uncertain.wait(t); !errors.As(err, &wire) || wire.Code != assistantwire.CodeDeliveryUnknown {
			t.Fatalf("sent prompt lost its uncertain delivery outcome: %v", err)
		}
		synctest.Wait()
		select {
		case <-next.agents:
			t.Fatal("a prompt with unknown delivery was replayed")
		default:
		}
	})
}

func TestRetiredPreparedMainClosesAndReleasesDrainingRunner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old := newFixture(t, nil)
		defer old.close()
		id, agent := old.started(t, map[string]any{"is_main": true})
		if s := old.session(id); s.Status != proto.StatusIdle || s.StartPhase() != "" {
			t.Errorf("an empty prepared Main has status %q and phase %q", s.Status, s.StartPhase())
		}
		old.stored(t)
		prompt := old.prompted(t, agent, id, "demo history", "initial", 0)
		if _, err := runtimeCall(t, old.r, "session.close", id, map[string]any{"only_idle": true}); err == nil || stopped(agent) {
			t.Fatalf("close took an active Main: %v", err)
		}
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn"})
		synctest.Wait()
		// Replay a persisted phase left on idle rows by the previous generation.
		old.r.mu.Lock()
		stale := old.r.sessions[id]
		stale.SetStartPhase(proto.StartSigningIn)
		stale.SetTurnPhase(proto.TurnPhaseStarting, "")
		old.r.sessions[id] = stale
		old.r.mu.Unlock()

		next := old.beside(t)
		defer next.close()
		close := old.call(t, "session.close", id, map[string]any{"only_idle": true})
		synctest.Wait()
		select {
		case err := <-close.done:
			t.Fatalf("idle retirement never reached ACP: %v", err)
		default:
		}
		frame := agent.expect(t, acp.MethodSessionClose)
		agent.reply(t, frame.ID, map[string]any{})
		if err := close.wait(t); err != nil {
			t.Fatal(err)
		}
		if s := old.session(id); !stopped(agent) || s.Status != proto.StatusOffline || s.Archived ||
			s.StartPhase() != "" || s.Conversation != fixtureConversation {
			t.Fatalf("retirement lost the conversation or kept the host: %+v", s)
		}
		record, err := old.r.Release(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := next.r.Adopt(id, record); err != nil {
			t.Fatal(err)
		}
		if held, draining := old.r.Held(); held != 0 || !draining {
			t.Fatalf("retired Main still pins the old generation (held=%d)", held)
		}
		if s := next.session(id); s.Conversation != fixtureConversation || s.Archived || s.StartPhase() != "" {
			t.Fatalf("history identity changed during drain: %+v", s)
		}
	})
}

// A session moves to the next generation once nothing of it runs: the draining runner writes no State (the current
// generation's rows stand) and releases each session with its row once it is quiet, an idle one at once; the next
// generation adopts the row and keeps it.
func TestGenerationHandoverMovesAQuietSession(t *testing.T) {
	state := filepath.Join(t.TempDir(), "sessions.json")
	old := newTestRuntime(t, RuntimeConfig{State: state})
	working := &turn{}
	old.mu.Lock()
	for _, id := range []string{"agy-working", "agy-idle"} {
		old.sessions[id] = row{sessionRow: sessionRow{SessionID: id, Title: "Kept " + id}, nativeRow: nativeRow{Conversation: "conv-" + id}}
	}
	old.turns["agy-working"] = []*turn{working}
	if err := old.saveInventoryLocked(); err != nil {
		t.Fatal(err)
	}
	old.mu.Unlock()
	if err := old.syncState(); err != nil {
		t.Fatal(err)
	}
	kept, _ := os.ReadFile(state)

	old.Drain(true)
	if held, draining := old.Held(); held != 2 || !draining {
		t.Fatalf("draining: held %d (draining %v)", held, draining)
	}
	if _, err := old.Release("agy-idle"); err != nil {
		t.Fatalf("an idle session was not released: %v", err)
	}
	if _, err := old.Release("agy-working"); !errors.Is(err, harness.ErrBusy) {
		t.Fatalf("a working session was released: %v", err)
	}
	old.mu.Lock()
	delete(old.turns, "agy-working") // its turn ended
	old.watermarks["agy-working"] = 7
	old.mu.Unlock()
	record, err := old.Release("agy-working")
	if err != nil {
		t.Fatal(err)
	}
	if held, _ := old.Held(); held != 0 {
		t.Fatalf("held %d after the release", held)
	}
	if now, _ := os.ReadFile(state); !bytes.Equal(now, kept) {
		t.Fatalf("a draining runner wrote State:\n%s", now)
	}

	nextState := filepath.Join(t.TempDir(), "next.json")
	next := newTestRuntime(t, RuntimeConfig{State: nextState})
	if err := next.Adopt("agy-working", record); err != nil {
		t.Fatal(err)
	}
	adopted, err := next.readInventory()
	if s, ok := adopted["agy-working"]; err != nil || !ok || s.Title != "Kept agy-working" || s.Conversation != "conv-agy-working" ||
		s.Watermark == nil || *s.Watermark != 7 {
		t.Fatalf("adopted inventory %+v (%v)", adopted, err)
	}
	if err := next.Adopt("agy-other", record); err == nil {
		t.Fatal("a row was adopted under another session's id")
	}
}

func TestExpiredTimerAndLateToolOutputDoNotPinHandover(t *testing.T) {
	t.Parallel()
	old := newTestRuntime(t, RuntimeConfig{State: filepath.Join(t.TempDir(), "old.json")})
	const id = "agy-session"
	now := time.Unix(100, 0)
	old.mu.Lock()
	s := row{sessionRow: sessionRow{SessionID: id, Status: proto.StatusIdle}}
	work := old.liveLocked(id)
	work.tool(acp.SessionUpdate{ToolCallID: "timer", Name: "schedule", Status: acp.ToolInProgress,
		RawInput: json.RawMessage(`{"DurationSeconds":60}`)}, now, nil)
	work.calls["late-output"] = &liveCall{status: acp.ToolCompleted}
	work.calls["finished-prompt"] = &liveCall{name: "read_file", status: acp.ToolInProgress}
	work.settle(now, false)
	old.applyWorkLocked(&s, work)
	old.sessions[id] = s
	old.mu.Unlock()
	old.Drain(true)
	if _, err := old.Release(id); !errors.Is(err, harness.ErrBusy) {
		t.Fatalf("released a scheduled timer: %v", err)
	}
	old.expireTimers(now.Add(time.Minute))

	record, err := old.Release(id)
	if err != nil {
		t.Fatalf("expired timer or late output held the runner: %v", err)
	}
	next := newTestRuntime(t, RuntimeConfig{State: filepath.Join(t.TempDir(), "next.json")})
	if err := next.Adopt(id, record); err != nil {
		t.Fatalf("adopted record: %v", err)
	}
	if held, draining := old.Held(); held != 0 || !draining {
		t.Fatalf("drained runner holds %d sessions", held)
	}
}

func TestGenerationRepairsOnlyQuietOrphanedCursors(t *testing.T) {
	t.Parallel()
	id := "agy-main"
	s := row{sessionRow: sessionRow{SessionID: id, Status: proto.StatusWorking},
		nativeRow: nativeRow{Main: true, Conversation: fixtureConversation, ActiveTurn: &turnCursor{ClientMessage: "gone"}, PendingInputs: []*turnCursor{{ClientMessage: "also-gone"}}}}
	s.SetTurnPhase(proto.TurnPhaseResponding, "")
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	check := func(s row) {
		t.Helper()
		if s.ActiveTurn != nil || len(s.PendingInputs) != 0 || s.Status != proto.StatusIdle || s.Facets != nil && s.Facets.TurnPhase != "" || s.Conversation != fixtureConversation {
			t.Errorf("handover kept stale state: status=%s active=%+v pending=%d", s.Status, s.ActiveTurn, len(s.PendingInputs))
		}
	}
	r := newTestRuntime(t, RuntimeConfig{State: filepath.Join(t.TempDir(), "inventory")})
	if err := r.Adopt(id, raw); err != nil {
		t.Fatal(err)
	}
	check(decodeInventoryRow(t, r, id))
	r.sessions[id] = s
	r.pending[id] = &turnRPC{cursor: s.ActiveTurn}
	if _, err := r.Release(id); !errors.Is(err, harness.ErrBusy) || r.sessions[id].ActiveTurn != s.ActiveTurn {
		t.Fatal("lost a prompt between acceptance and registration")
	}
	delete(r.pending, id)
	r.cards["open"] = &pendingInteraction{card: proto.Interaction{SessionID: id}}
	if _, err := r.Release(id); !errors.Is(err, harness.ErrBusy) || r.sessions[id].ActiveTurn != s.ActiveTurn {
		t.Fatal("released a session with a pending question")
	}
	delete(r.cards, "open")
	record, err := r.Release(id)
	if err != nil {
		t.Fatal(err)
	}
	check(decode[row](t, record))
}

func TestDrainingInventoryDoesNotReclaimTransferredSessions(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		data, cwd := t.TempDir(), t.TempDir()
		writeInventoryCache(t, data, map[string]diskMetadata{fixtureCascade: fixtureMetadata(cwd, time.Now())})
		writeInventoryTranscript(t, data, fixtureCascade, ownerInput)
		var known []KnownSession
		calls := 0
		r := newTestRuntime(t, RuntimeConfig{Data: data, State: filepath.Join(data, "inventory"), Known: func() []KnownSession { calls++; return known }})
		r.peer = nil // exercise the inventory without an attached transport
		for i := range 239 {
			id := fmt.Sprintf("12345678-1111-2222-3333-%012d", i)
			writeInventoryFile(t, filepath.Join(data, "conversations", id+".pb"), "x")
			known = append(known, KnownSession{Session: proto.Session{SessionID: "agy-" + id, Cwd: cwd}, Conversation: id})
		}
		if _, err := r.refreshInventory(t.Context()); err != nil || len(r.sessions) != 240 {
			t.Fatalf("loaded %d: %v", len(r.sessions), err)
		}
		r.Drain(true)
		for id := range r.sessions {
			if _, err := r.Release(id); err != nil {
				t.Fatal(err)
			}
		}
		for range 10 {
			r.refreshAndPublish(t.Context())
		}
		t.Logf("remaining=%d inventory scans after drain=%d", len(r.sessions), calls-1)
		if held, draining := r.Held(); held != 0 || !draining || calls != 1 {
			t.Fatalf("reclaimed %d rows in %d scans", held, calls-1)
		}
		r.Drain(false)
		r.refreshAndPublish(t.Context())
		if held, draining := r.Held(); held != 240 || draining {
			t.Fatalf("rollback inventory = %d, draining %t", held, draining)
		}
	})
}

func TestQuietMainRecoversWithoutReapingItsServer(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := idleFixture(t)
		defer f.close()
		id, agent := f.started(t, map[string]any{"is_main": true})
		f.turned(t, agent, id)
		f.r.mu.Lock()
		s := f.r.sessions[id]
		s.ActiveTurn, s.Status = &turnCursor{}, proto.StatusWorking
		s.SetTurnPhase(proto.TurnPhaseResponding, "")
		f.r.sessions[id] = s
		f.r.mu.Unlock()
		if _, err := f.r.Release(id); !errors.Is(err, harness.ErrBusy) {
			t.Fatal("released a server that just streamed output")
		}
		idleFor(30 * time.Second)
		if s := f.session(id); s.Status != proto.StatusIdle || s.hasInput() || s.Facets.TurnPhase != "" || stopped(agent) {
			t.Fatalf("after the inventory tick: status=%q active=%+v stopped=%v", s.Status, s.ActiveTurn, stopped(agent))
		}
	})
}

func TestCompletionSkipsOrphansButPreservesTheAdmittingInput(t *testing.T) {
	t.Parallel()
	r := newTestRuntime(t, RuntimeConfig{State: filepath.Join(t.TempDir(), "inventory")})
	id := "agy-test"
	first, next := &turnCursor{ClientMessage: "first"}, &turnCursor{ClientMessage: "next"}
	r.sessions[id] = row{sessionRow: sessionRow{SessionID: id, Status: proto.StatusWorking},
		nativeRow: nativeRow{ActiveTurn: first, PendingInputs: []*turnCursor{{ClientMessage: "gone"}, next}}}
	r.pending[id] = &turnRPC{cursor: next}
	firstTurn := newTurn(&native{id: id}, first)
	r.turns[id] = []*turn{firstTurn}
	r.finishTurn(id, firstTurn, acp.PromptResponse{}, nil)
	if s := r.sessions[id]; s.ActiveTurn != next || len(s.PendingInputs) != 0 || s.Status != proto.StatusWorking {
		t.Fatalf("admission: active=%+v pending=%d status=%q", s.ActiveTurn, len(s.PendingInputs), s.Status)
	}
}

func TestInventoryInFlightCannotUndoRelease(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	writeInventoryCache(t, data, map[string]diskMetadata{})
	id := "agy-" + fixtureCascade
	writeInventoryFile(t, filepath.Join(data, "conversations", fixtureCascade+".pb"), "x")
	entered, proceed := make(chan struct{}), make(chan struct{})
	r := newTestRuntime(t, RuntimeConfig{Data: data, State: filepath.Join(data, "inventory"), Known: func() []KnownSession {
		close(entered)
		<-proceed
		return []KnownSession{{Session: proto.Session{SessionID: id, Cwd: data}, Conversation: fixtureCascade}}
	}})
	r.sessions[id] = row{sessionRow: sessionRow{SessionID: id}, nativeRow: nativeRow{Conversation: fixtureCascade}}
	done := make(chan struct{})
	go func() { defer close(done); r.refreshAndPublish(t.Context()) }()
	<-entered
	r.Drain(true)
	raw, err := r.Release(id)
	if err != nil {
		t.Fatal(err)
	}
	r.Drain(false)
	close(proceed)
	<-done
	if held, _ := r.Held(); held != 0 {
		t.Fatal("a pre-drain read reinstalled a released row")
	}
	r.Drain(true)
	if err := r.Adopt(id, raw); err != nil {
		t.Fatal(err)
	}
	r.liveLocked(id).calls["tool"] = &liveCall{}
	if _, err := r.Release(id); !errors.Is(err, harness.ErrBusy) {
		t.Fatal("released an active tool")
	}
	delete(r.live, id)
	r.cards["answer"] = &pendingInteraction{card: proto.Interaction{SessionID: id}}
	if _, err := r.Release(id); !errors.Is(err, harness.ErrBusy) {
		t.Fatal("released an unanswered interaction")
	}
	delete(r.cards, "answer")
	r.pending[id] = &turnRPC{}
	if _, err := r.Release(id); !errors.Is(err, harness.ErrBusy) {
		t.Fatal("released a pending input")
	}
	delete(r.pending, id)
	if _, err := r.Release(id); err != nil {
		t.Fatal(err)
	}
}

// A conversation's subagents, and rows the host was never told of, do not keep a drained runner: the host can release
// neither, so it stayed for good.
func TestADrainedRunnerHoldsOnlyWhatTheHostCanRelease(t *testing.T) {
	r := newTestRuntime(t, RuntimeConfig{State: filepath.Join(t.TempDir(), "sessions.json")})
	r.mu.Lock()
	r.inventoryReady = false
	r.sessions["agy-main"] = row{sessionRow: sessionRow{SessionID: "agy-main", StartedByPersona: true}, nativeRow: nativeRow{Conversation: "conv"}}
	r.sessions["agy-child"] = row{sessionRow: sessionRow{SessionID: "agy-child", IsSubagent: true, ParentSessionID: "agy-main", RootSessionID: "agy-main"}}
	r.sessions["agy-unseen"] = row{sessionRow: sessionRow{SessionID: "agy-unseen"}, nativeRow: nativeRow{Conversation: "other"}}
	r.mu.Unlock()
	r.Drain(true)
	if held, _ := r.Held(); held != 1 {
		t.Fatalf("held %d, want the one conversation", held)
	}
	if _, err := r.Release("agy-main"); err != nil {
		t.Fatal(err)
	}
	if held, _ := r.Held(); held != 0 {
		t.Fatalf("held %d with nothing left to release", held)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, left := r.sessions["agy-child"]; left {
		t.Fatal("the subagent stayed behind its conversation")
	}
}

// listed is session id as f's runner last told the host.
func (f *fixture) listed(t *testing.T, id string) proto.Session {
	t.Helper()
	lists := f.host.of("runtime.sessions")
	var last struct {
		Sessions []proto.Session `json:"sessions"`
	}
	if len(lists) == 0 || json.Unmarshal(lists[len(lists)-1], &last) != nil {
		t.Fatalf("%d lists told", len(lists))
	}
	for _, s := range last.Sessions {
		if s.SessionID == id {
			return s
		}
	}
	t.Fatalf("%s is not listed", id)
	return proto.Session{}
}

// beside is a runner of the next build that starts while f's, on the same State, still runs.
func (f *fixture) beside(t *testing.T) *fixture {
	t.Helper()
	if err := f.r.syncState(); err != nil {
		t.Fatal(err)
	}
	next := f.after(t, "new-build", func() bool { return f.r.ctx.Err() == nil })
	f.r.Drain(true)
	return next
}

// after is a runner of a generation that starts on f's State.
func (f *fixture) after(t *testing.T, generation string, elder func() bool) *fixture {
	t.Helper()
	next := newFixture(t, func(cfg *RuntimeConfig) {
		cfg.State, cfg.Data, cfg.Home, cfg.Generation, cfg.Elder = f.r.cfg.State, f.r.cfg.Data, f.r.cfg.Home, generation, elder
	})
	next.data, next.cwd = f.data, f.cwd
	return next
}

// A build that is installed while a turn runs starts its runner beside the one that runs it. The new runner knows the
// session from the State they share, and lists it as the other drivers do: offline and no turn lost, so the host goes on
// asking the older runner, which has the turn. At the turn's end the session moves, and its next message runs here.
func TestARunnerBesideAnOlderOneLeavesItItsSessions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old := newFixture(t, nil)
		id, agent := old.started(t, nil)
		old.stored(t)
		prompt := old.prompted(t, agent, id, "a long job", "m1", 0)
		next := old.beside(t)
		if s := next.listed(t, id); s.Status != proto.StatusOffline || s.TurnError != "" || s.TurnErrorCode != "" {
			t.Fatalf("beside the runner at work on it: %s, error %q %q; want offline and no error", s.Status, s.TurnErrorCode, s.TurnError)
		}
		if s := old.listed(t, id); s.Status != proto.StatusWorking {
			t.Fatalf("the runner at work on it lists it %s", s.Status)
		}

		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		record, err := old.r.Release(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := next.r.Adopt(id, record); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := next.listed(t, id); s.Status != proto.StatusIdle || s.TurnError != "" {
			t.Fatalf("moved: %s, error %q; want idle", s.Status, s.TurnError)
		}
		send := next.call(t, "session.send", id, map[string]any{"text": "and one more thing", "client_msg_id": "m2"})
		server := next.agent(t)
		server.open(t, acp.MethodSessionResume)
		server.expect(t, acp.MethodSessionPrompt)
		next.writeStep(t, 1, "USER_INPUT")
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := next.listed(t, id); s.Status != proto.StatusWorking || !stopped(agent) {
			t.Fatalf("its next message: %s here, the older runner's server stopped %v", s.Status, stopped(agent))
		}
		old.close()
		next.close()
	})
}

// Two older runners can both keep a session: the one that works on it, and one from before that never got rid of its own
// copy. The host hands over what each has, in any order. The copy is history: what the working runner had stands, and
// until that one hands the session over it is not this runner's.
func TestAnOlderCopyOfASessionNeverReplacesANewerRecord(t *testing.T) {
	for _, first := range []string{"the copy", "the record"} {
		t.Run(first+" comes first", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				old := newFixture(t, nil)
				id, agent := old.started(t, nil)
				copied := old.session(id)
				copied.Model, copied.Title, copied.PermissionMode = "example-from-before", "From before", proto.ModePlan
				copied.TurnErrorCode, copied.PendingInputs = "example_error", []*turnCursor{{ClientMessage: "answered long ago"}}
				time.Sleep(time.Minute)
				prompt := old.prompted(t, agent, id, "a long job", "m1", 0)
				old.stored(t)
				next := old.beside(t)
				stale, err := json.Marshal(copied)
				if err != nil {
					t.Fatal(err)
				}
				offer := func() {
					t.Helper()
					if err := next.r.Adopt(id, stale); err != nil {
						t.Fatalf("the runner that offers the copy cannot get rid of it: %v", err)
					}
				}
				if first == "the copy" {
					offer()
					synctest.Wait()
					if s := next.listed(t, id); s.Status != proto.StatusOffline || s.Title == copied.Title {
						t.Fatalf("while the older runner works on it: %s %q; want it offline as State has it", s.Status, s.Title)
					}
				}
				agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
				synctest.Wait()
				record, err := old.r.Release(id)
				if err == nil {
					err = next.r.Adopt(id, record)
				}
				if err != nil {
					t.Fatal(err)
				}
				if first == "the record" {
					offer()
				}
				now := decode[row](t, record)
				if s := next.session(id); s.Status != proto.StatusIdle || s.Model != now.Model || s.Title != now.Title ||
					s.PermissionMode != now.PermissionMode || s.TurnErrorCode != "" || s.hasInput() {
					t.Fatalf("after both: %s, model %q, title %q, mode %q, error %q, input %v; want what the working runner had",
						s.Status, s.Model, s.Title, s.PermissionMode, s.TurnErrorCode, s.hasInput())
				}
				old.close()
				next.close()
			})
		})
	}
}

// A runner that is replaced in its turn hands on what it served, and not what it only listed for a runner before it: that
// one hands it over itself, to the runner that is current then. If the newer runner fails and this one goes on, it lists
// them again, as the older runner's.
func TestADrainingRunnerHandsOnOnlyWhatItServes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old := newFixture(t, nil)
		id, agent := old.started(t, nil)
		old.stored(t)
		prompt := old.prompted(t, agent, id, "a long job", "m1", 0)
		next := old.beside(t)
		next.r.Drain(true)
		if held, _ := next.r.Held(); held != 0 {
			t.Errorf("a runner that served nothing holds %d sessions back", held)
		}
		if _, err := next.r.Release(id); err == nil {
			t.Error("it handed on a session that the older runner has a turn in")
		}
		next.r.Drain(false)
		synctest.Wait()
		if s := next.listed(t, id); s.Status != proto.StatusOffline || s.TurnError != "" {
			t.Errorf("current again: %s, error %q; want it offline, the older runner's", s.Status, s.TurnError)
		}
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		record, err := old.r.Release(id)
		if err == nil {
			err = next.r.Adopt(id, record)
		}
		synctest.Wait()
		if s := next.listed(t, id); err != nil || s.Status != proto.StatusIdle {
			t.Errorf("handed over: %s, %v", s.Status, err)
		}
		next.r.Drain(true)
		if held, _ := next.r.Held(); held != 1 {
			t.Errorf("it holds %d sessions, want the one that is its own now", held)
		}
		old.close()
		next.close()
	})
}

// A runner that is killed in the middle of a turn and started again has lost that turn, whether or not an older runner is
// still there: the row it wrote is its own, and is told as lost at once. The older runner's sessions stay that one's.
func TestARunnerStartedAgainBesideAnOlderOneTellsItsOwnLostTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old := newFixture(t, nil)
		mine, agent := old.started(t, nil)
		old.stored(t)
		prompt := old.prompted(t, agent, mine, "a job", "m1", 0)
		theirs := "agy-22222222-2222-4333-8444-555555555555"
		old.r.mu.Lock()
		s := old.r.sessions[mine]
		s.SessionID, s.Conversation = theirs, "22222222-2222-4333-8444-555555555555"
		err := old.r.persistLocked(s) // the older runner has a turn in another session, too
		old.r.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		next := old.beside(t)
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		record, err := old.r.Release(mine)
		if err == nil {
			err = next.r.Adopt(mine, record)
		}
		if err != nil {
			t.Fatal(err)
		}
		send := next.call(t, "session.send", mine, map[string]any{"text": "and one more thing", "client_msg_id": "m2"})
		server := next.agent(t)
		server.open(t, acp.MethodSessionResume)
		server.expect(t, acp.MethodSessionPrompt)
		next.writeStep(t, 1, "USER_INPUT")
		if err := errors.Join(send.wait(t), next.r.syncState()); err != nil {
			t.Fatal(err)
		}
		killed, err := os.ReadFile(next.r.cfg.State) // what a runner that is killed leaves behind
		next.close()
		if err = errors.Join(err, os.WriteFile(next.r.cfg.State, killed, 0o600)); err != nil {
			t.Fatal(err)
		}
		again := next.after(t, "new-build", func() bool { return true })
		if s := again.listed(t, mine); s.Status != proto.StatusIdle || s.TurnErrorCode != turnUnobserved {
			t.Errorf("its own turn died with it: %s, error %q; want idle with %q", s.Status, s.TurnErrorCode, turnUnobserved)
		}
		if s := again.listed(t, theirs); s.Status != proto.StatusOffline || s.TurnErrorCode != "" {
			t.Errorf("the older runner's: %s, error %q; want offline and no error", s.Status, s.TurnErrorCode)
		}
		old.close()
		again.close()
	})
}

// An older runner can hand a session over and end before the record arrives, and the new one takes its turn for lost
// meanwhile. The record says how it ended, so it stands.
func TestARecordOnItsWayWhenItsRunnerEndedStillStands(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old := newFixture(t, nil)
		id, agent := old.started(t, nil)
		old.stored(t)
		prompt := old.prompted(t, agent, id, "a long job", "m1", 0)
		next := old.beside(t)
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		record, err := old.r.Release(id)
		if err != nil {
			t.Fatal(err)
		}
		old.close()
		time.Sleep(31 * time.Second)
		synctest.Wait()
		if s := next.listed(t, id); s.TurnErrorCode != turnUnobserved {
			t.Fatalf("no older runner is left: error %q, want %q", s.TurnErrorCode, turnUnobserved)
		}
		if err := next.r.Adopt(id, record); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := next.listed(t, id); s.Status != proto.StatusIdle || s.TurnErrorCode != "" {
			t.Fatalf("with its record: %s, error %q; want idle and none", s.Status, s.TurnErrorCode)
		}
		next.close()
	})
}

// An older runner that ends without handing a session over leaves it to be opened here, by its next message.
func TestASessionItsOlderRunnerNeverHandedOverStartsHere(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old := newFixture(t, nil)
		id, agent := old.started(t, nil)
		old.stored(t)
		old.prompted(t, agent, id, "a long job", "m1", 0)
		next := old.beside(t)
		old.close()
		send := next.call(t, "session.send", id, map[string]any{"text": "go on", "client_msg_id": "m2"})
		server := next.agent(t)
		server.open(t, acp.MethodSessionResume)
		server.expect(t, acp.MethodSessionPrompt)
		next.writeStep(t, 1, "USER_INPUT")
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := next.listed(t, id); s.Status != proto.StatusWorking {
			t.Fatalf("opened here: %s, want working", s.Status)
		}
		next.close()
	})
}

// A timer runs in the server that set it and ends with it. The row in the state file still names it when the older runner
// is gone: taken as it stands, the chat showed a loop that nobody runs, and the session could never leave this runner.
func TestATimerEndsWithTheServerThatSetIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old := newFixture(t, nil)
		id, _ := old.started(t, nil)
		old.r.mu.Lock()
		s := old.r.sessions[id]
		s.Loop = &proto.LoopInfo{Kind: "cron", Cron: "15,45 * * * *"}
		s.Facets = &proto.SessionFacets{Timers: []proto.TaskFacet{{ID: "patrol", Status: proto.TaskStatusScheduled}}}
		err := old.r.persistLocked(s)
		old.r.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		old.stored(t)
		next := old.beside(t)
		old.close()
		if s := next.session(id); s.Loop != nil || s.Facets == nil || len(s.Facets.Timers) != 0 {
			t.Fatalf("its server has ended: loop %+v, timers %+v; want none", s.Loop, s.Facets)
		}
		send := next.call(t, "session.send", id, map[string]any{"text": "go on", "client_msg_id": "m1"})
		server := next.agent(t)
		server.open(t, acp.MethodSessionResume)
		prompt := server.expect(t, acp.MethodSessionPrompt)
		next.writeStep(t, 1, "USER_INPUT")
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		server.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		if _, err := next.r.Release(id); err != nil {
			t.Fatalf("at rest it cannot leave this runner: %v", err)
		}
		next.close()
	})
}

// An older runner that dies in the middle of a turn takes the turn with it, and somebody has to say so: the session is
// told as failed, not as one that rests. So it is when the runner beside it ends too, before it could tell.
func TestATurnThatDiedWithItsOlderRunnerIsToldAsLost(t *testing.T) {
	lost := func(t *testing.T, s proto.Session) {
		t.Helper()
		if s.Status != proto.StatusIdle || s.TurnErrorCode != turnUnobserved || s.TurnErrorKind != proto.TurnErrorTransient {
			t.Fatalf("its turn died: %s, error %q; want idle with %q", s.Status, s.TurnErrorCode, turnUnobserved)
		}
	}
	for name, tell := range map[string]func(t *testing.T, old, next *fixture, id string){
		"the runner beside it goes on": func(t *testing.T, old, next *fixture, id string) {
			old.close()
			if s := next.listed(t, id); s.Status != proto.StatusOffline || s.Capabilities.StopCause != proto.StopUnknown {
				t.Fatalf("until it is settled: %s, stopped for %q; want offline, for no reason we know", s.Status, s.Capabilities.StopCause)
			}
			time.Sleep(31 * time.Second)
			synctest.Wait()
			lost(t, next.listed(t, id))
		},
		"both end": func(t *testing.T, old, next *fixture, id string) {
			next.r.mu.Lock() // as any change of another session here does: State is written with all of them
			err := next.r.saveInventoryLocked()
			next.r.mu.Unlock()
			if err = errors.Join(err, next.r.syncState()); err != nil {
				t.Fatal(err)
			}
			old.close()
			next.close()
			alone := next.after(t, "new-build", nil)
			lost(t, alone.listed(t, id))
			alone.close()
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				old := newFixture(t, nil)
				id, agent := old.started(t, nil)
				old.stored(t)
				old.prompted(t, agent, id, "a long job", "m1", 0)
				next := old.beside(t)
				time.Sleep(2 * time.Minute)
				synctest.Wait()
				if s := next.listed(t, id); s.Status != proto.StatusOffline || s.TurnError != "" {
					t.Fatalf("while the older runner works on it: %s, error %q", s.Status, s.TurnError)
				}
				tell(t, old, next, id)
				next.close()
			})
		})
	}
}

func TestGenerationRejectsStaleNativeWrites(t *testing.T) {
	t.Parallel()
	r := newTestRuntime(t, RuntimeConfig{State: filepath.Join(t.TempDir(), "state")})
	const id = "a1234567-1234-4234-8234-123456789abc"
	record := map[string]string{"session_id": id, "thread": "thread", "agy_conversation": "conversation", "title": "kept"}
	raw, _ := json.Marshal(map[string]any{"session_id": id, "epoch": 4, "record": record})
	if _, err := harness.GenerationCall(r, "runtime.adopt", raw); err != nil {
		t.Fatal(err)
	}
	_, err := r.request(t.Context(), "session.rename", json.RawMessage(`{"session_id":"agy-conversation","ownership_epoch":3,"title":"wrong"}`))
	var stale *rpc.Error
	if !errors.As(err, &stale) || stale.Code != "stale_epoch" {
		t.Fatalf("alias bypass: %v", err)
	}
	if _, err := r.request(t.Context(), assistantwire.DeviceSessionPrepareTools, json.RawMessage(`{"session_id":"agy-conversation","ownership_epoch":3}`)); !errors.As(err, &stale) || stale.Code != "stale_epoch" {
		t.Fatalf("tool alias bypass: %v", err)
	}
	for _, epoch := range []int{3, 4} {
		raw, _ = json.Marshal(map[string]any{"session_id": id, "resume_session_id": "unrelated", "ownership_epoch": epoch, "title": "edit"})
		_, err := r.request(t.Context(), "session.rename", raw)
		var refused *rpc.Error
		if epoch == 3 && (!errors.As(err, &refused) || refused.Code != "stale_epoch") || epoch == 4 && err != nil {
			t.Errorf("rename at %d: %v", epoch, err)
		}
	}
	if _, err := harness.GenerationCall(r, "runtime.release", json.RawMessage(`{"session_id":"`+id+`","epoch":3}`)); err == nil {
		t.Fatal("stale release succeeded")
	}
}

func TestAdoptDoesNotOverwriteNewerOfflineSession(t *testing.T) {
	t.Parallel()
	r := NewRuntime(RuntimeConfig{State: filepath.Join(t.TempDir(), "state.json")})
	const id = "agy-freshness"
	newer := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	older := newer.Add(-time.Hour)
	newRec, _ := json.Marshal(row{SessionID: id, Conversation: "c1", Title: "newer", UpdatedAt: newer})
	oldRec, _ := json.Marshal(row{SessionID: id, Conversation: "c1", Title: "older", UpdatedAt: older})
	if err := r.Adopt(id, newRec); err != nil {
		t.Fatal(err)
	}
	if err := r.Adopt(id, oldRec); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	got := r.sessions[id].Title
	r.mu.Unlock()
	if got != "newer" {
		t.Fatalf("single Adopt overwrote newer offline record: title=%q, want newer", got)
	}
}
