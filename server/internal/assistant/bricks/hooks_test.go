package bricks

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type hookRig struct {
	t     *testing.T
	h     *Hooks
	store *managerstore.Store
	cards []card
	main  bool
	home  string
	n     int
}

// nothingRuns fails the test if a hook's handler is ever run.
type nothingRuns struct{ t *testing.T }

func (r nothingRuns) RunCommand(context.Context, hookwire.HandlerConfig, hookwire.Invocation) (eval.CommandResult, error) {
	r.t.Error("a command ran")
	return eval.CommandResult{}, nil
}

func (r nothingRuns) RunHTTP(context.Context, hookwire.HandlerConfig, hookwire.Invocation) ([]byte, error) {
	r.t.Error("a request was sent")
	return nil, nil
}

func (r nothingRuns) CallExtension(context.Context, hookwire.HandlerConfig, hookwire.Invocation) ([]byte, error) {
	r.t.Error("an extension was called")
	return nil, nil
}

func newHookRig(t *testing.T) *hookRig {
	t.Helper()
	store, err := managerstore.Open(t.Context(), dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	r := &hookRig{t: t, store: store, main: true, home: t.TempDir()}
	engine := eval.New(eval.Dependencies{Commands: nothingRuns{t}, HTTP: nothingRuns{t}, Extensions: nothingRuns{t}})
	r.h = NewHooks(HookDependencies{
		Store: func() HookStore { return store },
		Main:  func(context.Context, assistantwire.ToolCall) bool { return r.main },
		Approve: func(_ context.Context, ix proto.Interaction, op approvalops.Operation) (approvalops.Outcome, error) {
			r.cards = append(r.cards, card{ix, op})
			return approvalops.Outcome{Clarifying: true, Text: approvalops.WaitingText}, nil
		},
		Preview:  engine.Preview,
		Language: func(context.Context) i18n.Lang { return i18n.En },
		Home:     r.home,
		Now:      func() time.Time { return time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC) },
		Random:   func() string { r.n++; return "n" + strings.Repeat("x", r.n) },
		Logf:     t.Logf,
	})
	return r
}

func (r *hookRig) call(args string) proto.ToolResult {
	r.t.Helper()
	return r.h.Tool(r.t.Context(), assistantwire.ToolCall{MachineID: "server", SessionID: "conv1"}, json.RawMessage(args))
}

func (r *hookRig) report(args string) hookReport {
	r.t.Helper()
	res := r.call(args)
	text := res.Content[0].Text
	var out hookReport
	if at := strings.Index(text, "{"); res.IsError || at < 0 || json.Unmarshal([]byte(text[at:]), &out) != nil {
		r.t.Fatalf("%s: %s", args, text)
	}
	return out
}

func (r *hookRig) set(rule string) hookReport {
	r.t.Helper()
	return r.report(`{"action":"set","key":"hooks","value":` + rule + `}`)
}

func (r *hookRig) rules() map[string]eval.Stored {
	r.t.Helper()
	list, err := r.h.Rules()
	if err != nil {
		r.t.Fatal(err)
	}
	out := map[string]eval.Stored{}
	for _, s := range list {
		out[s.Rule.ID] = s
	}
	return out
}

// answer resolves the last card as the owner and returns what its operation says.
func (r *hookRig) answer(allow bool) (string, error) {
	r.t.Helper()
	c := r.cards[len(r.cards)-1]
	res := proto.Resolution{Allow: &allow}
	if !allow {
		c.op.Discard(r.t.Context(), "denied")
		return "", nil
	}
	return c.op.Apply(r.t.Context(), res)
}

const (
	denyRule    = `{"id":"no-push","event":"PreToolCall","match":{"tool_names":["Bash"],"command_regex":"git push"},"handler":{"type":"declarative","action":"deny","reason":"no"}}`
	commandRule = `{"id":"audit","event":"PreToolCall","meta":{"title":"Audit calls"},"handler":{"type":"command","command":["/usr/local/bin/audit","--all"]}}`
	watchRule   = `{"id":"watch","event":"TurnEnd","mode":"observe","handler":{"type":"declarative","action":"pass"}}`
)

