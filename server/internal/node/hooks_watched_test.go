package node

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
	"github.com/shannon0321/jarvis/server/internal/node/hookengine"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
)

// stuckRules records the runs of command hooks, each of which stays at work until the test ends and then denies.
type stuckRules struct {
	ran     chan hookwire.Invocation
	release chan struct{}
}

func (s stuckRules) RunCommand(_ context.Context, _ hookwire.HandlerConfig, in hookwire.Invocation) (eval.CommandResult, error) {
	s.ran <- in
	<-s.release
	return eval.CommandResult{ExitCode: 2}, nil
}

func (s stuckRules) next(t *testing.T) hookwire.Invocation {
	t.Helper()
	select {
	case in := <-s.ran:
		return in
	case <-time.After(5 * time.Second):
		t.Fatal("the rule never heard of it")
		return hookwire.Invocation{}
	}
}

// watchRules gives n a hooks file of command rules on events, none with a mode, their handlers stuck.
func watchRules(t *testing.T, n *Node, events ...hookwire.Event) stuckRules {
	t.Helper()
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	var rules []map[string]any
	for _, event := range events {
		rules = append(rules, map[string]any{"id": "watch-" + string(event), "event": event,
			"handler": map[string]any{"type": "command", "command": []string{"record"}, "timeout_ms": 60000}})
	}
	raw, _ := json.Marshal(map[string]any{"version": 1, "hooks": rules})
	if err := os.WriteFile(filepath.Join(home, "hooks", "rules.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s := stuckRules{make(chan hookwire.Invocation, 8), make(chan struct{})}
	t.Cleanup(func() { close(s.release) })
	n.lifecycleHooks = hookengine.New(hookengine.Dependencies{Home: home, Commands: s})
	return s
}

// SessionStart and PreCompact only watch: Claude Code's hook returns at once and prints nothing (stdout would become
// compaction instructions, exit 2 would block one), while the rule is still at work and about to deny. A subagent's
// compaction is not told.
func TestClaudesSessionStartAndPreCompactOnlyWatch(t *testing.T) {
	n := codexTestNode(t)
	withFakeHub(t, n)
	rules := watchRules(t, n, hookwire.SessionStart, hookwire.PreCompact)
	for _, in := range []hookInput{
		{HookEventName: "SessionStart", SessionID: hookSessionID, Source: "startup"},
		{HookEventName: "PreCompact", SessionID: hookSessionID, Trigger: "auto"},
	} {
		done := make(chan string)
		go func() { done <- nativeHook(t, n, in.HookEventName, in) }()
		select {
		case out := <-done:
			if out != "null" {
				t.Fatalf("%s printed %s", in.HookEventName, out)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s waited for the rule", in.HookEventName)
		}
		got := rules.next(t)
		if got.Event != hookengine.NativeEvent(in.HookEventName, "") || got.Session.SessionID != hookSessionID || got.Session.Harness != "claude" {
			t.Fatalf("%+v", got)
		}
		if got.Event == hookwire.PreCompact && string(got.Payload) != `{"trigger":"auto"}` {
			t.Fatalf("payload %s", got.Payload)
		}
	}
	nativeHook(t, n, "sub", hookInput{HookEventName: "PreCompact", SessionID: hookSessionID, Trigger: "auto", AgentID: "child"})
	select {
	case got := <-rules.ran:
		t.Fatalf("a subagent's compaction was told: %+v", got)
	case <-time.After(100 * time.Millisecond):
	}
}

// Claude Code's own hooks see its compactions; the node tells the rest, before the CLI is asked: a runtime's, which loads
// none of them, and a Codex's compaction before a message goes in.
func TestPersonasCompactionsAreToldToPreCompact(t *testing.T) {
	n, _, _ := runtimeCompactFixture(t)
	rules := watchRules(t, n, hookwire.PreCompact)
	n.state.Put(runtimeCompactTestID, sessions.Record{Cwd: filepath.Join(n.home, ".persona", "assistant"), Launcher: "agy"})
	if _, err := nodeCall(t, n, "assistant.compact", map[string]any{"session_id": runtimeCompactTestID}); err != nil {
		t.Fatal(err)
	}
	if got := rules.next(t); got.Session.Harness != "agy" || string(got.Payload) != `{"trigger":"manual"}` {
		t.Fatalf("%+v %s", got.Session, got.Payload)
	}

	// No terminal here, so the /compact is refused after the rules heard of it; a Claude's is left to its own hook.
	for _, launcher := range []string{"claude", "codex"} {
		id := "55555555-5555-4555-8555-" + map[string]string{"claude": "555555555555", "codex": "666666666666"}[launcher]
		n.state.Put(id, sessions.Record{Launcher: launcher, Cwd: t.TempDir()})
		if err := n.compactLocked(t.Context(), id); err == nil {
			t.Fatalf("%s: /compact went nowhere without an error", launcher)
		}
	}
	got := rules.next(t)
	if got.Session.Harness != "codex" || string(got.Payload) != `{"trigger":"before_send"}` {
		t.Fatalf("%+v %s", got.Session, got.Payload)
	}
	select {
	case more := <-rules.ran:
		t.Fatalf("told twice: %+v %s", more.Session, more.Payload)
	case <-time.After(100 * time.Millisecond):
	}
}
