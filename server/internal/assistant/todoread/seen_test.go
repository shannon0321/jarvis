package todoread

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

type memoryReads struct {
	mu    sync.Mutex
	marks map[[2]string]managerstore.TodoRead
}

func (m *memoryReads) TodoRead(_ context.Context, session, todoID string) (managerstore.TodoRead, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.marks[[2]string{session, todoID}]
	return r, ok, nil
}

func (m *memoryReads) PutTodoRead(_ context.Context, session, todoID string, r managerstore.TodoRead) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.marks == nil {
		m.marks = map[[2]string]managerstore.TodoRead{}
	}
	m.marks[[2]string{session, todoID}] = r
	return nil
}

func (m *memoryReads) CompactTodoReads(_ context.Context, session string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, r := range m.marks {
		if k[0] == session {
			r.Compacted = true
			m.marks[k] = r
		}
	}
	return nil
}

// Notes are left out unless asked for (include_notes=true), short, or an unread specification change; the line that
// stands for them says when the reader already received them unchanged.
func TestReadTrackerOmitsNotesUnlessAskedAndSaysWhenTheReaderHasThem(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var tracker ReadTracker
	longNotes := strings.Repeat("static specification background ", 80)
	read := func(session string, rev int, notes string, include, force bool) NotesMode {
		return tracker.Mode(ctx, nil, NotesRead{Session: session, TodoID: "todo_1", SpecRev: rev, Notes: notes, Include: include, ForceFull: force})
	}
	if read("server\x00conv1", 0, longNotes, false, false) != NotesOmitted {
		t.Fatal("a default first read must leave the notes out")
	}
	if read("server\x00conv1", 0, longNotes, true, false) != NotesFull || read("server\x00conv1", 0, longNotes, false, true) != NotesFull {
		t.Fatal("include_notes=true and an unread spec change must show notes whole")
	}
	if short := strings.Repeat("界", ShortNotesRunes); read("server\x00conv1", 0, short, false, false) != NotesFull ||
		read("server\x00conv1", 0, short+"!", false, false) != NotesOmitted {
		t.Fatal("notes no longer than their placeholder must show as they are, and only those")
	}
	tracker.Record(ctx, nil, "server\x00conv1", "todo_1", 0, longNotes, time.Now())
	if read("server\x00conv1", 0, longNotes, false, false) != NotesFolded {
		t.Fatal("a repeated read with unchanged spec_rev and notes must say the reader has them")
	}
	for _, other := range []NotesMode{read("server\x00conv1", 1, longNotes, false, false), read("server\x00conv1", 0, longNotes+" updated", false, false),
		read("server\x00conv2", 0, longNotes, false, false), read("", 0, longNotes, false, false)} {
		if other != NotesOmitted {
			t.Fatal("a spec_rev or notes change, another session, or an anonymous reader must not be told it has the notes")
		}
	}
}

func TestReadMarksSurviveARestartAndCompactionUnfolds(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store := &memoryReads{}
	notes := strings.Repeat("persisted supervised specification ", 100)
	q := NotesRead{Session: "box\x00main", TodoID: "todo_9", SpecRev: 2, Notes: notes}
	var before ReadTracker
	if before.Mode(ctx, store, q) != NotesOmitted {
		t.Fatal("a supervised task's long notes must be left out on a default first read")
	}
	before.Record(ctx, store, q.Session, q.TodoID, q.SpecRev, notes, time.Now())
	if _, ok, _ := store.TodoRead(ctx, "box/main", "todo_9"); !ok {
		t.Fatal("the read mark was not stored under a NUL-free key")
	}
	var after ReadTracker // a manager re-exec starts with an empty memory
	if after.Mode(ctx, store, q) != NotesFolded {
		t.Fatal("a restarted manager forgot that the reader has the notes")
	}
	after.Compacted(ctx, store, q.Session)
	var restarted ReadTracker
	for _, tr := range []*ReadTracker{&after, &restarted} {
		if tr.Mode(ctx, store, q) != NotesOmitted {
			t.Fatal("after compaction the reader must no longer be told it has the notes")
		}
	}
	after.Record(ctx, store, q.Session, q.TodoID, q.SpecRev, notes, time.Now())
	if after.Mode(ctx, store, q) != NotesFolded {
		t.Fatal("a read after compaction did not set the mark again")
	}
}

