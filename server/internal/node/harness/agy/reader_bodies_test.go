package agy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestReaderProjectsExactBodiesAfterStripping(t *testing.T) {
	t.Parallel()
	ref := Ref{Root: t.TempDir(), Conversation: agyTestID}
	r := New(Dependencies{Clock: testClock{}})
	t.Cleanup(r.stopSweep)
	touch := fixtureRevisions(t)
	user := `{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"` + stamp + `","content":"Inspect the output","media":[{"mime_type":"image/png","uri":"file:///example.png"}]}` + "\n"
	long := strings.Repeat("The complete explanation. ", 700)
	planner := fmt.Sprintf(`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":%q,"content":%q,"thinking":"Detailed reasoning","model":"example-model","usage":{"input_tokens":200,"output_tokens":7},"tool_calls":[{"name":"run_command","args":{"CommandLine":"echo example"}}]}`+"\n", stamp, long)
	compact := agyParseLine(1, "PLANNER_RESPONSE", "DONE", stamp, "Short explanation")
	touch(writeFixture(t, ref, CompactTranscriptPath, user+compact))
	fullPath := agyTestFile(t, ref.Root, ref.Conversation, user+planner)
	touch(fullPath)
	if err := ref.RecordClientInput(0, ClientInput{At: nativeTime(stamp), ID: "example-input"}); err != nil {
		t.Fatal(err)
	}
	touch(filepath.Join(ref.Root, "brain", ref.Conversation, inputPath))
	previous, coldPrevious := checkExactReaderProjection(t, r, ref, nil, nil)
	first, _ := r.current(ref)
	if first.projection.fullInput.Content != "Inspect the output" {
		t.Fatal("first input was stripped before projection captured it")
	}
	appendFixture(t, fullPath, agyParseLine(2, "GENERIC", "RUNNING", stamp, "Tool is running"))
	touch(fullPath)
	next, coldNext := checkExactReaderProjection(t, r, ref, previous, coldPrevious)
	running, _ := r.current(ref)
	if next.appendDelta.previousRevision != previous.rev || running.full.fold.steps[2].Content != "Tool is running" {
		t.Fatal("append failed to reuse the projection or lost the running body")
	}
	appendFixture(t, fullPath, agyParseLine(3, "PLANNER_RESPONSE", "DONE", stamp, "Later response")+
		agyParseLine(2, "GENERIC", "DONE", stamp, "Tool has finished"))
	touch(fullPath)
	previous, coldPrevious = checkExactReaderProjection(t, r, ref, next, coldNext)
	if got := previous.Updates(next, next.Seq()); len(got) != 1 || got[0].Text != "Tool has finished" {
		t.Fatalf("completion updates = %+v", got)
	}
	if running.full.fold.steps[2].Content != "Tool is running" || next.items[len(next.items)-1].Text != "Tool is running" {
		t.Fatal("refresh changed the previous snapshot")
	}
	appendFixture(t, fullPath, agyParseLine(2, "PLANNER_RESPONSE", "DONE", "2026-01-01T00:00:01Z", "Rewound response"))
	touch(fullPath)
	next, coldNext = checkExactReaderProjection(t, r, ref, previous, coldPrevious)
	if next.Seq() != 3 || next.History() == previous.History() {
		t.Fatal("rewind did not create a new history")
	}
	gen, _ := r.current(ref)
	steps := gen.full.fold.steps
	for _, discarded := range steps[len(steps):cap(steps)] {
		if discarded.Content != "" || discarded.ToolCalls != nil || discarded.Media != nil {
			t.Fatal("rewind retained a discarded body in spare capacity")
		}
	}
	touch(writeFixture(t, ref, overlayPath, fmt.Sprintf(`{"version":1,"notices":[{"at":2,"created_at":%q,"code":"mode_switched","text":"Planning"}]}`, stamp)))
	previous, coldPrevious = checkExactReaderProjection(t, r, ref, next, coldNext)
	touch(writeFixture(t, ref, overlayPath, fmt.Sprintf(`{"version":1,"hidden":[{"step_index":0,"created_at":%q}],"notices":[{"at":2,"created_at":%q,"code":"mode_switched","text":"Executing"}]}`, stamp, stamp)))
	next, _ = checkExactReaderProjection(t, r, ref, previous, coldPrevious)
	if !slices.ContainsFunc(next.Items(), func(it proto.Item) bool { return it.Text == "Executing" }) {
		t.Fatal("edited overlay did not appear")
	}
}

