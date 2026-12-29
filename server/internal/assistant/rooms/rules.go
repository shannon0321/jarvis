package rooms

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

// The rules of a room as functions of its stored lines and people: what state it is in, who wakes the assistant, when
// the assistants stop, and what a turn tells.

const (
	fiveSeconds = 5 * time.Second // the owner's line waits that long before it leaves
	inviteLife  = 24 * time.Hour  // a room that does not open in this time is deleted
	nowLife     = 15 * time.Second
	busyAnswer  = 10 * time.Second // a waiting answer comes within this while somebody is at work
	awayAfter   = time.Minute      // the host counts a member away after this long without a call
	closeGrace  = 24 * time.Hour   // the host ends a link's credential once the member heard it closed, else after this long
	tellGiveUp  = 24 * time.Hour   // a member stops telling a host that it closed after this long

	stopAfter      = 6    // lines of our assistant since a person's, after which the other's no longer wake it
	groupStopAfter = 12   // a group's assistant line that makes this many since a person's wakes nobody, nor do later ones
	talkLines      = 100  // the lines the rules read back
	judgeLines     = 10   // the lines before the owner's that the look reads
	toldRunes      = 3000 // the characters of unread lines a turn tells
	readLines      = 50
	readBytes      = 16 << 10
	pageLines      = 50
	pageAtMost     = 100
	roomPrefix     = "room_"
	sidePrefix     = "side_"
	linePrefix     = "line_"
	cardPrefix     = "card_"
	idHexLength    = 24
	framesMax      = 2*assistantwire.RoomGroupsMax + 1 // the frames of one half a side reads: the link's and its groups'
)

// validID reports that id is prefix and 24 lower-case hex digits.
func validID(id, prefix string) bool {
	rest, ok := strings.CutPrefix(id, prefix)
	return ok && len(rest) == idHexLength && isHex(rest)
}

func isHex(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return (r < '0' || r > '9') && (r < 'a' || r > 'f') }) < 0
}

// person is side's row of the room.
func person(r roomstore.Room, side string) (roomstore.Person, bool) {
	i := slices.IndexFunc(r.People, func(p roomstore.Person) bool { return p.Side == side })
	if i < 0 {
		return roomstore.Person{}, false
	}
	return r.People[i], true
}

// partner is the other side of a room of two.
func partner(r roomstore.Room, me string) (roomstore.Person, bool) {
	i := slices.IndexFunc(r.People, func(p roomstore.Person) bool { return p.Side != me })
	if i < 0 {
		return roomstore.Person{}, false
	}
	return r.People[i], true
}

// opened reports that every owner said the words are the same: lines cross from then on.
func opened(r roomstore.Room) bool {
	return len(r.People) > 1 && !slices.ContainsFunc(r.People, func(p roomstore.Person) bool { return p.Agreed == nil })
}

// expired reports that a room did not open in time: it is over, whether or not it is deleted yet.
func expired(r roomstore.Room, now time.Time) bool {
	return !opened(r) && !now.Before(r.Created.Add(inviteLife))
}

// state is where a room stands (assistantwire.RoomState…).
func state(r roomstore.Room) string {
	switch {
	case r.Closed != nil:
		return assistantwire.RoomStateClosed
	case len(r.People) < 2:
		return assistantwire.RoomStateInvited
	case !opened(r):
		return assistantwire.RoomStateComparing
	}
	return assistantwire.RoomStateOpen
}

// personsLine reports that a person said l.
func personsLine(l roomstore.Line) bool { return l.Kind == assistantwire.RoomKindSaid && !l.Assistant }

// assistantsLine reports that an assistant wrote l, and that it counts against the limits: something it said, or asked.
// An answer counts as none.
func assistantsLine(l roomstore.Line) bool {
	return l.Assistant && (l.Kind == assistantwire.RoomKindSaid || l.Kind == assistantwire.RoomKindAsk)
}

// sinceAPerson is how many lines side's assistant wrote since the last line a person wrote, or with "" every side's.
// talk is oldest first.
func sinceAPerson(talk []roomstore.Line, side string) int {
	n := 0
	for _, l := range talk {
		switch {
		case personsLine(l):
			n = 0
		case assistantsLine(l) && (side == "" || l.Side == side):
			n++
		}
	}
	return n
}

// silenced says of each line of talk whether it wakes nobody since the assistants have written as much as they may. In a
// chat of two: the other assistant's lines, once ours has written stopAfter since a person's. In a group: the twelfth
// line assistants write since a person's and every one after it, so that the host's note that they stopped stays the
// last word; a question of those only until a person writes.
func silenced(talk []roomstore.Line, me string, group bool) []bool {
	out := make([]bool, len(talk))
	if !group {
		stopped := sinceAPerson(talk, me) >= stopAfter
		for i, l := range talk {
			out[i] = stopped && l.Side != me && assistantsLine(l)
		}
		return out
	}
	n := 0
	for i, l := range talk {
		switch {
		case personsLine(l):
			n = 0
			for j := range i {
				out[j] = out[j] && talk[j].Kind != assistantwire.RoomKindAsk
			}
		case assistantsLine(l):
			n++
			out[i] = n >= groupStopAfter
		}
	}
	return out
}

