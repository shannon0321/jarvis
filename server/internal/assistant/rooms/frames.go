package rooms

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

// What one call of a link carries: the link's own room and one frame for every group that one of its two sides hosts and
// both are in. This file builds our half, notes what the other side was sent, and keeps what their half says of groups.

// outbound is our half of a link as it stands.
type outbound struct {
	half half
	news bool // something in it they were not told
	busy bool // somebody is at work in a room of the link
}

// framePeer lives only for this Manager process. A link can have a waiting
// and a sending call in flight. Order their capability observations by issue.
type framePeer struct {
	issued, observed uint64
	reactionHave     *int64 // peer acknowledgement, absent on legacy frames
	covered          int64  // verified prefix of this host's numbered log
	tasks            bool   // member support, or the room host's confirmation
	toldTasks        bool
}

func (d *Domain) exchangeOrder(room, side string) uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.live(room).peer(side)
	p.issued++
	return p.issued
}

// observeFrame runs only for an authenticated link and rooms shared over it.
// A member can advertise support but cannot assert readiness for a room.
func (d *Domain) observeFrame(r roomstore.Room, side string, order uint64, capable bool, f *assistantwire.RoomFrame) {
	if r.Host == side {
		capable = capable && f != nil && f.TasksReady
	}
	changed := false
	d.with(r.ID, func(l *live) {
		p := l.peer(side)
		// One capability vote per exchange, even if a late copy of the
		// group's profile follows its current frame in the same response.
		if order <= p.observed {
			return
		}
		changed = p.tasks != capable
		p.observed, p.tasks = order, capable
		p.reactionHave = nil
		if f != nil {
			p.reactionHave = f.ReactionHave
		}
	})
	if changed {
		d.touched()
	}
}

// A peer that no longer speaks groups sends no frames to revoke its group votes.
func (d *Domain) forgetTaskGroups(link, side string, order uint64) {
	changed := false
	d.mu.Lock()
	for id, l := range d.rooms {
		if p := l.peers[side]; id != link && p != nil && order >= p.observed {
			changed = changed || p.tasks
			p.observed, p.tasks = order, false
		}
	}
	d.mu.Unlock()
	if changed {
		d.touched()
	}
}

