package rooms

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

// What the assistant's side of the rooms does with them.

// retries are the pauses before a turn that failed is told again; after the last, a new line tries again.
var retries = [...]time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute}

// personOf is a side as a page shows it.
func personOf(p roomstore.Person) assistantwire.RoomPerson {
	var profile assistantwire.RoomProfile
	_ = json.Unmarshal(p.Profile, &profile)
	return assistantwire.RoomPerson{Side: p.Side, Name: profile.Name, Assistant: profile.Assistant, Hue: profile.Hue, Look: profile.Look,
		Team: profile.Team, Left: p.Left != nil, Photo: photoHash(profile.Photo), AssistantPhoto: photoHash(profile.AssistantPhoto)}
}

func photoHash(url string) string {
	data, ok := photoData(url)
	if !ok {
		return ""
	}
	return hashJPEG(data)
}

func hashJPEG(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// view is r as this side knows it.
func (d *Domain) view(ctx context.Context, r roomstore.Room, me string) (Room, error) {
	mine, _ := person(r, me)
	out := Room{ID: r.ID, Name: r.Name, State: state(r), Me: personOf(mine), Session: r.Session, At: r.Created}
	other, ok := partner(r, me)
	out.TasksReady = d.TasksReady(r, me)
	out.CanAsk = r.Name != "" || ok && other.Groups
	for _, p := range r.People {
		if p.Side != me && p.Left == nil {
			out.Others = append(out.Others, personOf(p))
		}
	}
	unread, last, err := d.store().Unread(ctx, r.ID, me, r.Seen)
	if err != nil {
		return out, err
	}
	if !last.IsZero() {
		out.At = last
	}
	out.Unread = unread
	if r.Name != "" {
		rooms, err := d.store().Rooms(ctx)
		if err != nil {
			return out, err
		}
		links := openLinks(rooms, me)
		for _, p := range out.Others {
			if _, ok := links[p.Side]; !ok {
				out.Unlinked = append(out.Unlinked, p.Side)
			}
		}
	}
	return out, nil
}

// peopleOf are a room's sides as a page shows them.
func peopleOf(r roomstore.Room) map[string]assistantwire.RoomPerson {
	people := map[string]assistantwire.RoomPerson{}
	for _, p := range r.People {
		people[p.Side] = personOf(p)
	}
	return people
}

// linesOf are lines with who wrote them; an event of somebody who left names them.
func linesOf(lines []roomstore.Line, r roomstore.Room, me string) []LineOf {
	people := peopleOf(r)
	out := make([]LineOf, 0, len(lines))
	for _, l := range lines {
		who := people[l.Side]
		v := LineOf{ID: l.ID, ReplyTo: l.ReplyTo, Seq: l.Seq, Kind: l.Kind, Side: l.Side, Name: who.Name, Person: who.Name, Assistant: l.Assistant,
			Mine: l.Side == me, At: l.At}
		v.RepeatedRequest, v.Stopped = l.Repeated, l.Stopped
		if l.Assistant {
			v.Name = who.Assistant
		}
		switch l.Kind {
		case assistantwire.RoomKindSaid:
			body := saidBody(l)
			v.Text, v.Outcome, v.RoomTaskID = body.Text, body.Outcome, body.RoomTaskID
			if len(body.Attachments) > 0 {
				v.Files = &FileRef{Room: l.Room, Line: l.ID}
			}
		case assistantwire.RoomKindRoomTask:
			a := moveBody(l)
			v.Text, v.RoomTaskID, v.Task, v.Links = a.Text, a.RoomTaskID, l.Task, a.Links
		case assistantwire.RoomKindTask:
			b := taskBody(l)
			v.Card, v.Title, v.State = b.Card, b.Title, b.State
		case assistantwire.RoomKindAsk:
			v.Text = askBody(l).Question
		case assistantwire.RoomKindEvent:
			b := eventBody(l)
			if v.What = b.What; b.What == assistantwire.RoomLeft {
				v.Side, v.Name, v.Person, v.Mine = b.Side, people[b.Side].Name, people[b.Side].Name, b.Side == me
			}
		}
		out = append(out, v)
	}
	return out
}

// roomOfSession is the room whose conversation session is.
func (d *Domain) roomOfSession(ctx context.Context, session string) (roomstore.Room, bool, error) {
	st := d.store()
	if session == "" || st == nil {
		return roomstore.Room{}, false, nil
	}
	// Snapshot the opening before reading the store. Admit takes ownership
	// before this reservation is released.
	var opening string
	d.mu.Lock()
	for id, l := range d.rooms {
		if l.binding.session == session {
			opening = id
			break
		}
	}
	d.mu.Unlock()
	rooms, err := st.Rooms(ctx)
	if err != nil {
		return roomstore.Room{}, false, err
	}
	for _, r := range rooms {
		if r.Removed == nil && (r.Session == session || r.ID == opening) {
			r.Session = session
			return r, true, nil
		}
	}
	return roomstore.Room{}, false, nil
}

// OfSession is the room whose conversation session is.
func (d *Domain) OfSession(ctx context.Context, session string) (Room, bool, error) {
	r, found, err := d.roomOfSession(ctx, session)
	if err != nil || !found {
		return Room{}, false, err
	}
	me, err := d.self(ctx)
	if err != nil {
		return Room{}, false, err
	}
	room, err := d.view(ctx, r, me)
	return room, err == nil, err
}

// Conversations are the chats' conversations, each with its chat, read without counting anything.
func (d *Domain) Conversations(ctx context.Context) (map[string]string, error) {
	st := d.store()
	if st == nil {
		return nil, nil
	}
	rooms, err := st.Rooms(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, r := range rooms {
		if r.Session != "" && r.Removed == nil {
			out[r.Session] = r.ID
		}
	}
	return out, nil
}

// List is every room, the latest first.
func (d *Domain) List(ctx context.Context) ([]Room, error) {
	st := d.store()
	if st == nil {
		return nil, nil
	}
	me, err := d.self(ctx)
	if err != nil {
		return nil, err
	}
	rooms, err := st.Rooms(ctx)
	if err != nil {
		return nil, err
	}
	var out []Room
	for _, r := range rooms {
		if r.Removed != nil {
			continue
		}
		room, err := d.view(ctx, r, me)
		if err != nil {
			return nil, err
		}
		out = append(out, room)
	}
	slices.SortStableFunc(out, func(a, b Room) int { return b.At.Compare(a.At) })
	return out, nil
}

// Observe records what Main actually saw or addressed. The private review
// persists this cursor when it registers the wait.
func (d *Domain) Observe(session, room string, seq int64, line string) {
	d.with(room, func(l *live) {
		o := &l.observed
		if o.session != session {
			o.seq = 0
		}
		if o.session == session && line == "" && seq <= o.seq {
			return
		}
		o.session, o.seq, o.line = session, max(o.seq, seq), line
	})
}

func (d *Domain) WaitCursor(ctx context.Context, room, session string) (int64, string, error) {
	if _, _, err := d.openRoom(ctx, room); err != nil {
		return 0, "", err
	}
	d.mu.Lock()
	o := d.live(room).observed
	d.mu.Unlock()
	if o.session == session {
		return o.seq, o.line, nil
	}
	// A first wait without a preceding tool observes the current end.
	seq, err := d.store().Last(ctx, room)
	return seq, "", err
}

func (d *Domain) PeerMessagesAfter(ctx context.Context, room string, seq int64) (roomstore.PeerMessages, error) {
	me, err := d.self(ctx)
	if err != nil {
		return nil, err
	}
	return d.store().PeerMessagesAfter(ctx, room, me, seq)
}

// Read is who is in room, its cards, its open questions and its lines: those after a number, or the newest ones without
// one, our own that have not left last. At most 50 lines or 16 KB.
func (d *Domain) Read(ctx context.Context, room string, after int64) (Page, error) {
	r, me, err := d.find(ctx, room)
	if err != nil {
		return Page{}, err
	}
	view, err := d.view(ctx, r, me)
	if err != nil {
		return Page{}, err
	}
	st := d.store()
	// Votes are visible through open questions, not as page lines. Read
	// them first so their cursor cannot skip a message arriving mid-read.
	asked, err := st.Questions(ctx, room)
	if err != nil {
		return Page{}, err
	}
	newest, older, err := st.Page(ctx, room, 0, readLines)
	if err != nil {
		return Page{}, err
	}
	// Ours that have not left, but for the words the owner holds back.
	var unsent []roomstore.Line
	numbered := newest[:0:0]
	for _, l := range newest {
		switch {
		case l.Seq != 0:
			numbered = append(numbered, l)
		case l.Held == "":
			unsent = append(unsent, l)
		}
	}
	page := Page{Room: view}
	if len(numbered) > 0 {
		page.Cursor = numbered[len(numbered)-1].Seq
	}
	book, err := d.taskBook(ctx, r, me, "")
	if err != nil {
		return Page{}, err
	}
	page.Tasks, err = book.list("active", 0)
	if err != nil {
		return Page{}, err
	}
	var lines []roomstore.Line
	if after > 0 {
		if numbered, err = st.PageAfter(ctx, room, after, readLines+1); err != nil {
			return Page{}, err
		}
		lines = fit(append(numbered, unsent...))
		page.More = len(lines) < len(numbered)
		if page.More && len(lines) > 0 {
			page.Cursor = lines[len(lines)-1].Seq
		}
	} else {
		all := append(numbered, unsent...)
		slices.Reverse(all)
		lines = fit(all)
		slices.Reverse(lines)
		page.Earlier = older || len(lines) < len(all)
	}
	cards, err := st.Cards(ctx, room)
	if err != nil {
		return Page{}, err
	}
	cards = slices.DeleteFunc(cards, func(c roomstore.Line) bool { return taskBody(c).State == assistantwire.RoomCardGone })
	page.Lines, page.Cards = linesOf(lines, r, me), linesOf(cards, r, me)
	talk, err := st.Talk(ctx, room, talkLines)
	if err != nil {
		return Page{}, err
	}
	talk = book.exchanges(talk)
	c := classify(talk)
	visible := make(map[string]*LineOf, len(page.Lines))
	for i := range page.Lines {
		visible[page.Lines[i].ID] = &page.Lines[i]
	}
	for _, l := range talk {
		if line := visible[l.ID]; line != nil {
			line.RepeatedRequest, line.Stopped = l.Repeated, l.Stopped
			if replies := c.answersFor(l.ID); len(replies) > 0 {
				line.Replies = linesOf(replies, r, me)
			}
		}
	}
	people := peopleOf(r)
	for _, q := range questions(asked, r.People) {
		if q.closed == nil {
			page.Questions = append(page.Questions, q.view(me, people))
			if !page.More {
				for _, answer := range q.answers {
					page.Cursor = max(page.Cursor, answer.Seq)
				}
			}
		}
	}
	return page, nil
}

// TaskRead adds verified responses to the actions on this page. An answer
// can be an ordinary message without a contextual task pointer.
type TaskRead struct {
	assistantwire.RoomTaskDetail
	Replies map[string][]assistantwire.RoomLine `json:"replies,omitempty"`
}

func (d *Domain) ReadTask(ctx context.Context, room, task string, after int64) (TaskRead, error) {
	page, err := d.TaskDetail(ctx, room, task, after)
	if err != nil {
		return TaskRead{}, err
	}
	r, me, err := d.find(ctx, room)
	if err != nil {
		return TaskRead{}, err
	}
	talk, err := d.turnTalk(ctx, r, me)
	if err != nil {
		return TaskRead{}, err
	}
	c := classify(talk)
	out := TaskRead{RoomTaskDetail: page, Replies: map[string][]assistantwire.RoomLine{}}
	for _, l := range page.History {
		for _, reply := range c.answersFor(l.ID) {
			if reply.Seq <= page.AsOfSeq {
				out.Replies[l.ID] = append(out.Replies[l.ID], assistantwire.RoomLine{ID: reply.ID, Side: reply.Side, Seq: reply.Seq, Assistant: true, Kind: reply.Kind, At: reply.At, Body: visibleBody(reply)})
			}
		}
	}
	return out, nil
}

// TrackedAnswer closes the race between publishing a question and arming
// its private check. Both paths use the same verified aggregate.
func (d *Domain) TrackedAnswer(ctx context.Context, room, call string) (bool, error) {
	r, me, err := d.find(ctx, room)
	if err != nil {
		return false, err
	}
	talk, err := d.turnTalk(ctx, r, me)
	if err != nil {
		return false, err
	}
	c := classify(talk)
	return c.typed[call] && !c.stopped[call] && c.needsReview(c.answersFor(call), me), nil
}

// fit is the first of lines that a read holds.
func fit(lines []roomstore.Line) []roomstore.Line {
	size, n := 0, 0
	for n < len(lines) && n < readLines {
		if size += len(lineText(lines[n])); size > readBytes && n > 0 {
			break
		}
		n++
	}
	return lines[:n:n]
}

// Free says that session's turn ended: what waited for it goes in now.
func (d *Domain) Free(session string) {
	r, found, err := d.roomOfSession(d.background(), session)
	if err != nil || !found {
		return
	}
	resume := false
	d.with(r.ID, func(l *live) {
		if l.busy != "" && l.busy != session {
			return
		}
		resume = true
		if !l.telling && l.retryAt.IsZero() && l.gaveUp == 0 {
			l.binding = delivery{}
		}
		l.does("")
		l.recheck()
	})
	if resume {
		d.tell(r.ID)
	}
}

// Idle consumes a wait once per terminal observation. A changed outcome
// can also resolve a delivery whose bounded transcript reads have stopped.
func (d *Domain) Idle(room, session string, evidence Terminal) {
	d.mu.Lock()
	l := d.rooms[room]
	if l != nil && !l.telling && l.retryAt.IsZero() && l.gaveUp == 0 && l.binding.session == session {
		l.binding = delivery{}
	}
	if l == nil || l.busy != session || l.idle != nil && *l.idle == evidence {
		d.mu.Unlock()
		return
	}
	l.idle = &evidence
	l.recheck()
	d.mu.Unlock()
	d.tell(room)
}

// Doing records local activity for the current turn, or "" when it is over.
func (d *Domain) Doing(session, doing string) {
	if doing != "" && !validActivity(doing) {
		return
	}
	r, found, err := d.roomOfSession(d.background(), session)
	if err != nil || !found {
		return
	}
	rested := false
	d.atWork(r.ID, func(l *live) { rested = l.does(doing) })
	if rested {
		d.tell(r.ID) // when nothing waits for its reply, nothing else would say that it is over
	}
}

// Unreachable: machine left, and nothing says any more what our assistant is at there. Its next list does, and has the
// reply of a call looked for again.
func (d *Domain) Unreachable(machine string) {
	ctx, st := d.background(), d.store()
	if st == nil {
		return
	}
	rooms, err := st.Rooms(ctx)
	if err != nil {
		d.deps.Logf("rooms: %v", err)
		return
	}
	for _, r := range rooms {
		if r.Session != "" && d.deps.Where(ctx, r.Session) == machine {
			d.atWork(r.ID, func(l *live) { l.mine, l.rests, l.idle = "", false, nil })
		}
	}
}

// does notes what our assistant is at, "" once its computer lists it at rest. The end of a turn and its reply are two
// events there, and the call may not even be stored yet as one that waits for it: the work is over when turn, which alone
// settles calls, has said so. It answers whether that is to come now. The caller holds mu.
func (l *live) does(doing string) (rested bool) {
	if doing != "" {
		l.mine, l.rests = doing, false
		return false
	}
	rested = l.mine != "" && !l.rests
	l.rests = l.mine != ""
	return rested
}

// over ends what our assistant was at, unless its computer lists it at work again. The caller holds mu.
func (l *live) over() {
	if l.rests {
		l.mine, l.rests = "", false
	}
}

// recheck has the next turn look for what waits, a pause or none. The caller holds mu.
func (l *live) recheck() { l.busy, l.retryAt, l.gaveUp = "", time.Time{}, 0 }

// atWork changes what our assistant is at in room, and says so when that reads differently.
func (d *Domain) atWork(room string, change func(*live)) {
	changed := false
	d.with(room, func(l *live) {
		was := l.mine
		change(l)
		changed = l.mine != was
	})
	if changed {
		d.touched()
	}
}

// tell puts what our assistant has not read into the room's conversation, one turn at a time.
func (d *Domain) tell(room string) {
	start := false
	d.with(room, func(l *live) {
		if l.telling {
			l.again = true
		} else {
			l.telling, start = true, true
		}
	})
	if !start {
		return
	}
	d.spawn(func() {
		for again := true; again; {
			d.turn(d.background(), room)
			d.with(room, func(l *live) {
				again, l.again = l.again && l.busy == "", false
				l.telling = again
			})
		}
	})
}

// turn tells the conversation of an open room what it has not read, when that wakes it, or makes the conversation when
// there is none.
func (d *Domain) turn(ctx context.Context, room string) {
	st := d.store()
	me, err := d.self(ctx)
	if st == nil || err != nil {
		return
	}
	r, found, err := st.Room(ctx, room)
	if err != nil || !found || state(r) != assistantwire.RoomStateOpen {
		return
	}
	last, err := st.Last(ctx, room)
	if err != nil {
		d.deps.Logf("rooms: %s: %v", room, err)
		return
	}
	var waiting, paused bool
	var busy string
	var accepted *admission
	d.atWork(room, func(l *live) {
		accepted = l.accepted
		if r.Pending == "" && accepted == nil {
			l.over() // no call waits for a reply
		}
		if !l.retryAt.IsZero() || l.gaveUp != 0 {
			waiting = d.now().Before(l.retryAt) || l.gaveUp != 0 && last <= l.gaveUp
			if !waiting {
				paused = true
				l.retryAt, l.gaveUp = time.Time{}, 0
			}
		} else {
			busy = l.busy
			waiting = busy != "" && last <= l.busyAt
		}
		// Arm the wait before any reply lookup. Idle or Free can now
		// consume it while the store or transcript read is in flight.
		if !waiting && r.Pending != "" {
			l.busy = r.Session
		}
		l.busyAt = last
	})
	if waiting {
		return
	}
	// A numbered tool answer can already hide this call from nextTurn.
	// Retry its receipt before considering any more inputs.
	if accepted != nil {
		d.admit(ctx, st, r, last, *accepted)
		return
	}
	if r.Pending != "" {
		err = d.finishReply(ctx, st, r, me, busy, paused)
	} else if busy != "" {
		err = d.checkWait(ctx, busy)
	}
	if errors.Is(err, ErrBusy) {
		return
	}
	if err != nil {
		// Idle and turn end can both precede the final transcript. Report
		// a gap that survives a retry pause, and other errors immediately.
		if paused || !errors.Is(err, ErrIncomplete) {
			d.deps.Logf("rooms: %s: reconcile: %v", room, err)
		}
		if stopped := d.retry(ctx, r, last); stopped && !errors.Is(err, ErrRunning) {
			d.atWork(room, (*live).over)
		}
		return
	}
	if r.Pending != "" {
		r.Pending = ""
		d.with(room, func(l *live) { l.busy, l.idle, l.tries = "", nil, 0 })
	}
	if r.Host != me {
		if err := d.reconcileProposals(ctx, r, me); err != nil {
			d.deps.Logf("rooms: %s: reconcile: %v", room, err)
			d.retry(ctx, r, last)
			return
		}
	}
	talk, err := d.turnTalk(ctx, r, me)
	if err != nil {
		d.deps.Logf("rooms: %s: %v", room, err)
		return
	}
	asked, err := st.Questions(ctx, room)
	if err != nil {
		d.deps.Logf("rooms: %s: %v", room, err)
		return
	}
	c := classify(talk)
	if err := d.collectReplies(ctx, c, r, me); err != nil {
		d.deps.Logf("rooms: %s: settle calls: %v", room, err)
		d.retry(ctx, r, last)
		return
	}
	turn, until := c.nextTurn(questions(asked, r.People), r, me)
	if turn.Call.ID == "" && r.Session != "" {
		return
	}
	view, err := d.view(ctx, r, me)
	if err != nil {
		d.deps.Logf("rooms: %s: %v", room, err)
		return
	}
	if id := turn.Call.ReplyTo; id != "" && !turn.Returned {
		target, found, err := st.Line(ctx, id)
		if err != nil {
			d.deps.Logf("rooms: %s: quote: %v", room, err)
			return
		}
		if found && target.Room == room {
			turn.Quote = &linesOf([]roomstore.Line{target}, r, me)[0]
			turn.Lines = slices.DeleteFunc(turn.Lines, func(l LineOf) bool { return l.ID == id })
		}
	}
	if id := turn.Call.RoomTaskID; id != "" && !turn.Returned {
		book, err := d.taskBook(ctx, r, me, id)
		if err != nil {
			d.retry(ctx, r, last)
			return
		}
		if task := book.tasks[id]; task != nil {
			turn.Call.Task = &task.RoomTaskSummary
			if turn.Call.Kind == assistantwire.RoomKindRoomTask && (task.ReadOnly || task.Rev != turn.Call.Seq) {
				d.tell(room)
				return
			}
			for _, l := range slices.Backward(task.history) {
				if l.Kind == assistantwire.RoomKindRoomTask {
					if a := moveBody(l); a.Op == assistantwire.RoomTaskUpdate {
						turn.Call.Progress = &a
						break
					}
				}
			}
		}
	}
	if turn.Result != "" {
		turn.Result = d.deps.CheckResult(turn.Result)
	}
	turn.Room, turn.Session, turn.First = view, r.Session, r.Heard == 0
	if turn.Call.ID != "" {
		turn.OnceID = DeliveryID(room, turn.Call.ID, turn.Answers)
	}
	// Idle or Free can consume this wait during Tell. An observation that
	// woke a previous attempt must not suppress the new turn's first idle.
	d.with(room, func(l *live) {
		l.busy, l.busyAt, l.idle = r.Session, last, nil
		l.modeChanged, l.reply = false, ""
	})
	turn.Bind = func(session, id string) error {
		// A runtime can allocate a different ID. Persist that conversation
		// without advancing the input cursor before sending its first call.
		if id != "" && session != r.Session {
			if err := st.SetSession(ctx, room, session); err != nil {
				return err
			}
		}
		d.with(room, func(l *live) {
			if session != r.Session && session != l.binding.session {
				l.busy, l.idle = session, nil
			}
			l.binding = delivery{session, id}
		})
		return nil
	}
	session, err := d.deps.Tell(ctx, turn)
	if errors.Is(err, ErrBusy) && (session != "" || r.Session != "") {
		return
	}
	if err == nil && session == "" {
		err = errors.New("no conversation")
	}
	if err != nil {
		d.with(room, func(l *live) { l.binding = delivery{} })
		d.retry(ctx, r, last)
		d.deps.Logf("rooms: %s: tell: %v", room, err)
		return
	}
	d.admit(ctx, st, r, last, admission{session: session, call: turn.Call.ID, until: until, opened: session != r.Session})
}

func (d *Domain) admit(ctx context.Context, st Store, r roomstore.Room, last int64, a admission) {
	room := r.ID
	pending := ""
	if d.deps.Finish != nil {
		pending = a.call
	}
	if err := st.Admit(ctx, room, a.session, a.until, a.call, pending); err != nil {
		d.with(room, func(l *live) { l.accepted = &a })
		d.deps.Logf("rooms: %s: admit: %v", room, err)
		d.retry(ctx, r, last)
		return
	}
	d.with(room, func(l *live) {
		// Keep only an idle consumed during this send for the admitted session.
		if l.busy != "" || pending == "" || (a.opened && l.binding.session != a.session) {
			l.idle = nil
		}
		l.binding = delivery{}
		l.tries, l.gaveUp, l.retryAt = 0, 0, time.Time{}
		if pending == "" {
			l.busy = ""
		} else if a.opened || l.accepted != nil {
			// The turn could have ended during opening or before the retry.
			// Finish will wait if it is still running.
			l.busy, l.again = "", true
		}
		l.accepted = nil
	})
	if a.opened {
		var changed bool
		d.with(room, func(l *live) { changed = l.modeChanged })
		if changed {
			if err := d.deps.ApplyPermissionMode(ctx, a.session); err != nil {
				d.deps.Logf("rooms: %s: %v", room, err)
			}
		}
		d.touched()
	}
}

// A newer room line can be the first sign of a lost session. Check once
// even if that session never sent another inventory or turn end.
func (d *Domain) checkWait(ctx context.Context, session string) error {
	if d.deps.CheckWait == nil {
		return ErrBusy
	}
	return d.deps.CheckWait(ctx, session)
}

// found settles what our assistant is at by what came of a look for its reply to call. It is at work while one can come. A
// look that fails says nothing of a command that ran, and of anything else only once a whole pause has passed. The caller
// holds mu.
func (l *live) found(call string, err error, paused bool) {
	switch {
	case errors.Is(err, ErrRunning):
		if l.runs = true; l.mine == "" { // a new manager finds it, or its computer is back
			l.mine, l.rests = assistantwire.RoomChecking+":"+call, true
		}
	case errors.Is(err, ErrBusy):
		l.runs = false // a turn does
	case err == nil || paused && !l.runs:
		l.runs = false
		l.over()
	}
}

// finishReply publishes the reply of the call that waits for one. paused: a whole pause has passed since the last look.
func (d *Domain) finishReply(ctx context.Context, st Store, r roomstore.Room, me, busy string, paused bool) error {
	call, _, err := st.Line(ctx, r.Pending)
	if err != nil {
		return err
	}
	answers := cmp.Or(call.Call, r.Pending)
	id := DeliveryID(r.ID, r.Pending, answers)
	reply := eventID(r.ID, me+":"+id)
	_, posted, err := st.Line(ctx, reply)
	if err == nil && !posted {
		posted, err = d.exchangeStopped(ctx, r, me, answers)
	}
	if err != nil {
		return err
	}
	if busy != "" && !posted {
		if err := d.checkWait(ctx, busy); err != nil {
			return err
		}
	}
	d.with(r.ID, func(l *live) {
		l.reply = reply
		if posted && l.idle == nil {
			l.binding = delivery{r.Session, id}
		}
	})
	err = d.deps.Finish(ctx, r.Session, r.ID, r.Pending, answers, call.Side == me && personsLine(call), posted)
	if err == nil {
		err = st.Published(ctx, r.ID, r.Pending)
	}
	d.atWork(r.ID, func(l *live) { l.found(answers, err, paused) })
	return err
}

// DropReservations releases only unpublished work after local admission fails.
func (d *Domain) DropReservations(ctx context.Context, room, task string, todos []string) error {
	return d.store().DropReservations(ctx, room, task, todos)
}

// JoinPlan follows local admission. A member's unnumbered create is
// reconciled on sync using the very same identity as this path.
func (d *Domain) JoinPlan(ctx context.Context, room, task, session, delivery, title string) error {
	current, err := d.TaskForPlan(ctx, room, task)
	if err != nil || current.Rev == 0 {
		return err
	}
	me, err := d.self(ctx)
	if err != nil {
		return err
	}
	if current.NextActor == nil || current.NextActor.Kind != assistantwire.RoomActorAssistant || current.NextActor.Side != me {
		return nil
	}
	switch current.State {
	case assistantwire.RoomTaskOpen:
		return d.joinWork(ctx, room, session, current, "", title)
	case assistantwire.RoomTaskWaitingPeer:
		return d.joinWork(ctx, room, session, current, AnsweredLine(delivery), title)
	}
	return nil
}

func (d *Domain) joinWork(ctx context.Context, room, session string, task assistantwire.RoomTaskSummary, answer, title string) error {
	id := "join:" + task.RoomTaskID + ":" + strconv.FormatInt(task.Rev, 10)
	_, err := d.Send(ctx, Say{Room: room, Session: session, OnceID: id, Answers: answer, Text: title,
		Task: &assistantwire.RoomTaskInput{Op: assistantwire.RoomTaskJoin, RoomTaskID: task.RoomTaskID, IfRev: task.Rev}})
	return err
}

// reconcileProposals settles numbered local writes exactly once. A peer
// conflict goes to the initiating session through its private relay.
func (d *Domain) reconcileProposals(ctx context.Context, r roomstore.Room, me string) error {
	st := d.store()
	proposals, err := st.UnsettledProposals(ctx, r.ID, me)
	if err != nil {
		return err
	}
	for _, l := range proposals {
		result, err := d.TaskVerdict(ctx, r.ID, l.ID)
		if CodeOf(err) == assistantwire.CodeRoomTaskConflict {
			_, err = d.deps.Tell(ctx, Turn{Room: Room{ID: r.ID}, Session: l.Origin, Local: &LocalReceipt{Conflict: l.ID}})
		}
		if err != nil {
			return err
		}
		if result.Seq != 0 {
			if err := st.SettleProposal(ctx, r.ID, l.ID); err != nil {
				return err
			}
		}
	}
	if !d.TasksReady(r, me) {
		return nil
	}
	ids, err := st.PendingJoins(ctx, r.ID)
	if err != nil || len(ids) == 0 {
		return err
	}
	book, err := d.taskBook(ctx, r, me, "")
	if err != nil {
		return err
	}
	for _, id := range ids {
		task := book.tasks[id]
		if task == nil || task.CreatorSide != me || task.State != assistantwire.RoomTaskOpen || !task.live() {
			continue
		}
		// A reservation can outlive a failed plan. The first numbered local
		// step proves admission and supplies the public work label.
		for _, step := range task.Steps {
			if step.Side == me && step.State != assistantwire.RoomStepWithdrawn {
				if err := d.joinWork(ctx, r.ID, r.Session, task.RoomTaskSummary, "", step.PublicTitle); err != nil {
					return err
				}
				break
			}
		}
	}
	return nil
}

// collectReplies records complete typed exchanges without admitting a public
// turn. A tracked answer advances only its own private supervision check.
func (d *Domain) collectReplies(ctx context.Context, c conversation, r roomstore.Room, me string) error {
	for _, l := range c.lines {
		if l.Side != me || !l.Assistant || l.Collected || !c.typed[l.ID] || l.Stopped {
			continue
		}
		answers := c.answersFor(l.ID)
		if len(answers) == 0 {
			continue
		}
		if l.Todo != "" && c.needsReview(answers, me) {
			_, err := d.deps.Tell(ctx, Turn{Room: Room{ID: r.ID}, Session: r.Session, Local: &LocalReceipt{Track: l.Todo}, Call: LineOf{ID: l.ID}})
			if err != nil {
				return err
			}
		}
		if err := d.store().Admit(ctx, r.ID, r.Session, r.Heard, l.ID, ""); err != nil {
			return err
		}
	}
	return nil
}

// retry plans a failed turn's next try, or gives up until a line after last and answers so.
func (d *Domain) retry(ctx context.Context, r roomstore.Room, last int64) (stopped bool) {
	room := r.ID
	unresolved := r.Pending != ""
	d.with(room, func(l *live) {
		// A consumed wait already requests a fresh read. The old attempt
		// cannot delay that read or spend its last retry.
		if unresolved && l.busy == "" {
			return
		}
		unresolved = unresolved || l.accepted != nil && l.accepted.call != ""
		if !unresolved {
			l.busy = ""
		}
		if l.tries == len(retries) {
			stopped = true
			l.tries, l.gaveUp, l.retryAt = 0, max(last, 1), time.Time{}
			return
		}
		l.retryAt = d.now().Add(retries[l.tries])
		l.tries++
	})
	if stopped {
		d.deps.Logf("rooms: %s: delivery unresolved after %d attempts; automatic retries stopped", room, len(retries)+1)
		if unresolved && !r.Muted && d.deps.Unresolved != nil {
			d.deps.Unresolved(ctx, r.Session)
		}
	}
	d.poke()
	return stopped
}
