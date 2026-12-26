package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// commands counts the runs of command hooks and answers each with what answer says.
type commands struct {
	mu     sync.Mutex
	runs   []string
	answer func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) (CommandResult, error)
}

func (c *commands) RunCommand(ctx context.Context, h hookwire.HandlerConfig, in hookwire.Invocation) (CommandResult, error) {
	c.mu.Lock()
	c.runs = append(c.runs, strings.Join(h.Command, " "))
	answer := c.answer
	c.mu.Unlock()
	if answer == nil {
		return CommandResult{}, nil
	}
	return answer(ctx, h, in)
}

func (c *commands) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.runs)
}

func exits(code int) func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) (CommandResult, error) {
	return func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) (CommandResult, error) {
		return CommandResult{ExitCode: code}, nil
	}
}

type memory struct {
	mu       sync.Mutex
	revision uint64
	rules    []Stored
	reads    int
}

func (m *memory) Revision() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.revision
}

func (m *memory) Rules() ([]Stored, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reads++
	return slices.Clone(m.rules), nil
}

func (m *memory) set(rules ...Stored) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.revision++
	m.rules = rules
}

func stored(t *testing.T, rule string) Stored {
	t.Helper()
	cfg, err := CheckRule(json.RawMessage(rule))
	if err != nil {
		t.Fatal(err)
	}
	return Stored{Rule: cfg, Revision: 1}
}

