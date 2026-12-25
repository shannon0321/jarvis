package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Cards with secret fields (persona_settings' mail account, a hand-off): what was typed reaches only the one waiting
// on it. The password is a made-up value; every test checks it never shows up where it must not.

const testPassword = "hunter2-SECRET-xyz"

// waitAnnounced waits until the hub was told of card id (fleet.interaction), as the apps learn of it. The card is on
// the queue a moment before: its history row is written in between, and an answer given before that row exists is
// recorded nowhere (FinishInteraction updates a pending row), so the history would keep the card pending.
func waitAnnounced(t *testing.T, f *fakeHub, id string) {
	t.Helper()
	waitFor(t, "the card told to the apps", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, e := range f.told {
			var p assistantwire.FleetInteraction
			if e.event == assistantwire.EventFleetInteraction && json.Unmarshal(e.params, &p) == nil && p.Interaction.ID == id {
				return true
			}
		}
		return false
	})
}

// The answer to a card with a secret field: the one waiting on it gets what was typed into the fields it declares,
// nothing else; the history, the channels and the assistant are told it with the secret masked.
func TestSecretFieldAnswerIsToldRedacted(t *testing.T) {
	ft := newFleetTest(t)
	var mu sync.Mutex
	var told []string
	ft.s.fleetEnded = func(ix proto.Interaction, r *proto.Resolution) {
		b, _ := json.Marshal(r)
		mu.Lock()
		told = append(told, "ended "+string(b))
		mu.Unlock()
	}
	ft.s.ixResolved = func(ir InteractionResolved) {
		b, _ := json.Marshal(ir.Resolution)
		mu.Lock()
		told = append(told, "resolved "+string(b))
		mu.Unlock()
	}
	ix := proto.Interaction{ID: "ix_mail", MachineID: "mac", SessionID: "s1", Kind: proto.IxPermission, ToolName: "persona_settings",
		Fields:    []proto.Field{{Key: "name", Label: "Name"}, {Key: "password", Label: "Password", Secret: true}},
		ExpiresAt: time.Now().Add(time.Hour)}
	got := make(chan proto.Resolution, 1)
	go func() {
		r, _ := ft.s.askHub(context.Background(), ix)
		got <- r
	}()
	ft.waitPending(1)
	waitAnnounced(t, ft.f, ix.ID)
	yes := true
	if err := ft.s.resolve(ix.ID, proto.Resolution{Allow: &yes, Values: map[string]string{"name": "Work", "password": testPassword,
		"extra": "undeclared-SECRET-abc"}}); err != nil {
		t.Fatal(err)
	}
	r := <-got
	if r.Values["password"] != testPassword || r.Values["name"] != "Work" || len(r.Values) != 2 {
		t.Fatalf("the waiting call got %v", r.Values)
	}
	_, kept, _ := ft.st.InteractionOutcome(context.Background(), ix.ID)
	if kept == nil || kept.Values["password"] != redactedValue || kept.Values["name"] != "Work" || len(kept.Values) != 2 {
		t.Fatalf("history: %+v", kept)
	}
	waitFor(t, "the answer told to the assistant", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(strings.Join(told, "\n"), "resolved ")
	})
	mu.Lock()
	all := strings.Join(told, "\n")
	mu.Unlock()
	if !strings.Contains(all, `"password":"\u003credacted\u003e"`) || strings.Contains(all, testPassword) || strings.Contains(all, "undeclared-SECRET-abc") {
		t.Fatalf("told: %s", all)
	}
	ft.f.mu.Lock()
	defer ft.f.mu.Unlock()
	for _, e := range ft.f.told {
		if strings.Contains(string(e.params), testPassword) || strings.Contains(string(e.params), "undeclared-SECRET-abc") {
			t.Fatalf("the hub was told %s %s", e.event, e.params)
		}
	}
}

