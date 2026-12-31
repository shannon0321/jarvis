// Package inboxview is the owner's small view of the Inbox: the items external channels ingested
// (POST /api/v1/inbox/messages), one item opened, and an item marked handled, archived or open again. The main
// conversation works the same items as the owner's secretary through inbox_list, inbox_get and inbox_mark. The Inbox
// core holds the items (Book), and this view keeps only how each item was dealt with (its triage record: who handled
// it, a short note, and the delegated task or to-do it led to). No model is called and no channel is named here.
package inboxview

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// Book is the Inbox core's side: the items as stored (JSON of the Inbox's item), one item, and filing one.
type Book interface {
	// InboxItemsJSON are the open items and the recently done ones.
	InboxItemsJSON(ctx context.Context) ([]json.RawMessage, error)
	// InboxItemJSON is one item; ok is false when there is none.
	InboxItemJSON(ctx context.Context, id string) (json.RawMessage, bool)
	// SetInboxItemDone files (done) or reopens one item.
	SetInboxItemDone(ctx context.Context, id string, done bool) error
}

// Store keeps the triage records (satisfied by *managerstore.Store).
type Store interface {
	InboxTriages(ctx context.Context, ids []string) (map[string]managerstore.InboxTriage, error)
	PutInboxTriage(ctx context.Context, t managerstore.InboxTriage) error
}

// Flow is what handled the items (assistant/inboxconsumers).
type Flow interface {
	// Deliveries are what handled the version each item holds (item id to version), newest change first.
	Deliveries(ctx context.Context, versions map[string]string) (map[string][]assistantwire.InboxDeliverySummary, error)
	// Summary is the flow in a line; nil while no rule runs or is paused.
	Summary(ctx context.Context) (*assistantwire.InboxFlowSummary, error)
}

// Dependencies are the view's collaborators.
type Dependencies struct {
	Book  Book
	Event func(context.Context, string, string) (assistantwire.InboxEvent, bool, error)
	// Handle files only the exact version delivered to a specialist.
	Handle func(context.Context, string, string) error
	// Store: nil keeps no triage records (every filed item is archived).
	Store func() Store
	// Flow: nil shows no deliveries.
	Flow Flow
	Now  func() time.Time
}

// Domain is the owner's Inbox view.
type Domain struct {
	d     Dependencies
	agent string
}

// ForAgent scopes a worker to the versions addressed to its session. An ordinary
// Inbox view has no such restriction.
func (d Domain) ForAgent(ref string) *Domain { d.agent = ref; return &d }

// New makes the view.
func New(d Dependencies) *Domain { return &Domain{d: d} }

// The states of an item, and the states a listing asks for: open (to deal with), handled (dealt with: answered,
// delegated or settled), archived (filed without being handled), done (handled and archived: the filed items, as
// listings before triage asked) and all.
const (
	StateOpen     = "open"
	StateHandled  = "handled"
	StateArchived = "archived"
	StateDone     = "done"
	StateAll      = "all"
)

// The roles a channel message may be addressed to (addressed_to, set by the ingesting gateway): the owner, the
// assistant (the owner's agent identity in the channel), both, or neither when the item is only a copy ("cc").
var addressees = []string{"owner", "assistant", "both", "cc"}

const (
	defaultLimit = 50
	maxLimit     = 200
)