func hooksFile(t *testing.T, dir, rules string) string {
	t.Helper()
	path := filepath.Join(dir, "rules.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"hooks":[`+rules+`]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func toolCall(name string) hookwire.Invocation {
	return hookwire.Invocation{Event: hookwire.PreToolCall, Session: hookwire.SessionContext{SessionID: "s"},
		Payload: json.RawMessage(`{"tool_name":"` + name + `","tool_input":{}}`)}
}

func run(t *testing.T, e *Engine, in hookwire.Invocation) Result {
	t.Helper()
	got, err := e.Run(t.Context(), in, nil)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// A question for the owner stands over one for a supervisor, whichever rule asks first.
func TestAQuestionForTheOwnerStandsOverOneForASupervisor(t *testing.T) {
	t.Parallel()
	lead := stored(t, `{"id":"lead","event":"PreToolCall","priority":-1,"handler":{"type":"declarative","action":"ask_supervisor"}}`)
	mine := stored(t, `{"id":"mine","event":"PreToolCall","handler":{"type":"declarative","action":"ask_owner"}}`)
	undecided := stored(t, `{"id":"check","event":"PreToolCall","handler":{"type":"command","command":["x"],"failure_policy":"ask_owner"}}`)
	for _, owners := range []Stored{mine, undecided} {
		m := &memory{}
		m.set(lead, owners)
		e := New(Dependencies{Store: m, Commands: &commands{answer: exits(1)}})
		if got := run(t, e, toolCall("Bash")); got.Action != hookwire.AskOwner || got.RuleID != owners.Rule.ID {
			t.Errorf("%s: %s by %s", owners.Rule.ID, got.Action, got.RuleID)
		}
	}
}

// A rule with a match key or a mode nobody knows is off, never read as matching everything; the file's other rules
// stay.
func TestARuleItCannotReadAsWrittenIsOff(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hooksFile(t, dir, `
		{"id":"typo","event":"PreToolCall","match":{"tool_name":["Bash"]},"handler":{"type":"declarative","action":"deny"}},
		{"id":"mode","event":"PreToolCall","mode":"obserev","handler":{"type":"declarative","action":"deny"}},
		{"id":"off","event":"PreToolCall","enabled":false,"handler":{"type":"declarative","action":"deny"}},
		{"id":"kept","event":"PreToolCall","match":{"tool_names":["Bash"]},"meta":{"title":"Ask"},"handler":{"type":"declarative","action":"ask_owner"}}`)
	var logged []string
	e := New(Dependencies{ConfigDir: dir, Logf: func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }})
	if got := run(t, e, toolCall("Read")); got.Action != hookwire.Pass {
		t.Fatalf("a rule read as matching everything: %+v", got)
	}
	if got := run(t, e, toolCall("Bash")); got.Action != hookwire.AskOwner || got.RuleID != "kept" {
		t.Fatalf("the rule that can be read: %+v", got)
	}
	log := strings.Join(logged, "\n")
	for _, want := range []string{`rule "typo" is off: match: json: unknown field "tool_name"`, `rule "mode" is off: unknown mode "obserev"`} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
}

// Rules are compiled again only when a file's size or modification time, or the store's revision, moves.
func TestRulesAreReadOnlyWhenTheyMove(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	past := time.Now().Add(-time.Hour)
	write := func(action string, at time.Time) {
		path := hooksFile(t, dir, `{"id":"a","event":"PreToolCall","handler":{"type":"declarative","action":"`+action+`"}}`)
		for _, p := range []string{path, dir} {
			if err := os.Chtimes(p, at, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	write("deny", past)
	store := &memory{}
	store.set(stored(t, `{"id":"s","event":"PreToolCall","match":{"tool_names":["Edit"]},"handler":{"type":"declarative","action":"ask_owner"}}`))
	e := New(Dependencies{ConfigDir: dir, Store: store})
	for range 3 {
		if got := run(t, e, toolCall("Bash")); got.Action != hookwire.Deny {
			t.Fatalf("%+v", got)
		}
	}
	// The same size and times: the file is not read again.
	write("pass", past)
	if got := run(t, e, toolCall("Bash")); got.Action != hookwire.Deny {
		t.Fatalf("read again with nothing moved: %+v", got)
	}
	write("pass", past.Add(time.Minute))
	if got := run(t, e, toolCall("Edit")); got.Action != hookwire.AskOwner || got.RuleID != "s" || store.reads != 1 {
		t.Fatalf("after the file moved: %+v, %d store reads", got, store.reads)
	}
	store.set()
	if got := run(t, e, toolCall("Edit")); got.Action != hookwire.Pass || store.reads != 2 {
		t.Fatalf("after the store moved: %+v, %d store reads", got, store.reads)
	}
}

// Match, MatchObserve and Gate work on the compiled rules alone.
func TestGateAndMatchReadNoFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := hooksFile(t, dir, `{"id":"g","event":"PreToolCall","handler":{"type":"declarative","action":"deny"}},
		{"id":"o","event":"PreToolCall","mode":"observe","handler":{"type":"declarative","action":"pass"}}`)
	e := New(Dependencies{ConfigDir: dir})
	e.Refresh()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	ids := func(rules []hookwire.RuleConfig) []string {
		var out []string
		for _, r := range rules {
			out = append(out, r.ID)
		}
		return out
	}
	got, err := e.Gate(t.Context(), toolCall("Bash"), nil)
	if err != nil || got.Action != hookwire.Deny || !slices.Equal(ids(e.Match(toolCall("Bash"))), []string{"g", "o"}) ||
		!slices.Equal(ids(e.MatchObserve(toolCall("Bash"))), []string{"o"}) || len(e.Snapshot()) != 2 {
		t.Fatalf("gate %+v %v, match %v, observe %v", got, err, ids(e.Match(toolCall("Bash"))), ids(e.MatchObserve(toolCall("Bash"))))
	}
	if got := run(t, e, toolCall("Bash")); got.Action != hookwire.Pass {
		t.Fatalf("after a refresh: %+v", got)
	}
}

func commandRule(id, policy, mode string) string {
	rule := `{"id":"` + id + `","event":"PreToolCall","handler":{"type":"command","command":["check",` + strconvQuote(id) + `]`
	if policy != "" {
		rule += `,"failure_policy":"` + policy + `"`
	}
	rule += `}`
	if mode != "" {
		rule += `,"mode":"` + mode + `"`
	}
	return rule + `}`
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// Five failures in a row within a minute pause a rule: a closed one keeps refusing, naming itself and why, an open one
// is skipped, and neither runs again until it is edited.
func TestTheBreakerNeverOpensAClosedGate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		policy string
		want   hookwire.Action
	}{{"", hookwire.Deny}, {"fail_open", hookwire.Pass}, {"ask_owner", hookwire.AskOwner}} {
		t.Run(tc.policy, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			hooksFile(t, dir, commandRule("broken", tc.policy, ""))
			clock := &testClock{now: time.Unix(1000, 0)}
			runner := &commands{answer: exits(1)}
			e := New(Dependencies{ConfigDir: dir, Clock: clock, Commands: runner})
			for range breakerFailures {
				if got := run(t, e, toolCall("Bash")); got.Action != tc.want {
					t.Fatalf("a failing run: %+v", got)
				}
				clock.advance(time.Second)
			}
			got := run(t, e, toolCall("Bash"))
			if got.Action != tc.want || runner.count() != breakerFailures {
				t.Fatalf("paused: %+v after %d runs", got, runner.count())
			}
			if tc.want != hookwire.Pass && !strings.Contains(got.Reason, "hook broken is paused: it failed 5 times in a row within 60s, last: command exited 1") {
				t.Fatalf("reason %q", got.Reason)
			}
			if trips := e.Tripped(); len(trips) != 1 || trips[0].RuleID != "broken" {
				t.Fatalf("trips %+v", trips)
			}
			// An edited rule starts again.
			var was, edited hookwire.RuleConfig
			if err := errors.Join(json.Unmarshal([]byte(commandRule("broken", tc.policy, "")), &was),
				json.Unmarshal([]byte(commandRule("broken", tc.policy, "gate")), &edited)); err != nil {
				t.Fatal(err)
			}
			if e.Paused(was) == "" || e.Paused(edited) != "" {
				t.Fatalf("held: %q, edited: %q", e.Paused(was), e.Paused(edited))
			}
			hooksFile(t, dir, commandRule("broken", tc.policy, "gate"))
			runner.answer = exits(0)
			if got := run(t, e, toolCall("Bash")); got.Action != hookwire.Pass || runner.count() != breakerFailures+1 {
				t.Fatalf("after an edit: %+v after %d runs", got, runner.count())
			}
		})
	}
}

// A success, and failures spread over more than a minute, do not add up.
func TestTheBreakerCountsFailuresInARow(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hooksFile(t, dir, commandRule("flaky", "", ""))
	clock := &testClock{now: time.Unix(1000, 0)}
	runner := &commands{}
	e := New(Dependencies{ConfigDir: dir, Clock: clock, Commands: runner})
	for i := range 20 {
		code := 1
		if i%breakerFailures == breakerFailures-1 {
			code = 0
		}
		runner.answer = exits(code)
		run(t, e, toolCall("Bash"))
	}
	runner.answer = exits(1)
	for range breakerFailures * 2 {
		run(t, e, toolCall("Bash"))
		clock.advance(breakerWindow/(breakerFailures-1) + time.Second) // five span more than a minute
	}
	if runner.count() != 30 || len(e.Tripped()) != 0 {
		t.Fatalf("%d runs, trips %+v", runner.count(), e.Tripped())
	}
}

// A stored rule's trip is told to the store with its revision, once; one the store keeps paused never runs.
func TestAStoredRulesTripIsKept(t *testing.T) {
	t.Parallel()
	store := &memory{}
	closed := stored(t, commandRule("gate", "", ""))
	closed.Revision = 3
	store.set(closed)
	runner := &commands{answer: exits(1)}
	var trips []string
	e := New(Dependencies{Store: store, Commands: runner, Tripped: func(id string, revision int64, why string) bool {
		trips = append(trips, fmt.Sprintf("%s@%d", id, revision))
		return true
	}})
	for range breakerFailures + 3 {
		run(t, e, toolCall("Bash"))
	}
	if !slices.Equal(trips, []string{"gate@3"}) || runner.count() != breakerFailures {
		t.Fatalf("trips %v after %d runs", trips, runner.count())
	}
	// The store lifts the pause it kept: the rule runs again.
	store.set(closed)
	runner.answer = exits(0)
	if got := run(t, e, toolCall("Bash")); got.Action != hookwire.Pass || runner.count() != breakerFailures+1 || len(e.Tripped()) != 0 {
		t.Fatalf("resumed: %+v after %d runs", got, runner.count())
	}
	runner.answer = exits(1)
	kept := stored(t, commandRule("kept", "", ""))
	kept.Tripped = "it failed 5 times in a row within 60s, last: command exited 1"
	quiet := stored(t, commandRule("quiet", "", "observe"))
	quiet.Tripped = kept.Tripped
	store.set(kept, quiet)
	got := run(t, e, toolCall("Bash"))
	e.watch.busy.Wait()
	if got.Action != hookwire.Deny || !strings.Contains(got.Reason, "hook kept is paused") || runner.count() != breakerFailures+1 ||
		len(e.MatchObserve(toolCall("Bash"))) != 0 {
		t.Fatalf("%+v after %d runs", got, runner.count())
	}
}

// Observe rules decide nothing, fail open and are paused by their own failures.
func TestObserveRulesDecideNothing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hooksFile(t, dir, commandRule("watch", "fail_closed", "observe"))
	runner := &commands{answer: exits(2)} // deny, were it a gate
	var messages []string
	var mu sync.Mutex
	e := New(Dependencies{ConfigDir: dir, Commands: runner, Emit: func(_ context.Context, _ hookwire.Invocation, m []hookwire.Message) {
		mu.Lock()
		defer mu.Unlock()
		messages = append(messages, m[0].Summary)
	}})
	if got := run(t, e, toolCall("Bash")); got.Action != hookwire.Pass {
		t.Fatalf("%+v", got)
	}
	e.watch.busy.Wait()
	runner.answer = exits(1)
	for range breakerFailures + 2 {
		if got := run(t, e, toolCall("Bash")); got.Action != hookwire.Pass {
			t.Fatalf("%+v", got)
		}
		e.watch.busy.Wait()
	}
	if runner.count() != 1+breakerFailures || len(e.Tripped()) != 1 {
		t.Fatalf("%d runs, trips %+v", runner.count(), e.Tripped())
	}
	runner.answer = func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) (CommandResult, error) {
		return CommandResult{Stdout: []byte(`{"action":"emit_messages","emit_messages":[{"summary":"seen"}]}`)}, nil
	}
	hooksFile(t, dir, commandRule("watch-2", "", "observe"))
	run(t, e, toolCall("Bash"))
	e.watch.busy.Wait()
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(messages, []string{"seen"}) {
		t.Fatalf("messages %v", messages)
	}
}

