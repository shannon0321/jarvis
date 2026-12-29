package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/ai"
	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/knowledge"
)

// Tests never start the assistant's process (the test binary would run itself again).
// A test without an assistant does not wait for its tools either.
func init() {
	assistantCommand = func(context.Context) (*exec.Cmd, error) { return nil, errors.New("no assistant process in tests") }
	assistantToolsWait = 0
}

// testAssistant is the assistant (internal/assistant) on the hub's bus, run in the test's process the way `personad
// assistant` runs it: its own Service, its own store (assistantStoreOf), a real WebSocket connection to the hub.
type testAssistant struct {
	svc   *assistant.Service
	bh    *assistant.BusHub
	stop  context.CancelFunc
	done  chan struct{}
	token string // its bus token (the manager's relay dials with it too)
}

// connectAssistant connects the assistant to h, on a server with h's bus endpoint alone (identities in memory when
// the hub has no database), and waits until the hub has its tools and its snapshot.
func connectAssistant(t *testing.T, h *Hub, stores ...assistant.Store) *testAssistant {
	t.Helper()
	if h.busStore() == nil {
		h.bus.idents = &memIdents{}
	}
	mux := http.NewServeMux()
	h.busRoutes(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	var store assistant.Store
	if len(stores) > 0 {
		store = stores[0]
	}
	return dialAssistantWithStore(t, h, srv.URL, false, store)
}

// dialAssistant runs the assistant against the hub at url with a new token, and waits as connectAssistant does.
// schedule runs its schedule loop too (as `personad assistant` does; the other tests run due tasks themselves).
func dialAssistant(t *testing.T, h *Hub, url string, schedule bool, opts ...func(*assistant.BusOptions)) *testAssistant {
	t.Helper()
	return dialAssistantWithStore(t, h, url, schedule, nil, opts...)
}

func dialAssistantWithStore(t *testing.T, h *Hub, url string, schedule bool, store assistant.Store, opts ...func(*assistant.BusOptions)) *testAssistant {
	t.Helper()
	return dialAssistantWithStores(t, h, url, schedule, store, nil, opts...)
}

func dialAssistantWithStores(t *testing.T, h *Hub, url string, schedule bool, store assistant.Store, articles *knowledge.Engine, opts ...func(*assistant.BusOptions)) *testAssistant {
	t.Helper()
	tok, err := h.createBusToken(context.Background(), assistantwire.AssistantID, "助手")
	if err != nil {
		t.Fatal(err)
	}
	var logMu sync.Mutex
	over := false // t.Logf panics once the test is over
	logf := func(format string, args ...any) {
		logMu.Lock()
		defer logMu.Unlock()
		if !over {
			t.Logf(format, args...)
		}
	}
	// The hub's test machines are its devices unless the test gives it the real ones (startTestManager): what comes
	// from the nodes is the manager's (fleet_mirror_test.go); its extensions are faked (extensions_fake_test.go).
	o := assistant.BusOptions{Hub: url, Token: tok, Backoff: 50 * time.Millisecond, Version: "test", Deploy: "test", Logf: logf,
		Devices: mirrorOf(h), Extensions: fakeExtOf(h), ConfigFile: managerFileOf(t, h)}
	for _, f := range opts {
		f(&o)
	}
	bh := assistant.NewBusHub(o)
	mgr, _ := managerDBOf(t, h) // taken now: a call of the assistant's that outlives the test never falls back to h.store
	if mgr == nil {
		if hs, ok := h.store.(*hubstore.Store); ok && hs.Sets()&db.ManagerSet != 0 {
			mgr = managerstore.New(hs.DB)
		}
	}
	options := assistant.Options{Hub: bh, KnowledgeStore: articles, Logf: o.Logf, Devices: o.Devices, Store: func() assistant.Store {
		switch {
		case store != nil:
			return store
		case mgr != nil:
			return mgr
		}
		s, _ := h.store.(assistant.Store)
		return s
	}, AgentDirs: testAgentDirsOf(h)} // the hidden folders a test gave it
	if change, ok := testServiceOptions.Load(h); ok {
		change.(func(*assistant.Options))(&options)
	}
	svc := assistant.New(options)
	if d, ok := testAgentDirs.Load(h); ok {
		d := d.(*hubAgentDirs)
		d.mu.Lock()
		d.changed = svc.HiddenAgentDirsChanged
		d.mu.Unlock()
	}
	svc.SetExtensions(fakeExtOf(h)) // the extensions' tools, the manager's (faked)
	ctx, cancel := context.WithCancel(context.Background())
	a := &testAssistant{svc: svc, bh: bh, stop: cancel, done: make(chan struct{}), token: tok}
	testAssistants.Store(h, a)
	go func() {
		defer close(a.done)
		if schedule {
			_ = bh.Run(ctx, svc)
		} else {
			_ = bh.Serve(ctx, svc)
		}
	}()
	t.Cleanup(func() {
		logMu.Lock()
		over = true
		logMu.Unlock()
		testAssistants.CompareAndDelete(h, a)
		cancel()
		<-a.done
		for _, c := range h.stopBus() {
			_ = c.ws.CloseNow()
		}
	})
	a.ready(t, h)
	return a
}

// ready waits until the assistant is connected, the hub has its tools and the snapshot it reports on connecting.
func (a *testAssistant) ready(t *testing.T, h *Hub) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.bh.Wait(ctx); err != nil {
		t.Fatalf("the assistant did not connect: %v", err)
	}
	eventually(t, 10*time.Second, "the assistant's tools and snapshot", func() bool {
		st := &h.assistant
		st.toolsMu.Lock()
		tools := st.tools != nil
		st.toolsMu.Unlock()
		st.mu.RLock()
		got := st.got
		st.mu.RUnlock()
		return tools && (got || h.store == nil)
	})
}

