package agyruntime

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const fixtureIdleTTL = 20 * time.Minute

func idleFixture(t *testing.T) *fixture {
	t.Helper()
	return newFixture(t, func(cfg *RuntimeConfig) { cfg.IdleTTL = fixtureIdleTTL })
}

// stored has the CLI keep the conversation on disk, as it does once a turn has run: a new server can resume it.
func (f *fixture) stored(t *testing.T) {
	t.Helper()
	path := filepath.Join(f.data, "conversations", fixtureConversation+".db")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("conversation"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// turned runs one whole turn on the session, which leaves it idle with its start finished.
func (f *fixture) turned(t *testing.T, agent *fakeAgent, id string) {
	t.Helper()
	prompt := f.prompted(t, agent, id, "hello", "", 0)
	agent.chunk(t, acp.UpdateAgentChunk, "Hi")
	agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
	synctest.Wait()
	if s := f.session(id); s.Status != proto.StatusIdle || s.StartPhase() != "" {
		t.Fatalf("after a turn: %+v", s)
	}
}

func (f *fixture) server(id string) *native {
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	return f.r.natives[id]
}

func stopped(a *fakeAgent) bool {
	select {
	case <-a.done:
		return true
	default:
		return false
	}
}

// idleFor lets d pass on the bubble's clock, the controller's own timer reaping as it would.
func idleFor(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

// The server of a session left idle for the TTL is stopped by the controller's own timer and nothing else of the
// session changes: its row, its last activity and its conversation stay. The next message starts a server that
// resumes the same conversation and runs the turn on it.
func TestAnIdleServerIsStoppedAndTheNextMessageResumesItsConversation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := idleFixture(t)
		id, agent := f.started(t, nil)
		f.turned(t, agent, id)
		f.stored(t)
		before := f.session(id)

		idleFor(fixtureIdleTTL - time.Minute)
		if stopped(agent) || f.server(id) == nil {
			t.Fatal("the server was stopped before the session was idle for the TTL")
		}
		idleFor(2 * time.Minute)
		if !stopped(agent) || f.server(id) != nil {
			t.Fatal("the server of an idle session was kept past the TTL")
		}
		after := f.session(id)
		if !after.UpdatedAt.Equal(before.UpdatedAt) || after.Status != proto.StatusIdle || after.Conversation != fixtureConversation ||
			after.Archived || after.TurnErrorCode != "" {
			t.Fatalf("stopping the idle server changed the session: %+v, was %+v", after, before)
		}

		send := f.call(t, "session.send", id, map[string]any{"text": "and again", "client_msg_id": "message-2"})
		resumed := f.agent(t)
		opened := resumed.open(t, acp.MethodSessionResume)
		if p := decode[acp.SessionRequest](t, opened.Params); p.SessionID != fixtureConversation {
			t.Fatalf("the new server opened %q, not the session's conversation", p.SessionID)
		}
		next := resumed.expect(t, acp.MethodSessionPrompt)
		f.writeStep(t, 2, "USER_INPUT")
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		if p := decode[acp.PromptRequest](t, next.Params); p.SessionID != fixtureConversation || p.Prompt[0].Text != "and again" {
			t.Fatalf("prompt after the resume = %s", next.Params)
		}
		resumed.reply(t, next.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		if s := f.session(id); s.Status != proto.StatusIdle || s.TurnErrorCode != "" || f.server(id) == nil {
			t.Fatalf("the resumed turn = %+v", s)
		}
		f.close()
	})
}

// A running turn, and then background work the turn left running, keep the server however long they last; the
// server is stopped only once the session has been idle for the TTL after its work ended.
func TestRunningTurnsAndBackgroundWorkKeepTheServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := idleFixture(t)
		id, agent := f.started(t, nil)
		f.stored(t)
		prompt := f.prompted(t, agent, id, "serve", "", 0)
		idleFor(3 * fixtureIdleTTL)
		if stopped(agent) || f.server(id) == nil || f.session(id).Status != proto.StatusWorking {
			t.Fatal("a running turn lost its server")
		}
		agent.update(t, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-serve", "name": "run_command", "kind": "execute",
			"status": "in_progress", "rawInput": map[string]any{"CommandLine": "npm run dev"}})
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		idleFor(3 * fixtureIdleTTL)
		if s := f.session(id); stopped(agent) || f.server(id) == nil || len(s.Background) != 1 {
			t.Fatalf("background work lost its server: %+v", s.Background)
		}
		agent.update(t, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-serve", "status": "completed", "rawOutput": map[string]any{"exit_code": 0}})
		synctest.Wait()
		idleFor(fixtureIdleTTL - time.Minute)
		if stopped(agent) {
			t.Fatal("the server was stopped before it was idle for the TTL after its work ended")
		}
		idleFor(2 * time.Minute)
		if !stopped(agent) || f.server(id) != nil {
			t.Fatal("the server was kept after its work ended and the TTL passed")
		}
		f.close()
	})
}

