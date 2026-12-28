package assistant

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/hookengine"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
	nodehooks "github.com/shannon0321/jarvis/server/internal/node/hookengine"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// hookRuns records each command hook a runtime runs, as "<plane>:<event> <tool>".
type hookRuns struct {
	mu   sync.Mutex
	runs []string
}

type planeRunner struct {
	log   *hookRuns
	plane string
}

func (r planeRunner) RunCommand(_ context.Context, _ hookwire.HandlerConfig, in hookwire.Invocation) (eval.CommandResult, error) {
	var tool hookwire.ToolPayload
	_ = json.Unmarshal(in.Payload, &tool)
	r.log.mu.Lock()
	defer r.log.mu.Unlock()
	r.log.runs = append(r.log.runs, r.plane+":"+string(in.Event)+" "+tool.ToolName)
	return eval.CommandResult{}, nil
}

func (l *hookRuns) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.runs
	l.runs = nil
	return out
}

// connectorTool is an extension's connector tool: a brokered one, which records its calls.
type connectorTool struct {
	leanBudgetExt
	mu    sync.Mutex
	calls []string
}

func (c *connectorTool) AgentTools(context.Context, bool) (agents, assistantOnly []proto.Tool) {
	return []proto.Tool{{Name: "demo_write_item", Description: "Writes a demo item", InputSchema: json.RawMessage(`{"type":"object"}`)}}, nil
}

func (c *connectorTool) ConnectorTool(name string) bool { return name == "demo_write_item" }

func (c *connectorTool) CallTool(_ context.Context, _, _, name string, args json.RawMessage, _ bool) (proto.ToolResult, bool) {
	if !c.ConnectorTool(name) {
		return proto.ToolResult{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, name+" "+string(args))
	return proto.TextResult("written", false), true
}

// managerWithNodes is a manager that takes its computers' requests, its main conversation conv1 on "server", with a
// database.
func managerWithNodes(t *testing.T) *Service {
	t.Helper()
	f := newFakeHub()
	f.hello.Assistant.MachineID, f.hello.Locale = "server", "en"
	devices := newFleetDevs()
	devices.add("server", "Server")
	devices.add("box", "Box")
	st := todoTestDB(t)
	s := New(Options{Hub: f, Store: func() Store { return st }, Logf: testLogf(t), Devices: devices})
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	f.known["conv1"] = true
	main := proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}
	f.setSessions("server", main)
	devices.setSessions("server", []proto.Session{main})
	return s
}

