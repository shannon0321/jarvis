package rollover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type memSeedStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newMemSeedStore() *memSeedStore {
	return &memSeedStore{data: make(map[string][]byte)}
}

func (m *memSeedStore) Setting(_ context.Context, key string, out any) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, ok := m.data[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

func (m *memSeedStore) PutSetting(_ context.Context, key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = raw
	return nil
}

type fakeHost struct {
	mu            sync.Mutex
	main          SessionTarget
	hasMain       bool
	checkpoints   []CheckpointRequest
	checkpointErr error
	cutoverErr    error
	nextSeq       int
	cutovers      []CutoverRequest
	tailItems     []proto.Item
	tailErr       error
	delivered     []PendingMessage
	deliveredTo   []string
	events        []RolloverEvent
	rehomedRelays int
}

func (h *fakeHost) MainSession(_ context.Context) (SessionTarget, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.main, h.hasMain
}

func (h *fakeHost) Checkpoint(_ context.Context, req CheckpointRequest) (Checkpoint, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.checkpoints = append(h.checkpoints, req)
	return Checkpoint{Seed: "seed of " + req.ID, TranscriptRef: "session/" + req.SessionID, Snapshot: &proto.SessionHandoff{Checkpoint: req.ID}}, h.checkpointErr
}

func (h *fakeHost) CreateAndSwitchMain(_ context.Context, req CutoverRequest) (CutoverResult, error) {
	h.mu.Lock()
	err := h.cutoverErr
	h.cutovers = append(h.cutovers, req)
	h.mu.Unlock()
	if err != nil {
		return CutoverResult{}, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextSeq++
	newID := fmt.Sprintf("main-s%d", h.nextSeq+1)
	h.main.SessionID = newID
	h.main.ContextTokens = 0
	return CutoverResult{
		MachineID:     req.MachineID,
		NewSessionID:  newID,
		RehomedRelays: h.rehomedRelays,
	}, nil
}

func (h *fakeHost) ReadTailItems(_ context.Context, _, _ string) ([]proto.Item, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.tailErr != nil {
		return nil, h.tailErr
	}
	out := make([]proto.Item, len(h.tailItems))
	copy(out, h.tailItems)
	return out, nil
}

func (h *fakeHost) DeliverMessage(_ context.Context, _, newSessionID string, msg PendingMessage) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.delivered = append(h.delivered, msg)
	h.deliveredTo = append(h.deliveredTo, newSessionID)
	return nil
}

func (h *fakeHost) RequestBrief(context.Context, SessionTarget, string) error {
	return errors.New("no brief available")
}

func (h *fakeHost) EmitEvent(_ context.Context, ev RolloverEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, ev)
}

