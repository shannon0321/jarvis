package rooms

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/jpeg"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// What crosses between two installations passes this file: a colleague's half is bounded here before anything keeps it,
// and our own half is built here, from public fields only, with every text of ours past the guard.

const (
	nameRunes    = 40
	photoBytes   = 32 << 10
	photoSide    = 1024
	bodyBytes    = 64 << 10 // the longest body of a line the exchange takes
	futureSkew   = 5 * time.Minute
	photoURLHead = "data:image/jpeg;base64,"
)

var (
	wordPattern = lazyre.New(`^[a-z][a-z0-9_]{0,31}$`) // a kind, a card's state or an event, of this version or a newer
	lookPattern = lazyre.New(`^[a-z0-9-]{0,40}$`)
	hues        = []string{"red", "orange", "amber", "green", "teal", "blue", "purple", "pink"}
	doings      = []string{assistantwire.RoomThinking, assistantwire.RoomChecking, assistantwire.RoomWriting, assistantwire.RoomAsking}
)

// clean keeps a name or a title to one line without control or bidirectional formatting characters, at most limit long.
func clean(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Bidi_Control, r):
			return -1
		case unicode.IsControl(r) || unicode.IsSpace(r):
			return ' '
		}
		return r
	}, s)
	if runes := []rune(strings.TrimSpace(s)); len(runes) > limit {
		return strings.TrimSpace(string(runes[:limit]))
	}
	return strings.TrimSpace(s)
}

// cleanText keeps a message's lines and drops its other control characters.
func cleanText(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s))
}

// theirProfile bounds what a side says of itself: only what a profile has, in its shape, gets in.
func theirProfile(p assistantwire.RoomProfile) assistantwire.RoomProfile {
	out := assistantwire.RoomProfile{Name: clean(p.Name, nameRunes), Assistant: clean(p.Assistant, nameRunes)}
	if slices.Contains(hues, p.Hue) {
		out.Hue = p.Hue
	}
	if lookPattern.MatchString(p.Look) {
		out.Look = p.Look
	}
	if _, ok := photoData(p.Photo); ok {
		out.Photo = p.Photo
	}
	return out
}

// photoData is the picture of a profile's data URL: a small JPEG.
func photoData(url string) ([]byte, bool) {
	encoded, ok := strings.CutPrefix(url, photoURLHead)
	if !ok || len(encoded) > base64.StdEncoding.EncodedLen(photoBytes) {
		return nil, false
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) > photoBytes {
		return nil, false
	}
	size, err := jpeg.DecodeConfig(bytes.NewReader(data))
	return data, err == nil && size.Width <= photoSide && size.Height <= photoSide
}

// theirNow is what a side says its assistant is at, "" for anything this version does not know.
func theirNow(s string) string {
	if slices.Contains(doings, s) {
		return s
	}
	return ""
}

// theirLine is a line a colleague's side sent, with only what a line carries; false for one that cannot be a line. The
// caller says whose it is.
func theirLine(l assistantwire.RoomLine, now time.Time) (roomstore.Line, bool) {
	if !validID(l.ID, linePrefix) || !wordPattern.MatchString(l.Kind) || l.Seq < 0 || len(l.Body) > bodyBytes {
		return roomstore.Line{}, false
	}
	body, ok := theirBody(l.Kind, l.Body)
	if !ok {
		return roomstore.Line{}, false
	}
	at := l.At
	if at.IsZero() || at.After(now.Add(futureSkew)) {
		at = now
	}
	return roomstore.Line{ID: l.ID, Seq: l.Seq, Kind: l.Kind, Assistant: l.Assistant, Body: body, At: at.UTC()}, true
}

// theirBody keeps a known kind's fields only, within their limits, and a kind of a newer version as it is.
func theirBody(kind string, raw json.RawMessage) (json.RawMessage, bool) {
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil || object == nil {
		return nil, false
	}
	var body any
	switch kind {
	case assistantwire.RoomKindSaid:
		var b assistantwire.RoomSaidBody
		if json.Unmarshal(raw, &b) != nil {
			return nil, false
		}
		if b.Text = cleanText(b.Text); b.Text == "" || utf8.RuneCountInString(b.Text) > assistantwire.RoomTextMax {
			return nil, false
		}
		body = b
	case assistantwire.RoomKindTask:
		var b assistantwire.RoomTaskBody
		if json.Unmarshal(raw, &b) != nil || !validID(b.Card, cardPrefix) || !wordPattern.MatchString(b.State) {
			return nil, false
		}
		b.Title = clean(b.Title, assistantwire.RoomTitleMax)
		body = b
	case assistantwire.RoomKindEvent:
		var b assistantwire.RoomEventBody
		if json.Unmarshal(raw, &b) != nil || !wordPattern.MatchString(b.What) {
			return nil, false
		}
		body = b
	default:
		return raw, true
	}
	kept, err := json.Marshal(body)
	return kept, err == nil
}

// publicLine is what of a stored line crosses: its public fields. A text of ours the guard refuses keeps it here.
func publicLine(l roomstore.Line, ours bool, guard func(string) string) (assistantwire.RoomLine, bool) {
	var body any
	var text string
	switch l.Kind {
	case assistantwire.RoomKindSaid:
		b := saidBody(l)
		body, text = b, b.Text
	case assistantwire.RoomKindTask:
		b := taskBody(l)
		body, text = b, b.Title
	case assistantwire.RoomKindEvent:
		body = eventBody(l)
	default:
		body, text = l.Body, string(l.Body)
	}
	if ours && text != "" && guard(text) != "" {
		return assistantwire.RoomLine{}, false
	}
	raw, err := json.Marshal(body)
	return assistantwire.RoomLine{ID: l.ID, Seq: l.Seq, Kind: l.Kind, Side: l.Side, Assistant: l.Assistant, At: l.At, Body: raw}, err == nil
}

// half is one side's half of an exchange before it leaves.
type half struct {
	mine   string // our side
	key    string
	hello  *assistantwire.RoomHello
	me     *assistantwire.RoomProfile
	agreed bool
	closed bool
	wait   int
	room   string // "": no frame
	have   int64
	now    string
	lines  []roomstore.Line
}

// compose is the one way anything of this side leaves it.
func compose(h half, guard func(string) string) assistantwire.RoomSync {
	out := assistantwire.RoomSync{V: assistantwire.RoomVersion, Key: h.key, Hello: h.hello, Agreed: h.agreed, Closed: h.closed, Wait: h.wait}
	if h.me != nil {
		p := *h.me
		if guard(p.Name) != "" {
			p.Name = ""
		}
		if guard(p.Assistant) != "" {
			p.Assistant = ""
		}
		p = theirProfile(p)
		out.Me = &p
	}
	if h.room == "" {
		return out
	}
	frame := assistantwire.RoomFrame{ID: h.room, Have: h.have, Now: theirNow(h.now)}
	size := 0
	for _, l := range h.lines {
		line, ok := publicLine(l, l.Side == h.mine, guard)
		if !ok {
			continue
		}
		if size += len(line.Body); len(frame.Lines) == assistantwire.RoomCallLines || len(frame.Lines) > 0 && size > assistantwire.RoomCallBytes {
			break
		}
		frame.Lines = append(frame.Lines, line)
	}
	out.Rooms = []assistantwire.RoomFrame{frame}
	return out
}

// frameOf is the part of an exchange about room.
func frameOf(s assistantwire.RoomSync, room string) *assistantwire.RoomFrame {
	i := slices.IndexFunc(s.Rooms, func(f assistantwire.RoomFrame) bool { return f.ID == room })
	if i < 0 {
		return nil
	}
	return &s.Rooms[i]
}