func TestOwnTodoUpdateRefreshesTheWritersReadMark(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var tracker ReadTracker
	old, edited := strings.Repeat("old notes ", 50), strings.Repeat("rewritten notes ", 50)
	tracker.Refresh(ctx, nil, "box\x00main", "todo_2", old, 4, edited, true, time.Now())
	if tracker.Mode(ctx, nil, NotesRead{Session: "box\x00main", TodoID: "todo_2", SpecRev: 4, Notes: edited}) != NotesFolded {
		t.Fatal("the writer of the notes got them back right after its own todo_update")
	}
	tracker.Refresh(ctx, nil, "box\x00main", "todo_2", edited, 5, edited, false, time.Now())
	if tracker.Mode(ctx, nil, NotesRead{Session: "box\x00main", TodoID: "todo_2", SpecRev: 5, Notes: edited}) != NotesFolded {
		t.Fatal("a done_when-only update by a reader who had the notes resent them")
	}
	tracker.Refresh(ctx, nil, "box\x00other", "todo_2", edited, 6, edited, false, time.Now())
	if tracker.Mode(ctx, nil, NotesRead{Session: "box\x00other", TodoID: "todo_2", SpecRev: 6, Notes: edited}) == NotesFolded {
		t.Fatal("an update by a reader who never read the notes must not hide them")
	}
}

func TestDecisionsWithoutQuestionsShowJustTheChoice(t *testing.T) {
	t.Parallel()
	snap := Snapshot{Decisions: []DecisionReading{
		{Row: managerstore.TodoDecisionRow{Choice: "Keep both formats"}},
		{Row: managerstore.TodoDecisionRow{Question: "Which first?", Choice: "CSV"}},
	}}
	if got := snap.Render(time.UTC); !strings.Contains(got, "decisions in force:\n- Keep both formats\n- Which first? → CSV\n") {
		t.Fatal(got)
	}
}

func TestOverviewCapsEvidenceAndDecisionsUnlessAsked(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	proof := "HEAD " + strings.Repeat("log line ", 200) + " RESULT_TAIL"
	snap := Snapshot{Layout: "2006-01-02 15:04", Overview: Overview{Line: "todo_1", CreatedAt: now, UpdatedAt: now, Managed: true,
		Criteria: []managerstore.TodoCriterion{{Criterion: "tests pass", State: "met", Evidence: proof}}}}
	for i := range 9 {
		q := fmt.Sprintf("question %d", i)
		if i >= 7 {
			q = "question 6" // a newer answer on the same question
		}
		snap.Decisions = append(snap.Decisions, DecisionReading{Row: managerstore.TodoDecisionRow{Question: q, Choice: fmt.Sprintf("choice %d", i)}})
	}
	out := snap.Render(time.UTC)
	if strings.Contains(out, proof) || !strings.Contains(out, "RESULT_TAIL") || !strings.Contains(out, "HEAD log line") {
		t.Fatalf("evidence was not cut around its middle:\n%s", out)
	}
	if _, line, _ := strings.Cut(out, "1. [met] tests pass\n   "); utf8.RuneCountInString(strings.SplitN(line, "\n", 2)[0]) != EvidenceRunes {
		t.Fatalf("evidence was not one line of %d runes:\n%s", EvidenceRunes, out)
	}
	if strings.Count(out, "\n- question") != MaxDecisions || !strings.Contains(out, "choice 8") || strings.Contains(out, "choice 7") ||
		strings.Contains(out, "choice 6") || !strings.Contains(out, "(+4 earlier decisions; include_notes=true)") {
		t.Fatalf("decisions were not capped to the newest per question:\n%s", out)
	}
	snap.FullEvidence, snap.AllDecisions = true, true
	full := snap.Render(time.UTC)
	if !strings.Contains(full, proof) || strings.Count(full, "\n- question") != 9 {
		t.Fatalf("explicit reads lost evidence or decisions:\n%s", full)
	}
}