// A Persona tool call meets its hooks exactly once, whichever computer and CLI it comes from: the manager judges it at
// one place, a current node is sent no rule for it and runs none of its own, and a denied call reaches no tool. The CLI's
// own tools stay the node's.
func TestAPersonaToolCallMeetsItsHooksOnce(t *testing.T) {
	s := managerWithNodes(t)
	ext := &connectorTool{}
	s.SetExtensions(ext)
	// One home for both, as on the computer that hosts the manager: the same hooks file is the node's and the manager's.
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "hooks", "audit.json"), []byte(`{"version":1,"hooks":[
		{"id":"pre","event":"PreToolCall","handler":{"type":"command","command":["audit"]}},
		{"id":"post","event":"PostToolCall","handler":{"type":"command","command":["audit"]}},
		{"id":"no-new-work","event":"PreToolCall","match":{"tool_names":["todo_create","demo_delete"]},"handler":{"type":"declarative","action":"deny","reason":"no new work"}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	log := &hookRuns{}
	s.lifecycleHooks = hookengine.New(hookengine.Dependencies{Home: home, Logf: t.Logf, Commands: planeRunner{log, "manager"},
		Store: s.hookRules, Tripped: s.hookRules.Trip})
	node := nodehooks.New(nodehooks.Dependencies{Home: home, Commands: planeRunner{log, "node"},
		ManagerJudges: func(string) bool { return true },
		Rules: func(ctx context.Context, in hookwire.Invocation) []hookwire.RuleConfig {
			raw, _ := json.Marshal(hookwire.RulesRequest{SessionID: in.Session.SessionID, Event: in.Event})
			out, _, err := s.NodeRequest(ctx, "box", hookwire.MethodRules, raw)
			if err != nil {
				t.Fatal(err)
			}
			rules, _ := out.([]hookwire.RuleConfig)
			return rules
		}})
	// A rule the owner approved, sent to nodes for their events and judged by the manager for its own tools.
	if res := s.mcpCall(t.Context(), "server", "conv1", "persona_settings", json.RawMessage(
		`{"action":"set","key":"hooks","value":{"id":"keep-archive","event":"PreToolCall","match":{"tool_names":["agent_archive"]},"handler":{"type":"declarative","action":"deny","reason":"kept"}}}`), true); res.IsError {
		t.Fatal(res.Content[0].Text)
	}
	log.take()
	ctx := t.Context()
	nodeSees := func(name string) {
		t.Helper()
		// Claude Code's PreToolUse on the computer, and a ticketed runtime's call through the node.
		tool := nodehooks.Tool("mcp__persona__"+name, "tu", json.RawMessage(`{}`), nil)
		payload, _ := json.Marshal(tool)
		in := hookwire.Invocation{Event: hookwire.PreToolCall, Session: hookwire.SessionContext{SessionID: "w"}, Payload: payload}
		for _, run := range []func() (eval.Result, error){
			func() (eval.Result, error) { return node.Run(ctx, in, nil) },
			func() (eval.Result, error) { return node.Gateway(ctx, name, in, nil) },
		} {
			if got, err := run(); err != nil || got.Action != hookwire.Pass {
				t.Fatalf("the node judged %s: %+v %v", name, got, err)
			}
		}
	}
	managerRuns := func(machine, session, name string, assistant bool) proto.ToolResult {
		t.Helper()
		params, _ := json.Marshal(map[string]any{"name": name, "args": map[string]any{}, "session_id": session, "assistant": assistant})
		out, handled, err := s.NodeRequest(ctx, machine, "mcp.call", params)
		if err != nil || !handled {
			t.Fatal(handled, err)
		}
		return out.(proto.ToolResult)
	}
	for _, tc := range []struct {
		machine, session, name string
		assistant              bool
	}{
		{"server", "conv1", "agents_list", true},      // an assistant tool, through Service.Tool
		{"box", "worker01", "demo_write_item", false}, // a connector's tool
	} {
		nodeSees(tc.name)
		if got := log.take(); len(got) != 0 {
			t.Fatalf("%s: the node ran %v", tc.name, got)
		}
		res := managerRuns(tc.machine, tc.session, tc.name, tc.assistant)
		want := []string{"manager:PreToolCall " + tc.name, "manager:PostToolCall " + tc.name}
		if got := log.take(); res.IsError || !slices.Equal(got, want) {
			t.Fatalf("%s: %+v ran %v, want %v", tc.name, res, got, want)
		}
	}
	if !slices.Equal(ext.calls, []string{"demo_write_item {}"}) {
		t.Fatalf("connector calls %v", ext.calls)
	}

	// A denied call reaches no tool: the files' rules and the store's.
	for name, call := range map[string]proto.ToolResult{
		"todo_create":   managerRuns("server", "conv1", "todo_create", true),
		"agent_archive": managerRuns("server", "conv1", "agent_archive", true),
	} {
		if !call.IsError || !strings.Contains(call.Content[0].Text, map[string]string{"todo_create": "no new work", "agent_archive": "kept"}[name]) {
			t.Fatalf("%s: %+v", name, call)
		}
	}
	if open := s.openTodos(ctx, func(*Todo) bool { return true }); len(open) != 0 {
		t.Fatalf("a denied call made %+v", open)
	}
	if res := s.mcpCall(ctx, "server", "conv1", "persona_settings", json.RawMessage(
		`{"action":"set","key":"hooks","value":{"id":"no-writes","event":"PreToolCall","match":{"tool_names":["demo_write_item"]},"handler":{"type":"declarative","action":"deny","reason":"read only"}}}`), true); res.IsError {
		t.Fatal(res.Content[0].Text)
	}
	if res := managerRuns("box", "worker01", "demo_write_item", false); !res.IsError || res.Content[0].Text != "hook no-writes (the owner's rule) refused this call: \"read only\". Do not retry it unchanged." ||
		len(ext.calls) != 1 {
		t.Fatalf("a denied connector call: %+v, calls %v", res, ext.calls)
	}
	// The floor is the owner's way back: no rule holds it, and observers still see it.
	log.take()
	if res := managerRuns("server", "conv1", "persona_settings", true); res.IsError {
		t.Fatal(res.Content[0].Text)
	}
	if got := log.take(); len(got) != 0 {
		t.Fatalf("a floor tool was judged: %v", got)
	}

	// The CLI's own tools are the node's: its file and the manager's approved rules run there, once.
	bash := nodehooks.Tool("Bash", "tu", json.RawMessage(`{"command":"ls"}`), nil)
	payload, _ := json.Marshal(bash)
	if got, err := node.Run(ctx, hookwire.Invocation{Event: hookwire.PreToolCall, Session: hookwire.SessionContext{SessionID: "w"}, Payload: payload}, nil); err != nil || got.Action != hookwire.Pass {
		t.Fatalf("%+v %v", got, err)
	}
	if got := log.take(); !slices.Equal(got, []string{"node:PreToolCall Bash"}) {
		t.Fatalf("a native call ran %v", got)
	}
}

// A hook that runs something waits for the owner's card before it ever runs, and while a slow one runs no lock of the
// manager's is held: the owner's changes and other calls go on.
func TestAStoredCommandHookWaitsForTheOwnerAndHoldsNothing(t *testing.T) {
	s := managerWithNodes(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var runs []string
	var mu sync.Mutex
	s.lifecycleHooks = hookengine.New(hookengine.Dependencies{Home: t.TempDir(), Logf: t.Logf, Store: s.hookRules, Tripped: s.hookRules.Trip,
		Commands: commandHook(func(in hookwire.Invocation) {
			mu.Lock()
			runs = append(runs, string(in.Event))
			mu.Unlock()
			close(entered)
			<-release
		})})
	call := func(name, args string) proto.ToolResult {
		return s.mcpCall(t.Context(), "server", "conv1", name, json.RawMessage(args), true)
	}
	done := make(chan proto.ToolResult, 1)
	go func() {
		done <- call("persona_settings", `{"action":"set","key":"hooks","value":{"id":"slow","event":"PreToolCall","match":{"tool_names":["agents_list"]},"handler":{"type":"command","command":["slow"]}}}`)
	}()
	waitFor(t, "the card", func() bool { return len(s.pendingInteractions()) == 1 })
	ix := s.pendingInteractions()[0]
	if !strings.Contains(ix.Summary, "runs slow") {
		t.Fatalf("card: %s", ix.Summary)
	}
	if res := call("agents_list", `{}`); res.IsError {
		t.Fatal(res.Content[0].Text)
	}
	yes := true
	if err := s.resolveApproved(devicewire.WithOwnerAnswer(t.Context()), ix.ID, proto.Resolution{Allow: &yes}, nil); err != nil {
		t.Fatal(err)
	}
	if res := <-done; res.IsError || !strings.Contains(res.Content[0].Text, "The owner allowed it.") {
		t.Fatalf("approved: %+v", res)
	}
	slow := make(chan proto.ToolResult, 1)
	go func() { slow <- call("agents_list", `{}`) }()
	<-entered
	// Meanwhile the manager serves and writes on.
	for _, res := range []proto.ToolResult{call("persona_settings", `{"action":"get","key":"hooks","id":"slow"}`),
		call("todo_create", `{"title":"Demo"}`)} {
		if res.IsError {
			t.Fatal(res.Content[0].Text)
		}
	}
	close(release)
	if res := <-slow; res.IsError {
		t.Fatal(res.Content[0].Text)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(runs, []string{"PreToolCall"}) {
		t.Fatalf("runs %v", runs)
	}
}

// commandHook runs a command hook as a function and passes.
type commandHook func(hookwire.Invocation)

func (f commandHook) RunCommand(_ context.Context, _ hookwire.HandlerConfig, in hookwire.Invocation) (eval.CommandResult, error) {
	f(in)
	return eval.CommandResult{}, nil
}

// A hook command of the manager's runs in a conversation's folder only when the conversation is on this computer.
func TestHookCommandsRunOnlyInFoldersHere(t *testing.T) {
	s := managerWithNodes(t)
	s.hub.(*fakeHub).devices = []Device{{ID: "server", Kind: "local"}, {ID: "box", Kind: "ssh"}}
	for machine, want := range map[string]string{"server": "/w", "box": "", "": ""} {
		in := hookwire.Invocation{Session: hookwire.SessionContext{MachineID: machine, Cwd: "/w"}}
		if got := s.hookDir(t.Context(), in); got != want {
			t.Errorf("%q: %q, want %q", machine, got, want)
		}
	}
}

// A refused or held Persona call says which rule of the owner's did it, and not to send the same again.
func TestARefusedPersonaCallSaysWhichRuleDidIt(t *testing.T) {
	s := managerWithNodes(t)
	call := func(name, args string) proto.ToolResult {
		return s.mcpCall(t.Context(), "server", "conv1", name, json.RawMessage(args), true)
	}
	if res := call("persona_settings", `{"action":"set","key":"hooks","value":{"version":1,"hooks":[
		{"id":"no-lists","event":"PreToolCall","match":{"tool_names":["agents_list"]},"handler":{"type":"declarative","action":"deny"}},
		{"id":"ask-work","event":"PreToolCall","match":{"tool_names":["todo_create"]},"handler":{"type":"declarative","action":"ask_owner","reason":"sure?"}}]}}`); res.IsError {
		t.Fatal(res.Content[0].Text)
	}
	says := func(res proto.ToolResult, want string) {
		t.Helper()
		if !res.IsError || res.Content[0].Text != want {
			t.Errorf("%q, want %q", res.Content[0].Text, want)
		}
	}
	says(call("agents_list", `{}`), "hook no-lists (the owner's rule) refused this call. Do not retry it unchanged.")
	held := make(chan proto.ToolResult, 1)
	go func() { held <- call("todo_create", `{"title":"Demo"}`) }()
	waitFor(t, "the card", func() bool { return len(s.pendingInteractions()) == 1 })
	no := false
	answer := proto.Resolution{Allow: &no, Message: "not now."}
	if err := s.resolveApproved(devicewire.WithOwnerAnswer(t.Context()), s.pendingInteractions()[0].ID, answer, nil); err != nil {
		t.Fatal(err)
	}
	says(<-held, "hook ask-work (the owner's rule) held this call and it was not allowed: \"not now\". Do not retry it unchanged.")
}
