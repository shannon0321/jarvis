package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/askroute"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

func nativeQuestionForTest(t *testing.T, ft *fleetTest, tool string) proto.Interaction {
	t.Helper()
	m, ok := ft.s.fleetMachine("mac")
	if !ok {
		t.Fatal("test machine is missing")
	}
	row := proto.Session{SessionID: "conversation", Cwd: m.assistantCwd(), Status: proto.StatusIdle}
	ft.sessions("mac", row)
	ft.f.setSessions("mac", row)
	ft.f.mu.Lock()
	ft.f.known[row.SessionID] = true
	ft.f.mu.Unlock()
	now := time.Now()
	return proto.Interaction{ID: "ix_native", MachineID: "mac", SessionID: "conversation", Kind: proto.IxQuestion,
		ToolName: tool, ToolUseID: "call_native", CreatedAt: now, ExpiresAt: now.Add(time.Hour),
		Resumable: true, CanCancel: true,
		Questions: []proto.Question{{Question: "Merge the PR?", Options: []proto.QuestionOption{{Label: "Yes"}, {Label: "No"}}}}}
}

func startWaitingNativeQuestion(t *testing.T, ft *fleetTest, ix proto.Interaction) <-chan proto.Resolution {
	t.Helper()
	ch := make(chan proto.Resolution, 1)
	raw, err := json.Marshal(map[string]any{"interaction": ix})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		out, handled, err := ft.s.NodeRequest(ownerTurnCtx(t.Context()), ix.MachineID, "interaction.create", raw)
		if err != nil || !handled {
			t.Errorf("node question: handled=%v, error=%v", handled, err)
		}
		answer, _ := out.(proto.Resolution)
		ch <- answer
	}()
	waitFor(t, "the native question announced to the owner", func() bool { return len(ft.toldOf("fleet.interaction")) > 0 })
	return ch
}

func nativeQuestionResult(t *testing.T, ch <-chan proto.Resolution) proto.Resolution {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(time.Second):
		t.Fatal("native runtime is still waiting")
		return proto.Resolution{}
	}
}

func TestNativeAssistantQuestionStaysWithTheOwner(t *testing.T) {
	for _, tool := range []string{"AskUserQuestion", "ask_question", "request_user_input", "ask_user_question"} {
		t.Run(tool, func(t *testing.T) {
			ft := newFleetTest(t)
			ix := nativeQuestionForTest(t, ft, tool)
			done := startWaitingNativeQuestion(t, ft, ix)
			card, ok := ft.s.pendingIx(ix.ID)
			if !ok || card.AssistantQuestion != proto.QuestionWaiting || card.ToolName != tool || card.Kind != proto.IxQuestion {
				t.Fatalf("unexpected card: %#v", card)
			}
			if ft.s.approveStandingInteraction(card, askroute.StandingIntent{Proceed: "Yes", Actions: []string{"merge"}}) || routable(card) || ft.s.routeAsk(t.Context(), card) {
				t.Fatal("a native Assistant question was eligible for automatic approval or routing")
			}
			if err := ft.s.resolve(ix.ID, proto.Resolution{Answers: map[string]string{"Merge the PR?": "No"}}); err != nil {
				t.Fatal(err)
			}
			if answer := nativeQuestionResult(t, done); answer.Answers["Merge the PR?"] != "No" {
				t.Fatalf("runtime reply: %#v", answer)
			}
		})
	}
}

func TestNativeAssistantQuestionWithdrawnByOwnerChat(t *testing.T) {
	ft := newFleetTest(t)
	ix := nativeQuestionForTest(t, ft, "AskUserQuestion")
	done := startWaitingNativeQuestion(t, ft, ix)
	ft.s.UserSpoke(t.Context(), SessionRef{MachineID: "other", SessionID: ix.SessionID})
	if _, ok := ft.s.pendingIx(ix.ID); !ok {
		t.Fatal("an unrelated chat withdrew the question")
	}
	ft.s.UserSpoke(t.Context(), SessionRef{MachineID: ix.MachineID, SessionID: ix.SessionID})
	if answer := nativeQuestionResult(t, done); !answer.Dismiss || answer.Reason != proto.DismissedInChat ||
		answer.Message != prompts.RenderQuestionUserSpoke() {
		t.Fatalf("runtime reply: %#v", answer)
	}
}

