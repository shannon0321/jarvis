package harness

import "testing"

func TestWatchStartsAtTailAndBoundsCursorReplay(t *testing.T) {
	const tail = 6000
	since, reset := WatchStart(0, tail, "", "generation")
	if since != tail || reset {
		t.Fatalf("first watch = %d, reset %v", since, reset)
	}
	if !ReplayWatch(since, tail, reset, func(int, bool) (int, bool) {
		t.Fatal("a first watch tried to replay the conversation")
		return 0, false
	}) {
		t.Fatal("empty replay failed")
	}
	since, reset = WatchStart(5998, tail, "generation", "generation")
	count := 0
	ReplayWatch(since, tail, reset, func(after int, final bool) (int, bool) {
		count++
		if after != 5998 || final {
			t.Fatalf("unexpected resume: after %d, final %v", after, final)
		}
		return tail, true
	})
	if count != 1 {
		t.Fatalf("short reconnect used %d pages", count)
	}
	since, reset = WatchStart(90, tail, "previous", "generation")
	if since != 0 || !reset {
		t.Fatalf("rewritten watch = %d, reset %v", since, reset)
	}
	count = 0
	ReplayWatch(since, tail, reset, func(after int, final bool) (int, bool) {
		if after != count*500 || final != (count == 7) {
			t.Fatalf("replay page %d: after %d, final %v", count, after, final)
		}
		count++
		return after + 500, true
	})
	if count != 8 {
		t.Fatalf("long reconnect used %d pages", count)
	}
}
