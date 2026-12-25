package rowsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// bench drives a Domain without its loop: step runs what is due at the fake time.
type bench struct {
	t       *testing.T
	d       *Domain
	now     time.Time
	rows    map[string]string
	next    time.Time
	renders int
	took    time.Duration
	hub     map[string]string
	digest  int
	puts    []assistantwire.RowsPut
	err     error
	refuse  bool
	lost    bool
	logs    []string
}

func (b *bench) Now() time.Time                       { return b.now }
func (b *bench) After(time.Duration) <-chan time.Time { return nil }

func (b *bench) source(context.Context) ([]proto.Row, time.Time, error) {
	b.renders++
	b.now = b.now.Add(b.took)
	var out []proto.Row
	for id, body := range b.rows {
		out = append(out, proto.Row{ID: id, Row: json.RawMessage(body)})
	}
	return out, b.next, nil
}

func (b *bench) put(_ context.Context, p assistantwire.RowsPut) (assistantwire.RowsPutResult, error) {
	b.puts = append(b.puts, p)
	switch {
	case b.err != nil:
		return assistantwire.RowsPutResult{}, b.err
	case b.refuse:
		return assistantwire.RowsPutResult{Refused: true}, nil
	case !p.Full && (b.lost || p.Base != fmt.Sprint("d", b.digest)):
		b.lost = false
		return assistantwire.RowsPutResult{NeedFull: true}, nil
	}
	if p.Full && p.Part == 0 {
		b.hub = map[string]string{}
	}
	for _, r := range p.Rows {
		b.hub[r.ID] = string(r.Row)
	}
	for _, id := range p.Gone {
		delete(b.hub, id)
	}
	if p.More {
		return assistantwire.RowsPutResult{}, nil
	}
	b.digest++
	return assistantwire.RowsPutResult{Digest: fmt.Sprint("d", b.digest)}, nil
}

func newBench(t *testing.T) *bench {
	b := &bench{t: t, now: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), rows: map[string]string{"a": `{"v":1}`, "b": `{"v":1}`}}
	b.d = New(Dependencies{Put: b.put, Clock: b, Logf: func(f string, a ...any) { b.logs = append(b.logs, fmt.Sprintf(f, a...)) }})
	b.d.Add(proto.RowsTodo, b.source)
	return b
}

// step runs until nothing is due, and says how long until something is.
func (b *bench) step() time.Duration {
	for range 100 {
		name, wait := b.d.ready()
		if name == "" {
			return wait
		}
		b.d.flush(context.Background(), name)
	}
	b.t.Fatal("it never rests")
	return 0
}

func (b *bench) same(when string) {
	b.t.Helper()
	if !maps.Equal(b.hub, b.rows) {
		b.t.Fatalf("%s: the hub has %v, the manager %v", when, b.hub, b.rows)
	}
}

func TestAWholeSetGoesOnceThenOnlyWhatChanged(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.d.Changed(proto.RowsTodo)
	if b.step(); len(b.puts) != 0 {
		t.Fatal("sent before there was a connection")
	}
	b.d.Connected()
	b.step()
	b.same("connected")
	b.rows["a"], b.rows["c"] = `{"v":2}`, `{"v":1}`
	delete(b.rows, "b")
	for range 5 {
		b.d.Changed(proto.RowsTodo)
	}
	b.step()
	b.same("changed")
	if p := b.puts[1]; len(b.puts) != 2 || p.Full || len(p.Rows) != 2 || len(p.Gone) != 1 || b.renders != 2 {
		t.Fatalf("five changes rendered %d times and sent %+v", b.renders, b.puts[1:])
	}
	b.d.Changed(proto.RowsTodo)
	if b.step(); len(b.puts) != 2 {
		t.Fatalf("nothing changed, yet %+v was sent", b.puts[2:])
	}
}

func TestAHubThatLostTheSetGetsItWhole(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.d.Connected()
	b.step()
	b.lost, b.hub = true, nil
	b.rows["a"] = `{"v":2}`
	b.d.Changed(proto.RowsTodo)
	b.step()
	b.same("after need_full")
	b.hub = nil
	b.d.Connected()
	b.step()
	b.same("after a reconnect")
}

