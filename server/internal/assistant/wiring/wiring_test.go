package wiring

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/db/wiringstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Main(m)) }

type testClock struct{ t time.Time }

func (c *testClock) Now() time.Time { return c.t }

// rig is the domain over a real store and made-up catalogs, rules, inbox and computers.
type rig struct {
	d         *Domain
	mux       *http.ServeMux
	clock     *testClock
	store     *countingStore
	trace     *Trace
	catalog   *fakeCatalog
	rules     []Rule
	inbox     *fakeInbox
	computers []Computer
	cards     map[string]bool
	changed   int
}

type managerDB = managerstore.Store

type countingStore struct {
	*managerDB
	wiringstore.Store
	writes int
}

func (s *countingStore) SetExtensionBrickPaused(ctx context.Context, kind, id string, paused bool, by, reason string) (managerstore.ExtensionBrick, error) {
	s.writes++
	return s.Store.SetExtensionBrickPaused(ctx, kind, id, paused, by, reason)
}

type fakeCatalog struct {
	sources       []Source
	tools         []Tool // of every kind
	policy        int64
	broken        string
	budgetApplies bool
	overflow      []string
}

func (c *fakeCatalog) Kind(_ context.Context, kind string) (KindCatalog, error) {
	out := KindCatalog{Role: kind, Sources: c.sources, PolicyRevision: c.policy, ConfigError: c.broken}
	if kind == "scheduled" {
		out.Role = "assistant"
	}
	if kind == "main" {
		out.Launcher = "claude"
		if c.budgetApplies {
			out.Launcher = "antigravity"
		}
		out.BudgetApplies = c.budgetApplies
		out.Overflow = slices.Clone(c.overflow)
		out.Tools = append(out.Tools, Tool{Name: "persona_settings", Source: PersonaSource, Eager: true, Floor: true, Bytes: 800})
		out.EagerBytes += 800
	}
	for _, t := range c.tools {
		out.Tools = append(out.Tools, t)
		if t.Eager && !t.Off {
			out.EagerBytes += t.Bytes
		}
	}
	return out, nil
}

type fakeRules struct{ r *rig }

func (f fakeRules) Rules(context.Context) ([]Rule, error) { return slices.Clone(f.r.rules), nil }

type fakeInbox struct {
	flow     assistantwire.InboxFlowSnapshot
	facts    wiringstore.InboxFacts
	channels []Channel
	runs     []assistantwire.InboxDeliverySummary
}

func (f *fakeInbox) Flow(context.Context) (assistantwire.InboxFlowSnapshot, error) {
	return f.flow, nil
}
func (f *fakeInbox) Facts(context.Context, time.Time) (wiringstore.InboxFacts, error) {
	return f.facts, nil
}
func (f *fakeInbox) Runs(context.Context, string, int) ([]assistantwire.InboxDeliverySummary, error) {
	return f.runs, nil
}
func (f *fakeInbox) Channels(context.Context) ([]Channel, error) {
	return slices.Clone(f.channels), nil
}

type fakeFleet struct{ r *rig }

func (f fakeFleet) Computers(context.Context) []Computer { return slices.Clone(f.r.computers) }

func newRig(t *testing.T) *rig {
	t.Helper()
	database, err := managerstore.Open(t.Context(), dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	r := &rig{clock: &testClock{time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)}, store: &countingStore{managerDB: database, Store: wiringstore.Store{Database: database}},
		catalog: &fakeCatalog{}, inbox: &fakeInbox{}, cards: map[string]bool{}}
	r.trace = NewTrace(r.clock)
	r.d = New(Dependencies{Clock: r.clock, Catalog: r.catalog, Rules: fakeRules{r}, Inbox: r.inbox, Fleet: fakeFleet{r},
		Store: func() Store { return r.store }, CardLive: func(_, card string) bool { return r.cards[card] }, Trace: r.trace,
		Changed: func() { r.changed++ }})
	r.mux = http.NewServeMux()
	r.d.RegisterRoutes(func(pattern string, fn http.HandlerFunc) { r.mux.HandleFunc(pattern, fn) })
	return r
}

func (r *rig) do(t *testing.T, method, target, body string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	r.mux.ServeHTTP(w, req)
	return w
}

// get decodes a 200 answer of target into out.
func (r *rig) get(t *testing.T, target string, out any) *httptest.ResponseRecorder {
	t.Helper()
	w := r.do(t, http.MethodGet, target, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", target, w.Code, w.Body)
	}
	reflect.ValueOf(out).Elem().SetZero() // a field left out of this answer must not keep the last one's
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	return w
}

func (r *rig) read(t *testing.T, query string) assistantwire.Wiring {
	t.Helper()
	var out assistantwire.Wiring
	r.get(t, "/api/v1/assistant/wiring?"+query, &out)
	return out
}