func TestReaderConcurrentAppendsKeepTheSharedPrefixFrozen(t *testing.T) {
	t.Parallel()
	ref := Ref{Root: t.TempDir(), Conversation: agyTestID}
	r := New(Dependencies{Clock: testClock{}})
	t.Cleanup(r.stopSweep)
	file := agyTestFile(t, ref.Root, ref.Conversation, agyParseLine(0, "USER_INPUT", "DONE", stamp, "Question"))
	readFixture(t, r, ref)
	before, _ := r.current(ref)
	before.full.fold.steps = slices.Grow(before.full.fold.steps, 1)
	before.effective = before.full.fold.steps
	appendFixture(t, file, agyParseLine(1, "PLANNER_RESPONSE", "DONE", stamp, "Answer"))
	start := make(chan struct{})
	results := make(chan error, 2)
	for range cap(results) {
		go func() {
			<-start
			_, err := r.readOnce(ref, nil, before, nil, false)
			results <- err
		}()
	}
	close(start)
	committed := 0
	for range cap(results) {
		err := <-results
		if err == nil {
			committed++
		} else if !errors.Is(err, errChanged) {
			t.Fatal(err)
		}
	}
	after, _ := r.current(ref)
	if committed != 1 || len(before.effective) != 1 || !before.effective[0].stripped || !after.effective[1].stripped ||
		before.projection.Items()[0].Text != "Question" || after.projection.Items()[1].Text != "Answer" {
		t.Fatal("competing appends did not preserve the frozen prefix and one winning tail")
	}
}

func TestReaderReplaysCompactBackfillAndForkPrefixes(t *testing.T) {
	t.Parallel()
	ref := Ref{Root: t.TempDir(), Conversation: agyTestID}
	fork := Ref{Root: ref.Root, Conversation: otherID}
	r := New(Dependencies{Clock: testClock{}})
	t.Cleanup(r.stopSweep)
	touch := fixtureRevisions(t)
	user := agyParseLine(0, "USER_INPUT", "DONE", stamp, "Start")
	short := agyParseLine(1, "PLANNER_RESPONSE", "DONE", stamp, "Short answer")
	long := strings.TrimSpace(strings.Repeat("Full answer. ", 900))
	fullPath := agyTestFile(t, ref.Root, ref.Conversation, user)
	touch(fullPath)
	touch(writeFixture(t, ref, CompactTranscriptPath, user+short+agyParseLine(2, "GENERIC", "DONE", stamp, "Compact tail")))
	previous, coldPrevious := checkExactReaderProjection(t, r, ref, nil, nil)
	appendFixture(t, fullPath, agyParseLine(1, "PLANNER_RESPONSE", "DONE", stamp, long))
	touch(fullPath)
	next, _ := checkExactReaderProjection(t, r, ref, previous, coldPrevious)
	if next.Seq() != 3 || next.Items()[1].Text != long {
		t.Fatal("full backfill did not replace the compact body")
	}
	touch(writeFixture(t, fork, overlayPath, fmt.Sprintf(`{"version":1,"fork":{"source":%q,"through":1}}`, ref.Conversation)))
	forked, coldForked := checkExactReaderProjection(t, r, fork, nil, nil)
	if forked.Seq() != 2 || forked.Items()[1].Text != long {
		t.Fatal("fork failed to resolve the parent's full prefix")
	}
	touch(writeFixture(t, ref, overlayPath, fmt.Sprintf(`{"version":1,"notices":[{"at":1,"created_at":%q,"code":"mode_switched","text":"Parent notice"}]}`, stamp)))
	updated, _ := checkExactReaderProjection(t, r, fork, forked, coldForked)
	if !slices.ContainsFunc(updated.Items(), func(it proto.Item) bool { return it.Text == "Parent notice" }) {
		t.Fatal("fork did not refresh when the parent changed")
	}
	nested := Ref{Root: ref.Root, Conversation: "33333333-4444-4555-8666-777777777777"}
	writeFixture(t, nested, overlayPath, fmt.Sprintf(`{"version":1,"fork":{"source":%q,"through":1}}`, fork.Conversation))
	projected, _ := checkExactReaderProjection(t, r, nested, nil, nil)
	if !slices.ContainsFunc(projected.Items(), func(it proto.Item) bool { return it.Text == long }) {
		t.Fatal("nested fork lost the original full body")
	}
}

