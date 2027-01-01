package turnctx

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// Main's board of open work. A message to the main conversation may carry it as a model-only block of the [Tasks
// Watch] kind, which it replaces: one line per open to-do with its id, who holds its next move, its phase and since
// when, its next check, a decision open on it and its stall, those whose move is Main's first. The block is whole on
// the conversation's first turn here, once its context was lost (ForgetBoard), and once BoardEvery turns passed since it
// last took a whole one; otherwise it carries only the lines that changed since the board the conversation is known to
// hold, and nothing while no line changed. A board's revision is the digest of its lines, so it moves exactly when a line would
// read differently (times are written as dates, never as ages). What a conversation holds is known from the receipt
// of the message that carried it (BoardDelivered), or, for a board a compaction hook delivered with its recovery
// (BoardRecovery), from the next message coming with nothing forgotten since. A lost receipt repeats the changes; a
// forgotten conversation (Keep, a restart) gets a whole board.

const (
	// BoardBytes bounds a board block: the least urgent to-dos past it are counted on a "+N more" line.
	BoardBytes = 2048
	// BoardEvery is the turn after a whole board on which it is sent whole again.
	BoardEvery = 20
	// BoardReceipt is the receipt item id that confirms a message carried a board.
	BoardReceipt = "board"

	boardTitle = 48 // bytes of a to-do's title on its line
	boardStall = 32 // bytes of its stall's words
	boardTime  = "01-02T15:04Z"
	boardAt    = "2006-01-02T15:04Z"
)

// BoardRow is one open to-do as the to-do projection reads it: Phase, Actor (next_actor) and Since from its view,
// Check its next supervision check, Decision the id of a decision open on it, Stalled the stall watch's words, Err
// the failure of a run that holds it as a short code (workerror.BoardCode).
type BoardRow struct {
	ID, Title, Phase, Actor, Parent string
	Hidden                          bool
	Steps                           *assistantwire.TodoStepCount
	WaitingOn, Unblocks             []assistantwire.TodoDependency
	Since, Check                    time.Time
	Decision, Stalled, Err          string
}

// boardView is a board as a conversation holds it: its revision, the line of each to-do it shows and how many open
// to-dos it counts past its budget.
type boardView struct {
	rev   string
	lines map[string]string
	more  int
}

// boardState is what a conversation was told of the board.
type boardState struct {
	held  *boardView // the board it is known to hold in its context; nil: none
	turns int        // turns since it took a whole board
	offer *boardView // the board the last answer brought it to, until a receipt confirms it
	whole bool       // that answer was a whole board
	hook  bool       // a compaction hook delivers the offer, with no receipt
}

type boardLine struct{ id, text string }

// MainWatch is the [Tasks Watch] line a message to the main conversation carries: none when its node takes the board,
// whose lines carry each stall, so a message never has both.
func MainWatch(board bool, line string) string {
	if board {
		return ""
	}
	return line
}

// ForgetBoard: conversation key holds no board any more, nor one on its way to it. Its next one is whole.
func (b *Book) ForgetBoard(key string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if c := b.convs[key]; c != nil {
		c.board = boardState{}
	}
}