// An open question or approval waits for the owner on the server that asked it: the session is blocked on it.
func TestAnOpenApprovalKeepsTheServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := idleFixture(t)
		id, agent := f.started(t, map[string]any{"permission_mode": proto.ModeDefault})
		f.stored(t)
		f.prompted(t, agent, id, "write", "", 0)
		agent.permission(t, "w", permissionRequest("write_file", "edit", map[string]any{"Path": filepath.Join(f.cwd, "a.go")}))
		<-f.host.cards
		synctest.Wait()
		f.r.mu.Lock()
		cards := len(f.r.cards)
		f.r.mu.Unlock()
		if cards != 1 || f.session(id).Status != proto.StatusBlocked {
			t.Fatalf("open cards = %d, row %+v", cards, f.session(id))
		}
		idleFor(fixtureIdleTTL + 5*time.Minute) // past the TTL, within the card's own timeout
		if stopped(agent) || f.server(id) == nil {
			t.Fatal("a server with an open approval was stopped")
		}
		f.close()
	})
}

func TestMainUsesReleaseIntervalAndPreservesBackgroundWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := idleFixture(t)
		id, agent := f.started(t, map[string]any{"is_main": true, "assistant": true, "idle_compaction": map[string]any{"release_minutes": 45}})
		f.turned(t, agent, id)
		f.stored(t)
		idleFor(25 * time.Minute)
		if stopped(agent) {
			t.Fatal("released Main at the ordinary Agent interval")
		}
		f.r.mu.Lock()
		row := f.r.sessions[id]
		row.BackgroundWorking = true
		f.r.sessions[id] = row
		f.r.mu.Unlock()
		idleFor(25 * time.Minute)
		if stopped(agent) {
			t.Fatal("released Main during background work")
		}
		f.r.mu.Lock()
		row.BackgroundWorking = false
		f.r.sessions[id] = row
		f.r.mu.Unlock()
		idleFor(time.Minute)
		if !stopped(agent) {
			t.Fatal("Main did not release its idle process")
		}
		f.close()
	})
}

// The owner's main conversation, a conversation the CLI has not stored yet, and a controller with no TTL keep their
// servers whatever the time.
func TestServersThatAreNeverStoppedForIdleness(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ttl    time.Duration
		fields map[string]any
		stored bool
	}{
		{name: "main conversation", ttl: fixtureIdleTTL, fields: map[string]any{"is_main": true}, stored: true},
		{name: "conversation not stored", ttl: fixtureIdleTTL},
		{name: "no TTL", stored: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, func(cfg *RuntimeConfig) { cfg.IdleTTL = tc.ttl })
				id, agent := f.started(t, tc.fields)
				f.turned(t, agent, id)
				if tc.stored {
					f.stored(t)
				}
				idleFor(10 * fixtureIdleTTL)
				if stopped(agent) || f.server(id) == nil {
					t.Fatal("the server was stopped")
				}
				if reaped := f.r.reapIdle(time.Now().Add(100 * fixtureIdleTTL)); len(reaped) != 0 {
					t.Fatalf("reaped %v", reaped)
				}
				f.close()
			})
		})
	}
}