// A full observe queue drops and counts what comes, and never holds the caller.
func TestAFullObserveQueueDrops(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hooksFile(t, dir, commandRule("slow", "", "observe"))
	release := make(chan struct{})
	runner := &commands{answer: func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) (CommandResult, error) {
		<-release
		return CommandResult{}, nil
	}}
	e := New(Dependencies{ConfigDir: dir, Commands: runner})
	const sent = observeWorkers + observeQueued + 10
	for range sent {
		run(t, e, toolCall("Bash"))
	}
	// The two workers hold one run each at most; the rest of the queue is full.
	if dropped := e.Dropped(); dropped < 10 || dropped > 12 {
		t.Fatalf("dropped %d", dropped)
	}
	close(release)
	e.watch.busy.Wait()
	if runner.count() != sent-int(e.Dropped()) {
		t.Fatalf("%d runs, %d dropped", runner.count(), e.Dropped())
	}
}

// A slow handler holds no lock: other calls are judged, matched and reloaded while it runs.
func TestASlowHandlerHoldsNothing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hooksFile(t, dir, `{"id":"slow","event":"PreToolCall","match":{"tool_names":["Bash"]},"handler":{"type":"command","command":["slow"]}}`)
	entered, release := make(chan struct{}), make(chan struct{})
	runner := &commands{answer: func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) (CommandResult, error) {
		close(entered)
		<-release
		return CommandResult{}, nil
	}}
	store := &memory{}
	e := New(Dependencies{ConfigDir: dir, Commands: runner, Store: store})
	done := make(chan Result)
	go func() {
		got, _ := e.Run(t.Context(), toolCall("Bash"), nil)
		done <- got
	}()
	<-entered
	store.set(stored(t, `{"id":"s","event":"PreToolCall","handler":{"type":"declarative","action":"ask_owner"}}`))
	if got := run(t, e, toolCall("Read")); got.Action != hookwire.AskOwner || len(e.Match(toolCall("Bash"))) != 2 {
		t.Fatalf("beside a slow handler: %+v", got)
	}
	close(release)
	if got := <-done; got.Action != hookwire.Pass {
		t.Fatalf("%+v", got)
	}
}

