package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/causality"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// taint marks the conversation's turn as one untrusted input reached, with an owner app that can show its cards.
func taint(t *testing.T, s *Service, machine, session string) {
	t.Helper()
	cause := hookwire.CausalContext{RootID: "demo", DispatchGen: 1, Trust: hookwire.TrustExternalUntrusted}
	if err := s.causal.Admit(t.Context(), machine, session, "demo", cause); err != nil {
		t.Fatal(err)
	}
	ownerApp(s, true)
}

func ownerApp(s *Service, connected bool) {
	s.fleet.mu.Lock()
	s.fleet.clients.Elicitation = connected
	s.fleet.mu.Unlock()
}

// answerCards runs call, answers every card it raises as the owner, and returns those cards and call's result.
func answerCards(t *testing.T, s *Service, allow bool, call func(context.Context) proto.ToolResult) ([]proto.Interaction, proto.ToolResult) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	done := make(chan proto.ToolResult, 1)
	go func() { done <- call(ctx) }()
	var cards []proto.Interaction
	seen := map[string]bool{}
	for {
		select {
		case res := <-done:
			return cards, res
		case <-ctx.Done():
			t.Fatalf("no result after %d cards", len(cards))
		case <-time.After(10 * time.Millisecond):
		}
		for _, ix := range s.pendingInteractions() {
			if seen[ix.ID] {
				continue
			}
			seen[ix.ID] = true
			cards = append(cards, ix)
			if err := s.resolveApproved(devicewire.WithOwnerAnswer(ctx), ix.ID, proto.Resolution{Allow: &allow}, nil); err != nil {
				t.Errorf("answer %s: %v", ix.ID, err)
			}
		}
	}
}

// oneUntrustedCard is the owner's only card of the call: private, theirs alone, and it names the taint and the change.
func oneUntrustedCard(t *testing.T, cards []proto.Interaction, shows ...string) proto.Interaction {
	t.Helper()
	if len(cards) != 1 {
		t.Fatalf("the owner was asked %d times: %+v", len(cards), cards)
	}
	ix := cards[0]
	if !ix.Private || ix.HookRoute != string(hookwire.AskOwner) || ix.AlwaysHonored != nil && *ix.AlwaysHonored {
		t.Errorf("card is not the owner's alone: %+v", ix)
	}
	if !strings.Contains(ix.Summary, "untrusted source") && !strings.Contains(ix.Summary, "不受信任来源") {
		t.Errorf("card does not say the turn took in untrusted input: %q", ix.Summary)
	}
	for _, want := range shows {
		if !strings.Contains(ix.Summary, want) {
			t.Errorf("card does not say %q: %q", want, ix.Summary)
		}
	}
	return ix
}

// toldWhy is a refusal that tells the reason, forbids a retry in place and names the way out.
func toldWhy(t *testing.T, res proto.ToolResult, tool, reason string) {
	t.Helper()
	text := resultText(res)
	for _, want := range []string{"requires live owner approval", reason, "Do not retry " + tool + " in this turn", "ask_escalate or report_to_supervisor"} {
		if !strings.Contains(text, want) {
			t.Errorf("refusal does not say %q: %q", want, text)
		}
	}
}

// settingsMain runs settings through the Manager with a real store.
type settingsMain struct {
	s     *Service
	store *managerstore.Store
}

func newTaintedMain(t *testing.T, hello ...func(*fakeHub)) *settingsMain {
	t.Helper()
	m := newSettingsMain(t, "", hello...)
	taint(t, m.s, "server", "conv1")
	return m
}

func newSettingsMain(t *testing.T, mode string, hello ...func(*fakeHub)) *settingsMain {
	t.Helper()
	t.Helper()
	st := todoTestDB(t)
	f := newFakeHub()
	f.hello.Assistant.MachineID, f.hello.Locale = "server", "en"
	for _, set := range hello { // before anything reads it
		set(f)
	}
	devices := newFleetDevs()
	devices.add("server", "Server")
	s := New(Options{Hub: f, Store: func() Store { return st }, Logf: testLogf(t), Devices: devices})
	s.causal = replayDomain(st)
	t.Cleanup(s.mcpSources.Close)
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	main := proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle, PermissionMode: mode}
	f.setSessions("server", main)
	devices.setSessions("server", []proto.Session{main})
	ownerApp(s, true)
	return &settingsMain{s: s, store: st}
}

func (m *settingsMain) settings(args string) func(context.Context) proto.ToolResult {
	return func(ctx context.Context) proto.ToolResult {
		return m.s.mcpCall(ctx, "server", "conv1", "persona_settings", json.RawMessage(args), true)
	}
}

