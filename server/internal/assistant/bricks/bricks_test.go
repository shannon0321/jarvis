package bricks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/toolpriority"
)

// demoDoc is the fake compiler's document: what each role gains, loses and is asked about.
type demoDoc struct {
	Version int `json:"version"`
	Roles   map[string]struct {
		Allow []string `json:"allow,omitempty"`
		Deny  []string `json:"deny,omitempty"`
		Ask   []string `json:"ask,omitempty"`
	} `json:"roles"`
}

var demoTools = map[string][]string{"main": {"persona_settings", "agent_send"}, "worker": {"report_to_supervisor", "a2a_create"}}

type demoPolicy struct{ current func() string }

func (demoPolicy) Check(raw json.RawMessage) (string, error) {
	var d demoDoc
	if err := json.Unmarshal(raw, &d); err != nil || d.Version != 1 {
		return "", errors.New("tool_policy: version must be 1")
	}
	out, err := json.Marshal(d)
	return string(out), err
}

func (p demoPolicy) Current(context.Context) string { return p.current() }

func (demoPolicy) Views(_ context.Context, body string) ([]View, error) {
	var d demoDoc
	if body != "" {
		if err := json.Unmarshal([]byte(body), &d); err != nil {
			return nil, err
		}
	}
	var out []View
	for _, role := range []string{"main", "worker"} {
		r := d.Roles[role]
		view := View{Role: role, EagerBytes: 100, AgyBytes: 120}
		for _, name := range append(slices.Clone(demoTools[role]), r.Allow...) {
			if !slices.Contains(r.Deny, name) {
				view.Tools = append(view.Tools, Tool{Name: name, Eager: true, Asks: slices.Contains(r.Ask, name)})
			}
		}
		out = append(out, view)
	}
	return out, nil
}

func (demoPolicy) Known(context.Context) func(string) bool {
	return func(name string) bool { return name != "source:demo" }
}

func (demoPolicy) Later(_, after string, _ func(string) bool) ([]Selector, error) {
	if strings.Contains(after, `"source:demo"`) {
		return []Selector{{Role: "worker", List: "allow", Selector: "source:demo"}}, nil
	}
	return nil, nil
}

func (demoPolicy) Notes(string, func(string) bool) (floor, unknown []Selector, err error) {
	return nil, nil, nil
}

type card struct {
	ix proto.Interaction
	op approvalops.Operation
}

type rig struct {
	d       *Domain
	store   *managerstore.Store
	cards   []card
	asked   []proto.Interaction
	answer  *bool
	changed int
	main    bool
	home    string
	n       int
}