// A rule that only refuses is saved at once; one that runs something waits on the owner's card, and so does taking a
// guard away or changing it.
func TestHooksNarrowAtOnceAndWidenOnACard(t *testing.T) {
	r := newHookRig(t)
	if got := r.set(denyRule); !slices.Equal(got.Saved, []string{"no-push"}) || got.RevertToken == "" || len(r.cards) != 0 {
		t.Fatalf("narrowing: %+v", got)
	}
	if got := r.set(watchRule); !slices.Equal(got.Saved, []string{"watch"}) {
		t.Fatalf("%+v", got)
	}
	if got := r.set(denyRule); !got.Unchanged {
		t.Fatalf("set what is in force: %+v", got)
	}
	if res := r.call(`{"action":"set","key":"hooks","value":` + commandRule + `}`); res.IsError || res.Content[0].Text != approvalops.WaitingText {
		t.Fatalf("widening: %+v", res)
	}
	if _, in := r.rules()["audit"]; in || len(r.cards) != 1 {
		t.Fatalf("ran before the answer: %v, %d cards", r.rules(), len(r.cards))
	}
	summary := r.cards[0].ix.Summary
	for _, want := range []string{"Audit calls (audit)", "runs /usr/local/bin/audit --all", "PreToolCall", "Change "} {
		if !strings.Contains(summary, want) {
			t.Errorf("card %q lacks %q", summary, want)
		}
	}
	if !r.cards[0].op.NativeOnly || r.cards[0].ix.Kind != proto.IxPermission {
		t.Fatal("the card must be the owner's own")
	}
	if out := r.call(`{"action":"get","key":"hooks","id":"audit"}`).Content[0].Text; !strings.Contains(out, `"awaiting_approval"`) {
		t.Fatalf("while waiting: %s", out)
	}
	if out, err := r.answer(true); err != nil || !strings.Contains(out, "The owner allowed it.") {
		t.Fatal(out, err)
	}
	if got := r.rules(); got["audit"].Revision != 1 || got["audit"].Rule.Handler.Type != hookwire.Command {
		t.Fatalf("after the answer: %+v", got)
	}

	// Removing a guard, or changing it, waits; removing an observer does not.
	if res := r.call(`{"action":"remove","key":"hooks","id":"no-push"}`); res.IsError {
		t.Fatal(res.Content[0].Text)
	}
	if len(r.cards) != 2 || !strings.Contains(r.cards[1].ix.Summary, "Remove no-push") {
		t.Fatalf("removing a guard: %d cards", len(r.cards))
	}
	r.answer(false)
	if _, in := r.rules()["no-push"]; !in {
		t.Fatal("a declined removal removed it")
	}
	r.call(`{"action":"set","key":"hooks","value":` + strings.Replace(denyRule, `"deny"`, `"ask_owner"`, 1) + `}`)
	if len(r.cards) != 3 || r.rules()["no-push"].Rule.Handler.Action != hookwire.Deny {
		t.Fatalf("a deny turned into a question without a card: %+v", r.rules()["no-push"])
	}
	r.answer(true)
	if got := r.report(`{"action":"remove","key":"hooks","id":"watch"}`); !slices.Equal(got.Removed, []string{"watch"}) || len(r.cards) != 3 {
		t.Fatalf("removing an observer: %+v", got)
	}

	// The way back goes through the same checks.
	got := r.set(watchRule)
	back := r.report(`{"action":"revert","value":"` + got.RevertToken + `"}`)
	if _, in := r.rules()["watch"]; in || !slices.Equal(back.Removed, []string{"watch"}) {
		t.Fatalf("revert: %+v", back)
	}
}