func (r *rig) pause(t *testing.T, target, id string, paused bool, want int) assistantwire.WiringPauseResult {
	t.Helper()
	body, _ := json.Marshal(assistantwire.WiringPauseRequest{Target: target, ID: id, Paused: &paused})
	w := r.do(t, http.MethodPost, "/api/v1/assistant/wiring/pause", string(body))
	if w.Code != want {
		t.Fatalf("pause %s %s: %d %s", target, id, w.Code, w.Body)
	}
	var out assistantwire.WiringPauseResult
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

func rule(id string, event hookwire.Event, from string, handler hookwire.HandlerConfig) Rule {
	return Rule{Config: hookwire.RuleConfig{ID: id, Event: event, Handler: handler}, From: from, Origin: from}
}

func deny() hookwire.HandlerConfig {
	return hookwire.HandlerConfig{Type: hookwire.Declarative, Decision: hookwire.Decision{Action: hookwire.Deny, Reason: "no"}}
}

// Every route is a full-access device's: an extension's token and a scoped one get 403 before anything is read.
func TestOnlyTheOwnerReadsTheWiring(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	for _, c := range []struct{ method, target string }{
		{http.MethodGet, "/api/v1/assistant/wiring"},
		{http.MethodGet, "/api/v1/assistant/wiring/bricks/s_cGVyc29uYQ"},
		{http.MethodGet, "/api/v1/assistant/wiring/trace"},
		{http.MethodPost, "/api/v1/assistant/wiring/pause"},
		{http.MethodPost, "/api/v1/assistant/wiring/dry-run"},
	} {
		for _, role := range []string{"extension", "scoped", "answer"} {
			if w := r.do(t, c.method, c.target, `{"target":"all_hooks","paused":true}`, assistantwire.RoleHeader, role); w.Code != http.StatusForbidden {
				t.Errorf("%s %s as %s: %d", c.method, c.target, role, w.Code)
			}
		}
	}
	if r.store.writes != 0 {
		t.Fatal("a refused request wrote")
	}
	if w := r.do(t, http.MethodGet, "/api/v1/assistant/wiring", "", assistantwire.RoleHeader, "full"); w.Code != http.StatusOK {
		t.Fatalf("the owner: %d %s", w.Code, w.Body)
	}
}

// The same visible representation answers 304; a change of health, coverage or what is paused answers 200 again, and the
// passing of time alone changes nothing. A read writes nothing.
func TestConditionalReads(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.catalog.sources = []Source{{ID: "demo", Name: "Demo", Transport: "connector", RunOn: "manager", Health: "ready", Coverage: "observed"}}
	r.catalog.tools = []Tool{{Name: "demo_read", Source: "demo", Bytes: 100}}
	r.computers = []Computer{{ID: "m1", Name: "devbox", Online: true}, {ID: "m2", Name: "laptop", LastSeen: r.clock.t.Add(-time.Hour)}}
	for _, target := range []string{"/api/v1/assistant/wiring", "/api/v1/assistant/wiring?section=inbox",
		"/api/v1/assistant/wiring/trace"} {
		first := r.do(t, http.MethodGet, target, "")
		tag := first.Header().Get("ETag")
		if first.Code != http.StatusOK || !strings.HasPrefix(tag, `W/"w1-`) || first.Header().Get("Cache-Control") != "private, no-cache" {
			t.Fatalf("%s: %d %q %q", target, first.Code, tag, first.Header().Get("Cache-Control"))
		}
		r.clock.t = r.clock.t.Add(time.Hour)
		for _, asked := range []string{tag, strings.TrimPrefix(tag, "W/"), `"other", ` + tag} {
			if w := r.do(t, http.MethodGet, target, "", "If-None-Match", asked); w.Code != http.StatusNotModified || w.Body.Len() != 0 {
				t.Fatalf("%s If-None-Match %s: %d", target, asked, w.Code)
			}
		}
	}
	tag := r.do(t, http.MethodGet, "/api/v1/assistant/wiring", "").Header().Get("ETag")
	changed := func(why string) {
		t.Helper()
		w := r.do(t, http.MethodGet, "/api/v1/assistant/wiring", "", "If-None-Match", tag)
		if w.Code != http.StatusOK || w.Header().Get("ETag") == tag {
			t.Fatalf("after %s: %d", why, w.Code)
		}
		tag = w.Header().Get("ETag")
	}
	r.catalog.sources[0].Health = "error"
	changed("a source failed")
	r.catalog.sources[0].Coverage = "unobserved"
	changed("coverage was lost")
	r.computers[0].Online = false
	changed("a computer went away")
	if r.store.writes != 0 {
		t.Fatalf("reads wrote %d times", r.store.writes)
	}
	r.pause(t, "all_hooks", "", true, http.StatusOK)
	changed("the brake was set")
}

// A candidate waiting on the owner's card shows beside the revision still in force; once its card can no longer be
// answered it is a changed definition. Pausing and resuming never approve anything.
func TestAPendingDefinitionBesideTheActiveOne(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := t.Context()
	if _, err := r.store.CommitExtensionBrick(ctx, managerstore.BrickSource, "demo", `{"transport":"stdio","meta":{"title":"Demo MCP"}}`, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.StageExtensionBrick(ctx, managerstore.BrickSource, "demo", `{"transport":"streamable-http"}`, "ix_1", 1); err != nil {
		t.Fatal(err)
	}
	r.cards["ix_1"] = true
	row := func() assistantwire.WiringRow {
		t.Helper()
		out := r.read(t, "")
		for _, row := range out.Tools.Roles[0].ServerSummaries {
			if row.ServerID == "demo" {
				return row
			}
		}
		t.Fatal("no demo source")
		return assistantwire.WiringRow{}
	}
	got := row()
	if got.ActivationState != managerstore.BrickAwaitingApproval || got.ActiveRevision != 1 || got.PendingRevision != 2 ||
		got.Partition != assistantwire.WiringException || got.Title != "Demo MCP" || got.Transport != "stdio" || !got.Pausable {
		t.Fatalf("waiting: %+v %+v", got, got.WiringSourceFacts)
	}
	if out := r.read(t, ""); *out.Alerts.AwaitingApproval != 1 || *out.Alerts.DefinitionChanged != 0 {
		t.Fatalf("alerts: %+v", out.Alerts)
	}
	r.cards["ix_1"] = false
	if got = row(); got.ActivationState != managerstore.BrickDefinitionChanged || got.ActiveRevision != 1 {
		t.Fatalf("card gone: %+v", got)
	}

	id := got.ID
	if res := r.pause(t, "source", id, true, http.StatusOK); !res.Paused || res.ActivationState != managerstore.BrickDefinitionChanged || r.changed != 1 {
		t.Fatalf("paused: %+v changed=%d", res, r.changed)
	}
	if got = row(); !got.Paused || got.State != managerstore.BrickDefinitionChanged {
		t.Fatalf("paused row: %+v", got)
	}
	r.pause(t, "source", id, false, http.StatusOK)
	b, _, err := r.store.ExtensionBrick(ctx, managerstore.BrickSource, "demo")
	if err != nil || b.Paused || b.Revision != 1 || !b.Approved() || b.PendingBody != `{"transport":"streamable-http"}` || r.changed != 2 {
		t.Fatalf("resumed: %+v %v changed=%d", b, err, r.changed)
	}
	// A candidate that was never approved stays out of force after a resume.
	if _, err := r.store.StageExtensionBrick(ctx, managerstore.BrickSource, "new", `{"transport":"stdio"}`, "ix_2", 0); err != nil {
		t.Fatal(err)
	}
	r.pause(t, "source", rowID(sourceRow, "new"), true, http.StatusOK)
	res := r.pause(t, "source", rowID(sourceRow, "new"), false, http.StatusOK)
	if b, _, _ := r.store.ExtensionBrick(ctx, managerstore.BrickSource, "new"); res.ActivationState != managerstore.BrickDefinitionChanged || b.Body != "" || b.Approved() {
		t.Fatalf("an unapproved definition: %+v %+v", res, b)
	}
}

// What a pause reaches: an extension's rule, not a hook file's; a source only when it is one of the owner's; the brake
// holds every user hook, and the rows say which ones.
func TestWhatAPauseReaches(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.catalog.sources = []Source{{ID: "github", Name: "GitHub", Health: "ready"}}
	r.catalog.tools = []Tool{{Name: "github_list", Source: "github"}}
	r.rules = []Rule{
		rule("demo/confirm", hookwire.PreToolCall, FromExtension, hookwire.HandlerConfig{Type: hookwire.Extension, ExtensionID: "demo"}),
		rule("local", hookwire.PreToolCall, FromFile, deny()),
		rule("review", hookwire.TaskReviewed, FromFile, deny()),
	}
	r.pause(t, "hook", rowID(hookRow, "local"), true, http.StatusConflict)
	r.pause(t, "hook", rowID(hookRow, "nothing"), true, http.StatusNotFound)
	r.pause(t, "source", rowID(sourceRow, "github"), true, http.StatusConflict)
	r.pause(t, "source", rowID(sourceRow, PersonaSource), true, http.StatusConflict)
	r.pause(t, "source", rowID(sourceRow, "nothing"), true, http.StatusNotFound)
	r.pause(t, "all_hooks", "x", true, http.StatusBadRequest)
	if w := r.do(t, http.MethodPost, "/api/v1/assistant/wiring/pause", `{"target":"all_hooks"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("no paused value: %d", w.Code)
	}
	if r.store.writes != 0 {
		t.Fatalf("refused pauses wrote %d times", r.store.writes)
	}
	states := func() map[string]string {
		out := r.read(t, "section=hooks")
		m := map[string]string{}
		for _, row := range append(out.List.Exceptions, out.List.Items...) {
			m[row.RuleID] = row.State
		}
		return m
	}
	r.pause(t, "hook", rowID(hookRow, "demo/confirm"), true, http.StatusOK)
	if got := states(); got["demo/confirm"] != "paused" || got["local"] != "active" {
		t.Fatalf("one paused: %v", got)
	}
	r.pause(t, "hook", rowID(hookRow, "demo/confirm"), false, http.StatusOK)
	if res := r.pause(t, "all_hooks", "", true, http.StatusOK); !res.AllHooksPaused {
		t.Fatalf("brake: %+v", res)
	}
	// The manager's own file rules on its events are held; a computer's plane file rule is not.
	if got := states(); got["demo/confirm"] != "held" || got["review"] != "held" || got["local"] != "active" {
		t.Fatalf("held: %v", got)
	}
	out := r.read(t, "section=hooks")
	if !*out.Alerts.AllHooksPaused || out.Exceptions[0].Kind != assistantwire.WiringAlertPaused ||
		!out.Capabilities.GlobalHookPause || !slices.Equal(out.Capabilities.HookPauseScope, []string{"manager", "extensions"}) {
		t.Fatalf("header: %+v %+v %+v", out.Alerts, out.Exceptions, out.Capabilities)
	}
	// A rule that left can still be let go.
	r.pause(t, "all_hooks", "", false, http.StatusOK)
	r.pause(t, "hook", rowID(hookRow, "demo/confirm"), true, http.StatusOK)
	r.rules = r.rules[1:]
	r.pause(t, "hook", rowID(hookRow, "demo/confirm"), false, http.StatusOK)
	rows, _, _, _ := r.trace.snapshot()
	if rows[0].Event != "resume" || rows[0].RuleID != "demo/confirm" || rows[0].Outcome != assistantwire.WiringOutcomeResumed {
		t.Fatalf("trace: %+v", rows[0])
	}
}

// A dry run says which rules would take an invocation in, in the order they would run, and runs none of them.
func TestADryRunRunsNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	marker := filepath.Join(t.TempDir(), "ran")
	command := hookwire.HandlerConfig{Type: hookwire.Command, Command: []string{"/bin/sh", "-c", "touch " + marker}}
	r.rules = []Rule{
		rule("script", hookwire.PreToolCall, FromFile, command),
		rule("web", hookwire.PreToolCall, FromFile, hookwire.HandlerConfig{Type: hookwire.HTTP, URL: "https://hooks.example.com/a?token=x"}),
		rule("demo/check", hookwire.PreToolCall, FromExtension, hookwire.HandlerConfig{Type: hookwire.Extension, ExtensionID: "demo"}),
		rule("git-push", hookwire.PreToolCall, FromFile, deny()),
		rule("other", hookwire.PreToolCall, FromFile, deny()),
		rule("broken", hookwire.PreToolCall, FromFile, deny()),
		rule("late", hookwire.TaskReviewed, FromFile, deny()),
	}
	r.rules[0].Config.Priority = 5
	r.rules[3].Config.Match = hookwire.Matcher{ToolNames: []string{"Bash"}, CommandRegex: `\bgit\s+push\b`}
	r.rules[4].Config.Match = hookwire.Matcher{ToolNames: []string{"Edit"}}
	r.rules[5].Config.Match = hookwire.Matcher{CommandRegex: "("}
	body, _ := json.Marshal(assistantwire.WiringDryRunRequest{Event: "PreToolCall", ToolName: "Bash", Command: "git push -f"})
	w := r.do(t, http.MethodPost, "/api/v1/assistant/wiring/dry-run", string(body))
	var out assistantwire.WiringDryRun
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var got []string
	for _, m := range out.Matches {
		got = append(got, m.RuleID+":"+m.Action+m.WouldExecute)
	}
	// Extensions before the manager's own files at one priority; priority first.
	if !slices.Equal(got, []string{"demo/check:extension", "web:http", "git-push:deny", "script:command"}) {
		t.Fatalf("matches: %v", got)
	}
	if out.Executed || out.Evaluated != 6 || !slices.Equal(out.Invalid, []string{"broken"}) || out.Plane != "node" ||
		out.Matches[1].FailurePolicy != string(hookwire.FailClosed) {
		t.Fatalf("%+v", out)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the dry run ran a command: %v", err)
	}
	// One rule alone, and the brake shows.
	r.pause(t, "all_hooks", "", true, http.StatusOK)
	body, _ = json.Marshal(assistantwire.WiringDryRunRequest{Event: "PreToolCall", RuleID: "git-push", ToolName: "Bash", Command: "git push"})
	w = r.do(t, http.MethodPost, "/api/v1/assistant/wiring/dry-run", string(body))
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Matches) != 1 || out.Matches[0].RuleID != "git-push" || out.Matches[0].Paused {
		t.Fatalf("a computer's file rule is not held: %s", w.Body)
	}
	if w := r.do(t, http.MethodPost, "/api/v1/assistant/wiring/dry-run", `{"event":"PreToolCall","rule_id":"gone"}`); w.Code != http.StatusNotFound {
		t.Errorf("a rule that is not there: %d", w.Code)
	}
	for _, bad := range []string{`{"event":"Nope"}`, `{"event":"PreToolCall","command":"` + strings.Repeat("x", 9000) + `"}`, `{`} {
		if w := r.do(t, http.MethodPost, "/api/v1/assistant/wiring/dry-run", bad); w.Code != http.StatusBadRequest {
			t.Errorf("%.40s: %d", bad, w.Code)
		}
	}
}

// The ring keeps the last 512 rows; a continuation older than what it keeps, or from before a restart, ends with an
// explicit reset, and filters stay put across pages.
func TestTheTraceRing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	publish := func(n int) {
		for i := range n {
			outcome := assistantwire.WiringOutcomeAllowed
			if i%3 == 0 {
				outcome = assistantwire.WiringOutcomeDenied
			}
			r.trace.Publish(assistantwire.WiringTraceRow{Domain: "tool", Event: "PreToolCall", Plane: "manager", Stage: "policy",
				SourceID: fmt.Sprintf("tool-%d", i), Outcome: outcome})
		}
	}
	var page assistantwire.WiringTrace
	r.get(t, "/api/v1/assistant/wiring/trace", &page)
	if len(page.Items) != 0 || page.NextCursor != "" || page.Coverage.NewestSeq != 0 || page.Coverage.RingWrapped {
		t.Fatalf("empty: %+v", page)
	}
	publish(25)
	r.get(t, "/api/v1/assistant/wiring/trace", &page)
	if len(page.Items) != 10 || page.Items[0].Seq != 25 || page.Items[9].Seq != 16 || page.NextCursor == "" ||
		page.Coverage.EarliestSeq != 1 || page.Coverage.NewestSeq != 25 || page.Coverage.StartedAt.IsZero() {
		t.Fatalf("first: %+v", page)
	}
	cursor := page.NextCursor
	r.get(t, "/api/v1/assistant/wiring/trace?cursor="+cursor, &page)
	r.get(t, "/api/v1/assistant/wiring/trace?cursor="+page.NextCursor, &page)
	if len(page.Items) != 5 || page.Items[4].Seq != 1 || page.NextCursor != "" {
		t.Fatalf("last page: %+v", page)
	}
	r.get(t, "/api/v1/assistant/wiring/trace?outcome=denied&limit=5", &page)
	if len(page.Items) != 5 || page.Items[0].Outcome != "denied" || page.NextCursor == "" {
		t.Fatalf("filtered: %+v", page)
	}
	if w := r.do(t, http.MethodGet, "/api/v1/assistant/wiring/trace?cursor="+page.NextCursor, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("a cursor under other filters: %d", w.Code)
	}

	publish(600) // 625 rows: the oldest 113 are gone
	r.get(t, "/api/v1/assistant/wiring/trace", &page)
	if !page.Coverage.RingWrapped || page.Coverage.EarliestSeq != 114 || page.Coverage.NewestSeq != 625 {
		t.Fatalf("wrapped: %+v", page.Coverage)
	}
	r.get(t, "/api/v1/assistant/wiring/trace?cursor="+cursor, &page) // below seq 16: overwritten
	if len(page.Items) != 0 || !page.Coverage.ResnapshotRequired || page.Coverage.Restarted || page.NextCursor != "" {
		t.Fatalf("an old cursor: %+v", page)
	}

	restarted := newRig(t)
	restarted.clock.t = r.clock.t.Add(time.Second)
	restarted.trace = NewTrace(restarted.clock)
	restarted.d.deps.Trace = restarted.trace
	restarted.get(t, "/api/v1/assistant/wiring/trace?cursor="+cursor, &page)
	if len(page.Items) != 0 || !page.Coverage.Restarted || !page.Coverage.ResnapshotRequired || page.NextCursor != "" {
		t.Fatalf("after a restart: %+v", page)
	}
}

// big fills every collection with a hundred fixtures, the strings at the length a row may hold.
func big(r *rig) {
	long := strings.Repeat("n", 90)
	for i := range 100 {
		id := fmt.Sprintf("src%03d", i)
		health := "ready"
		if i < 15 {
			health = "error"
		}
		r.catalog.sources = append(r.catalog.sources, Source{ID: id, Name: "Source " + id, Transport: "connector",
			RunOn: "manager", Origin: "extension:demo", Health: health, Coverage: "observed"})
		for j := range 4 {
			r.catalog.tools = append(r.catalog.tools, Tool{Name: fmt.Sprintf("%s_tool%d", id, j), Source: id, Eager: j == 0, Bytes: 500})
		}
		r.rules = append(r.rules, rule(fmt.Sprintf("demo/rule-%03d", i), hookwire.PreToolCall, FromExtension,
			hookwire.HandlerConfig{Type: hookwire.Extension, ExtensionID: "demo"}))
		r.inbox.facts.Recent = append(r.inbox.facts.Recent, wiringstore.InboxRuleCount{RuleID: "rule-" + id, Source: "github",
			State: assistantwire.InboxDeliveryDelivered, Count: 3})
		r.inbox.channels = append(r.inbox.channels, Channel{Class: HTTPPush, ID: id, Title: "ci " + id, State: "enabled",
			Source: "http:" + id, Coverage: "unobserved", TrustSelfReported: true, Received: 7})
		r.computers = append(r.computers, Computer{ID: id, Name: "computer " + id, Online: i%2 == 0, LastSeen: r.clock.t})
		r.trace.Publish(assistantwire.WiringTraceRow{Domain: long, SourceID: long, Event: long, Plane: long, Stage: long,
			RuleID: long, BrickID: long, Session: long, CausationID: long, InvocationID: long, ReceiptID: long, Outcome: long,
			DurationMS: 123456, PolicyRevision: 7})
	}
	for j := range 100 {
		r.catalog.tools = append(r.catalog.tools, Tool{Name: fmt.Sprintf("persona_tool_%s_%d", long[:40], j), Source: PersonaSource,
			Eager: j%10 == 0, Asks: j%7 == 0, Bytes: 900})
	}
	at := r.clock.t
	for range runsShown {
		r.inbox.runs = append(r.inbox.runs, assistantwire.InboxDeliverySummary{RuleID: long, ItemID: long, Version: long,
			RunID: long, State: "failed", Reason: long, Outcome: long + long, Ref: long, Error: long + long, NotBefore: at,
			CreatedAt: at, FinishedAt: &at})
	}
	r.rules[0].Config.Handler = hookwire.HandlerConfig{Type: hookwire.Command, Command: []string{"/usr/bin/demo", long},
		Decision: hookwire.Decision{Reason: strings.Repeat("r", 4000)}}
	r.rules[0].Config.Match = hookwire.Matcher{ToolNames: slices.Repeat([]string{long}, 80)}
}

// A first read holds 16 KB at most, an opened row 32 KB and a trace page 12 KB, with a hundred of everything.
func TestPayloadsAreBounded(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	big(r)
	measure := func(target string, most int) []byte {
		t.Helper()
		w := r.do(t, http.MethodGet, target, "")
		if w.Code != http.StatusOK || w.Body.Len() > most {
			t.Errorf("%s: %d, %d bytes (at most %d)", target, w.Code, w.Body.Len(), most)
		}
		t.Logf("%s: %d bytes", target, w.Body.Len())
		return w.Body.Bytes()
	}
	for _, section := range []string{"tools", "hooks", "inbox"} {
		measure("/api/v1/assistant/wiring?section="+section, 16<<10)
	}
	for _, list := range []string{"roles", "nodes", "channels"} {
		section := map[string]string{"roles": "tools", "nodes": "tools", "channels": "inbox"}[list]
		measure("/api/v1/assistant/wiring?section="+section+"&list="+list, 16<<10)
	}
	measure("/api/v1/assistant/wiring/trace", 12<<10)
	for _, id := range []string{rowID(sourceRow, PersonaSource), rowID(hookRow, "demo/rule-000"), rowID(flowRow, "rule-src000")} {
		measure("/api/v1/assistant/wiring/bricks/"+id+"?include_lazy=1", 32<<10)
	}
	var brick assistantwire.WiringBrick
	r.get(t, "/api/v1/assistant/wiring/bricks/"+rowID(hookRow, "demo/rule-000"), &brick)
	if !brick.Hook.DeclarationTruncated || strings.Contains(brick.Hook.RawDeclaration, strings.Repeat("n", 90)+`"`) && strings.Contains(brick.Hook.RawDeclaration, `"/usr/bin/demo"`) {
		t.Fatalf("declaration: %+v", brick.Hook)
	}
	if r.store.writes != 0 {
		t.Fatalf("reads wrote %d times", r.store.writes)
	}
}

// The declaration shown is the allowlisted part: a command's program and no argument, a URL's host and no path.
func TestAnOpenedRuleShowsNoArgumentsOrPaths(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.rules = []Rule{
		rule("triage", hookwire.InboxReceived, FromFile, hookwire.HandlerConfig{Type: hookwire.Agent, Target: &hookwire.AgentTargetConfig{Kind: "agent", Machine: "server", Cwd: "/opt/demo", Title: "Alert triage", Prompt: "instructions", ReuseKey: "private"}}),
		rule("script", hookwire.PreToolCall, FromFile, hookwire.HandlerConfig{Type: hookwire.Command,
			Command: []string{"/opt/demo/bin/check", "--token", "s3cret"}}),
		rule("web", hookwire.PreToolCall, FromFile, hookwire.HandlerConfig{Type: hookwire.HTTP,
			URL: "https://user:pw@hooks.example.com/path?token=s3cret", SecretRef: "audit_key"}),
	}
	for _, c := range []struct{ rule, has, hasNot string }{
		{"triage", `"Alert triage"`, "instructions"}, {"script", `"check"`, "s3cret"}, {"web", `"https://hooks.example.com"`, "s3cret"},
	} {
		var brick assistantwire.WiringBrick
		r.get(t, "/api/v1/assistant/wiring/bricks/"+rowID(hookRow, c.rule), &brick)
		if !strings.Contains(brick.Hook.RawDeclaration, c.has) || strings.Contains(brick.Hook.RawDeclaration, c.hasNot) ||
			strings.Contains(brick.Hook.RawDeclaration, "pw@") || strings.Contains(brick.Hook.RawDeclaration, "/opt/demo") {
			t.Fatalf("%s: %s", c.rule, brick.Hook.RawDeclaration)
		}
	}
}

// A source with more tools than a page says how many it has in all, the folded ones apart.
func TestASourceSaysHowManyToolsItHas(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.catalog.sources = []Source{{ID: "demo", Name: "Demo", Transport: "connector", RunOn: "manager", Health: "ready"}}
	for i := range 25 {
		r.catalog.tools = append(r.catalog.tools, Tool{Name: fmt.Sprintf("demo_%02d", i), Source: "demo", Eager: true, Bytes: 10})
	}
	r.catalog.tools = append(r.catalog.tools, Tool{Name: "demo_more", Source: "demo", Bytes: 10})
	var brick assistantwire.WiringBrick
	r.get(t, "/api/v1/assistant/wiring/bricks/"+rowID(sourceRow, "demo")+"?page=2", &brick)
	if tools := brick.Tools; len(tools.Items) != 5 || tools.TotalPages != 2 || tools.Total != 25 || tools.FoldedLazyCount != 1 {
		t.Fatalf("%+v", tools)
	}
}

// Five rows stand on one page, twenty and a hundred go ten to a page; the exceptions lead on the same allowance, each
// row once, and a cursor walks them all.
func TestPagesOfFiveTwentyAndAHundred(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ n, exceptions, pages, first int }{{5, 1, 1, 5}, {12, 0, 1, 12}, {20, 3, 2, 10}, {100, 15, 10, 10}} {
		r := newRig(t)
		for i := range c.n {
			state := "enabled"
			if i < c.exceptions {
				state = "read_error"
			}
			r.inbox.channels = append(r.inbox.channels, Channel{Class: Connectors, ID: fmt.Sprintf("c%03d", i),
				Title: fmt.Sprintf("Connector %03d", i), State: state})
		}
		seen := map[string]int{}
		cursor, pages := "", 0
		for {
			out := r.read(t, "section=inbox&list=channels&cursor="+cursor)
			list := out.List
			pages++
			if pages == 1 && (len(list.Exceptions)+len(list.Items) != c.first || list.TotalPages != c.pages ||
				list.Counts.Total != c.n || list.Counts.Exceptions+list.Counts.Regular+list.Counts.Inactive != c.n) {
				t.Fatalf("%d: %+v", c.n, list)
			}
			if len(list.Exceptions)+len(list.Items) > 12 || pages > 1 && list.Page != pages {
				t.Fatalf("%d page %d: %d rows, page %d", c.n, pages, len(list.Exceptions)+len(list.Items), list.Page)
			}
			// Exceptions lead: none may follow a regular row.
			if len(list.Exceptions) > 0 && len(seen) > 0 && seen["regular"] > 0 {
				t.Fatalf("%d: an exception after the regular rows", c.n)
			}
			for _, row := range list.Exceptions {
				seen[row.ID]++
			}
			for _, row := range list.Items {
				seen[row.ID]++
				seen["regular"]++
			}
			if !list.HasMore {
				break
			}
			cursor = list.NextCursor
		}
		delete(seen, "regular")
		if len(seen) != c.n || pages != c.pages {
			t.Fatalf("%d: %d rows over %d pages", c.n, len(seen), pages)
		}
		for id, times := range seen {
			if times != 1 {
				t.Fatalf("%d: %s %d times", c.n, id, times)
			}
		}
		// A cursor made for other filters starts over, and says so.
		if c.pages > 1 {
			out := r.read(t, "section=inbox&list=channels&class=connectors&cursor="+cursor)
			if !out.List.Reset || out.List.Page != 1 {
				t.Fatalf("%d: %+v", c.n, out.List)
			}
		}
	}
}

// A source turned off folds away; the inactive ones are listed on their own.
func TestWhatIsOffFoldsAway(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.inbox.channels = []Channel{{Class: Connectors, ID: "a", Title: "A", State: "enabled"}, {Class: Connectors, ID: "b", Title: "B", State: "disabled"}}
	out := r.read(t, "section=inbox&list=channels")
	if len(out.List.Items) != 1 || out.List.Counts.Inactive != 1 || out.List.Counts.Total != 2 {
		t.Fatalf("%+v", out.List)
	}
	if out = r.read(t, "section=inbox&list=channels&status=inactive"); len(out.List.Items) != 1 || out.List.Items[0].Title != "B" {
		t.Fatalf("%+v", out.List)
	}
}

// The inbox section carries the flow as the Inbox counts it, the rules with their sources cross-filtered, and the ways in
// beside them when both fit one page.
func TestTheInboxSection(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.inbox.flow = assistantwire.InboxFlowSnapshot{Received: 4, Delivered: 2, Attention: 1, Muted: 1}
	r.inbox.facts = wiringstore.InboxFacts{
		Recent: []wiringstore.InboxRuleCount{{RuleID: "filter", Source: "github", State: "skipped", Reason: "gate_archived", Count: 9},
			{RuleID: assistantwire.InboxRuleDeliverToMain, Source: "http:ci", State: "delivered", Count: 2}},
		Open:   []wiringstore.InboxRuleCount{{RuleID: assistantwire.InboxRuleDeliverToMain, Source: "http:ci", State: "uncertain", Count: 1}},
		Paused: []wiringstore.InboxPausedRule{{RuleID: "digest", By: "owner"}},
	}
	r.inbox.channels = []Channel{{Class: HTTPPush, ID: "ci", Title: "ci", State: "enabled", Source: "http:ci"},
		{Class: Connectors, ID: "github", Title: "GitHub", State: "unauthenticated", Source: "github"}}
	out := r.read(t, "section=inbox")
	in := out.Inbox
	if in.Flow.Received != 4 || *in.UncertainOpen != 1 || in.SettledDays != 30 || in.AttentionDays != 90 ||
		in.Coverage.Flow != "observed" || len(in.Flows) != 3 || len(in.Channels) != 2 || in.Groups[2].Count != 1 ||
		in.Groups[1].Attention != 1 || in.Groups[2].Attention != 0 {
		t.Fatalf("%+v", in)
	}
	if in.Flows[0].RuleID != assistantwire.InboxRuleDeliverToMain || in.Flows[0].Partition != "exception" || in.Flows[0].Uncertain != 1 {
		t.Fatalf("the exception leads: %+v %+v", in.Flows[0], in.Flows[0].WiringFlowFacts)
	}
	byRule := map[string]assistantwire.WiringRow{}
	for _, f := range in.Flows {
		byRule[f.RuleID] = f
	}
	if byRule["filter"].Group != "gate" || byRule["filter"].Gated != 9 || byRule["digest"].State != "paused" {
		t.Fatalf("%+v %+v", byRule["filter"].WiringFlowFacts, byRule["digest"])
	}
	for _, c := range in.Channels {
		if c.RulesCount != 1 {
			t.Fatalf("%s: %d rules", c.Title, c.RulesCount)
		}
	}
	out = r.read(t, "section=inbox&source=github")
	if len(out.Inbox.Flows) != 1 || out.Inbox.Flows[0].RuleID != "filter" || out.Inbox.Source != "github" {
		t.Fatalf("cross filter: %+v", out.Inbox.Flows)
	}
	var brick assistantwire.WiringBrick
	r.inbox.runs = []assistantwire.InboxDeliverySummary{{RuleID: "filter", RunID: "r1", State: "failed", Error: "dial tcp demo.example.com: refused",
		Outcome: "see https://example.com/secret"}}
	r.get(t, "/api/v1/assistant/wiring/bricks/"+rowID(flowRow, "filter"), &brick)
	if len(brick.Flow.Runs) != 1 || brick.Row.RuleID != "filter" || brick.Flow.Runs[0].Error != "" || brick.Flow.Runs[0].Outcome != "" {
		t.Fatalf("%+v", brick)
	}
}

// What the header cannot know stays unknown: no computers port is not zero offline; no breaker is not zero tripped.
func TestAlertsWithoutEvidenceAreUnknown(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	out := r.read(t, "")
	if out.Alerts.TrippedHooks != nil || out.Alerts.OfflineNodes == nil || *out.Alerts.OfflineNodes != 0 ||
		out.Rules.Coverage != "unobserved" || !slices.Equal(out.Floor, []string{"persona_settings"}) {
		t.Fatalf("%+v %+v %v", out.Alerts, out.Rules, out.Floor)
	}
	if _, err := r.store.SetExtensionBrickPaused(t.Context(), managerstore.BrickHook, "demo/x", true, "breaker", "failed"); err != nil {
		t.Fatal(err)
	}
	r.rules = []Rule{rule("demo/x", hookwire.PreToolCall, FromExtension, hookwire.HandlerConfig{Type: hookwire.Extension})}
	out = r.read(t, "section=hooks")
	if *out.Alerts.TrippedHooks != 1 || out.List.Exceptions[0].State != "tripped" || out.List.Exceptions[0].ExceptionReason != assistantwire.WiringAlertTripped {
		t.Fatalf("%+v %+v", out.Alerts, out.List)
	}
}

// Counters come from what the ring recorded; a rule it never saw has none rather than zero.
func TestHookCountersAreLowerBoundsFromTheRing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.rules = []Rule{rule("seen", hookwire.PreToolCall, FromExtension, hookwire.HandlerConfig{Type: hookwire.Extension}),
		rule("unseen", hookwire.PreToolCall, FromFile, deny())}
	for _, o := range []string{"denied", "passed"} {
		r.trace.Publish(assistantwire.WiringTraceRow{Domain: "hook", RuleID: "seen", Stage: "run", Outcome: o})
	}
	out := r.read(t, "section=hooks")
	byRule := map[string]assistantwire.WiringRow{}
	for _, row := range out.List.Items {
		byRule[row.RuleID] = row
	}
	seen, unseen := byRule["seen"], byRule["unseen"]
	if *seen.HitsSinceStart != 2 || *seen.RunsSinceStart != 2 || *seen.BlockedSinceStart != 1 || seen.Coverage != "partial" ||
		seen.CounterWindow != "since_start" || unseen.HitsSinceStart != nil || unseen.Coverage != "unobserved" {
		t.Fatalf("%+v %+v", seen.WiringHookFacts, unseen.WiringHookFacts)
	}
	if out.Hooks.PhaseCounts["tools"] != 2 || out.Hooks.PhaseCounts["all"] != 2 || out.Hooks.PhaseCounts["task"] != 0 {
		t.Fatalf("%v", out.Hooks.PhaseCounts)
	}
}

func TestBadRequests(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	for _, q := range []string{"section=x", "list=channels", "kind=x", "phase=x", "class=x", "status=x", "page=0", "limit=-1",
		"role=nope"} {
		if w := r.do(t, http.MethodGet, "/api/v1/assistant/wiring?"+q, ""); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, w.Code)
		}
	}
	for _, id := range []string{"x", "s_", "s_!!", rowID("z", "a"), rowID(sourceRow, "nothing")} {
		if w := r.do(t, http.MethodGet, "/api/v1/assistant/wiring/bricks/"+id, ""); w.Code != http.StatusNotFound {
			t.Errorf("brick %s: %d", id, w.Code)
		}
	}
}

