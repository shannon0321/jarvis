package rooms

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Rows are the rows of kind proto.RowsRoom, one per room, and when they next change by themselves.
func (d *Domain) Rows(ctx context.Context) ([]proto.Row, time.Time, error) {
	var next time.Time
	st := d.store()
	if st == nil {
		return nil, next, nil
	}
	// An assistant at rest has its reply in the rooms read after it. Both are read again when one came to rest meanwhile.
	var rooms []roomstore.Room
	var now map[string]map[string]busyWith
	var err error
	for range 3 {
		now = d.everybody()
		if rooms, err = st.Rooms(ctx); err != nil || len(rooms) == 0 {
			return nil, next, err
		}
		if maps.EqualFunc(now, d.everybody(), maps.Equal) {
			break
		}
	}
	me, err := d.self(ctx)
	if err != nil {
		return nil, next, err
	}
	links := openLinks(rooms, me)
	var rows []proto.Row
	for _, r := range rooms {
		if r.Removed != nil {
			continue
		}
		row, at, err := d.row(ctx, r, me, links, now[r.ID])
		if err != nil {
			return nil, next, err
		}
		if row.State == assistantwire.RoomStateOpen {
			lines, err := st.Questions(ctx, r.ID)
			if err != nil {
				return nil, next, err
			}
			for _, q := range questions(lines, r.People) {
				if q.waits(me) {
					row.Prompts = append(row.Prompts, assistantwire.RoomPrompt{Line: q.line.ID, Text: q.body.Question, IfYes: q.body.IfYes, At: q.line.At})
				}
			}
			row.Calls = true
			row.Attachments = true
			for i, p := range row.People {
				row.People[i].HumanMention = humanMention(p, row.People)
				if link, ok := links[p.Side]; ok && p.Side != me {
					row.People[i].Away = d.away(link, me, links) != nil
				}
			}
			row.PermissionMode, row.DefaultPermissionMode = r.PermissionMode, proto.ModeDefault
		}
		raw, err := json.Marshal(row)
		if err != nil {
			return nil, next, err
		}
		rows = append(rows, proto.Row{ID: r.ID, Row: raw})
		if !at.IsZero() && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	return rows, next, nil
}

// busyWith is what an assistant is at, and until when that holds; zero: until it is over.
type busyWith struct {
	what  string
	until time.Time
}

// everybody is what the assistants of every room are at, by room and side; ours is under "".
func (d *Domain) everybody() map[string]map[string]busyWith {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]map[string]busyWith{}
	for id, l := range d.rooms {
		out[id] = map[string]busyWith{"": {what: l.mine}}
		for side, p := range l.peers {
			out[id][side] = busyWith{d.doing(p), p.at.Add(nowLife)}
		}
	}
	return out
}

