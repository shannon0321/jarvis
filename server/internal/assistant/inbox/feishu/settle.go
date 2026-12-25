package feishu

import (
	"context"
	"encoding/json"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

type Book interface {
	OpenSettlement() Settlement
	GroupHistory(context.Context, string, connector.GroupToolCall) (string, error)
}

type Source struct {
	book Book
	now  func() time.Time
	logf func(string, ...any)

	pass     sync.Mutex
	asked    map[string]time.Time
	lastPass time.Time
}

func New(book Book, now func() time.Time, logf func(string, ...any)) *Source {
	return &Source{book: book, now: now, logf: logf, asked: make(map[string]time.Time)}
}

// Event describes a grouped inbox event at the version that will be checked.
type Event struct {
	Source, Thread, Anchor, Last, Start, SettledOf string
	Group                                          bool
	Context                                        string
	OtherEvents                                    []string
}

// Reply identifies the owner's reply and the newest position in the evidence.
type Reply struct {
	Position, Through string
}

// OwnerReply reads one bounded window around the anchor. Prior settlement,
// recalled messages, and activity belonging to another event cannot settle it.
func (s *Source) OwnerReply(ctx context.Context, event Event) (Reply, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	args, _ := json.Marshal(struct {
		Message string `json:"message"`
		N       int    `json:"n"`
	}{event.Anchor, 5})
	raw, err := s.book.GroupHistory(ctx, event.Source, connector.GroupToolCall{
		Thread: event.Thread, Name: connector.GroupMessagesAround, Args: args,
	})
	if err != nil {
		return Reply{}, err
	}
	return settleVerdict(event, settleMessages(raw)), nil
}

// RequestAccount chooses the explicit account for an inbox reply. Older rows
// without an account came from the primary account.
func RequestAccount(account, active int) int {
	if account = max(account, 1); account != max(active, 1) {
		return account
	}
	return 0
}

// settleMsg is one message the connector's group tool answers (the Lark plugin's: newest last).
type settleMsg struct {
	ID      string `json:"id"`
	Pos     string `json:"pos"`
	At      string `json:"at"`
	Sender  string `json:"sender"`
	Text    string `json:"text"`
	ReplyTo string `json:"reply_to"`
	Thread  string `json:"thread"`
	Mine    bool   `json:"mine"`
}

// settleMessages reads the messages of a group tool's answer, as many as are whole: the hub cuts an answer past 8 KB.
func settleMessages(result string) []settleMsg {
	dec := json.NewDecoder(strings.NewReader(result))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	var out []settleMsg
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return out
		}
		if key != "messages" {
			var skip json.RawMessage
			if dec.Decode(&skip) != nil {
				return out
			}
			continue
		}
		if t, err := dec.Token(); err != nil || t != json.Delim('[') {
			return out
		}
		for dec.More() {
			var m settleMsg
			if dec.Decode(&m) != nil {
				return out
			}
			out = append(out, m)
		}
		return out
	}
	return out
}

// PositionAfter: position a comes after b, both a conversation's message positions (decimal numbers); false when
// either is not one, so an unknown order never proves anything.
func PositionAfter(a, b string) bool {
	x, ok1 := new(big.Int).SetString(a, 10)
	y, ok2 := new(big.Int).SetString(b, 10)
	return ok1 && ok2 && x.Cmp(y) > 0
}

// contextIDs are the message ids an event's context names, as the Lark plugin writes its lines ("… (id=<id>, 回复 …)").
var contextIDs = lazyre.New(`\(id=([^,()\s]+)`)

// settleFloor is the position after which messages are evidence: the event's newest, or what it was filed on once
// (reopened by hand since, so only newer messages count).
func settleFloor(snap Event) string {
	if PositionAfter(snap.SettledOf, snap.Last) {
		return snap.SettledOf
	}
	return snap.Last
}

// recalledText is how the Lark plugin writes a recalled message: it says nothing.
// i18n-ignore: the connector's own words, matched without displaying them
const recalledText = "(撤回了一条消息)"

func settleVerdict(snap Event, msgs []settleMsg) (reply Reply) {
	ours := map[string]bool{snap.Anchor: true} // the event's messages: its context names them, else the window's own
	for _, m := range contextIDs.FindAllStringSubmatch(snap.Context, -1) {
		ours[m[1]] = true
	}
	named := len(ours) > 1
	floor := settleFloor(snap)
	var later []settleMsg
	for _, m := range msgs {
		switch {
		case PositionAfter(m.Pos, floor):
			if !m.Mine || m.Text != recalledText {
				later = append(later, m)
			}
		case PositionAfter(m.Pos, snap.Last):
		case !named && !m.Mine && (snap.Start == "" || !PositionAfter(snap.Start, m.Pos)):
			ours[m.ID] = true
		}
	}
	if len(later) == 0 {
		return Reply{}
	}
	reply.Through = later[len(later)-1].Pos
	for _, m := range later {
		if !m.Mine {
			continue
		}
		targeted := ours[m.ReplyTo] || m.Thread != "" && ours[m.Thread]
		between := slices.ContainsFunc(snap.OtherEvents, func(o string) bool { return PositionAfter(o, snap.Last) && PositionAfter(m.Pos, o) })
		if targeted || !snap.Group && !between {
			reply.Position = m.Pos
		}
	}
	return reply
}
