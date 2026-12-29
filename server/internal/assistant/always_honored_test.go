package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// honored is a card's AlwaysHonored as the apps read it: "absent", "true" or "false".
func honored(ix proto.Interaction) string {
	switch {
	case ix.AlwaysHonored == nil:
		return "absent"
	case *ix.AlwaysHonored:
		return "true"
	}
	return "false"
}

// A node can rule out Always. Only the Manager can say that a grant will be kept.
func TestAlwaysHonoredIsTheManagersWord(t *testing.T) {
	yes, no := true, false

	// A node's card with keys, on a manager that remembers: true. A node cannot claim it, nor name a tool for people.
	ft := newFleetTest(t)
	s := ft.s
	keyed := alwaysIx("ix_k", "conv", "tool:Bash")
	keyed.ToolTitle = "Something friendly"
	go func() { _, _ = s.nodeInteraction(context.Background(), keyed) }()
	got := ft.waitPending(1)[0]
	if honored(got) != "true" || got.ToolTitle != "" {
		t.Fatalf("a remembered card: always_honored %s, tool_title %q", honored(got), got.ToolTitle)
	}
	_ = s.resolve("ix_k", proto.Resolution{Allow: &no})
	ft.waitPending(0)

	for i, said := range []*bool{nil, &yes, &no} {
		id := fmt.Sprintf("ix_b%d", i)
		bare := alwaysIx(id, "agent") // no keys: an Agents session's card, its agent keeps Always itself
		bare.AlwaysHonored = said
		go func() { _, _ = s.nodeInteraction(context.Background(), bare) }()
		want := "true"
		if said != nil && !*said {
			want = "false"
		}
		if got := ft.waitPending(1)[0]; honored(got) != want {
			t.Fatalf("a node's card without keys (it said %v): always_honored %s", said, honored(got))
		}
		_ = s.resolve(id, proto.Resolution{Allow: &no})
		ft.waitPending(0)
	}

	// A card a hook rule routes has had its keys taken by the node, so nobody keeps its Always, a worker's included: it
	// says false, and an Always answered anyway allows once. The unrouted legacy card keeps its native choice.
	for i, route := range []hookwire.Action{hookwire.AskOwner, hookwire.AskSupervisor} {
		routed := alwaysIx(fmt.Sprintf("ix_r%d", i), "agent")
		routed.HookRoute = string(route)
		heard := make(chan proto.Resolution, 1)
		go func() { r, _ := s.nodeInteraction(context.Background(), routed); heard <- r }()
		if got := ft.waitPending(1)[0]; honored(got) != "false" {
			t.Fatalf("a worker's %s card without keys: always_honored %s", route, honored(got))
		}
		if err := s.resolve(routed.ID, proto.Resolution{Allow: &yes, Always: true}); err != nil {
			t.Fatal(err)
		}
		if r := <-heard; r.Allow == nil || !*r.Allow || r.Always {
			t.Fatalf("an Always on a worker's %s card: %+v", route, r)
		}
		ft.waitPending(0)
	}

	// An assistant conversation's card with no keys (a gated command confirmed whole, #9075): nothing keeps Always there,
	// so false, and an Always answered anyway allows once. By the node's directory, else by the conversation listed.
	m, _ := s.fleetMachine("mac")
	ft.sessions("mac", proto.Session{SessionID: "listed", Agent: "claude", Cwd: m.assistantCwd(), Status: proto.StatusWorking})
	for _, c := range []struct{ id, session, cwd string }{{"ix_whole", "conv", m.assistantCwd()}, {"ix_listed", "listed", ""}} {
		whole := alwaysIx(c.id, c.session)
		whole.Cwd = c.cwd
		heard := make(chan proto.Resolution, 1)
		go func() { r, _ := s.nodeInteraction(context.Background(), whole); heard <- r }()
		if got := ft.waitPending(1)[0]; honored(got) != "false" {
			t.Fatalf("%s: an assistant conversation's card with no keys: always_honored %s", c.id, honored(got))
		}
		if err := s.resolve(c.id, proto.Resolution{Allow: &yes, Always: true}); err != nil {
			t.Fatal(err)
		}
		if r := <-heard; r.Allow == nil || !*r.Allow || r.Always {
			t.Fatalf("%s: an Always on a card that keeps none: %+v", c.id, r)
		}
		ft.waitPending(0)
	}

	// An assistant conversation's card the manager will not remember (only it keeps Always there): false. Without a
	// store, with more keys than are kept, with fields, or a health conversation's (confirmed each time, keys or not).
	many := make([]string, maxAlwaysKeys+1)
	for i := range many {
		many[i] = "tool:Bash"
	}
	fields := alwaysIx("ix_f", "conv", "tool:Bash")
	fields.Fields = []proto.Field{{Key: "password", Label: "Password", Secret: true}}
	for name, got := range map[string]proto.Interaction{
		"no store":           nodeCard(alwaysIx("ix_n", "conv", "tool:Bash"), false, false, true),
		"too many":           nodeCard(alwaysIx("ix_m", "conv", many...), true, false, true),
		"fields":             nodeCard(fields, true, false, true),
		"health":             nodeCard(alwaysIx("ix_h", "conv", "tool:Bash"), true, true, true),
		"health, no keys":    nodeCard(alwaysIx("ix_h2", "conv"), true, true, true),
		"assistant, no keys": nodeCard(alwaysIx("ix_a", "conv"), true, false, true), // a gated command confirmed whole (#9075)
	} {
		if honored(got) != "false" {
			t.Fatalf("%s: always_honored %s", name, honored(got))
		}
	}
	if got := nodeCard(alwaysIx("ix_q", "conv", "tool:Bash"), true, false, true); honored(got) != "true" {
		t.Fatalf("a remembered card: always_honored %s", honored(got))
	}

	// The manager's own cards, through the hub's ask (the extensions' tools, the hub's persona_settings): false, and
	// the tool by its name.
	ctx := context.Background()
	l := s.lang(ctx)
	n := 0
	own := func(ix proto.Interaction) proto.Interaction {
		t.Helper()
		n++
		id := fmt.Sprintf("ix_own%d", n)
		ix.ID, ix.MachineID, ix.SessionID, ix.Kind = id, "mac", "conv", proto.IxPermission
		ix.ExpiresAt = time.Now().Add(time.Hour)
		go func() { _, _ = s.AskCard(ctx, ix) }()
		got := ft.waitPending(1)[0]
		_ = s.resolve(id, proto.Resolution{Allow: &no})
		ft.waitPending(0)
		return got
	}
	// An Always sent for a card that does not keep it (an older app) is dropped: the card was allowed once.
	honestID := "ix_honest"
	heard := make(chan proto.Resolution, 1)
	go func() {
		r, _ := s.AskCard(ctx, proto.Interaction{ID: honestID, MachineID: "mac", SessionID: "conv", Kind: proto.IxPermission,
			ToolName: "computer_run", ExpiresAt: time.Now().Add(time.Hour)})
		heard <- r
	}()
	ft.waitPending(1)
	if err := s.resolve(honestID, proto.Resolution{Allow: &yes, Always: true}); err != nil {
		t.Fatal(err)
	}
	if r := <-heard; r.Allow == nil || !*r.Allow || r.Always {
		t.Fatalf("an Always on a card that keeps none: %+v", r)
	}
	ft.waitPending(0)

	if got := own(proto.Interaction{ToolName: "computer_run"}); honored(got) != "false" || got.ToolTitle != i18n.T(l, "assistant-tool_titles.computer_run") || got.ToolTitle == "" {
		t.Fatalf("computer_run's card: always_honored %s, tool_title %q", honored(got), got.ToolTitle)
	}
	if got := own(proto.Interaction{ToolName: "extension.ui"}); got.ToolTitle != i18n.T(l, "assistant-tool_titles.extension_ui") {
		t.Fatalf("extension.ui's title: %q", got.ToolTitle)
	}
	// A card that says what it keeps (the apps a computer may use) keeps it; a connector's tool has no name here.
	if got := own(proto.Interaction{ToolName: "example_send", AlwaysLabel: "Always allow Example"}); honored(got) != "true" || got.ToolTitle != "" {
		t.Fatalf("a card naming what it keeps: always_honored %s, tool_title %q", honored(got), got.ToolTitle)
	}
	// Not a permission card: nothing to say.
	if got := s.ownCard(ctx, proto.Interaction{Kind: proto.IxQuestion, ToolName: "computer_run"}); honored(got) != "absent" || got.ToolTitle != "" {
		t.Fatalf("a question: always_honored %s, tool_title %q", honored(got), got.ToolTitle)
	}

	// The assistant's own cards (its to-do and health confirmations) the same.
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = s.ask(ctx, proto.Interaction{ID: "ix_todo", MachineID: "mac", SessionID: "conv", Kind: proto.IxPermission,
			ToolName: "todo_update", ExpiresAt: time.Now().Add(time.Hour)})
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		q, ok := s.pendingIx("ix_todo")
		if ok {
			if honored(q) != "false" || q.ToolTitle != i18n.T(l, "assistant-tool_titles.todo_update") {
				t.Fatalf("todo_update's card: always_honored %s, tool_title %q", honored(q), q.ToolTitle)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the to-do card never showed")
		}
		<-time.After(5 * time.Millisecond)
	}
	_ = s.resolve("ix_todo", proto.Resolution{Allow: &no})
	<-done
}