// The hook files are read as the hooks read them: a broken one is told and left out.
func TestFileRules(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, body := range map[string]string{"a.json": `{"version":1,"hooks":[{"id":"a","event":"PreToolCall","handler":{"type":"declarative","action":"deny"}}]}`,
		"b.json": `{"version":2,"hooks":[]}`, "c.txt": "x"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rules, err := FileRules(dir)
	if len(rules) != 1 || rules[0].Origin != "hooks/a.json" || rules[0].From != FromFile || err == nil || !strings.Contains(err.Error(), "b.json") {
		t.Fatalf("%+v %v", rules, err)
	}
	if rules, err := FileRules(filepath.Join(dir, "none")); rules != nil || err != nil {
		t.Fatalf("no folder: %+v %v", rules, err)
	}
}

// A rule the breaker stopped says whether it still refuses (it fails closed), and a dry run answers as it does.
func TestATrippedGate(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := t.Context()
	body := `{"id":"guard","event":"PreToolCall","handler":{"type":"command","command":["/bin/guard"]},"meta":{"title":"Guard pushes"}}`
	if _, err := r.store.CommitExtensionBrick(ctx, managerstore.BrickHook, "guard", body, 0); err != nil {
		t.Fatal(err)
	}
	if ok, err := r.store.PauseExtensionBrick(ctx, managerstore.BrickHook, "guard", "breaker", "failed five times", 1); err != nil || !ok {
		t.Fatal(ok, err)
	}
	row := r.read(t, "section=hooks").List.Exceptions[0]
	if row.State != "tripped" || !row.Paused || !row.Closed || row.Title != "Guard pushes" || !row.Pausable {
		t.Fatalf("%+v %+v", row, row.WiringHookFacts)
	}
	var out assistantwire.WiringDryRun
	w := r.do(t, http.MethodPost, "/api/v1/assistant/wiring/dry-run", `{"event":"PreToolCall","tool_name":"Bash"}`)
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Matches) != 1 || out.Matches[0].Paused || out.Matches[0].Action != "deny" {
		t.Fatalf("%s", w.Body)
	}
	// Under the brake it holds nothing back; the owner's own pause lifts it.
	r.pause(t, "all_hooks", "", true, http.StatusOK)
	if row = r.read(t, "section=hooks").List.Exceptions[0]; row.State != "tripped" || row.Closed {
		t.Fatalf("braked: %+v %+v", row, row.WiringHookFacts)
	}
	r.pause(t, "all_hooks", "", false, http.StatusOK)
	r.pause(t, "hook", row.ID, true, http.StatusOK)
	if row = r.read(t, "section=hooks").List.Items[0]; row.State != "paused" || row.Closed {
		t.Fatalf("%+v", row)
	}
}

