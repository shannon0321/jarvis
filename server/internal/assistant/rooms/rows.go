package rooms

import (
	"context"
	"encoding/json"
	"slices"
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
	rooms, err := st.Rooms(ctx)
	if err != nil || len(rooms) == 0 {
		return nil, next, err
	}
	me, err := d.self(ctx)
	if err != nil {
		return nil, next, err
	}
	var rows []proto.Row
	for _, r := range rooms {
		if r.Removed != nil {
			continue
		}
		row, at, err := d.row(ctx, r, me)
		if err != nil {
			return nil, next, err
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

// row is a room's row, rendered from the store and the memory, and when it changes by itself.
func (d *Domain) row(ctx context.Context, r roomstore.Room, me string) (assistantwire.RoomRow, time.Time, error) {
	var next time.Time
	due := func(at time.Time) {
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	mine, _ := person(r, me)
	row := assistantwire.RoomRow{ID: r.ID, State: state(r), Me: me, Rev: r.Rev, Muted: r.Muted, People: []assistantwire.RoomPerson{personOf(mine)}}
	for _, p := range r.People {
		if p.Side != me {
			row.People = append(row.People, personOf(p))
		}
		if p.Agreed != nil {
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
	row.Unread, row.At = unread, r.Created
	if !last.IsZero() {
		row.At = last
	}
	if row.State != assistantwire.RoomStateOpen && row.State != assistantwire.RoomStateComparing {
		return row, next, nil
	}
	now := d.now()
	d.with(r.ID, func(l *live) {
		if l.mine != "" {
			row.Now = append(row.Now, assistantwire.RoomNow{Side: me, Doing: l.mine})
		}
		if ends := l.theirAt.Add(nowLife); l.theirs != "" && linked && now.Before(ends) {
			row.Now = append(row.Now, assistantwire.RoomNow{Side: other.Side, Doing: l.theirs})
			due(ends)
		}
		row.AwaySince = d.awaySince(l, r, me)
		if r.Host == me && row.AwaySince == nil {
			due(d.lastCall(l).Add(awayAfter))
		}
	})
	return row, next, nil
}

// lastCall is when the member called last, or when the rooms started. The caller holds mu.
func (d *Domain) lastCall(l *live) time.Time {
	if l.called.After(d.started) {
		return l.called
	}
	return d.started
}

// awaySince is since when the other side cannot be reached, nil while it can: the host counts calls that did not come,
// a member calls that failed. The caller holds mu.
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

// seen keeps what the owner has read of room, and mutes or unmutes it.
func (d *Domain) seen(ctx context.Context, room string, patch assistantwire.RoomPatch) error {
	if _, _, err := d.find(ctx, room); err != nil {
		return err
	}
	changed := false
	if patch.Seen != nil {
		moved, err := d.store().SetSeen(ctx, room, *patch.Seen)
		if err != nil {
			return err
		}
		changed = moved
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
	return nil
}

// lines is a page of a room's lines as the owner reads them.
func (d *Domain) lines(ctx context.Context, room string, before int64, limit int) (assistantwire.RoomLines, error) {
	out := assistantwire.RoomLines{Lines: []assistantwire.RoomLineView{}}
	if _, _, err := d.find(ctx, room); err != nil {
		return out, err
	}
	if limit <= 0 {
		limit = pageLines
	}
	lines, more, err := d.store().Page(ctx, room, max(before, 0), min(limit, pageAtMost))
	if err != nil {
		return out, err
	}
	out.More = more
	for _, l := range lines {
		out.Lines = append(out.Lines, ownerView(l))
	}
	return out, nil
}

// ownerView is a line as the owner's page reads it, with what never crosses: why it is held and its to-do.
func ownerView(l roomstore.Line) assistantwire.RoomLineView {
	v := assistantwire.RoomLineView{ID: l.ID, Seq: l.Seq, Kind: l.Kind, Side: l.Side, Assistant: l.Assistant, At: l.At,
		Body: l.Body, Held: l.Held, TodoID: l.Todo}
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
	i := slices.IndexFunc(r.People, func(p roomstore.Person) bool { return personOf(p).Photo == hash && hash != "" })
	if i < 0 {
		return nil, false, nil
	}
	var profile assistantwire.RoomProfile
	if err := json.Unmarshal(r.People[i].Profile, &profile); err != nil {
		return nil, false, err
	}
	data, ok := photoData(profile.Photo)
	return data, ok, nil
}