// BoardTurn is what conversation key is told of the board of rows with its next message, and the digest of the
// receipt that confirms it; "" when it holds this board already.
func (b *Book) BoardTurn(key string, rows []BoardRow) (block, digest string) {
	if b == nil || key == "" {
		return "", ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	at := b.clock().UTC().Format(boardAt)
	st := &b.conv(key).board
	if st.hook { // a recovery still owed would have forgotten it
		st.held, st.turns, st.offer, st.hook = st.offer, 0, nil, false
	}
	st.turns++
	shown, view, open := boardOf(rows, at)
	whole := st.held == nil || st.turns >= BoardEvery
	if !whole && view.rev == st.held.rev {
		return "", ""
	}
	if !whole {
		var said bool
		block, said = boardDelta(st.held, view, shown, open, at)
		whole = !said
	}
	if whole {
		block = renderWhole(shown, view, at)
	}
	st.offer, st.whole = &view, whole
	return block, view.rev
}

// BoardRecovery is the whole board of rows for the compaction recovery a hook delivers to conversation key before its
// next step, with no receipt; the next BoardTurn takes it as held.
func (b *Book) BoardRecovery(key string, rows []BoardRow) string {
	if b == nil || key == "" {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	at := b.clock().UTC().Format(boardAt)
	st := &b.conv(key).board
	shown, view, _ := boardOf(rows, at)
	st.held, st.offer, st.whole, st.hook = nil, &view, true, true
	return renderWhole(shown, view, at)
}

// BoardDelivered takes the board receipts out of acks, the receipts of a message conversation key was delivered, and
// counts the board that message carried as held; the other receipts are returned.
func (b *Book) BoardDelivered(key string, acks []assistantwire.ViewErrorReceipt) []assistantwire.ViewErrorReceipt {
	if b == nil {
		return acks
	}
	var rest []assistantwire.ViewErrorReceipt
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, a := range acks {
		if a.ItemID != BoardReceipt {
			rest = append(rest, a)
			continue
		}
		c := b.convs[key]
		if c == nil || c.board.offer == nil || c.board.hook || c.board.offer.rev != a.Digest {
			continue
		}
		if c.board.held = c.board.offer; c.board.whole {
			c.board.turns = 0
		}
		c.board.offer = nil
	}
	return rest
}

// boardOrder sorts paths of references, leaving the caller's rows in place.
// A hidden ancestor is visible when it gives context to a visible child.
func boardOrder(rows []BoardRow) ([][]*BoardRow, map[string]*BoardRow) {
	open := make(map[string]*BoardRow, len(rows))
	for i := range rows {
		open[rows[i].ID] = &rows[i]
	}
	ancestors := map[*BoardRow]bool{}
	nodes := make([][3]*BoardRow, len(rows))
	paths := make([][]*BoardRow, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		path := nodes[i][:1]
		path[0] = row
		for id := row.Parent; id != "" && len(path) < cap(path); {
			parent := open[id]
			if parent == nil || slices.Contains(path, parent) {
				break
			}
			path = append(path, parent)
			id = parent.Parent
			if !row.Hidden && parent.Hidden {
				ancestors[parent] = true
			}
		}
		slices.Reverse(path)
		paths = append(paths, path)
	}
	paths = slices.DeleteFunc(paths, func(path []*BoardRow) bool {
		row := path[len(path)-1]
		return row.Hidden && !ancestors[row]
	})
	compare := func(a, b *BoardRow) int {
		if c := cmp.Compare(actorRank(a.Actor), actorRank(b.Actor)); c != 0 {
			return c
		}
		if (a.Stalled != "") != (b.Stalled != "") {
			if a.Stalled != "" {
				return -1
			}
			return 1
		}
		if c := a.Since.Compare(b.Since); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	}
	slices.SortStableFunc(paths, func(a, b []*BoardRow) int {
		return slices.CompareFunc(a, b, compare)
	})
	return paths, open
}

// boardOf keeps every open ID for the delta, even when its line does not fit.
func boardOf(rows []BoardRow, at string) ([]boardLine, boardView, map[string]*BoardRow) {
	paths, open := boardOrder(rows)
	var shown []boardLine
	size := 0
	for _, path := range paths {
		r := path[len(path)-1]
		line := prompts.BoardLine{ID: r.ID, Actor: r.Actor, Phase: r.Phase,
			Since: stamp(r.Since), Check: stamp(r.Check), Decision: r.Decision, Stalled: clip(r.Stalled, boardStall), Err: clip(r.Err, boardStall),
			Title: clip(r.Title, boardTitle), Subtask: r.Parent != ""}
		if steps := r.Steps; steps != nil {
			line.Steps = prompts.TaskProgress{Done: steps.Done, Total: steps.Total, Running: steps.Running, Queued: steps.Queued}
		}
		for _, dep := range r.WaitingOn {
			line.WaitingOn = append(line.WaitingOn, dep.ID)
		}
		for _, dep := range r.Unblocks {
			line.Unblocks = append(line.Unblocks, dep.ID)
		}
		text := prompts.RenderBoardLine(line)
		if len(path) == 3 {
			text = "  " + text
		}
		candidate := append(shown, boardLine{id: r.ID, text: text})
		// Each line adds its text and a newline. The "+N more" footer can
		// only shrink, so remeasure at the boundary before dropping a line.
		size += len(text) + 1
		if len(shown) == 0 || size > BoardBytes {
			size = len(renderWhole(candidate, boardView{rev: "00000000", more: len(paths) - len(candidate)}, at))
			if size > BoardBytes {
				break
			}
		}
		shown = candidate
	}
	view := boardView{lines: make(map[string]string, len(shown)), more: len(paths) - len(shown)}
	h := sha256.New()
	for _, l := range shown {
		view.lines[l.id] = l.text
		h.Write([]byte(l.text + "\n"))
	}
	h.Write([]byte("+" + strconv.Itoa(view.more)))
	view.rev = hex.EncodeToString(h.Sum(nil))[:8]
	return shown, view, open
}

// boardDelta is the block that brings a conversation holding held to view: the lines that changed or came, and the
// to-dos that closed. False when only a whole board can say it: a to-do still open left the lines (others pushed it
// past the budget), the count past the budget fell to none, or the changes are over the budget.
func boardDelta(held *boardView, view boardView, shown []boardLine, open map[string]*BoardRow, at string) (string, bool) {
	var lines, closed []string
	for _, l := range shown {
		if held.lines[l.id] != l.text {
			lines = append(lines, l.text)
		}
	}
	for id := range held.lines {
		if _, ok := view.lines[id]; ok {
			continue
		}
		if open[id] != nil {
			return "", false
		}
		closed = append(closed, id)
	}
	slices.Sort(closed)
	more := 0
	if view.more != held.more {
		if view.more == 0 {
			return "", false
		}
		more = view.more
	}
	block := prompts.RenderBoard(prompts.Board{Revision: view.rev, Base: held.rev, At: at, Lines: lines, Closed: closed, More: more})
	return block, len(block) <= BoardBytes
}

func renderWhole(shown []boardLine, view boardView, at string) string {
	lines := make([]string, len(shown))
	for i, l := range shown {
		lines[i] = l.text
	}
	return prompts.RenderBoard(prompts.Board{Revision: view.rev, At: at, Lines: lines, More: view.more})
}

// actorRank orders the board by who holds the move: Main's own first, then the owner's, a supervisor's, the system's
// and someone else's.
func actorRank(actor string) int {
	switch actor {
	case assistantwire.TodoNextActorMain:
		return 0
	case assistantwire.TodoNextActorOwner:
		return 1
	case assistantwire.TodoNextActorSupervisor:
		return 2
	case assistantwire.TodoNextActorSystem:
		return 3
	case assistantwire.TodoNextActorExternal:
		return 4
	}
	return 5
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(boardTime)
}

// clip is s on one line within n bytes, cut on a rune boundary ("…" marks a cut).
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n-len("…")], "") + "…"
}
