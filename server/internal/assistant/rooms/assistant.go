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
	rooms, err := st.Rooms(ctx)
	i := slices.IndexFunc(rooms, func(r roomstore.Room) bool { return r.Session == session && r.Removed == nil })
	if err != nil || i < 0 {
		return roomstore.Room{}, false, err
	}
	return rooms[i], true, nil
}

// OfSession is the room whose conversation session is.
func (d *Domain) OfSession(session string) (Room, bool) {
	ctx, cancel := context.WithTimeout(d.background(), 10*time.Second)
	defer cancel()
	r, found, err := d.roomOfSession(ctx, session)
	if err != nil || !found {
		if err != nil {
			d.deps.Logf("rooms: session %s: %v", session, err)
		}
		return Room{}, false
	}
	me, err := d.self(ctx)
	if err != nil {
		return Room{}, false
	}
	room, err := d.view(ctx, r, me)
	return room, err == nil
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

// WaitCursor anchors a private wait at the current end of an open chat.
func (d *Domain) WaitCursor(ctx context.Context, room string) (int64, error) {
	if _, _, err := d.openRoom(ctx, room); err != nil {
		return 0, err
	}
	return d.store().Last(ctx, room)
}

// PeerMessageAfter observes only the existence of new input across the shared boundary.
func (d *Domain) PeerMessageAfter(ctx context.Context, room string, seq int64) (bool, error) {
	me, err := d.self(ctx)
	if err != nil {
		return false, err
	}
	return d.store().PeerMessageAfter(ctx, room, me, seq)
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
	asked, err := st.Questions(ctx, room)
	if err != nil {
		return Page{}, err
	}
	people := peopleOf(r)
	for _, q := range questions(asked, r.People) {
		if q.closed == nil {
			page.Questions = append(page.Questions, q.view(me, people))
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
				out.Replies[l.ID] = append(out.Replies[l.ID], assistantwire.RoomLine{ID: reply.ID, Side: reply.Side, Seq: reply.Seq, Assistant: true, Kind: reply.Kind, At: reply.At, Body: reply.Body})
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
	changed := false
	d.with(r.ID, func(l *live) {
		l.busy = ""
		l.retryAt = time.Time{}
		changed, l.mine = l.mine != "", ""
	})
	if changed {
		d.touched()
	}
	d.tell(r.ID)
}

// Idle consumes only the current session's wait. Unchanged inventories never touch the store.
func (d *Domain) Idle(room, session string) {
	d.mu.Lock()
	l := d.rooms[room]
	if l == nil || l.busy != session {
		d.mu.Unlock()
		return
	}
	l.busy = ""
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
	changed := false
	d.with(r.ID, func(l *live) { changed, l.mine = l.mine != doing, doing })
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
	var waiting bool
	d.with(room, func(l *live) { waiting = l.busy != "" || d.now().Before(l.retryAt) || l.gaveUp > 0 && last <= l.gaveUp })
	if waiting {
		return
	}
	if r.Pending != "" {
		call, _, err := st.Line(ctx, r.Pending)
		if err == nil {
			answers := cmp.Or(call.Call, r.Pending)
			id := DeliveryID(r.ID, r.Pending, answers)
			var posted bool
			_, posted, err = st.Line(ctx, eventID(r.ID, me+":"+id))
			if err == nil && !posted {
				posted, err = d.exchangeStopped(ctx, r, me, answers)
			}
			if err == nil {
				// A persisted call can still be running when the manager starts.
				d.with(room, func(l *live) { l.busy = r.Session })
				err = d.deps.Finish(ctx, r.Session, r.ID, r.Pending, answers, call.Side == me && personsLine(call), posted)
			}
		}
		if errors.Is(err, ErrBusy) {
			return
		}
		if err == nil {
			err = st.Published(ctx, room, r.Pending)
		}
		if err != nil {
			d.deps.Logf("rooms: %s: finish: %v", room, err)
			d.retry(room, last)
			return
		}
		d.with(room, func(l *live) { l.busy, l.tries, l.retryAt = "", 0, time.Time{} })
	}
	if r.Host != me {
		if err := d.reconcileProposals(ctx, r, me); err != nil {
			d.deps.Logf("rooms: %s: reconcile: %v", room, err)
			d.retry(room, last)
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
		d.retry(room, last)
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
			d.retry(room, last)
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
	// Arm the wait before Tell. Idle or Free can consume it even before Tell returns.
	d.with(room, func(l *live) { l.busy, l.modeChanged = r.Session, false })
	session, err := d.deps.Tell(ctx, turn)
	if errors.Is(err, ErrBusy) && r.Session != "" {
		return
	}
	if err == nil && session == "" {
		err = errors.New("no conversation")
	}
	if err != nil {
		d.retry(room, last)
		d.deps.Logf("rooms: %s: tell: %v", room, err)
		return
	}
	pending := ""
	if d.deps.Finish != nil {
		pending = turn.Call.ID
	}
	d.with(room, func(l *live) {
		l.tries, l.gaveUp, l.retryAt = 0, 0, time.Time{}
		if pending == "" {
			l.busy = ""
		} else if session != r.Session {
			// The new session could already have ended before Tell returned its ID.
			// Reconcile once after Admit. Finish will wait if it is still running.
			l.busy, l.again = "", true
		}
	})
	if err := st.Admit(ctx, room, session, until, turn.Call.ID, pending); err != nil {
		d.deps.Logf("rooms: %s: admit: %v", room, err)
		d.retry(room, last)
		return
	}
	if session != r.Session {
		var changed bool
		d.with(room, func(l *live) { changed = l.modeChanged })
		if changed {
			if err := d.deps.ApplyPermissionMode(ctx, session); err != nil {
				d.deps.Logf("rooms: %s: %v", room, err)
			}
		}
		d.touched()
	}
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

// retry plans a failed turn's next try, or gives up until a line after last.
func (d *Domain) retry(room string, last int64) {
	d.with(room, func(l *live) {
		l.busy = ""
		if l.tries == len(retries) {
			l.tries, l.gaveUp, l.retryAt = 0, max(last, 1), time.Time{}
			return
		}
		l.retryAt = d.now().Add(retries[l.tries])
		l.tries++
	})
	d.poke()
}
