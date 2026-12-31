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
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	fiveSeconds = 5 * time.Second // the owner's line waits that long before it leaves
	inviteLife  = 24 * time.Hour  // a room that does not open in this time is deleted
	nowLife     = 15 * time.Second
	busyAnswer  = 10 * time.Second // a waiting answer comes within this while somebody is at work
	awayAfter   = time.Minute      // the host counts a member away after this long without a call
	closeGrace  = 24 * time.Hour   // the host ends a link's credential once the member heard it closed, else after this long
	tellGiveUp  = 24 * time.Hour   // a member stops telling a host that it closed after this long

	talkLines   = 0    // all pending inputs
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
	framesMax   = 2*assistantwire.RoomGroupsMax + 1 // the frames of one half a side reads: the link's and its groups'
)

// validID reports that id is prefix and 24 lower-case hex digits.
func validID(id, prefix string) bool {
	rest, ok := strings.CutPrefix(id, prefix)
	return ok && len(rest) == idHexLength && isHex(rest)
}

func isHex(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return (r < '0' || r > '9') && (r < 'a' || r > 'f') }) < 0
}

// ValidStepTitle checks the same public label and embedded URL constraints
// as an outbound step before its private worker can start.
func ValidStepTitle(title string, guard func(string) string) bool {
	if title == "" || title != clean(title, assistantwire.RoomTitleMax) {
		return false
	}
	for _, u := range taskURLs.FindAllString(title, -1) {
		if !publicTaskURL(u, guard) {
			return false
		}
	}
	return true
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
		if l.Kind != assistantwire.RoomKindSaid || l.Assistant && l.Side == me {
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

// lineText is the words of a line: what was said or asked, a card's title or an answer's note.
func lineText(l roomstore.Line) string {
	switch l.Kind {
	case assistantwire.RoomKindSaid:
		return saidBody(l).Text
	case assistantwire.RoomKindRoomTask:
		return moveBody(l).Text
	case assistantwire.RoomKindTask:
		return taskBody(l).Title
	case assistantwire.RoomKindAsk:
		return askBody(l).Question
	case assistantwire.RoomKindAnswer:
		return answerBody(l).Note
	}
	return ""
}

func moveBody(l roomstore.Line) (a assistantwire.RoomTaskAction) {
	_ = json.Unmarshal(l.Body, &a)
	projectAction(&a)
	return a
}

// A numbered line must carry text for the peer to accept it.
func projectField(field *string) bool {
	text, clipped := textfmt.CutPromptEcho(*field)
	if !clipped {
		return false
	}
	if text == "" || text == prompts.RoomSilent {
		text = "…"
	}
	*field = text
	return true
}

func projectAction(a *assistantwire.RoomTaskAction) bool {
	fields := []*string{&a.Text, &a.Title, &a.Goal, &a.Acceptance}
	if a.Step != nil {
		fields = append(fields, &a.Step.PublicTitle)
	}
	for i := range a.Links {
		fields = append(fields, &a.Links[i].Label)
	}
	changed := false
	for _, field := range fields {
		if projectField(field) {
			changed = true
		}
	}
	return changed
}

func saidBody(l roomstore.Line) (b assistantwire.RoomSaidBody) {
	_ = json.Unmarshal(l.Body, &b)
	if l.Assistant {
		projectField(&b.Text)
	}
	return b
}

// A timeline and a task detail expose the same public fields as a replay.
// Preserve unrelated payloads, including unknown extensions, byte for byte.
func visibleBody(l roomstore.Line) json.RawMessage {
	if !l.Assistant {
		return l.Body
	}
	switch l.Kind {
	case assistantwire.RoomKindSaid:
		var b assistantwire.RoomSaidBody
		if json.Unmarshal(l.Body, &b) == nil && projectField(&b.Text) {
			raw, _ := json.Marshal(b)
			return raw
		}
	case assistantwire.RoomKindRoomTask:
		var a assistantwire.RoomTaskAction
		if json.Unmarshal(l.Body, &a) == nil && a.Known() && projectAction(&a) {
			raw, _ := json.Marshal(a)
			return raw
		}
	}
	return l.Body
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
