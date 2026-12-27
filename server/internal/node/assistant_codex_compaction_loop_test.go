package node

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// loopTurn starts a turn on a fake app-server's process running model, as the recorded loop did (#10278).
func loopTurn(t *testing.T, model string) (*Node, *assistantProc, *codexConn, *fakeAppServer) {
	t.Helper()
	n := codexTestNode(t)
	p, c, f := newFakeCodex(t, n, t.TempDir())
	p.id, c.threadID = testThread, testThread
	p.model = modelExecution{Model: model}
	n.procs[testThread] = p
	send := assistantRecoverySend
	t.Cleanup(func() { assistantRecoverySend = send })
	assistantRecoverySend = func(context.Context, *Node, *assistantProc, string, string, modelExecution) error {
		t.Error("a stopped compaction loop entered model recovery")
		return nil
	}
	codexEvent(t, c, "turn/started", map[string]any{"threadId": testThread, "turn": map[string]any{"id": "turn-1"}})
	return n, p, c, f
}

func codexEvent(t *testing.T, c *codexConn, method string, params map[string]any) {
	t.Helper()
	b, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	c.notification(method, b)
}

// compactThenRequest is one step of the turn: Codex compacts (the item, then its usage reset), then the next request
// reports how much it sent.
func compactThenRequest(t *testing.T, c *codexConn, turn string, sequence, input int64) {
	t.Helper()
	codexEvent(t, c, "item/completed", map[string]any{"threadId": testThread, "turnId": turn,
		"item": map[string]any{"type": "contextCompaction", "id": fmt.Sprint(sequence)}})
	codexEvent(t, c, "thread/compacted", map[string]any{"threadId": testThread, "turnId": turn})
	codexUsageEvent(t, c, turn, (sequence-1)*200000, 0)
	codexUsageEvent(t, c, turn, sequence*200000, input)
}

func codexUsageEvent(t *testing.T, c *codexConn, turn string, total, input int64) {
	t.Helper()
	codexEvent(t, c, "thread/tokenUsage/updated", map[string]any{"threadId": testThread, "turnId": turn,
		"tokenUsage": map[string]any{"total": map[string]any{"totalTokens": total},
			"last": map[string]any{"inputTokens": input}, "modelContextWindow": 124518}})
}

// loopStop is the reason the loop has decided to stop the turn with, "" while it has not: noteRequest decides it
// within the notification, before its interrupt goes out on a goroutine of its own.
func loopStop(c *codexConn) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loop.stop
}

func waitInterrupt(t *testing.T, f *fakeAppServer) {
	t.Helper()
	waitFor(t, "the loop's turn/interrupt", func() bool { return len(f.sent("turn/interrupt")) > 0 })
}

// The recorded loop: each request after a compaction was 166–173k tokens against a 124,518-token window. The second
// such compaction stops the turn, which ends as the user's to act on, with the reason in their language.
func TestCodexCompactionLoopStopsTheTurn(t *testing.T) {
	_, p, c, f := loopTurn(t, "small-131k")
	compactThenRequest(t, c, "turn-1", 1, 173247)
	if loopStop(c) != "" || len(f.sent("turn/interrupt")) > 0 {
		t.Fatal("one compaction that fell short stopped the turn")
	}
	compactThenRequest(t, c, "turn-1", 2, 170533)
	if loopStop(c) == "" {
		t.Fatal("two compactions in a row that made no room did not stop the turn")
	}
	waitInterrupt(t, f)
	codexEvent(t, c, "turn/completed", map[string]any{"threadId": testThread, "turn": map[string]any{"id": "turn-1", "status": "interrupted"}})
	p.mu.Lock()
	defer p.mu.Unlock()
	want := i18n.T(i18n.Default, "node-codex-assistant.compaction_loop_stopped")
	if p.turnError != want || p.turnErrorKind != proto.TurnErrorUser || p.busy {
		t.Fatalf("turn error %q kind %q busy %v, want %q, %q and idle", p.turnError, p.turnErrorKind, p.busy, want, proto.TurnErrorUser)
	}
}