// A breaker that trips a hook file's rule keeps nothing in the store; it still shows, counts and answers as tripped.
func TestABreakerTripInThisProcess(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.rules = []Rule{{Config: hookwire.RuleConfig{ID: "scan", Event: hookwire.PreToolCall,
		Handler: hookwire.HandlerConfig{Type: hookwire.Command, Command: []string{"/bin/scan"}}}, From: FromFile, Origin: "hooks/a.json",
		Tripped: "it failed 5 times in a row"}}
	out := r.read(t, "section=hooks")
	row := out.List.Exceptions[0]
	if row.State != "tripped" || !row.Closed || row.Pausable || out.Alerts.TrippedHooks == nil || *out.Alerts.TrippedHooks != 1 {
		t.Fatalf("%+v %+v", row, out.Alerts)
	}
	var dry assistantwire.WiringDryRun
	w := r.do(t, http.MethodPost, "/api/v1/assistant/wiring/dry-run", `{"event":"PreToolCall","tool_name":"Bash"}`)
	if err := json.Unmarshal(w.Body.Bytes(), &dry); err != nil || len(dry.Matches) != 1 || dry.Matches[0].Action != "deny" {
		t.Fatalf("%s", w.Body)
	}
}

// A rule switched off where it is declared folds away with the other rules that are off.
func TestARuleSwitchedOff(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	off := false
	x := rule("quiet", hookwire.PreToolCall, FromFile, deny())
	x.Config.Enabled = &off
	r.rules = []Rule{x, rule("live", hookwire.PreToolCall, FromFile, deny())}
	out := r.read(t, "section=hooks")
	if len(out.List.Items) != 1 || out.List.Counts.Inactive != 1 {
		t.Fatalf("%+v", out.List)
	}
	// the phase chips count the rules listed, not the folded ones
	if out.Hooks.PhaseCounts["all"] != 1 || out.Hooks.PhaseCounts["tools"] != 1 {
		t.Fatalf("%v", out.Hooks.PhaseCounts)
	}
	if got := r.read(t, "section=hooks&status=inactive").List.Items; len(got) != 1 || got[0].State != "disabled" || got[0].Enabled {
		t.Fatalf("%+v", got)
	}
}