// restartAssistant stops h's assistant and connects a new one (it reads its store again), waiting for its snapshot.
func restartAssistant(t *testing.T, h *Hub) *testAssistant {
	t.Helper()
	old := assistantOf(t, h)
	old.stop()
	<-old.done
	st := &h.assistant
	st.mu.Lock()
	st.got = false
	st.mu.Unlock()
	return connectAssistant(t, h)
}

// helloChanged tells h's assistant its hello answer now (manager.updated), for a test that changed what it says
// behind the hub's back (its store, its machines), and waits until it took it.
func helloChanged(t *testing.T, h *Hub) {
	t.Helper()
	hello, _ := assistantLink{h}.Hello(context.Background())
	if err := h.notifyBus(assistantwire.AssistantID, assistantwire.EventUpdated, hello); err != nil {
		t.Fatal(err)
	}
	settleAssistant(h)
}

// managerStores are, by hub, the test databases whose assistant keeps its state on a handle of its own
// (useManagerDB): one opened for the manager's set, as the default manager has on a database it shares with the hub.
var managerStores sync.Map // *Hub → *managerHandle

type managerHandle struct {
	url  string
	once sync.Once
	db   *managerstore.Store
	err  error
}

// useManagerDB makes the database at url, which h.store has opened for the hub's set alone, where h's assistant
// keeps its state: it is opened for the manager's set when a test first needs it (a hub test without an assistant
// sees the hub's tables alone).
func useManagerDB(t *testing.T, h *Hub, url string) {
	t.Helper()
	managerStores.Store(h, &managerHandle{url: url})
	t.Cleanup(func() { managerStores.Delete(h) })
}

// managerDBOf is the manager-set handle of h's database, opened on first use; false for a hub without one.
func managerDBOf(t *testing.T, h *Hub) (*managerstore.Store, bool) {
	t.Helper()
	v, ok := managerStores.Load(h)
	if !ok {
		return nil, false
	}
	m := v.(*managerHandle)
	m.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if m.db, m.err = managerstore.Open(ctx, m.url); m.err == nil {
			t.Cleanup(m.db.Close) // after the assistant dialed later stops (cleanups run last first)
		}
	})
	if m.err != nil {
		t.Fatal(m.err)
	}
	return m.db, true
}

type assistantSettingsStore interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
	PutSetting(ctx context.Context, key string, v any) error
}

