package decisions

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// tickingClock moves on each time it is read, as a clock does between two answers of one request.
type tickingClock struct{ *fakeClock }

func (c tickingClock) Now() time.Time {
	c.Advance(time.Millisecond)
	return c.fakeClock.Now()
}

// said is each answer as "question: answer".
func said(answers []proto.ResumedDecision) []string {
	out := make([]string, 0, len(answers))
	for _, a := range answers {
		out = append(out, a.Question+": "+a.Answer)
	}
	return out
}

// Three answered at once, one for Main, one for an Agent, one refused: one record of the two that were taken, in the order they were given and
// before anybody hears of them. Main's own message then tells the same two, so the chat shows one card for them however it is read.
func TestWhatIsAnsweredInOneGoIsKeptOnceAndTellsTheAgentsShareInMain(t *testing.T) {
	t.Parallel()
	f, _ := newAskFixture(t)
	f.d.clock = tickingClock{f.clock}
	ctx := context.Background()
	liveTodo(f, "todo_a")
	aside := f.ask(t, AskRequest{Key: "question/todo_a", Question: "Which port?", Options: []string{"8080", "9090"}, TodoID: "todo_a"})
	own, err := f.d.Request(ctx, RequestArgs{Question: "Which day?", Options: []string{"Friday", "Monday"}})
	if err != nil {
		t.Fatal(err)
	}
	stale := f.ask(t, AskRequest{Key: "question/stale", Question: "Which name?", Options: []string{"A"}})
	res, err := f.d.Batch(ctx, BatchRequest{Items: []ResolveRequest{
		{ID: aside.ID, ActionID: "o2", ExpectedStateHash: aside.StateHash},
		{ID: stale.ID, ActionID: "o1", ExpectedStateHash: "older"},
		{ID: own.Decision.ID, CustomText: "Friday, after lunch", ExpectedStateHash: own.Decision.StateHash},
	}})
	if err != nil || !res.Results[0].OK || res.Results[1].OK || !res.Results[2].OK {
		t.Fatalf("batch: %+v %v", res, err)
	}
	want := []string{"Which port?: 9090", "Which day?: Friday, after lunch"}
	if len(f.host.kept) != 1 || f.host.kept[0].after != 0 || !slices.Equal(said(f.host.kept[0].answers), want) {
		t.Fatalf("kept: %+v", f.host.kept)
	}
	if k := f.host.kept[0].answers; k[0].ID != aside.ID || k[0].TodoID != "todo_a" || k[1].ActionID != ActionCustom || k[0].Status != "" || k[0].ResolvedAt == "" {
		t.Fatalf("kept in full: %+v", k)
	}
	f.d.Deliver(ctx)
	var toMain, toAgent int
	for _, m := range f.host.messages() {
		if m.To == "main" {
			toMain++
			if strings.Contains(m.Text, "Which port?") {
				t.Fatalf("Main's model was told an Agent's answer: %s", m.Text)
			}
		} else {
			toAgent++
		}
	}
	if toMain != 1 || toAgent != 1 || len(f.host.kept) != 1 {
		t.Fatalf("messages: %+v kept %d", f.host.messages(), len(f.host.kept))
	}
	if got := said(f.host.shown["main"]); !slices.Equal(got, want) {
		t.Fatalf("Main's message shows %v, want %v", got, want)
	}
	if got := said(f.host.shown["m1/lead-todo_a"]); !slices.Equal(got, want[:1]) {
		t.Fatalf("the Agent's message shows %v", got)
	}
}

// An approval sent on for Main to act on is shown with its question and the choice, though the model gets a pointer alone.
func TestAnApprovalSentOnForMainIsShownWithItsQuestionAndChoice(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	d := f.raise(t, "rel-1", "h1", nil)
	f.pick(t, d, "approve")
	f.d.Deliver(ctx)
	msgs := f.host.messages()
	if len(msgs) != 1 || !msgs[0].Owner || !msgs[0].isDecision("decision") || strings.Contains(msgs[0].Text, "Release rel-1") {
		t.Fatalf("pointer: %+v", msgs)
	}
	if got := said(f.host.shown["main"]); !slices.Equal(got, []string{"Release rel-1: Approve"}) || prompts.DecisionReceiptID(msgs[0].Text) == "" {
		t.Fatalf("shown: %v", got)
	}
	if len(f.host.kept) != 1 || !slices.Equal(said(f.host.kept[0].answers), []string{"Release rel-1: Approve"}) {
		t.Fatalf("kept: %+v", f.host.kept)
	}
}
