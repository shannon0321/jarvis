package agentguard

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type pendingQueue struct{}

func (pendingQueue) CancelPendingAgentSends(context.Context, string, string) (int, error) {
	return 1, nil
}

func TestInterruptCombinesHeldAndNativeCancellations(t *testing.T) {
	t.Parallel()
	editable := false
	row := proto.Session{SessionID: "target01", Status: proto.StatusWorking, Capabilities: &proto.SessionCapabilities{QueueEdit: &editable}}
	call := func(_ context.Context, machine, method string, params, out any) error {
		p := params.(map[string]any)
		if method != "session.interrupt" || machine != "box" || p["session_id"] != row.SessionID || p["cancel_queued"] != true {
			t.Fatalf("request %s %s %+v", machine, method, p)
		}
		return json.Unmarshal([]byte(`{"settled":true,"cancelled_queued":2}`), out)
	}
	// A runtime can have queued input that has not yet reached the list.
	got, err := Interrupt(t.Context(), call, "box", row, true, pendingQueue{}, nil)
	if err != nil || !got.Settled || got.Cancelled != 3 {
		t.Fatalf("stop %+v, %v", got, err)
	}
	reply, err := got.Note(proto.TextResult("Stopped.", false), nil)
	if err != nil || reply.Content[0].Text != "Stopped. Queued messages cancelled: 3." {
		t.Fatal(reply, err)
	}
	row.Queued = []string{"old"}
	if _, err := Interrupt(t.Context(), nil, "box", row, false, nil, nil); err == nil {
		t.Fatal("old node acknowledged a queue it cannot cancel")
	}
}

// fakeCards are pending cards: each answer removes its card. A card in gone was answered by the owner meanwhile.
type fakeCards struct {
	mu      sync.Mutex
	pending []proto.Interaction
	gone    map[string]bool
	answers map[string]proto.Resolution
	settles int
}

func (f *fakeCards) Blocking(string, string) []proto.Interaction {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.pending)
}

func (f *fakeCards) Answer(id string, r proto.Resolution) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pending = slices.DeleteFunc(f.pending, func(ix proto.Interaction) bool { return ix.ID == id })
	if f.gone[id] {
		return errors.New("answered just now")
	}
	if f.answers == nil {
		f.answers = map[string]proto.Resolution{}
	}
	f.answers[id] = r
	return nil
}

func (f *fakeCards) Settle(context.Context) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settles++
	return true
}

func held() error { return &rpc.Error{Code: proto.CodeInteractionPending} }

func approves(r proto.Resolution) bool {
	return r.Allow != nil && *r.Allow || r.Approve != nil && *r.Approve || r.Always || r.Action == "accept" ||
		len(r.Answers) > 0 || len(r.Keys) > 0 || r.Text != "" || r.Option != ""
}

func TestAStopNeverApprovesACardAndLeavesTheOwnersAlone(t *testing.T) {
	t.Parallel()
	for name, ix := range map[string]proto.Interaction{
		"permission":                   {Kind: proto.IxPermission, Agent: "claude"},
		"plan":                         {Kind: proto.IxPlan, Agent: "claude"},
		"question":                     {Kind: proto.IxQuestion, CanCancel: true},
		"question without cancel":      {Kind: proto.IxQuestion},
		"elicitation":                  {Kind: proto.IxElicitation},
		"secret handoff":               {Kind: proto.IxPermission, ToolName: proto.SecretHandoffTool},
		"permission of an engine card": {Kind: proto.IxPermission, Agent: "codex"},
	} {
		r, ok := Denial(ix)
		if !ok || approves(r) {
			t.Errorf("%s: answer %+v, %v", name, r, ok)
		}
		if ix.Kind == proto.IxPermission && (r.Allow == nil || *r.Allow) || ix.Kind == proto.IxPlan && (r.Approve == nil || *r.Approve) {
			t.Errorf("%s was not denied: %+v", name, r)
		}
		if ix.Agent == "codex" && r.Message != "" || ix.Agent == "claude" && ix.Kind == proto.IxPermission && !strings.Contains(r.Message, "nothing was approved") {
			t.Errorf("%s: words %q", name, r.Message)
		}
	}
	for name, ix := range map[string]proto.Interaction{
		"connection approval": {Kind: proto.IxPermission, ToolName: proto.ConnectionTool},
		"screen dialog":       {Kind: proto.IxScreen},
		"work card":           {Kind: proto.IxQuestion, ToolName: assistantwire.WorkCardTool},
		"asked for later":     {Kind: proto.IxQuestion, ToolName: "ask_user", AssistantQuestion: proto.QuestionLater},
	} {
		if r, ok := Denial(ix); ok {
			t.Errorf("%s was turned down: %+v", name, r)
		}
	}
}