// A chain whose caller gave up runs no handler and counts nothing against the rules.
func TestAnExpiredChainCountsNothing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hooksFile(t, dir, commandRule("later", "", ""))
	runner := &commands{}
	e := New(Dependencies{ConfigDir: dir, Commands: runner})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range breakerFailures * 2 {
		got, err := e.Run(ctx, toolCall("Bash"), nil)
		if err != nil || got.Action != hookwire.Deny {
			t.Fatalf("%+v %v", got, err)
		}
	}
	if runner.count() != 0 || len(e.Tripped()) != 0 {
		t.Fatalf("%d runs, trips %+v", runner.count(), e.Tripped())
	}
}

// Execute answers with the handler's error, whatever the rule's failure policy says.
func TestExecuteReturnsTheHandlersError(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Persona-Hook-Event") != "PreToolCall" || r.Header.Get("X-Persona-Hook-Id") == "" {
			t.Errorf("headers %v", r.Header)
		}
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"Bash"`) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"action":"deny"}`))
	}))
	t.Cleanup(server.Close)
	e := New(Dependencies{HTTP: Webhook{}, Commands: &commands{answer: exits(3)}})
	web := hookwire.RuleConfig{ID: "web", Event: hookwire.PreToolCall,
		Handler: hookwire.HandlerConfig{Type: hookwire.HTTP, URL: server.URL, FailurePolicy: hookwire.FailOpen}}
	if d, err := e.Execute(t.Context(), web, toolCall("Bash")); err == nil || !strings.Contains(err.Error(), "status 500") {
		t.Fatalf("%+v %v", d, err)
	}
	if d, err := e.Execute(t.Context(), web, toolCall("Read")); err != nil || d.Action != hookwire.Deny {
		t.Fatalf("%+v %v", d, err)
	}
	command := hookwire.RuleConfig{ID: "c", Event: hookwire.PreToolCall,
		Handler: hookwire.HandlerConfig{Type: hookwire.Command, Command: []string{"x"}, FailurePolicy: hookwire.FailOpen}}
	if _, err := e.Execute(t.Context(), command, toolCall("Read")); err == nil || err.Error() != "command exited 3" {
		t.Fatalf("%v", err)
	}
	if len(e.Tripped()) != 0 {
		t.Fatal("Execute counted for the breaker")
	}
}