// assistantStoreOf is where h's test assistant keeps its state: the manager-set handle of its database
// (useManagerDB), else h.store (a test's in-memory store, or a database opened for both sets).
func assistantStoreOf(t *testing.T, h *Hub) assistantSettingsStore {
	t.Helper()
	if m, ok := managerDBOf(t, h); ok {
		return m
	}
	return h.store
}

// managerDB is the database the assistant of h (a hub from newBusHub) keeps its state in: the same one, opened for
// the manager's set (its tables, its settings in settings); h.store is the hub's (hub_settings). A test seeds and
// reads the assistant's state here.
func managerDB(t *testing.T, h *Hub) *managerstore.Store {
	t.Helper()
	m, ok := managerDBOf(t, h)
	if !ok {
		t.Fatal("managerDB: not a hub from newBusHub")
	}
	return m
}

// testServiceOptions change, by hub, what its test assistant is made with.
var testServiceOptions sync.Map // *Hub → func(*assistant.Options)

// testAssistants are the connected ones, by hub.
var testAssistants sync.Map // *Hub → *testAssistant

// assistantOf is h's connected assistant (connectAssistant).
func assistantOf(t *testing.T, h *Hub) *testAssistant {
	t.Helper()
	a, ok := testAssistants.Load(h)
	if !ok {
		t.Fatal("no assistant connected to this hub")
	}
	return a.(*testAssistant)
}

// settleAssistant waits until h's assistant took the events the hub sent it so far: a call to it is read after them
// (the same connection, in order), and then its event worker is waited for. Nothing when none is connected.
func settleAssistant(h *Hub) {
	v, ok := testAssistants.Load(h)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = h.callBus(ctx, assistantwire.AssistantID, assistantwire.MethodTools, nil, nil)
	v.(*testAssistant).bh.Settle()
}

// memIdents keeps the bus's identities in memory (hub tests without Postgres).
type memIdents struct {
	mu     sync.Mutex
	byID   map[string]hubstore.BusIdentity
	hashes map[string]string // token hash -> id
}

func (m *memIdents) SaveBusIdentity(_ context.Context, b hubstore.BusIdentity, hash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.byID == nil {
		m.byID, m.hashes = map[string]hubstore.BusIdentity{}, map[string]string{}
	}
	for h, id := range m.hashes {
		if id == b.ID {
			delete(m.hashes, h)
		}
	}
	b.CreatedAt = time.Now()
	m.byID[b.ID], m.hashes[hash] = b, b.ID
	return nil
}

func (m *memIdents) BusIdentityByHash(_ context.Context, hash string) (*hubstore.BusIdentity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.hashes[hash]
	if !ok {
		return nil, nil
	}
	b := m.byID[id]
	return &b, nil
}

func (m *memIdents) BusIdentities(context.Context) ([]hubstore.BusIdentity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []hubstore.BusIdentity
	for _, b := range m.byID {
		out = append(out, b)
	}
	return out, nil
}

func (m *memIdents) DeleteBusIdentity(_ context.Context, id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.byID[id]
	delete(m.byID, id)
	for h, v := range m.hashes {
		if v == id {
			delete(m.hashes, h)
		}
	}
	return ok, nil
}

// useModel makes c the manager's "ai" (its manager.json), the baseline of the assistant's API purposes, telling a
// connected assistant.
func useModel(t *testing.T, h *Hub, c ai.Config) {
	t.Helper()
	setManagerJSON(t, h, "ai", c)
}

// managerFiles are the test managers' manager.json, by hub: the sections the hub used to hand over (ownconfig.go in
// the assistant).
var managerFiles sync.Map // *Hub → string

// managerFileOf is h's test manager's manager.json (made empty the first time).
func managerFileOf(t *testing.T, h *Hub) string {
	t.Helper()
	if f, ok := managerFiles.Load(h); ok {
		return f.(string)
	}
	f, _ := managerFiles.LoadOrStore(h, filepath.Join(t.TempDir(), "manager.json"))
	t.Cleanup(func() { managerFiles.Delete(h) })
	return f.(string)
}