// Default eager tools folded behind persona_call stay calm without raising overflow_roles; only owner-pinned eager tools
// pushed out on an active capped launcher raise the alert and appear in role.Overflow.
func TestOverflowDistinguishesAutoFoldingFromPinnedTools(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.catalog.budgetApplies = true
	r.catalog.sources = []Source{{ID: "demo", Name: "Demo", Transport: "streamable-http", RunOn: "manager", Health: "ready", Coverage: "observed"}}
	r.catalog.tools = []Tool{
		{Name: "todo_update", Source: PersonaSource, Eager: true, Bytes: 12000},
		{Name: "agent_archive", Source: PersonaSource, Eager: true, Bytes: 8000},
		{Name: "demo_lazy", Source: "demo", Eager: false, Override: true, Bytes: 500},
		{Name: "demo_off", Source: "demo", Off: true, Override: true, Bytes: 500},
	}
	r.catalog.overflow = []string{"todo_update", "agent_archive", "demo_lazy", "demo_off"}

	// Case 1: only default eager tools overflow (non-eager/off overrides never count) -> 0 overflow alerts, empty role.Overflow.
	out := r.read(t, "section=tools&kind=main")
	role := out.Tools.Roles[0]
	if out.Alerts.OverflowRoles == nil || *out.Alerts.OverflowRoles != 0 {
		t.Fatalf("auto-fold raised alert: %+v", out.Alerts)
	}
	if slices.ContainsFunc(out.Exceptions, func(e assistantwire.WiringAlertGroup) bool { return e.Kind == assistantwire.WiringAlertOverflow }) {
		t.Fatalf("auto-fold added exception: %+v", out.Exceptions)
	}
	if role.Overflow == nil || len(role.Overflow) != 0 || role.OverflowCount != 4 {
		t.Fatalf("auto-fold role summary: %+v", role)
	}
	roles := r.read(t, "section=tools&list=roles")
	if len(roles.List.Exceptions) != 0 {
		t.Fatalf("auto-fold role marked exception: %+v", roles.List.Exceptions)
	}
	var brick assistantwire.WiringBrick
	r.get(t, "/api/v1/assistant/wiring/bricks/"+rowID(sourceRow, PersonaSource), &brick)
	byName := map[string]assistantwire.WiringTool{}
	for _, tool := range brick.Tools.Items {
		byName[tool.Name] = tool
	}
	if !byName["todo_update"].Overflow || byName["todo_update"].Override || byName["todo_update"].Exposure != "eager" {
		t.Fatalf("auto-fold tool row: %+v", byName["todo_update"])
	}
	r.get(t, "/api/v1/assistant/wiring/bricks/"+rowID(sourceRow, "demo")+"?include_lazy=1", &brick)
	for _, tool := range brick.Tools.Items {
		if tool.Overflow {
			t.Fatalf("non-eager/off tool marked overflow: %+v", tool)
		}
	}

	// Case 2: owner pins two eager tools that overflow alongside default auto-folded tools -> alert fires and names only pinned tools.
	r.catalog.tools = append(r.catalog.tools,
		Tool{Name: "demo_search", Source: "demo", Eager: true, Override: true, Bytes: 2400},
		Tool{Name: "demo_write", Source: "demo", Eager: true, Override: true, Bytes: 1800},
		Tool{Name: "demo_regular", Source: "demo", Eager: true, Bytes: 600},
	)
	r.catalog.overflow = []string{"todo_update", "demo_search", "demo_write"}

	out = r.read(t, "section=tools&kind=main")
	role = out.Tools.Roles[0]
	if *out.Alerts.OverflowRoles != 1 {
		t.Fatalf("pinned overflow alert count: %+v", out.Alerts)
	}
	if !slices.ContainsFunc(out.Exceptions, func(e assistantwire.WiringAlertGroup) bool {
		return e.Kind == assistantwire.WiringAlertOverflow && e.Count == 1
	}) {
		t.Fatalf("pinned overflow missing exception: %+v", out.Exceptions)
	}
	if !slices.Equal(role.Overflow, []string{"demo_search", "demo_write"}) || role.OverflowCount != 3 {
		t.Fatalf("pinned overflow role summary: %+v", role)
	}
	roles = r.read(t, "section=tools&list=roles")
	if len(roles.List.Exceptions) != 1 || roles.List.Exceptions[0].State != "overflow" ||
		roles.List.Exceptions[0].ExceptionReason != assistantwire.WiringAlertOverflow ||
		roles.List.Exceptions[0].OverflowCount != 3 {
		t.Fatalf("pinned overflow role row: %+v", roles.List.Exceptions)
	}
	// Pinned overflow tools sort before non-pinned eager tools inside a source's detail list.
	r.get(t, "/api/v1/assistant/wiring/bricks/"+rowID(sourceRow, "demo"), &brick)
	if len(brick.Tools.Items) < 3 || brick.Tools.Items[0].Name != "demo_search" || brick.Tools.Items[1].Name != "demo_write" ||
		!brick.Tools.Items[0].Overflow || !brick.Tools.Items[0].Override {
		t.Fatalf("pinned overflow ordering: %+v", brick.Tools.Items)
	}

	// Case 3: when BudgetApplies is false (Claude/Codex), pinned names stay reported for Antigravity info but raise no alert.
	r.catalog.budgetApplies = false
	out = r.read(t, "section=tools&kind=main")
	if *out.Alerts.OverflowRoles != 0 || slices.ContainsFunc(out.Exceptions, func(e assistantwire.WiringAlertGroup) bool {
		return e.Kind == assistantwire.WiringAlertOverflow
	}) {
		t.Fatalf("inactive budget raised alert: %+v %+v", out.Alerts, out.Exceptions)
	}
	if !slices.Equal(out.Tools.Roles[0].Overflow, []string{"demo_search", "demo_write"}) || out.Tools.Roles[0].OverflowCount != 3 {
		t.Fatalf("inactive budget role summary: %+v", out.Tools.Roles[0])
	}

	// Case 4: more than overflowNames pinned overflow tools stay bounded at overflowNames.
	r.catalog.budgetApplies = true
	r.catalog.overflow = nil
	for i := range overflowNames + 3 {
		name := fmt.Sprintf("demo_pin_%02d", i)
		r.catalog.tools = append(r.catalog.tools, Tool{Name: name, Source: "demo", Eager: true, Override: true, Bytes: 1000})
		r.catalog.overflow = append(r.catalog.overflow, name)
	}
	out = r.read(t, "section=tools&kind=main")
	if len(out.Tools.Roles[0].Overflow) != overflowNames || out.Tools.Roles[0].OverflowCount != overflowNames+3 {
		t.Fatalf("capped pinned overflow: %d / %d", len(out.Tools.Roles[0].Overflow), out.Tools.Roles[0].OverflowCount)
	}
}