func TestInterruptTurnsDownCardsBeforeTheStopKeyAndAsksABoundedNumberOfTimes(t *testing.T) {
	t.Parallel()
	row := proto.Session{SessionID: "target01", Status: proto.StatusBlocked}
	card := proto.Interaction{ID: "perm", Kind: proto.IxPermission}
	for _, tc := range []struct {
		name         string
		refusals     int
		cards        []proto.Interaction
		calls        int
		denied       int
		stillRefused bool
	}{
		{name: "the node has the answer at once", cards: []proto.Interaction{card}, calls: 1, denied: 1},
		{name: "the node learns of it late", refusals: 2, cards: []proto.Interaction{card}, calls: 3, denied: 1},
		{name: "the node never lets go", refusals: 1000, cards: []proto.Interaction{card}, calls: releaseAttempts, denied: 1, stillRefused: true},
		{name: "no card to turn down", refusals: 1000, calls: 1, stillRefused: true},
	} {
		cards := &fakeCards{pending: tc.cards}
		calls := 0
		call := func(_ context.Context, _, method string, _, out any) error {
			if method != "session.interrupt" {
				t.Fatalf("%s: %s", tc.name, method)
			}
			if len(cards.Blocking("", "")) != 0 {
				t.Fatalf("%s: the stop key went while a card was still up", tc.name)
			}
			if calls++; calls <= tc.refusals {
				return held()
			}
			return json.Unmarshal([]byte(`{"settled":true}`), out)
		}
		got, err := Interrupt(t.Context(), call, "box", row, false, nil, cards)
		var re *rpc.Error
		if calls != tc.calls || got.Denied != tc.denied || tc.stillRefused != (errors.As(err, &re) && re.Code == proto.CodeInteractionPending) {
			t.Errorf("%s: %d calls, %+v, %v", tc.name, calls, got, err)
		}
		if reply, _ := got.Note(proto.TextResult("Stopped.", false), nil); tc.denied > 0 && reply.Content[0].Text != "Stopped. Pending requests denied: 1." {
			t.Errorf("%s: reply %q", tc.name, reply.Content[0].Text)
		}
	}
}

// The owner answers one card while the stop turns the cards down: the stop still goes, and counts only its own answer.
func TestInterruptAlongsideAnOwnersAnswer(t *testing.T) {
	t.Parallel()
	cards := &fakeCards{pending: []proto.Interaction{{ID: "mine", Kind: proto.IxPermission}, {ID: "theirs", Kind: proto.IxPermission}},
		gone: map[string]bool{"theirs": true}}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = cards.Answer("theirs", proto.Resolution{Allow: proto.Bool(true)})
	}()
	call := func(_ context.Context, _, _ string, _, out any) error {
		return json.Unmarshal([]byte(`{"settled":true}`), out)
	}
	got, err := Interrupt(t.Context(), call, "box", proto.Session{SessionID: "target01", Status: proto.StatusBlocked}, false, nil, cards)
	wg.Wait()
	if err != nil || !got.Settled || got.Denied != 1 {
		t.Fatalf("stop %+v, %v", got, err)
	}
}