// wakes reports that a numbered line after heard wakes our assistant, the only rule of that. In a chat of two: a
// person's line, the other assistant's, and the end of a question ours asked. In a group: our owner's line, a line of
// somebody else that names our owner or our assistant, a question that waits for our answer, and the end of one ours
// asked. An assistant's line wakes nobody where it is silenced, and a card never does. me is our side as the room has
// it, qs the room's questions.
func wakes(talk []roomstore.Line, qs []*question, me assistantwire.RoomPerson, group bool, heard int64) bool {
	silent := silenced(talk, me.Side, group)
	for i, l := range talk {
		if l.Seq <= heard {
			continue
		}
		switch {
		case l.Kind == assistantwire.RoomKindEvent:
			if b := eventBody(l); b.What == assistantwire.RoomAskClosed {
				if q := find(qs, b.Ask); q != nil && q.line.Side == me.Side {
					return true
				}
			}
		case l.Kind != assistantwire.RoomKindSaid && l.Kind != assistantwire.RoomKindAsk:
		case l.Side == me.Side:
			if personsLine(l) {
				return true
			}
		case silent[i]:
		case !group:
			return true
		case len(Named(lineText(l), []assistantwire.RoomPerson{me})) > 0:
			return true
		case l.Kind == assistantwire.RoomKindAsk:
			if q := find(qs, l.ID); q != nil && q.waits(me.Side) {
				return true
			}
		}
	}
	return false
}

// stops reports that the host writes that the assistants stopped: side's, or with "" all of them together, have written
// limit lines since a person's, and that was not written since then.
func stops(talk []roomstore.Line, side string, limit int) bool {
	if sinceAPerson(talk, side) < limit {
		return false
	}
	for _, l := range slices.Backward(talk) {
		switch {
		case personsLine(l):
			return true
		case l.Kind == assistantwire.RoomKindEvent && eventBody(l).What == assistantwire.RoomStopped:
			return false
		}
	}
	return true
}

// lastPersonLine is the id of the newest line a person wrote, "" for none.
func lastPersonLine(talk []roomstore.Line) string {
	for _, l := range slices.Backward(talk) {
		if personsLine(l) {
			return l.ID
		}
	}
	return ""
}

// eventID is the id of an event the host writes once for key in a room, so that writing it again writes nothing.
func eventID(room, key string) string {
	sum := sha256.Sum256([]byte(room + "\x00" + key))
	return linePrefix + hex.EncodeToString(sum[:])[:idHexLength]
}

// forTurn is what of the unread lines of a page (oldest first) our assistant is told: not its own and no events; at most
// the newest toldRunes characters, the newest line cut when it alone is longer. earlier: something was left out.
func forTurn(unread []roomstore.Line, me string) (told []roomstore.Line, earlier bool) {
	left := toldRunes
	for _, l := range slices.Backward(unread) {
		if l.Kind == assistantwire.RoomKindEvent || l.Assistant && l.Side == me {
			continue
		}
		n := utf8.RuneCountInString(lineText(l))
		if n > left {
			earlier = true
			if len(told) > 0 || l.Kind != assistantwire.RoomKindSaid {
				break
			}
			body := saidBody(l)
			body.Text = string([]rune(body.Text)[:left]) + "…"
			l.Body, _ = json.Marshal(body)
			n = left
		}
		left -= n
		told = append(told, l)
	}
	slices.Reverse(told)
	return told, earlier
}

// ownersTurn is the owner's newest line when every line told is the owner's own, nil otherwise: then a colleague's
// words caused the turn.
func ownersTurn(told []roomstore.Line, me string) *OwnerLine {
	if len(told) == 0 || slices.ContainsFunc(told, func(l roomstore.Line) bool {
		return l.Kind != assistantwire.RoomKindSaid || l.Side != me || l.Assistant
	}) {
		return nil
	}
	last := told[len(told)-1]
	return &OwnerLine{ID: last.ID, Text: saidBody(last).Text}
}

// lineText is the words of a line: what was said or asked, a card's title or an answer's note.
func lineText(l roomstore.Line) string {
	switch l.Kind {
	case assistantwire.RoomKindSaid:
		return saidBody(l).Text
	case assistantwire.RoomKindTask:
		return taskBody(l).Title
	case assistantwire.RoomKindAsk:
		return askBody(l).Question
	case assistantwire.RoomKindAnswer:
		return answerBody(l).Note
	}
	return ""
}

func saidBody(l roomstore.Line) (b assistantwire.RoomSaidBody) {
	_ = json.Unmarshal(l.Body, &b)
	return b
}

func taskBody(l roomstore.Line) (b assistantwire.RoomTaskBody) {
	_ = json.Unmarshal(l.Body, &b)
	return b
}

func eventBody(l roomstore.Line) (b assistantwire.RoomEventBody) {
	_ = json.Unmarshal(l.Body, &b)
	return b
}

// allowance is a budget that fills again: burst at once, then per second.
type allowance struct {
	left float64
	at   time.Time
}

// take answers how much of want the budget gives now.
func (a *allowance) take(now time.Time, want int, burst, perSecond float64) int {
	if a.at.IsZero() {
		a.left = burst
	} else if passed := now.Sub(a.at); passed > 0 {
		a.left = min(burst, a.left+passed.Seconds()*perSecond)
	}
	a.at = now
	got := min(want, int(a.left))
	a.left -= float64(got)
	return got
}