// Down tool sources keep their row-level exception partition and health without emitting a redundant top-level
// source_error summary alert, while cross-section alerts (such as offline computers) still appear.
func TestSourceDownStaysOnRowWithoutTopLevelAlert(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.catalog.sources = []Source{
		{ID: "github", Name: "GitHub", Transport: "connector", RunOn: "manager", Origin: "builtin", Health: "unauthenticated", Coverage: "observed"},
		{ID: "broken", Name: "Broken MCP", Transport: "streamable-http", RunOn: "manager", Origin: "store", Health: "error", Coverage: "observed"},
		{ID: "demo", Name: "Demo", Transport: "connector", RunOn: "manager", Origin: "builtin", Health: "ready", Coverage: "observed"},
	}
	r.catalog.tools = []Tool{{Name: "demo_read", Source: "demo", Eager: true, Bytes: 100}}
	r.computers = []Computer{{ID: "m1", Name: "devbox", Online: true}, {ID: "m2", Name: "laptop", Online: false, LastSeen: r.clock.t.Add(-time.Hour)}}

	out := r.read(t, "section=tools&kind=main")
	if slices.ContainsFunc(out.Exceptions, func(e assistantwire.WiringAlertGroup) bool { return e.Kind == assistantwire.WiringAlertSourceDown }) {
		t.Fatalf("down sources emitted redundant top-level exception: %+v", out.Exceptions)
	}
	if !slices.ContainsFunc(out.Exceptions, func(e assistantwire.WiringAlertGroup) bool {
		return e.Kind == assistantwire.WiringAlertOffline && e.Count == 1
	}) {
		t.Fatalf("expected offline_nodes alert to remain: %+v", out.Exceptions)
	}
	byServer := map[string]assistantwire.WiringRow{}
	for _, row := range out.Tools.Roles[0].ServerSummaries {
		byServer[row.ServerID] = row
	}
	for _, c := range []struct{ id, health string }{{"github", "unauthenticated"}, {"broken", "error"}} {
		row, ok := byServer[c.id]
		if !ok || row.Partition != assistantwire.WiringException || row.ExceptionReason != assistantwire.WiringAlertSourceDown || row.Health != c.health || row.State != c.health {
			t.Fatalf("down source row %s: ok=%v %+v %+v", c.id, ok, row, row.WiringSourceFacts)
		}
	}
	if demo, ok := byServer["demo"]; !ok || demo.Partition != assistantwire.WiringRegular || demo.ExceptionReason != "" || demo.Health != "ready" {
		t.Fatalf("healthy source row demo: ok=%v %+v %+v", ok, demo, demo.WiringSourceFacts)
	}
	if out.List.Counts.Exceptions != 2 {
		t.Fatalf("expected 2 down source exception rows, got %+v", out.List.Counts)
	}
}