// Item is one item as the view lists it.
type Item struct {
	ID           string     `json:"id"`
	Source       string     `json:"source"`
	AdapterID    string     `json:"adapter_id,omitempty"`
	ChannelKind  string     `json:"channel_kind,omitempty"`
	Conversation string     `json:"conversation,omitempty"`
	Sender       string     `json:"sender,omitempty"`
	Title        string     `json:"title"`
	Preview      string     `json:"preview"`
	DeepLink     string     `json:"deep_link,omitempty"`
	TrustLevel   string     `json:"trust_level,omitempty"`
	TodoID       string     `json:"todo_id,omitempty"`
	DoneAt       *time.Time `json:"done_at,omitempty"`
	StartedAt    time.Time  `json:"started_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	// State is open, handled or archived; the rest is its triage record.
	State           string     `json:"state"`
	AddressedTo     string     `json:"addressed_to,omitempty"`
	TriageNote      string     `json:"triage_note,omitempty"`
	HandledBy       string     `json:"handled_by,omitempty"`
	HandledAt       *time.Time `json:"handled_at,omitempty"`
	LinkedA2ATaskID string     `json:"linked_a2a_task_id,omitempty"`
	LinkedTodoID    string     `json:"linked_todo_id,omitempty"`
	// More says the item holds more than its preview shows.
	More bool `json:"more,omitempty"`
	// Deliveries are what handled the version the item holds now, newest change first.
	Deliveries []assistantwire.InboxDeliverySummary `json:"deliveries,omitempty"`
	version    string
	last       string
}

// Detail is one item opened: its whole text and the channel it came from.
type Detail struct {
	folded bool
	Item
	Content string          `json:"content"`
	Channel json.RawMessage `json:"channel,omitempty"`
}

// Page is one listing: the items, newest change first, the cursor of the next page ("" for the last), and how many
// items each state holds under the listing's source and addressee.
type Page struct {
	Items      []Item         `json:"items"`
	NextBefore string         `json:"next_before,omitempty"`
	Counts     map[string]int `json:"counts"`
	// FlowSummary is the consumers in a line, while a rule runs or is paused.
	FlowSummary *assistantwire.InboxFlowSummary `json:"flow_summary,omitempty"`
}

// Query is what a listing asks for.
type Query struct {
	State       string
	Source      string
	AddressedTo string
	Limit       int
	Before      string
}

// stored is the part of the Inbox's stored item the view reads.
type stored struct {
	ID          string     `json:"id"`
	Source      string     `json:"source"`
	AccountName string     `json:"account_name"`
	Title       string     `json:"title"`
	Sender      string     `json:"sender"`
	Preview     string     `json:"preview"`
	Body        string     `json:"body"`
	Context     string     `json:"context"`
	DoneAt      *time.Time `json:"done_at"`
	StartedAt   time.Time  `json:"started_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	TodoID      string     `json:"todo_id"`
	// A listed item carries its version and no last; one item as stored carries last.
	Version    string `json:"version"`
	Last       string `json:"last"`
	MergedInto string `json:"merged_into"`
	Connector  *struct {
		URL string `json:"url"`
	} `json:"connector"`
	Meta json.RawMessage `json:"meta"`
}

// channel is the part of an item's meta.channel (written by the ingest) the view reads.
type channel struct {
	AdapterID    string `json:"adapter_id"`
	ChannelKind  string `json:"channel_kind"`
	TrustLevel   string `json:"trust_level"`
	AddressedTo  string `json:"addressed_to"`
	Conversation *struct {
		Name string `json:"name"`
		ID   string `json:"id"`
		URL  string `json:"url"`
	} `json:"conversation"`
}

// httpSource is the source the Inbox stores an ingested item under; its account name is the ingest's own source.
const httpSource = "http"

