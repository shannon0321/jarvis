package agyruntime

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const (
	refusedWaiting   = "Can't add this prompt to session " + fixtureConversation + ": the running prompt is waiting for a permission or question answer; answer it or send session/cancel, then send this prompt again"
	refusedCancelled = "Can't add this prompt to session " + fixtureConversation + ": the running prompt is being cancelled; wait for it to finish, then send this prompt again"
)

// The CLI refuses input for the moment an approval Persona answers itself
// is open, or while a cancelled prompt ends. Sent again, the input steers the
// running turn and the sender never sees the refusal.
func TestATransientRefusalIsSentAgainAndSteersTheRunningTurn(t *testing.T) {
	for name, refusal := range map[string]string{"approval": refusedWaiting, "cancellation": refusedCancelled} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, nil)
				defer f.close()
				id, agent := f.started(t, nil)
				active := f.prompted(t, agent, id, "first", "first", 0)
				send := f.call(t, "session.send", id, map[string]any{"text": "second", "client_msg_id": "second"})
				refused := agent.expect(t, acp.MethodSessionPrompt)
				agent.fail(t, refused.ID, acp.CodeInternal, refusal)
				steer := agent.expect(t, acp.MethodSessionPrompt)
				agent.reply(t, active.ID, map[string]any{"stopReason": "end_turn"})
				f.writeStep(t, 2, "USER_INPUT")
				if err := send.wait(t); err != nil {
					t.Fatalf("a transient refusal reached the sender: %v", err)
				}
				agent.reply(t, steer.ID, map[string]any{"stopReason": "end_turn"})
				synctest.Wait()
				if s := f.session(id); s.TurnErrorCode != "" || len(s.PendingInputs) != 0 {
					t.Fatalf("row after the steer = %+v", s)
				}
			})
		})
	}
}

// A refusal that outlasts the retries goes to the sender: the cancellation's
// as busy, which the manager holds until the conversation is idle.
func TestACancellationThatOutlastsTheRetriesReportsBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		active := f.prompted(t, agent, id, "first", "first", 0)
		send := f.call(t, "session.send", id, map[string]any{"text": "second", "client_msg_id": "second"})
		for range 1 + len(promptRetries) {
			prompt := agent.expect(t, acp.MethodSessionPrompt)
			agent.fail(t, prompt.ID, acp.CodeInternal, refusedCancelled)
		}
		var failure *rpc.Error
		if err := send.wait(t); !errors.As(err, &failure) || failure.Code != "busy" || string(failure.Data) != `{"delivered":"none"}` {
			t.Fatalf("lasting cancellation: %v, want busy with no delivery", err)
		}
		synctest.Wait()
		if len(agent.frames) != 0 {
			t.Fatal("the input was sent again past the retries")
		}
		agent.reply(t, active.ID, map[string]any{"stopReason": "end_turn"})
		synctest.Wait()
	})
}

// While the owner has a card of the session open, the refusal waits for the
// owner: it goes to the sender at once, which holds the input.
func TestARefusalWhileTheOwnerIsAskedIsHeldAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, map[string]any{"permission_mode": proto.ModeDefault})
		active := f.prompted(t, agent, id, "first", "first", 0)
		agent.permission(t, "p1", permissionRequest("run_command", "execute", map[string]any{"CommandLine": "make test"}))
		<-f.host.cards
		send := f.call(t, "session.send", id, map[string]any{"text": "second", "client_msg_id": "second"})
		prompt := agent.expect(t, acp.MethodSessionPrompt)
		agent.fail(t, prompt.ID, acp.CodeInternal, refusedWaiting)
		var failure *rpc.Error
		if err := send.wait(t); !errors.As(err, &failure) || failure.Code != proto.CodeInteractionPending || string(failure.Data) != `{"delivered":"none"}` {
			t.Fatalf("refusal beside the owner's card: %v, want interaction_pending with no delivery", err)
		}
		synctest.Wait()
		if len(agent.frames) != 0 {
			t.Fatal("the input was sent again while the owner was asked")
		}
		allow := true
		f.host.answers <- proto.Resolution{Allow: &allow}
		if got := agent.chosen(t, "p1"); got != "selected:allow" {
			t.Fatalf("answer = %s", got)
		}
		agent.reply(t, active.ID, map[string]any{"stopReason": "end_turn"})
		synctest.Wait()
	})
}

// The CLI answers the running prompt when it takes a newer one, and exports the newer input at its next step, often
// seconds later. The answer is the sender's receipt; the message's own turn is told when it comes.
func TestTheRunningPromptsAnswerIsTheReceiptOfANewerMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		running := f.prompted(t, agent, id, "first", "first", 0)
		for i, message := range []string{"second", "third"} {
			start := time.Now()
			send := f.call(t, "session.send", id, map[string]any{"text": message, "client_msg_id": message})
			newer := agent.expect(t, acp.MethodSessionPrompt)
			agent.reply(t, running.ID, map[string]any{"stopReason": "end_turn"})
			if err := send.wait(t); err != nil || time.Since(start) != 0 {
				t.Fatalf("%s: the sender waited %s: %v", message, time.Since(start), err)
			}
			if s := f.session(id); s.Status != proto.StatusWorking || len(s.PendingInputs) != 1 {
				t.Fatalf("%s is not shown as waiting: %+v", message, s)
			}
			time.Sleep(10 * time.Second)
			agent.update(t, map[string]any{"sessionUpdate": acp.UpdateUsage, "used": 100, "size": 1000}) // the running generation ends
			f.writeStep(t, 2*(i+1), "USER_INPUT")
			time.Sleep(time.Second)
			running = newer
		}
		agent.reply(t, running.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		var started []string
		for _, raw := range f.host.of(proto.EventTurnStarted) {
			started = append(started, decode[proto.TurnBoundary](t, raw).ClientMessageID)
		}
		if !slices.Equal(started, []string{"first", "second", "third"}) {
			t.Fatalf("turns started: %q", started)
		}
	})
}

// The answer of a prompt that was cancelled says nothing of the one after it, which the CLI refuses until the
// cancellation is over.
func TestACancelledPromptsAnswerIsNoReceipt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		stopped := f.prompted(t, agent, id, "first", "first", 0)
		f.r.interrupt(id)
		agent.expect(t, acp.MethodSessionCancel)
		send := f.call(t, "session.send", id, map[string]any{"text": "second", "client_msg_id": "second"})
		prompt := agent.expect(t, acp.MethodSessionPrompt)
		agent.reply(t, stopped.ID, map[string]any{"stopReason": acp.StopCancelled})
		synctest.Wait()
		for range len(promptRetries) {
			agent.fail(t, prompt.ID, acp.CodeInternal, refusedCancelled)
			prompt = agent.expect(t, acp.MethodSessionPrompt)
		}
		agent.fail(t, prompt.ID, acp.CodeInternal, refusedCancelled)
		var failure *rpc.Error
		if err := send.wait(t); !errors.As(err, &failure) || string(failure.Data) != `{"delivered":"none"}` {
			t.Fatalf("the refused message was reported as %v, want that nothing was delivered", err)
		}
	})
}