func TestALargeSetGoesInParts(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	for i := range 6 {
		b.rows[fmt.Sprint(i)] = `{"v":"` + strings.Repeat("x", assistantwire.RowsPartBytes/3) + `"}`
	}
	b.d.Connected()
	b.step()
	b.same("whole")
	for i, p := range b.puts {
		if !p.Full || p.Part != i || p.More != (i < len(b.puts)-1) || p.Base != "" {
			t.Fatalf("part %d of %d: %+v", i, len(b.puts), p)
		}
	}
	first := len(b.puts)
	if first < 2 {
		t.Fatal("the set went as one message")
	}
	for i := range 6 {
		b.rows[fmt.Sprint(i)] = `{"w":"` + strings.Repeat("y", assistantwire.RowsPartBytes/3) + `"}`
	}
	delete(b.rows, "b")
	b.d.Changed(proto.RowsTodo)
	b.step()
	b.same("a large change")
	if len(b.puts)-first < 2 {
		t.Fatal("the change went as one message")
	}
}

func TestFailedMessagesAreRetriedThenGivenUp(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.d.Connected()
	b.step()
	b.err = errors.New("offline")
	b.rows["a"] = `{"v":2}`
	b.d.Changed(proto.RowsTodo)
	tries := len(b.puts)
	var waited time.Duration
	for {
		wait := b.step()
		b.d.Changed(proto.RowsTodo) // more changes do not hurry it
		if next := b.step(); wait > 0 && next != wait {
			t.Fatalf("a change moved the next try from %v to %v", wait, next)
		}
		if wait == 0 {
			break
		}
		waited += wait
		b.now = b.now.Add(wait)
	}
	if n := len(b.puts) - tries; n != retries+1 || waited < time.Minute {
		t.Fatalf("%d tries over %v, want %d and then rest", n, waited, retries+1)
	}
	if len(b.logs) != 2 {
		t.Fatalf("logged %q, want the first failure and the end", b.logs)
	}
	b.err = nil
	b.d.Connected()
	b.step()
	b.same("the hub is back")
}

func TestAHubWithoutRowsIsAskedOncePerConnection(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.err = &rpc.Error{Code: bus.CodeUnknownMethod}
	b.d.Connected()
	b.step()
	b.d.Changed(proto.RowsTodo)
	b.step()
	if len(b.puts) != 1 || b.renders != 1 || len(b.logs) != 0 {
		t.Fatalf("%d messages, %d renders, logs %q", len(b.puts), b.renders, b.logs)
	}
	b.err = nil
	b.d.Connected()
	b.step()
	b.same("a newer hub")
}

func TestARefusedSetWaitsUntilItIsSmaller(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.refuse = true
	b.d.Connected()
	b.step()
	b.rows["c"] = `{"v":1}`
	b.d.Changed(proto.RowsTodo)
	if b.step(); len(b.puts) != 1 {
		t.Fatal("a larger set was offered again")
	}
	b.refuse = false
	b.rows = map[string]string{"a": `{"v":1}`}
	b.d.Changed(proto.RowsTodo)
	b.step()
	b.same("smaller")
}

func TestRowsThatChangeByThemselvesAreRenderedThen(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.next = b.now.Add(time.Hour)
	b.d.Connected()
	if wait := b.step(); wait != time.Hour {
		t.Fatalf("the next render is in %v, want an hour", wait)
	}
	b.now, b.next = b.next, time.Time{}
	delete(b.rows, "a")
	b.step()
	b.same("the request expired")
}

func TestASlowRenderRestsAsLongAsItTook(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.took = 600 * time.Millisecond
	b.d.Connected()
	b.step()
	b.d.Changed(proto.RowsTodo)
	if wait := b.step(); wait != b.took {
		t.Fatalf("the next render is in %v, want %v", wait, b.took)
	}
}

func TestRunSendsAndEnds(t *testing.T) {
	t.Parallel()
	sent := make(chan struct{}, 1)
	d := New(Dependencies{Put: func(context.Context, assistantwire.RowsPut) (assistantwire.RowsPutResult, error) {
		sent <- struct{}{}
		return assistantwire.RowsPutResult{Digest: "d"}, nil
	}})
	d.Add(proto.RowsTodo, func(context.Context) ([]proto.Row, time.Time, error) { return nil, time.Time{}, nil })
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { d.Run(ctx); close(ended) }()
	d.Connected()
	<-sent
	cancel()
	<-ended
}