// bricks are the in-force documents of one kind of the manager's bricks.
func (m *settingsMain) bricks(t *testing.T, kind string) string {
	t.Helper()
	rows, err := m.store.ExtensionBricks(t.Context(), kind)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, b := range rows {
		if b.Body != "" {
			out = append(out, b.ID+"="+b.Body)
		}
	}
	slices.Sort(out)
	return strings.Join(out, "\n")
}

const (
	denyHookDemo    = `{"id":"no-push","event":"PreToolCall","match":{"tool_names":["Bash"],"command_regex":"git push"},"handler":{"type":"declarative","action":"deny","reason":"no"}}`
	commandHookDemo = `{"id":"audit","event":"PreToolCall","meta":{"title":"Audit calls"},"handler":{"type":"command","command":["/usr/local/bin/audit","--all"]}}`
	watchHookDemo   = `{"id":"watch","event":"TurnEnd","mode":"observe","handler":{"type":"declarative","action":"pass"}}`
	sourceDemo      = `{"id":"demo","transport":"streamable-http","url":"https://example.com/mcp","approval":"ask","timeout_sec":5,"idle_timeout_sec":300}` // as the domain stores it
)

// approvedSource keeps sourceDemo as an approved MCP source.
func approvedSource(t *testing.T, m *settingsMain) {
	change := []managerstore.SourceChange{{ID: "demo", Body: sourceDemo, Catalog: `[]`}}
	if err := m.store.StageExtensionSources(t.Context(), change, "demo-card"); err != nil {
		t.Fatal(err)
	}
	if err := m.store.SaveExtensionSources(t.Context(), change, "demo-card"); err != nil {
		t.Fatal(err)
	}
}

// Every persona_settings write on untrusted input asks the owner once, and saves nothing unless they allow it: both
// those whose own card asks (widening or not: a narrowing one too, which is saved at once on a trusted turn) and those
// without one.
func TestTaintedSettingsWriteAsksOnce(t *testing.T) {
	const hooks = `{"action":"set","key":"hooks","value":{"version":1,"hooks":[`
	policy := func(t *testing.T, m *settingsMain) string { return m.bricks(t, managerstore.BrickPolicy) }
	hookRows := func(t *testing.T, m *settingsMain) string { return m.bricks(t, managerstore.BrickHook) }
	allRows := func(t *testing.T, m *settingsMain) string {
		return policy(t, m) + hookRows(t, m) + m.bricks(t, managerstore.BrickSource)
	}
	const bundle = `{"action":"set","key":"lego_bundle","value":{`
	const denyA2A = `"tool_policy":{"version":1,"roles":{"worker":{"deny":["a2a_create"]}}}`
	for _, tc := range []struct {
		name, args string
		setup      func(t *testing.T, m *settingsMain)
		state      func(t *testing.T, m *settingsMain) string
		shows      []string
	}{
		{name: "tool policy that widens", state: policy, shows: []string{"may now use todo_create"},
			args: `{"action":"set","key":"tool_policy","value":{"version":1,"roles":{"worker":{"allow":["todo_create"],"deny":["a2a_create"]}}}}`},
		{name: "tool policy that only narrows", state: policy, shows: []string{"may no longer use a2a_create"},
			args: `{"action":"set","key":"tool_policy","value":{"version":1,"roles":{"worker":{"deny":["a2a_create"]}}}}`},
		{name: "hook that runs a command", state: hookRows, shows: []string{"runs /usr/local/bin/audit --all"},
			args: hooks + commandHookDemo + `]}}`},
		{name: "hook that only denies", state: hookRows, shows: []string{"Add no-push", "refuses it"},
			args: hooks + denyHookDemo + `]}}`},
		{name: "removing a hook that only watches", state: hookRows, shows: []string{"Remove watch"},
			args: `{"action":"remove","key":"hooks","id":"watch"}`,
			setup: func(t *testing.T, m *settingsMain) {
				if _, err := m.store.CommitExtensionBrick(t.Context(), managerstore.BrickHook, "watch", watchHookDemo, 0); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "removing an MCP source", shows: []string{"demo"},
			args:  `{"action":"remove","key":"mcp_sources","id":"demo"}`,
			state: func(t *testing.T, m *settingsMain) string { return m.bricks(t, managerstore.BrickSource) },
			setup: approvedSource},
		{name: "lego bundle that only narrows", state: allRows, shows: []string{"may no longer use a2a_create", "Add no-push"},
			args: bundle + denyA2A + `,"hooks":` + denyHookDemo + `}}`},
		{name: "lego bundle that widens", state: allRows, shows: []string{"may now use todo_create"},
			args: bundle + `"tool_policy":{"version":1,"roles":{"worker":{"allow":["todo_create"]}}}}}`},
		{name: "lego bundle that removes an MCP source", state: allRows, shows: []string{"demo", "may no longer use a2a_create"},
			args: bundle + `"mcp_sources":{"version":1,"sources":[]},` + denyA2A + `}}`, setup: approvedSource},
		{name: "about me, which has no card of its own", shows: []string{"set assistant.notes\nPrefers short replies."},
			args:  `{"action":"set","key":"assistant.notes","value":"Prefers short replies."}`,
			state: func(t *testing.T, m *settingsMain) string { return m.s.notes(t.Context()) }},
	} {
		for _, allow := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/allow=%t", tc.name, allow), func(t *testing.T) {
				t.Parallel()
				m := newTaintedMain(t)
				if tc.setup != nil {
					tc.setup(t, m)
				}
				before := tc.state(t, m)
				cards, res := answerCards(t, m.s, allow, m.settings(tc.args))
				oneUntrustedCard(t, cards, tc.shows...)
				after := tc.state(t, m)
				if !allow {
					if after != before {
						t.Errorf("saved without the owner:\n%s\nwas:\n%s", after, before)
					}
					toldWhy(t, res, "persona_settings", "the owner declined it")
					return
				}
				if res.IsError || after == before {
					t.Errorf("allowed, not saved: %s", resultText(res))
				}
			})
		}
	}
}

