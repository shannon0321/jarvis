package logicalindex

import (
	"context"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A send to a logical conversation goes to its active physical segment, so the
// devices hold a refused one under that segment's (machine, session). Rows and
// the owner's Retry and Delete address the logical conversation instead.

// Held is machine's held messages by session as its rows show them. held reads
// one physical computer's messages (Devices.HeldMessages); aliases names every
// physical identity of a computer. A segment's messages appear under its
// conversation's root, merged oldest first with those held there already, and
// never under the segment's own id, which would draw a row of its own.
// Sessions outside logical conversations keep what the devices hold.
func Held(machine string, lang i18n.Lang, rows Rows, aliases func(string) []string,
	held func(string, i18n.Lang) map[string][]proto.UndeliveredMessage) map[string][]proto.UndeliveredMessage {
	read := map[string]map[string][]proto.UndeliveredMessage{}
	of := func(m string) map[string][]proto.UndeliveredMessage {
		v, ok := read[m]
		if !ok {
			v = held(m, lang)
			read[m] = v
		}
		return v
	}
	own := of(machine)
	conversations, index, err := rows()
	if err != nil || len(conversations) == 0 {
		return own
	}
	var out map[string][]proto.UndeliveredMessage
	put := func(sid string, list []proto.UndeliveredMessage) {
		if out == nil {
			out = map[string][]proto.UndeliveredMessage{}
		}
		out[sid] = list
	}
	for sid, list := range own {
		if c, err := Root(index, aliases(machine), sid); err != nil || c == nil || c.MachineID == machine && c.SessionID == sid {
			put(sid, list)
		}
	}
	for i := range conversations {
		c := &conversations[i]
		if c.MachineID != machine {
			continue
		}
		list, seen := out[c.SessionID], map[[2]string]bool{{machine, c.SessionID}: true}
		for _, segment := range c.Segments {
			for _, m := range aliases(segment.MachineID) {
				if key := [2]string{m, segment.SessionID}; !seen[key] {
					seen[key] = true
					list = append(slices.Clip(list), of(m)[segment.SessionID]...)
				}
			}
		}
		if len(list) > len(out[c.SessionID]) {
			slices.SortStableFunc(list, func(a, b proto.UndeliveredMessage) int { return a.At.Compare(b.At) })
			put(c.SessionID, list)
		}
	}
	return out
}

// HeldAct is act (Devices.HeldRetry or HeldDelete, which find a held message
// by session on any computer) on message msg of session sid, held under sid
// itself or under a physical segment of a logical conversation rooted at sid.
func HeldAct(ctx context.Context, rows Rows, sid, msg string,
	act func(context.Context, string, string) (bool, error)) (bool, error) {
	conversations, _, _ := rows()
	sessions := []string{sid}
	for i := range conversations {
		for _, segment := range conversations[i].Segments {
			if conversations[i].SessionID == sid && !slices.Contains(sessions, segment.SessionID) {
				sessions = append(sessions, segment.SessionID)
			}
		}
	}
	for _, id := range sessions {
		if found, err := act(ctx, id, msg); found || err != nil {
			return found, err
		}
	}
	return false, nil
}