func TestPermissionScopeFromHookToPublishedCardAndAnswer(t *testing.T) {
	for _, tc := range []struct {
		name, tool string
		assistant  bool
		want       proto.AlwaysScope
	}{
		{"directory", "Write", true, proto.AlwaysDirectory},
		{"tool", "Write", false, proto.AlwaysTool},
		{"commands", "Bash", false, proto.AlwaysCommands},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ft := newFleetTest(t)
			ix := alwaysIx("ix_hook", "agent")
			ix.ToolName, ix.ToolInput = tc.tool, json.RawMessage(`{"file_path":"/project/docs/example.md"}`)
			if tc.assistant {
				m, _ := ft.s.fleetMachine(ix.MachineID)
				ix.Cwd = m.assistantCwd()
			}
			claude.HookPermission(&ix, tc.assistant)
			reply := startSupervisorQuestion(t, ft, ix)
			var event assistantwire.FleetInteraction
			if err := json.Unmarshal(ft.toldOf(assistantwire.EventFleetInteraction)[0], &event); err != nil {
				t.Fatal(err)
			}
			card := event.Interaction
			if card.AlwaysScope != tc.want || honored(card) != "true" {
				t.Fatalf("published grant = %s %q", honored(card), card.AlwaysScope)
			}
			if decision, err := ownerfence.ApprovalDecision(card, json.RawMessage(`{"1":"Always allow"}`)); err != nil || decision != assistantwire.ApprovalAlways {
				t.Fatalf("choice = %q, %v", decision, err)
			}
			if err := ft.s.resolve(ix.ID, proto.Resolution{Allow: new(true), Always: true}); err != nil {
				t.Fatal(err)
			}
			if r := <-reply; !r.Allowed() || !r.Always || r.Remembered {
				t.Fatalf("reply = %+v", r)
			}
		})
	}
}

