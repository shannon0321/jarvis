package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type relayReceiptStore struct {
	*managerstore.Store
	bodies    []json.RawMessage
	conflicts int
	failStop  bool
}

func (d *relayReceiptStore) PutSetting(ctx context.Context, key string, v any) error {
	if key == relayKey && d.failStop {
		q := v.(relayState).Queue[handoverMain]
		if len(q) > 0 && q[0].stopped(handoverMain) {
			d.failStop = false
			return errors.New("injected stop checkpoint failure")
		}
	}
	return d.Store.PutSetting(ctx, key, v)
}

func (d *relayReceiptStore) ConversationInputReceipt(ctx context.Context, machine, session, id string, body json.RawMessage) (string, error) {
	state, err := d.Store.ConversationInputReceipt(ctx, machine, session, id, body)
	if strings.HasPrefix(id, "segment-once:relay-") {
		d.bodies = append(d.bodies, body)
		if err != nil {
			d.conflicts++
		}
	}
	return state, err
}

// Roll Main over and settle its first input. A later refusal is terminal for
// that input, unlike refusal of the switch itself, which can restore the source.
func rolledMainWithReview(t *testing.T) (*handover, *relayReceiptStore, string) {
	t.Helper()
	h := newHandover(t)
	ctx, s := t.Context(), h.s
	h.askBrief()
	h.saveBrief()
	h.switches()
	if err := s.call(ctx, "server", DeviceAssistantSend, map[string]any{"session_id": handoverMain, "client_msg_id": "first", "text": "first"}, nil); err != nil {
		t.Fatal(err)
	}
	h.wait(time.Second)
	if c, err := h.store.LogicalConversation(ctx, "server", handoverMain); err != nil || c == nil || c.Switch != nil || c.Epoch != 2 {
		t.Fatalf("rollover: %+v, %v", c, err)
	}
	d := &relayReceiptStore{Store: h.store}
	s.store = func() Store { return d }
	h.turn(true)
	task, err := s.createTodo(ctx, "Verify export", "", handoverMain, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.superviseTodo(ctx, task.ID, handoverMain, []string{"verified"}, 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.updateSupervision(ctx, task.ID, func(v *Supervision) bool {
		v.Supervisor, v.Above = leaderRef("server", "reviewer"), handoverMain
		v.State = supervision.MainCloseout
		v.Control.Closeout = supervision.NewCloseout(v.Supervisor, v.SpecRev, "", nil)
		v.Reviews = []TaskReview{{At: time.Now().UTC(), Verdict: v.State, Reviewer: v.Supervisor, Note: "Export verified"}}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	task = todoNow(s, task.ID)
	signal := s.mainCloseoutSignal(ctx, task, *task.Supervision.LastReview())
	entry, live, retry := s.digestEntryChecked(ctx, signal, "")
	run := digestRun{s: s, settings: s.settings(ctx)}
	if !live || retry || run.Send(ctx, handoverMain, []prompts.SuperviseEntry{entry}, []superviseSignal{signal}, time.Now(), false) != supervision.DigestQueued {
		t.Fatal("could not queue review")
	}
	synctest.Wait()
	h.turn(false)
	return h, d, task.ID
}

func checkRelayReceipt(t *testing.T, db *managerstore.Store, id, task, state string, body json.RawMessage) {
	t.Helper()
	key := "segment-once:" + id
	ctx := t.Context()
	if got, err := db.ConversationInputReceipt(ctx, "server", handoverMain, key, body); err != nil || got != state {
		t.Fatalf("original receipt=%s %v", got, err)
	}
	for _, field := range []string{"text", "targets", "receipts"} {
		var q logicalInput
		if err := json.Unmarshal(body, &q); err != nil {
			t.Fatal(err)
		}
		if encoded, err := json.Marshal(q); err != nil || !bytes.Equal(encoded, body) || q.Relay != id || q.Receipts[task][0].DeliveryID != id {
			t.Fatal("original envelope changed during round trip")
		}
		switch field {
		case "text":
			q.Params["text"] = "another request"
		case "targets":
			q.Targets.Add(task, "spec_updated")
		case "receipts":
			q.Receipts[task][0].Revision++
		}
		changed, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.ConversationInputReceipt(ctx, "server", handoverMain, key, changed); err == nil || !strings.Contains(err.Error(), "message identity reused for different input") {
			t.Errorf("%s drift accepted: %v", field, err)
		}
	}
}

func TestLogicalReviewRetryAfterRollover(t *testing.T) {
	for _, outcome := range []string{"refused", "unknown"} {
		t.Run(outcome, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { checkReviewRetry(t, outcome) })
		})
	}
}

func checkReviewRetry(t *testing.T, outcome string) {
	defer func() { time.Sleep(time.Second); synctest.Wait() }()
	h, d, task := rolledMainWithReview(t)
	ctx, s := t.Context(), h.s
	head := func() relayMsg {
		q := queuedRelays(s, handoverMain)
		if len(q) != 1 {
			t.Fatalf("queued reviews=%d", len(q))
		}
		return q[0]
	}
	waiting := head()
	id := waiting.OnceID
	sends := 0
	h.f.answerNode(DeviceAssistantSend, func(_ string, raw json.RawMessage) (any, error) {
		sends++
		var p struct {
			ID      string `json:"once_id"`
			Session string `json:"session_id"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.ID != id || p.Session != "fresh" {
			t.Errorf("dispatch=%+v, want %q on successor", p, id)
		}
		if outcome == "unknown" {
			return nil, context.DeadlineExceeded
		}
		return nil, &rpc.Error{Code: "unsupported", Data: json.RawMessage(`{"delivered":"none"}`)}
	})
	drain := func() { s.drainRelays("server", h.rows()); synctest.Wait() }
	drain()
	first := head()
	state, err := s.logicalRelayState(ctx, "server", handoverMain, first)
	if err != nil || (outcome == "refused" && state != "rejected") || (outcome == "unknown" && state != "in_doubt") || sends != 1 || len(d.bodies) != 1 {
		t.Fatalf("first state=%s err=%v sends=%d bodies=%d", state, err, sends, len(d.bodies))
	}
	// Only mutable task facts change. The delivered occurrence, reviewer
	// and original message ID are still the same.
	edit := s.todos.Edit()
	edit.Item(task).Title = "Revised export"
	edit.Item(task).Supervision.Revision++
	edit.Close()
	timer := expireRelayRetry(s, handoverMain)
	drain()
	last := head()
	t.Logf("state=%s admissions=%d conflicts=%d sends=%d changed_text=%t retry_timer=%t", state, len(d.bodies), d.conflicts, sends, first.Text != last.Text, timer)
	if len(d.bodies) != 1 || sends != 1 || last.OnceID != id || last.Text != first.Text || timer || !todoNow(s, task).AwaitingMain() {
		t.Error("settled refusal or unknown delivery reopened")
	}
	checkRelayReceipt(t, h.store, id, task, state, d.bodies[0])
	if outcome == "refused" {
		// Reload the saved queue and also exercise an older Manager's
		// pre-attempt head. Neither may issue a new logical input.
		s.relays.mu.Lock()
		s.relays.loaded = false
		loaded := s.relayLocked(ctx)
		s.relays.mu.Unlock()
		if !loaded || !head().stopped(handoverMain) || s.drainRelays("server", h.rows()) {
			t.Fatal("restart rearmed a refused review")
		}
		s.relays.mu.Lock()
		s.relays.st.Queue[handoverMain][0] = waiting
		s.relays.mu.Unlock()
		drain()
		if !head().stopped(handoverMain) || sends != 1 || len(d.bodies) != 1 || expireRelayRetry(s, handoverMain) {
			t.Fatal("legacy head failed to honor the refusal")
		}
		if len(s.queuedDigest(handoverMain, &waiting.MainReview)) != 0 || s.replaceQueuedSupervise(handoverMain, waiting) {
			t.Fatal("another digest could reuse the refused review")
		}
		delivered := 0
		h.f.answerNode(DeviceAssistantSend, func(_ string, raw json.RawMessage) (any, error) {
			var p struct{ Text string }
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, err
			}
			if !strings.Contains(p.Text, "independent answer") {
				t.Errorf("unexpected retry: %s", raw)
			}
			delivered++
			return map[string]bool{"ok": true}, nil
		})
		if _, err := s.queueRelayDurable(handoverMain, relayMsg{Tool: askAnswerTool, Owner: true, Text: "independent answer", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		drain()
		if delivered != 1 || head().OnceID != id {
			t.Fatal("refusal blocked the following answer or lost the review")
		}
	} else {
		c, err := h.store.LogicalConversation(ctx, "server", handoverMain)
		if err != nil {
			t.Fatal(err)
		}
		var applied bool
		h.f.answerNode("assistant.segment.input", func(string, json.RawMessage) (any, error) {
			return map[string]bool{"accepted": true, "applied": applied}, nil
		})
		for _, applied = range []bool{false, true} {
			if err := s.drainLogicalInput(ctx, h.store, c); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			drain()
			if got := s.queuedFor(handoverMain); (got == 0) != applied || sends != 1 {
				t.Fatalf("applied=%t queued=%d sends=%d", applied, got, sends)
			}
		}
		// Reuse by a different envelope must fail its digest check even
		// when the original ID has a positive application receipt.
		if _, err := s.queueRelayDurable(handoverMain, waiting); err != nil {
			t.Fatal(err)
		}
		drain()
		if !head().stopped(handoverMain) || sends != 1 || d.conflicts == 0 || expireRelayRetry(s, handoverMain) {
			t.Fatal("accepted ID masked a changed input or restarted delivery")
		}
	}
}

// A persisted attempt can precede the payload comparison. A terminal receipt
// for the same ID must never stand in for a different review after restart.
func TestReviewReceiptAcrossCheckpointFailure(t *testing.T) {
	for _, point := range []string{"reserved", "failed-stop", "same-payload"} {
		t.Run(point, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				defer func() { time.Sleep(time.Second); synctest.Wait() }()
				h, d, task := rolledMainWithReview(t)
				ctx, s := t.Context(), h.s
				drain := func() { s.drainRelays("server", h.rows()); synctest.Wait() }
				reload := func() {
					s.relays.mu.Lock()
					defer s.relays.mu.Unlock()
					s.relays.loaded = false
					if !s.relayLocked(ctx) {
						t.Fatal("cannot reload relay queue")
					}
				}
				original, stale, keep := s.recheckQueuedDigest(ctx, handoverMain, queuedRelays(s, handoverMain)[0])
				if stale || keep {
					t.Fatal("expected a ready review")
				}
				sends := 0
				h.f.answerNode(DeviceAssistantSend, func(string, json.RawMessage) (any, error) {
					sends++
					return map[string]bool{"ok": true}, nil
				})
				drain()
				if state, err := s.logicalRelayState(ctx, "server", handoverMain, original); err != nil || state != "accepted" || sends != 1 || s.queuedFor(handoverMain) != 0 {
					t.Fatalf("original: state=%s sends=%d err=%v", state, sends, err)
				}
				changed := original
				if point != "same-payload" {
					edit := s.todos.Edit()
					edit.Item(task).Title = "Different review"
					edit.Item(task).Supervision.Revision++
					edit.Close()
					signals, _ := decodeDigestSignals(original.Signals)
					signals[0].EventID = "different-event"
					changed.setDigest(true, signals)
				}
				if _, err := s.queueRelayDurable(handoverMain, changed); err != nil {
					t.Fatal(err)
				}
				before := len(h.f.pushed())
				if point != "failed-stop" {
					m := queuedRelays(s, handoverMain)[0]
					if point == "reserved" {
						m, stale, keep = s.recheckQueuedDigest(ctx, handoverMain, m)
						if stale || keep || m.Text == original.Text {
							t.Fatal("missing changed envelope")
						}
					}
					q := queuedRelayDelivery{s: s, machine: "server", to: handoverMain, head: &m, previous: m, current: m}
					if ok, err := q.ReserveAttempt(time.Now()); !ok || err != nil {
						t.Fatalf("reservation: %v %v", ok, err)
					}
				} else {
					d.failStop = true
					drain()
					live := queuedRelays(s, handoverMain)
					if d.failStop || len(live) != 1 || live[0].stopped(handoverMain) || len(h.f.pushed()) != before {
						t.Error("failed stop suppressed the live obligation or notified before commit")
					}
				}
				reload()
				drain()
				synctest.Wait()
				q := queuedRelays(s, handoverMain)
				notices := len(h.f.pushed()) - before
				t.Logf("after restart: remaining=%d sends=%d notices=%d conflicts=%d", len(q), sends, notices, d.conflicts)
				if point == "same-payload" {
					if len(q) != 0 || sends != 1 || notices != 0 || d.conflicts != 0 || len(d.bodies) != 2 || !bytes.Equal(d.bodies[0], d.bodies[1]) {
						t.Fatal("original payload was not verified exactly once on recovery")
					}
					return
				}
				if len(q) != 1 || q[0].OnceID != original.OnceID || !q[0].stopped(handoverMain) || q[0].Signals != changed.Signals || sends != 1 || notices != 1 || !todoNow(s, task).AwaitingMain() {
					t.Fatal("unverified review acknowledged or lost")
				}
				reload()
				if s.drainRelays("server", h.rows()) || expireRelayRetry(s, handoverMain) || len(h.f.pushed()) != before+1 {
					t.Fatal("stopped review rearmed")
				}
			})
		})
	}
}
