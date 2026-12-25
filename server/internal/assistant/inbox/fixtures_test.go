package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"

	"github.com/shannon0321/jarvis/server/internal/ai"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// fakeInbox is the hub's side of the inbox.
type fakeInbox struct {
	mu        sync.Mutex
	svc       *Domain
	conns     []connector.Connector
	extension map[string]bool   // the plugins' connectors
	kinds     map[string]string // "<connector>/<kind>" → how a plugin describes it
	off       map[string]bool   // read with nothing: "Send to inbox" off, not signed in, waiting for the triage model
	failing   map[string]error  // Collect fails
	cfg       assistantwire.InboxConfig
	// model is every inbox purpose's model (nil: none set up), models by purpose over it: manager.json's "ai" and its
	// triage / judge / kb connections in the hello (models_resolve.go's baselines; drafts are kb's).
	model   *ai.Client
	models  map[string]*ai.Client
	changed []assistantwire.InboxChanged
	// sent are the send ids of the replies that went out (inbox.reply, inbox.reply_mail): the same one again is
	// answered already, as the hub does; inDoubt makes the next reply's answer cut off after it went out.
	sent      map[string]bool
	inDoubt   bool
	inboxHook func(context.Context)
}

func newFakeInbox() *fakeInbox {
	return &fakeInbox{extension: map[string]bool{}, kinds: map[string]string{}, off: map[string]bool{}, failing: map[string]error{},
		models: map[string]*ai.Client{}, sent: map[string]bool{}}
}

// sendOnce is the hub's send-once guard (hub/inbox.go sendInboxOnce): a send id that went out is already sent.
func (in *fakeInbox) sendOnce(sendID string, send func() error) (assistantwire.InboxSent, error) {
	in.mu.Lock()
	already, cut := sendID != "" && in.sent[sendID], in.inDoubt
	in.inDoubt = false
	in.mu.Unlock()
	if already {
		return assistantwire.InboxSent{Already: true}, nil
	}
	if err := send(); err != nil {
		return assistantwire.InboxSent{}, err
	}
	in.mu.Lock()
	in.sent[sendID] = sendID != ""
	in.mu.Unlock()
	if cut {
		return assistantwire.InboxSent{}, rpc.ErrDropped
	}
	return assistantwire.InboxSent{}, nil
}

// read is one round of the sources as the hub reads them.
func (in *fakeInbox) read(ctx context.Context, round string) assistantwire.InboxRound {
	in.mu.Lock()
	conns := slices.Clone(in.conns)
	in.mu.Unlock()
	r := assistantwire.InboxRound{Round: round, Sources: []assistantwire.InboxSource{}, Names: map[string]string{}}
	for _, c := range conns {
		r.Names[c.ID()] = c.Name()
	}
	if round == assistantwire.RoundChats {
		return r
	}
	for _, c := range conns {
		inb, ok := connector.As[connector.Inbox](c)
		if !ok {
			continue
		}
		in.mu.Lock()
		src := assistantwire.InboxSource{ID: c.ID(), Name: c.Name(), Extension: in.extension[c.ID()],
			Migrated: slices.Contains(connector.MigratableConnectors, c.ID()), Things: []connector.InboxThing{}}
		off, failing := in.off[c.ID()], in.failing[c.ID()]
		in.mu.Unlock()
		if off {
			src.Off = true
			r.Sources = append(r.Sources, src)
			continue
		}
		if failing != nil {
			continue
		}
		things, err := inb.Collect(ctx)
		if err != nil {
			continue
		}
		things = slices.Clone(things)
		for i := range things { // the hub's vetThings
			things[i].Rules = textfmt.Clip(strings.TrimSpace(things[i].Rules), 4000)
			if things[i].Tier != "" && !things[i].Tier.Known() {
				things[i].Tier = ""
			}
		}
		src.Things = things
		_, src.Group = connector.As[connector.Grouper](c)
		_, src.Meta = connector.As[connector.EventWriter](c)
		src.MetaDescription = strings.TrimSpace(c.Manifest().MetaDescription)
		_, src.Settles = connector.As[connector.InboxSettler](c)
		in.mu.Lock()
		for _, kind := range c.Manifest().Kinds {
			if d := in.kinds[c.ID()+"/"+kind]; d != "" {
				if src.Kinds == nil {
					src.Kinds = map[string]string{}
				}
				src.Kinds[kind] = d
			}
		}
		in.mu.Unlock()
		r.Sources = append(r.Sources, src)
	}
	return r
}

