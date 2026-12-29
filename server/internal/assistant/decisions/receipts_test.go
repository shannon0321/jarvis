package decisions

import (
	"context"
	"errors"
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

// A batch keeps both accepted choices before sending one receipt to Main.
func TestLegacyAndNewDecisionsShareOneMainReceipt(t *testing.T) {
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
	if msgs := f.host.messages(); len(msgs) != 1 || msgs[0].To != "main" || !strings.Contains(msgs[0].Text, "Which port?") || len(f.host.kept) != 1 {
		t.Fatalf("messages: %+v kept %d", msgs, len(f.host.kept))
	}
	if got := said(f.host.shown["main"]); !slices.Equal(got, want) {
		t.Fatalf("Main's message shows %v, want %v", got, want)
	}
	if got := said(f.host.shown["m1/lead-todo_a"]); len(got) != 0 {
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

// A transport success followed by a cancelled settlement leaves the original
// delivery due. The next answer must neither join that wake nor replay it.
type lostSettlement struct {
	*fakeHost
	cancel context.CancelFunc
}

func (h lostSettlement) SendResume(ctx context.Context, agent *Session, text, id string, owner bool, details []proto.ResumedDecision) error {
	err := h.fakeHost.SendResume(ctx, agent, text, id, owner, details)
	h.cancel()
	return err
}

func TestMainWakeKeepsItsIDAfterLostSettlementAndAnotherAnswer(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	first, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.d.d.Host = lostSettlement{f.host, cancel}
	ask := func(key string) {
		f.pick(t, f.ask(t, AskRequest{Key: key, Question: key, Options: []string{"Yes"}}), "o1")
	}
	ask("question/legacy")
	ask("main/first")
	f.d.Deliver(first)
	f.clock.Advance(time.Second)
	ask("main/later")
	f.d.Deliver(t.Context())
	f.d.Deliver(t.Context())
	msgs := f.host.messages()
	if len(msgs) != 3 || msgs[0].Once != msgs[1].Once || msgs[1].Text != msgs[0].Text || msgs[2].Once == msgs[0].Once || strings.Contains(msgs[2].Text, "legacy") {
		t.Fatalf("retry changed a delivery: %+v", msgs)
	}
}

func TestRoomCannotAskAnOwnerDecisionForATask(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	liveTodo(f, "todo_1")
	if _, err := f.d.Request(ForRoom(t.Context(), "room"), RequestArgs{TodoID: "todo_1", Question: "Ship?", Options: []string{"Yes"}}); codeOf(err) != CodeInvalid {
		t.Fatalf("room asked for a task: %v", err)
	}
}

type unavailableRoute struct {
	*recordingHost
	unavailable string
}

func (h *unavailableRoute) TodoRoute(ctx context.Context, id string) (TodoRoute, error) {
	if h.unavailable == id {
		return TodoRoute{}, errors.New("task lookup failed")
	}
	return h.recordingHost.TodoRoute(ctx, id)
}

func TestBoundMainWakeNeverDeliversAPartialRetry(t *testing.T) {
	t.Parallel()
	f, rec := newAskFixture(t)
	h := &unavailableRoute{recordingHost: rec}
	f.d.d.Host = h
	for _, id := range []string{"one", "two"} {
		liveTodo(f, id)
		f.pick(t, f.ask(t, AskRequest{Key: "main/" + id, Question: id, TodoID: id, Options: []string{"Proceed"}}), "o1")
	}
	h.failMain = true
	f.d.Deliver(t.Context())
	h.failMain = false
	h.unavailable = "two"
	f.d.Deliver(t.Context())
	h.unavailable = ""
	f.d.Deliver(t.Context())
	f.d.Deliver(t.Context())
	if got := h.messages(); len(got) != 1 || !strings.Contains(got[0].Text, "todo=one") || !strings.Contains(got[0].Text, "todo=two") {
		t.Fatalf("split an owner wake: %+v", got)
	}
}
