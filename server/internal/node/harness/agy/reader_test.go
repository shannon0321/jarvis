package agy

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

const agyTestID = "11111111-2222-4333-8444-555555555555"
const otherID = "22222222-3333-4444-8555-666666666666"
const stamp = "2026-01-01T00:00:00Z"

type testClock struct{}

func (testClock) Now() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }

func agyTestFile(t testing.TB, root, id, content string) string {
	t.Helper()
	return writeFixture(t, Ref{root, id}, TranscriptPath, content)
}

func TestReaderMatchesFullRecordsAndKeepsCompactTailInOrder(t *testing.T) {
	t.Parallel()
	ref := Ref{t.TempDir(), agyTestID}
	r := New(Dependencies{Clock: testClock{}})
	user := agyParseLine(0, "USER_INPUT", "DONE", stamp, "Update the plan")
	const compact = `{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-01-01T00:00:00Z","content":"Progress …","thinking":"Brief…","truncated_fields":["content","thinking","tool_calls"],"tool_calls":[{"name":"run_command","args":{"CommandLine":"\"echo \\\"one two\\\"\"","toolSummary":"\"Example\""}},{"name":"update_steps","args":{"steps":"[{\"title\":\"Second\",\"status\":\"in_progress\"}]"}}]}` + "\n"
	const full = `{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-01-01T00:00:00Z","content":"Progress with the full explanation.","thinking":"Full reasoning","tool_calls":[{"name":"run_command","args":{"CommandLine":"echo \"one two\"","toolSummary":"Example"}},{"name":"update_steps","args":{"steps":[{"title":"First","status":"done"},{"title":"Second","status":"in_progress"},{"title":"Third","status":"pending"}]}}]}` + "\n"
	result := agyParseLine(2, "GENERIC", "DONE", stamp, "one two")
	last := agyParseLine(4, "PLANNER_RESPONSE", "DONE", stamp, "Latest explanation")
	writeFixture(t, ref, compactTranscriptPath, user+compact+result+last)
	h := readFixture(t, r, ref)
	var command struct{ Command, Description string }
	if err := json.Unmarshal(h.items[3].ToolInput, &command); err != nil || command.Command != `echo "one two"` || command.Description != "Example" {
		t.Fatalf("compact command = %q / %q / %v", command.Command, command.Description, err)
	}
	if plan := h.items[4].Facets.Plan; plan == nil || len(plan.Entries) != 1 || plan.Entries[0].Title != "Second" {
		t.Fatalf("compact plan: %+v", plan)
	}
	agyTestFile(t, ref.Root, ref.Conversation, user+full+result)
	next := readFixture(t, r, ref)
	if !next.Follows(h) || next.History() != h.History() || next.items[2].ID != h.items[2].ID ||
		next.items[1].Text != "Full reasoning" || next.items[2].Text != "Progress with the full explanation." {
		t.Fatalf("full replacement did not preserve the live cursor and body: %+v", next.items)
	}
	if plan := next.items[4].Facets.Plan; plan == nil || len(plan.Entries) != 3 || plan.Entries[0].Status != "completed" {
		t.Fatalf("full plan: %+v", plan)
	}
	var row proto.Session
	next.Apply(&row, true)
	if row.LastText != "Latest explanation" || row.Plan == nil {
		t.Fatalf("session projection: %+v", row)
	}
	var said []string
	for _, it := range transcript.FoldWork(next.items) {
		if it.Role == "assistant" && it.Kind == proto.KindText {
			said = append(said, it.Text)
		}
	}
	if !reflect.DeepEqual(said, []string{"Progress with the full explanation.", "Latest explanation"}) {
		t.Fatalf("folded page kept %q", said)
	}
}

