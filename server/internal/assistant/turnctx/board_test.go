package turnctx

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

var boardNow = time.Date(2026, 12, 15, 10, 5, 0, 0, time.UTC)

// boardRows are n open to-dos as a busy main conversation has them: every next actor, half with a check due, some
// with a decision open or a stall.
func boardRows(n int) []BoardRow {
	actors := []string{assistantwire.TodoNextActorMain, assistantwire.TodoNextActorOwner, assistantwire.TodoNextActorSupervisor,
		assistantwire.TodoNextActorSystem, assistantwire.TodoNextActorExternal}
	rows := make([]BoardRow, n)
	for i := range rows {
		r := BoardRow{ID: fmt.Sprintf("todo_%016x", 0x1b2c3d4e5f60000+i), Title: fmt.Sprintf("Make the export job %d stream its rows to the archive", i),
			Phase: assistantwire.TodoPhaseWorking, Actor: actors[i%len(actors)], Since: boardNow.Add(-time.Duration(i+1) * 17 * time.Minute)}
		if i%2 == 0 {
			r.Check = boardNow.Add(time.Duration(i+1) * 9 * time.Minute)
		}
		if i%7 == 3 {
			r.Decision = fmt.Sprintf("dec_%08x", i)
		}
		if i%9 == 4 {
			r.Stalled = "worker offline"
		}
		rows[i] = r
	}
	return rows
}

func newBoardBook() (*Book, *time.Time) {
	now := boardNow
	return New(func() time.Time { return now }), &now
}

// BenchmarkBoardTurn includes unchanged turns and the periodic whole board,
// with a receipt for every block that Main takes.
func BenchmarkBoardTurn(b *testing.B) {
	for _, n := range []int{1, 8, 40, 250, 1000} {
		b.Run(fmt.Sprintf("open=%d", n), func(b *testing.B) {
			rows := boardRows(n)
			book, _ := newBoardBook()
			b.ReportAllocs()
			for b.Loop() {
				if block, rev := book.BoardTurn("main", rows); block != "" {
					book.BoardDelivered("main", []assistantwire.ViewErrorReceipt{{ItemID: BoardReceipt, Digest: rev}})
				}
			}
		})
	}
}

// told is what key is told of rows with its next message, its receipt confirmed when ack.
func told(t *testing.T, b *Book, key string, rows []BoardRow, recovery string, ack bool) (string, string) {
	t.Helper()
	if recovery != "" {
		b.ForgetBoard(key) // still owed: its context is lost
	}
	block, rev := b.BoardTurn(key, rows)
	if block != "" && len(block) > BoardBytes {
		t.Fatalf("a board block of %d bytes, over %d:\n%s", len(block), BoardBytes, block)
	}
	if ack && block != "" {
		if rest := b.BoardDelivered(key, []assistantwire.ViewErrorReceipt{{ItemID: BoardReceipt, Digest: rev}, {ItemID: "other", Digest: "x"}}); len(rest) != 1 || rest[0].ItemID != "other" {
			t.Fatalf("BoardDelivered kept %+v", rest)
		}
	}
	return block, rev
}

func boardLines(block string) []string {
	lines := strings.Split(block, "\n")
	return lines[2 : len(lines)-1] // the opening tag and the header sentence; the closing tag
}

func TestBoardShowsTheTopicOfAnActionableSlice(t *testing.T) {
	b, _ := newBoardBook()
	rows := []BoardRow{
		{ID: "todo_leaf", Parent: "todo_topic", Actor: "main"},
		{ID: "todo_other", Parent: "todo_root", Actor: "owner"},
		{ID: "todo_topic", Parent: "todo_root", Actor: "supervisor", Hidden: true},
		{ID: "todo_hidden", Parent: "todo_topic", Actor: "supervisor", Hidden: true},
		{ID: "todo_root", Actor: "supervisor"},
	}
	block, _ := told(t, b, "main", rows, "", false)
	var got []string
	for _, l := range boardLines(block) {
		got = append(got, strings.SplitN(l, " next=", 2)[0])
	}
	if want := []string{"todo_root", "  todo_other", "  todo_topic", "    todo_leaf"}; !slices.Equal(got, want) {
		t.Fatalf("board order %q, want %q", got, want)
	}
}