func TestNativeQuestionReservationIsHiddenUntilPublished(t *testing.T) {
	ft := newFleetTest(t)
	ix := nativeQuestionForTest(t, ft, "AskUserQuestion").WithoutWaiting()
	ctx := t.Context()
	if err := ft.s.keepAskLater(ctx, ix); err != nil {
		t.Fatal(err)
	}
	if _, ok := ft.s.detachedQuestion(ix.ID); ok || len(ft.s.pendingQuestions()) != 0 {
		t.Fatal("the reserved question became actionable before publication")
	}
	ft.s.finishOpeningAskLater(ctx, ix.ID, true)
	if _, ok := ft.s.detachedQuestion(ix.ID); !ok || len(ft.s.pendingQuestions()) != 1 {
		t.Fatal("the published question is missing from the interaction snapshot")
	}
}

func TestNativeAssistantQuestionDetachesAndRelaysTheAnswer(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tool   string
		queued bool
	}{
		{name: "supervision turn", tool: "ask_question"},
		{name: "queued input", tool: "request_user_input", queued: true},
		{name: "async Codex on an owner turn", tool: proto.CodexAsyncQuestion},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ft := newFleetTest(t)
			ix := nativeQuestionForTest(t, ft, tc.tool)
			var detached proto.Resolution
			if tc.queued {
				ix.CreatedAt = time.Now().Add(-askReleaseAfter)
				done := startWaitingNativeQuestion(t, ft, ix)
				waitFor(t, "the question holding the turn", func() bool {
					ft.s.fleet.mu.Lock()
					defer ft.s.fleet.mu.Unlock()
					p := ft.s.fleet.interactions[ix.ID]
					return p != nil && p.release != nil
				})
				ft.s.releaseAsksForInput(ix.SessionID, true)
				detached = nativeQuestionResult(t, done)
			} else {
				var ctx context.Context = t.Context()
				if tc.tool == proto.CodexAsyncQuestion {
					ctx = ownerTurnCtx(ctx)
				} else {
					ft.s.holdPushes(ctx, ix.SessionID, "todo_held")
				}
				var err error
				detached, err = ft.s.nodeInteraction(ctx, ix)
				if err != nil {
					t.Fatal(err)
				}
			}
			if !detached.Dismiss || !detached.Pending || !strings.Contains(detached.Message, ix.ID) {
				t.Fatalf("runtime did not detach: %#v", detached)
			}
			if tc.tool == "ask_question" && !ft.s.turns.Shown(ix.SessionID) {
				t.Fatal("the supervision turn stayed hidden")
			}
			card := ft.waitPending(1)[0]
			if card.ID != ix.ID || !card.Resumable || !card.AskedWithoutWaiting() {
				t.Fatalf("card was not kept: %#v", card)
			}
			if replay, err := ft.s.nodeInteraction(ownerTurnCtx(t.Context()), ix); err != nil || !replay.Pending {
				t.Fatalf("reconnecting runtime took the card back: %#v, %v", replay, err)
			}
			if err := ft.s.resolve(ix.ID, proto.Resolution{Answers: map[string]string{"Merge the PR?": "No"}}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the card answer relayed to the Assistant", func() bool {
				return len(ft.f.sentTexts(ix.SessionID)) > 0
			})
			sent := ft.f.sentTexts(ix.SessionID)
			want := "Merge the PR? → No"
			if tc.tool == proto.CodexAsyncQuestion {
				want = transcript.CodexQuestionReply(ix.ToolUseID, ix.Questions, map[string]string{"Merge the PR?": "No"})
			}
			if len(sent) != 1 || !strings.Contains(sent[0], want) {
				t.Fatalf("relay text = %q, want %q", sent, want)
			}
		})
	}
}

func TestExpiredNativeAssistantQuestionBecomesATodo(t *testing.T) {
	ft := newFleetTest(t)
	ix := nativeQuestionForTest(t, ft, "ask_question")
	ix.ExpiresAt = ix.CreatedAt
	res, err := ft.s.nodeInteraction(ownerTurnCtx(t.Context()), ix)
	if err != nil || res.Reason != proto.DismissedExpired || !strings.Contains(res.Message, askTodoID(ix)) {
		t.Fatalf("expired question: %#v, %v", res, err)
	}
	if todo, ok := ft.s.todoNow(askTodoID(ix)); !ok || todo.Title != "Merge the PR?" {
		t.Fatalf("question to-do: %#v", todo)
	}
}