func TestReplayLocalAgyExports(t *testing.T) {
	root := os.Getenv("AGY_REPLAY_ROOT")
	if root == "" {
		t.Skip("set AGY_REPLAY_ROOT to an Antigravity CLI data directory")
	}
	entries, err := os.ReadDir(filepath.Join(root, "brain"))
	if err != nil {
		t.Fatal("cannot list the Antigravity brain directory")
	}
	files, items, plans, texts := 0, 0, 0, 0
	var largest int64
	for _, e := range entries {
		if !e.IsDir() || !conversationID.MatchString(e.Name()) {
			continue
		}
		info, err := os.Stat(filepath.Join(root, "brain", e.Name(), TranscriptPath))
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		// Replay each source independently, so the test never keeps all conversations in memory.
		r := New(Dependencies{Clock: testClock{}})
		h, err := r.Read(Ref{root, e.Name()})
		if err != nil {
			t.Fatal("could not project an Antigravity full export")
		}
		files++
		largest = max(largest, info.Size())
		lastSeq := 0
		for _, item := range h.items {
			if item.Seq < lastSeq {
				t.Fatal("native steps were projected out of order")
			}
			lastSeq = item.Seq
			items++
			if item.Facets.Plan != nil {
				plans++
			}
			if item.Role == "assistant" && item.Kind == proto.KindText {
				texts++
			}
		}
	}
	if files == 0 || largest < 1<<20 || plans == 0 || texts == 0 {
		t.Fatalf("replay corpus lacks large or multi-step examples: %d/%d/%d/%d", files, largest, plans, texts)
	}
	t.Logf("replayed %d full exports, largest %d bytes, %d items, %d plans, %d assistant text blocks", files, largest, items, plans, texts)
}

func TestReaderOnlyProjectsExplicitNativeArtifactMetadata(t *testing.T) {
	t.Parallel()
	ref := Ref{t.TempDir(), agyTestID}
	dir := filepath.Join(ref.Root, "brain", ref.Conversation)
	ordinary, document := filepath.Join(dir, "ordinary.md"), filepath.Join(dir, "plan.md")
	const line = `{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-01-01T00:00:00Z","tool_calls":[{"name":"write_file","args":{"Path":%q,"Content":"# Ordinary"}},{"name":"write_file","args":{"Path":%q,"Content":"# Project diagram","ArtifactMetadata":{"title":"Project diagram"}}}]}` + "\n"
	// The fixture borrows only the export field layout. The text and native paths are synthetic.
	agyTestFile(t, ref.Root, ref.Conversation, agyParseLine(0, "USER_INPUT", "DONE", stamp, "Sketch a diagram")+
		fmt.Sprintf(line, ordinary, document)+agyParseLine(2, "GENERIC", "DONE", stamp, "Wrote file")+
		agyParseLine(3, "GENERIC", "DONE", stamp, "Wrote artifact"))
	h := readFixture(t, New(Dependencies{Clock: testClock{}}), ref)
	first, second := h.items[3], h.items[4]
	if first.Facets.Artifact != nil || second.Facets.Artifact == nil || second.Facets.Artifact.Title != "Project diagram" || second.Facets.Artifact.Path != document {
		t.Fatalf("ordinary and artifact results: %v / %+v", first.Facets.Artifact, second.Facets.Artifact)
	}
	var row proto.Session
	h.Apply(&row, true)
	if row.Facets == nil || len(row.Facets.Artifacts) != 1 || row.Facets.Artifacts[0].Path != document {
		t.Fatalf("row artifact projection: %+v", row.Facets)
	}
}

func writeFixture(t testing.TB, ref Ref, rel, content string) string {
	t.Helper()
	name := filepath.Join(ref.Root, "brain", ref.Conversation, rel)
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

func appendFixture(t testing.TB, file, content string) {
	t.Helper()
	f, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(content)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("append: %v / %v", err, closeErr)
	}
}

