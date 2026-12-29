package bricks

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// removedSource is a port whose one change removes the source demo, while there is one; gone leaves nothing to change.
type removedSource struct{ gone bool }

func (p *removedSource) DryRun(context.Context, assistantwire.ToolCall, string, json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`{"requires_approval":false,"changes":[{"id":"demo"}]}`), nil
}

func (p *removedSource) Run(ctx context.Context, _ assistantwire.ToolCall, _ string, _ json.RawMessage) (json.RawMessage, error) {
	sink, ok := SourceSinkFrom(ctx)
	if !ok {
		return nil, errors.New("no sink")
	}
	if p.gone {
		return json.RawMessage(`{"changes":[]}`), nil
	}
	if err := sink.Commit(ctx, []managerstore.SourceChange{{ID: "demo", Revision: 1}}, ""); err != nil {
		return nil, err
	}
	return json.RawMessage(`{"revert_token":{"key":"mcp_sources","restore":[]}}`), nil
}

func (p *removedSource) Active(context.Context) ([]string, error) { return []string{"demo"}, nil }

type bundleRig struct {
	*rig
	b       *Bundle
	sources *removedSource
}

func newBundleRig(t *testing.T) bundleRig {
	t.Helper()
	r := bundleRig{rig: newRig(t), sources: &removedSource{}}
	hooks := newHookRig(t).h
	hooks.deps.Store = func() HookStore { return r.store }
	n := 0
	r.b = NewBundle(BundleDependencies{Store: func() BundleStore { return r.store }, Policy: r.d, Hooks: hooks, Sources: r.sources,
		SourceSelectorID: func(sel string) (string, string, bool) { return "demo", "", sel == "source:demo" },
		Main:             func(context.Context, assistantwire.ToolCall) bool { return r.main },
		Approve: func(_ context.Context, ix proto.Interaction, op approvalops.Operation) (approvalops.Outcome, error) {
			r.cards = append(r.cards, card{ix, op})
			return approvalops.Outcome{Clarifying: true, Text: approvalops.WaitingText}, nil
		},
		Language: func(context.Context) i18n.Lang { return i18n.En }, Now: time.Now,
		Random: func() string { n++; return strings.Repeat("b", n) }, Logf: t.Logf})
	// The source the port removes.
	if err := r.store.SaveExtensionSources(t.Context(), []managerstore.SourceChange{{ID: "demo", Body: `{"id":"demo"}`}}, "card"); err == nil {
		t.Fatal("a new source needs its card")
	}
	if err := r.store.StageExtensionSources(t.Context(), []managerstore.SourceChange{{ID: "demo", Body: `{"id":"demo"}`}}, "card"); err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveExtensionSources(t.Context(), []managerstore.SourceChange{{ID: "demo", Body: `{"id":"demo"}`}}, "card"); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r bundleRig) bundle(args string) proto.ToolResult {
	return r.b.Tool(context.Background(), assistantwire.ToolCall{MachineID: "server", SessionID: "c1"}, json.RawMessage(args))
}

// A bundle reads its arguments strictly, takes null for a part left out, and only Main saves one.
func TestBundleArgumentsAreStrictAndNullsAreLeftOut(t *testing.T) {
	t.Parallel()
	r := newBundleRig(t)
	for _, args := range []string{
		`{"action":"set","dryrun":true,"value":{"tool_policy":` + wide + `}}`,
		`{"action":"set","value":{"tool_policy":` + wide + `,"extra":1}}`,
		`{"action":"remove"}`,
		`{"action":"revert","value":"tp1.abc"}`,
	} {
		if res := r.bundle(args); !res.IsError {
			t.Errorf("%s: %s", args, res.Content[0].Text)
		}
	}
	res := r.bundle(`{"action":"set","dry_run":true,"prefix":"","cursor":"","view":"","max_bytes":0,` +
		`"value":{"tool_policy":` + narrow + `,"mcp_sources":null,"hooks":null,"invocation":null}}`)
	if res.IsError || !strings.Contains(res.Content[0].Text, `"valid":true`) {
		t.Fatalf("nulls: %s", res.Content[0].Text)
	}
	r.main = false
	if res := r.bundle(`{"action":"set","value":{"tool_policy":` + narrow + `}}`); !res.IsError || !strings.Contains(res.Content[0].Text, "main conversation") {
		t.Fatalf("a side conversation saved: %s", res.Content[0].Text)
	}
	if len(r.cards) != 0 || r.changed != 0 {
		t.Fatalf("%d cards, %d changes", len(r.cards), r.changed)
	}
}