func TestTaintedLauncherSettingsAskOnce(t *testing.T) {
	ft, call := launcherMain(t)
	fleetSettled(ft.s) // The working session queues a turn start that reads the current domain.
	ft.s.causal = replayDomain(todoTestDB(t))
	taint(t, ft.s, "mac", "s1")
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"first"}]}`)
	}))
	defer gateway.Close()
	run := func(args string) func(context.Context) proto.ToolResult {
		return func(context.Context) proto.ToolResult { return call(args) }
	}
	state := func() string {
		var out []string
		for _, l := range ft.s.storedLaunchers(t.Context()) {
			out = append(out, l.Name+" "+l.DisplayName)
		}
		return strings.Join(out, ",")
	}
	add := func(name string) string {
		return fmt.Sprintf(`{"action":"add","key":"launchers","value":{"name":%q,"model":"first","base_url":%q,"key_mode":"placeholder"}}`, name, gateway.URL)
	}
	for _, tc := range []struct{ args, shows string }{
		{add("sample"), gateway.URL},
		{`{"action":"set","key":"launchers","value":{"name":"sample","display_name":"Renamed"}}`, "Renamed"}, // saved at once on a trusted turn
		{add("spare"), "spare"}, // the first one is in use by the manager's own model uses, this one is not
		{`{"action":"remove","key":"launchers","value":{"name":"spare"}}`, "spare"},
	} {
		for _, allow := range []bool{false, true} {
			before := state()
			cards, res := answerCards(t, ft.s, allow, run(tc.args))
			oneUntrustedCard(t, cards, tc.shows)
			if after := state(); (after != before) != allow {
				t.Errorf("allow=%t %s: launchers %q, were %q (%s)", allow, tc.args, after, before, resultText(res))
			}
			if !allow {
				toldWhy(t, res, "persona_settings", "the owner declined it")
			}
		}
	}
}

func TestTaintedModelSettingAsksOnce(t *testing.T) {
	s, f, _ := modelService(t)
	f.launcherList = []proto.Launcher{{Name: "claude", Source: "zshrc"}}
	f.setSessions("server", proto.Session{SessionID: "c1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	s.causal = replayDomain(todoTestDB(t))
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.claude"})
	taint(t, s, "server", "c1")
	// A mode without a card of its own, then bypassPermissions, then a change made while it is already that: the last
	// is saved at once on a trusted turn.
	for _, value := range []string{`{"permission_mode":"plan"}`, `{"permission_mode":"bypassPermissions"}`,
		`{"permission_mode":"bypassPermissions","effort":"high"}`} {
		run := func(ctx context.Context) proto.ToolResult {
			return s.Tool(ctx, ToolCall{Name: "persona_settings", MachineID: "server", SessionID: "c1",
				Arguments: json.RawMessage(`{"action":"set","key":"models.agent.new","value":` + value + `}`)})
		}
		for _, allow := range []bool{false, true} {
			before := modelRecordOf(t, s, "agent.new")
			cards, res := answerCards(t, s, allow, run)
			oneUntrustedCard(t, cards, "agent.new")
			if after := modelRecordOf(t, s, "agent.new"); (after != before) != allow {
				t.Errorf("allow=%t %s: saved %+v, was %+v (%s)", allow, value, after, before, resultText(res))
			}
			if !allow {
				toldWhy(t, res, "persona_settings", "the owner declined it")
			}
		}
	}
}

// W2-2: the three ways the owner's approval does not come read differently, each with what to do instead.
func TestTaintFenceRefusalsSayWhy(t *testing.T) {
	const notes = `{"action":"set","key":"assistant.notes","value":"Prefers short replies."}`
	const policy = `{"action":"set","key":"tool_policy","value":{"version":1,"roles":{"worker":{"deny":["a2a_create"]}}}}`
	t.Run("denied", func(t *testing.T) {
		m := newTaintedMain(t)
		_, res := answerCards(t, m.s, false, m.settings(notes))
		toldWhy(t, res, "persona_settings", "the owner declined it")
		_, res = answerCards(t, m.s, false, func(ctx context.Context) proto.ToolResult {
			return m.s.mcpCall(ctx, "server", "conv1", "machine_exec", json.RawMessage(`{"machine":"server","command":"echo demo"}`), true)
		})
		toldWhy(t, res, "machine_exec", "the owner declined it")
	})
	t.Run("offline", func(t *testing.T) {
		m := newTaintedMain(t)
		ownerApp(m.s, false)
		for _, args := range []string{notes, policy} { // no card, not even for one with a card of its own
			cards, res := answerCards(t, m.s, true, m.settings(args))
			if len(cards) != 0 {
				t.Errorf("offline raised %d cards", len(cards))
			}
			toldWhy(t, res, "persona_settings", "no owner app can be shown the card now")
		}
		if m.s.notes(t.Context()) != "" || m.bricks(t, managerstore.BrickPolicy) != "" {
			t.Error("saved with nobody to ask")
		}
	})
	t.Run("timed out", func(t *testing.T) {
		m := newTaintedMain(t, func(f *fakeHub) { f.hello.Notify.HookTimeoutMS = 50 })
		res := m.settings(notes)(t.Context())
		toldWhy(t, res, "persona_settings", "ended without an answer")
		if m.s.notes(t.Context()) != "" {
			t.Error("saved with no answer")
		}
	})
}

// The settings card that stands for the fence's keeps the fence's rules: unattended it expires and saves nothing, and
// neither an answer that is not the owner's nor an Always saves.
func TestTaintedSettingsCardStaysTheOwners(t *testing.T) {
	const widen = `{"action":"set","key":"tool_policy","value":{"version":1,"roles":{"worker":{"allow":["todo_create"]}}}}`
	oldInitial, oldWaiting := approvalInitialWait, approvalWaitingWindow
	t.Cleanup(func() { approvalInitialWait, approvalWaitingWindow = oldInitial, oldWaiting })
	m := newTaintedMain(t)

	approvalInitialWait, approvalWaitingWindow = 20*time.Millisecond, 80*time.Millisecond
	res := m.settings(widen)(t.Context())
	if !strings.Contains(resultText(res), "do not retry the tool or create another approval") {
		t.Errorf("unanswered: %s", resultText(res))
	}
	waitFor(t, "the card to expire", func() bool { return len(m.s.pendingInteractions()) == 0 })

	approvalInitialWait, approvalWaitingWindow = time.Minute, time.Minute
	done := make(chan proto.ToolResult, 1)
	go func() { done <- m.settings(widen)(t.Context()) }()
	waitFor(t, "the card", func() bool { return len(m.s.pendingInteractions()) == 1 })
	id, allow := m.s.pendingInteractions()[0].ID, true
	owner := devicewire.WithOwnerAnswer(t.Context())
	for name, err := range map[string]error{
		"not the owner": m.s.resolveApproved(t.Context(), id, proto.Resolution{Allow: &allow}, nil),
		"always":        m.s.resolveApproved(owner, id, proto.Resolution{Allow: &allow, Always: true}, nil),
		"the assistant": m.s.resolveApproved(owner, id, proto.Resolution{Allow: &allow, AnsweredBy: proto.AnsweredByAssistant}, nil),
	} {
		if err == nil {
			t.Errorf("%s answered the card", name)
		}
	}
	if len(m.s.pendingInteractions()) != 1 || m.bricks(t, managerstore.BrickPolicy) != "" {
		t.Fatal("the card did not stay the owner's to answer")
	}
	deny := false
	if err := m.s.resolveApproved(owner, id, proto.Resolution{Allow: &deny}, nil); err != nil {
		t.Fatal(err)
	}
	toldWhy(t, <-done, "persona_settings", "the owner declined it")
}

// On a trusted turn nothing changes: a narrowing write is saved at once and a widening one asks on its own card, which
// says nothing of untrusted input. A dry run on an untrusted turn still asks the fence's card.
func TestSettingsCardsOnATrustedTurn(t *testing.T) {
	const narrow = `{"action":"set","key":"tool_policy","value":{"version":1,"roles":{"worker":{"deny":["a2a_create"]}}}}`
	m := newTaintedMain(t)
	cards, res := answerCards(t, m.s, true, m.settings(strings.Replace(narrow, `"action":"set"`, `"action":"set","dry_run":true`, 1)))
	oneUntrustedCard(t, cards, "set tool_policy")
	if res.IsError || m.bricks(t, managerstore.BrickPolicy) != "" {
		t.Fatalf("dry run: %s", resultText(res))
	}

	m = newTaintedMain(t)
	m.s.causal = replayDomain(todoTestDB(t)) // no untrusted input
	cards, res = answerCards(t, m.s, true, m.settings(narrow))
	if res.IsError || len(cards) != 0 || m.bricks(t, managerstore.BrickPolicy) == "" {
		t.Fatalf("narrowing: %d cards, %s", len(cards), resultText(res))
	}
	cards, res = answerCards(t, m.s, true, m.settings(strings.Replace(narrow, `"deny":["a2a_create"]`, `"allow":["todo_create"]`, 1)))
	if res.IsError || len(cards) != 1 || cards[0].Private || strings.Contains(cards[0].Summary, "untrusted") {
		t.Fatalf("widening: %+v, %s", cards, resultText(res))
	}
}

// A revert names its setting only inside its token: the card still says what it restores, and is the only one.
func TestTaintedRevertAsksOnce(t *testing.T) {
	m := newTaintedMain(t)
	m.s.causal = replayDomain(todoTestDB(t)) // trusted until the taint below
	token := func(args string) string {
		t.Helper()
		_, res := answerCards(t, m.s, true, m.settings(args))
		found := revertTokenRe.FindStringSubmatch(resultText(res))
		if found == nil {
			t.Fatalf("no revert_token: %s", resultText(res))
		}
		return found[1]
	}
	token(`{"action":"set","key":"assistant.idle_close_hours","value":5}`)
	hours := token(`{"action":"set","key":"assistant.idle_close_hours","value":6}`)
	policy := token(`{"action":"set","key":"tool_policy","value":{"version":1,"roles":{"worker":{"deny":["a2a_create"]}}}}`)
	bundle := token(`{"action":"set","key":"lego_bundle","value":{"hooks":` + denyHookDemo + `}}`)
	taint(t, m.s, "server", "conv1")
	for _, tc := range []struct{ token, shows string }{
		{hours, "revert assistant.idle_close_hours\n5"},
		{policy, "a2a_create"}, // the policy's own card
		{bundle, "Remove no-push"},
	} {
		state := func() string {
			return m.bricks(t, managerstore.BrickPolicy) + m.bricks(t, managerstore.BrickHook) + m.s.settings(t.Context()).idleCloseAfter().String()
		}
		before := state()
		cards, res := answerCards(t, m.s, false, m.settings(`{"action":"revert","value":"`+tc.token+`"}`))
		oneUntrustedCard(t, cards, tc.shows)
		if after := state(); after != before {
			t.Errorf("reverted without the owner: %s", resultText(res))
		}
		toldWhy(t, res, "persona_settings", "the owner declined it")
	}
}

// Setting what is in force withdraws a change that waits on the owner: a write too, so on untrusted input the change
// stays waiting.
func TestTaintedSetOfWhatIsInForceKeepsTheWaitingChange(t *testing.T) {
	oldInitial, oldWaiting := approvalInitialWait, approvalWaitingWindow
	t.Cleanup(func() { approvalInitialWait, approvalWaitingWindow = oldInitial, oldWaiting })
	approvalInitialWait, approvalWaitingWindow = 20*time.Millisecond, time.Minute
	for _, tc := range []struct {
		name, kind, id    string
		widening, inForce string
		setup             func(t *testing.T, m *settingsMain)
	}{
		{name: "tool policy", kind: managerstore.BrickPolicy, id: "roles",
			widening: `{"action":"set","key":"tool_policy","value":{"version":1,"roles":{"worker":{"allow":["todo_create"]}}}}`,
			inForce:  `{"action":"set","key":"tool_policy","value":{"version":1,"roles":{}}}`},
		{name: "hooks", kind: managerstore.BrickHook, id: "watch",
			widening: `{"action":"set","key":"hooks","value":{"version":1,"hooks":[` +
				`{"id":"watch","event":"TurnEnd","handler":{"type":"command","command":["/usr/local/bin/audit"]}}]}}`,
			inForce: `{"action":"set","key":"hooks","value":{"version":1,"hooks":[` + watchHookDemo + `]}}`,
			setup: func(t *testing.T, m *settingsMain) {
				if _, err := m.store.CommitExtensionBrick(t.Context(), managerstore.BrickHook, "watch", watchHookDemo, 0); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "lego bundle", kind: managerstore.BrickHook, id: "watch",
			widening: `{"action":"set","key":"hooks","value":{"version":1,"hooks":[` +
				`{"id":"watch","event":"TurnEnd","handler":{"type":"command","command":["/usr/local/bin/audit"]}}]}}`,
			inForce: `{"action":"set","key":"lego_bundle","value":{"hooks":` + watchHookDemo + `}}`,
			setup: func(t *testing.T, m *settingsMain) {
				if _, err := m.store.CommitExtensionBrick(t.Context(), managerstore.BrickHook, "watch", watchHookDemo, 0); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "mcp source", kind: managerstore.BrickSource, id: "demo",
			widening: `{"action":"set","key":"mcp_sources","value":` + strings.Replace(sourceDemo, "/mcp", "/other", 1) + `}`,
			inForce:  `{"action":"set","key":"mcp_sources","value":` + sourceDemo + `}`,
			setup:    approvedSource},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTaintedMain(t)
			m.s.causal = replayDomain(todoTestDB(t)) // the change that waits was asked for on a trusted turn
			if tc.setup != nil {
				tc.setup(t, m)
			}
			pending := func() string {
				b, _, err := m.store.ExtensionBrick(t.Context(), tc.kind, tc.id)
				if err != nil {
					t.Fatal(err)
				}
				return b.PendingDigest
			}
			res := m.settings(tc.widening)(t.Context())
			waiting := pending()
			if waiting == "" {
				t.Fatalf("no change waits: %s", resultText(res))
			}
			taint(t, m.s, "server", "conv1")
			res = m.settings(tc.inForce)(t.Context())
			if res.IsError || pending() != waiting {
				t.Errorf("the waiting change was withdrawn without the owner: %s", resultText(res))
			}
			deny := false // the card's timer must not outlive the test
			for _, ix := range m.s.pendingInteractions() {
				if err := m.s.resolveApproved(devicewire.WithOwnerAnswer(t.Context()), ix.ID, proto.Resolution{Allow: &deny}, nil); err != nil {
					t.Error(err)
				}
			}
		})
	}
}

// The fence leaves a write to its own card only where that card is certain to be asked.
func TestAsksOwnerItself(t *testing.T) {
	s, _, _ := modelService(t)
	for args, want := range map[string]bool{
		`{"action":"set","key":"tool_policy"}`:                                                      true,
		`{"action":"set","key":"lego_bundle"}`:                                                      true,
		`{"action":"revert","key":"lego_bundle"}`:                                                   true,
		`{"action":"set","key":"lego_bundle","dry_run":true}`:                                       false,
		`{"action":"describe","key":"lego_bundle"}`:                                                 false,
		`{"action":"revert","key":"hooks"}`:                                                         true,
		`{"action":"remove","key":"mcp_sources"}`:                                                   true,
		`{"action":"add","key":"launchers"}`:                                                        true,
		`{"action":"set","key":"launchers"}`:                                                        true,
		`{"action":"remove","key":"launchers"}`:                                                     true,
		`{"action":"import","key":"launchers","value":{"machine":"m","alias":"a"}}`:                 true,
		`{"action":"set","key":"models.agent.new","value":{"permission_mode":"bypassPermissions"}}`: true,
		`{"action":"set","key":"tool_policy","dry_run":true}`:                                       false,
		`{"action":"export","key":"tool_policy"}`:                                                   false,
		`{"action":"import","key":"launchers","value":{"machine":"m"}}`:                             false,
		`{"action":"import","key":"launchers","value":{"machine":"m","alias":" "}}`:                 false,
		`{"action":"sync","key":"launchers"}`:                                                       false,
		`{"action":"restore","key":"launchers"}`:                                                    false,
		`{"action":"test","key":"models.agent.new"}`:                                                false,
		`{"action":"set","key":"models.agent.new","value":{"permission_mode":"plan"}}`:              false,
		`{"action":"set","key":"models.zzz","value":{"permission_mode":"bypassPermissions"}}`:       false, // the hub's
		`{"action":"set","key":"model_config.kb"}`:                                                  false,
		`{"action":"set","key":"assistant.notes"}`:                                                  false,
		`{"action":"set","key":"connections.a2a"}`:                                                  false,
		`{"action":"set","key":"agents.blocked_claude_dirs"}`:                                       false,
		`{"action":"revert","value":"rv1.unknown"}`:                                                 false,
		`not json`: false,
	} {
		if got := s.asksOwnerItself(json.RawMessage(args)); got != want {
			t.Errorf("%s: %t, want %t", args, got, want)
		}
	}
}

const inboxObserver = `{"id":"alert-triage","event":"InboxReceived","mode":"observe","match":{"sources":["http:alerts"]},"handler":{"type":"agent","target":{"kind":"main"}}}`

func settingsSource(t *testing.T, onList func()) string {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var result string
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"demo","version":"1"}}`
		case "tools/list":
			if onList != nil {
				onList()
			}
			result = `{"tools":[{"name":"get-item","inputSchema":{"type":"object"}}]}`
		default:
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
	}))
	t.Cleanup(upstream.Close)
	return fmt.Sprintf(`{"id":"sample","transport":"streamable-http","url":%q}`, upstream.URL)
}