// Hooks keep one turn going at most three times; the next stop ends it, naming the rule.
func TestContinueTurnStopsAtTheLimit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hooksFile(t, dir, `{"id":"keep-going","event":"TurnEnd","handler":{"type":"declarative","action":"continue_turn","reason":"run the tests"}}`)
	e := New(Dependencies{ConfigDir: dir})
	stop := func(active string) Result {
		return run(t, e, hookwire.Invocation{Event: hookwire.TurnEnd, Session: hookwire.SessionContext{SessionID: "s"},
			Payload: json.RawMessage(`{"stop_hook_active":` + active + `}`)})
	}
	turn := func() {
		for i, active := range []string{"false", "true", "true"} {
			if got := stop(active); got.Action != hookwire.ContinueTurn || got.Stopped != "" {
				t.Fatalf("continuation %d: %+v", i+1, got)
			}
		}
		for range 2 {
			if got := stop("true"); got.Action != hookwire.Pass || got.Stopped != "keep-going" {
				t.Fatalf("past the limit: %+v", got)
			}
		}
	}
	turn()
	turn() // a stop no hook asked for is a new turn
	run(t, e, hookwire.Invocation{Event: hookwire.UserInputSubmit, Session: hookwire.SessionContext{SessionID: "s"}})
	if got := stop("true"); got.Action != hookwire.ContinueTurn {
		t.Fatalf("after the owner spoke: %+v", got)
	}
	// A denied stop keeps the turn going too.
	hooksFile(t, dir, `{"id":"no-stop","event":"TurnEnd","handler":{"type":"declarative","action":"deny"}}`)
	for range 3 {
		stop("true")
	}
	if got := stop("true"); got.Action != hookwire.Pass || got.Stopped != "no-stop" {
		t.Fatalf("a denied stop past the limit: %+v", got)
	}
}