// row is a room's row, rendered from the store and the memory, and when it changes by itself. links are the open
// chats of two, by the other side, and now what its assistants are at.
func (d *Domain) row(ctx context.Context, r roomstore.Room, me string, links map[string]roomstore.Room, now map[string]busyWith) (assistantwire.RoomRow, time.Time, error) {
	var next time.Time
	due := func(at time.Time) {
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	mine, _ := person(r, me)
	row := assistantwire.RoomRow{ID: r.ID, Name: r.Name, State: state(r), Me: me, Host: r.Host, Rev: r.Rev, Muted: r.Muted,
		People: []assistantwire.RoomPerson{personOf(mine)}}
	row.TasksReady = d.TasksReady(r, me)
	tasks, err := d.taskBook(ctx, r, me, "")
	if err != nil {
		return row, next, err
	}
	row.ActiveTasks = tasks.activeCount()
	for _, p := range r.People {
		if p.Side != me {
			row.People = append(row.People, personOf(p))
		}
		if p.Agreed != nil && r.Name == "" {
			row.Agreed = append(row.Agreed, p.Side)
		}
	}
	if r.Closed != nil {
		row.ClosedBy = "them"
		if r.ClosedBy == me {
			row.ClosedBy = "me"
		}
	}
	other, linked := partner(r, me)
	linked = linked && r.Name == ""
	row.Groups = linked && other.Groups
	switch row.State {
	case assistantwire.RoomStateInvited:
		ends := r.Created.Add(inviteLife)
		row.ExpiresAt = &ends
		due(ends)
	case assistantwire.RoomStateComparing:
		if linked && other.Link != "" {
			link, err := d.openLink(other.Link)
			if err != nil {
				return row, next, err
			}
			row.Words = link.Words
		}
	}
	if r.Session != "" {
		if machine := d.deps.Where(ctx, r.Session); machine != "" {
			row.Session = &assistantwire.SessionRef{MachineID: machine, SessionID: r.Session}
		}
	}
	unread, last, err := d.store().Unread(ctx, r.ID, me, r.Seen)
	if err != nil {
		return row, next, err
	}
	row.Unread, row.At, row.LastReadSeq = unread, r.Created, r.Seen
	if !last.IsZero() {
		row.At = last
	}
	if row.State != assistantwire.RoomStateOpen && row.State != assistantwire.RoomStateComparing {
		return row, next, nil
	}
	if ours := now[""].what; ours != "" {
		row.Now = append(row.Now, activity(me, ours))
	}
	for _, p := range r.People {
		if theirs := now[p.Side]; p.Side != me && p.Left == nil && theirs.what != "" {
			row.Now = append(row.Now, activity(p.Side, theirs.what))
			due(theirs.until)
		}
	}
	d.with(r.ID, func(l *live) {
		if linked {
			row.AwaySince = d.awaySince(l, r, me)
			if r.Host == me && row.AwaySince == nil {
				due(d.lastCall(l).Add(awayAfter))
			}
		}
	})
	if r.Name != "" && r.Host != me {
		row.AwaySince = d.away(r, me, links)
	}
	return row, next, nil
}

// away is since when the side that keeps room r moving cannot be reached, nil while it can: the other side of a chat of
// two, or a group's host when we are not it.
func (d *Domain) away(r roomstore.Room, me string, links map[string]roomstore.Room) *time.Time {
	link := r
	if r.Name != "" {
		var ok bool
		if link, ok = links[r.Host]; !ok || r.Host == me {
			return nil
		}
	}
	var since *time.Time
	d.with(link.ID, func(l *live) { since = d.awaySince(l, link, me) })
	return since
}

// lastCall is when the member called last, or when the rooms started. The caller holds mu.
func (d *Domain) lastCall(l *live) time.Time {
	if l.called.After(d.started) {
		return l.called
	}
	return d.started
}

// awaySince is since when the other side of a chat of two cannot be reached, nil while it can: the host counts calls
// that did not come, a member calls that failed. The caller holds mu.
func (d *Domain) awaySince(l *live, r roomstore.Room, me string) *time.Time {
	if r.Host != me {
		if l.failing.IsZero() {
			return nil
		}
		since := l.failing
		return &since
	}
	since := d.lastCall(l)
	if len(r.People) < 2 || d.now().Sub(since) < awayAfter {
		return nil
	}
	return &since
}

// PermissionMode resolves the owner's choice on each delivery, including a start before the session is listed.
func (d *Domain) PermissionMode(ctx context.Context, room string) (string, error) {
	r, found, err := d.store().Room(ctx, room)
	if err != nil {
		return "", err
	}
	if found && state(r) == assistantwire.RoomStateOpen && r.PermissionMode != "" {
		return r.PermissionMode, nil
	}
	return proto.ModeDefault, nil
}

// applyMode marks a concurrent opening before reading the bound session. Either the binding
// observes the change or this call sees the new session, without sending another message.
func (d *Domain) applyMode(ctx context.Context, room string) error {
	d.with(room, func(l *live) { l.modeChanged = l.telling })
	r, found, err := d.store().Room(ctx, room)
	if err != nil || !found || r.Session == "" {
		return err
	}
	return d.deps.ApplyPermissionMode(ctx, r.Session)
}

// patch changes the owner's local settings without sending a frame to another installation.
func (d *Domain) patch(ctx context.Context, room string, patch assistantwire.RoomPatch) error {
	r, _, err := d.find(ctx, room)
	if err != nil {
		return err
	}
	changed := patch.PermissionMode != nil
	if mode := patch.PermissionMode; mode != nil {
		if state(r) != assistantwire.RoomStateOpen {
			return Fail(assistantwire.CodeRoomClosed, errors.New("the chat is not open"))
		}
		if *mode != "" && !slices.Contains(proto.PermissionModes, *mode) {
			return Fail(assistantwire.CodeRoomMode, errors.New("unknown permission mode"))
		}
		if err := d.store().SetPermissionMode(ctx, room, *mode); err != nil {
			return err
		}
	}
	if patch.Seen != nil {
		moved, err := d.store().SetSeen(ctx, room, *patch.Seen)
		if err != nil {
			return err
		}
		changed = changed || moved
	}
	if patch.Muted != nil {
		muted, err := d.store().SetMuted(ctx, room, *patch.Muted)
		if err != nil {
			return err
		}
		changed = changed || muted
	}
	if changed {
		d.deps.Changed()
	}
	if patch.PermissionMode != nil {
		if err := d.applyMode(ctx, room); err != nil {
			return Fail(assistantwire.CodeRoomModePending, err)
		}
	}
	return nil
}

// lines is a page of a room's lines as the owner reads them: a question with how it stands, and on a group's newest
// page what was agreed last.
func (d *Domain) lines(ctx context.Context, room string, before int64, limit int) (assistantwire.RoomLines, error) {
	out := assistantwire.RoomLines{Lines: []assistantwire.RoomLineView{}}
	r, me, err := d.find(ctx, room)
	if err != nil {
		return out, err
	}
	if limit <= 0 {
		limit = pageLines
	}
	st := d.store()
	book, exchanges, err := d.ownerBook(ctx, r, me)
	if err != nil {
		return out, err
	}
	anchors := make([]string, 0, len(book.tasks))
	for id := range book.tasks {
		anchors = append(anchors, id)
	}
	lines, more, err := st.Page(ctx, room, max(before, 0), min(limit, pageAtMost), anchors...)
	if err != nil {
		return out, err
	}
	out.More = more
	newest := r.Name != "" && before <= 0
	var asked []roomstore.Line
	if newest || slices.ContainsFunc(lines, func(l roomstore.Line) bool { return l.Kind == assistantwire.RoomKindAsk }) {
		if asked, err = st.Questions(ctx, room); err != nil {
			return out, err
		}
	}
	qs := questions(asked, r.People)
	for _, l := range lines {
		v := ownerView(l)
		if call, ok := exchanges[l.ID]; ok && l.Kind == assistantwire.RoomKindSaid {
			v.ExchangeRepeated, v.ExchangeStopped = call.Repeated, &call.Stopped
		}
		if l.Kind == assistantwire.RoomKindRoomTask {
			v.RoomTask = &book.tasks[l.ID].RoomTaskSummary
		}
		if l.Kind == assistantwire.RoomKindAsk {
			v.Ask = find(qs, l.ID).state()
		}
		out.Lines = append(out.Lines, v)
	}
	if newest {
		tasks, err := st.Tasks(ctx, room)
		if err != nil {
			return out, err
		}
		out.Top = top(qs, tasks, d.now())
	}
	return out, nil
}

// ownerView is a line as the owner's page reads it, with what never crosses: why it is held and its to-do.
func ownerView(l roomstore.Line) assistantwire.RoomLineView {
	v := assistantwire.RoomLineView{ID: l.ID, Seq: l.Seq, Kind: l.Kind, Side: l.Side, Assistant: l.Assistant, At: l.At,
		Body: visibleBody(l), Held: l.Held, ReplyTo: l.ReplyTo}
	if l.Kind == assistantwire.RoomKindTask {
		v.TodoID = l.Todo
	}
	if l.Kind == assistantwire.RoomKindSaid {
		v.HumanMentions = addressed(l, saidBody(l).Text).humans
	}
	if l.Held == assistantwire.RoomHeldFiveSeconds {
		leaves := l.At.Add(fiveSeconds)
		v.LeavesAt = &leaves
	}
	return v
}

// photo is the picture whose hash a page shows for a person of room.
func (d *Domain) photo(ctx context.Context, room, hash string) ([]byte, bool, error) {
	r, _, err := d.find(ctx, room)
	if err != nil {
		return nil, false, err
	}
	for _, person := range r.People {
		var profile assistantwire.RoomProfile
		if err := json.Unmarshal(person.Profile, &profile); err != nil {
			return nil, false, err
		}
		for _, url := range []string{profile.Photo, profile.AssistantPhoto} {
			if data, ok := photoData(url); ok && hashJPEG(data) == hash {
				return data, true, nil
			}
		}
	}
	return nil, false, nil
}

func activity(side, value string) assistantwire.RoomNow {
	doing, line, _ := strings.Cut(value, ":")
	return assistantwire.RoomNow{Side: side, Doing: doing, Answers: line}
}

func (d *Domain) ownerTasks(ctx context.Context, room string) (taskBook, error) {
	r, me, err := d.find(ctx, room)
	if err != nil {
		return taskBook{}, err
	}
	b, _, err := d.ownerBook(ctx, r, me)
	return b, err
}

// ownerBook decorates the shared state only after reduction. Tool reads,
// exchange payloads and the immutable history never contain owner metadata.
func (d *Domain) ownerBook(ctx context.Context, r roomstore.Room, me string) (taskBook, map[string]roomstore.Line, error) {
	b, err := d.taskBook(ctx, r, me, "")
	if err != nil {
		return taskBook{}, nil, err
	}
	for id, l := range b.rejected {
		if l.Side != me {
			delete(b.rejected, id)
		}
	}
	st := d.store()
	talk, err := st.Talk(ctx, r.ID, talkLines)
	if err != nil {
		return taskBook{}, nil, err
	}
	calls := map[string]roomstore.Line{}
	for _, l := range b.exchanges(talk) {
		if !localCall(l, me) {
			if t := l.Task; t != nil && t.Rev == l.Seq && t.NextActor != nil && t.NextActor.Kind == assistantwire.RoomActorAssistant && t.NextActor.Side == me && t.State == assistantwire.RoomTaskWaitingPeer {
				t.DeliveryError = assistantwire.CodeRoomNames
			}
			continue
		}
		calls[l.ID] = l
		if t := l.Task; t != nil {
			t.ExchangeLineID, t.ExchangeRepeated, t.ExchangeStopped = l.ID, l.Repeated, l.Stopped
		}
	}
	if len(b.tasks) == 0 {
		return b, calls, nil
	}
	steps, err := st.LocalSteps(ctx, r.ID)
	if err != nil {
		return taskBook{}, nil, err
	}
	var last time.Time
	have := b.through
	d.with(r.ID, func(l *live) {
		for _, p := range r.People {
			if p.Side == me || p.Left != nil || r.Host != me && p.Side != r.Host {
				continue
			}
			peer := l.peer(p.Side)
			if last.IsZero() || peer.at.Before(last) {
				last = peer.at
			}
			if r.Host == me {
				have = min(have, peer.have)
			}
		}
	})

	for _, t := range b.tasks {
		t.SyncStatus = "synced"
		if b.gap || t.UpdatedSeq > have || last.IsZero() {
			t.SyncStatus = "syncing"
		}
		if !last.IsZero() {
			t.LastSyncedAt = last.UTC().Format(time.RFC3339Nano)
		}
		for i, s := range t.Steps {
			if s.Side == me {
				t.Steps[i].LocalTodoID = steps[s.StepID]
			}
		}
		if t.DeliveryError != "" {
			t.SyncStatus = "failed"
			continue
		}
		if p, ok := t.latest[me]; ok {
			if p.seq == 0 {
				t.SyncStatus = "syncing"
			} else if !p.applied {
				t.SyncStatus, t.DeliveryError = "failed", assistantwire.CodeRoomTaskConflict
			}
		}
	}
	return b, calls, nil
}