func decode(raw json.RawMessage) (Detail, bool) {
	var s stored
	if json.Unmarshal(raw, &s) != nil || s.ID == "" || s.MergedInto != "" {
		return Detail{}, false
	}
	content := cmp.Or(strings.TrimSpace(s.Body), humanInboxContent(s.Context), s.Preview)
	d := Detail{Item: Item{ID: s.ID, Source: s.Source, Sender: s.Sender, Title: s.Title, Preview: s.Preview,
		TodoID: s.TodoID, DoneAt: s.DoneAt, StartedAt: s.StartedAt, UpdatedAt: s.UpdatedAt, More: more(s),
		last: s.Last, version: cmp.Or(s.Version, assistantwire.InboxItemVersion(s.ID, s.Last))}, Content: content}
	if s.Source == httpSource && s.AccountName != "" {
		d.Source = s.AccountName
	}
	if s.Connector != nil {
		d.DeepLink = s.Connector.URL
	}
	var meta struct {
		Channel json.RawMessage `json:"channel"`
	}
	if len(s.Meta) > 0 && json.Unmarshal(s.Meta, &meta) == nil && len(meta.Channel) > 0 {
		var c channel
		if json.Unmarshal(meta.Channel, &c) == nil && c.AdapterID != "" {
			d.Channel = meta.Channel
			d.AdapterID, d.ChannelKind, d.TrustLevel = c.AdapterID, c.ChannelKind, c.TrustLevel
			if slices.Contains(addressees, c.AddressedTo) {
				d.AddressedTo = c.AddressedTo
			}
			if c.Conversation != nil {
				d.Conversation = cmp.Or(c.Conversation.Name, c.Conversation.ID)
				d.DeepLink = cmp.Or(d.DeepLink, c.Conversation.URL)
			}
		}
	}
	return d, true
}

// humanInboxContent strips the Agent-facing wrapper written by inboxingest.buildContext
// ("Source: ...\nExternal ID: ...\nSender: ...\nTimestamp: ...\n[Title: ...\n]\n<body>[\n\nMetadata: ...]")
// so opened messages in the web Inbox show the message's own words while Agents keep the full Context.
func humanInboxContent(raw string) string {
	text := strings.TrimSpace(raw)
	if !strings.HasPrefix(text, "Source: ") {
		return text
	}
	head, body, ok := strings.Cut(text, "\n\n")
	if !ok {
		return text
	}
	if !strings.Contains(head, "\nExternal ID: ") || !strings.Contains(head, "\nSender: ") || !strings.Contains(head, "\nTimestamp: ") {
		return text
	}
	if idx := strings.LastIndex(body, "\n\nMetadata: "); idx >= 0 {
		body = body[:idx]
	}
	return strings.TrimSpace(body)
}

// more says whether an item holds more than its preview: the ingest cuts a long push's preview with "…", and a
// connector's item may hold the conversation before its latest message.
func more(s stored) bool {
	if s.Source == httpSource {
		return strings.HasSuffix(s.Preview, "…")
	}
	content := cmp.Or(strings.TrimSpace(s.Body), humanInboxContent(s.Context))
	return content != "" && strings.Join(strings.Fields(content), " ") != strings.Join(strings.Fields(s.Preview), " ")
}

func (i Item) matches(q Query) bool {
	switch q.State {
	case StateOpen, StateHandled, StateArchived:
		if i.State != q.State {
			return false
		}
	case StateDone:
		if i.State == StateOpen {
			return false
		}
	}
	return (q.Source == "" || i.Source == q.Source) && (q.AddressedTo == "" || i.AddressedTo == q.AddressedTo ||
		q.AddressedTo != "cc" && i.AddressedTo == "both")
}

// cursor names a place in the listing's order (updated_at descending, id ascending).
func cursor(i Item) string {
	return base64.RawURLEncoding.EncodeToString([]byte(i.UpdatedAt.UTC().Format(time.RFC3339Nano) + "|" + i.ID))
}

func parseCursor(s string) (time.Time, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return time.Time{}, "", err
	}
	at, id, ok := strings.Cut(string(raw), "|")
	if !ok {
		return time.Time{}, "", errors.New("cursor has no id")
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	return t, id, err
}

// before says whether i comes after the cursor's place in the listing's order.
func after(i Item, at time.Time, id string) bool {
	if c := i.UpdatedAt.Compare(at); c != 0 {
		return c < 0
	}
	return i.ID > id
}

