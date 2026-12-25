package external

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The read order: threads with a turn running or a request waiting first, then by when each was last read, never read
// first; a read cut short does not count as read, but goes behind threads not asked; the loaded list's order breaks
// ties.
func TestCodexReadOrder(t *testing.T) {
	t.Parallel()
	at := time.Unix(1, 0)
	states := map[string]loadedReadState{
		"working":  {read: at},
		"blocked":  {read: at.Add(-time.Minute)},
		"done-old": {read: at.Add(-time.Hour)},
		"done-new": {read: at},
		"cut-once": {cut: at.Add(-time.Second)},
	}
	status := map[string]string{"working": proto.StatusWorking, "blocked": proto.StatusBlocked}
	reads := []string{"done-new", "never-a", "working", "done-old", "cut-once", "never-b", "blocked"}
	OrderReads(reads, func(id string) ReadPriority {
		state := states[id]
		return ReadPriority{Status: status[id], Read: state.read, Cut: state.cut}
	})
	want := []string{"blocked", "working", "never-a", "never-b", "cut-once", "done-old", "done-new"}
	if !slices.Equal(reads, want) {
		t.Fatalf("order = %v, want %v", reads, want)
	}
}

type inventoryTestClock struct{ at time.Time }

func (c inventoryTestClock) Now() time.Time { return c.at }
func (c inventoryTestClock) WithTimeout(ctx context.Context, duration time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, duration)
}

type inventoryTestReader map[string]ThreadRead

func (r inventoryTestReader) ReadThread(_ context.Context, id string) (appserver.Thread, error) {
	read := r[id]
	return read.Thread, read.Err
}

func TestCodexLoadedInventoryTracksTimeoutsAndEphemeralThreads(t *testing.T) {
	t.Parallel()
	const a = "11111111-1111-4111-8111-111111111111"
	const b = "22222222-2222-4222-8222-222222222222"
	ids := []string{a, a, b}
	at := time.Unix(200, 0)
	idle := func(string) string { return proto.StatusDone }
	var inventory LoadedInventory
	reads := inventoryTestReader{a: {Err: context.DeadlineExceeded}, b: {Thread: appserver.Thread{ID: b, Ephemeral: true}}}
	first := inventory.Read(t.Context(), reads, inventoryTestClock{at}, inventory.Plan(ids, at, idle), ReadWait)
	if first.Reads != 2 || first.TimedOut != 1 || len(first.Threads) != 0 || !slices.Equal(first.Retained, []string{a}) {
		t.Fatalf("first refresh = %+v", first)
	}
	second := inventory.Read(t.Context(), reads, inventoryTestClock{at}, inventory.Plan(ids, at, idle), ReadWait)
	if second.Reads != 0 || second.Waiting != 1 || second.Ephemeral != 1 {
		t.Fatalf("second refresh = %+v", second)
	}
	at = at.Add(time.Minute)
	reads[a] = ThreadRead{Thread: appserver.Thread{ID: a}}
	third := inventory.Read(t.Context(), reads, inventoryTestClock{at}, inventory.Plan([]string{a}, at, idle), ReadWait)
	if len(third.Threads) != 1 || third.Threads[0].ID != a || len(inventory.seen) != 1 {
		t.Fatalf("after timeout and unload: snapshot %+v, state %v", third, inventory.seen)
	}
	if again := inventory.Plan(ids, at, idle); !slices.Contains(again.reads, b) {
		t.Fatalf("reloaded background thread was skipped: %+v", again)
	}
}