// Of one document, what only refuses runs at once, while the rest still waits on the card.
func TestAMixedChangeNarrowsBeforeTheCard(t *testing.T) {
	r := newHookRig(t)
	r.rules() // read before the change
	res := r.call(`{"action":"set","key":"hooks","value":{"version":1,"hooks":[` + denyRule + `,` + commandRule + `]}}`)
	if res.IsError || !strings.Contains(res.Content[0].Text, `"saved":["no-push"]`) || !strings.Contains(res.Content[0].Text, approvalops.WaitingText) {
		t.Fatalf("%s", res.Content[0].Text)
	}
	if got := r.rules(); len(got) != 1 || got["no-push"].Revision != 1 || len(r.cards) != 1 || strings.Contains(r.cards[0].ix.Summary, "no-push") {
		t.Fatalf("while the card waits: %v, %d cards", got, len(r.cards))
	}
}

// The way back a waiting write answers with undoes what it saved, whatever the owner then says about the rest.
func TestADeclinedMixedChangeStillReverts(t *testing.T) {
	r := newHookRig(t)
	res := r.call(`{"action":"set","key":"hooks","value":{"version":1,"hooks":[` + denyRule + `,` + commandRule + `]}}`)
	first, _, _ := strings.Cut(res.Content[0].Text, "\n")
	var got hookReport
	if json.Unmarshal([]byte(strings.TrimPrefix(first, "receipt: ")), &got) != nil || got.RevertToken == "" {
		t.Fatalf("%s", res.Content[0].Text)
	}
	r.answer(false)
	// Removing the refusal it added takes a guard away, so the way back waits on a card of its own.
	if back := r.call(`{"action":"revert","value":"` + got.RevertToken + `"}`); back.IsError || len(r.cards) != 2 ||
		!strings.Contains(r.cards[1].ix.Summary, "Remove no-push") || strings.Contains(r.cards[1].ix.Summary, "audit") {
		t.Fatalf("revert: %s, %d cards", back.Content[0].Text, len(r.cards))
	}
	if out, err := r.answer(true); err != nil || len(r.rules()) != 0 {
		t.Fatalf("%s %v %v", out, err, r.rules())
	}
}

// A card whose rules one changed meanwhile saves none of them.
func TestAStaleCardSavesNothing(t *testing.T) {
	r := newHookRig(t)
	other := strings.Replace(commandRule, `"id":"audit"`, `"id":"audit-2"`, 1)
	if res := r.call(`{"action":"set","key":"hooks","value":{"version":1,"hooks":[` + other + `,` + commandRule + `]}}`); res.IsError {
		t.Fatal(res.Content[0].Text)
	}
	r.set(`{"id":"audit","event":"PreToolCall","handler":{"type":"declarative","action":"deny"}}`)
	if _, err := r.answer(true); !errors.Is(err, approvalops.ErrStale) {
		t.Fatalf("a stale card: %v", err)
	}
	if got := r.rules(); len(got) != 1 || got["audit"].Rule.Handler.Type != hookwire.Declarative {
		t.Fatalf("half a card was saved: %v", got)
	}
}

// What a rule may not hold, and who may write.
func TestHooksRefuseSecretsAndOtherConversations(t *testing.T) {
	r := newHookRig(t)
	for name, rule := range map[string]string{
		"a key in an argument": `{"id":"a","event":"TurnEnd","handler":{"type":"command","command":["run","sk-abcdefgh"]}}`,
		"a token option":       `{"id":"a","event":"TurnEnd","handler":{"type":"command","command":["run","--api-key","abc123"]}}`,
		"a joined option":      `{"id":"a","event":"TurnEnd","handler":{"type":"command","command":["run","--token=abc123"]}}`,
		"a query secret":       `{"id":"a","event":"TurnEnd","handler":{"type":"http","url":"https://example.com/h?access_token=abc"}}`,
	} {
		if res := r.call(`{"action":"set","key":"hooks","value":` + rule + `}`); !res.IsError || !strings.Contains(res.Content[0].Text, "secret") {
			t.Errorf("%s: %s", name, res.Content[0].Text)
		}
	}
	if res := r.call(`{"action":"set","key":"hooks","value":{"id":"a","event":"TurnEnd","handler":{"type":"command","command":["run","--token","$TOKEN"]}}}`); res.IsError {
		t.Errorf("a variable's name is no secret: %s", res.Content[0].Text)
	}
	r.set(denyRule)
	if res := r.call(`{"action":"add","key":"hooks","value":` + denyRule + `}`); !res.IsError {
		t.Error("add replaced a rule")
	}
	if res := r.call(`{"action":"set","key":"hooks","value":{"version":1,"hooks":[` + watchRule + `,` + watchRule + `]}}`); !res.IsError {
		t.Error("an id twice")
	}
	r.main = false
	for _, args := range []string{`{"action":"set","key":"hooks","value":` + watchRule + `}`, `{"action":"remove","key":"hooks","id":"no-push"}`,
		`{"action":"export","key":"hooks"}`} {
		if res := r.call(args); !res.IsError || !strings.Contains(res.Content[0].Text, "main conversation") {
			t.Errorf("%s: %s", args, res.Content[0].Text)
		}
	}
	if res := r.call(`{"action":"list","key":"hooks"}`); res.IsError || !strings.Contains(res.Content[0].Text, "no-push") {
		t.Errorf("list: %s", res.Content[0].Text)
	}
}

