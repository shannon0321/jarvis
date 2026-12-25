package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
)

func TestInboxStoredLinksSurviveUpgrade(t *testing.T) {
	const oldRow = `{"id":"mail:1","agent":{"todo_id":"todo_1","sent_of":"last_1","state":"running"}}`
	var it InboxItem
	if err := decodeInboxRow([]byte(oldRow), &it); err != nil || it.TodoID != "todo_1" || it.SentOf != "last_1" {
		t.Fatalf("old Inbox row lost its links: %+v, %v", it, err)
	}
	raw, err := json.Marshal(&it)
	if err != nil || strings.Contains(string(raw), `"agent"`) {
		t.Fatalf("rewritten row contains retired fields: %s, %v", raw, err)
	}
	it = InboxItem{}
	if err := decodeInboxRow(raw, &it); err != nil || it.TodoID != "todo_1" || it.SentOf != "last_1" {
		t.Fatalf("rewritten row lost its links: %+v, %v", it, err)
	}
}

func newInbox() *inboxBook {
	b := &inboxBook{}
	b.init()
	return b
}

func TestInboxRuleTier(t *testing.T) {
	cases := []struct {
		it   InboxItem
		want string
	}{
		{InboxItem{Kind: KindDM}, TierAction},
		{InboxItem{Kind: KindMention}, TierAction},
		{InboxItem{Kind: KindMention, Lark: &InboxLark{AtAll: true}}, TierFYI},                // only @all: an announcement
		{InboxItem{Kind: KindMention, Lark: &InboxLark{AtAll: true, AtMe: true}}, TierAction}, // @me as well
		{InboxItem{Kind: KindGroup}, TierFYI},
		{InboxItem{Kind: KindBot}, TierNoise},
		{InboxItem{Kind: KindMail, Mail: &InboxMail{Direct: true}}, TierFYI},
		{InboxItem{Kind: KindMail, Mail: &InboxMail{}}, TierNoise},
	}
	b := newInbox()
	for i, c := range cases {
		if got := b.ruleTier(&c.it); got != c.want {
			t.Errorf("%d: %q, want %q", i, got, c.want)
		}
	}
}

// The inbox is kept across a restart of the manager: what it stored comes back, and the mutes with it; a database
// that does not answer leaves it to be read again (not an empty inbox for good), and until then the inbox takes and
// writes nothing: a round is refused (the hub hands it again), the mutes are neither listed nor set, and what is
// stored is not overwritten.
func TestInboxKeptAcrossRestarts(t *testing.T) {
	h := newInboxHub(t)
	ctx := context.Background()
	h.Ready(ctx)
	it := &InboxItem{ID: "example:1", Source: "example", Kind: "review_requested", Title: "示例", Last: "a", UpdatedAt: time.Now(),
		Connector: &InboxConnector{Thread: "t1"}}
	h.mu.Lock()
	h.items[it.ID] = it
	h.mu.Unlock()
	h.saveInbox(ctx, []*InboxItem{it})
	if _, _, err := h.addMute(ctx, InboxMute{Source: "example", Tag: "repo", Value: "x", Name: "x"}); err != nil {
		t.Fatal(err)
	}

	h.st.fail = errMuteStoreDown
	again := newTestInbox(testOptions{Hub: h.in, Store: func() Store { return h.st }, Logf: testLogf(t)})
	h.in.svc = again
	if n := len(again.List(true)); n != 0 {
		t.Fatalf("%d items before it was read", n)
	}
	if err := again.Ready(ctx); !errors.Is(err, ErrUnavailable) || again.loaded.Load() {
		t.Fatalf("a failed read counts as read: %v", err)
	}
	stored := string(h.st.rows["example:1"])
	round := assistantwire.InboxRound{Round: roundPoll, Sources: []assistantwire.InboxSource{{ID: "example", Name: "Example",
		Things: []connector.InboxThing{thing("b", time.Now())}}}}
	if err := again.Collect(ctx, round); !errors.Is(err, ErrUnavailable) || len(again.List(true)) != 0 {
		t.Fatalf("a round taken before the inbox was read: %v", err)
	}
	if _, err := again.InboxRepoMutes(ctx, assistantwire.InboxRepoMutes{Source: "github", Set: true, Repos: []string{}}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("the mutes set before they were read: %v", err)
	}
	again.saveInbox(ctx, []*InboxItem{{ID: "example:1", Title: "覆盖"}})
	if string(h.st.rows["example:1"]) != stored {
		t.Fatal("what is stored was overwritten before it was read")
	}
	h.st.fail = nil
	again.Ready(ctx)
	if list := again.List(true); len(list) != 1 || list[0].ID != "example:1" || len(again.listedMutes()) != 1 {
		t.Fatalf("after the restart: %+v, mutes %+v", list, again.listedMutes())
	}
}

var errMuteStoreDown = &storeDown{}

type storeDown struct{}

func (*storeDown) Error() string { return "the database is down" }