func TestDeferredCutoverRunsOnceAtTurnEnd(t *testing.T) {
	t.Parallel()
	clk := newFakeClock()
	host := &fakeHost{
		hasMain:       true,
		main:          SessionTarget{MachineID: "node-a", SessionID: "main-1", ContextTokens: 140_000, ContextWindow: 200_000},
		rehomedRelays: 1,
	}
	d := New(Dependencies{Host: host, Clock: clk})

	// Reject unknown fields and non-main callers.
	if _, err := d.HandleTool(t.Context(), "node-a", "main-1", json.RawMessage(`{"unknown_field":true}`)); err == nil {
		t.Fatal("expected unknown field refusal")
	}
	if _, err := d.HandleTool(t.Context(), "node-a", "side-chat", json.RawMessage(`{"active_tasks_summary":"x"}`)); err == nil {
		t.Fatal("expected non-main refusal")
	}
	if _, err := d.HandleTool(t.Context(), "node-a", "main-1", json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected empty brief refusal")
	}

	// Arm mid-turn: must NOT trigger CreateAndSwitchMain yet.
	reply, err := d.HandleTool(t.Context(), "node-a", "main-1", json.RawMessage(`{
		"user_decisions_verbatim": ["Keep main conversation continuous"],
		"active_tasks_summary": "Track J5 implementation",
		"non_negotiable_rules": ["Never drop queued signals"],
		"waiting_for_user": ["None"],
		"reason": "context aging"
	}`))
	if err != nil {
		t.Fatalf("HandleTool: %v", err)
	}
	if len(host.cutovers) != 0 || len(host.checkpoints) != 0 {
		t.Fatal("the cutover ran, or its checkpoint was read, before the turn ended")
	}
	st := d.State()
	if st.Pending == nil || st.Pending.PreviousSessionID != "main-1" {
		t.Fatalf("expected pending rollover armed, got %+v", st)
	}
	want := fmt.Sprintf("Rollover %s runs at the end of this turn. Finish answering the user normally; decisions and task changes you still make in this turn are carried over.", st.Pending.ID)
	if reply != want {
		t.Fatalf("manual acknowledgement = %q, want %q", reply, want)
	}

	// Concurrent OnTurnEnded calls must execute cutover exactly ONCE.
	var wg sync.WaitGroup
	var executed atomic.Int32
	for range 8 {
		wg.Go(func() {
			out := d.OnTurnEnded(t.Context(), "node-a", "main-1")
			if out.Executed {
				executed.Add(1)
			}
		})
	}
	wg.Wait()

	if executed.Load() != 1 {
		t.Fatalf("executed = %d, want 1", executed.Load())
	}
	if len(host.cutovers) != 1 {
		t.Fatalf("host cutovers = %d, want 1", len(host.cutovers))
	}
	if host.main.SessionID != "main-s2" {
		t.Fatalf("active main = %q, want main-s2", host.main.SessionID)
	}
	if len(host.checkpoints) != 1 || host.checkpoints[0].Brief.ActiveTasksSummary != "Track J5 implementation" || host.checkpoints[0].ContextPercent != 93 ||
		host.cutovers[0].Seed != "seed of "+host.checkpoints[0].ID {
		t.Fatalf("checkpoints %+v, cutover %+v", host.checkpoints, host.cutovers[0])
	}
	if target, ok := d.CutoverTarget("main-1"); !ok || target != "main-s2" {
		t.Fatalf("CutoverTarget(main-1) = %q, %v", target, ok)
	}
	if len(host.events) != 1 || host.events[0].ToSessionID != "main-s2" || host.events[0].FromSessionID != "main-1" {
		t.Fatalf("unexpected events: %+v", host.events)
	}

}

func TestCutoverFailureIsFailOpenAndPreservesOriginalSession(t *testing.T) {
	t.Parallel()
	clk := newFakeClock()
	host := &fakeHost{
		hasMain:    true,
		main:       SessionTarget{MachineID: "node-a", SessionID: "main-1"},
		cutoverErr: errors.New("node offline"),
	}
	d := New(Dependencies{Host: host, Clock: clk})

	if _, err := d.RequestRollover(t.Context(), "node-a", "main-1", Request{
		HandoffBrief: HandoffBrief{ActiveTasksSummary: "Active work"},
	}); err != nil {
		t.Fatalf("RequestRollover: %v", err)
	}

	out := d.OnTurnEnded(t.Context(), "node-a", "main-1")
	if !out.Executed || !out.Failed || out.Err == nil {
		t.Fatalf("expected failed fail-open outcome, got %+v", out)
	}
	if host.main.SessionID != "main-1" {
		t.Fatalf("main session changed despite failure: %q", host.main.SessionID)
	}
	st := d.State()
	if st.Pending != nil {
		t.Fatalf("failed rollover left Pending stuck: %+v", st.Pending)
	}
	if !strings.Contains(st.LastCutoverError, "node offline") {
		t.Fatalf("LastCutoverError = %q", st.LastCutoverError)
	}
	if len(host.events) != 0 {
		t.Fatalf("should not emit success event on failed cutover: %+v", host.events)
	}
}