func TestTheBoardPutsMainsMovesFirstAndClipsEachLine(t *testing.T) {
	t.Parallel()
	b, _ := newBoardBook()
	rows := []BoardRow{
		{ID: "todo_ext", Title: "Wait for the vendor", Phase: "waiting", Actor: assistantwire.TodoNextActorExternal, Since: boardNow.Add(-5 * time.Hour)},
		{ID: "todo_sys", Title: "Agent runs the build", Phase: "working", Actor: assistantwire.TodoNextActorSystem, Since: boardNow.Add(-time.Hour)},
		{ID: "todo_main_new", Title: "Review the export\nsecond line", Phase: "ready", Actor: assistantwire.TodoNextActorMain, Since: boardNow.Add(-time.Minute)},
		{ID: "todo_owner", Title: strings.Repeat("Ask the owner about the release window ", 4), Phase: "needs_you", Actor: assistantwire.TodoNextActorOwner,
			Since: boardNow.Add(-2 * time.Hour), Decision: "dec_1"},
		{ID: "todo_main_old", Title: "Plan the migration", Phase: "ready", Actor: assistantwire.TodoNextActorMain, Since: boardNow.Add(-3 * time.Hour),
			Check: time.Date(2026, 12, 15, 11, 0, 0, 0, time.FixedZone("x", 3600))},
		{ID: "todo_main_stalled", Title: "Fix the queue", Phase: "working", Actor: assistantwire.TodoNextActorMain, Since: boardNow.Add(-time.Minute),
			Stalled: "supervisor idle, no check set at all for a long while"},
		{ID: "todo_sup", Title: "Supervised docs", Phase: "working", Actor: assistantwire.TodoNextActorSupervisor, Since: boardNow},
	}
	block, rev := told(t, b, "main", rows, "", false)
	var ids []string
	for _, l := range boardLines(block) {
		ids = append(ids, strings.Fields(l)[0])
	}
	want := []string{"todo_main_stalled", "todo_main_old", "todo_main_new", "todo_owner", "todo_sup", "todo_sys", "todo_ext"}
	if !slices.Equal(ids, want) {
		t.Fatalf("order %v, want %v:\n%s", ids, want, block)
	}
	for _, want := range []string{
		`<persona-context kind="tasks-watch" rev="` + rev + `">`,
		"The newest board replaces every earlier one; todo_get id=<id> gives detail.",
		"As of 2026-12-15T10:05Z.",
		`todo_main_stalled next=main working since=12-15T10:04Z stalled="supervisor idle, no check set…" · Fix the queue`,
		"todo_main_old next=main ready since=12-15T07:05Z check=12-15T10:00Z · Plan the migration",
		"todo_main_new next=main ready since=12-15T10:04Z · Review the export second line",
		"todo_owner next=owner needs_you since=12-15T08:05Z decision=dec_1 · Ask the owner about the release window Ask th…",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("the board lacks %q:\n%s", want, block)
		}
	}
	if strings.Contains(block, "more: todo_list") {
		t.Errorf("seven to-dos fit, yet the board counts more:\n%s", block)
	}
}

