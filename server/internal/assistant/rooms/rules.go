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

	stopAfter   = 6    // lines of our assistant since a person's, after which the other's no longer wake it
	talkLines   = 100  // the lines the rules read back
	judgeLines  = 10   // the lines before the owner's that the look reads
	toldRunes   = 3000 // the characters of unread lines a turn tells
	readLines   = 50
	readBytes   = 16 << 10
	pageLines   = 50
	pageAtMost  = 100
	roomPrefix  = "room_"
	sidePrefix  = "side_"
	linePrefix  = "line_"
	cardPrefix  = "card_"
	idHexLength = 24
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

// sinceAPerson is how many lines side's assistant wrote since the last line a person wrote. talk is oldest first.
func sinceAPerson(talk []roomstore.Line, side string) int {
	n := 0
	for _, l := range talk {
		switch {
		case l.Kind != assistantwire.RoomKindSaid:
		case !l.Assistant:
			n = 0
		case l.Side == side:
			n++
		}
	}
	return n
}

// wakes reports that a numbered line after heard wakes our assistant: a line it did not write, but the other
// assistant's only while ours has written fewer than stopAfter since a person's.
func wakes(talk []roomstore.Line, me string, heard int64) bool {
	answering := sinceAPerson(talk, me) < stopAfter
	return slices.ContainsFunc(talk, func(l roomstore.Line) bool {
		return l.Seq > heard && l.Kind == assistantwire.RoomKindSaid && (!l.Assistant || l.Side != me && answering)
	})
}

// stops reports that the host writes that the assistants stopped: side's assistant answers no more, and that was not
// written since the last line by a person.
func stops(talk []roomstore.Line, side string) bool {
	if sinceAPerson(talk, side) < stopAfter {
		return false
	}
	for _, l := range slices.Backward(talk) {
		switch {
		case l.Kind == assistantwire.RoomKindSaid && !l.Assistant:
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
		if l.Kind == assistantwire.RoomKindSaid && !l.Assistant {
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

// forTurn is what of the unread lines (oldest first) our assistant is told: not its own and no events, and at most the
// newest toldRunes characters, the newest line cut when it alone is longer. earlier: something was left out.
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

// lineText is the words of a line: a said line's text or a card's title.
func lineText(l roomstore.Line) string {
	switch l.Kind {
	case assistantwire.RoomKindSaid:
		return saidBody(l).Text
	case assistantwire.RoomKindTask:
		return taskBody(l).Title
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