// List lists the items q asks for, newest change first.
func (d *Domain) List(ctx context.Context, q Query) (Page, error) {
	raws, err := d.d.Book.InboxItemsJSON(ctx)
	if err != nil {
		return Page{}, err
	}
	var at time.Time
	var atID string
	if q.Before != "" {
		if at, atID, err = parseCursor(q.Before); err != nil {
			return Page{}, errBadCursor
		}
	}
	all := make([]Item, 0, len(raws))
	for _, raw := range raws {
		if v, ok := decode(raw); ok {
			all = append(all, v.Item)
		}
	}
	if err := d.triage(ctx, all); err != nil {
		return Page{}, err
	}
	counts := map[string]int{StateOpen: 0, StateHandled: 0, StateArchived: 0, StateAll: 0}
	items := make([]Item, 0, len(all))
	for _, v := range all {
		if v.matches(Query{Source: q.Source, AddressedTo: q.AddressedTo}) {
			counts[v.State]++
			counts[StateAll]++
		}
		if v.matches(q) && (q.Before == "" || after(v, at, atID)) {
			items = append(items, v)
		}
	}
	slices.SortFunc(items, func(a, b Item) int {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	page := Page{Items: items, Counts: counts}
	if len(items) > q.Limit {
		page.Items = items[:q.Limit]
		page.NextBefore = cursor(page.Items[q.Limit-1])
	}
	if d.d.Flow != nil {
		if err := d.deliveries(ctx, page.Items); err != nil {
			return Page{}, err
		}
		if page.FlowSummary, err = d.d.Flow.Summary(ctx); err != nil {
			return Page{}, err
		}
	}
	return page, nil
}

// deliveries fills each item's deliveries of the version it holds.
func (d *Domain) deliveries(ctx context.Context, items []Item) error {
	if d.d.Flow == nil || len(items) == 0 {
		return nil
	}
	versions := make(map[string]string, len(items))
	for _, it := range items {
		versions[it.ID] = it.version
	}
	of, err := d.d.Flow.Deliveries(ctx, versions)
	if err != nil {
		return err
	}
	for i := range items {
		items[i].Deliveries = of[items[i].ID]
	}
	return nil
}

// Get opens one item.
func (d *Domain) Get(ctx context.Context, id string) (Detail, bool) {
	var version string
	if d.agent != "" {
		version, id, _ = strings.Cut(id, ":")
	}
	raw, ok := d.d.Book.InboxItemJSON(ctx, id)
	if !ok {
		return Detail{}, false
	}
	v, ok := decode(raw)
	if !ok {
		return Detail{}, false
	}
	if d.agent != "" && v.version != version {
		// A folded update can leave a first alert owed to an observer. Its
		// snapshot is readable, but cannot settle the newer stored item.
		ev, found, err := d.d.Event(ctx, id, version)
		if err != nil || !found || ev.ItemID != id || ev.Version != version {
			return Detail{}, false
		}
		v = Detail{Item: Item{ID: id, Source: ev.Source, Sender: ev.Sender, Title: ev.Title, DeepLink: ev.URL, UpdatedAt: ev.ArrivedAt, version: version}, Content: ev.Text, folded: true}
	}
	one := []Item{v.Item}
	if !v.folded && d.triage(ctx, one) != nil {
		return Detail{}, false
	}
	if err := d.deliveries(ctx, one); err != nil {
		return Detail{}, false
	}
	v.Item = one[0]
	if d.agent != "" {
		v.Deliveries = slices.DeleteFunc(v.Deliveries, func(row assistantwire.InboxDeliverySummary) bool {
			return !row.AddressedTo(d.agent)
		})
		if len(v.Deliveries) == 0 {
			return Detail{}, false
		}
	}
	return v, true
}

// SetDone files (archives) or reopens one item, as the view's first state route does; an item already handled
// stays handled when it is filed.
func (d *Domain) SetDone(ctx context.Context, id string, done bool) (Detail, error) {
	v, ok := d.Get(ctx, id)
	if !ok {
		return Detail{}, errNoItem
	}
	state := StateOpen
	if done {
		state = StateArchived
		if v.State == StateHandled {
			state = StateHandled
		}
	}
	return d.Mark(ctx, id, Mark{State: state}, "owner")
}