// The line that stands for left-out notes counts their runes (CJK as one each) and names the spec_rev of a supervised
// task, which an unsupervised to-do has not.
func TestWriteOverviewOmitsNotesToOneLine(t *testing.T) {
	t.Parallel()
	notes := strings.Repeat("界", 1500) + "BEYOND"
	for _, c := range []struct {
		mode    NotesMode
		managed bool
		want    string
	}{
		{NotesOmitted, true, "notes: (omitted, 1506 characters, spec_rev=2; include_notes=true for full notes)\n"},
		{NotesOmitted, false, "notes: (omitted, 1506 characters; include_notes=true for full notes)\n"},
		{NotesFolded, true, "notes: (unchanged since you read them, 1506 characters, spec_rev=2; include_notes=true to re-read)\n"},
	} {
		var b strings.Builder
		WriteOverview(&b, Overview{Notes: notes, Managed: c.managed, SpecRevision: 2, NotesMode: c.mode}, time.UTC, "2006")
		if !strings.Contains(b.String(), c.want) || strings.Contains(b.String(), "界") {
			t.Fatalf("mode %d managed %v:\n%.300s", c.mode, c.managed, b.String())
		}
	}
}

// A criterion's evidence in a default read is one line of at most EvidenceRunes runes that keeps its conclusion;
// include_evidence=true shows it whole.
func TestOverviewSummarizesCJKEvidenceInOneLine(t *testing.T) {
	t.Parallel()
	proof := "命令 go test ./...\n" + strings.Repeat("输出一行正常\n", 100) + "结论：通过"
	o := Overview{Line: "todo_1", Managed: true, Criteria: []managerstore.TodoCriterion{{Criterion: "测试通过", State: "met", Evidence: proof}}}
	var b strings.Builder
	WriteOverview(&b, o, time.UTC, "2006")
	_, line, _ := strings.Cut(b.String(), "1. [met] 测试通过\n   ")
	line, _, _ = strings.Cut(line, "\n")
	if utf8.RuneCountInString(line) != EvidenceRunes || !strings.HasPrefix(line, "命令 go test ./... 输出一行正常") || !strings.HasSuffix(line, "结论：通过") {
		t.Fatalf("evidence summary of %d runes: %q", utf8.RuneCountInString(line), line)
	}
	o.FullEvidence = true
	var full strings.Builder
	WriteOverview(&full, o, time.UTC, "2006")
	if !strings.Contains(full.String(), proof) {
		t.Fatalf("include_evidence=true lost the evidence:\n%s", full.String())
	}
}

func TestWriteOverviewFoldsNotesToCompactPlaceholder(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	longNotes := strings.Repeat("detailed background requirement ", 100)
	base := Overview{
		Line:         `todo_1 "Task" [open, task]`,
		Title:        "Task",
		CreatedAt:    now,
		UpdatedAt:    now,
		Notes:        longNotes,
		Managed:      true,
		SpecRevision: 3,
		Criteria:     []managerstore.TodoCriterion{{Criterion: "tests pass", State: "met", Evidence: "go test ok"}},
	}

	var full, folded strings.Builder
	WriteOverview(&full, base, time.UTC, "2006-01-02 15:04")
	base.NotesMode = NotesFolded
	WriteOverview(&folded, base, time.UTC, "2006-01-02 15:04")

	if !strings.Contains(full.String(), "detailed background requirement") {
		t.Fatalf("full overview lost notes: %s", full.String())
	}
	if strings.Contains(folded.String(), "detailed background requirement") {
		t.Fatalf("folded overview leaked full notes: %s", folded.String())
	}
	wantHint := "notes: (unchanged since you read them, 3199 characters, spec_rev=3; include_notes=true to re-read)"
	if !strings.Contains(folded.String(), wantHint) {
		t.Fatalf("folded overview missing placeholder %q:\n%s", wantHint, folded.String())
	}
	if !strings.Contains(folded.String(), "1. [met] tests pass") {
		t.Fatalf("folded overview lost done_when:\n%s", folded.String())
	}
	if len(folded.String()) >= len(full.String())/4 {
		t.Fatalf("expected >75%% reduction: full=%d folded=%d", len(full.String()), len(folded.String()))
	}
}