// A source's data deleted (inbox.forget): its items go, from memory and the database; the others stay. A source read
// with nothing (switched off for the inbox) keeps what it had.
func TestInboxForgetsASource(t *testing.T) {
	h := newInboxHub(t)
	ctx := context.Background()
	c := &inboxConnector{things: []connector.InboxThing{thing("a", time.Now())}}
	h.addConnector(c, false)
	other := &InboxItem{ID: "other:1", Source: "other", Kind: "mention", Title: "其他", Last: "x", UpdatedAt: time.Now(),
		Connector: &InboxConnector{Thread: "other:1"}}
	h.mu.Lock()
	h.items[other.ID] = other
	h.mu.Unlock()
	h.collectInbox(ctx, roundFull)
	h.saveInbox(ctx, []*InboxItem{other})
	if n := len(h.List(true)); n != 2 {
		t.Fatalf("%d items", n)
	}
	h.in.off["example"] = true
	h.collectInbox(ctx, roundPoll)
	if n := len(h.List(true)); n != 2 {
		t.Fatalf("a source read with nothing lost its items: %d left", n)
	}
	h.triaging.Lock()
	h.triaging.Unlock()
	before := len(h.in.changes())
	if n, err := h.InboxForget(ctx, "example"); err != nil || n != 1 {
		t.Fatalf("forget: %d %v", n, err)
	}
	if list := h.List(true); len(list) != 1 || list[0].Source != "other" || len(h.st.rows) != 1 || len(h.in.changes()) != before+1 {
		t.Fatalf("after forgetting: %+v, %d rows stored", list, len(h.st.rows))
	}
	if n, _ := h.InboxForget(ctx, "example"); n != 0 {
		t.Fatalf("forgot %d again", n)
	}
}

// A round older than one applied of the hub's run is dropped (it was held up on the way): it would put back what a
// newer round moved on; a new run of the hub counts afresh.
func TestInboxDropsAStaleRound(t *testing.T) {
	h := newInboxHub(t)
	ctx := context.Background()
	round := func(epoch string, seq uint64, last string) assistantwire.InboxRound {
		return assistantwire.InboxRound{Epoch: epoch, Seq: seq, Round: roundPoll, Names: map[string]string{"example": "Example"},
			Sources: []assistantwire.InboxSource{{ID: "example", Name: "Example", Things: []connector.InboxThing{thing(last, time.Now())}}}}
	}
	last := func() string {
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, it := range h.items {
			if it.Source == "example" {
				return it.Last
			}
		}
		return ""
	}
	for _, c := range []struct {
		epoch string
		seq   uint64
		last  string
		want  string
	}{{"e1", 2, "b", "b"}, {"e1", 1, "a", "b"}, {"e1", 2, "a", "b"}, {"e1", 3, "c", "c"}, {"e2", 1, "d", "d"}} {
		if err := h.Collect(ctx, round(c.epoch, c.seq, c.last)); err != nil {
			t.Fatal(err)
		}
		if got := last(); got != c.want {
			t.Fatalf("after round %s/%d: the item is at %q, want %q", c.epoch, c.seq, got, c.want)
		}
	}
}

// From the manager's start on, the plugins' connectors are known from the hub's settings (before a round lists them):
// their items get no fallback tier (only a model sorts them), and neither does an item of a source not known yet; a
// built-in connector a round read gets its fallback.
func TestInboxKnowsThePluginsFromTheStart(t *testing.T) {
	h := newInboxHub(t)
	ctx := context.Background()
	h.setConfig(func(c *assistantwire.InboxConfig) { c.Extensions = []string{"telegram"} })
	if err := h.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	b := h.Domain
	for _, source := range []string{"telegram", "later"} {
		if got := b.ruleTier(&InboxItem{Source: source, Connector: &InboxConnector{Thread: "t"}}); got != TierFYI {
			t.Fatalf("%s's item without a model: %q", source, got)
		}
	}
	h.addConnector(&inboxConnector{}, false)
	h.collectInbox(ctx, roundPoll)
	if got := b.ruleTier(&InboxItem{Source: "example", Connector: &InboxConnector{Thread: "t"}}); got != TierNoise {
		t.Fatalf("a built-in connector's item: %q", got)
	}
}

func actionItem(id string, at time.Time) *InboxItem {
	return &InboxItem{ID: id, Kind: KindDM, Tier: TierAction, Last: "12", TriagedAt: "12", Context: "张三：1013 合了吗？",
		UpdatedAt: at, Lark: &InboxLark{FeedID: "f1"}}
}

func TestInboxBookTextsFollowUserLanguage(t *testing.T) {
	d := newInboxHub(t).Domain
	lang := i18n.ZhHans
	d.lang = func() i18n.Lang { return lang }
	if got := d.byRules(); got != "按规则" {
		t.Fatalf("by rules = %q", got)
	}
	lang = i18n.En
	if got := d.mutedReason("dev"); got != "Muted: dev" {
		t.Fatalf("muted = %q", got)
	}
}