// The board stays within its budget however many to-dos are open, and counts those past it. Measured: what Main
// reads with a whole board at 1, 10 and 40 open to-dos.
func TestTheBoardStaysWithinItsBudgetAndCountsTheRest(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 1, 10, 40} {
		b, _ := newBoardBook()
		block, _ := told(t, b, "main", boardRows(n), "", false)
		shown := len(boardLines(block))
		t.Logf("whole board, %d open to-dos: %d bytes (~%d tokens), %d lines", n, len(block), (len(block)+2)/3, shown)
		switch {
		case n == 0:
			if !strings.Contains(block, "No open to-dos.") {
				t.Errorf("an empty board says nothing of it:\n%s", block)
			}
		case n <= 10:
			if shown != n || strings.Contains(block, " more: todo_list") {
				t.Errorf("%d to-dos: %d lines:\n%s", n, shown, block)
			}
		default:
			more := fmt.Sprintf("+%d more: todo_list", n-(shown-1))
			if !strings.Contains(block, more) || shown-1 < 10 {
				t.Errorf("%d to-dos: want %q and at least ten lines:\n%s", n, more, block)
			}
		}
	}
}

// Adding the second line removes the footer or shortens its count by one digit.
// A single byte decides whether the line fits after that change.
func TestBoardAccountsForTheShrinkingFooterAtTheByteLimit(t *testing.T) {
	t.Parallel()
	at := boardNow.Format(boardAt)
	for _, n := range []int{2, 11, 101} {
		rows := make([]BoardRow, n)
		for i := range rows {
			rows[i] = BoardRow{ID: fmt.Sprintf("todo_%03d", i), Phase: "waiting", Title: "Verify résumé"}
		}
		rows[1].WaitingOn = []assistantwire.TodoDependency{{ID: "todo_dependency"}}
		lines, view, _ := boardOf(rows, at)
		view.more = n - 2
		padding := BoardBytes - len(renderWhole(lines[:2], view, at))
		rows[1].WaitingOn[0].ID += strings.Repeat("x", padding)
		lines, view, _ = boardOf(rows, at)
		if len(lines) != 2 || view.more != n-2 || len(renderWhole(lines, view, at)) != BoardBytes {
			t.Fatalf("%d rows at the limit: shown=%d more=%d", n, len(lines), view.more)
		}
		rows[1].WaitingOn[0].ID += "x"
		lines, view, _ = boardOf(rows, at)
		if len(lines) != 1 || view.more != n-1 {
			t.Fatalf("%d rows one byte over: shown=%d more=%d", n, len(lines), view.more)
		}
	}
}

// The revision is the board's lines: rows in another order, or a field no line shows, give the same; every field a
// line shows gives another.
func TestTheBoardRevisionMovesExactlyWhenALineWould(t *testing.T) {
	t.Parallel()
	rows := boardRows(5)
	rev := func(rows []BoardRow) string {
		_, view, _ := boardOf(rows, "x")
		return view.rev
	}
	base := rev(rows)
	shuffled := slices.Clone(rows)
	slices.Reverse(shuffled)
	if rev(shuffled) != base {
		t.Fatal("the same rows in another order moved the revision")
	}
	same := slices.Clone(rows)
	same[0].Since = same[0].Since.Add(20 * time.Second) // within the minute a line shows
	if rev(same) != base {
		t.Fatal("a change no line shows moved the revision")
	}
	for field, change := range map[string]func(*BoardRow){
		"title":    func(r *BoardRow) { r.Title = "Now " + r.Title },
		"phase":    func(r *BoardRow) { r.Phase = assistantwire.TodoPhaseWaiting },
		"actor":    func(r *BoardRow) { r.Actor = assistantwire.TodoNextActorSystem },
		"since":    func(r *BoardRow) { r.Since = r.Since.Add(time.Minute) },
		"check":    func(r *BoardRow) { r.Check = boardNow.Add(time.Hour) },
		"decision": func(r *BoardRow) { r.Decision = "dec_new" },
		"stalled":  func(r *BoardRow) { r.Stalled = "worker offline" },
	} {
		changed := slices.Clone(rows)
		change(&changed[1])
		if rev(changed) == base {
			t.Errorf("a changed %s left the revision", field)
		}
	}
}

