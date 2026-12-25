package supervision

import (
	"context"
	"sync"
	"testing"
)

// A stop is told with all its worker said last: read once per stop, for stops only, together and without the lock.
func TestAPendingStopGetsItsWorkersWholeReply(t *testing.T) {
	t.Parallel()
	var queue Queue[testQueuedSignal]
	var mu sync.Mutex
	queue.Init()
	admit := func(g testQueuedSignal) {
		queue.AdmitLocked(nil, g, false, func(func(map[string]testQueuedSignal)) {})
	}
	stop := func(todo, session, detail string) testQueuedSignal {
		return testQueuedSignal{Todo: todo, Kind: "worker_stopped", Key: "turn-1", Machine: "box", Session: session, Detail: detail}
	}
	admit(stop("read", "s1", "The first words…"))
	admit(stop("offline", "s2", "Its first words…"))
	extension := stop("extension", "s3", "An extension wrote this")
	extension.Whole = true
	admit(extension)
	admit(testQueuedSignal{Todo: "check", Kind: "check_due", Key: "at", Session: "s4", Detail: "Look again"})
	handoff := stop("handoff", "s5", "")
	handoff.Handoff = true
	admit(handoff)

	reads := map[string]int{}
	var both sync.WaitGroup
	both.Add(2) // the two reads are under way at once, and the lock is free meanwhile
	read := func(_ context.Context, stop Signal) Reply {
		mu.Lock()
		reads[stop.Machine+"/"+stop.Session]++
		first := len(reads) < 3 && reads["box/"+stop.Session] == 1
		mu.Unlock()
		if first {
			both.Done()
			both.Wait()
		}
		if stop.Session == "s1" {
			return Reply{Text: "The first words and everything after them.", Link: "/s/box/s1?at=reply"}
		}
		return Reply{}
	}
	queue.ReadReplies(t.Context(), &mu, read)
	if len(reads) != 2 || reads["box/s1"] != 1 || reads["box/s2"] != 1 {
		t.Fatalf("read %v, want the two stops once each", reads)
	}
	for id, want := range map[string]string{"read|worker_stopped": "The first words and everything after them.", "offline|worker_stopped": "Its first words…",
		"extension|worker_stopped": "An extension wrote this", "check|check_due": "Look again"} {
		if got := queue.Pending[id]; got.Detail != want || got.Whole != (want != "Its first words…" && want != "Look again") || (got.ReplyLink != "") != (id == "read|worker_stopped") {
			t.Errorf("%s: %q whole=%v at %q, want %q", id, got.Detail, got.Whole, got.ReplyLink, want)
		}
	}

	// The session list raises the same stop again until it is told, with its first words. A reply once read stays, with
	// its place; one that could not be read is asked for again.
	admit(stop("read", "s1", "The first words…"))
	queue.ReadReplies(t.Context(), &mu, read)
	if got := queue.Pending["read|worker_stopped"]; !got.Whole || got.Detail != "The first words and everything after them." || got.ReplyLink != "/s/box/s1?at=reply" || reads["box/s1"] != 1 || reads["box/s2"] != 2 {
		t.Fatalf("after the same stop was raised again: %q whole=%v, reads %v", got.Detail, got.Whole, reads)
	}
}

// A stop replaced or taken while its reply was read keeps out of the way: the text belongs to the stop it was read for.
func TestAReplyReadForAReplacedStopIsDropped(t *testing.T) {
	t.Parallel()
	var queue Queue[testQueuedSignal]
	var mu sync.Mutex
	queue.Init()
	discard := func(func(map[string]testQueuedSignal)) {}
	stop := testQueuedSignal{Todo: "task", Kind: "worker_stopped", Key: "turn-1", Machine: "box", Session: "s1", Detail: "first turn…"}
	taken := testQueuedSignal{Todo: "taken", Kind: "worker_stopped", Key: "turn-1", Machine: "box", Session: "s2", Detail: "taken…"}
	queue.AdmitLocked(nil, stop, false, discard)
	queue.AdmitLocked(nil, taken, false, discard)
	queue.ReadReplies(t.Context(), &mu, func(_ context.Context, stopped Signal) Reply {
		mu.Lock()
		defer mu.Unlock()
		if stopped.Session == "s1" {
			later := stop
			later.Key, later.Detail = "turn-2", "second turn…"
			queue.AdmitLocked(nil, later, false, discard)
		} else {
			delete(queue.Pending, taken.QueueID())
		}
		return Reply{Text: "all of the first turn", Link: "/s/box/s1?at=first"}
	})
	if got := queue.Pending[stop.QueueID()]; got.Key != "turn-2" || got.Detail != "second turn…" || got.Whole || got.ReplyLink != "" || len(queue.Pending) != 1 {
		t.Fatalf("pending %+v", queue.Pending)
	}
}

// One too long to be had whole, and that of a worker whose supervisor Agent reports, are told with their place alone.
func TestAReplyThatIsNotToldWholeStillHasItsPlace(t *testing.T) {
	t.Parallel()
	var queue Queue[testQueuedSignal]
	var mu sync.Mutex
	queue.Init()
	long := testQueuedSignal{Todo: "long", Kind: "worker_stopped", Key: "turn-1", Machine: "box", Session: "s1", Detail: "A long design…"}
	closeout := testQueuedSignal{Todo: "task", Kind: MainCloseout, Key: "checked"}
	for _, g := range []testQueuedSignal{long, closeout} {
		queue.AdmitLocked(nil, g, false, func(func(map[string]testQueuedSignal)) {})
	}
	reads := map[string]int{}
	for range 2 {
		queue.ReadReplies(t.Context(), &mu, func(_ context.Context, g Signal) Reply {
			mu.Lock()
			defer mu.Unlock()
			reads[g.Kind]++
			if g.Kind == MainCloseout {
				return Reply{Text: "The whole audit", Link: "/s/box/worker?at=audit"}
			}
			return Reply{Link: "/s/box/s1?at=design"}
		})
	}
	if got := queue.Pending[long.QueueID()]; got.ReplyLink != "/s/box/s1?at=design" || got.Detail != "A long design…" || got.Whole {
		t.Errorf("a reply in part: %+v", got)
	}
	if got := queue.Pending[closeout.QueueID()]; got.ReplyLink != "/s/box/worker?at=audit" || got.Detail != "" || got.Whole || reads[MainCloseout] != 1 {
		t.Errorf("a closeout: %+v after %d reads", got, reads[MainCloseout])
	}
}