func TestAnUnreadableCheckpointKeepsTheConversation(t *testing.T) {
	t.Parallel()
	host := &fakeHost{hasMain: true, main: SessionTarget{MachineID: "node-a", SessionID: "main-1"}, checkpointErr: errors.New("records unavailable")}
	d := New(Dependencies{Host: host, Clock: newFakeClock()})
	if _, err := d.RequestRollover(t.Context(), "node-a", "main-1", Request{HandoffBrief: HandoffBrief{Notes: "Verify again."}}); err != nil {
		t.Fatal(err)
	}
	if out := d.OnTurnEnded(t.Context(), "node-a", "main-1"); !out.Failed || len(host.cutovers) != 0 || d.State().Pending != nil || host.main.SessionID != "main-1" {
		t.Fatalf("switched without a checkpoint: %+v", out)
	}
}

// An author that carries its whole brief forward and adds to it at every switch is the worst a brief can grow: it stops
// at BriefBytes, no switch goes without one, and what waits on the owner and the open tasks stay whole.
func TestACarriedForwardBriefStaysBoundedAcrossRollovers(t *testing.T) {
	t.Parallel()
	clk := newFakeClock()
	host := &writingHost{fakeHost: &fakeHost{hasMain: true, main: SessionTarget{MachineID: "node-a", SessionID: "main-1", ContextWindow: 200_000, Status: proto.StatusIdle}}}
	d := New(Dependencies{Host: host, Clock: clk})
	var carried HandoffBrief
	for round := 1; round <= 10; round++ {
		host.main.ContextTokens = 150_000
		session := host.main.SessionID
		d.OnTurnEnded(t.Context(), "node-a", session) // asks for the brief
		next := HandoffBrief{
			ActiveTasksSummary:    fmt.Sprintf("round %d: ship the open task", round),
			WaitingForUser:        []string{fmt.Sprintf("approve release %d?", round)},
			UserDecisionsVerbatim: append(carried.UserDecisionsVerbatim, strings.Repeat("决定", 200)),
			Notes:                 carried.Notes + strings.Repeat("进展记录。", 300),
		}
		args, err := json.Marshal(next)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.HandleTool(t.Context(), "node-a", session, args); err != nil {
			t.Fatalf("round %d: the brief was refused: %v", round, err)
		}
		if out := d.OnTurnEnded(t.Context(), "node-a", session); !out.Executed || out.Failed || len(host.checkpoints) != round {
			t.Fatalf("round %d: cutover %+v", round, out)
		}
		carried = host.checkpoints[round-1].Brief
		if carried.Size() > BriefBytes || carried.ActiveTasksSummary != next.ActiveTasksSummary || !slices.Equal(carried.WaitingForUser, next.WaitingForUser) {
			t.Fatalf("round %d: %d bytes, summary %q, waiting %q", round, carried.Size(), carried.ActiveTasksSummary, carried.WaitingForUser)
		}
		clk.Advance(cooldown)
	}
	if carried.Size() < BriefBytes-8 {
		t.Fatalf("the brief never reached its bound: %d bytes", carried.Size())
	}
}

