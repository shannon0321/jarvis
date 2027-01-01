package agyruntime

import (
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestTerminalReceiptSurvivesHostLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, a := f.started(t, nil)
		prompt := f.prompted(t, a, id, "Hello", "input", 0)
		f.r.peer.Clear(f.r.peer.Peer())
		a.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn})
		synctest.Wait()
		if err := f.r.syncState(); err != nil {
			t.Fatal(err)
		}
		next := NewRuntime(f.r.cfg)
		if err := next.load(); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(next.listRow(next.sessions[id]))
		if err != nil {
			t.Fatal(err)
		}
		var got proto.Session
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got.TurnReceipts() == nil {
			t.Fatal("restored session lost its terminal channel")
		}
		if p := got.TurnReceipts().Pending; len(p) != 1 || p[0].Cursor != 1 || p[0].NativeID == "" || p[0].At.IsZero() || p[0].Turn != 1 || p[0].ClientMessageID != "input" {
			t.Fatalf("restored terminal receipts = %+v", p)
		}
	})
}

func TestAdmissionDeadlineLeavesThePromptUncertain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, a := f.started(t, nil)
		fields := map[string]any{"text": "Hello", "client_msg_id": "input"}
		send := f.call(t, "session.send", id, fields)
		prompt := a.expect(t, acp.MethodSessionPrompt)
		time.Sleep(2 * time.Second)
		check := func(err error) {
			t.Helper()
			var e *rpc.Error
			if !errors.As(err, &e) || e.Code != assistantwire.CodeDeliveryUnknown || string(e.Data) != `{"delivered":"unknown"}` {
				t.Errorf("unobserved admission = %v", err)
			}
		}
		check(send.wait(t))
		_, err := runtimeCall(t, f.r, "session.send", id, fields)
		check(err)
		if s := f.session(id); s.ActiveApplied || s.ActiveTurn == nil {
			t.Fatalf("lost reservation or claimed application")
		}
		f.writeStep(t, 0, "USER_INPUT")
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		if !f.session(id).ActiveApplied {
			t.Fatal("late input did not apply")
		}
		a.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn})
		synctest.Wait()
		if s := f.session(id); s.hasInput() || len(f.host.of(proto.EventTurnEnded)) != 1 || len(a.frames) != 0 {
			t.Fatal("late prompt did not settle exactly once")
		}
	})
}

// The CLI releases a previous prompt when it queues the next one. Export can
// lag that receipt until the current tool or model step has finished.
func TestSteerReceiptDoesNotWaitForExport(t *testing.T) {
	for _, phase := range []string{"usage reported", "wake executing", "wake waiting"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, nil)
				defer f.close()
				id, a := f.started(t, nil)
				first := f.prompted(t, a, id, "Start", "first", 0)
				if phase == "usage reported" {
					a.update(t, usageOf(100))
				} else {
					armTimer(t, a)
					a.chunk(t, acp.UpdateAgentChunk, "Waiting.")
					a.update(t, usageOf(100))
					time.Sleep(wakeQuiet)
					f.wantIdle(t, id, "between steps")
					timerFires(t, a)
					if phase == "wake executing" {
						a.update(t, runs("check", "make test"))
						f.wantWorking(t, id, "tool running", proto.TurnPhaseExecuting)
					} else {
						f.wantWorking(t, id, "timer fired", proto.TurnPhaseThinking)
					}
				}
				synctest.Wait()
				start := time.Now()
				fields := map[string]any{"text": "Follow up", "client_msg_id": "second", "dispatch_id": "grant"}
				var receipt any
				send := pending{done: make(chan error, 1)}
				go func() {
					var err error
					receipt, err = runtimeCall(t, f.r, "session.send", id, fields)
					send.done <- err
				}()
				second := a.expect(t, acp.MethodSessionPrompt)
				synctest.Wait()
				select {
				case err := <-send.done:
					t.Fatalf("a write alone admitted the steer: %v", err)
				default:
				}
				a.reply(t, first.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 100}})
				err := send.wait(t)
				t.Logf("admission=%s err=%v", time.Since(start), err)
				if err != nil || time.Since(start) != 0 {
					t.Fatal("the native receipt did not release the sender")
				}
				synctest.Wait()
				checkQueued := func(reply any, err error) {
					t.Helper()
					got, _ := reply.(map[string]any)
					if err != nil || got["queued"] != true || got["accepted"] != true || got["delivered"] != nil || len(a.frames) != 0 {
						t.Fatalf("send: %v %v, extra frames=%d", reply, err, len(a.frames))
					}
				}
				checkQueued(receipt, err)
				checkQueued(runtimeCall(t, f.r, "session.send", id, fields))
				time.Sleep(35 * time.Second)
				if s := f.session(id); s.ActiveApplied || len(f.host.of(proto.EventTurnStarted)) != 1 || len(f.host.of(assistantwire.SegmentInputOutcome)) != 0 {
					t.Fatal("queued input was applied before export")
				}
				f.writeStep(t, 2, "USER_INPUT")
				time.Sleep(100 * time.Millisecond)
				synctest.Wait()
				a.reply(t, second.ID, map[string]any{"stopReason": acp.StopEndTurn})
				synctest.Wait()
				starts := f.host.of(proto.EventTurnStarted)
				if len(starts) != 2 || decode[proto.TurnBoundary](t, starts[1]).ClientMessageID != "second" ||
					len(f.host.of(assistantwire.SegmentInputOutcome)) != 1 || len(f.host.of(proto.EventTurnEnded)) != 2 ||
					len(a.frames) != 0 || f.session(id).hasInput() {
					t.Fatalf("steer did not settle exactly once: %s", starts)
				}
			})
		})
	}
}