func TestNativeClientIDKeepsIdleAppendIncremental(t *testing.T) {
	t.Parallel()
	ref := Ref{Root: t.TempDir(), Conversation: agyTestID}
	r := New(Dependencies{Clock: testClock{}})
	t.Cleanup(r.stopSweep)
	file := agyTestFile(t, ref.Root, ref.Conversation,
		`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"`+stamp+`","content":"Question","client_msg_id":"native-input"}`+"\n")
	if err := ref.RecordClientInput(0, ClientInput{At: nativeTime(stamp), ID: "sidecar-input"}); err != nil {
		t.Fatal(err)
	}
	first, coldFirst := checkExactReaderProjection(t, r, ref, nil, nil)
	appendFixture(t, file, agyParseLine(1, "PLANNER_RESPONSE", "DONE", stamp, "Answer"))
	next, _ := checkExactReaderProjection(t, r, ref, first, coldFirst)
	if next.appendDelta.previousRevision != first.rev || next.Items()[0].ClientMsgID != "native-input" {
		t.Fatal("native client ID changed the prefix or lost precedence over the sidecar")
	}
}

func TestRestoreBodiesUsesOnlyTheCapturedExportPrefix(t *testing.T) {
	t.Parallel()
	ref := Ref{Root: t.TempDir(), Conversation: agyTestID}
	r := New(Dependencies{Clock: testClock{}})
	t.Cleanup(r.stopSweep)
	start := agyParseLine(0, "PLANNER_RESPONSE", "DONE", stamp, strings.Repeat("start ", 1000))
	middle := agyParseLine(1, "GENERIC", "DONE", stamp, "old")
	end := agyParseLine(2, "PLANNER_RESPONSE", "DONE", stamp, strings.Repeat("finish ", 1000))
	file := agyTestFile(t, ref.Root, ref.Conversation, start+middle+end)
	readFixture(t, r, ref)
	g, _ := r.current(ref)
	appendFixture(t, file, agyParseLine(3, "PLANNER_RESPONSE", "DONE", stamp, "New tail"))
	brain, err := ref.open()
	if err != nil {
		t.Fatal(err)
	}
	defer brain.Close()
	captured := g.full
	captured.appendLease.Store(true)
	if err := captured.restoreBodies(brain, TranscriptPath); err != nil {
		t.Fatal(err)
	}
	if len(captured.fold.steps) != 3 || captured.fold.steps[1].Content != "old" || captured.appendLease.Load() {
		t.Fatal("the replay did not recover exactly the captured three steps with a fresh lease")
	}
	f, err := os.OpenFile(file, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt([]byte(strings.Replace(middle, "old", "new", 1)), int64(len(start)))
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	captured = g.full
	if err := captured.restoreBodies(brain, TranscriptPath); !errors.Is(err, errChanged) {
		t.Fatalf("middle of the captured prefix was rewritten, got %v", err)
	}
}

func TestWatchOwnsBodiesAndForkBorrowsTheWatchedSnapshot(t *testing.T) {
	t.Parallel()
	ref := Ref{Root: t.TempDir(), Conversation: agyTestID}
	fork := Ref{Root: ref.Root, Conversation: otherID}
	r := New(Dependencies{Clock: testClock{}})
	t.Cleanup(r.stopSweep)
	touch := fixtureRevisions(t)
	file := agyTestFile(t, ref.Root, ref.Conversation, agyParseLine(0, "USER_INPUT", "DONE", stamp, "Question"))
	touch(file)
	touch(writeFixture(t, fork, overlayPath, fmt.Sprintf(`{"version":1,"fork":{"source":%q,"through":1}}`, ref.Conversation)))
	first := readFixture(t, r, ref)
	idle, _ := r.current(ref)

	mark := &watchMark{}
	mark.changes.Store(1)
	r.watch(ref, mark)
	watched := readFixture(t, r, ref)
	gen, _ := r.current(ref)
	if watched.History() != first.History() || watched.rev != first.rev || gen.full.fold.steps[0].Content != "Question" ||
		!idle.full.fold.steps[0].stripped {
		t.Fatal("starting a watch did not acquire full bodies while preserving the idle snapshot")
	}

	appendFixture(t, file, agyParseLine(1, "PLANNER_RESPONSE", "DONE", stamp, "Answer not yet observed by the watch"))
	touch(file)
	child := readFixture(t, r, fork)
	childGen, _ := r.current(fork)
	if child.Seq() != 1 || child.Items()[0].Text != "Question" ||
		!childGen.effective[0].stripped || gen.effective[0].Content != "Question" {
		t.Fatal("fork read past the captured parent or mutated its borrowed steps")
	}

	r.unwatch(ref, mark)
	cached, _ := r.current(ref)
	if cached.projection != watched || !cached.full.fold.steps[0].stripped ||
		gen.full.fold.steps[0].Content != "Question" || r.commit(ref, cached, gen, mark) {
		t.Fatal("watch teardown retained or readmitted a watched generation")
	}
	updated, _ := checkExactReaderProjection(t, r, fork, child, child)
	if updated.Seq() != 2 || updated.Items()[1].Text != "Answer not yet observed by the watch" {
		t.Fatal("fork did not refresh when the parent became idle")
	}
}

func fixtureRevisions(t *testing.T) func(string) {
	at := testClock{}.Now()
	return func(path string) {
		t.Helper()
		at = at.Add(time.Second)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
}

// A fresh reader maps directly from unstripped disk records before publishing its snapshot.
func checkExactReaderProjection(t *testing.T, r *Reader, ref Ref, previous, coldPrevious *Projection) (*Projection, *Projection) {
	t.Helper()
	cold := New(Dependencies{Clock: testClock{}})
	defer cold.stopSweep()
	want, got := readFixture(t, cold, ref), readFixture(t, r, ref)
	assertBytes := func(surface string, a, b any) {
		t.Helper()
		actual, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		expected, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(actual, expected) {
			t.Fatalf("%s differs from the full parse (%d vs %d bytes)", surface, len(actual), len(expected))
		}
	}
	assertBytes("Page", got.Page(PageParams{}), want.Page(PageParams{}))
	for since := 0; since <= got.Seq(); since++ {
		gi, gs, gm := got.After(since)
		wi, ws, wm := want.After(since)
		assertBytes("After", []any{gi, gs, gm}, []any{wi, ws, wm})
		if previous != nil && since <= previous.Seq() {
			assertBytes("Updates", got.Updates(previous, since), want.Updates(coldPrevious, since))
		}
	}
	for _, item := range want.Items() {
		gi, err := got.Item(item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wi, err := want.Item(item.ID)
		if err != nil {
			t.Fatal(err)
		}
		assertBytes("Item", gi, wi)
	}
	row := func(rd *Reader) proto.Session {
		s, err := rd.Summary(ref)
		if err != nil {
			t.Fatal(err)
		}
		var session proto.Session
		s.Apply(&session, true)
		return session
	}
	assertBytes("Summary", row(r), row(cold))
	g, _ := r.current(ref)
	for _, steps := range [][]agyStep{g.full.fold.steps, g.compact.fold.steps, g.effective} {
		for _, s := range steps {
			if isAgyStepRunning(s.Status) {
				continue
			}
			if !s.stripped || s.Content != "" || s.Thinking != "" || s.Error != "" ||
				s.ToolSummary != "" || s.ToolSummaryCamel != "" || s.ClientMsgID != "" || s.Model != "" ||
				s.ToolCalls != nil || s.Media != nil || s.Usage != nil || s.agyStepUsage != (agyStepUsage{}) {
				t.Fatalf("settled step %d (%s) retained its body", s.seq, s.Type)
			}
		}
	}
	return got, want
}