func TestLegacyCutoverReplaysOnlyUniquePostWatermarkOwnerItems(t *testing.T) {
	t.Parallel()
	clk := newFakeClock()
	host := &fakeHost{
		hasMain: true,
		main:    SessionTarget{MachineID: "node-a", SessionID: "main-1"},
		tailItems: []proto.Item{
			{ID: "old_msg", Seq: 10, Role: "user", Kind: proto.KindText, Text: "Already seen before watermark"},
		},
	}
	d := New(Dependencies{Host: host, Clock: clk})

	if _, err := d.RequestRollover(t.Context(), "node-a", "main-1", Request{
		HandoffBrief: HandoffBrief{ActiveTasksSummary: "Active work"},
	}); err != nil {
		t.Fatalf("RequestRollover: %v", err)
	}
	host.tailItems = append(host.tailItems, []proto.Item{
		{ID: "asst_close", Seq: 11, Role: "assistant", Kind: proto.KindText, Text: "Final reply before cutover"},
		{ID: "user_late_1", Seq: 12, Role: "user", Kind: proto.KindText, Text: "User follow-up while turn closed"},
		{ID: "user_late_1", Seq: 12, Role: "user", Kind: proto.KindText, Text: "Repeated by the history reader"},
		{ID: "img_late", Seq: 14, Role: "user", Kind: proto.KindImage, Image: &proto.Image{Mime: "image/jpeg", Size: 5000, Data: "BASE64SECRET"}},
	}...)

	out := d.OnTurnEnded(t.Context(), "node-a", "main-1")
	if !out.Executed || out.Failed {
		t.Fatalf("unexpected cutover outcome: %+v", out)
	}
	if out.ReplayedCount != 2 || len(host.delivered) != 2 {
		t.Fatalf("ReplayedCount=%d delivered=%+v, want 2", out.ReplayedCount, host.delivered)
	}
	ids := map[string]int{}
	for i, m := range host.delivered {
		if host.deliveredTo[i] != "main-s2" {
			t.Fatalf("delivered to wrong session %q", host.deliveredTo[i])
		}
		if strings.Contains(m.Text, "BASE64SECRET") {
			t.Fatalf("binary image payload leaked into replayed message: %+v", m)
		}
		ids[m.ID]++
	}
	for _, wantID := range []string{"user_late_1", "img_late"} {
		if ids[wantID] != 1 {
			t.Errorf("message %q replay count = %d, want 1 (all=%v)", wantID, ids[wantID], ids)
		}
	}
	if ids["old_msg"] != 0 || ids["asst_close"] != 0 {
		t.Errorf("pre-watermark or assistant reply was unexpectedly replayed: %v", ids)
	}
}

func TestCooldownAntiDebounceAndForceOverride(t *testing.T) {
	t.Parallel()
	clk := newFakeClock()
	host := &fakeHost{
		hasMain: true,
		main:    SessionTarget{MachineID: "node-a", SessionID: "main-1"},
	}
	d := New(Dependencies{Host: host, Clock: clk})

	// First rollover succeeds.
	if _, err := d.RequestRollover(t.Context(), "node-a", "main-1", Request{HandoffBrief: HandoffBrief{ActiveTasksSummary: "First"}}); err != nil {
		t.Fatalf("first RequestRollover: %v", err)
	}
	if out := d.OnTurnEnded(t.Context(), "node-a", "main-1"); !out.Executed || out.Failed {
		t.Fatalf("first cutover: %+v", out)
	}

	// 5 minutes later: normal rollover refused by cooldown.
	clk.Advance(5 * time.Minute)
	if _, err := d.RequestRollover(t.Context(), "node-a", "main-s2", Request{HandoffBrief: HandoffBrief{ActiveTasksSummary: "Too soon"}}); err == nil || !strings.Contains(err.Error(), "cooldown") {
		t.Fatalf("expected cooldown refusal, got %v", err)
	}

	// Explicit force: true overrides cooldown.
	if _, err := d.RequestRollover(t.Context(), "node-a", "main-s2", Request{
		HandoffBrief: HandoffBrief{ActiveTasksSummary: "Forced rollover"},
		Force:        true,
	}); err != nil {
		t.Fatalf("forced RequestRollover: %v", err)
	}
	if out := d.OnTurnEnded(t.Context(), "node-a", "main-s2"); !out.Executed || out.Failed || out.NewSessionID != "main-s3" {
		t.Fatalf("forced cutover: %+v", out)
	}
	// Transitive cutover target check: main-1 -> main-s2 -> main-s3.
	if target, ok := d.CutoverTarget("main-1"); !ok || target != "main-s3" {
		t.Fatalf("transitive CutoverTarget(main-1) = %q, %v; want main-s3", target, ok)
	}

	// After full 15m cooldown passes, normal rollover is allowed again.
	clk.Advance(15 * time.Minute)
	if _, err := d.RequestRollover(t.Context(), "node-a", "main-s3", Request{HandoffBrief: HandoffBrief{ActiveTasksSummary: "After cooldown"}}); err != nil {
		t.Fatalf("post-cooldown RequestRollover: %v", err)
	}
}