func TestTaintDuringDiscoveryStopsTheWholeChange(t *testing.T) {
	for _, key := range []string{"mcp_sources", "lego_bundle"} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			m := newSettingsMain(t, proto.ModeBypass)
			value := settingsSource(t, func() {
				cause := hookwire.CausalContext{RootID: "inbox", Trust: hookwire.TrustExternalUntrusted}
				if err := m.s.causal.Admit(t.Context(), "server", "conv1", "inbox", cause); err != nil {
					t.Error(err)
				}
			})
			if key == "lego_bundle" {
				value = `{"mcp_sources":` + value + `,"hooks":` + commandHookDemo + `}`
			}
			res := m.settings(fmt.Sprintf(`{"action":"set","key":%q,"value":%s}`, key, value))(t.Context())
			if !res.IsError || m.bricks(t, managerstore.BrickSource) != "" || m.bricks(t, managerstore.BrickHook) != "" {
				t.Fatalf("late taint: %s", resultText(res))
			}
		})
	}
}

func TestMainSettingsAuthority(t *testing.T) {
	const policy = `{"version":1,"roles":{"worker":{"allow":["todo_create"]}}}`
	source := settingsSource(t, nil)
	for _, tc := range []struct {
		key, value string
		kinds      []string
	}{
		{"hooks", inboxObserver, []string{managerstore.BrickHook}},
		{"tool_policy", policy, []string{managerstore.BrickPolicy}},
		{"mcp_sources", source, []string{managerstore.BrickSource}},
		{"lego_bundle", `{"mcp_sources":` + source + `,"tool_policy":` + policy + `,"hooks":` + commandHookDemo + `}`, []string{managerstore.BrickSource, managerstore.BrickPolicy, managerstore.BrickHook}},
	} {
		t.Run(tc.key, func(t *testing.T) {
			m := newSettingsMain(t, proto.ModeBypass)
			for _, dry := range []bool{true, false} {
				args := fmt.Sprintf(`{"action":"set","key":%q,"value":%s,"dry_run":%t}`, tc.key, tc.value, dry)
				cards, res := answerCards(t, m.s, false, m.settings(args))
				text := resultText(res)
				var receipt struct {
					Approval *bool           `json:"requires_approval"`
					Token    json.RawMessage `json:"revert_token"`
				}
				if res.IsError || len(cards) != 0 || json.Unmarshal([]byte(strings.TrimPrefix(text, "receipt: ")), &receipt) != nil {
					t.Fatalf("dry=%t cards=%d: %s", dry, len(cards), text)
				}
				for _, kind := range tc.kinds {
					if (m.bricks(t, kind) == "") != dry {
						t.Fatalf("dry=%t: wrong state for %s", dry, kind)
					}
				}
				if dry {
					if receipt.Approval == nil || *receipt.Approval || strings.Contains(text, `"requires_approval":true`) {
						t.Errorf("preview: %s", text)
					}
					continue
				}
				if len(receipt.Token) == 0 || slices.Contains(tc.kinds, managerstore.BrickSource) && !strings.Contains(text, "sample_get_item") {
					t.Fatalf("save: %s", text)
				}
				cards, res = answerCards(t, m.s, false, m.settings(fmt.Sprintf(`{"action":"revert","value":%s}`, receipt.Token)))
				if len(cards) != 0 || res.IsError {
					t.Fatalf("undo cards=%d: %s", len(cards), resultText(res))
				}
				for _, kind := range tc.kinds {
					if got := m.bricks(t, kind); got != "" && !strings.Contains(got, `"roles":{}`) {
						t.Errorf("undo left %s", got)
					}
				}
			}
		})
	}
}