// Once a whole board is confirmed, a message carries only the lines that changed or came and the to-dos that closed,
// nothing while no line changed, and a lost receipt repeats the changes.
func TestTheBoardSendsOnlyItsChanges(t *testing.T) {
	t.Parallel()
	b, _ := newBoardBook()
	rows := boardRows(4)
	whole, rev1 := told(t, b, "main", rows, "", true)
	if strings.Contains(whole, "[Board changes") {
		t.Fatalf("the first turn got changes:\n%s", whole)
	}
	if block, digest := told(t, b, "main", rows, "", true); block != "" || digest != "" {
		t.Fatalf("nothing changed, yet the turn carries %q (%s)", block, digest)
	}
	next := slices.Clone(rows)
	next[1].Phase = assistantwire.TodoPhaseWaiting // changed
	next = slices.Delete(next, 2, 3)               // closed
	added := BoardRow{ID: "todo_added", Title: "A new one", Phase: assistantwire.TodoPhaseTodo, Actor: assistantwire.TodoNextActorMain, Since: boardNow}
	next = append(next, added)
	delta, rev2 := told(t, b, "main", next, "", false)
	if strings.Contains(delta, "The newest board replaces") {
		t.Fatalf("a delta tells Main to discard unchanged rows:\n%s", delta)
	}
	lines := boardLines(delta)
	if rev2 == rev1 || !strings.Contains(delta, "[Board changes since rev "+rev1+"]") || len(lines) != 3 ||
		!strings.HasPrefix(lines[0], "todo_added next=main todo since=12-15T10:05Z") ||
		!strings.HasPrefix(lines[1], rows[1].ID+" next=owner waiting") || lines[2] != rows[2].ID+" closed" {
		t.Fatalf("changes:\n%s", delta)
	}
	if again, _ := told(t, b, "main", next, "", true); again != delta {
		t.Fatalf("after a lost receipt the changes were not repeated:\n%s\nwant\n%s", again, delta)
	}
	if block, _ := told(t, b, "main", next, "", true); block != "" {
		t.Fatalf("confirmed changes were sent again:\n%s", block)
	}
}

// Delivery: whole on the first turn, once its context is lost, on a new main conversation and every BoardEvery turns; changes only when the revision moved; nothing otherwise; never both the board
// and the [Tasks Watch] line.
func TestTheBoardIsWholeAtTheTurnsThatNeedIt(t *testing.T) {
	t.Parallel()
	b, now := newBoardBook()
	rows := boardRows(3)
	whole := func(block string) bool { return strings.Contains(block, "[Board] Open to-dos") }
	if block, _ := told(t, b, "main", rows, "", true); !whole(block) {
		t.Fatalf("first turn:\n%s", block)
	}
	if block, _ := told(t, b, "main", rows, "recovery-1", true); !whole(block) {
		t.Fatalf("after a compaction:\n%s", block)
	}
	if block, _ := told(t, b, "main-after-rollover", rows, "", true); !whole(block) {
		t.Fatalf("a new main conversation:\n%s", block)
	}
	*now = now.Add(time.Hour)
	for turn := 1; turn < BoardEvery; turn++ {
		if block, _ := told(t, b, "main", rows, "", true); block != "" {
			t.Fatalf("turn %d with nothing changed carries:\n%s", turn, block)
		}
	}
	if block, _ := told(t, b, "main", rows, "", true); !whole(block) || !strings.Contains(block, "As of 2026-12-15T11:05Z.") {
		t.Fatalf("turn %d:\n%s", BoardEvery, block)
	}
	if block, _ := told(t, b, "main", rows, "", true); block != "" {
		t.Fatalf("the turn after a whole board carries:\n%s", block)
	}
	moved := slices.Clone(rows)
	moved[0].Decision = "dec_9"
	if block, _ := told(t, b, "main", moved, "", true); whole(block) || !strings.Contains(block, "decision=dec_9") {
		t.Fatalf("a moved revision:\n%s", block)
	}
	if MainWatch(true, "[Tasks Watch] stalled=1 (todo_1: worker offline 3m)") != "" {
		t.Fatal("a message with the board also carries the [Tasks Watch] line")
	}
	if line := "[Tasks Watch] stalled=1 (todo_1: worker offline 3m)"; MainWatch(false, line) != line {
		t.Fatal("a node without the board lost the [Tasks Watch] line")
	}
}

