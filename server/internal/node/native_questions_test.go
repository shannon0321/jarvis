package node

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestClaudeAssistantQuestionPreToolUse(t *testing.T) {
	const followed = "The card is open. End this turn and wait for the answer."
	for _, tc := range []struct {
		name   string
		answer proto.Resolution
		deny   string
	}{
		{name: "answered", answer: proto.Resolution{Answers: map[string]string{"Which?": "A"}}},
		{name: "cancelled", answer: proto.Resolution{Cancel: true}, deny: prompts.RenderQuestionCancelled()},
		{name: "owner spoke", answer: proto.Resolution{Dismiss: true, Reason: proto.DismissedInChat}, deny: prompts.RenderQuestionUserSpoke()},
		{name: "released", answer: proto.Resolution{Dismiss: true, Pending: true, Message: followed}, deny: followed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := codexTestNode(t)
			h := withFakeHub(t, n)
			h.mu.Lock()
			h.answer = func(proto.Interaction) proto.Resolution { return tc.answer }
			h.mu.Unlock()
			n.procs[decidedSession] = &assistantProc{id: decidedSession, agent: "claude", cwd: t.TempDir()}
			input := json.RawMessage(`{"questions":[{"question":"Which?","options":[{"label":"A"},{"label":"B"}]}]}`)
			pre, err := n.handleHook(t.Context(), sockRequest{Input: questionHookInput("PreToolUse", input, "toolu_ask", "")})
			if err != nil {
				t.Fatal(err)
			}
			reply, _ := pre.(map[string]any)
			out, _ := reply["hookSpecificOutput"].(map[string]any)
			if tc.deny != "" {
				if out["permissionDecision"] != "deny" || out["permissionDecisionReason"] != tc.deny || out["updatedInput"] != nil {
					t.Fatalf("question did not end with the expected reason: %#v", out)
				}
			} else {
				updated, _ := out["updatedInput"].(map[string]any)
				answers, _ := updated["answers"].(map[string]string)
				if out["permissionDecision"] != "allow" || answers["Which?"] != "A" || updated["questions"] == nil {
					t.Fatalf("question did not return Claude's updated input: %#v", out)
				}
			}
			post, err := n.handleHook(t.Context(), sockRequest{Input: questionHookInput("PermissionRequest", input, "toolu_ask", "")})
			if err != nil || post != nil {
				t.Fatalf("PermissionRequest asked again: %#v, %v", post, err)
			}
			cards := h.interactions()
			if len(cards) != 1 || cards[0].Kind != proto.IxQuestion || cards[0].ToolName != "AskUserQuestion" ||
				cards[0].ToolUseID != "toolu_ask" || !cards[0].CanCancel || cards[0].Questions[0].Question != "Which?" {
				t.Fatalf("unexpected cards: %#v", cards)
			}
		})
	}
}

func TestCodexAssistantBlockingQuestionReturnsNativeIDs(t *testing.T) {
	n := codexTestNode(t)
	h := withFakeHub(t, n)
	h.mu.Lock()
	h.answer = func(proto.Interaction) proto.Resolution {
		return proto.Resolution{Answers: map[string]string{"Which color?": "Blue", "Where?": "Outside"}}
	}
	h.mu.Unlock()
	p, c, f := newFakeCodex(t, n, t.TempDir())
	p.id, c.threadID, c.turnID = testThread, testThread, "turn-1"
	var params any
	if err := json.Unmarshal([]byte(`{"threadId":"`+testThread+`","turnId":"turn-1","itemId":"question","questions":[{"id":"color","question":"Which color?"},{"id":"place","question":"Where?"}]}`), &params); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(f.request(71, "item/tool/requestUserInput", params))
	if err != nil || string(raw) != `{"answers":{"color":{"answers":["Blue"]},"place":{"answers":["Outside"]}}}` {
		t.Fatalf("Codex reply: %s, %v", raw, err)
	}
	cards := h.interactions()
	if len(cards) != 1 || cards[0].Kind != proto.IxQuestion || cards[0].Agent != "codex" || cards[0].ToolName != "request_user_input" {
		t.Fatalf("unexpected cards: %#v", cards)
	}
}

func TestCodexAssistantAcceptsAsyncQuestionInDefaultMode(t *testing.T) {
	n := codexTestNode(t)
	h := withFakeHub(t, n)
	asked := make(chan proto.Interaction, 1)
	h.mu.Lock()
	h.answer = func(ix proto.Interaction) proto.Resolution {
		asked <- ix
		return proto.Resolution{Dismiss: true, Pending: true}
	}
	h.mu.Unlock()
	p, c, _ := newFakeCodex(t, n, t.TempDir())
	p.id, c.threadID = testThread, testThread
	c.notification("item/completed", json.RawMessage(`{"threadId":"`+testThread+`","turnId":"turn-1","item":{"id":"call_ask","type":"agentMessage","delivery":"async","questions":[{"title":"Which color?","options":["Blue","Green"]}]}}`))
	select {
	case card := <-asked:
		if card.Kind != proto.IxQuestion || card.Agent != "codex" || card.SessionID != p.id ||
			card.ToolName != proto.CodexAsyncQuestion || card.ToolUseID != "call_ask" || len(card.Questions) != 1 ||
			card.Questions[0].Question != "Which color?" || card.Questions[0].Options[1].Label != "Green" {
			t.Fatalf("unexpected card: %#v", card)
		}
	case <-time.After(time.Second):
		t.Fatal("app-server notification did not reach the card bridge")
	}
	if !slices.Contains(codexArgs("personad", "key"), "features.default_mode_request_user_input=true") {
		t.Fatal("the Assistant has no native input tool in Default mode")
	}
}

func TestAntigravityAssistantRuntimeQuestionUsesSessionDirectory(t *testing.T) {
	n, _ := runtimeNode(t)
	fh := withFakeHub(t, n) // before the runtime connects: its rows have the node build a list, which reads the hub's peer
	_, h := listedRuntime(t, n, "assistant-ask")
	cwd := t.TempDir() + "/" + identity.AssistantDirName("")
	n.runtimeHost.event(h, "runtime.sessions", json.RawMessage(`{"sessions":[{"session_id":"assistant-ask","assistant":true,"cwd":`+
		string(mustJSON(cwd))+`,"agent":"agy","title":"Research"}]}`))
	fh.mu.Lock()
	fh.answer = func(proto.Interaction) proto.Resolution {
		return proto.Resolution{Dismiss: true, Pending: true, Message: "Wait for the card answer."}
	}
	fh.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	res, err := n.runtimeAsk(ctx, h, json.RawMessage(`{"interaction":{"kind":"question","session_id":"assistant-ask","tool_name":"ask_question","questions":[{"question":"Which?"}]}}`))
	if r, _ := res.(proto.Resolution); err != nil || !r.Dismiss || !r.Pending || r.Message != "Wait for the card answer." {
		t.Fatalf("runtime reply: %#v, %v", res, err)
	}
	cards := fh.interactions()
	if len(cards) != 1 || cards[0].Cwd != cwd || cards[0].ToolName != "ask_question" || cards[0].Agent != "agy" {
		t.Fatalf("unexpected cards: %#v", cards)
	}
}
