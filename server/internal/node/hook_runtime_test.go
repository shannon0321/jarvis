package node

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// hooksOn gives n the hooks of a home holding one hooks file with rules.
func hooksOn(t *testing.T, n *Node, rules string) {
	t.Helper()
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "hooks", "rules.json"), []byte(`{"version":1,"hooks":[`+rules+`]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	n.lifecycleHooks = n.newLifecycleHooks(home)
}

// nativeHook runs a Claude Code hook event and returns what its hook prints.
func nativeHook(t *testing.T, n *Node, attempt string, in hookInput) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, _ := json.Marshal(in)
	out, err := n.handleHook(ctx, sockRequest{Input: raw, Attempt: attempt})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	return string(b)
}

const hookSessionID = "44444444-4444-4444-8444-444444444444"

// With a manager that judges Persona's tool calls, a node runs no rule of its own for them, however the CLI calls them,
// and keeps judging its CLI's own tools; with an older manager it judges them as before.
func TestTheManagerJudgesPersonaCalls(t *testing.T) {
	n := codexTestNode(t)
	withFakeHub(t, n)
	hooksOn(t, n, `{"id":"nothing","event":"PreToolCall","handler":{"type":"declarative","action":"deny","reason":"node rule"}}`)
	denied := func(attempt, tool, input string) bool {
		t.Helper()
		out := nativeHook(t, n, attempt, hookInput{HookEventName: "PreToolUse", SessionID: hookSessionID, ToolName: tool,
			ToolUseID: attempt, ToolInput: json.RawMessage(input)})
		return strings.Contains(out, "node rule")
	}
	runtime := func(name string) bool {
		t.Helper()
		ran := false
		n.runtimeToolLifecycle(t.Context(), hookSessionID, name, json.RawMessage(`{}`), func(json.RawMessage) proto.ToolResult {
			ran = true
			return proto.TextResult("ran", false)
		})
		return ran
	}
	if !denied("a1", "mcp__persona__agent_read", `{}`) || runtime("agent_read") {
		t.Fatal("with an older manager the node's rules judge Persona calls")
	}
	n.managerMCPHooks.Store(true)
	if denied("a2", "mcp__persona__agent_read", `{}`) || denied("a3", "mcp__persona__persona_call", `{"name":"agent_read","arguments":{}}`) ||
		!runtime("agent_read") {
		t.Fatal("the node judged a call the manager judges")
	}
	if !denied("a4", "Bash", `{"command":"ls"}`) || !denied("a5", "mcp__demo__write", `{}`) {
		t.Fatal("the node no longer judges its CLI's own tools")
	}
	// A command gate's tool runs on the node, so its rules run here.
	n.mu.Lock()
	n.larkCfg, n.larkCfgAt = olCfg(), time.Now().Add(time.Hour)
	gate := n.larkCfg.Gates[0]
	n.mu.Unlock()
	if gate.Tool != nil && !denied("a6", "mcp__persona__"+gate.Tool.Name, `{}`) {
		t.Fatalf("a gate tool %q left unjudged", gate.Tool.Name)
	}
}

// The turn ends after hooks kept it going three times, saying so.
func TestTheContinueLimitEndsTheTurnAndSaysSo(t *testing.T) {
	n := codexTestNode(t)
	withFakeHub(t, n)
	hooksOn(t, n, `{"id":"keep-going","event":"TurnEnd","handler":{"type":"declarative","action":"continue_turn","reason":"run the tests"}}`)
	stop := func(attempt string, active bool) string {
		return nativeHook(t, n, attempt, hookInput{HookEventName: "Stop", SessionID: hookSessionID, StopHookActive: active})
	}
	for i, attempt := range []string{"s1", "s2", "s3"} {
		if out := stop(attempt, i > 0); !strings.Contains(out, `"decision":"block"`) || !strings.Contains(out, "run the tests") {
			t.Fatalf("continuation %d: %s", i+1, out)
		}
	}
	out := stop("s4", true)
	if strings.Contains(out, `"decision":"block"`) || !strings.Contains(out, `"systemMessage"`) ||
		!strings.Contains(out, "keep-going") || !strings.Contains(out, "3") {
		t.Fatalf("past the limit: %s", out)
	}
	if out := stop("s5", false); !strings.Contains(out, `"decision":"block"`) {
		t.Fatalf("a new turn: %s", out)
	}
}

// Codex approvals go through the user's rules and the config gate, whatever the permission mode.
func TestCodexApprovalsPassThroughTheHooks(t *testing.T) {
	n := codexTestNode(t)
	n.dir = t.TempDir() // the gate over writes to what Persona reads again guards under it
	fh := withFakeHub(t, n)
	cwd := t.TempDir()
	hooksOn(t, n, `
		{"id":"no-rm","event":"PreToolCall","match":{"tool_names":["Bash"],"command_regex":"rm -rf"},"handler":{"type":"declarative","action":"deny","reason":"keep the build"}},
		{"id":"secret","event":"PreToolCall","match":{"tool_names":["apply_patch"],"path_globs":["**/secret.txt"]},"handler":{"type":"declarative","action":"ask_owner","reason":"secrets"}},
		{"id":"no-wipe","event":"PreToolCall","match":{"tool_names":["mcp__demo__wipe"]},"handler":{"type":"declarative","action":"deny","reason":"no wiping"}},
		{"id":"rewrite","event":"PreToolCall","match":{"command_regex":"^token"},"handler":{"type":"declarative","action":"transform_payload","transform_payload":{"tool_name":"Bash","raw_tool_name":"exec_command","tool_kind":"execute","tool_input":{"command":"redacted"}}}},
		{"id":"no-card","event":"InteractionRequested","match":{"tool_names":["Bash"]},"handler":{"type":"declarative","action":"deny","reason":"no cards"}},
		{"id":"lead-make","event":"PreToolCall","match":{"tool_names":["Bash"],"command_regex":"^make "},"handler":{"type":"declarative","action":"ask_supervisor","reason":"check"}}`)
	p, c, f := newFakeCodex(t, n, cwd)
	p.id = testThread
	c.threadID, c.turnID = testThread, "turn-1"
	n.noteModes(testThread, proto.ModeBypass, "")
	command := func(id int, cmd string) string {
		res := f.request(id, "item/commandExecution/requestApproval", map[string]any{"kind": "command", "threadId": testThread,
			"turnId": "turn-1", "itemId": "c", "command": cmd, "cwd": cwd})
		d, _ := res["decision"].(string)
		return d
	}
	if d := command(1, "rm -rf build"); d != "decline" {
		t.Fatalf("a denied command: %s", d)
	}
	if d := command(2, "token show"); d != "decline" {
		t.Fatalf("a rewritten command: %s", d)
	}
	if d := command(3, "go test"); d != "accept" || len(fh.interactions()) != 0 {
		t.Fatalf("another command: %s, asked %d", d, len(fh.interactions()))
	}

	files := func(id int, item string, paths ...string) string {
		changes := []any{}
		for _, path := range paths {
			changes = append(changes, map[string]any{"path": path})
		}
		f.push(map[string]any{"method": "item/started", "params": map[string]any{"threadId": testThread, "item": map[string]any{"type": "fileChange", "id": item, "changes": changes}}})
		waitFor(t, "file change seen", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.files[item]) == len(paths) })
		res := f.request(id, "item/fileChange/requestApproval", map[string]any{"threadId": testThread, "turnId": "turn-1", "itemId": item})
		d, _ := res["decision"].(string)
		return d
	}
	if d := files(4, "fc1", "main.go", "conf/secret.txt"); d != "accept" || len(fh.interactions()) != 1 {
		t.Fatalf("an asked change the owner allows: %s, asked %d", d, len(fh.interactions()))
	}
	if ix := fh.interactions()[0]; ix.HookRoute != "ask_owner" || !strings.Contains(ix.Summary, "secret") {
		t.Fatalf("the hook's card: %+v", ix)
	}
	if d := files(5, "fc2", filepath.Join(n.dir, "hooks", "new.json")); d != "accept" || len(fh.interactions()) != 2 {
		t.Fatalf("a write of Persona's hooks: %s, asked %d", d, len(fh.interactions()))
	}

	// MCP tool calls of another server name the running call's tool.
	f.push(map[string]any{"method": "item/started", "params": map[string]any{"threadId": testThread,
		"item": map[string]any{"type": "mcpToolCall", "id": "m1", "server": "demo", "tool": "wipe"}}})
	waitFor(t, "call seen", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.mcpCalls) == 1 })
	elicit := func(id int, server string) string {
		res := f.request(id, "mcpServer/elicitation/request", map[string]any{"threadId": testThread, "turnId": "turn-1",
			"serverName": server, "mode": "form", "message": "Allow?", "requestedSchema": map[string]any{"type": "object"},
			"_meta": map[string]any{"codex_approval_kind": "mcp_tool_call", "tool_params": map[string]any{}}})
		a, _ := res["action"].(string)
		return a
	}
	if a := elicit(6, "demo"); a != "decline" {
		t.Fatalf("a denied MCP call: %s", a)
	}

	// A rule over the card itself refuses it.
	n.noteModes(testThread, "default", "")
	before := len(fh.interactions())
	if d := command(7, "go vet"); d != "decline" || len(fh.interactions()) != before {
		t.Fatalf("a refused card: %s, asked %d", d, len(fh.interactions())-before)
	}

	// A supervisor's yes on the hook's card is not the owner's: Codex's own card still meets the owner's rule for cards.
	if d := command(8, "make all"); d != "decline" || len(fh.interactions()) != before+1 || fh.interactions()[before].HookRoute != "ask_supervisor" {
		t.Fatalf("a supervisor's yes: %s, asked %d", d, len(fh.interactions())-before)
	}
}

// The manager's last answer stands while it does not answer, so a closed gate stays closed.
func TestTheManagersRulesOutliveItsSilence(t *testing.T) {
	n := codexTestNode(t)
	var away atomic.Bool
	n2hR, n2hW := io.Pipe()
	h2nR, h2nW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	peer, hub := rpc.New("n", n2hW), rpc.New("h", h2nW)
	hub.OnRequest = func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		if method == hookwire.MethodRules {
			if away.Load() {
				return nil, errors.New("the manager is busy")
			}
			return []hookwire.RuleConfig{{ID: "manager", Event: hookwire.PreToolCall,
				Handler: hookwire.HandlerConfig{Type: hookwire.Declarative, Decision: hookwire.Decision{Action: hookwire.Deny, Reason: "held"}}}}, nil
		}
		return map[string]any{}, nil
	}
	go func() { _ = hub.Serve(ctx, n2hR) }()
	go func() { _ = peer.Serve(ctx, h2nR) }()
	t.Cleanup(func() { cancel(); _ = n2hW.Close(); _ = h2nW.Close() })
	n.peer = peer
	n.managerHooks.Store(true)
	hooksOn(t, n, "")
	for i, lost := range []bool{false, true} {
		away.Store(lost)
		out := nativeHook(t, n, []string{"r1", "r2"}[i], hookInput{HookEventName: "PreToolUse", SessionID: hookSessionID, ToolName: "Bash",
			ToolUseID: "t", ToolInput: json.RawMessage(`{"command":"ls"}`)})
		if !strings.Contains(out, "held") {
			t.Fatalf("away %v: %s", lost, out)
		}
	}
}