func TestMainSettingsFence(t *testing.T) {
	const hook = `{"action":"set","key":"hooks","value":` + inboxObserver + `}`
	for _, tc := range []struct {
		name, mode, args string
		tainted          bool
	}{
		{"lower mode", "plan", hook, false},
		{"tainted observer", proto.ModeBypass, hook, true},
		{"tainted plain setting", proto.ModeBypass, `{"action":"set","key":"assistant.notes","value":"Sample"}`, true},
		{"tainted narrowing policy", proto.ModeBypass, `{"action":"set","key":"tool_policy","value":{"version":1,"roles":{"worker":{"deny":["a2a_create"]}}}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newSettingsMain(t, tc.mode)
			if tc.tainted {
				taint(t, m.s, "server", "conv1")
			}
			cards, res := answerCards(t, m.s, false, m.settings(tc.args))
			if len(cards) != 1 || m.s.notes(t.Context()) != "" || m.bricks(t, managerstore.BrickHook) != "" || m.bricks(t, managerstore.BrickPolicy) != "" {
				t.Fatalf("denied, cards=%d: %s", len(cards), resultText(res))
			}
			if tc.tainted {
				oneUntrustedCard(t, cards)
			}
		})
	}
}

func TestMainSettingsRespectCallAuthority(t *testing.T) {
	const args = `{"action":"set","key":"hooks","value":` + inboxObserver + `}`
	m := newSettingsMain(t, proto.ModeBypass)
	run := m.settings(args)
	cards, _ := answerCards(t, m.s, false, func(ctx context.Context) proto.ToolResult {
		proof := testSourcePermission("conv1", "persona_settings", json.RawMessage(args), "prompting")
		return run(devicewire.WithSourcePermission(ctx, proof))
	})
	if len(cards) != 1 || m.bricks(t, managerstore.BrickHook) != "" {
		t.Fatal("the listed mode overrode the call's lower permission")
	}
	cards, _ = answerCards(t, m.s, false, func(ctx context.Context) proto.ToolResult {
		return run(causality.WithContext(ctx, hookwire.CausalContext{RootID: "room:demo", Trust: hookwire.TrustExternalUntrusted}))
	})
	oneUntrustedCard(t, cards)
	if m.bricks(t, managerstore.BrickHook) != "" {
		t.Fatal("the stored turn overrode untrusted call input")
	}
}

func TestMainSettingsSecrets(t *testing.T) {
	for key, value := range map[string]string{
		"mcp_sources": `{"id":"demo","transport":"stdio","command":["/demo"],"secret_env":["TOKEN"]}`,
		"lego_bundle": `{"mcp_sources":{"id":"demo","transport":"streamable-http","url":"https://example.com/mcp","secret_headers":["Authorization"]},"hooks":` + commandHookDemo + `}`,
	} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			m := newSettingsMain(t, proto.ModeBypass)
			args := fmt.Sprintf(`{"action":"set","key":%q,"value":%s`, key, value)
			dry := m.settings(args + `,"dry_run":true}`)(t.Context())
			if dry.IsError || !strings.Contains(resultText(dry), `"requires_approval":true`) {
				t.Fatalf("preview: %s", resultText(dry))
			}
			cards, res := answerCards(t, m.s, false, m.settings(args+"}"))
			if len(cards) != 1 || len(cards[0].Fields) != 1 || !cards[0].Fields[0].Secret || m.bricks(t, managerstore.BrickSource) != "" || m.bricks(t, managerstore.BrickHook) != "" {
				t.Fatalf("secret cards=%d: %s", len(cards), resultText(res))
			}
		})
	}
}

func TestMainLauncherAuthority(t *testing.T) {
	ft, _ := launcherMain(t)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"data":[{"id":"first"}]}`) }))
	defer gateway.Close()
	for _, mode := range []string{"placeholder", "owner"} {
		raw := json.RawMessage(fmt.Sprintf(`{"action":"add","key":"launchers","value":{"name":%q,"model":"first","base_url":%q,"key_mode":%q}}`, mode, gateway.URL, mode))
		cards, res := answerCards(t, ft.s, false, func(ctx context.Context) proto.ToolResult {
			return launcherRequest(t, ft.s, raw, testSourcePermission("s1", "persona_settings", raw, "bypass"))
		})
		if mode == "placeholder" {
			if len(cards) != 0 || res.IsError || !strings.Contains(resultText(res), `"saved":`) {
				t.Errorf("placeholder cards=%d: %s", len(cards), resultText(res))
			}
		} else if len(cards) != 1 || len(cards[0].Fields) != 1 || !cards[0].Fields[0].Secret {
			t.Errorf("owner cards=%d: %s", len(cards), resultText(res))
		}
	}
}

func TestMainModelAuthority(t *testing.T) {
	s, f, _ := modelService(t)
	f.launcherList = []proto.Launcher{{Name: "codex", Source: "zshrc", Agent: "codex"}}
	f.setSessions("server", proto.Session{SessionID: "c1", MachineID: "server", Assistant: true, Status: proto.StatusIdle, PermissionMode: proto.ModeBypass})
	setSettings(t, s, func(v *Settings) { v.Main = "c1"; v.MachineID = "server" })
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.codex"})
	run := func(ctx context.Context) proto.ToolResult {
		return s.Tool(ctx, ToolCall{Name: "persona_settings", MachineID: "server", SessionID: "c1", Arguments: json.RawMessage(`{"action":"set","key":"models.agent.new","value":{"permission_mode":"bypassPermissions"}}`)})
	}
	cards, res := answerCards(t, s, false, run)
	if len(cards) != 0 || res.IsError || !strings.Contains(resultText(res), "revert_token") || modelRecordOf(t, s, "agent.new").Binding.PermissionMode != proto.ModeBypass {
		t.Fatalf("cards=%d, %s", len(cards), resultText(res))
	}
}