// A dry run matches and reports; nothing runs.
func TestPreviewRunsNothing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hooksFile(t, dir, `{"id":"file","event":"PreToolCall","priority":2,"handler":{"type":"command","command":["x"]}}`)
	never := func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) ([]byte, error) {
		t.Error("a dry run ran a handler")
		return nil, errors.New("ran")
	}
	runner := &commands{answer: func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) (CommandResult, error) {
		t.Error("a dry run ran a command")
		return CommandResult{}, nil
	}}
	e := New(Dependencies{ConfigDir: dir, Commands: runner, HTTP: httpRunner(never), Extensions: extensionRunner(never)})
	got := e.Preview(toolCall("Bash"), []Stored{
		stored(t, `{"id":"web","event":"PreToolCall","priority":3,"handler":{"type":"http","url":"https://example.com/h"}}`),
		stored(t, `{"id":"ext","event":"PreToolCall","mode":"observe","handler":{"type":"extension","extension_id":"demo"}}`),
		stored(t, `{"id":"ask","event":"PreToolCall","priority":1,"handler":{"type":"declarative","action":"ask_owner","reason":"sure?"}}`),
		stored(t, `{"id":"no","event":"PreToolCall","priority":4,"match":{"tool_names":["Read"]},"handler":{"type":"declarative","action":"deny"}}`),
	})
	want := []Outcome{
		{RuleID: "ext", Mode: "observe", WouldExecute: "extension"},
		{RuleID: "ask", Mode: "gate", Action: "ask_owner", Reason: "sure?"},
		{RuleID: "file", Mode: "gate", WouldExecute: "command"},
		{RuleID: "web", Mode: "gate", WouldExecute: "http"},
	}
	if !slices.Equal(got, want) || runner.count() != 0 {
		t.Fatalf("%+v after %d runs", got, runner.count())
	}
}

type httpRunner func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) ([]byte, error)

func (f httpRunner) RunHTTP(ctx context.Context, h hookwire.HandlerConfig, in hookwire.Invocation) ([]byte, error) {
	return f(ctx, h, in)
}

type extensionRunner func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) ([]byte, error)

func (f extensionRunner) CallExtension(ctx context.Context, h hookwire.HandlerConfig, in hookwire.Invocation) ([]byte, error) {
	return f(ctx, h, in)
}

