package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

// commandInputCardOf is a node's command-input card for session s1 (node/agyinput.go), in the node's own words.
func commandInputCardOf(id string) proto.Interaction {
	input, _ := json.Marshal(proto.CommandInput{Command: "example-cli login", Task: "task-7",
		Prompt: "Enter the authorization code:", Output: "visit https://auth.example.com/authorize", Masked: true})
	return proto.Interaction{ID: id, SessionID: "s1", Kind: proto.IxPermission, ToolName: proto.CommandInputTool,
		ToolInput: input, Agent: "agy", AgentLabel: "Antigravity", Summary: "node words",
		Fields:    []proto.Field{{Key: proto.CommandInputField, Label: "Enter the authorization code:", Secret: true}},
		CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().Add(time.Hour).UTC()}
}

// A command-input card comes only from a node's card list, in the node's shape: a hook's interaction.create or an
// extension's fleet.ask naming the tool is refused, and so is a listed card in another shape (a field that is not
// secret would keep what is typed in the history).
func TestCommandInputCardOnlyFromTheNodesList(t *testing.T) {
	ft, _ := newCardFleet(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	params, _ := json.Marshal(map[string]any{"interaction": commandInputCardOf("ci_hook")})
	if _, handled, err := ft.s.NodeRequest(ctx, "mac", "interaction.create", params); !handled || !errors.Is(err, errReservedCard) {
		t.Fatalf("interaction.create: handled %v, err %v; want it refused", handled, err)
	}
	if _, err := ft.s.askHub(ctx, commandInputCardOf("ci_ext")); !errors.Is(err, errReservedCard) {
		t.Fatalf("fleet.ask: err %v, want it refused", err)
	}
	plain := commandInputCardOf("ci_plain")
	plain.Fields[0].Secret = false
	optional := commandInputCardOf("ci_optional")
	optional.Fields[0].Optional = true
	other := commandInputCardOf("ix_other")
	listCodex(ft.s, plain, optional, other)
	if got := pendingIDs(ft.s); len(got) != 0 {
		t.Fatalf("cards in another shape were kept: %v", got)
	}
	if told := ft.toldOf(assistantwire.EventFleetInteraction); len(told) != 0 {
		t.Fatalf("the phone was told of %d forged cards", len(told))
	}
}

// The node's card reaches the apps in the owner's language: what it asks, the tool's name, the prompt as the label of
// its one secret, required field, and nothing that grants more than this one answer.
func TestCommandInputCardInTheOwnersLanguage(t *testing.T) {
	ft, _ := newCardFleet(t, false)
	ft.f.mu.Lock()
	ft.f.hello.Locale = string(i18n.En)
	ft.f.mu.Unlock()
	ix := commandInputCardOf("ci_0123456789abcdef")
	ix.AlwaysLabel = "always"
	listCodex(ft.s, ix)
	cards := ft.s.pendingInteractions()
	if len(cards) != 1 {
		t.Fatalf("pending %+v", cards)
	}
	got := cards[0]
	if got.Summary != "A command is waiting for your input: Enter the authorization code:" || got.ToolTitle != "Command input" ||
		got.AlwaysLabel != "" || got.AlwaysHonored != nil || got.MachineID != "mac" {
		t.Fatalf("card: %+v", got)
	}
	if len(got.Fields) != 1 || got.Fields[0].Label != "Enter the authorization code:" || !got.Fields[0].Secret || got.Fields[0].Optional ||
		got.Fields[0].Placeholder != "Type what the command asks for" {
		t.Fatalf("fields: %+v", got.Fields)
	}
	if told := ft.toldOf(assistantwire.EventFleetInteraction); len(told) != 1 || strings.Contains(string(told[0]), "node words") {
		t.Fatalf("told %d cards: %s", len(told), told)
	}
}

// The line goes to the node as a Codex card's answer does, and the card ends once the node typed it.
func TestCommandInputAnswerGoesToTheNode(t *testing.T) {
	ft, n := newCardFleet(t, false)
	listCodex(ft.s, commandInputCardOf("ci_0123456789abcdef"))
	yes := true
	if err := ft.s.resolve("ci_0123456789abcdef", proto.Resolution{Allow: &yes,
		Values: map[string]string{proto.CommandInputField: "test-code-123"}}); err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	got := n.answers
	n.mu.Unlock()
	if len(got) != 1 || got[0]["id"] != "ci_0123456789abcdef" || got[0]["session_id"] != "s1" {
		t.Fatalf("node asked %v", got)
	}
	r, _ := got[0]["resolution"].(map[string]any)
	if values, _ := r["values"].(map[string]any); values[proto.CommandInputField] != "test-code-123" {
		t.Fatalf("resolution %v", r)
	}
	if len(pendingIDs(ft.s)) != 0 {
		t.Fatalf("still pending after the line went in: %v", pendingIDs(ft.s))
	}
}

// A refusal reaches whoever answered in their language and the card stays answerable; a prompt that moved on ends it.
func TestCommandInputRefusals(t *testing.T) {
	yes := true
	answer := proto.Resolution{Allow: &yes, Values: map[string]string{proto.CommandInputField: "test-code-123"}}
	for code, key := range map[string]string{
		"command_input_unreachable": "command-input.unreachable",
		"command_input_refused":     "command-input.refused_plain",
		"command_input_unconfirmed": "command-input.unconfirmed",
		"command_input_line":        "command-input.line_control",
	} {
		ft, n := newCardFleet(t, false)
		listCodex(ft.s, commandInputCardOf("ci_0123456789abcdef"))
		n.mu.Lock()
		n.err = &rpc.Error{Code: code, Message: "node words"}
		n.mu.Unlock()
		err := ft.s.resolve("ci_0123456789abcdef", answer)
		var m *i18n.Message
		if !errors.As(err, &m) || m.Key != key {
			t.Fatalf("%s: err %v, want %s", code, err, key)
		}
		if pendingIDs(ft.s)["ci_0123456789abcdef"] == "" {
			t.Fatalf("%s: the card did not stay", code)
		}
	}
	ft, n := newCardFleet(t, false)
	listCodex(ft.s, commandInputCardOf("ci_0123456789abcdef"))
	n.mu.Lock()
	n.err = &rpc.Error{Code: screen.PromptChanged, Message: "moved on"}
	n.mu.Unlock()
	var re *rpc.Error
	if err := ft.s.resolve("ci_0123456789abcdef", answer); !errors.As(err, &re) || re.Code != screen.PromptChanged {
		t.Fatalf("err %v", err)
	}
	if len(pendingIDs(ft.s)) != 0 {
		t.Fatalf("a prompt that moved on stayed: %v", pendingIDs(ft.s))
	}
}

// A command waiting for input is not the Agent's own screen: a screen card for the same session stays beside it.
func TestCommandInputCardLeavesTheScreenCard(t *testing.T) {
	ft, _ := newCardFleet(t, false)
	ft.s.fleet.mu.Lock()
	ft.s.ixMapLocked()["scr_mac_s1"] = &pending{ix: proto.Interaction{ID: "scr_mac_s1", MachineID: "mac", SessionID: "s1", Kind: proto.IxScreen},
		local: func(context.Context, proto.Resolution) error { return nil }}
	ft.s.fleet.mu.Unlock()
	listCodex(ft.s, commandInputCardOf("ci_0123456789abcdef"))
	if got := pendingIDs(ft.s); len(got) != 2 || got["scr_mac_s1"] == "" {
		t.Fatalf("pending %v", got)
	}
}

// Once a command-input card is resolved (including Not now / allow=false) or moved on, neither a reconnect
// nor a manager restart with the same durable store resurrects it as needs_you.
func TestCommandInputResolvedIsNotResurrectedAcrossReconnectOrRestart(t *testing.T) {
	ft, _ := newCardFleet(t, true)
	ft.sessions("mac", proto.Session{SessionID: "s1", Status: proto.StatusDone, UpdatedAt: time.Now().UTC()})
	ix := commandInputCardOf("ci_deadbeef01234567")
	listCodex(ft.s, ix)
	if got := pendingIDs(ft.s); got[ix.ID] == "" {
		t.Fatalf("initial card not pending: %v", got)
	}
	no := false
	if err := ft.s.resolve(ix.ID, proto.Resolution{Allow: &no}); err != nil {
		t.Fatalf("resolve Not now: %v", err)
	}
	if status, _, _ := ft.st.InteractionOutcome(context.Background(), ix.ID); status != "resolved" {
		t.Fatalf("stored status = %q, want resolved", status)
	}
	// Same manager: an older node reconnects and re-lists the same command-input card.
	listCodex(ft.s, ix)
	if got := pendingIDs(ft.s); len(got) != 0 {
		t.Fatalf("re-listed resolved card returned to pending: %v", got)
	}
	// Restarted manager sharing the same durable store (empty in-memory maps): still refuses the resolved card.
	f2 := newFakeHub()
	d2 := newFleetDevs()
	d2.add("mac", "Mac")
	s2 := New(Options{Hub: f2, Store: func() Store { return ft.st }, Logf: testLogf(t), Devices: d2})
	ft2 := &fleetTest{t: t, s: s2, d: d2, f: f2, st: ft.st}
	ft2.sessions("mac", proto.Session{SessionID: "s1", Status: proto.StatusDone, UpdatedAt: time.Now().UTC()})
	listCodex(ft2.s, ix)
	if got := pendingIDs(ft2.s); len(got) != 0 {
		t.Fatalf("restarted manager resurrected resolved card: %v", got)
	}
	if told := ft2.toldOf(assistantwire.EventFleetInteraction); len(told) != 0 {
		t.Fatalf("restarted manager broadcast resurrected card: %d", len(told))
	}
	row, ok := ft2.s.decoratedSession("mac", "s1")
	if !ok || row.PendingInteractions != 0 || row.State == proto.StateNeedsYou {
		t.Fatalf("restarted session stuck in needs_you: ok=%v state=%s pending=%d", ok, row.State, row.PendingInteractions)
	}
}

// A genuinely unanswered command-input card marked cancelled during startup recovery can still be re-listed
// when its node reconnects.
func TestCommandInputCancelledByRestartCanRelist(t *testing.T) {
	ft, _ := newCardFleet(t, true)
	ix := commandInputCardOf("ci_live1234567890ab")
	_ = ft.st.InsertInteraction(context.Background(), ix)
	_ = ft.st.FinishInteraction(context.Background(), ix.ID, "cancelled", nil)
	listCodex(ft.s, ix)
	if got := pendingIDs(ft.s); got[ix.ID] == "" {
		t.Fatalf("unanswered card cancelled on restart was not re-listed: %v", got)
	}
}

// When a session reports that a command-input card's background task has ended (or the session goes offline),
// the pending card is retired immediately and the session leaves needs_you.
func TestCommandInputRetiredWhenTaskOrSessionEnds(t *testing.T) {
	ft, _ := newCardFleet(t, true)
	running := proto.Session{
		SessionID:  "s1",
		Status:     proto.StatusDone,
		Background: []proto.BackgroundTask{{ID: "conv-1/task-7", Kind: "shell"}},
		UpdatedAt:  time.Now().UTC(),
	}
	ft.sessions("mac", running)
	ix := commandInputCardOf("ci_taskended123456")
	listCodex(ft.s, ix)
	if row, ok := ft.s.decoratedSession("mac", "s1"); !ok || row.State != proto.StateNeedsYou || row.PendingInteractions != 1 {
		t.Fatalf("before task end: ok=%v state=%s pending=%d", ok, row.State, row.PendingInteractions)
	}
	ended := proto.Session{
		SessionID: "s1",
		Status:    proto.StatusDone,
		UpdatedAt: time.Now().UTC(),
	}
	ended.SetBackgroundEnded([]proto.BackgroundTask{{ID: "conv-1/task-7", Kind: "shell", Status: "stopped"}})
	ft.sessions("mac", ended)
	if got := pendingIDs(ft.s); len(got) != 0 {
		t.Fatalf("ended task left command-input card pending: %v", got)
	}
	if row, ok := ft.s.decoratedSession("mac", "s1"); !ok || row.State == proto.StateNeedsYou || row.PendingInteractions != 0 {
		t.Fatalf("after task end: ok=%v state=%s pending=%d", ok, row.State, row.PendingInteractions)
	}
	// If an older node re-lists the ended task's card, it stays suppressed.
	listCodex(ft.s, ix)
	if got := pendingIDs(ft.s); len(got) != 0 {
		t.Fatalf("re-listed ended task card came back: %v", got)
	}
}