func TestRestrictedPermissionCannotReuseASavedGrant(t *testing.T) {
	ft := newFleetTest(t)
	old := alwaysIx("ix_old", "agent", "tool:Bash")
	ft.s.keepAlways(old, proto.Resolution{Allow: new(true), Always: true})
	if _, ok := ft.s.alwaysAllowed(t.Context(), old); !ok {
		t.Fatal("missing initial grant")
	}
	for _, tc := range []struct {
		name string
		ix   proto.Interaction
	}{
		{"confirm each time", nodeCard(old, true, true, false)},
		{"explicit refusal", nodeCard(proto.Interaction{Kind: proto.IxPermission, SessionID: old.SessionID, AlwaysKeys: old.AlwaysKeys, AlwaysHonored: new(false)}, true, false, true)},
		{"unsupported", nodeCard(proto.Interaction{Kind: proto.IxPermission, SessionID: old.SessionID, Agent: "example", AlwaysHonored: new(true)}, true, false, false)},
		{"no session rule", nodeCard(proto.Interaction{Kind: proto.IxPermission, SessionID: old.SessionID, AgentPrompt: true, AlwaysScope: proto.AlwaysNone}, true, false, false)},
	} {
		ix := tc.ix
		_, err := ownerfence.ApprovalDecision(ix, json.RawMessage(`{"1":"Always allow"}`))
		if _, ok := ft.s.alwaysAllowed(t.Context(), ix); ok || honored(ix) != "false" || ix.AlwaysScope != "" || err == nil {
			t.Errorf("%s: remembered=%v validation=%v card=%+v", tc.name, ok, err, ix)
		}
		if r := honest(ix, proto.Resolution{Allow: new(true), Always: true}); !r.Allowed() || r.Always {
			t.Errorf("%s: stale client answer = %+v", tc.name, r)
		}
	}
}