// setManagerJSON sets key ("section" or "section.key") of h's test manager's manager.json to v, and tells a connected
// manager (it reads the file again at the hello).
func setManagerJSON(t *testing.T, h *Hub, key string, v any) {
	t.Helper()
	file := managerFileOf(t, h)
	cfg := map[string]any{}
	if b, err := os.ReadFile(file); err == nil {
		if err := json.Unmarshal(b, &cfg); err != nil {
			t.Fatal(err)
		}
	}
	if section, rest, ok := strings.Cut(key, "."); ok {
		nested, _ := cfg[section].(map[string]any)
		if nested == nil {
			nested = map[string]any{}
		}
		nested[rest] = v
		cfg[section] = nested
	} else {
		cfg[key] = v
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := testAssistants.Load(h); ok && h.busConnOf(assistantwire.AssistantID) != nil {
		helloChanged(t, h)
	}
}

// putModel sets purpose's record in the model configuration (the assistant reads it from its store).
func putModel(t *testing.T, h *Hub, purpose string, b assistantwire.ModelBinding) {
	t.Helper()
	var r struct {
		Revision int64                      `json:"revision"`
		Binding  assistantwire.ModelBinding `json:"binding"`
	}
	ctx := context.Background()
	if _, err := assistantStoreOf(t, h).Setting(ctx, "model_config."+purpose, &r); err != nil {
		t.Fatal(err)
	}
	r.Revision++
	r.Binding = b
	if err := assistantStoreOf(t, h).PutSetting(ctx, "model_config."+purpose, r); err != nil {
		t.Fatal(err)
	}
}

// Exercise the real HTTP listener, authentication, bus, Manager mux and
// Knowledge engine. Only Git itself is a fake.
func TestKnowledgeMCPHubManager(t *testing.T) {
	for _, mode := range []string{"disabled", "enabled"} {
		t.Run(mode, func(t *testing.T) {
			enabled := mode == "enabled"
			value := "0"
			if enabled {
				value = "1"
			}
			t.Setenv("PERSONA_KNOWLEDGE_MCP", value)
			h, srv, _ := newBusHub(t)
			var logs syncLog
			h.logger.SetOutput(&logs)
			const endpoint = assistantwire.KnowledgeMCPPath
			const list = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
			bearer := "Bearer " + h.cfg.Token
			request := func(auth, query, body string, chunked bool, want int) []byte {
				t.Helper()
				req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+endpoint+query, strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				if auth != "" {
					req.Header.Set("Authorization", auth)
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "application/json, text/event-stream")
				if chunked {
					req.ContentLength = -1
				}
				resp, err := srv.Client().Do(req)
				if err != nil {
					t.Fatal("knowledge HTTP request failed")
				}
				defer resp.Body.Close()
				data, err := io.ReadAll(resp.Body)
				if err != nil || resp.StatusCode != want {
					t.Fatalf("HTTP status %d want %d, read err=%v", resp.StatusCode, want, err)
				}
				if resp.Header.Get(assistantwire.KnowledgeSearchOutcomeHeader) != "" {
					t.Fatal("relayed the internal search diagnostic header")
				}
				return data
			}
			request(bearer, "", list, false, 404)
			dir := t.TempDir()
			gitDir := filepath.Join(dir, "repo", ".git")
			if err := os.MkdirAll(gitDir, 0700); err != nil {
				t.Fatal(err)
			}
			engine := knowledge.New(knowledge.Options{StateDir: dir, Now: func() time.Time { return time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC) }, Git: func(_ context.Context, wd string, args ...string) (string, error) {
				switch args[0] {
				case "rev-parse":
					switch args[1] {
					case "--show-toplevel":
						return wd, nil
					case "--absolute-git-dir":
						return gitDir, nil
					}
					return "synthetic-commit", nil
				case "symbolic-ref":
					return "knowledge", nil
				case "status", "add":
				case "commit":
					if !strings.Contains(args[3], "\n\nKnowledge-Source: http/") {
						return "", errors.New("missing HTTP source")
					}
				default:
					return "", errors.New("unexpected git command")
				}
				return "", nil
			}})
			if err := engine.Configure(t.Context(), knowledge.Store{Mode: "local", Path: filepath.Dir(gitDir)}); err != nil {
				t.Fatal(err)
			}
			dialAssistantWithStores(t, h, srv.URL, false, nil, engine)
			if h.managerCan(assistantwire.AssistantID, assistantwire.CapabilityKnowledgeMCP) != enabled {
				t.Fatal("incorrect advertised capability")
			}
			const limit = assistantwire.KnowledgeMCPMaxBody
			over := strings.Repeat(" ", limit+1)
			if !enabled {
				request(bearer, "", list, false, 404)
				request(bearer, "", over, false, 404)
				return
			}
			query := "?%74oken=" + url.QueryEscape(h.cfg.Token)
			request("", "", list, false, 401)
			request(h.cfg.Token, "", list, false, 401)
			request("", query, list, false, 401)
			request(bearer, query, list, false, 401)
			request(bearer, "?access_token=unused", list, false, 401)
			for _, chunked := range []bool{false, true} {
				data := request(bearer, "", over, chunked, 413)
				if !bytes.Contains(data, []byte("1048576")) {
					t.Fatalf("expected Hub body limit for chunked=%t", chunked)
				}
			}
			var catalog struct {
				Result struct{ Tools []struct{ Name string } }
			}
			raw := request(bearer, "", list+over[:limit-len(list)], false, 200)
			if json.Unmarshal(raw, &catalog) != nil || len(catalog.Result.Tools) != 5 {
				t.Fatal("wrong knowledge tool count")
			}
			call := func(name string, args, reply any) {
				t.Helper()
				input, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "tools/call", "id": 2, "params": map[string]any{"name": name, "arguments": args}})
				if err != nil {
					t.Fatal(err)
				}
				data := request(bearer, "", string(input), false, 200)
				var envelope struct {
					Result struct {
						IsError bool
						Content []struct{ Text string }
					}
				}
				if json.Unmarshal(data, &envelope) != nil || envelope.Result.IsError || len(envelope.Result.Content) != 1 || json.Unmarshal([]byte(envelope.Result.Content[0].Text), reply) != nil {
					t.Fatalf("invalid response to %s", name)
				}
			}
			var created, patched knowledge.ChangeResult
			call("knowledge_create", knowledge.Article{Kind: "runbook", Domain: "equipment", Questions: []string{"\u6c14\u7403\u6062\u590d", "Balloon recovery"}, Markdown: "# Balloon recovery\n\n\u6c14\u7403\u6062\u590d Balloon recovery\n\n## Valve\nInspect the old valve.\n\n## Evidence\n2026-01-01 test Synthetic chamber check."}, &created)
			var found knowledge.Results
			call("knowledge_search", map[string]any{"query": "Balloon recovery", "limit": 1}, &found)
			if found.TopHit == nil {
				t.Fatal("no search match")
			}
			request(bearer, "", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"knowledge_search","arguments":{"query":"synthetic unrelated query","limit":0}}}`, false, 200)
			var misses knowledge.Results
			call("knowledge_search", map[string]string{"query": "quartz xylophone"}, &misses)
			if misses.TopHit != nil {
				t.Fatal("unexpected search match")
			}
			for _, want := range []string{
				"knowledge_search caller=hub hits=1 error_reason=none",
				"knowledge_search caller=hub hits=0 error_reason=invalid_arguments",
				"knowledge_search caller=hub hits=0 error_reason=none",
			} {
				if logs.about(want) != 1 {
					t.Errorf("missing knowledge search log %q", want)
				}
			}
			if logs.about("Balloon recovery")+logs.about("synthetic unrelated query")+logs.about("quartz xylophone") != 0 {
				t.Fatal("Hub logged private query text")
			}
			var page knowledge.Document
			call("knowledge_read", map[string]string{"ref": found.TopHit.Path}, &page)
			if page.Ref == "" || page.Ref != created.Ref || !strings.Contains(page.Text, "old valve") {
				t.Fatal("wrong revision or content")
			}
			call("knowledge_patch", map[string]any{"ref": page.Ref, "edits": []map[string]string{{"old": "old valve", "new": "blue valve"}}}, &patched)
			var scan struct{ Matches []knowledge.Match }
			call("knowledge_scan", map[string]string{"match": "blue valve"}, &scan)
			if len(scan.Matches) != 1 || scan.Matches[0].Path != found.TopHit.Path || patched.Ref == page.Ref || patched.Status != "committed" {
				t.Fatal("patch not visible over relay")
			}
		})
	}
}