// A compaction that makes room changes nothing, and one that fell short followed by one that worked starts the count
// again. The next turn counts afresh.
func TestCodexCompactionThatMakesRoomGoesOn(t *testing.T) {
	_, p, c, f := loopTurn(t, "small-131k")
	compactThenRequest(t, c, "turn-1", 1, 30000)
	compactThenRequest(t, c, "turn-1", 2, 120000) // 96% of the window: no room
	compactThenRequest(t, c, "turn-1", 3, 40000)  // room again
	compactThenRequest(t, c, "turn-1", 4, 118000) // 95%: one in a row only
	codexEvent(t, c, "turn/completed", map[string]any{"threadId": testThread, "turn": map[string]any{"id": "turn-1", "status": "completed"}})
	codexEvent(t, c, "turn/started", map[string]any{"threadId": testThread, "turn": map[string]any{"id": "turn-2"}})
	compactThenRequest(t, c, "turn-2", 5, 119000) // the new turn's first
	// The decision is made within each notification, and no interrupt goes out without one.
	if stop := loopStop(c); stop != "" || len(f.sent("turn/interrupt")) > 0 {
		t.Fatalf("a turn whose compactions made room is stopped: %q", stop)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.turnError != "" {
		t.Fatalf("turn error %q", p.turnError)
	}
}

func TestCodexIdleCompactionAdvancesContextOnce(t *testing.T) {
	n := codexTestNode(t)
	p, c, app := newFakeCodex(t, n, t.TempDir())
	p.id, c.threadID = testThread, testThread
	p.model.Model, c.speedModel = "turn-model", "thread-default"
	n.procs[testThread] = p
	row := proto.Session{}
	harness.StartContext(&row, testThread, nil)
	p.liveContext = row.Facets
	turn := func(method, id string) {
		t.Helper()
		codexEvent(t, c, method, map[string]any{"threadId": testThread,
			"turn": map[string]string{"id": id, "status": "completed"}})
	}
	compact := func(method, id string) {
		t.Helper()
		codexEvent(t, c, method, map[string]any{"threadId": testThread, "turnId": id,
			"item": map[string]string{"id": id + "-item", "type": "contextCompaction"}})
	}
	check := func(cycle int, used *int64, progress string) {
		t.Helper()
		p.mu.Lock()
		o := *p.liveContext.NativeContext
		p.mu.Unlock()
		st, _ := n.state.Get(testThread)
		if o.Cycle != cycle || o.NativeModel != "turn-model" ||
			(used == nil) != (o.UsedTokens == nil) || used != nil && *used != *o.UsedTokens {
			t.Fatalf("context = %+v, want turn-model at cycle %d with usage %v", o, cycle, used)
		}
		if progress != "" && (st.Compaction == nil || st.Compaction.State != progress) {
			t.Fatalf("compaction = %+v, want %s", st.Compaction, progress)
		}
	}

	turn("turn/started", "owner-turn")
	codexUsageEvent(t, c, "owner-turn", 100000, 90000)
	turn("turn/completed", "owner-turn")
	if err := n.compactAssistantProc(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if sent := app.sent("thread/compact/start"); len(sent) != 1 {
		t.Fatalf("native compact calls = %d, want 1", len(sent))
	}
	compact("thread/compacted", "owner-turn")
	compact("item/completed", "unbound-turn")
	check(0, proto.Int64(90000), proto.CompactionRunning)

	turn("turn/started", "compact-turn")
	compact("item/started", "compact-turn")
	codexUsageEvent(t, c, "compact-turn", 100000, 90000)
	codexUsageEvent(t, c, "compact-turn", 100512, 512)
	codexUsageEvent(t, c, "compact-turn", 100512, 0)
	compact("item/completed", "compact-turn")
	check(1, nil, proto.CompactionDone)
	st, _ := n.state.Get(testThread)
	compact("thread/compacted", "compact-turn")
	turn("turn/completed", "compact-turn")
	compact("item/completed", "compact-turn")
	codexUsageEvent(t, c, "owner-turn", 160000, 95000)
	check(1, nil, proto.CompactionDone)
	if after, _ := n.state.Get(testThread); st.RecoveryPending == "" || after.RecoveryPending != st.RecoveryPending {
		t.Fatal("the same native compaction recorded another recovery checkpoint")
	}

	if err := n.compactAssistantProc(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	turn("turn/started", "no-compaction")
	turn("turn/completed", "no-compaction")
	compact("item/completed", "no-compaction")
	check(1, nil, proto.CompactionDone)
	turn("turn/started", "next-owner-turn")
	codexUsageEvent(t, c, "next-owner-turn", 110000, 20000)
	check(1, proto.Int64(20000), "")
}

// A request's usage with no compaction before it is not counted, however large: Codex compacts when it needs to.
func TestCodexLargeRequestWithoutCompactionIsNotALoop(t *testing.T) {
	_, _, c, f := loopTurn(t, "small-131k")
	for i := 0; i < 3; i++ {
		codexEvent(t, c, "thread/tokenUsage/updated", map[string]any{"threadId": testThread, "turnId": "turn-1",
			"tokenUsage": map[string]any{"last": map[string]any{"inputTokens": 123000}, "modelContextWindow": 124518}})
	}
	if loopStop(c) != "" || len(f.sent("turn/interrupt")) > 0 {
		t.Fatal("requests without a compaction were taken for a loop")
	}
}