// collect is one round handed to the inbox.
func (in *fakeInbox) collect(ctx context.Context, round string) error {
	return in.svc.Collect(ctx, in.read(ctx, round))
}

func (in *fakeInbox) conn(id string) connector.Connector {
	in.mu.Lock()
	defer in.mu.Unlock()
	for _, c := range in.conns {
		if c.ID() == id {
			return c
		}
	}
	return nil
}

// changes are the inbox.changed the inbox told the hub, in order.
func (in *fakeInbox) changes() []assistantwire.InboxChanged {
	in.mu.Lock()
	defer in.mu.Unlock()
	return slices.Clone(in.changed)
}

// inboxPushes is how many {"type":"inbox"} the apps would have got (one per inbox.changed).
func (in *fakeInbox) pushes() int { return len(in.changes()) }

// inboxMemStore keeps the inbox's items besides the settings, and which items were written.
type inboxMemStore struct {
	testSettings
	imu  sync.Mutex
	rows map[string][]byte
	done map[string]*time.Time
	ids  map[string]int
	fail error // InboxItems fails
	down error // PutInboxItem fails (writeFails)
	feed []db.FeedRow
}

// The inbox's store keeps the assistant feed too (a hand-off's write-back card, inbox_handoff_card.go).
func newInboxMemStore() *inboxMemStore {
	return &inboxMemStore{rows: map[string][]byte{}, done: map[string]*time.Time{}, ids: map[string]int{}}
}

func (s *inboxMemStore) PutInboxItem(_ context.Context, id string, data []byte, _ time.Time, doneAt *time.Time) error {
	s.imu.Lock()
	defer s.imu.Unlock()
	if s.down != nil {
		return s.down
	}
	s.rows[id], s.done[id] = data, doneAt
	s.ids[id]++
	return nil
}

func (s *inboxMemStore) InboxItems(_ context.Context, doneSince time.Time, each func(raw []byte) error) error {
	s.imu.Lock()
	if s.fail != nil {
		s.imu.Unlock()
		return s.fail
	}
	var out [][]byte
	for id, raw := range s.rows {
		if d := s.done[id]; d == nil || d.After(doneSince) {
			out = append(out, raw)
		}
	}
	s.imu.Unlock()
	for _, raw := range out {
		if err := each(raw); err != nil {
			return err
		}
	}
	return nil
}

func (s *inboxMemStore) DeleteInboxSource(_ context.Context, source string, ids []string) ([]string, error) {
	s.imu.Lock()
	defer s.imu.Unlock()
	var gone []string
	for id, raw := range s.rows {
		var it struct {
			Source string `json:"source"`
		}
		_ = json.Unmarshal(raw, &it)
		if slices.Contains(ids, id) || it.Source == source {
			delete(s.rows, id)
			delete(s.done, id)
			gone = append(gone, id)
		}
	}
	return gone, nil
}

func (s *inboxMemStore) PurgeInboxItems(_ context.Context, doneBefore time.Time) (int64, error) {
	s.imu.Lock()
	defer s.imu.Unlock()
	var n int64
	for id, d := range s.done {
		if d != nil && d.Before(doneBefore) {
			delete(s.rows, id)
			delete(s.done, id)
			n++
		}
	}
	return n, nil
}

func (s *inboxMemStore) DoneInboxItemsByID(_ context.Context, ids []string) ([][]byte, error) {
	s.imu.Lock()
	defer s.imu.Unlock()
	if s.fail != nil {
		return nil, s.fail
	}
	var out [][]byte
	for _, id := range ids {
		if raw, ok := s.rows[id]; ok && s.done[id] != nil {
			out = append(out, raw)
		}
	}
	return out, nil
}

// DoneInboxItems pages the done rows as the database does (newest done first by done_at and id), through the order
func (s *inboxMemStore) DoneInboxItems(_ context.Context, _ db.InboxDoneQuery) ([]db.InboxRow, error) {
	s.imu.Lock()
	defer s.imu.Unlock()
	if s.fail != nil {
		return nil, s.fail
	}
	return nil, nil
}

