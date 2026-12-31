package rooms

import (
	"context"
	"errors"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

func (d *Domain) reactionRoute(w http.ResponseWriter, req *http.Request) {
	var in assistantwire.ReactionPut
	if !d.read(w, req, smallBody, &in) {
		return
	}
	if !in.Valid() {
		d.fail(w, badRequest(errors.New("invalid reaction")))
		return
	}
	ctx := req.Context()
	r, me, err := d.openRoom(ctx, req.PathValue("id"))
	if err != nil {
		d.fail(w, err)
		return
	}
	line, found, err := d.store().Line(ctx, in.TargetID)
	if err != nil {
		d.fail(w, err)
		return
	}
	if !found || line.Room != r.ID || line.Seq == 0 || line.Kind != assistantwire.RoomKindSaid {
		d.fail(w, Fail(assistantwire.CodeRoomUnknown, errors.New("no such message")))
		return
	}
	a := assistantwire.RoomReaction{Actor: me, TargetID: line.ID, Emoji: in.Emoji, Active: in.Action == "add"}
	d.done(w, d.applyReactions(ctx, r.ID, "", []assistantwire.RoomReaction{a}))
}

func (d *Domain) applyReactions(ctx context.Context, room, peer string, changes []assistantwire.RoomReaction) error {
	if len(changes) == 0 {
		return nil
	}
	changed, err := d.store().ApplyReactions(ctx, room, peer, changes)
	if err == nil && changed {
		d.deps.ReactionsChanged()
		d.notifyLinks()
	}
	return err
}

// A caller advertises its cursor. A reply only uses the capabilities in
// that request, even when a newer call arrived during its long poll.
func (d *Domain) offerReactions(ctx context.Context, r roomstore.Room, me, them string, f *frame, remote assistantwire.RoomFrame, calling bool, remaining int) error {
	if calling {
		d.with(r.ID, func(l *live) {
			p := l.peer(them)
			remote.ReactionHave, remote.Have = p.reactionHave, p.have
		})
	} else if remote.ReactionHave == nil {
		return nil
	}
	peer, _ := person(r, them)
	f.reactionHave = &peer.ReactionHave
	if remote.ReactionHave == nil || remaining == 0 {
		return nil
	}
	var err error
	f.reactions, err = d.store().ReactionChanges(ctx, r.ID, me, them, r.Host == me, *remote.ReactionHave, remote.Have, remaining)
	return err
}

// Only the host may relay another member's changes. No peer writes our own.
func (d *Domain) takeReactions(ctx context.Context, r roomstore.Room, me, them string, f assistantwire.RoomFrame) error {
	if f.ReactionHave == nil {
		return nil
	}
	var changes []assistantwire.RoomReaction
	for _, a := range f.Reactions {
		if a.Actor == me || (r.Host != them && a.Actor != them) || !assistantwire.ReactionEmoji(a.Emoji) {
			continue
		}
		if _, ok := person(r, a.Actor); ok {
			changes = append(changes, a)
		}
	}
	return d.applyReactions(ctx, r.ID, them, changes)
}
