package inboxview

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

type fakeTriage struct {
	mu   sync.Mutex
	rows map[string]managerstore.InboxTriage
}

func (f *fakeTriage) InboxTriages(_ context.Context, ids []string) (map[string]managerstore.InboxTriage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]managerstore.InboxTriage{}
	for _, id := range ids {
		if r, ok := f.rows[id]; ok {
			out[id] = r
		}
	}
	return out, nil
}

func (f *fakeTriage) PutInboxTriage(_ context.Context, t managerstore.InboxTriage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[t.ItemID] = t
	return nil
}

type fakeBook struct {
	mu    sync.Mutex
	items map[string]map[string]any
	fail  error
}

func (b *fakeBook) InboxItemsJSON(context.Context) ([]json.RawMessage, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fail != nil {
		return nil, b.fail
	}
	var out []json.RawMessage
	for _, it := range b.items {
		raw, _ := json.Marshal(it)
		out = append(out, raw)
	}
	return out, nil
}

func (b *fakeBook) InboxItemJSON(_ context.Context, id string) (json.RawMessage, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	it, ok := b.items[id]
	if !ok {
		return nil, false
	}
	raw, _ := json.Marshal(it)
	return raw, true
}

func (b *fakeBook) SetInboxItemDone(_ context.Context, id string, done bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if done {
		b.items[id]["done_at"] = "2026-12-10T05:00:00Z"
	} else {
		delete(b.items[id], "done_at")
	}
	return nil
}

func item(id, source string, updated time.Time, channel map[string]any) map[string]any {
	it := map[string]any{"id": id, "source": "http", "account_name": source, "title": "Title " + id, "sender": "Alice",
		"preview": "short " + id, "context": "the whole text of " + id, "started_at": updated, "updated_at": updated,
		"connector": map[string]any{"thread": source + ":" + id, "url": "https://example.com/m/" + id}}
	if channel != nil {
		it["meta"] = map[string]any{"channel": channel}
	}
	return it
}

func newView(t *testing.T) (*Domain, *fakeBook, *http.ServeMux) {
	t.Helper()
	at := time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC)
	book := &fakeBook{items: map[string]map[string]any{
		"http:a": item("http:a", "chat-bridge", at, map[string]any{"adapter_id": "chat-bridge", "channel_kind": "im_group",
			"trust_level": "external_untrusted", "conversation": map[string]any{"id": "g1", "name": "Release group"}}),
		"http:b": item("http:b", "ci-alerts", at.Add(time.Minute), nil),
		"http:c": item("http:c", "chat-bridge", at.Add(2*time.Minute), map[string]any{"adapter_id": "chat-bridge"}),
		"http:m": func() map[string]any {
			it := item("http:m", "ci-alerts", at, nil)
			it["merged_into"] = "http:b"
			return it
		}(),
	}}
	triage := &fakeTriage{rows: map[string]managerstore.InboxTriage{}}
	d := New(Dependencies{Book: book, Store: func() Store { return triage },
		Now: func() time.Time { return at.Add(time.Hour) }})
	mux := http.NewServeMux()
	d.RegisterRoutes(func(p string, h http.HandlerFunc) { mux.HandleFunc(p, h) })
	return d, book, mux
}