func newRig(t *testing.T) *rig {
	t.Helper()
	store, err := managerstore.Open(t.Context(), dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	r := &rig{store: store, main: true, home: t.TempDir()}
	policy := demoPolicy{current: func() string {
		body, _, _, err := r.d.InForce(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return body
	}}
	r.d = New(Dependencies{
		Store:  func() Store { return store },
		Policy: policy,
		Main:   func(context.Context, assistantwire.ToolCall) bool { return r.main },
		Approve: func(_ context.Context, ix proto.Interaction, op approvalops.Operation) (approvalops.Outcome, error) {
			r.cards = append(r.cards, card{ix, op})
			return approvalops.Outcome{Clarifying: true, Text: approvalops.WaitingText}, nil
		},
		Wait: func(_ context.Context, ix proto.Interaction) (proto.Resolution, error) {
			r.asked = append(r.asked, ix)
			return proto.Resolution{Allow: r.answer}, nil
		},
		Changed: func() { r.changed++ },
		Standing: func(_ context.Context, role string) []Text {
			return []Text{{Source: "rules/demo.md", Body: "Workers report with report_to_supervisor; never a2a_create."}}
		},
		Language: func(context.Context) i18n.Lang { return i18n.En },
		Home:     r.home,
		Now:      time.Now,
		Random:   func() string { r.n++; return fmt.Sprint(r.n) },
		Logf:     t.Logf,
	})
	return r
}

func (r *rig) tool(args string) (string, bool) {
	res := r.d.Tool(context.Background(), assistantwire.ToolCall{Name: "persona_settings", MachineID: "server", SessionID: "c1"}, json.RawMessage(args))
	return res.Content[0].Text, res.IsError
}

func (r *rig) set(t *testing.T, doc string) string {
	t.Helper()
	out, isErr := r.tool(`{"action":"set","key":"tool_policy","value":` + doc + `}`)
	if isErr {
		t.Fatalf("set %s: %s", doc, out)
	}
	return out
}

func (r *rig) state(t *testing.T) (s struct {
	State    string          `json:"activation_state"`
	Revision int64           `json:"revision"`
	Policy   json.RawMessage `json:"policy"`
	Pending  *struct {
		Digest string          `json:"digest"`
		Policy json.RawMessage `json:"policy"`
	} `json:"pending"`
}) {
	t.Helper()
	out, isErr := r.tool(`{"action":"get","key":"tool_policy"}`)
	if isErr || json.Unmarshal([]byte(out), &s) != nil {
		t.Fatalf("get: %s", out)
	}
	return s
}

func allow(v bool) proto.Resolution { return proto.Resolution{Allow: &v} }

// finish ends the card as the coordinator does: apply on an allow, then discard whatever the outcome.
func finish(t *testing.T, c card, res proto.Resolution) (string, error) {
	t.Helper()
	var text string
	var err error
	if res.UserAllowed() {
		text, err = c.op.Apply(context.Background(), res)
	}
	c.op.Discard(context.Background(), "resolved")
	return text, err
}

const (
	noPolicyDoc = `{"version":1,"roles":{}}`
	narrow      = `{"version":1,"roles":{"worker":{"deny":["a2a_create"]}}}`
	wide        = `{"version":1,"roles":{"worker":{"allow":["todo_create"],"deny":["a2a_create"]}}}`
)

// A change that only narrows is saved at once with the way back; going back is wider, so it waits on a card.
func TestNarrowingSavesAtOnceAndReverts(t *testing.T) {
	r := newRig(t)
	out := r.set(t, narrow)
	var saved struct {
		Saved       bool   `json:"saved"`
		Revision    int64  `json:"revision"`
		RevertToken string `json:"revert_token"`
		Roles       []struct {
			Role    string   `json:"role"`
			Removed []string `json:"removed"`
		} `json:"roles"`
		Warnings []warning `json:"warnings"`
	}
	body, found := strings.CutPrefix(out, "receipt: ")
	if err := json.Unmarshal([]byte(body), &saved); !found || err != nil || !saved.Saved || saved.Revision != 1 || len(r.cards) != 0 || r.changed != 1 {
		t.Fatalf("narrowing: %s, %d cards, %d changes", out, len(r.cards), r.changed)
	}
	if len(saved.Roles) != 1 || !slices.Equal(saved.Roles[0].Removed, []string{"a2a_create"}) {
		t.Fatalf("diff: %s", out)
	}
	if len(saved.Warnings) != 1 || saved.Warnings[0].Why != whyNamed || saved.Warnings[0].Tool != "a2a_create" {
		t.Fatalf("no warning that the rules name it: %s", out)
	}
	if s := r.state(t); s.State != managerstore.BrickActive || string(s.Policy) != narrow {
		t.Fatalf("in force: %+v", s)
	}
	out, isErr := r.tool(`{"action":"revert","value":"` + saved.RevertToken + `"}`)
	if isErr || out != approvalops.WaitingText || len(r.cards) != 1 {
		t.Fatalf("reverting to wider: %s, %d cards", out, len(r.cards))
	}
	if s := r.state(t); s.State != managerstore.BrickAwaitingApproval || string(s.Policy) != narrow || s.Pending == nil || string(s.Pending.Policy) != noPolicyDoc {
		t.Fatalf("while the card waits: %+v", s)
	}
	if text, err := finish(t, r.cards[0], allow(true)); err != nil || !strings.Contains(text, `"revision":2`) {
		t.Fatalf("approve: %q %v", text, err)
	}
	if s := r.state(t); s.State != managerstore.BrickActive || string(s.Policy) != noPolicyDoc || s.Revision != 2 || r.changed != 2 {
		t.Fatalf("after approval: %+v, %d changes", s, r.changed)
	}
}

// A wider policy waits beside the one in force; the card names what it gives and is pinned to its digest.
func TestWideningWaitsOnAPinnedCard(t *testing.T) {
	r := newRig(t)
	r.set(t, narrow)
	out := r.set(t, wide)
	if out != approvalops.WaitingText || len(r.cards) != 1 {
		t.Fatalf("widening: %s", out)
	}
	c := r.cards[0]
	digest := managerstore.BrickDigest(wide)
	if c.ix.Kind != proto.IxPermission || c.ix.ToolName != "persona_settings" || !c.op.NativeOnly || c.ix.ID != "ix_1" ||
		!strings.Contains(c.ix.Summary, "Worker Agents: may now use todo_create.") || !strings.Contains(c.ix.Summary, digest[:12]) ||
		!strings.Contains(string(c.ix.ToolInput), digest) {
		t.Fatalf("card: %+v\n%s", c.ix, c.ix.Summary)
	}
	// The same change asks nothing more.
	if out := r.set(t, wide); !strings.Contains(out, "already waits") || len(r.cards) != 1 {
		t.Fatalf("again: %s", out)
	}
	// Denied: the change is dropped, the policy in force stays.
	if _, err := finish(t, c, allow(false)); err != nil {
		t.Fatal(err)
	}
	if s := r.state(t); s.State != managerstore.BrickActive || string(s.Policy) != narrow || s.Pending != nil {
		t.Fatalf("after a denial: %+v", s)
	}
	// Only the owner's own allow promotes: an assistant's answer for them is stale.
	r.set(t, wide)
	if _, err := r.cards[1].op.Apply(context.Background(), proto.Resolution{Allow: allow(true).Allow, AnsweredBy: proto.AnsweredByAssistant}); !errors.Is(err, approvalops.ErrStale) {
		t.Fatalf("an assistant's allow: %v", err)
	}
	// A candidate changed under its digest is refused.
	if _, err := r.store.Exec(t.Context(), `UPDATE extension_bricks SET pending_body = $1`, noPolicyDoc); err != nil {
		t.Fatal(err)
	}
	if _, err := r.cards[1].op.Apply(context.Background(), allow(true)); !errors.Is(err, approvalops.ErrStale) {
		t.Fatalf("a changed candidate: %v", err)
	}
	r.cards[1].op.Discard(context.Background(), "stale")
	// A narrower change made while the card waits wins: the card is stale and widens nothing.
	r.set(t, wide)
	r.set(t, `{"version":1,"roles":{"worker":{"deny":["a2a_create","report_to_supervisor"]}}}`)
	if _, err := finish(t, r.cards[2], allow(true)); !errors.Is(err, approvalops.ErrStale) {
		t.Fatalf("a superseded card: %v", err)
	}
	if s := r.state(t); string(s.Policy) != `{"version":1,"roles":{"worker":{"deny":["a2a_create","report_to_supervisor"]}}}` || s.Pending != nil {
		t.Fatalf("after the stale card: %+v", s)
	}
}

// A paused policy is still the one to compare with: dropping one of its denies waits for the owner, so that resuming
// never brings back a wider policy they did not allow.
func TestAPausedPolicyIsStillCompared(t *testing.T) {
	r := newRig(t)
	r.set(t, narrow)
	if _, err := r.store.Exec(t.Context(), `UPDATE extension_bricks SET paused = 1, paused_by = 'owner'`); err != nil {
		t.Fatal(err)
	}
	if body, _, _, err := r.d.InForce(t.Context()); body != "" || err != nil {
		t.Fatalf("a paused policy is in force: %q %v", body, err)
	}
	if out := r.set(t, noPolicyDoc); out != approvalops.WaitingText || len(r.cards) != 1 {
		t.Fatalf("dropping a paused deny was saved at once: %s", out)
	}
	if out, _ := r.tool(`{"action":"get","key":"tool_policy"}`); !strings.Contains(out, `"paused":true`) {
		t.Fatalf("the pause is not told: %s", out)
	}
}

// Losing an ask, and a selector that could reach tools added later, are wider.
func TestWhatElseNeedsTheOwner(t *testing.T) {
	for _, tc := range []struct{ before, after, why string }{
		{`{"version":1,"roles":{"main":{"ask":["agent_send"]}}}`, noPolicyDoc, whyAsksLess},
		{noPolicyDoc, `{"version":1,"roles":{"worker":{"allow":["source:demo"]}}}`, whyReachesLater},
	} {
		r := newRig(t)
		if tc.before != noPolicyDoc {
			r.set(t, tc.before)
		}
		out, isErr := r.tool(`{"action":"set","key":"tool_policy","dry_run":true,"value":` + tc.after + `}`)
		if isErr || !strings.Contains(out, `"requires_approval":true`) || !strings.Contains(out, `"why":"`+tc.why+`"`) {
			t.Fatalf("%s: %s", tc.why, out)
		}
	}
}

// A dry run saves nothing and raises no card; only the main conversation writes.
func TestDryRunAndWhoMayWrite(t *testing.T) {
	r := newRig(t)
	for _, doc := range []string{narrow, wide} {
		out, isErr := r.tool(`{"action":"set","key":"tool_policy","dry_run":true,"value":` + doc + `}`)
		if isErr || !strings.Contains(out, `"dry_run":true`) || !strings.Contains(out, `"eager_bytes_before":100`) || !strings.Contains(out, fmt.Sprintf(`"agy_limit_bytes":%d`, toolpriority.AgyDeclareBytes)) {
			t.Fatalf("dry run of %s: %s", doc, out)
		}
	}
	if _, found, err := r.store.ExtensionBrick(t.Context(), managerstore.BrickPolicy, policyID); found || err != nil || len(r.cards) != 0 || r.changed != 0 {
		t.Fatalf("a dry run changed something: %v %v", found, err)
	}
	huge := `{"version":1,"roles":{"worker":{"deny":["` + strings.Repeat("a", managerstore.MaxBrickBody) + `"]}}}`
	if out, isErr := r.tool(`{"action":"set","dry_run":true,"value":` + huge + `}`); !isErr || !strings.Contains(out, "at most 64 KiB") {
		t.Fatalf("an oversized dry run: %.200s", out)
	}
	r.main = false
	for _, action := range []string{`{"action":"set","value":` + narrow + `}`, `{"action":"export"}`, `{"action":"import"}`} {
		if out, isErr := r.tool(action); !isErr || !strings.Contains(out, "only the main conversation") {
			t.Fatalf("%s from a side conversation: %s", action, out)
		}
	}
	for _, action := range []string{`{"action":"get"}`, `{"action":"list"}`, `{"action":"describe"}`, `{"action":"set","dry_run":true,"value":` + narrow + `}`} {
		if out, isErr := r.tool(action); isErr {
			t.Fatalf("%s from a side conversation: %s", action, out)
		}
	}
	for _, bad := range []string{`{"action":"add"}`, `{"action":"set","value":{"version":2}}`, `{"action":"revert","value":"rv1.abc"}`,
		`{"action":"revert","value":"tp1.!!"}`, `{"action":"get","key":"assistant.notes"}`} {
		if out, isErr := r.tool(bad); !isErr {
			t.Fatalf("%s: %s", bad, out)
		}
	}
}

// export writes the file import reads, and leaves a different one alone.
func TestImportAndExport(t *testing.T) {
	r := newRig(t)
	path := filepath.Join(r.home, File)
	if err := os.WriteFile(path, []byte(narrow), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, isErr := r.tool(`{"action":"import"}`); isErr || !strings.Contains(out, `"saved":true`) {
		t.Fatalf("import: %s", out)
	}
	if out, isErr := r.tool(`{"action":"export"}`); isErr || !strings.Contains(out, "left as it is") {
		t.Fatalf("export over a different file: %s", out)
	}
	if raw, _ := os.ReadFile(path); string(raw) != narrow {
		t.Fatalf("the draft was overwritten: %s", raw)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if out, isErr := r.tool(`{"action":"export"}`); isErr || !strings.Contains(out, `"written":true`) {
		t.Fatalf("export: %s", out)
	}
	if out, isErr := r.tool(`{"action":"import"}`); isErr || !strings.Contains(out, `"unchanged":true`) {
		t.Fatalf("import of the export: %s", out)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", info.Mode(), err)
	}
}

// A store that cannot answer is not "no policy": the compiler is told, and keeps what it has.
func TestInForceTellsAnUnreadStore(t *testing.T) {
	r := newRig(t)
	r.set(t, narrow)
	r.store.Close()
	if body, _, _, err := r.d.InForce(context.Background()); body != "" || !errors.Is(err, ErrUnread) {
		t.Fatalf("%q %v", body, err)
	}
}

// A call the policy holds waits for the owner themselves.
func TestConfirm(t *testing.T) {
	r := newRig(t)
	call := assistantwire.ToolCall{Name: "agent_send", MachineID: "server", SessionID: "c1"}
	for _, tc := range []struct {
		answer *bool
		ok     bool
	}{{nil, false}, {allow(false).Allow, false}, {allow(true).Allow, true}} {
		r.answer = tc.answer
		err := r.d.Confirm(context.Background(), call, "agent_send", json.RawMessage(`{"message":"hi"}`))
		if (err == nil) != tc.ok {
			t.Fatalf("answer %v: %v", tc.answer, err)
		}
	}
	ix := r.asked[0]
	if ix.Kind != proto.IxPermission || ix.ToolName != "agent_send" || ix.HookRoute != "ask_owner" || ix.MachineID != "server" ||
		ix.SessionID != "c1" || string(ix.ToolInput) != `{"message":"hi"}` || ix.Summary != "Your tool policy asks you before agent_send runs." {
		t.Fatalf("card: %+v", ix)
	}
}

// A card can be answered only while this manager holds it: Settings › Wiring shows a candidate as waiting then, and as a
// changed definition once it cannot.
func TestCardLive(t *testing.T) {
	r := newRig(t)
	if r.d.CardLive("") || r.d.CardLive("ix_none") {
		t.Fatal("an unknown card is live")
	}
	r.d.hold("ix_1")
	if !r.d.CardLive("ix_1") {
		t.Fatal("a held card is not live")
	}
	r.d.release("ix_1")
	if r.d.CardLive("ix_1") {
		t.Fatal("a released card is live")
	}
}