// TasksReady is the shared write gate for frames, owner rows and local tools.
func (d *Domain) TasksReady(r roomstore.Room, me string) bool {
	if r.Closed != nil || !opened(r) {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	l := d.live(r.ID)
	if me != r.Host {
		return l.peer(r.Host).tasks
	}
	for _, p := range r.People {
		if p.Side != me && p.Left == nil && !l.peer(p.Side).tasks {
			return false
		}
	}
	return true
}

// have resumes from the last verified prefix even after a delayed response.
// A restart rebuilds it from the sequence index.
func (d *Domain) have(ctx context.Context, r roomstore.Room, me string) (int64, error) {
	if r.Host == me {
		return d.store().Last(ctx, r.ID)
	}
	var prefix int64
	d.with(r.ID, func(l *live) { prefix = l.peer(r.Host).covered })
	have, err := d.store().Covered(ctx, r.ID, prefix)
	if err != nil {
		return 0, err
	}
	d.with(r.ID, func(l *live) { p := l.peer(r.Host); p.covered = max(p.covered, have) })
	return have, nil
}

func needsTasks(kind string, raw json.RawMessage) bool {
	if kind != assistantwire.RoomKindSaid {
		return kind == assistantwire.RoomKindRoomTask
	}
	var b assistantwire.RoomSaidBody
	return json.Unmarshal(raw, &b) == nil && (b.Outcome != "" || b.RoomTaskID != "")
}

// outgoing is our half of link, read now. asked are the frames of the call we answer, nil for a call of our own.
func (d *Domain) outgoing(ctx context.Context, link roomstore.Room, me string, request *assistantwire.RoomSync) (outbound, error) {
	// A later exchange cannot upgrade a waiting caller.
	var asked []assistantwire.RoomFrame
	allow := request == nil || request.RoomTasksV1
	if request != nil {
		asked = request.Rooms
	}
	mine, _ := person(link, me)
	other, _ := partner(link, me)
	var profile assistantwire.RoomProfile
	_ = json.Unmarshal(other.Profile, &profile)
	out := outbound{half: half{mine: me, files: profile.Attachments, agreed: mine.Agreed != nil}}
	out.half.me = d.profileNews(ctx, link, me, other.Side)
	out.news = out.half.me != nil
	spoken := map[string]assistantwire.RoomFrame{}
	for _, f := range asked[:min(len(asked), framesMax)] {
		spoken[f.ID] = f
	}
	main, err := d.linkFrame(ctx, link, me, other.Side, spoken[link.ID].Have, mine.Agreed != nil, allow)
	if err != nil {
		return out, err
	}
	remaining := assistantwire.RoomCallLines
	add := func(r roomstore.Room, f framed) error {
		if f.frame != nil && !f.frame.left && opened(r) {
			if err := d.offerReactions(ctx, r, me, other.Side, f.frame, spoken[r.ID], request == nil, remaining); err != nil {
				return err
			}
			remaining -= len(f.frame.reactions)
			f.news = f.news || len(f.frame.reactions) > 0
		}
		out.add(f)
		return nil
	}
	if err := add(link, main); err != nil {
		return out, err
	}
	if !opened(link) || link.Closed != nil || !other.Groups {
		return out, nil
	}
	rooms, err := d.store().Rooms(ctx) // after profileNews, which keeps our own rows as we are now
	if err != nil {
		return out, err
	}
	spare, known := assistantwire.RoomProfileBytes, map[string]bool{}
	for _, g := range rooms {
		known[g.ID] = true
		if !shares(g, me, other.Side) {
			continue
		}
		var f framed
		if _, isSpoken := spoken[g.ID]; g.Host == me {
			f, err = d.hostFrame(ctx, g, me, other.Side, isSpoken, &spare, allow)
		} else {
			f, err = d.memberFrame(ctx, g, me, allow)
		}
		if err != nil {
			return out, err
		}
		if err := add(g, f); err != nil {
			return out, err
		}
	}
	// A group they speak of that we do not have: we have nothing of it, and its host then tells us all of it.
	for _, f := range asked[:min(len(asked), framesMax)] {
		if !known[f.ID] && f.Group == nil && !f.Left && validID(f.ID, roomPrefix) {
			known[f.ID] = true
			out.half.frames = append(out.half.frames, frame{room: f.ID, unknown: true})
		}
	}
	return out, nil
}

// framed is one room's frame for a half; a nil frame says nothing.
type framed struct {
	frame      *frame
	news, busy bool
}

func (o *outbound) add(f framed) {
	o.news, o.busy = o.news || f.news, o.busy || f.busy
	if f.frame != nil {
		o.half.frames = append(o.half.frames, *f.frame)
	}
}

// linkFrame is the link's own room as them is to hear it: the host's numbered lines after have, or a member's own that
// have no number yet, and what our assistant is at.
func (d *Domain) linkFrame(ctx context.Context, link roomstore.Room, me, them string, have int64, agreed, allow bool) (framed, error) {
	st := d.store()
	f := &frame{room: link.ID}
	var err error
	if f.have, err = d.have(ctx, link, me); err != nil {
		return framed{}, err
	}
	ready := allow && d.TasksReady(link, me)
	f.tasksReady = link.Host == me && ready
	out := framed{frame: f}
	err = d.fill(&out, me, them, []string{me}, func() ([]roomstore.Line, error) {
		switch {
		case !opened(link): // lines cross only once both owners agreed
			return nil, nil
		case link.Host == me:
			return st.SyncLines(ctx, link.ID, "", max(have, 0), ready)
		}
		return st.SyncLines(ctx, link.ID, me, 0, ready)
	})
	d.with(link.ID, func(l *live) {
		p := l.peer(them)
		out.news = out.news || f.tasksReady != p.toldTasks || agreed != p.told.agreed
	})
	return out, err
}

// fill puts into a frame for them its lines and what the assistants of sides are at, as one (work.with). What they are at
// is read before the lines, so that these have the reply of one at rest, and the line that ends it after them, as that is
// noted before it is written.
func (d *Domain) fill(out *framed, me, them string, sides []string, lines func() ([]roomstore.Line, error)) (err error) {
	f := out.frame
	at := func(l *live, side string) (doing, ends string) {
		if side == me {
			return theirNow(l.mine), l.reply
		}
		p := l.peer(side)
		return d.doing(p), p.ends
	}
	d.with(f.room, func(l *live) {
		for _, side := range sides {
			doing, _ := at(l, side)
			f.now = append(f.now, work{side: side, doing: doing})
		}
	})
	if f.lines, err = lines(); err != nil {
		return err
	}
	out.news = out.news || len(f.lines) > 0
	d.with(f.room, func(l *live) {
		p := l.peer(them)
		out.busy = d.doing(p) != ""
		for i := range f.now {
			w := &f.now[i]
			_, w.ends = at(l, w.side)
			w.told = p.told.now[w.side]
			out.news, out.busy = out.news || w.doing != w.told, out.busy || w.doing != ""
		}
	})
	return nil
}

// hostFrame is a group we host as the member them is to hear it: what they were not told of its name and people, what
// the others are at, and once they said what they have, the lines they lack. A side that is out hears that once, and
// again whenever it speaks of the group. spare bounds the profiles of the whole call.
func (d *Domain) hostFrame(ctx context.Context, g roomstore.Room, me, them string, spoken bool, spare *int, allow bool) (framed, error) {
	member, _ := person(g, them)
	if g.Closed != nil || member.Left != nil {
		var told bool
		d.with(g.ID, func(l *live) { told = l.peer(them).told.left })
		if told && !spoken {
			return framed{}, nil
		}
		return framed{frame: &frame{room: g.ID, left: true}, news: !told}, nil
	}
	st := d.store()
	f := &frame{room: g.ID, tasksReady: allow && d.TasksReady(g, me)}
	sides, working := []string{g.Host}, []string{me} // everybody, and those they hear of
	for _, p := range g.People {
		if p.Side != g.Host && p.Left == nil {
			sides = append(sides, p.Side)
			if p.Side != them {
				working = append(working, p.Side)
			}
		}
	}
	out, have := framed{frame: f}, int64(-1)
	facts := factsKey(g.Name, sides)
	var untold []roomstore.Person // whose profiles they were not told as they are now
	var told told
	var canRead bool
	d.with(g.ID, func(l *live) {
		p := l.peer(them)
		out.news = f.tasksReady != p.toldTasks
		canRead = allow && p.tasks
		have, told.group = p.have, p.told.group
		for _, m := range g.People {
			if m.Side != them && string(m.Profile) != "{}" && p.told.people[m.Side] != string(m.Profile) {
				untold = append(untold, m)
			}
		}
	})
	due := facts != told.group || len(untold) > 0
	out.news = out.news || due
	if due && len(facts) <= *spare { // else the next call brings it, which follows at once
		*spare -= len(facts)
		f.group, f.sources = &assistantwire.RoomGroup{Name: g.Name, Sides: sides}, map[string]string{}
		for _, m := range untold {
			if len(m.Profile) > *spare {
				continue
			}
			*spare -= len(m.Profile)
			var profile assistantwire.RoomProfile
			_ = json.Unmarshal(m.Profile, &profile)
			f.group.People = append(f.group.People, assistantwire.RoomMember{Side: m.Side, RoomProfile: profile})
			f.sources[m.Side] = string(m.Profile)
		}
	}
	err := d.fill(&out, me, them, working, func() (lines []roomstore.Line, err error) {
		if f.have, err = st.Last(ctx, g.ID); err != nil || have < 0 || have >= f.have {
			return nil, err
		}
		return st.SyncLines(ctx, g.ID, "", have, canRead)
	})
	return out, err
}

// memberFrame is a group of theirs as its host is to hear it from us: our lines without a number and what our assistant
// is at, or that we left, until the host knows that.
func (d *Domain) memberFrame(ctx context.Context, g roomstore.Room, me string, allow bool) (framed, error) {
	var left, knows bool
	d.with(g.ID, func(l *live) {
		host := l.peer(g.Host)
		left, knows = host.told.left, host.knows
	})
	if g.Closed != nil && (g.ClosedBy != me || knows) {
		return framed{}, nil
	}
	st := d.store()
	last, err := d.have(ctx, g, me)
	if err != nil {
		return framed{}, err
	}
	if g.Closed != nil {
		return framed{frame: &frame{room: g.ID, have: last, left: true}, news: !left}, nil
	}
	out := framed{frame: &frame{room: g.ID, have: last}}
	err = d.fill(&out, me, g.Host, []string{me}, func() ([]roomstore.Line, error) {
		return st.SyncLines(ctx, g.ID, me, 0, allow && d.TasksReady(g, me))
	})
	return out, err
}

// doing is what a peer's assistant is at, "" once it was last heard too long ago. The caller holds mu.
func (d *Domain) doing(p *peer) string {
	if p.doing == "" || d.now().Sub(p.at) >= nowLife {
		return ""
	}
	return p.doing
}

// shares reports that g is a group that me or them hosts and both are or were in.
func shares(g roomstore.Room, me, them string) bool {
	if g.Name == "" || g.Host != me && g.Host != them {
		return false
	}
	_, ours := person(g, me)
	_, theirs := person(g, them)
	return ours && theirs
}

// groupsWith is how many open groups me and them take part in together over their link.
func groupsWith(rooms []roomstore.Room, me, them string) int {
	n := 0
	for _, g := range rooms {
		if g.Closed == nil && shares(g, me, them) {
			mine, _ := person(g, me)
			theirs, _ := person(g, them)
			if mine.Left == nil && theirs.Left == nil {
				n++
			}
		}
	}
	return n
}

func factsKey(name string, sides []string) string { return name + "\x00" + strings.Join(sides, ",") }

// delivered notes what of ours them was just sent by h over link; sent is h as it left, whose lines it carries and what the
// assistants are at with them.
func (d *Domain) delivered(link, them string, h half, sent assistantwire.RoomSync) {
	for _, f := range h.frames {
		if f.unknown {
			continue
		}
		var top int64
		now := map[string]string{}
		if w := frameOf(sent, f.room); w != nil {
			if len(w.Lines) > 0 {
				top = w.Lines[len(w.Lines)-1].Seq
			}
			now[h.mine] = w.Now
			for _, o := range w.Others {
				now[o.Side] = o.Doing
			}
		}
		d.with(f.room, func(l *live) {
			p := l.peer(them)
			p.top = max(p.top, top)
			p.toldTasks = f.tasksReady
			switch {
			case f.room == link:
				p.told.agreed, p.told.now = h.agreed, now
				if h.me != nil {
					p.told.me = string(profileJSON(*h.me))
				}
			case f.left:
				p.told.left = true
			default:
				p.told.now = now
				if f.group != nil {
					p.told.group = factsKey(f.group.Name, f.group.Sides)
					for side, source := range f.sources {
						if p.told.people == nil {
							p.told.people = map[string]string{}
						}
						p.told.people[side] = source
					}
				}
			}
		})
	}
}

// forget drops what them was told in every room: they sent their profile, so an answer of ours may have been lost.
func (d *Domain) forget(them string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, l := range d.rooms {
		if p := l.peers[them]; p != nil {
			p.told = told{}
		}
	}
}

// applyGroup keeps what them says of a group over link: a member's frame of one we host, the host's frame of one we are
// in, or a new group of theirs. Only the host says who is in a group, and a side speaks only for itself.
func (d *Domain) applyGroup(ctx context.Context, link roomstore.Room, me, them string, f assistantwire.RoomFrame, order uint64, capable bool) error {
	if !validID(f.ID, roomPrefix) || f.ID == link.ID {
		return nil
	}
	st := d.store()
	g, found, err := st.Room(ctx, f.ID)
	if err != nil {
		return err
	}
	rev, met := g.Rev, !found
	if met {
		if f.Group == nil || f.Left {
			return nil
		}
		g, found, err = d.meet(ctx, me, them, f)
		if err != nil || !found {
			return err
		}
	} else if !shares(g, me, them) {
		return nil
	}
	d.observeFrame(g, them, order, capable, &f)
	if g.Host == me {
		err = d.applyMember(ctx, g, me, them, f, capable)
	} else {
		err = d.applyHost(ctx, g, me, f, capable)
	}
	if err != nil {
		return err
	}
	if after, found, err := st.Room(ctx, f.ID); err != nil || !found || !met && after.Rev == rev {
		return err
	}
	d.touched()
	d.tell(f.ID)
	return nil
}

// applyMember keeps a member's frame of a group we host: what they have, that they left, or their lines and what they are
// at.
func (d *Domain) applyMember(ctx context.Context, g roomstore.Room, me, them string, f assistantwire.RoomFrame, capable bool) error {
	d.with(g.ID, func(l *live) {
		p := l.peer(them)
		if f.Have == 0 && p.top > 0 {
			p.told, p.top = told{}, 0 // they lost the group: they are told all of it again
		}
		p.have = max(f.Have, 0)
	})
	member, _ := person(g, them)
	switch {
	case g.Closed != nil || member.Left != nil:
		return nil
	case f.Left:
		d.removeMember(ctx, g.ID, me, them)
		return nil
	}
	return d.takeFrame(ctx, g, me, them, f, false, capable)
}

// applyHost keeps the host's frame of a group we are in: that we are out, or its people, its numbered lines and what
// everybody is at.
func (d *Domain) applyHost(ctx context.Context, g roomstore.Room, me string, f assistantwire.RoomFrame, capable bool) error {
	if f.Left {
		d.with(g.ID, func(l *live) { l.peer(g.Host).knows = true })
		if g.Closed == nil {
			d.endGroup(ctx, g.ID, g.Host)
		}
		return nil
	}
	if g.Closed != nil {
		return nil
	}
	if f.Group != nil && len(f.Group.Sides) > 0 && f.Group.Sides[0] == g.Host {
		in, err := d.follow(ctx, g, me, f.Group)
		if err != nil {
			return err
		}
		if !in {
			d.endGroup(ctx, g.ID, g.Host)
			return nil
		}
		if g, _, err = d.store().Room(ctx, g.ID); err != nil {
			return err
		}
	}
	return d.takeFrame(ctx, g, me, g.Host, f, true, capable)
}

// meet makes a group a host speaks of for the first time: it names itself first and us among the others, and we take
// part in no more than RoomGroupsMax of its groups. false: it is none we take.
func (d *Domain) meet(ctx context.Context, me, host string, f assistantwire.RoomFrame) (roomstore.Room, bool, error) {
	facts := f.Group
	name := clean(facts.Name, assistantwire.RoomNameMax)
	if name == "" || !validSides(facts.Sides) || facts.Sides[0] != host || !slices.Contains(facts.Sides, me) {
		return roomstore.Room{}, false, nil
	}
	st := d.store()
	rooms, err := st.Rooms(ctx)
	if err != nil || groupsWith(rooms, me, host) >= assistantwire.RoomGroupsMax {
		return roomstore.Room{}, false, err
	}
	profile, err := d.deps.Me(ctx)
	if err != nil {
		return roomstore.Room{}, false, err
	}
	now := d.now()
	g := roomstore.Room{ID: f.ID, Name: name, Host: host, Created: now}
	for _, side := range facts.Sides {
		p := roomstore.Person{Side: side, Profile: json.RawMessage(`{}`), Agreed: &now}
		if side == me {
			p.Profile = profileJSON(theirProfile(profile))
		}
		g.People = append(g.People, p)
	}
	if created, err := st.Create(ctx, g); err != nil || !created {
		return roomstore.Room{}, false, err
	}
	g, found, err := st.Room(ctx, f.ID)
	d.poke()
	d.touched()
	return g, found, err
}

// follow keeps what a group's host says of its people: their profiles, who we did not know and who is out. false: we
// are.
func (d *Domain) follow(ctx context.Context, g roomstore.Room, me string, facts *assistantwire.RoomGroup) (bool, error) {
	if !validSides(facts.Sides) || len(facts.People) > assistantwire.RoomGroupMax {
		return true, nil
	}
	profiles := map[string]json.RawMessage{}
	sides := slices.Clone(facts.Sides)
	for _, m := range facts.People {
		if validID(m.Side, sidePrefix) {
			profiles[m.Side] = profileJSON(theirProfile(m.RoomProfile))
			if !slices.Contains(sides, m.Side) {
				sides = append(sides, m.Side) // who left before we knew of them
			}
		}
	}
	for _, p := range g.People {
		if !slices.Contains(sides, p.Side) {
			sides = append(sides, p.Side)
		}
	}
	st, now := d.store(), d.now()
	for _, side := range sides {
		if side == me {
			continue
		}
		p := roomstore.Person{Side: side, Profile: profiles[side], Agreed: &now}
		if p.Profile == nil {
			p.Profile = json.RawMessage(`{}`)
		}
		if !slices.Contains(facts.Sides, side) {
			p.Left = &now
		}
		if _, err := st.Meet(ctx, g.ID, p); err != nil {
			return true, err
		}
	}
	return slices.Contains(facts.Sides, me), nil
}

// validSides reports that sides are two to RoomGroupMax different sides.
func validSides(sides []string) bool {
	if len(sides) < 2 || len(sides) > assistantwire.RoomGroupMax {
		return false
	}
	for i, side := range sides {
		if !validID(side, sidePrefix) || slices.Contains(sides[:i], side) {
			return false
		}
	}
	return true
}