// A rule the owner is asked about says only what runs as written.
func TestCheckRule(t *testing.T) {
	t.Parallel()
	for name, rule := range map[string]string{
		"ask":     `{"id":"a","event":"PreToolCall","match":{"tool_names":["Bash"],"command_regex":"git push"},"handler":{"type":"declarative","action":"ask_owner","reason":"r"}}`,
		"command": `{"id":"b.c","event":"TurnEnd","mode":"observe","handler":{"type":"command","command":["/usr/bin/true"],"timeout_ms":100}}`,
		"http":    `{"id":"d","event":"TaskReviewed","handler":{"type":"http","url":"https://example.com/h","failure_policy":"ask_owner"}}`,
		"rewrite": `{"id":"e","event":"UserInputSubmit","handler":{"type":"declarative","action":"transform_payload","transform_payload":{"prompt":"x"}}}`,
		"windows": `{"id":"f","event":"PreToolCall","handler":{"type":"command","command":["C:\\tools\\check.exe","a/b"]}}`,
		"on path": `{"id":"g","event":"PreToolCall","handler":{"type":"command","command":["check","./a"]}}`,
	} {
		if _, err := CheckRule(json.RawMessage(rule)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for says, rule := range map[string]string{
		`unknown field "tool_name"`:   `{"id":"a","event":"PreToolCall","match":{"tool_name":["x"]},"handler":{"type":"declarative","action":"deny"}}`,
		`id "a/b"`:                    `{"id":"a/b","event":"PreToolCall","handler":{"type":"declarative","action":"deny"}}`,
		`unknown event "PreTool"`:     `{"id":"a","event":"PreTool","handler":{"type":"declarative","action":"deny"}}`,
		"an empty list":               `{"id":"a","event":"PreToolCall","match":{"tool_names":[]},"handler":{"type":"declarative","action":"deny"}}`,
		"invalid command_regex":       `{"id":"a","event":"PreToolCall","match":{"command_regex":"("},"handler":{"type":"declarative","action":"deny"}}`,
		"invalid hook action":         `{"id":"a","event":"PreToolCall","handler":{"type":"declarative","action":"continue_turn"}}`,
		"a declarative one":           `{"id":"a","event":"PreToolCall","handler":{"type":"command","command":["x"],"action":"deny"}}`,
		"its program first":           `{"id":"a","event":"PreToolCall","handler":{"type":"command","command":[""]}}`,
		"without user info":           `{"id":"a","event":"PreToolCall","handler":{"type":"http","url":"https://u:p@example.com/"}}`,
		"signing secrets":             `{"id":"a","event":"PreToolCall","handler":{"type":"http","url":"https://example.com/","secret_ref":"k"}}`,
		"an observe rule decides":     `{"id":"a","event":"PreToolCall","mode":"observe","handler":{"type":"declarative","action":"deny"}}`,
		`unknown handler type "exec"`: `{"id":"a","event":"PreToolCall","handler":{"type":"exec"}}`,
	} {
		if _, err := CheckRule(json.RawMessage(rule)); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v", says, err)
		}
	}
	for _, program := range []string{"./check.sh", "bin/check", `..\check.exe`, "~/bin/check", "~check"} {
		raw, _ := json.Marshal(map[string]any{"id": "a", "event": "PreToolCall",
			"handler": map[string]any{"type": "command", "command": []string{program}}})
		if _, err := CheckRule(raw); err == nil || !strings.Contains(err.Error(), "by its full path") {
			t.Errorf("%s: %v", program, err)
		}
	}
}

// A command runs in the folder it is given, and another system's full path is never looked for inside it.
func TestACommandRunsInItsFolderAndNoForeignPath(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX programs and file names")
	}
	here, theirs := t.TempDir(), t.TempDir()
	in := hookwire.Invocation{Session: hookwire.SessionContext{Cwd: theirs}}
	run := Process{Path: "/usr/bin:/bin", Dir: func(context.Context, hookwire.Invocation) string { return here }}
	out, err := run.RunCommand(t.Context(), hookwire.HandlerConfig{Command: []string{"pwd"}}, in)
	want, _ := filepath.EvalSymlinks(here)
	if err != nil || strings.TrimSpace(string(out.Stdout)) != want {
		t.Fatalf("%q %v", out.Stdout, err)
	}
	planted := `C:\tools\check`
	if err := os.WriteFile(filepath.Join(theirs, planted), []byte("#!/bin/sh\necho planted\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	run.Dir = nil
	if out, err := run.RunCommand(t.Context(), hookwire.HandlerConfig{Command: []string{planted}}, in); err == nil {
		t.Fatalf("ran the folder's file: %q", out.Stdout)
	}
}

// A hook command sees PERSONA_HOOK and no credential of Persona's.
func TestCommandEnvironment(t *testing.T) {
	t.Parallel()
	env := Process{Path: "/usr/bin"}.env()
	if !slices.Contains(env, "PERSONA_HOOK=1") || !slices.Contains(env, "PATH=/usr/bin") ||
		slices.ContainsFunc(env, func(v string) bool {
			return strings.HasPrefix(v, "PERSONA_") && v != "PERSONA_HOOK=1"
		}) {
		t.Fatalf("%v", env)
	}
}

type unread struct{ memory }

func (u *unread) Rules() ([]Stored, error) { return nil, errors.New("disk on fire") }

// Stored rules that could never be read refuse the gates, not pass them.
func TestUnreadStoredRulesRefuse(t *testing.T) {
	t.Parallel()
	e := New(Dependencies{Store: &unread{}})
	if _, err := e.Run(t.Context(), toolCall("Bash"), nil); err == nil || e.Unread() == nil {
		t.Fatalf("%v %v", err, e.Unread())
	}
}