// A to-do pushed past the budget while still open, or the count past it falling to none, takes a whole board: only it
// can say so without calling an open to-do closed.
func TestTheBoardIsWholeWhenChangesCannotSayIt(t *testing.T) {
	t.Parallel()
	b, _ := newBoardBook()
	rows := boardRows(40)
	told(t, b, "main", rows, "", true)
	urgent := slices.Clone(rows)
	for i := range 6 {
		urgent = append(urgent, BoardRow{ID: fmt.Sprintf("todo_urgent_%d", i), Title: "Urgent", Phase: "ready", Actor: assistantwire.TodoNextActorMain, Since: boardNow})
	}
	if block, _ := told(t, b, "main", urgent, "", true); !strings.Contains(block, "[Board] Open to-dos") {
		t.Fatalf("to-dos pushed past the budget went out as changes:\n%s", block)
	}
	if block, _ := told(t, b, "main", boardRows(3), "", true); !strings.Contains(block, "[Board] Open to-dos") {
		t.Fatalf("the count past the budget fell to none in changes:\n%s", block)
	}
}

// A compaction hook delivers the whole board with its recovery and no receipt: the next message's answer, owing no
// recovery, counts it as held; one still owing it gets a whole board again.
func TestABoardAHookDeliversIsHeldOnceItsRecoveryIsNoLongerOwed(t *testing.T) {
	t.Parallel()
	b, _ := newBoardBook()
	rows := boardRows(3)
	told(t, b, "main", rows, "", true)
	hook := b.BoardRecovery("main", rows)
	if !strings.Contains(hook, "[Board] Open to-dos") {
		t.Fatalf("the hook's board:\n%s", hook)
	}
	if b.BoardDelivered("main", []assistantwire.ViewErrorReceipt{{ItemID: BoardReceipt, Digest: "anything"}}) != nil {
		t.Fatal("a board receipt was passed on")
	}
	if block, _ := told(t, b, "main", rows, "", true); block != "" {
		t.Fatalf("after the hook delivered it, the board was sent again:\n%s", block)
	}
	b.BoardRecovery("main", rows)
	if block, _ := told(t, b, "main", rows, "recovery-2", false); !strings.Contains(block, "[Board] Open to-dos") {
		t.Fatalf("the hook did not deliver, yet the next message has no whole board:\n%s", block)
	}
}

func TestTheBoardRendersRunningAndQueuedSubtaskCounts(t *testing.T) {
	t.Parallel()
	b, _ := newBoardBook()
	rows := []BoardRow{{ID: "todo_group", Title: "Prepare release", Phase: "working", Actor: assistantwire.TodoNextActorSystem,
		Steps: &assistantwire.TodoStepCount{Done: 1, Total: 4, Running: 2, Queued: 1}}}
	block, _ := told(t, b, "conv_main", rows, "", true)
	if !strings.Contains(block, `<persona-context kind="tasks-watch"`) ||
		!strings.Contains(block, "todo_group next=system working subtasks=1/4 running=2 queued=1 · Prepare release") {
		t.Fatalf("Main's rendered Tasks Watch lost subtask counts:\n%s", block)
	}
	t.Log(block)
	rows[0].Steps = &assistantwire.TodoStepCount{Done: 1, Total: 4, Running: 1, Queued: 2}
	block, _ = told(t, b, "conv_main", rows, "", false)
	if !strings.Contains(block, "subtasks=1/4 running=1 queued=2") {
		t.Fatalf("Main's Tasks Watch delta lost subtask counts:\n%s", block)
	}
}
