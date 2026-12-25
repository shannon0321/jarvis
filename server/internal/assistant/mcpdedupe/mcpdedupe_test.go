package mcpdedupe

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A call re-asked by a new host joins the run under way, then gets its result; another machine's same attempt is its own.
func TestReaskedCallIsAnsweredOnce(t *testing.T) {
	var runs atomic.Int32
	release := make(chan struct{})
	call := func() proto.ToolResult { runs.Add(1); <-release; return proto.TextResult("sent", false) }
	var wg sync.WaitGroup
	got := make([]proto.ToolResult, 2)
	wg.Go(func() { got[0] = Do(context.Background(), "m1", "attempt-a1", false, call) })
	time.Sleep(20 * time.Millisecond)
	wg.Go(func() { got[1] = Do(context.Background(), "m1", "attempt-a1", true, call) })
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	if runs.Load() != 1 || got[1].Content[0].Text != "sent" {
		t.Fatalf("runs %d, repeat %+v", runs.Load(), got[1])
	}
	if r := Do(context.Background(), "m1", "attempt-a1", true, call); r.Content[0].Text != "sent" || runs.Load() != 1 {
		t.Fatalf("a finished call ran again: %d %+v", runs.Load(), r)
	}
	if Do(context.Background(), "m2", "attempt-a1", false, func() proto.ToolResult { return proto.TextResult("other", false) }).Content[0].Text != "other" {
		t.Fatal("another machine's attempt shared the record")
	}
}

// An attempt the record does not have, which its node says was sent before, is not run again: it may have run.
func TestUnknownPriorAttemptIsNotRunAgain(t *testing.T) {
	r := Do(context.Background(), "m1", "attempt-unknown", true, func() proto.ToolResult {
		t.Fatal("ran a call that may have run already")
		return proto.ToolResult{}
	})
	if !r.IsError || r.Content[0].Text != Uncertain {
		t.Fatalf("got %+v", r)
	}
	if r := Do(context.Background(), "m1", "", true, func() proto.ToolResult { return proto.TextResult("legacy", false) }); r.Content[0].Text != "legacy" {
		t.Fatalf("an older node's call did not run: %+v", r)
	}
}

func TestPruneBoundsTheRecord(t *testing.T) {
	defer func(k time.Duration, m int) { keep, most = k, m }(keep, most)
	keep, most = time.Hour, 2
	for _, a := range []string{"p1", "p2", "p3"} {
		Do(context.Background(), "prune", a, false, func() proto.ToolResult { return proto.TextResult(a, false) })
	}
	Do(context.Background(), "prune", "p4", false, func() proto.ToolResult { return proto.TextResult("", false) })
	mu.Lock()
	defer mu.Unlock()
	if len(calls) > most+1 {
		t.Fatalf("the record holds %d calls", len(calls))
	}
}

// A call cut off with its node's connection keeps no answer: its repeat is told it may have run, never the cut result.
func TestCutCallKeepsNoAnswer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	got := Do(ctx, "m1", "attempt-cut", false, func() proto.ToolResult {
		cancel()
		return proto.TextResult("context canceled", true)
	})
	if got.Content[0].Text != "context canceled" {
		t.Fatalf("got %+v", got)
	}
	if r := Do(context.Background(), "m1", "attempt-cut", true, func() proto.ToolResult {
		t.Fatal("ran a call that may have run already")
		return proto.ToolResult{}
	}); r.Content[0].Text != Uncertain {
		t.Fatalf("the repeat got the cut result: %+v", r)
	}
}
