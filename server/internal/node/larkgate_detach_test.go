package node

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func newLarkDetachRig(t *testing.T, answer func(proto.Interaction) proto.Resolution, user ...proto.LarkRule) *spaceRig {
	t.Helper()
	t.Setenv("PERSONA_SKILLS_DIR", t.TempDir())
	api := newFakeAPI(t)
	hub := newScriptHub(t, func(_ context.Context, ix proto.Interaction) (any, error) {
		return answer(ix), nil
	}, notifyOK)
	n := hub.n
	n.mu.Lock()
	n.dir = t.TempDir()
	n.larkCfg, n.larkCfgAt = proto.AssistantLark{Gates: []proto.CommandGate{proxiedGate(api.URL, user...)}}, time.Now()
	n.mu.Unlock()
	t.Cleanup(func() { n.gates().close() })
	return &spaceRig{t: t, n: n, api: api, hub: hub, state: filepath.Join(t.TempDir(), ".persona")}
}

func runLarkDetachHook(t *testing.T, r *spaceRig, cwd, command string, extra map[string]any) map[string]any {
	t.Helper()
	input := map[string]any{"command": command}
	for key, value := range extra {
		input[key] = value
	}
	rawInput, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(hookInput{HookEventName: "PreToolUse", SessionID: testThread, ToolName: "Bash",
		ToolUseID: "toolu_lark_detach", Cwd: cwd, ToolInput: rawInput})
	if err != nil {
		t.Fatal(err)
	}
	r.n.mu.Lock()
	r.n.procs[testThread] = &assistantProc{id: testThread, agent: "claude", cwd: cwd}
	r.n.mu.Unlock()
	out, err := r.n.handleHook(context.Background(), sockRequest{Kind: "hook", Input: raw, Attempt: "detach-attempt"})
	if err != nil {
		t.Fatal(err)
	}
	if out == nil {
		t.Fatal("the Lark hook left an eligible send to the ordinary permission flow")
	}
	spec, _ := out.(map[string]any)["hookSpecificOutput"].(map[string]any)
	if spec == nil {
		t.Fatalf("hook output has no hookSpecificOutput: %#v", out)
	}
	return spec
}

// A runtime connector's raw arguments are part of the card: a different body or
// destination can never share the same detached grant.
func TestRuntimeGateCardKeepsTheCompleteToolInput(t *testing.T) {
	r := newLarkDetachRig(t, func(ix proto.Interaction) proto.Resolution {
		return proto.Resolution{Dismiss: true, Pending: true, ApprovalID: ix.ID, Message: "Nothing was executed. End this turn now."}
	})
	cwd := t.TempDir()
	r.processIn(cwd, testThread)
	r.n.mu.Lock()
	r.n.procs[testThread] = &assistantProc{id: testThread, agent: "claude", cwd: cwd}
	g := r.n.larkCfg.Gates[0]
	g.Tool = &proto.GateTool{Name: "example_gate"}
	r.n.mu.Unlock()
	r.n.state.Put(testThread, sessions.Record{Cwd: cwd, Launcher: "claude"})
	raw := json.RawMessage(`{"args":["POST","/conversations/F1/messages","{\"text\":\"first body\"}"]}`)
	result := r.n.assistantGateTool(context.Background(), &g, testThread, raw)
	r.hub.mu.Lock()
	created := len(r.hub.created)
	r.hub.mu.Unlock()
	if created == 0 {
		t.Fatalf("runtime gate raised no card; tool result = %+v", result)
	}
	card := r.hub.lastCreated(t)
	if string(card.ToolInput) != string(raw) || card.ExecutionCwd != cwd {
		t.Fatalf("runtime gate lost its exact retry identity: cwd=%q input=%s, want cwd=%q input=%s", card.ExecutionCwd, card.ToolInput, cwd, raw)
	}
}

// The real PreToolUse path returns promptly with an explicit non-execution
// result when the manager releases a detachable approval. No request reaches
// the gated API, and the card remains the one to continue later.
func TestLarkGatePendingResultEndsTheToolCallWithoutExecuting(t *testing.T) {
	r := newLarkDetachRig(t, func(ix proto.Interaction) proto.Resolution {
		return proto.Resolution{Dismiss: true, Pending: true, ApprovalID: ix.ID,
			Message: "The approval is still pending. Nothing was executed. End this turn now; a later message will report the outcome."}
	})
	cwd := t.TempDir()
	const command = `ex POST '/conversations/F1/messages' '{"text":"wait for approval"}'`
	spec := runLarkDetachHook(t, r, cwd, command, nil)
	if spec["permissionDecision"] != "deny" {
		t.Fatalf("pending hook decision = %#v, want no execution", spec)
	}
	reason, _ := spec["permissionDecisionReason"].(string)
	if !strings.Contains(reason, "End this turn now") || !strings.Contains(reason, "Nothing was executed") {
		t.Fatalf("pending hook reason = %q", reason)
	}
	card := r.hub.lastCreated(t)
	if !card.Detachable || card.ID == "" {
		t.Fatalf("command-gate card did not opt into detaching: %#v", card)
	}
	if card.ExecutionCwd != cwd || len(card.ToolInput) == 0 {
		t.Fatalf("detachable card lost its exact execution identity: cwd=%q input=%s", card.ExecutionCwd, card.ToolInput)
	}
	if got := r.api.requests(); len(got) != 0 {
		t.Fatalf("the pending command reached the gated API: %+v", got)
	}
}