func do(mux *http.ServeMux, method, path, role, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if role != "" {
		req.Header.Set("X-Persona-Role", role)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestTheListIsNewestFirstFilteredAndPaged(t *testing.T) {
	t.Parallel()
	_, book, mux := newView(t)
	var page Page
	rec := do(mux, "GET", "/api/v1/inbox/items?limit=2", "", "")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &page) != nil {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if len(page.Items) != 2 || page.Items[0].ID != "http:c" || page.Items[1].ID != "http:b" || page.NextBefore == "" {
		t.Fatalf("first page: %+v", page)
	}
	rec = do(mux, "GET", "/api/v1/inbox/items?limit=2&before="+page.NextBefore, "", "")
	var next Page
	_ = json.Unmarshal(rec.Body.Bytes(), &next)
	if len(next.Items) != 1 || next.Items[0].ID != "http:a" || next.NextBefore != "" {
		t.Fatalf("second page: %+v", next)
	}
	a := next.Items[0]
	if a.Source != "chat-bridge" || a.AdapterID != "chat-bridge" || a.Conversation != "Release group" ||
		a.ChannelKind != "im_group" || a.DeepLink != "https://example.com/m/http:a" {
		t.Fatalf("the channel item: %+v", a)
	}
	_ = book.SetInboxItemDone(context.Background(), "http:b", true)
	var done, open Page
	_ = json.Unmarshal(do(mux, "GET", "/api/v1/inbox/items?state=done", "", "").Body.Bytes(), &done)
	_ = json.Unmarshal(do(mux, "GET", "/api/v1/inbox/items?source=chat-bridge", "", "").Body.Bytes(), &open)
	if len(done.Items) != 1 || done.Items[0].ID != "http:b" || len(open.Items) != 2 {
		t.Fatalf("done=%+v chat-bridge=%+v", done, open)
	}
	for _, q := range []string{"state=filed", "addressed_to=everyone", "limit=0", "limit=201", "before=notacursor"} {
		if rec := do(mux, "GET", "/api/v1/inbox/items?"+q, "", ""); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, rec.Code)
		}
	}
}

func TestAnItemOpensAndIsFiledAndReopened(t *testing.T) {
	t.Parallel()
	_, _, mux := newView(t)
	var d Detail
	rec := do(mux, "GET", "/api/v1/inbox/items/http:a", "", "")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &d) != nil || d.Content != "the whole text of http:a" || len(d.Channel) == 0 {
		t.Fatalf("open: %d %s", rec.Code, rec.Body)
	}
	if rec := do(mux, "GET", "/api/v1/inbox/items/http:m", "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("a merged row opened: %d", rec.Code)
	}
	rec = do(mux, "POST", "/api/v1/inbox/items/http:a/state", "", `{"done":true}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"done_at"`) {
		t.Fatalf("file: %d %s", rec.Code, rec.Body)
	}
	rec = do(mux, "POST", "/api/v1/inbox/items/http:a/state", "", `{"done":false}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"done_at"`) {
		t.Fatalf("reopen: %d %s", rec.Code, rec.Body)
	}
	if rec := do(mux, "POST", "/api/v1/inbox/items/http:zz/state", "", `{"done":true}`); rec.Code != http.StatusNotFound {
		t.Fatalf("an unknown item: %d", rec.Code)
	}
	if rec := do(mux, "POST", "/api/v1/inbox/items/http:a/state", "", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("no done: %d", rec.Code)
	}
}

func TestOnlyTheOwnerUsesTheView(t *testing.T) {
	t.Parallel()
	_, book, mux := newView(t)
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/v1/inbox/items", ""}, {"GET", "/api/v1/inbox/items/http:a", ""},
		{"POST", "/api/v1/inbox/items/http:a/state", `{"done":true}`},
	} {
		if rec := do(mux, c.method, c.path, "scoped", c.body); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s as scoped: %d", c.method, c.path, rec.Code)
		}
	}
	book.mu.Lock()
	book.fail = errors.New("store down")
	book.mu.Unlock()
	if rec := do(mux, "GET", "/api/v1/inbox/items", "full", ""); rec.Code != http.StatusServiceUnavailable ||
		!strings.Contains(rec.Body.String(), "inbox_unavailable") {
		t.Fatalf("an unavailable inbox: %d %s", rec.Code, rec.Body)
	}
}

// fakeFlow has one delivery for each item it is asked about at the version the test names, and a flow line.
type fakeFlow struct {
	asked   []map[string]string
	summary *assistantwire.InboxFlowSummary
}

func (f *fakeFlow) Deliveries(_ context.Context, versions map[string]string) (map[string][]assistantwire.InboxDeliverySummary, error) {
	f.asked = append(f.asked, versions)
	out := map[string][]assistantwire.InboxDeliverySummary{}
	if v, ok := versions["http:a"]; ok {
		out["http:a"] = []assistantwire.InboxDeliverySummary{{RuleID: assistantwire.InboxRuleOwnerSend, ItemID: "http:a", Version: v, State: "delivered"}}
	}
	return out, nil
}