// A dry run says whether a change needs the card and what would match an invocation, and runs and saves nothing.
func TestAHooksDryRunOnlyMatches(t *testing.T) {
	r := newHookRig(t)
	r.set(denyRule)
	got := r.report(`{"action":"set","dry_run":true,"key":"hooks","value":{"version":1,"hooks":[` + commandRule + `,
		{"id":"web","event":"PreToolCall","priority":-1,"handler":{"type":"http","url":"https://example.com/h"}},
		{"id":"ext","event":"PreToolCall","mode":"observe","handler":{"type":"extension","extension_id":"demo"}}],
		"invocation":{"event":"PreToolCall","session":{"role":"worker"},"payload":{"tool_name":"Bash","tool_input":{"command":"git push -f"}}}}}`)
	if got.RequiresApproval == nil || !*got.RequiresApproval || got.Matches == nil {
		t.Fatalf("%+v", got)
	}
	var order []string
	for _, m := range *got.Matches {
		order = append(order, m.RuleID+" "+string(m.WouldExecute)+string(m.Action))
	}
	// By priority, then by id among the stored rules.
	if !slices.Equal(order, []string{"web http", "audit command", "ext extension", "no-push deny"}) {
		t.Fatalf("matches %v", order)
	}
	if len(r.cards) != 0 || len(r.rules()) != 1 {
		t.Fatalf("a dry run changed something: %d cards, %v", len(r.cards), r.rules())
	}
	r.main = false // a dry run is anyone's
	if res := r.call(`{"action":"remove","dry_run":true,"key":"hooks","id":"no-push"}`); res.IsError || !strings.Contains(res.Content[0].Text, `"weakens_a_guard"`) {
		t.Fatalf("%s", res.Content[0].Text)
	}
}

// The breaker's pause is kept with its reason, a closed gate stays in the rules, and setting the rule again resumes it.
func TestATrippedStoredHook(t *testing.T) {
	r := newHookRig(t)
	r.set(denyRule)
	before := r.h.Revision()
	r.h.Trip("no-push", 7, "it failed") // another definition
	r.h.Trip("no-push", 1, "it failed")
	if got := r.rules()["no-push"]; got.Tripped != "it failed" || r.h.Revision() == before {
		t.Fatalf("%+v", got)
	}
	if out := r.call(`{"action":"list","key":"hooks"}`).Content[0].Text; !strings.Contains(out, `"paused_by":"breaker"`) ||
		!strings.Contains(out, `"paused_reason":"it failed"`) {
		t.Fatalf("list: %s", out)
	}
	if got := r.set(denyRule); !slices.Equal(got.Resumed, []string{"no-push"}) || r.rules()["no-push"].Tripped != "" {
		t.Fatalf("set again: %+v %+v", got, r.rules()["no-push"])
	}
	// An owner's pause takes the rule out altogether.
	paused := r.rules()["no-push"].Revision
	if ok, err := r.store.PauseExtensionBrick(t.Context(), managerstore.BrickHook, "no-push", "owner", "", paused); !ok || err != nil {
		t.Fatal(ok, err)
	}
	r.h.moved()
	if len(r.rules()) != 0 {
		t.Fatalf("%v", r.rules())
	}
}