// A message that comes while the reaper decides waits for it and then finds either the server it had or a new one
// that resumes the conversation; it is never sent to a server being stopped.
func TestAMessageRacingTheReaperIsDelivered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := idleFixture(t)
		id, agent := f.started(t, nil)
		f.turned(t, agent, id)
		f.stored(t)
		time.Sleep(fixtureIdleTTL + time.Second) // past the TTL; the controller's own tick may be the reaper as well
		reaped := make(chan []string, 1)
		go func() { reaped <- f.r.reapIdle(time.Now()) }()
		send := f.call(t, "session.send", id, map[string]any{"text": "still there?", "client_msg_id": "racing"})
		synctest.Wait()
		<-reaped
		target := agent
		if f.server(id) != nil && stopped(agent) {
			t.Fatal("the session kept a server that is being stopped")
		}
		if f.server(id) == nil { // whoever reaped it
			target = f.agent(t)
			target.open(t, acp.MethodSessionResume)
		}
		prompt := target.expect(t, acp.MethodSessionPrompt)
		f.writeStep(t, 1, "USER_INPUT")
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		if stopped(target) {
			t.Fatal("the message went to a stopped server")
		}
		target.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		f.close()
	})
}

// A server the reaper stopped may take its time to exit, and a message may have started a new server for the session
// meanwhile. When the old one finally exits, the background work and the open approval of the new one stay as they
// were, and the approval still reaches the new server.
func TestAReapedServerExitingLateLeavesTheResumedServersWorkAndCards(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := idleFixture(t)
		id, old := f.started(t, map[string]any{"permission_mode": proto.ModeDefault})
		f.turned(t, old, id)
		f.stored(t)
		hold := make(chan struct{})
		old.hold.Store(&hold)
		idleFor(fixtureIdleTTL + time.Minute) // the controller's tick reaps it; the server has not exited yet
		if f.server(id) != nil || stopped(old) {
			t.Fatal("the idle server was not taken out, or exited before it was let go")
		}

		send := f.call(t, "session.send", id, map[string]any{"text": "serve and write", "client_msg_id": "after-reap"})
		resumed := f.agent(t)
		resumed.open(t, acp.MethodSessionResume)
		prompt := resumed.expect(t, acp.MethodSessionPrompt)
		f.writeStep(t, 2, "USER_INPUT")
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		resumed.update(t, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-serve", "name": "run_command", "kind": "execute",
			"status": "in_progress", "rawInput": map[string]any{"CommandLine": "npm run dev"}})
		resumed.chunk(t, acp.UpdateAgentChunk, "The server runs in the background.")
		resumed.permission(t, "w", permissionRequest("write_file", "edit", map[string]any{"Path": filepath.Join(f.cwd, "a.go")}))
		<-f.host.cards
		synctest.Wait()
		if s := f.session(id); s.Status != proto.StatusBlocked || len(s.Background) != 1 {
			t.Fatalf("the resumed server's work before the old one exits: %s / %+v", s.Status, s.Background)
		}

		close(hold) // the old server exits now
		synctest.Wait()
		if !stopped(old) {
			t.Fatal("the reaped server never exited")
		}
		s := f.session(id)
		f.r.mu.Lock()
		cards, current := len(f.r.cards), f.r.natives[id]
		f.r.mu.Unlock()
		if current == nil || stopped(resumed) || cards != 1 || s.Status != proto.StatusBlocked || len(s.Background) != 1 || s.Background[0].ID != "call-serve" {
			t.Fatalf("the old server's exit reached the new one: cards %d, server %v, row %+v / %+v", cards, current != nil, s.Status, s.Background)
		}
		allow := true
		f.host.answers <- proto.Resolution{Allow: &allow}
		if got := resumed.chosen(t, "w"); got != "selected:allow" {
			t.Fatalf("approval answer = %s", got)
		}
		resumed.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		f.close()
	})
}