func readFixture(t testing.TB, r *Reader, ref Ref) *Projection {
	t.Helper()
	h, err := r.Read(ref)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func parseAgySteps(raw []byte, conversation string) ([]agyStep, agyRevision) {
	f := agyFold{conversation: conversation}
	for line := range strings.SplitSeq(string(raw), "\n") {
		f.add([]byte(line))
	}
	return f.steps, f.revision()
}

func mapAgySteps(steps []agyStep, fallback time.Time, _ any) *Projection {
	h := empty(Ref{Conversation: agyTestID})
	h.mapSteps(steps, fallback)
	return h
}

func agyParseLine(index int, typ, status, at, content string) string {
	return fmt.Sprintf(`{"step_index":%d,"type":%q,"status":%q,"created_at":%q,"content":%q}`+"\n", index, typ, status, at, content)
}

func TestReaderReusesProjectionAndParsesOnlyTheAppendedBytes(t *testing.T) {
	t.Parallel()
	ref := Ref{t.TempDir(), agyTestID}
	r := New(Dependencies{Clock: testClock{}})
	user := agyParseLine(0, "USER_INPUT", "DONE", stamp, "Hello")
	think := agyParseLine(1, "PLANNER_RESPONSE", "RUNNING", stamp, "Draft")
	done := agyParseLine(1, "PLANNER_RESPONSE", "DONE", stamp, "Final")
	late := agyParseLine(2, "GENERIC", "ERROR", stamp, "Result")
	tool := agyParseLine(3, "GENERIC", "DONE", stamp, "Command output")
	file := agyTestFile(t, ref.Root, ref.Conversation, user+think)
	first := readFixture(t, r, ref)
	if again := readFixture(t, r, ref); first != again {
		t.Fatal("unchanged metadata produced a new projection")
	}
	before := r.current(ref)
	before.full.fold.steps[0].Content = "Marked cached step" // a whole parse cannot see this marker
	appendFixture(t, file, done+tool[:20])
	second := readFixture(t, r, ref)
	if second == first || second.items[0].Text != "Marked cached step" || second.items[1].Text != "Final" || second.seq != 2 || second.token != first.token {
		t.Fatalf("append or partial record: %+v", second.items)
	}
	if first.items[0].Text != "Hello" || first.items[1].Text != "Draft" {
		t.Fatalf("append mutated the published projection: %+v", first.items)
	}
	if got := second.Updates(first, 2); len(got) != 1 || got[0].Text != "Final" {
		t.Fatalf("in-place completion updates: %+v", got)
	}
	appendFixture(t, file, tool[20:]+late)
	third := readFixture(t, r, ref)
	if third.seq != 4 || third.token == second.token || third.items[2].Text != "Result" {
		t.Fatalf("late step: %+v", third.items)
	}
	// A file that grew but whose old prefix changed must be parsed afresh.
	rewind := agyParseLine(1, "PLANNER_RESPONSE", "DONE", "2026-01-01T00:00:09Z", "Different branch")
	agyTestFile(t, ref.Root, ref.Conversation, strings.Replace(user, "Hello", "Howdy", 1)+think+done+tool+late+rewind)
	fourth := readFixture(t, r, ref)
	if fourth.items[0].Text != "Howdy" || fourth.seq != 2 || fourth.token == third.token {
		t.Fatalf("rewritten grown file: %+v", fourth.items)
	}
	fresh := readFixture(t, New(Dependencies{Clock: testClock{}}), ref)
	if !reflect.DeepEqual(fresh.items, fourth.items) || fresh.token != fourth.token {
		t.Fatal("incremental and whole folds disagree")
	}
	// A same-inode, same-size rewrite is detected when the mtime changes.
	oldAt := fourth.ModTime()
	agyTestFile(t, ref.Root, ref.Conversation, strings.Replace(user, "Hello", "Howdy", 1)+think+done+tool+late+strings.Replace(rewind, "branch", "answer", 1))
	if err := os.Chtimes(file, oldAt.Add(time.Second), oldAt.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if updated := readFixture(t, r, ref); updated.token == fourth.token || updated.items[1].Text != "Different answer" {
		t.Fatalf("same-size rewrite: %+v", updated.items)
	}
}

func TestReaderRejectsAStaleGenerationCommit(t *testing.T) {
	t.Parallel()
	r := New(Dependencies{Clock: testClock{}})
	ref := Ref{t.TempDir(), agyTestID}
	agyTestFile(t, ref.Root, ref.Conversation, agyParseLine(0, "USER_INPUT", "DONE", stamp, "First"))
	readFixture(t, r, ref)
	before := r.current(ref)
	attempt := make(chan bool, 1)
	commit := make(chan struct{})
	go func() {
		stale := &generation{ref: ref, projection: empty(ref)}
		<-commit
		attempt <- r.commit(ref, before, stale)
	}()
	agyTestFile(t, ref.Root, ref.Conversation, agyParseLine(0, "USER_INPUT", "DONE", stamp, "Replacement"))
	wanted := readFixture(t, r, ref)
	close(commit)
	if <-attempt || r.current(ref).projection != wanted || wanted.items[0].Text != "Replacement" {
		t.Fatal("stale generation displaced a committed read")
	}
}

func TestReaderUsesTheCompactExportWhenFullIsUnavailable(t *testing.T) {
	t.Parallel()
	ref := Ref{t.TempDir(), agyTestID}
	writeFixture(t, ref, compactTranscriptPath, agyParseLine(0, "USER_INPUT", "DONE", stamp, "Compact export"))
	r := New(Dependencies{Clock: testClock{}})
	if h := readFixture(t, r, ref); !ref.Valid() || h.seq != 1 || h.items[0].Text != "Compact export" || h.kind != Normal {
		t.Fatalf("compact-only projection: %+v", h)
	}
	file := agyTestFile(t, ref.Root, ref.Conversation, agyParseLine(0, "USER_INPUT", "DONE", stamp, "Full export"))
	if h := readFixture(t, r, ref); len(h.items) != 1 || h.items[0].Text != "Full export" {
		t.Fatalf("full export: %+v", h)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if h := readFixture(t, r, ref); h.seq != 1 || h.items[0].Text != "Compact export" {
		t.Fatalf("removed export: %+v", h)
	}
}

func BenchmarkReadTranscript64MiB(b *testing.B) {
	ref := Ref{b.TempDir(), agyTestID}
	path := agyTestFile(b, ref.Root, ref.Conversation, "")
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		b.Fatal(err)
	}
	w := bufio.NewWriter(f)
	content := strings.Repeat("synthetic output ", 1024)
	var size int64
	for i := 0; size < 64<<20; i++ {
		n, err := w.WriteString(agyParseLine(i, "GENERIC", "DONE", stamp, content))
		if err != nil {
			b.Fatal(err)
		}
		size += int64(n)
	}
	if err := w.Flush(); err != nil {
		b.Fatal(err)
	}
	if err := f.Close(); err != nil {
		b.Fatal(err)
	}
	b.Run("cold", func(b *testing.B) {
		b.SetBytes(size)
		b.ReportAllocs()
		for b.Loop() {
			readFixture(b, New(Dependencies{Clock: testClock{}}), ref)
		}
	})
	b.Run("cached", func(b *testing.B) {
		r := New(Dependencies{Clock: testClock{}})
		readFixture(b, r, ref)
		b.ReportAllocs()
		for b.Loop() {
			h := readFixture(b, r, ref)
			if h.items[0].Kind != proto.KindToolResult {
				b.Fatal("missing projection")
			}
		}
	})
}

// A native export may rewrite earlier bytes as it grows. Inventory, the open
// chat and its watchers must share that prefix verification on the same reader.
func BenchmarkConcurrentNativeAppend(b *testing.B) {
	if runtime.GOOS != "linux" {
		b.Skip("measures logical file reads with /proc/self/io")
	}
	readBytes := func() int64 {
		data, err := os.ReadFile("/proc/self/io")
		if err != nil {
			b.Fatal(err)
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			if value, ok := strings.CutPrefix(line, "rchar: "); ok {
				n, err := strconv.ParseInt(value, 10, 64)
				if err != nil {
					b.Fatal(err)
				}
				return n
			}
		}
		b.Fatal("missing rchar")
		return 0
	}
	ref := Ref{b.TempDir(), agyTestID}
	var initial strings.Builder
	padding := strings.Repeat(" ", 64<<10)
	for i := range 1024 {
		initial.WriteString(strings.TrimSuffix(agyParseLine(i, "GENERIC", "DONE", stamp, "step"), "\n"))
		initial.WriteString(padding)
		initial.WriteByte('\n')
	}
	path := agyTestFile(b, ref.Root, ref.Conversation, initial.String())
	r := New(Dependencies{Clock: testClock{}})
	readFixture(b, r, ref)
	var total int64
	next := 1024
	for b.Loop() {
		appendFixture(b, path, agyParseLine(next, "GENERIC", "DONE", stamp, "appended"))
		next++
		start := make(chan struct{})
		done := make(chan error, 8)
		for range cap(done) {
			go func() {
				<-start
				_, err := r.Read(ref)
				done <- err
			}()
		}
		before := readBytes()
		close(start)
		for range cap(done) {
			if err := <-done; err != nil {
				b.Fatal(err)
			}
		}
		total += readBytes() - before
	}
	b.ReportMetric(float64(total)/float64(b.N), "read-B/op")
}

func TestReaderReportsOnlyUnknownTrajectorySteps(t *testing.T) {
	t.Parallel()
	ref := Ref{t.TempDir(), agyTestID}
	var events []UnhandledEvent
	reader := New(Dependencies{Clock: testClock{}, OnUnhandledEvent: func(event UnhandledEvent) {
		events = append(events, event)
	}})
	agyTestFile(t, ref.Root, ref.Conversation,
		agyParseLine(1, "CORTEX_STEP_TYPE_PLANNER_RESPONSE", "DONE", stamp, "Known reply")+
			agyParseLine(2, "CORTEX_STEP_TYPE_FUTURE_UNKNOWN", "DONE", stamp, "Future payload"))
	history := readFixture(t, reader, ref)
	readFixture(t, reader, ref)
	if len(events) != 1 || events[0].SessionID != "agy-"+agyTestID || events[0].StepType != "CORTEX_STEP_TYPE_FUTURE_UNKNOWN" {
		t.Fatalf("unhandled callbacks = %+v", events)
	}
	if len(history.items) != 2 || history.items[0].Text != "Known reply" || history.items[1].Kind != proto.KindNotice ||
		history.items[1].Facets.Notice.Code != proto.NoticeCodeUnknownEvent {
		t.Fatalf("projected items = %+v", history.items)
	}
}

func TestExportSnapshotSurvivesAppendButRejectsPrefixRewrite(t *testing.T) {
	ref := Ref{t.TempDir(), agyTestID}
	file := agyTestFile(t, ref.Root, ref.Conversation,
		agyParseLine(0, "USER_INPUT", "DONE", stamp, "Original question"))
	root, err := ref.open()
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	parsed, err := readNativeExport(root, ref.Conversation, TranscriptPath, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	appendFixture(t, file, agyParseLine(1, "PLANNER_RESPONSE", "DONE", stamp, "Latest reply"))
	if !exportStillContains(root, TranscriptPath, parsed) {
		t.Fatal("an append invalidated the verified snapshot")
	}
	reader := New(Dependencies{Clock: testClock{}})
	page := readFixture(t, reader, ref)
	if page.LastText() != "Latest reply" {
		t.Fatalf("newest reply was omitted: %q", page.LastText())
	}
	w, err := os.OpenFile(file, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.WriteAt([]byte{' '}, 0)
	_ = w.Close()
	if err != nil {
		t.Fatal(err)
	}
	if exportStillContains(root, TranscriptPath, parsed) {
		t.Fatal("a rewritten prefix was accepted as an append")
	}
}

func TestAppendDeltaReportsPriorToolUpdates(t *testing.T) {
	t.Parallel()
	ref := Ref{t.TempDir(), agyTestID}
	r := New(Dependencies{Clock: testClock{}})
	input := agyParseLine(0, "USER_INPUT", "DONE", stamp, "Schedule sample")
	tool := `{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-01-01T00:00:00Z","tool_calls":[{"name":"schedule","args":{"Prompt":"Sample","DurationSeconds":10}}]}` + "\n"
	file := agyTestFile(t, ref.Root, ref.Conversation, input+tool)
	first := readFixture(t, r, ref)
	id := ref.Conversation + "/task-2"
	appendFixture(t, file, agyParseLine(2, "GENERIC", "RUNNING", stamp, taskPrefix+" "+id))
	second := readFixture(t, r, ref)
	if second.appendDelta.previousRevision != first.rev {
		t.Fatal("tool completion did not reuse the append projection")
	}
	changed := second.Updates(first, 2)
	if len(changed) != 1 || changed[0].ID != first.items[1].ID ||
		changed[0].Facets.Tool.TaskID != id || first.items[1].Facets.Tool.TaskID == id {
		t.Fatalf("unexpected tool update: %+v", changed)
	}
	appendFixture(t, file, agyParseLine(3, "PLANNER_RESPONSE", "DONE", stamp, "Done"))
	third := readFixture(t, r, ref)
	if changed := third.Updates(second, 3); len(changed) != 0 {
		t.Fatalf("an ordinary append replayed %d old items", len(changed))
	}
	if changed := third.Updates(first, 2); len(changed) != 1 || changed[0].ID != first.items[1].ID {
		t.Fatalf("a subscriber that missed a projection lost the update: %+v", changed)
	}
}

func TestSummaryReusesReductionWithoutBodyAndTracksGenerations(t *testing.T) {
	t.Parallel()
	r := New(Dependencies{Clock: testClock{}})
	t.Cleanup(r.stopSweep)
	ref := Ref{t.TempDir(), agyTestID}
	user := agyParseLine(0, "USER_INPUT", "DONE", stamp, "Hello")
	line := agyParseLine(1, "PLANNER_RESPONSE", "DONE", stamp, "Draft")
	path := writeFixture(t, ref, TranscriptPath, user+line)
	read := func() *Projection {
		t.Helper()
		p, err := r.Summary(ref)
		if err != nil || p.items != nil || p.mapping != nil || p.usage.first != "" {
			t.Fatalf("body retained or failed: %v", err)
		}
		return p
	}
	first := read()
	row := read()
	for range 10 {
		if read() != row || r.current(ref) != nil {
			t.Fatal("reparsed an unchanged export or admitted body")
		}
	}
	t.Logf("10 repeated cold-list reads: %d -> 0 parsed bytes", 10*len(user+line))
	if first.LastText() != "Draft" {
		t.Fatal(first.LastText())
	}
	tmp := writeFixture(t, ref, "replacement", user+strings.ReplaceAll(line, "Draft", "Final"))
	if err := os.Chtimes(tmp, first.ModTime(), first.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	changed := read()
	if changed.LastText() != "Final" || changed.rev <= first.rev {
		t.Fatal("replacement lost")
	}
	detail := readFixture(t, r, ref)
	if len(detail.Items()) != 2 || detail.rev != changed.rev {
		t.Fatal("detail lost revision or content")
	}
	writeFixture(t, ref, TranscriptPath, user)
	if read().LastText() == "Final" {
		t.Fatal("truncation lost")
	}
	for _, name := range []string{overlayPath, inputPath, compactTranscriptPath} {
		prior := read()
		writeFixture(t, ref, name, "{}\n")
		read()
		if read() == prior {
			t.Fatal(name)
		}
	}
}

// While an agent only runs tools its last words stay put for minutes: the row says what the latest call does, and since when, until
// words or an input come after it. The list reads it off the reduced row, one appended step at a time.
func TestTheRowSaysWhatTheLatestCallDoes(t *testing.T) {
	t.Parallel()
	ref := Ref{t.TempDir(), agyTestID}
	r := New(Dependencies{Clock: testClock{}})
	t.Cleanup(r.stopSweep)
	at := func(minute int) string { return fmt.Sprintf("2026-01-01T00:%02d:00Z", minute) }
	calls := func(index int, text, tools string) string {
		return fmt.Sprintf(`{"step_index":%d,"type":"PLANNER_RESPONSE","status":"DONE","created_at":%q,"content":%q,"tool_calls":[%s]}`+"\n", index, at(index), text, tools)
	}
	file := agyTestFile(t, ref.Root, ref.Conversation, agyParseLine(0, "USER_INPUT", "DONE", at(0), "Check the build"))
	for _, step := range []struct {
		line, does string
		since      int
	}{
		{"", "", 0},
		{calls(1, "I will look first.", `{"name":"view_file","args":{"AbsolutePath":"/work/app/tasks.go"}},{"name":"run_command","args":{"CommandLine":"go test ./...","toolSummary":"Tests"}}`), "在跑测试", 1},
		{agyParseLine(2, "GENERIC", "DONE", at(2), "ok"), "在跑测试", 1}, // it reasons over the result: this is still its latest step
		{agyParseLine(3, "GENERIC", "ERROR", at(3), "failed"), "在跑测试", 1},
		{calls(4, "", `{"name":"mcp_persona_persona_call","args":{"name":"agent_send","arguments":{"text":"Go on"}}}`), "在调用 agent_send", 4},
		{agyParseLine(5, "PLANNER_RESPONSE", "DONE", at(5), "It is green."), "", 0},
		{calls(6, "", `{"name":"view_file","args":{"AbsolutePath":"/work/app/main.go"}}`), "在读 main.go", 6},
		{agyParseLine(8, "USER_INPUT", "DONE", at(8), "Thanks"), "", 0},
	} {
		appendFixture(t, file, step.line)
		h, err := r.Summary(ref)
		if err != nil {
			t.Fatal(err)
		}
		row := proto.Session{Activity: "在编译", ActivityAt: new(testClock{}.Now())} // what an earlier read left
		h.ApplyWithPolicy(&row, false, ContextPolicy{})
		since := ""
		if row.ActivityAt != nil {
			since = row.ActivityAt.UTC().Format(time.RFC3339)
		}
		want := ""
		if step.does != "" {
			want = at(step.since)
		}
		if row.Activity != step.does || since != want {
			t.Errorf("after %q: %q since %q, want %q since %q", step.line, row.Activity, since, step.does, want)
		}
	}
}

func BenchmarkSummaryUnchanged(b *testing.B) {
	ref := Ref{b.TempDir(), agyTestID}
	writeFixture(b, ref, TranscriptPath, agyParseLine(0, "USER_INPUT", "DONE", stamp, strings.Repeat("x", 1<<20)))
	r := New(Dependencies{})
	if _, err := r.Summary(ref); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := r.Summary(ref); err != nil {
			b.Fatal(err)
		}
	}
}