// An answer the Action could not take is kept for another try, unless its card has a secret field: that one goes
// once, and its bytes are cleared.
func TestSecretFieldAnswerIsNeverKept(t *testing.T) {
	s := newTestService(t, newFakeHub())
	busy := errors.New("busy")
	plain := proto.Interaction{ID: "ix_plain", Kind: proto.IxPermission, ExpiresAt: time.Now().Add(time.Hour)}
	secret := plain
	secret.ID, secret.Fields = "ix_secret", []proto.Field{{Key: "password", Secret: true}}
	answer, _ := json.Marshal(proto.Resolution{Values: map[string]string{"password": testPassword}})
	s.settleAnswer(secret, Action{InteractionID: secret.ID, Answer: answer}, busy)
	if s.answerKept(secret.ID) || strings.Trim(string(answer), "\x00") != "" {
		t.Fatalf("the answer to a card with a secret field was kept (%v) or left as it was: %q", s.answerKept(secret.ID), answer)
	}
	s.settleAnswer(plain, Action{InteractionID: plain.ID, Answer: json.RawMessage(`{"allow":true}`)}, busy)
	if !s.answerKept(plain.ID) {
		t.Fatal("an ordinary answer was not kept")
	}
}

// forgedHandoffCard is a card from outside the manager's Agent start that calls itself the hand-off card.
func forgedHandoffCard(id string) proto.Interaction {
	input, _ := json.Marshal(proto.SecretHandoffInput{Variables: []proto.SecretHandoffVariable{
		{Name: "GITHUB_TOKEN", Provider: "vault", Title: "GitHub › credential"}}})
	return proto.Interaction{ID: id, MachineID: "mac", SessionID: "s1", Kind: proto.IxPermission, ToolName: proto.SecretHandoffTool,
		ToolInput: input, CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().Add(time.Hour).UTC()}
}

// A node's interaction.create (a hook, a runtime, a daemon), a Codex list and an extension's card (fleet.ask) cannot
// put a hand-off card on the phone: a yes would pass for a hand-off's.
func TestOnlyTheManagerMakesTheHandoffCard(t *testing.T) {
	for name, forged := range map[string]func(string) proto.Interaction{"hand-off": forgedHandoffCard} {
		ft := newFleetTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		params, _ := json.Marshal(map[string]any{"interaction": forged("ix_node")})
		if _, handled, err := ft.s.NodeRequest(ctx, "mac", "interaction.create", params); !handled || !errors.Is(err, errReservedCard) {
			t.Fatalf("%s card, node interaction.create: handled %v, err %v; want it refused", name, handled, err)
		}
		if _, err := ft.s.askHub(ctx, forged("ix_ext")); !errors.Is(err, errReservedCard) {
			t.Fatalf("%s card, fleet.ask: err %v, want it refused", name, err)
		}
		cancel()
		codex, _ := json.Marshal(map[string]any{"interactions": []proto.Interaction{forged("ix_codex")}})
		ft.s.syncCodexInteractions("mac", codex)
		if got := ft.s.pendingInteractions(); len(got) != 0 {
			t.Fatalf("%s card, pending: %+v", name, got)
		}
		if told := ft.toldOf(assistantwire.EventFleetInteraction); len(told) != 0 {
			t.Fatalf("the phone was told of %d forged %s cards", len(told), name)
		}
	}
}

// The device the hub found may approve a hand-off card reaches the manager's routes in the request's context, from
// the relayed request's own field only: a header of any name does not put one there.
func TestHandoffApproverComesFromTheHubOnly(t *testing.T) {
	var got []string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, ok := assistantwire.HandoffApproverOf(r.Context())
		got = append(got, fmt.Sprintf("%v %s %s", ok, a.DeviceID, a.DeviceName))
	})
	forged := map[string][]string{"X-Persona-Handoff-Approver": {`{"device_id":"d9"}`}, "Handoff_approver": {"d9"}}
	for _, req := range []assistantwire.HTTPRequest{
		{Method: "POST", Path: "/api/v1/interactions/ix/resolve", Header: forged},
		{Method: "POST", Path: "/api/v1/interactions/ix/resolve", HandoffApprover: &assistantwire.HandoffApprover{DeviceID: "d1", DeviceName: "iPhone"}},
		{Method: "POST", Path: "/api/v1/interactions/ix/resolve", HandoffApprover: &assistantwire.HandoffApprover{}},
	} {
		if _, err := serveHTTP(context.Background(), h, req, nil); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"false  ", "true d1 iPhone", "false  "}; !slices.Equal(got, want) {
		t.Fatalf("approvers %q, want %q", got, want)
	}
}

// A password with a control character (a line break: sudo would take only its first line, the rest left on stdin)