func (s *inboxMemStore) DoneInboxDays(_ context.Context, _ string, _ bool) ([]db.InboxDay, error) {
	s.imu.Lock()
	defer s.imu.Unlock()
	if s.fail != nil {
		return nil, s.fail
	}
	return nil, nil
}

// writeFails makes every row write fail (on) or succeed again.
func (s *inboxMemStore) writeFails(on bool) {
	s.imu.Lock()
	defer s.imu.Unlock()
	s.down = nil
	if on {
		s.down = errMuteStoreDown
	}
}

func (s *inboxMemStore) saved(id string) bool {
	s.imu.Lock()
	defer s.imu.Unlock()
	return s.ids[id] > 0
}

func rawJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// capturedCall is one request a model got.

type capturedCall struct{ System, User string }

// captureModel is a model that records what it is asked and answers reply.
func captureModel(t *testing.T, reply string) (*ai.Client, func() []capturedCall) {
	t.Helper()
	var mu sync.Mutex
	var calls []capturedCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/" { // a node's port probe (node/ports.go), not this test's client
			http.NotFound(w, r)
			return
		}
		var in struct {
			System   string `json:"system"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		c := capturedCall{System: in.System}
		if len(in.Messages) > 0 {
			c.User = in.Messages[0].Content
		}
		mu.Lock()
		calls = append(calls, c)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"content": []any{map[string]any{"type": "text", "text": reply}}})
	}))
	t.Cleanup(srv.Close)
	return modelAt(t, srv.URL), func() []capturedCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]capturedCall(nil), calls...)
	}
}

// modelAt is a model client on a test server.
func modelAt(t *testing.T, url string) *ai.Client {
	t.Helper()
	key := filepath.Join(t.TempDir(), "key")
	_ = os.WriteFile(key, []byte("k"), 0o600)
	return ai.New(ai.Config{BaseURL: url, APIKeyFile: key, Model: "m"})
}

// sourceOf is a connector as a round names it (what the inbox may ask of it), without its things.
func sourceOf(c connector.Connector) assistantwire.InboxSource {
	src := assistantwire.InboxSource{ID: c.ID(), Name: c.Name(), MetaDescription: strings.TrimSpace(c.Manifest().MetaDescription)}
	_, src.Group = connector.As[connector.Grouper](c)
	_, src.Meta = connector.As[connector.EventWriter](c)
	_, src.Settles = connector.As[connector.InboxSettler](c)
	return src
}

// pruneAvatars drops what the hub leaves out of a connector tool's answer for the model (its avatars).
func pruneAvatars(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if strings.Contains(strings.ToLower(k), "avatar") {
				delete(t, k)
				continue
			}
			t[k] = pruneAvatars(val)
		}
	case []any:
		for i := range t {
			t[i] = pruneAvatars(t[i])
		}
	}
	return v
}

// inboxPutFailStore fails inbox item writes for selected IDs so tests can exercise rollback paths.
type inboxPutFailStore struct {
	*inboxBatchMemStore
	failAll  bool
	fail     map[string]bool
	failOnce map[string]bool // the next single write of the id fails once
	failHook func(id string) // runs inside the failing write (b.saving held, b.mu free)
}

func (s *inboxPutFailStore) PutInboxItem(ctx context.Context, id string, data []byte, updatedAt time.Time, doneAt *time.Time) error {
	fail := s.failAll || s.fail[id]
	if s.failOnce[id] {
		delete(s.failOnce, id)
		fail = true
	}
	if fail {
		if s.failHook != nil {
			s.failHook(id)
		}
		return errMuteStoreDown
	}
	return s.inboxBatchMemStore.PutInboxItem(ctx, id, data, updatedAt, doneAt)
}

func (s *inboxPutFailStore) hasRow(id string) bool {
	s.imu.Lock()
	defer s.imu.Unlock()
	_, ok := s.rows[id]
	return ok
}

func (s *inboxPutFailStore) doneAt(id string) *time.Time {
	s.imu.Lock()
	defer s.imu.Unlock()
	return s.done[id]
}

func newBulkFailHub(t *testing.T) (*inboxHub, *inboxPutFailStore) {
	t.Helper()
	f := newFakeInbox()
	in := newFakeInbox()
	f = in
	base := &inboxBatchMemStore{inboxMemStore: newInboxMemStore(), batchFail: errMuteStoreDown}
	st := &inboxPutFailStore{inboxBatchMemStore: base}
	h := newTestInbox(testOptions{Hub: f, Store: func() Store { return st }, Logf: testLogf(t)})
	if err := h.Ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitNeedsYouIdle(t, h)
	return &inboxHub{Domain: h, in: in, st: st.inboxMemStore}, st
}

func seedFailItems(h *inboxHub, ids ...string) {
	for _, id := range ids {
		h.items[id] = mailItem(id, "shop@example.com", "Shop")
	}
}

// waitForItem polls until landed holds; landed nil waits for generation 2, which reveals two same-valued writes.
func waitForItem(t *testing.T, h *inboxHub, id string, landed func(*InboxItem) bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		it := h.items[id]
		good := (landed == nil && h.mark[id] >= 2) || (landed != nil && it != nil && landed(it))
		h.mu.Unlock()
		if good {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the concurrent request never landed on the item")
}

// The fake supplies connector replies and collects fixture rounds through the real domain.
type testOptions struct {
	Hub   *fakeInbox
	Store func() Store
	Logf  func(string, ...any)
}

func newTestInbox(opt testOptions) *Domain {
	source := opt.Hub
	if source == nil {
		source = newFakeInbox()
	}
	var settings func() RuleSettings
	if opt.Store != nil {
		settings = func() RuleSettings {
			source, _ := opt.Store().(RuleSettings)
			return source
		}
	}
	d := New(Dependencies{Store: opt.Store, Settings: settings, Sources: source, GroupSource: source,
		Publisher: source, Drafts: source, Model: source, Clock: inboxClock{}, Language: func() i18n.Lang { return i18n.Default }, Logf: opt.Logf})
	source.svc = d
	return d
}

type inboxClock struct{}

func (inboxClock) Now() time.Time                             { return time.Now() }
func (inboxClock) After(delay time.Duration) <-chan time.Time { return time.After(delay) }

type inboxHub struct {
	*Domain
	in *fakeInbox
	st *inboxMemStore
}

func newInboxHub(t *testing.T) *inboxHub {
	st := newInboxMemStore()
	in := newFakeInbox()
	h := newTestInbox(testOptions{Hub: in, Store: func() Store { return st }, Logf: t.Logf})
	h.init()
	return &inboxHub{Domain: h, in: in, st: st}
}

func (in *fakeInbox) InboxChanged(ctx context.Context, event assistantwire.InboxChanged) {
	in.mu.Lock()
	in.changed = append(in.changed, event)
	hook := in.inboxHook
	in.mu.Unlock()
	if hook != nil {
		hook(ctx)
	}
}
func (in *fakeInbox) InboxNeedsYou(int) {}

func (in *fakeInbox) DraftProfile(context.Context) (string, string) { return "", "Simplified Chinese" }
func (in *fakeInbox) DraftNotes(context.Context) string             { return "" }
func (in *fakeInbox) DraftContext(context.Context) (assistantwire.ExtensionContextResult, error) {
	return assistantwire.ExtensionContextResult{}, nil
}
func (in *fakeInbox) CompleteDraft(ctx context.Context, system, input string, maxTokens int) (string, error) {
	in.mu.Lock()
	model := in.model
	if draft := in.models[purposeDraft]; draft != nil {
		model = draft
	}
	in.mu.Unlock()
	return model.Complete(ctx, system, input, maxTokens)
}

func (h *inboxHub) collectInbox(ctx context.Context, round string) { _ = h.in.collect(ctx, round) }

type testSettings struct {
	mu       sync.Mutex
	settings map[string][]byte
	fail     error
}

func (s *testSettings) Setting(_ context.Context, key string, out any) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return false, s.fail
	}
	raw, ok := s.settings[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}
func (s *testSettings) PutSetting(_ context.Context, key string, v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return s.fail
	}
	raw, err := json.Marshal(v)
	if err == nil {
		if s.settings == nil {
			s.settings = make(map[string][]byte)
		}
		s.settings[key] = raw
	}
	return err
}

func testLogf(t testing.TB) func(string, ...any) { return t.Logf }

func waitNeedsYouIdle(t *testing.T, s *Domain) {
	t.Helper()
	waitFor(t, "Inbox count publication", func() bool {
		s.needsYouMu.Lock()
		defer s.needsYouMu.Unlock()
		return !s.needsYou.telling
	})
}

func waitFor(t testing.TB, what string, ok func() bool) {
	t.Helper()
	until := time.Now().Add(3 * time.Second)
	for !ok() && time.Now().Before(until) {
		runtime.Gosched()
	}
	if !ok() {
		t.Fatalf("timed out waiting for %s", what)
	}
}

// addConnector gives the hub a connector (a plugin's when extension).
func (h *inboxHub) addConnector(c connector.Connector, extension bool) {
	h.in.mu.Lock()
	defer h.in.mu.Unlock()
	h.in.conns = append(h.in.conns, c)
	h.in.extension[c.ID()] = extension
}

// asExtension makes a connector one a plugin provides (or not), as the next round says.
func (h *inboxHub) asExtension(id string, on bool) {
	h.in.mu.Lock()
	h.in.extension[id] = on
	h.in.mu.Unlock()
	h.init()
	h.srcMu.Lock()
	if on {
		h.extensions[id] = true
	} else {
		delete(h.extensions, id)
	}
	h.srcMu.Unlock()
}

// setConfig changes the hub's inbox settings; the inbox reads them again at once.
func (h *inboxHub) setConfig(fn func(*assistantwire.InboxConfig)) {
	h.in.mu.Lock()
	fn(&h.in.cfg)
	h.in.mu.Unlock()
	h.cfgMu.Lock()
	h.cfgAt = time.Time{}
	h.cfgMu.Unlock()
}

// The hub's rounds, by the names its tests used.

func (h *inboxHub) reply(ctx context.Context, id, text string, changes ...DocChange) (InboxItem, error) {
	return h.Reply(ctx, id, text, "", changes...)
}

const purposeDraft = "inbox.draft"
const (
	roundFull = assistantwire.RoundFull
	roundPoll = assistantwire.RoundPoll
)

func (in *fakeInbox) Config(context.Context) (assistantwire.InboxConfig, error) {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.cfg, nil
}
func (in *fakeInbox) SettledThreads(ctx context.Context, source string, threads []string) (map[string]string, error) {
	if c, ok := connector.As[connector.InboxSettler](in.conn(source)); ok {
		return c.Settle(ctx, threads), nil
	}
	return nil, nil
}
func (in *fakeInbox) ReplyToSource(ctx context.Context, source string, reply connector.InboxReply, sendID string) error {
	c, ok := connector.As[connector.Inbox](in.conn(source))
	if !ok {
		return errors.New("this item cannot be replied to")
	}
	_, err := in.sendOnce(sendID, func() error { return c.Reply(ctx, reply) })
	return err
}
func (in *fakeInbox) GroupHistory(ctx context.Context, source string, call connector.GroupToolCall) (string, error) {
	g, ok := connector.As[connector.Grouper](in.conn(source))
	if !ok {
		return "", errors.New("no group")
	}
	raw, err := g.GroupTool(ctx, call)
	if err != nil {
		return "", err
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", err
	}
	clean, err := json.Marshal(pruneAvatars(v))
	return string(clean), err
}
func (in *fakeInbox) Fallback(ctx context.Context, source string, fallback connector.GroupFallback) (connector.GroupFallbackResult, error) {
	g, ok := connector.As[connector.Grouper](in.conn(source))
	if !ok {
		return connector.GroupFallbackResult{}, errors.New("no group")
	}
	return g.GroupFallback(ctx, fallback)
}
func (in *fakeInbox) Append(ctx context.Context, source string, appendTo connector.GroupAppend) (connector.InboxThing, error) {
	w, ok := connector.As[connector.EventWriter](in.conn(source))
	if !ok {
		return connector.InboxThing{}, errors.New("no meta")
	}
	if string(appendTo.Meta) == "null" {
		appendTo.Meta = nil
	}
	return w.GroupAppend(ctx, appendTo)
}