// export writes what import reads, and leaves a different file alone.
func TestHooksExportAndImport(t *testing.T) {
	r := newHookRig(t)
	r.set(denyRule)
	r.set(watchRule)
	path := filepath.Join(r.home, HooksFile)
	if res := r.call(`{"action":"export","key":"hooks"}`); res.IsError || !strings.HasPrefix(res.Content[0].Text, "Wrote ") {
		t.Fatal(res.Content[0].Text)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	other := newHookRig(t)
	if err := os.WriteFile(filepath.Join(other.home, HooksFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := other.report(`{"action":"import","key":"hooks"}`); !slices.Equal(got.Saved, []string{"no-push", "watch"}) || len(other.cards) != 0 {
		t.Fatalf("import: %+v", got)
	}
	r.report(`{"action":"remove","key":"hooks","id":"watch"}`)
	if res := r.call(`{"action":"export","key":"hooks"}`); res.IsError || !strings.HasPrefix(res.Content[0].Text, "A different ") {
		t.Fatal(res.Content[0].Text)
	}
	if now, _ := os.ReadFile(path); string(now) != string(raw) {
		t.Fatal("the other file was written over")
	}
	if _, err := os.Stat(filepath.Join(r.home, "hooks")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("export wrote into the live hooks folder: %v", err)
	}
}

// What needs the owner, per change.
func TestHookEffects(t *testing.T) {
	rule := func(text string) *hookwire.RuleConfig {
		if text == "" {
			return nil
		}
		r, err := eval.CheckRule(json.RawMessage(`{"id":"a","event":"PreToolCall",` + text + `}`))
		if err != nil {
			t.Fatal(err)
		}
		return &r
	}
	deny, ask := `"handler":{"type":"declarative","action":"deny"}`, `"handler":{"type":"declarative","action":"ask_owner"}`
	command := `"handler":{"type":"command","command":["x"]}`
	for _, tc := range []struct {
		name, prior, next string
		want              []string
	}{
		{"add a deny", "", deny, nil},
		{"add a question", "", ask, nil},
		{"add a disabled command", "", `"enabled":false,` + command, nil},
		{"add a command", "", command, []string{whyRunsCommand}},
		{"add an observe command", "", `"mode":"observe",` + command, []string{whyRunsCommand}},
		{"add a webhook", "", `"handler":{"type":"http","url":"https://example.com/"}`, []string{whyPosts}},
		{"add an extension", "", `"handler":{"type":"extension","extension_id":"e"}`, []string{whyCallsExtension}},
		{"add context", "", `"handler":{"type":"declarative","action":"inject_context","inject_context":[{"text":"x"}]}`, []string{whyAddsContext}},
		{"add a rewrite", "", `"handler":{"type":"declarative","action":"transform_payload","transform_payload":{"x":1}}`, []string{whyRewrites}},
		{"remove a deny", deny, "", []string{whyWeakens}},
		{"remove a command gate", command, "", []string{whyWeakens}},
		{"remove an observer", `"mode":"observe",` + command, "", nil},
		{"disable a deny", deny, `"enabled":false,` + deny, []string{whyWeakens}},
		{"disable an observer", `"mode":"observe",` + command, `"enabled":false,"mode":"observe",` + command, nil},
		{"deny to a question", deny, ask, []string{whyWeakens}},
		{"a narrower matcher", deny, `"match":{"tool_names":["Bash"]},` + deny, []string{whyWeakens}},
		{"a new description", deny, `"meta":{"title":"T"},` + deny, nil},
		{"enable a command", `"enabled":false,` + command, command, []string{whyRunsCommand}},
	} {
		if got := whyExpands(rule(tc.prior), rule(tc.next)); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	// Where a refusal takes the owner's say, or keeps a turn going, it waits on the owner.
	for added, want := range map[string][]string{
		"PreToolCall ask_supervisor":     nil,
		"InteractionRequested ask_owner": nil,
		"InteractionRequested deny":      {whyCutsOff},
		"UserInputSubmit ask_supervisor": {whyCutsOff},
		"OwnerEscalated ask_owner":       {whyCutsOff},
		"TurnEnd deny":                   {whyContinues},
		"TurnEnd ask_owner":              nil,
		"TaskReviewed deny":              nil,
		"ChannelReceived deny":           {whyCutsOff},
		"ChannelSend deny":               {whyCutsOff},
		"ChannelSend pass":               nil,
	} {
		event, action, _ := strings.Cut(added, " ")
		r, err := eval.CheckRule(json.RawMessage(`{"id":"a","event":"` + event + `","handler":{"type":"declarative","action":"` + action + `"}}`))
		if got := whyExpands(nil, &r); err != nil || !slices.Equal(got, want) {
			t.Errorf("add %s: %v %v, want %v", added, got, err, want)
		}
	}
}

// An InboxReceived rule that files items or lowers their tier keeps them from the owner, and a filed push from the main
// conversation: it waits on the owner's card. One that only raises, notes or passes is saved at once, and so is turning
// a filing off or taking it away.
func TestInboxFilingsWaitOnTheCard(t *testing.T) {
	r := newHookRig(t)
	rule := func(id, payload string) string {
		return `{"id":"` + id + `","event":"InboxReceived","match":{"sources":["github"]},"handler":{"type":"declarative",` +
			`"action":"transform_payload","transform_payload":` + payload + `}}`
	}
	for _, tc := range []struct{ id, payload, effect string }{
		{"file", `{"archive":true}`, "archives matching Inbox items as they arrive"},
		{"fyi", `{"tier":"fyi"}`, "sorts matching Inbox items as FYI"},
		{"noise", `{"tier":"noise","note":"quiet"}`, "sorts matching Inbox items as Folded"},
	} {
		cards := len(r.cards)
		dry := r.report(`{"action":"set","key":"hooks","dry_run":true,"value":` + rule(tc.id, tc.payload) + `}`)
		if dry.RequiresApproval == nil || !*dry.RequiresApproval || len(dry.Reasons) != 1 || dry.Reasons[0].Why != whyCutsOff {
			t.Fatalf("%s: dry run %+v", tc.id, dry)
		}
		if res := r.call(`{"action":"set","key":"hooks","value":` + rule(tc.id, tc.payload) + `}`); res.IsError || res.Content[0].Text != approvalops.WaitingText {
			t.Fatalf("%s was saved without the card: %+v", tc.id, res)
		}
		if _, in := r.rules()[tc.id]; in || len(r.cards) != cards+1 {
			t.Fatalf("%s: in force before the answer: %v", tc.id, r.rules())
		}
		if summary := r.cards[cards].ix.Summary; !strings.Contains(summary, "InboxReceived") || !strings.Contains(summary, tc.effect) {
			t.Fatalf("%s: card %q", tc.id, summary)
		}
	}
	cards := len(r.cards)
	for id, payload := range map[string]string{"raise": `{"tier":"action"}`, "noted": `{"note":"from a bot"}`} {
		if got := r.set(rule(id, payload)); !slices.Equal(got.Saved, []string{id}) {
			t.Fatalf("%s: %+v", id, got)
		}
	}
	if got := r.set(`{"id":"keep","event":"InboxReceived","match":{"sources":["github"]},"handler":{"type":"declarative","action":"pass"}}`); !slices.Equal(got.Saved, []string{"keep"}) || len(r.cards) != cards {
		t.Fatalf("a narrowing rule raised a card: %+v", got)
	}
	if _, err := r.answer(true); err != nil { // the last card: the noise rule
		t.Fatal(err)
	}
	if _, in := r.rules()["noise"]; !in {
		t.Fatal("allowed, and not in force")
	}
	off := strings.Replace(rule("noise", `{"tier":"noise","note":"quiet"}`), `"event"`, `"enabled":false,"event"`, 1)
	if got := r.set(off); !slices.Equal(got.Saved, []string{"noise"}) || len(r.cards) != cards {
		t.Fatalf("turning a filing off: %+v", got)
	}
	if got := r.report(`{"action":"remove","key":"hooks","id":"noise"}`); !slices.Equal(got.Removed, []string{"noise"}) || len(r.cards) != cards {
		t.Fatalf("removing a filing: %+v", got)
	}
	// The way back to a filing goes through the card again.
	if res := r.call(`{"action":"set","key":"hooks","value":` + rule("noise", `{"tier":"noise"}`) + `}`); res.Content[0].Text != approvalops.WaitingText || len(r.cards) != cards+1 {
		t.Fatalf("back without the card: %+v", res)
	}
}

// Persona's Dependabot rule is listed off, turned on only by the owner's card, and off at once again; it cannot be
// changed. The host compiles each change as it is made.
func TestTheBuiltinStartsOffAndIsTurnedOnByTheCard(t *testing.T) {
	r := newHookRig(t)
	compiled := 0
	r.h.OnChange(func() { compiled++ })
	const builtin = "builtin/fold-dependabot"
	for _, call := range []string{`{"action":"list","key":"hooks"}`, `{"action":"get","key":"hooks"}`, `{"action":"get","key":"hooks","id":"` + builtin + `"}`} {
		if out := r.call(call).Content[0].Text; !strings.Contains(out, builtin) || !strings.Contains(out, `"disabled":true`) {
			t.Fatalf("%s: %s", call, out)
		}
	}
	if rules := r.rules(); len(rules) != 0 {
		t.Fatalf("in force before anyone turned it on: %v", rules)
	}
	// A switch may name the rule's event; an unknown built-in is named back, and no other rule takes a built-in's id.
	if dry := r.report(`{"action":"set","key":"hooks","dry_run":true,"value":{"id":"` + builtin + `","event":"InboxReceived","enabled":true}}`); dry.RequiresApproval == nil || !*dry.RequiresApproval {
		t.Fatalf("with its event: %+v", dry)
	}
	for value, want := range map[string]string{
		`{"id":"builtin/fold-renovate","enabled":true}`:                                                   `there is no built-in rule "builtin/fold-renovate"; Persona's are ` + builtin,
		`{"id":"` + builtin + `","event":"PreToolCall","enabled":true}`:                                   builtin + " is an InboxReceived rule",
		`{"id":"` + builtin + `","event":"PreToolCall","handler":{"type":"declarative","action":"deny"}}`: `id "` + builtin + `"`,
	} {
		if res := r.call(`{"action":"set","key":"hooks","value":` + value + `}`); !res.IsError || !strings.Contains(res.Content[0].Text, want) {
			t.Fatalf("%s: %+v", value, res)
		}
	}
	on := `{"id":"` + builtin + `","enabled":true}`
	if res := r.call(`{"action":"set","key":"hooks","value":` + on + `}`); res.IsError || res.Content[0].Text != approvalops.WaitingText || len(r.cards) != 1 {
		t.Fatalf("%+v, %d cards", res, len(r.cards))
	}
	if summary := r.cards[0].ix.Summary; !strings.Contains(summary, builtin) || !strings.Contains(summary, "archives matching Inbox items") || !strings.Contains(summary, `"senders":["dependabot[bot]","dependabot[bot] (bot)"]`) {
		t.Fatalf("card %q", summary)
	}
	if _, in := r.rules()[builtin]; in || compiled != 0 {
		t.Fatalf("on before the answer (%d compiles)", compiled)
	}
	if _, err := r.answer(true); err != nil {
		t.Fatal(err)
	}
	if got := r.rules()[builtin]; got.Rule.Off() || got.Rule.Match.Sources[0] != "github" || compiled != 1 {
		t.Fatalf("after the answer: %+v (%d compiles)", got.Rule, compiled)
	}
	changed := `{"id":"` + builtin + `","event":"InboxReceived","match":{"sources":["lark"]},"handler":{"type":"declarative","action":"pass"}}`
	if res := r.call(`{"action":"set","key":"hooks","value":` + changed + `}`); !res.IsError || !strings.Contains(res.Content[0].Text, "only turned on or off") {
		t.Fatalf("a changed builtin: %+v", res)
	}
	if got := r.set(`{"id":"` + builtin + `","enabled":false}`); !slices.Equal(got.Saved, []string{builtin}) || len(r.cards) != 1 || compiled != 2 {
		t.Fatalf("off again: %+v, %d compiles", got, compiled)
	}
	if got := r.report(`{"action":"remove","key":"hooks","id":"` + builtin + `"}`); !slices.Equal(got.Removed, []string{builtin}) || len(r.cards) != 1 {
		t.Fatalf("removed: %+v", got)
	}
	if out := r.call(`{"action":"list","key":"hooks"}`).Content[0].Text; !strings.Contains(out, builtin) || !strings.Contains(out, `"disabled":true`) {
		t.Fatalf("after removing: %s", out)
	}
}

func TestInboxRoutingDryRun(t *testing.T) {
	r := newHookRig(t)
	const doc = `{"action":"set","dry_run":true,"key":"hooks","value":{"version":1,"hooks":[
		{"id":"sort","event":"InboxReceived","priority":2,"match":{"sources":["http:alerts"]},"handler":{"type":"declarative","action":"transform_payload","transform_payload":{"tier":"fyi"}}},
		{"id":"fold","event":"InboxReceived","priority":3,"match":{"tiers":["fyi"]},"handler":{"type":"declarative","action":"transform_payload","transform_payload":{"cooldown_ms":60000}}},
		{"id":"triage","event":"InboxReceived","mode":"observe","match":{"sources":["http:alerts"],"tiers":["fyi"],"time_windows":["22:00-08:00"]},
		"coalesce":{"by":"rule","window_ms":30000,"max_batch":20},"limits":{"max_runs_per_hour":30,"max_concurrent":1},
		"handler":{"type":"agent","target":{"kind":"agent","machine":"server","cwd":"/work","launcher":"codex","model":"example","role":"worker","reuse_key":"alerts","title":"Alert triage","prompt":"Check alerts."}}}],
		"invocation":{"event":"InboxReceived","timestamp":"2026-01-01T23:00:00Z","payload":{"source":"http:alerts","tier":"action"}}}}`
	for _, tc := range []struct{ at, tier, want string }{
		{"23:00", "fyi", "sort fold triage"}, {"22:00", "fyi", "sort fold triage"},
		{"07:59", "fyi", "sort fold triage"}, {"08:00", "fyi", "sort fold"},
		{"23:00", "noise", "sort"},
	} {
		args := strings.Replace(strings.Replace(doc, "23:00", tc.at, 1), `"tier":"fyi"`, `"tier":"`+tc.tier+`"`, 1)
		report := r.report(args)
		if report.RequiresApproval == nil || !*report.RequiresApproval || report.Matches == nil {
			t.Fatalf("%+v", report)
		}
		var ids []string
		for _, m := range *report.Matches {
			ids = append(ids, m.RuleID)
		}
		if strings.Join(ids, " ") != tc.want {
			t.Errorf("%s %s: matched %v", tc.at, tc.tier, ids)
		}
	}
	for _, pair := range [][2]string{{"22:00-08:00", "24:01-08:00"}, {"22:00-08:00", "08:00-08:00"}, {`"fyi"]`, `"invalid"]`}, {"60000", "-1"}, {"worker", "main"}, {"/work", "relative"}, {`"kind":"agent"`, `"kind":"main"`}} {
		if v := r.report(strings.Replace(doc, pair[0], pair[1], 1)); v.RequiresApproval != nil {
			t.Errorf("accepted %v", pair)
		}
	}
	if len(r.rules()) != 0 || len(r.cards) != 0 {
		t.Fatal("preview made a change")
	}
}
