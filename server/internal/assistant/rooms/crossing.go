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
	"github.com/shannon0321/jarvis/server/internal/dlp"
	"github.com/shannon0321/jarvis/server/internal/egressguard"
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
	longestAsk   = AskHoursMax * time.Hour // no question of theirs waits longer
	photoURLHead = "data:image/jpeg;base64,"
)

var (
	taskURLs    = lazyre.New(`(?i)[a-z][a-z0-9+.-]*://[^[:space:]<>"]+`)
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
	out := assistantwire.RoomProfile{Attachments: p.Attachments, Calls: p.Calls, Name: clean(p.Name, nameRunes), Assistant: clean(p.Assistant, nameRunes),
		Team: clean(p.Team, nameRunes), At: max(p.At, 0)}
	if slices.Contains(hues, p.Hue) {
		out.Hue = p.Hue
	}
	if lookPattern.MatchString(p.Look) {
		out.Look = p.Look
	}
	if _, ok := photoData(p.Photo); ok {
		out.Photo = p.Photo
	}
	if _, ok := photoData(p.AssistantPhoto); ok {
		out.AssistantPhoto = p.AssistantPhoto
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

func validActivity(s string) bool {
	doing, line, has := strings.Cut(s, ":")
	return slices.Contains(doings, doing) && (!has || validID(line, linePrefix))
}

// A wait attached to a call names an owner-only approval. Keep it on the local
// row and off both direct and relayed frames. Legacy room-wide activity remains public.
func theirNow(s string) string {
	if !validActivity(s) || strings.HasPrefix(s, assistantwire.RoomAsking+":") {
		return ""
	}
	return s
}

// theirLine is a line a colleague's side sent, with only what a line carries; false for one that cannot be a line. The
// caller says whose it is.
func theirLine(l assistantwire.RoomLine, now time.Time) (roomstore.Line, bool) {
	if !validID(l.ID, linePrefix) || !wordPattern.MatchString(l.Kind) || l.Seq < 0 || len(l.Body) > bodyBytes {
		return roomstore.Line{}, false
	}
	if len(l.Attachments) != 0 && (l.Kind != assistantwire.RoomKindSaid || l.Assistant) {
		return roomstore.Line{}, false
	}
	body, ok := theirBody(l)
	if !ok {
		return roomstore.Line{}, false
	}
	at := l.At
	if at.IsZero() || at.After(now.Add(futureSkew)) {
		at = now
	}
	if l.Kind == assistantwire.RoomKindAsk {
		var ask assistantwire.RoomAskBody
		_ = json.Unmarshal(body, &ask)
		if latest := now.Add(longestAsk); ask.Until.After(latest) {
			ask.Until = latest.UTC()
			body, _ = json.Marshal(ask)
		}
	}
	line := roomstore.Line{Files: l.Attachments, ID: l.ID, Seq: l.Seq, Kind: l.Kind, Assistant: l.Assistant, Body: body, At: at.UTC()}
	if (l.Kind == assistantwire.RoomKindSaid || l.Kind == assistantwire.RoomKindRoomTask) && validID(l.ReplyTo, linePrefix) {
		line.ReplyTo = l.ReplyTo
	}
	return line, true
}

// theirBody keeps a known kind's fields only, within their limits, and a kind of a newer version as it is.
func theirBody(l assistantwire.RoomLine) (json.RawMessage, bool) {
	kind, raw, files := l.Kind, l.Body, l.Attachments
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil || object == nil {
		return nil, false
	}
	var body any
	var opaque bool
	switch kind {
	case assistantwire.RoomKindContinue:
		var b assistantwire.RoomContinue
		if json.Unmarshal(raw, &b) != nil || !validID(b.Pause, linePrefix) {
			return nil, false
		}
		body = b
	case assistantwire.RoomKindSaid:
		var b assistantwire.RoomSaidBody
		if json.Unmarshal(raw, &b) != nil {
			return nil, false
		}
		if b.Answers != "" && !validID(b.Answers, linePrefix) || b.RoomTaskID != "" && !validID(b.RoomTaskID, linePrefix) ||
			b.Outcome != "" && (!l.Assistant || !wordPattern.MatchString(b.Outcome)) {
			return nil, false
		}
		var err error
		b.Attachments, err = describe(files)
		if b.Text = cleanText(b.Text); err != nil || b.Text == "" && len(files) == 0 || utf8.RuneCountInString(b.Text) > assistantwire.RoomTextMax {
			return nil, false
		}
		body = b
	case assistantwire.RoomKindRoomTask:
		for _, key := range []string{"author", "side", "assistant", "state", "next_actor", "creator_side"} {
			if _, forged := object[key]; forged {
				return nil, false
			}
		}
		action, ok := taskAction(raw, l.ID, l.Assistant, dlp.Scan)
		if !ok {
			return nil, false
		}
		body, opaque = action, !action.Known()
	case assistantwire.RoomKindTask:
		var b assistantwire.RoomTaskBody
		if json.Unmarshal(raw, &b) != nil || !validID(b.Card, cardPrefix) || !wordPattern.MatchString(b.State) {
			return nil, false
		}
		b.Title = clean(b.Title, assistantwire.RoomTitleMax)
		body = b
	case assistantwire.RoomKindEvent:
		var b assistantwire.RoomEventBody
		if json.Unmarshal(raw, &b) != nil || !wordPattern.MatchString(b.What) ||
			b.Side != "" && !validID(b.Side, sidePrefix) || b.Ask != "" && !validID(b.Ask, linePrefix) {
			return nil, false
		}
		body = b
	case assistantwire.RoomKindAsk:
		var b assistantwire.RoomAskBody
		if json.Unmarshal(raw, &b) != nil || b.Until.IsZero() || len(b.People) > assistantwire.RoomGroupMax ||
			slices.ContainsFunc(b.People, func(side string) bool { return !validID(side, sidePrefix) }) {
			return nil, false
		}
		var ok bool
		if b.Question, ok = bounded(b.Question, assistantwire.RoomQuestionMax); !ok || b.Question == "" {
			return nil, false
		}
		if b.IfYes, ok = bounded(b.IfYes, assistantwire.RoomIfYesMax); !ok {
			return nil, false
		}
		body = b
	case assistantwire.RoomKindAnswer:
		var b assistantwire.RoomAnswerBody
		if json.Unmarshal(raw, &b) != nil || !validID(b.Ask, linePrefix) {
			return nil, false
		}
		var ok bool
		if b.Note, ok = bounded(b.Note, assistantwire.RoomNoteMax); !ok {
			return nil, false
		}
		body = b
	default:
		return raw, true
	}
	kept, err := json.Marshal(body)
	if err != nil || len(kept) > bodyBytes {
		return nil, false
	}
	// Keep future evidence only after checking the escaped public projection.
	if opaque {
		return raw, true
	}
	return kept, true
}

// Room task clocks cross the JavaScript wire as exact integers.
const maxTaskNumber = 1<<53 - 1

// ValidRoomTaskAction checks the public shape. The reducer checks authorship,
// membership, references and revisions against the preceding numbered history.
func ValidRoomTaskAction(a assistantwire.RoomTaskAction, guard func(string) string) bool {
	if !validID(a.RoomTaskID, linePrefix) || !wordPattern.MatchString(a.Op) ||
		a.IfRev < 0 || a.IfRev > maxTaskNumber || a.IfUpdatedSeq < 0 || a.IfUpdatedSeq > maxTaskNumber {
		return false
	}
	// A link pasted into prose is subject to the same policy as a structured link.
	safe := func(text string) bool {
		for _, u := range taskURLs.FindAllString(text, -1) {
			if !publicTaskURL(u, guard) {
				return false
			}
		}
		return guard(text) == ""
	}
	title := func(s string) bool { return s == clean(s, assistantwire.RoomTitleMax) && safe(s) }
	words := func(s string, limit int) bool {
		return s == cleanText(s) && utf8.RuneCountInString(s) <= limit && safe(s)
	}
	if !title(a.Title) || !words(a.Text, assistantwire.RoomTextMax) ||
		!words(a.Goal, assistantwire.RoomQuestionMax) || !words(a.Acceptance, assistantwire.RoomQuestionMax) {
		return false
	}
	for _, link := range a.Links {
		if link.Label == "" || !title(link.Label) || !publicTaskURL(link.URL, guard) {
			return false
		}
	}
	if a.Answers != "" && !validID(a.Answers, linePrefix) ||
		a.StepID != "" && !validID(a.StepID, cardPrefix) ||
		a.HumanReply != "" && !validID(a.HumanReply, linePrefix) {
		return false
	}
	if a.To != nil && (!validID(a.To.Side, sidePrefix) || !wordPattern.MatchString(a.To.Kind)) {
		return false
	}
	if step := a.Step; step != nil && (!validID(step.StepID, cardPrefix) || step.Version <= 0 || step.Version > maxTaskNumber ||
		step.PublicTitle == "" || !title(step.PublicTitle) || !wordPattern.MatchString(step.State)) {
		return false
	}
	if !a.Known() {
		return true
	}
	if a.Op == assistantwire.RoomTaskStepOp {
		s := a.Step
		if s == nil {
			return false
		}
		switch s.State {
		case assistantwire.RoomCardWaiting, assistantwire.RoomCardWorking, assistantwire.RoomCardBlocked, assistantwire.RoomCardDone, assistantwire.RoomStepWithdrawn:
		default:
			return false
		}
		if a.Answers != "" || a.Text != "" || len(a.Links) > 0 {
			return false
		}
	} else if a.Step != nil || a.Text == "" {
		return false
	}
	if a.Op == assistantwire.RoomTaskCreate {
		if a.Title == "" || a.Goal == "" || a.Acceptance == "" {
			return false
		}
	} else if a.Title != "" || a.Goal != "" || a.Acceptance != "" {
		return false
	}
	if a.HumanReply != "" && a.Op != assistantwire.RoomTaskJoin || a.StepID != "" && a.Op != assistantwire.RoomTaskUpdate {
		return false
	}
	switch a.Op {
	case assistantwire.RoomTaskCreate, assistantwire.RoomTaskUpdate, assistantwire.RoomTaskStepOp:
		if a.IfRev != 0 {
			return false
		}
	default:
		if a.IfRev <= 0 {
			return false
		}
	}
	if a.Op == assistantwire.RoomTaskDone {
		if a.IfUpdatedSeq < a.IfRev {
			return false
		}
	} else if a.IfUpdatedSeq != 0 {
		return false
	}
	if a.To == nil {
		return a.Op != assistantwire.RoomTaskHandoff && a.Op != assistantwire.RoomTaskWaitHuman
	}
	switch a.Op {
	case assistantwire.RoomTaskCreate, assistantwire.RoomTaskHandoff:
		return a.To.Kind == assistantwire.RoomActorAssistant
	case assistantwire.RoomTaskWaitHuman:
		return a.To.Kind == assistantwire.RoomActorHuman
	}
	return false
}

func publicTaskURL(raw string, guard func(string) string) bool {
	if strings.ContainsAny(raw, "?#@\\%") || guard(raw) != "" {
		return false
	}
	u, err := egressguard.CheckURL(raw, egressguard.Options{RequireHTTPS: true})
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return strings.ContainsAny(host, ".:") && !strings.HasSuffix(host, ".localhost") && !strings.HasSuffix(host, ".local") && guard(u.Path) == ""
}

// taskAction projects only public fields, even when relaying a member's line.
// Future operations remain read-only until the reducer understands them.
func taskAction(raw json.RawMessage, id string, assistant bool, guard func(string) string) (assistantwire.RoomTaskAction, bool) {
	var a assistantwire.RoomTaskAction
	if !assistant || len(raw) > bodyBytes || json.Unmarshal(raw, &a) != nil {
		return a, false
	}
	if a.Known() && (a.Op == assistantwire.RoomTaskCreate) != (id == a.RoomTaskID) {
		return a, false
	}
	if !ValidRoomTaskAction(a, guard) {
		return a, false
	}
	projectAction(&a)
	return a, true
}

// bounded is a text of at most limit characters without control characters but line ends; false for a longer one.
func bounded(text string, limit int) (string, bool) {
	text = cleanText(text)
	return text, utf8.RuneCountInString(text) <= limit
}

// publicLine is what of a stored line crosses: its public fields. A text of ours the guard refuses keeps it here.
func publicLine(l roomstore.Line, ours, files bool, guard func(string) string) (assistantwire.RoomLine, bool) {
	var body any
	var text string
	var attachments []assistantwire.RoomFile
	switch l.Kind {
	case assistantwire.RoomKindSaid:
		b := saidBody(l)
		if files {
			for _, f := range b.Attachments {
				attachments = append(attachments, assistantwire.RoomFile{Name: f.Name})
			}
		} else if len(b.Attachments) > 0 && b.Text == "" {
			b.Text = "\U0001f4ce"
		}
		b.Attachments = nil
		body, text = b, b.Text
	case assistantwire.RoomKindRoomTask:
		a, ok := taskAction(l.Body, l.ID, l.Assistant, guard)
		if !ok {
			return assistantwire.RoomLine{}, false
		}
		body = a
	case assistantwire.RoomKindTask:
		b := taskBody(l)
		body, text = b, b.Title
	case assistantwire.RoomKindEvent:
		body = eventBody(l)
	case assistantwire.RoomKindAsk:
		b := askBody(l)
		body, text = b, b.Question+"\n"+b.IfYes
	case assistantwire.RoomKindAnswer:
		b := answerBody(l)
		body, text = b, b.Note
	default:
		body, text = l.Body, string(l.Body)
	}
	if ours && text != "" && guard(text) != "" {
		return assistantwire.RoomLine{}, false
	}
	raw, err := json.Marshal(body)
	return assistantwire.RoomLine{Attachments: attachments, ID: l.ID, Seq: l.Seq, ReplyTo: l.ReplyTo, Kind: l.Kind, Side: l.Side, Assistant: l.Assistant, At: l.At, Body: raw}, err == nil && (l.Kind != assistantwire.RoomKindRoomTask || len(raw) <= bodyBytes)
}

// half is one side's half of an exchange before it leaves.
type half struct {
	files  bool   // the peer advertised support in its profile
	mine   string // our side
	key    string
	hello  *assistantwire.RoomHello
	me     *assistantwire.RoomProfile
	agreed bool
	closed bool
	wait   int
	frames []frame
}

// frame is one room's part of a half.
type frame struct {
	reactionHave *int64
	reactions    []assistantwire.RoomReaction
	tasksReady   bool
	room         string
	have         int64
	now          []work // of our side, and as a group's host of the other members
	left         bool
	lines        []roomstore.Line
	group        *assistantwire.RoomGroup // a group's host's: what of the group the member was not told

	// What delivered notes of it, and never leaves: the stored profiles group carries, by side, and whether the room
	// is one we do not have.
	sources map[string]string
	unknown bool
}

// work is what the assistant of side is at, as a frame tells it.
type work struct {
	side  string
	doing string // before the frame's lines were read
	ends  string // the line that ends it
	told  string // what the other side was told last
}

// with is what a frame that brings lines says of w; more: others are left for the next call. Nobody hears that an
// assistant is at rest before its reply is there, nor that it is at work beside it.
func (w work) with(lines []assistantwire.RoomLine, more bool) string {
	switch {
	case slices.ContainsFunc(lines, func(l assistantwire.RoomLine) bool { return l.ID == w.ends }):
		return ""
	case w.doing == "" && more:
		return w.told
	}
	return theirNow(w.doing)
}

// compose is the one way anything of this side leaves it: only public fields, our texts and names past the guard, and
// at most RoomCallLines lines of RoomCallBytes in all, a frame's lines in their order.
func compose(h half, guard func(string) string) assistantwire.RoomSync {
	out := assistantwire.RoomSync{V: assistantwire.RoomVersion, RoomTasksV1: len(h.frames) > 0, Key: h.key, Hello: h.hello, Groups: true, Agreed: h.agreed,
		Closed: h.closed, Wait: h.wait}
	if h.me != nil {
		p := ownProfile(*h.me, guard)
		p.Attachments = true
		out.Me = &p
	}
	// Our profile requests a fresh one from the host, including after a failed call.
	// Let it answer before sending a file that an older host cannot take.
	refresh := h.key != "" && h.me != nil
	attached := false
	lines, size := 0, 0
	for _, f := range h.frames {
		frame := assistantwire.RoomFrame{ID: f.room, ReactionHave: f.reactionHave, Reactions: f.reactions, TasksReady: f.tasksReady, Have: f.have, Left: f.left}
		more := len(f.lines) == assistantwire.RoomCallLines // the store gives no more at once
		for _, l := range f.lines {
			line, ok := publicLine(l, l.Side == h.mine, h.files || refresh, guard)
			if !ok {
				continue
			}
			if lines == assistantwire.RoomCallLines || lines > 0 && size+len(line.Body) > assistantwire.RoomCallBytes {
				more = true
				break
			}
			if len(line.Attachments) != 0 {
				if refresh {
					out.Wait, more = 0, true
					break
				}
				if attached {
					more = true
					break // leave this line and its successors for the next call
				}
				attached = true
			}
			lines, size = lines+1, size+len(line.Body)
			frame.Lines = append(frame.Lines, line)
		}
		if g := f.group; g != nil {
			frame.Group = &assistantwire.RoomGroup{Name: clean(g.Name, assistantwire.RoomNameMax), Sides: g.Sides}
			for _, m := range g.People {
				m.RoomProfile = ownProfile(m.RoomProfile, guard)
				frame.Group.People = append(frame.Group.People, m)
			}
		}
		for _, w := range f.now {
			doing := w.with(frame.Lines, more)
			if w.side == h.mine {
				frame.Now = doing
			} else if doing != "" {
				frame.Others = append(frame.Others, assistantwire.RoomNow{Side: w.side, Doing: doing})
			}
		}
		out.Rooms = append(out.Rooms, frame)
	}
	return out
}

// ownProfile is a profile as it leaves: in a profile's shape, without a name or a team the guard refuses.
func ownProfile(p assistantwire.RoomProfile, guard func(string) string) assistantwire.RoomProfile {
	for _, text := range []*string{&p.Name, &p.Assistant, &p.Team} {
		if guard(*text) != "" {
			*text = ""
		}
	}
	return theirProfile(p)
}

// frameOf is the part of an exchange about room.
func frameOf(s assistantwire.RoomSync, room string) *assistantwire.RoomFrame {
	i := slices.IndexFunc(s.Rooms, func(f assistantwire.RoomFrame) bool { return f.ID == room })
	if i < 0 {
		return nil
	}
	return &s.Rooms[i]
}