func (f *fakeFlow) Summary(context.Context) (*assistantwire.InboxFlowSummary, error) {
	return f.summary, nil
}

// A listed or opened item carries what handled the version it holds now; only the page's items are asked about, and the
// listing carries the flow line while there is one.
func TestTheViewShowsDeliveriesOfTheCurrentVersion(t *testing.T) {
	t.Parallel()
	d, book, mux := newView(t)
	flow := &fakeFlow{summary: &assistantwire.InboxFlowSummary{PausedRules: 2, Attention: 1}}
	d.d.Flow = flow
	book.items["http:a"]["version"] = assistantwire.InboxItemVersion("http:a", "l1") // as listed
	var page Page
	rec := do(mux, "GET", "/api/v1/inbox/items?limit=2&source=chat-bridge", "", "")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &page) != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if len(page.Items) != 2 || page.FlowSummary == nil || *page.FlowSummary != *flow.summary {
		t.Fatalf("%+v", page)
	}
	want := map[string]string{"http:a": assistantwire.InboxItemVersion("http:a", "l1"), "http:c": assistantwire.InboxItemVersion("http:c", "")}
	if len(flow.asked) != 1 || !reflect.DeepEqual(flow.asked[0], want) {
		t.Fatalf("asked %v", flow.asked)
	}
	a := page.Items[1]
	if a.ID != "http:a" || len(a.Deliveries) != 1 || a.Deliveries[0].Version != want["http:a"] || page.Items[0].Deliveries != nil {
		t.Fatalf("%+v", page.Items)
	}
	var one Detail
	_ = json.Unmarshal(do(mux, "GET", "/api/v1/inbox/items/http:a", "", "").Body.Bytes(), &one)
	if len(one.Deliveries) != 1 {
		t.Fatalf("opened: %+v", one)
	}
}

// More says an item holds more than its preview: a push cut there, or a connector's conversation behind its latest line.
func TestMoreSaysWhenThePreviewIsNotEverything(t *testing.T) {
	t.Parallel()
	push := stored{Source: "http", Preview: "OK", Context: "Source: x\n\nOK"}
	cut := stored{Source: "http", Preview: "a long line…", Context: "Source: x\n\na long line and more"}
	latest := stored{Source: "github", Preview: "LGTM", Context: "alice: please look\nbob: LGTM"}
	same := stored{Source: "github", Preview: "LGTM", Context: "LGTM\n"}
	for _, c := range []struct {
		s    stored
		want bool
	}{{push, false}, {cut, true}, {latest, true}, {same, false}, {stored{Source: "github", Preview: "p"}, false}} {
		if more(c.s) != c.want {
			t.Errorf("%+v: %v", c.s, !c.want)
		}
	}
}

func TestOpenedInboxItemShowsHumanBodyWithoutAgentWrapper(t *testing.T) {
	t.Parallel()
	_, book, mux := newView(t)
	// New ingested item stores raw Body alongside Agent-oriented Context.
	book.items["http:a"]["body"] = "Please approve the deploy."
	book.items["http:a"]["context"] = "Source: chat-bridge\nExternal ID: ext-1\nSender: Alice\nTimestamp: 2026-12-10T04:00:00Z\nTitle: Deploy\n\nPlease approve the deploy.\n\nMetadata: {\"channel\":{\"adapter_id\":\"chat-bridge\"}}"
	// Legacy stored item only has buildContext-formatted Context without Body.
	book.items["http:b"]["context"] = "Source: ci-alerts\nExternal ID: ci-2\nSender: Bot\nTimestamp: 2026-12-10T04:01:00Z\nTitle: Build failed\n\nStep 3 exited with status 1.\n\nMetadata: {\"run\":99}"

	var a, b Detail
	if rec := do(mux, "GET", "/api/v1/inbox/items/http:a", "", ""); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &a) != nil || a.Content != "Please approve the deploy." {
		t.Fatalf("new item content = %q (%d)", a.Content, rec.Code)
	}
	if rec := do(mux, "GET", "/api/v1/inbox/items/http:b", "", ""); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &b) != nil || b.Content != "Step 3 exited with status 1." {
		t.Fatalf("legacy item content = %q (%d)", b.Content, rec.Code)
	}
}
