package agy

import (
	"context"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// A read under a watch that saw no change since the last read answers with that read's generation without touching a
// file: the export grows on disk unseen, and the projection stays. Once the watch counts a change, the next read has it.
func TestAReadUnderAQuietWatchReusesTheGeneration(t *testing.T) {
	t.Parallel()
	ref := Ref{t.TempDir(), agyTestID}
	file := agyTestFile(t, ref.Root, ref.Conversation, agyParseLine(0, "USER_INPUT", "DONE", stamp, "first"))
	r := New(Dependencies{Clock: testClock{}})
	mark := &watchMark{}
	mark.changes.Store(1)
	r.watch(ref, mark)
	first := readFixture(t, r, ref)
	appendFixture(t, file, agyParseLine(1, "PLANNER_RESPONSE", "DONE", stamp, "second"))
	if again := readFixture(t, r, ref); again != first {
		t.Fatal("a read with no change seen by the watch went to the disk")
	}
	mark.changes.Add(1)
	if grown := readFixture(t, r, ref); grown == first || grown.Seq() <= first.Seq() {
		t.Fatalf("a read after the watch saw a change kept seq %d", first.Seq())
	}
}

func TestPollSeesAnAppendBeforeTheWatchReportsIt(t *testing.T) {
	t.Parallel()
	ref := Ref{t.TempDir(), agyTestID}
	file := agyTestFile(t, ref.Root, ref.Conversation, agyParseLine(0, "USER_INPUT", "DONE", stamp, "first"))
	r := New(Dependencies{Clock: testClock{}})
	t.Cleanup(r.stopSweep)
	mark := &watchMark{}
	mark.changes.Store(1)
	r.watch(ref, mark)
	first := readFixture(t, r, ref)
	appendFixture(t, file, agyParseLine(1, "USER_INPUT", "DONE", stamp, "second"))

	polled, err := r.Poll(ref)
	if err != nil {
		t.Fatal(err)
	}
	if items := polled.Items(); len(items) != 2 || items[1].Text != "second" || polled.History() != first.History() {
		t.Fatalf("poll before notification got history %q, items %+v", polled.History(), items)
	}
	if got := readFixture(t, r, ref); got != polled {
		t.Fatal("the poll did not publish its snapshot to history readers")
	}
	mark.changes.Add(1)
	if got, err := r.Poll(ref); err != nil || got != polled {
		t.Fatalf("the delayed notification failed to reuse the polled snapshot: %v", err)
	}
	appendFixture(t, file, agyParseLine(2, "USER_INPUT", "DONE", stamp, "third"))
	if got := readFixture(t, r, ref); got != polled {
		t.Fatal("the delayed notification left the quiet watch invalidated")
	}
}

// Without a watch, a read whose files' lstat match its generation's opens no directory: with the data root unreadable
// (a directory open needs read permission, a path's lstat only search) it still answers, and a grown export is read
// once the root is readable again.
func TestAReadOfUnchangedFilesOpensNoDirectory(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("permissions do not bind root")
	}
	ref := Ref{t.TempDir(), agyTestID}
	file := agyTestFile(t, ref.Root, ref.Conversation, agyParseLine(0, "USER_INPUT", "DONE", stamp, "first"))
	r := New(Dependencies{Clock: testClock{}})
	first := readFixture(t, r, ref)
	if err := os.Chmod(ref.Root, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ref.Root, 0o700) })
	if again := readFixture(t, r, ref); again != first {
		t.Fatal("unchanged files were read again")
	}
	if err := os.Chmod(ref.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	appendFixture(t, file, agyParseLine(1, "PLANNER_RESPONSE", "DONE", stamp, "second"))
	if grown := readFixture(t, r, ref); grown == first {
		t.Fatal("a grown export was not read")
	}
}

// WatchChanges marks its conversation watched while it runs, counts a write to the export as a change, and leaves
// the conversation to the lstat check once it ends.
func TestWatchChangesMarksItsConversationUntilItEnds(t *testing.T) {
	t.Parallel()
	ref := Ref{t.TempDir(), agyTestID}
	file := agyTestFile(t, ref.Root, ref.Conversation, agyParseLine(0, "USER_INPUT", "DONE", stamp, "first"))
	r := New(Dependencies{Clock: testClock{}})
	notified := make(chan struct{}, 16)
	var active atomic.Bool
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.WatchChanges(ctx, ref, func() { notified <- struct{}{} }, &active)
	_, mark := r.current(ref)
	if !active.Load() || mark == nil {
		t.Fatal("the watch did not start")
	}
	<-notified // its first read
	first := readFixture(t, r, ref)
	appendFixture(t, file, agyParseLine(1, "PLANNER_RESPONSE", "DONE", stamp, "second"))
	select {
	case <-notified:
	case <-time.After(5 * time.Second):
		t.Fatal("the watch did not report the write")
	}
	if grown := readFixture(t, r, ref); grown == first {
		t.Fatal("the read after a reported write kept the generation")
	}
	cancel()
	for deadline := time.Now().Add(5 * time.Second); active.Load(); runtime.Gosched() {
		if time.Now().After(deadline) {
			t.Fatal("the watch did not end")
		}
	}
	if _, mark := r.current(ref); mark != nil {
		t.Fatal("the watch mark was retained")
	}
}