func TestAFailedAutomaticSwitchKeepsMainAndWaitsTheCooldown(t *testing.T) {
	t.Parallel()
	clk := newFakeClock()
	host := &fakeHost{hasMain: true, main: SessionTarget{MachineID: "node-a", SessionID: "main-1", ContextWindow: 200_000}}
	d := New(Dependencies{Host: host, Clock: clk})

	// A failed switch must leave the original session intact.
	host.main.Status = proto.StatusIdle
	host.main.ContextTokens = 172_000
	host.cutoverErr = errors.New("runtime start unavailable")
	outFallback := d.OnTurnEnded(t.Context(), "node-a", "main-1")
	if !outFallback.Executed || !outFallback.Auto || !outFallback.Failed || host.main.SessionID != "main-1" {
		t.Fatalf("expected a failed switch with the original main intact, got %+v", outFallback)
	}

	// Within cooldown, hard watermark does not thrash.
	clk.Advance(5 * time.Minute)
	if outSkip := d.OnTurnEnded(t.Context(), "node-a", "main-1"); outSkip.Executed {
		t.Fatalf("hard watermark thrashed within cooldown: %+v", outSkip)
	}

	// After cooldown with healthy CreateAndSwitchMain -> automatic native rollover succeeds!
	clk.Advance(15 * time.Minute)
	host.cutoverErr = nil
	outAuto := d.OnTurnEnded(t.Context(), "node-a", "main-1")
	if !outAuto.Executed || !outAuto.Auto || outAuto.Failed || outAuto.NewSessionID != "main-s2" {
		t.Fatalf("expected automatic hard-watermark native rollover, got %+v", outAuto)
	}
}

func TestTurnsStandForTheContextWhenNoTokensAreReported(t *testing.T) {
	t.Parallel()
	host := &writingHost{fakeHost: &fakeHost{hasMain: true, main: SessionTarget{MachineID: "node-a", SessionID: "main-1", Status: proto.StatusIdle}}}
	d := New(Dependencies{Host: host, Clock: newFakeClock()})
	for range fullTurns - 1 {
		d.OnTurnEnded(t.Context(), "node-a", "main-1")
	}
	if len(host.asked) != 0 {
		t.Fatal("rolled over before a full context's turns")
	}
	d.OnTurnEnded(t.Context(), "node-a", "main-1")
	if p := d.State().Pending; len(host.asked) != 1 || p == nil || !strings.Contains(p.Reason, "30/30 turns") {
		t.Fatalf("asked %d times, pending %+v", len(host.asked), p)
	}
}

func TestLegacyDeliveryClaimFencesConcurrentInputAndSurvivesRestart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := newMemSeedStore()
	var book LegacyBook[string]
	if err := book.SaveSeed(ctx, st, "successor", "saved context"); err != nil {
		t.Fatal(err)
	}
	target := LegacyInputTarget{Machine: "box", Session: "successor"}
	input := map[string]any{"text": "next", "client_msg_id": "first"}
	first, err := book.prepareInput(ctx, st, target, input, time.UTC, nil)
	if err != nil || first.Text != "saved context\n\nnext" {
		t.Fatalf("first delivery = %+v, %v", first, err)
	}
	input["client_msg_id"] = "second"
	concurrent, err := book.prepareInput(ctx, st, target, input, time.UTC, nil)
	if err != nil || !concurrent.InFlight || concurrent.Prior != "client:first" {
		t.Fatalf("concurrent first input = %+v, %v", concurrent, err)
	}
	if err := book.settleInput(ctx, st, first, legacyUnconfirmed); err != nil {
		t.Fatal(err)
	}
	var restarted LegacyBook[string]
	resumed, err := restarted.prepareInput(ctx, st, target, input, time.UTC, nil)
	if err != nil || resumed.InFlight || resumed.Prior != "client:first" {
		t.Fatalf("claim after restart = %+v, %v", resumed, err)
	}
	if err := restarted.settleInput(ctx, st, resumed, legacyAccepted); err != nil {
		t.Fatal(err)
	}
	if third, err := restarted.prepareInput(ctx, st, target, input, time.UTC, nil); err != nil || third.pending() {
		t.Fatalf("acknowledged handoff reused = %+v, %v", third, err)
	}
}