func TestResumablePermissionLosesAlwaysOnRefusal(t *testing.T) {
	ft := newFleetTest(t)
	ix := alwaysIx("ix_reclaim", "agent", "tool:Bash")
	ix.CreatedAt = time.Now().UTC()
	disconnect := func(card proto.Interaction) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if r, err := ft.s.nodeInteraction(ctx, card); err != nil || !r.Dismiss {
			t.Fatalf("disconnect: %+v, %v", r, err)
		}
	}
	disconnect(ix)
	refusal := ix
	refusal.AlwaysHonored = new(false)
	disconnect(refusal)
	events := ft.toldOf(assistantwire.EventFleetInteraction)
	var last assistantwire.FleetInteraction
	if len(events) != 2 || json.Unmarshal(events[1], &last) != nil || honored(last.Interaction) != "false" {
		t.Fatalf("expected the same card with Always withdrawn: %s", events)
	}
	// This grant was looked up before reconnect but reaches the claim after withdrawal.
	stale := proto.Resolution{Allow: new(true), Always: true, Remembered: true}
	if err := ft.s.resolveRemembered(ix.ID, stale, false); err != errGrantWithdrawn {
		t.Fatalf("stale grant: %v", err)
	}
	if ok, err := ft.s.answerApproval(t.Context(), ix.MachineID, ix.SessionID, ix.ID, assistantwire.ApprovalAlways, ""); ok || err == nil {
		t.Fatal("the previous choice survived reconnect")
	}
	if err := ft.s.resolve(ix.ID, proto.Resolution{Allow: new(true), Always: true}); err != nil {
		t.Fatal(err)
	}
	_, r, err := ft.st.InteractionOutcome(t.Context(), ix.ID)
	if _, reused := ft.s.alwaysAllowed(t.Context(), ix); err != nil || r == nil || !r.Allowed() || r.Always || reused {
		t.Fatalf("outcome = %+v, error = %v, reused = %v", r, err, reused)
	}
}

func TestResumablePermissionBeforeFleetRestore(t *testing.T) {
	db := todoTestDB(t)
	ft := newFleetTestOn(t, db)
	incoming := alwaysIx("ix_early", "agent", "tool:Bash")
	incoming.CreatedAt = time.Now().UTC()
	held := incoming
	projectAlways(&held, proto.AlwaysNone)
	if err := db.InsertInteraction(t.Context(), held); err != nil {
		t.Fatal(err)
	}
	if err := db.AllowAlways(t.Context(), incoming.SessionID, incoming.ToolName, incoming.AlwaysKeys); err != nil {
		t.Fatal(err)
	}
	reply := startSupervisorQuestion(t, ft, incoming)
	ft.s.restoreInteractions(t.Context())
	if card, ok := ft.s.pendingIx(incoming.ID); !ok || honored(card) != "false" || len(card.AlwaysKeys) != 0 {
		t.Fatalf("restored card = %+v, held = %v", card, ok)
	}
	if err := ft.s.resolve(incoming.ID, proto.Resolution{Allow: new(false)}); err != nil {
		t.Fatal(err)
	}
	if r := <-reply; !r.UserDenied() {
		t.Fatalf("reply = %+v", r)
	}
}