func TestLateFinishAfterInterruptCannotAdmitTheNextPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, a := f.started(t, nil)
		first := f.prompted(t, a, id, "Start", "first", 0)
		a.update(t, usageOf(100))
		synctest.Wait()
		f.r.interrupt(id)
		a.expect(t, acp.MethodSessionCancel)
		send := f.call(t, "session.send", id, map[string]any{"text": "Next", "client_msg_id": "second"})
		second := a.expect(t, acp.MethodSessionPrompt)
		synctest.Wait()
		a.reply(t, first.ID, map[string]any{"stopReason": acp.StopEndTurn})
		synctest.Wait()
		a.fail(t, second.ID, acp.CodeInvalidParams, "invalid prompt")
		var refusal *rpc.Error
		if err := send.wait(t); !errors.As(err, &refusal) || string(refusal.Data) != `{"delivered":"none"}` {
			t.Fatalf("a withdrawn prompt acknowledged a refused send: %v", err)
		}
	})
}

// A native result is authoritative about the foreground. Until an export
// identifies the input there is no application anchor for the transcript.
func TestNativeReplyWithoutExportNeverInventsAnInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, a := f.started(t, nil)
		send := f.call(t, "session.send", id, map[string]any{"text": "Hello", "client_msg_id": "input"})
		prompt := a.expect(t, acp.MethodSessionPrompt)
		a.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn})
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		s := f.session(id)
		log := proto.Session(s.sessionRow).TurnReceipts()
		if s.hasInput() || s.ActiveApplied || s.Status != proto.StatusIdle || log == nil || len(log.Pending) != 1 || log.Pending[0].NativeID == "" || log.Pending[0].InputSeq != 0 || len(f.host.of(proto.EventTurnStarted)) != 0 {
			t.Fatalf("reply without export: status=%s, receipts=%+v", s.Status, log)
		}
	})
}

func TestReleasedPromptCannotAdmitARefusedRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, a := f.started(t, nil)
		first := f.prompted(t, a, id, "First", "first", 0)
		send := f.call(t, "session.send", id, map[string]any{"text": "Follow", "client_msg_id": "next"})
		next := a.expect(t, acp.MethodSessionPrompt)
		a.fail(t, next.ID, acp.CodeInternal, refusedCancelled)
		synctest.Wait()
		a.reply(t, first.ID, map[string]any{"stopReason": acp.StopEndTurn})
		synctest.Wait()
		select {
		case err := <-send.done:
			t.Fatalf("prior reply acknowledged a refused attempt: %v", err)
		default:
		}
		for range promptRetries {
			next = a.expect(t, acp.MethodSessionPrompt)
			a.fail(t, next.ID, acp.CodeInternal, refusedCancelled)
		}
		var wire *rpc.Error
		if err := send.wait(t); !errors.As(err, &wire) || wire.Code != assistantwire.CodeConversationBusy {
			t.Fatalf("retry was not refused: %v", err)
		}
		synctest.Wait()
		s := f.session(id)
		if log := proto.Session(s.sessionRow).TurnReceipts(); s.hasInput() || s.Status != proto.StatusIdle || log == nil || len(log.Pending) != 1 || log.Foreground != log.Pending[0].Cursor {
			t.Fatalf("refused successor swallowed foreground end: %+v", log)
		}
	})
}

func TestLostACPAfterExportIsNotANativeEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, a := f.started(t, nil)
		f.prompted(t, a, id, "First", "first", 0)
		_ = a.Stop()
		synctest.Wait()
		s := f.session(id)
		if log := proto.Session(s.sessionRow).TurnReceipts(); s.TurnErrorCode != turnUnobserved || log != nil && len(log.Pending) > 0 || len(f.host.of(proto.EventTurnEnded)) != 0 {
			t.Fatalf("lost process produced a native completion: %q, %+v", s.TurnErrorCode, log)
		}
	})
}

func TestHeldPromptWithoutExportKeepsOneForegroundReceipt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, a := f.started(t, nil)
		send := f.call(t, "session.send", id, map[string]any{"text": "Delegate", "client_msg_id": "owner"})
		prompt := a.expect(t, acp.MethodSessionPrompt)
		a.update(t, runs(fixtureChild+":build", "make"))
		a.chunk(t, acp.UpdateAgentChunk, "Delegated")
		a.update(t, usageOf(100))
		synctest.Wait()
		time.Sleep(wakeQuiet)
		synctest.Wait()
		s := f.session(id)
		log := proto.Session(s.sessionRow).TurnReceipts()
		if s.hasInput() || log == nil || len(log.Pending) != 1 || log.Pending[0].NativeID == "" || log.Pending[0].InputSeq != 0 || len(s.Subagents) != 1 || !s.Subagents[0].Running {
			t.Fatalf("foreground or detached work: %+v %+v", log, s.Subagents)
		}
		if err := send.wait(t); err == nil {
			t.Fatal("claimed prompt admission without a correlated reply or export")
		}
		a.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn})
		synctest.Wait()
		s = f.session(id)
		if log := proto.Session(s.sessionRow).TurnReceipts(); len(log.Pending) != 1 || s.Subagents[0].Running {
			t.Fatalf("late native result: %+v %+v", log, s.Subagents)
		}
	})
}

func TestLateExportCannotAdmitTheFollowingPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, a := f.started(t, nil)
		first := f.call(t, "session.send", id, map[string]any{"text": "First", "client_msg_id": "first"})
		req := a.expect(t, acp.MethodSessionPrompt)
		a.reply(t, req.ID, map[string]any{"stopReason": acp.StopEndTurn})
		if err := first.wait(t); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		second := f.call(t, "session.send", id, map[string]any{"text": "Next", "client_msg_id": "second", "dispatch_id": "second-grant"})
		req = a.expect(t, acp.MethodSessionPrompt)
		f.writeStep(t, 0, "USER_INPUT", "First")
		var wire *rpc.Error
		if err := second.wait(t); !errors.As(err, &wire) || wire.Code != assistantwire.CodeDeliveryUnknown || f.session(id).ActiveApplied || len(f.host.of(proto.EventTurnStarted)) != 0 || len(f.host.of(assistantwire.SegmentInputOutcome)) != 0 {
			t.Fatalf("late first export admitted second prompt: %v", err)
		}
		f.writeStep(t, 2, "USER_INPUT", "Next")
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		starts := f.host.of(proto.EventTurnStarted)
		if len(starts) != 1 || decode[proto.TurnBoundary](t, starts[0]).InputSeq != 3 || len(f.host.of(assistantwire.SegmentInputOutcome)) != 1 {
			t.Fatalf("second input position: %s", starts)
		}
		a.reply(t, req.ID, map[string]any{"stopReason": acp.StopEndTurn})
		synctest.Wait()
	})
}
