package agy

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// held adds a generation charged size bytes to the cache as its most recently read entry.
func (r *Reader) held(t *testing.T, id string, size int64, used time.Time) {
	t.Helper()
	g := &generation{ref: Ref{Root: "/data", Conversation: id}, bytes: size}
	g.used.Store(used.UnixNano())
	r.mu.Lock()
	r.cache[g.ref] = r.lru.PushFront(g)
	r.mu.Unlock()
}

func TestTheByteCeilingChargesRetainedBodies(t *testing.T) {
	t.Parallel()
	g := generation{projection: &Projection{items: []proto.Item{{Text: "original"}}}}
	step := &agyStep{Content: strings.Repeat("body", 1000)}
	g.full.fold.steps = []agyStep{*step}
	g.effective = g.full.fold.steps
	before := g.retainedBytes()
	g.full.length = 1 << 30
	if g.retainedBytes() != before {
		t.Fatal("export length changed the heap charge")
	}
	g.full.fold.steps[0].stripBody()
	if got := before - g.retainedBytes(); got != int64(len(step.Content)) {
		t.Fatalf("stripping released %d charged bytes, want %d", got, len(step.Content))
	}
	before = g.retainedBytes()
	g.projection.items[0].Text += step.Content
	if got := g.retainedBytes() - before; got != int64(len(step.Content)) {
		t.Fatalf("projected text added %d charged bytes, want %d", got, len(step.Content))
	}
}

func (r *Reader) kept() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ids []string
	for e := r.lru.Front(); e != nil; e = e.Next() {
		ids = append(ids, e.Value.(*generation).ref.Conversation)
	}
	return ids
}

func (r *Reader) stopSweep() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sweep != nil {
		r.sweep.Stop()
		r.sweep = nil
	}
}

func TestTheReaderKeepsAtMostItsCountOfConversations(t *testing.T) {
	r := New(Dependencies{Clock: testClock{}})
	t.Cleanup(r.stopSweep)
	now := testClock{}.Now()
	for i := range maxGenerations + 3 {
		r.held(t, fmt.Sprint("c", i), 1, now)
	}
	r.mu.Lock()
	r.trimLocked(now)
	r.mu.Unlock()
	kept := r.kept()
	if len(kept) != maxGenerations || kept[0] != fmt.Sprint("c", maxGenerations+2) || kept[len(kept)-1] != "c3" {
		t.Fatalf("kept %d, from %s to %s", len(kept), kept[0], kept[len(kept)-1])
	}
}

// Even a single oversized body must be released after serving the request.
func TestTheReaderKeepsWithinItsByteCeiling(t *testing.T) {
	r := New(Dependencies{Clock: testClock{}})
	t.Cleanup(r.stopSweep)
	now := testClock{}.Now()
	r.held(t, "old", maxGenerationBytes/2, now)
	r.held(t, "middle", maxGenerationBytes/2, now)
	r.held(t, "new", 1, now)
	r.mu.Lock()
	r.trimLocked(now)
	r.mu.Unlock()
	if kept := r.kept(); len(kept) != 2 || kept[0] != "new" || kept[1] != "middle" {
		t.Fatalf("kept %v", kept)
	}
	r.held(t, "huge", 2*maxGenerationBytes, now)
	r.mu.Lock()
	r.trimLocked(now)
	r.mu.Unlock()
	if kept := r.kept(); len(kept) != 0 {
		t.Fatalf("kept %v", kept)
	}
}

// A conversation nothing has read for generationIdle is let go, also when the reader is not read at all: the sweep
// does it then. One read since stays.
func TestTheReaderLetsGoOfConversationsNothingReads(t *testing.T) {
	r := New(Dependencies{Clock: testClock{}})
	t.Cleanup(r.stopSweep)
	start := testClock{}.Now()
	r.held(t, "idle", 1, start)
	r.held(t, "read", 1, start.Add(generationIdle/2))
	r.mu.Lock()
	r.trimLocked(start.Add(generationIdle - time.Second))
	armed := r.sweep != nil
	r.mu.Unlock()
	if kept := r.kept(); len(kept) != 2 || !armed {
		t.Fatalf("kept %v before either was idle, sweep armed %v", kept, armed)
	}
	r.mu.Lock()
	r.sweep.Stop()
	r.sweep = nil
	r.trimLocked(start.Add(generationIdle))
	r.mu.Unlock()
	if kept := r.kept(); len(kept) != 1 || kept[0] != "read" {
		t.Fatalf("kept %v", kept)
	}
	r.clock = laterClock{start.Add(2 * generationIdle)}
	r.stopSweep()
	r.swept()
	r.mu.Lock()
	armed = r.sweep != nil
	r.mu.Unlock()
	if kept := r.kept(); len(kept) != 0 || armed {
		t.Fatalf("the sweep kept %v, armed again %v", kept, armed)
	}
}

type laterClock struct{ at time.Time }

func (c laterClock) Now() time.Time { return c.at }