// A card whose source change is gone by the answer makes nothing: the whole bundle is stale.
func TestBundleIsStaleWhenItsSourcesChangedMeanwhile(t *testing.T) {
	t.Parallel()
	r := newBundleRig(t)
	res := r.bundle(`{"action":"set","value":{"mcp_sources":{"version":1,"sources":[]},"tool_policy":` + wide + `}}`)
	if res.IsError || res.Content[0].Text != approvalops.WaitingText || len(r.cards) != 1 {
		t.Fatalf("%s", res.Content[0].Text)
	}
	r.sources.gone = true
	allowed := true
	if _, err := r.cards[0].op.Apply(context.Background(), proto.Resolution{Allow: &allowed}); !errors.Is(err, approvalops.ErrStale) {
		t.Fatalf("applied over other sources: %v", err)
	}
	r.cards[0].op.Discard(context.Background(), "stale")
	if s := r.state(t); s.Revision != 0 || s.Pending != nil {
		t.Fatalf("the policy: %+v", s)
	}
	b, _, err := r.store.ExtensionBrick(t.Context(), managerstore.BrickSource, "demo")
	if err != nil || b.Body == "" || b.PendingCardID != "" {
		t.Fatalf("the source: %+v %v", b, err)
	}
	// With the sources as the card showed them, the same bundle is made.
	r.sources.gone = false
	r.bundle(`{"action":"set","value":{"mcp_sources":{"version":1,"sources":[]},"tool_policy":` + wide + `}}`)
	text, err := r.cards[1].op.Apply(context.Background(), proto.Resolution{Allow: &allowed})
	if err != nil || !strings.Contains(text, `"revert_token":"lb1.`) {
		t.Fatalf("apply: %q %v", text, err)
	}
	if s := r.state(t); s.Revision != 1 || string(s.Policy) != wide {
		t.Fatalf("made: %+v", s)
	}
}

// The checks' messages never carry what a document holds into a report.
func TestScrubbedKeepsOnlyPlainNames(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		`run: command "./sk-demo-000000000000": name the program by its full path`: `run: command: name the program by its full path`,
		`run: command "my secret tool": name the program`:                          `run: command: name the program`,
		`json: unknown field "tool_nmaes"`:                                         `json: unknown field "tool_nmaes"`,
		`id "Bad Id": up to 64`:                                                    `id "…": up to 64`,
		`there is no stored rule "ghp_000000000000"`:                               `there is no stored rule "…"`,
		`cannot unmarshal number 123456 into Go value`:                             `cannot unmarshal number into Go value`,
	} {
		if got := scrubbed(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

// A document of rules with faults names every one at its place, and a single rule at the value itself.
func TestHooksNameEveryFaultAtItsPlace(t *testing.T) {
	t.Parallel()
	r := newHookRig(t)
	r.h.deps.CheckCron = func(string) error { return errors.New("not a schedule") }
	doc := `{"version":1,"hooks":[` +
		`{"id":"a","event":"Nope","handler":{"type":"declarative","action":"deny"}},` +
		`{"id":"b","event":"TurnEnd","handler":{"type":"command","command":["./sk-demo-000000000000"]}},` +
		`{"id":"c","event":"PreToolCall","match":{"tool_nmaes":["x"]},"handler":{"type":"declarative","action":"deny"}},` +
		`{"id":"d","event":"InboxReceived","mode":"observe","match":{"sources":["example"]},"coalesce":{"by":"rule","cron":"0 9 * *"},` +
		`"handler":{"type":"agent","target":{"kind":"main"}}}]}`
	for _, dryRun := range []bool{true, false} {
		res := r.call(`{"action":"set","key":"hooks","value":` + doc + `,"dry_run":` + map[bool]string{true: "true", false: "false"}[dryRun] + `}`)
		text := res.Content[0].Text
		for _, want := range []string{`"valid":false`, `"path":"$.hooks[0]"`, `"path":"$.hooks[1]"`, `"path":"$.hooks[2]"`, "tool_nmaes",
			`"path":"$.hooks[3]","issue":"d: coalesce.cron: not a schedule"`} {
			if res.IsError == dryRun || !strings.Contains(text, want) || strings.Contains(text, "sk-demo") {
				t.Fatalf("dry run %t lacks %s: %s", dryRun, want, text)
			}
		}
	}
	res := r.call(`{"action":"set","key":"hooks","value":{"id":"a","event":"Nope","handler":{"type":"declarative","action":"deny"}}}`)
	if !res.IsError || !strings.Contains(res.Content[0].Text, `"path":"$"`) || !strings.Contains(res.Content[0].Text, `unknown event "Nope"`) {
		t.Fatalf("one rule: %s", res.Content[0].Text)
	}
}
