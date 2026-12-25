package hookengine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestObserveReportsFastTurnsWithoutDuplicatingSnapshots(t *testing.T) {
	var seen []string
	e := New(Dependencies{Rules: func(_ context.Context, in hookwire.Invocation) []hookwire.RuleConfig {
		var payload struct {
			TurnID string `json:"turn_id"`
		}
		if err := json.Unmarshal(in.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		seen = append(seen, string(in.Event)+":"+payload.TurnID)
		return nil
	}})
	session := func() hookwire.SessionContext { return hookwire.SessionContext{SessionID: "test"} }
	row := proto.Session{SessionID: "test", Status: proto.StatusUnknown}
	e.Observe(t.Context(), row, session)
	row.Status = proto.StatusWorking
	row.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "first", Open: true}}
	e.Observe(t.Context(), row, session)
	row.Status, row.Facets.Turn = proto.StatusIdle, &proto.TurnState{ID: "second"}
	e.Observe(t.Context(), row, session)
	e.Observe(t.Context(), row, session)
	want := []string{"TurnStart:first", "TurnEnd:first", "TurnStart:second", "TurnEnd:second", "SessionIdle:second"}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("events = %v, want %v", seen, want)
	}
}

type fakeClock struct{ t time.Time }

func (c fakeClock) Now() time.Time { return c.t }

type commandFunc func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) (CommandResult, error)

func (f commandFunc) RunCommand(ctx context.Context, cfg hookwire.HandlerConfig, in hookwire.Invocation) (CommandResult, error) {
	return f(ctx, cfg, in)
}

type httpFunc func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) ([]byte, error)

func (f httpFunc) RunHTTP(ctx context.Context, cfg hookwire.HandlerConfig, in hookwire.Invocation) ([]byte, error) {
	return f(ctx, cfg, in)
}

type extensionFunc func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) ([]byte, error)

func (f extensionFunc) CallExtension(ctx context.Context, cfg hookwire.HandlerConfig, in hookwire.Invocation) ([]byte, error) {
	return f(ctx, cfg, in)
}

func writeConfig(t *testing.T, dir string, config any) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hooks.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCommandExitCodesAndFailures(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		run    CommandResult
		err    error
		policy hookwire.FailurePolicy
		want   hookwire.Action
		reason string
	}{
		{name: "empty", want: hookwire.Pass},
		{name: "structured", run: CommandResult{Stdout: []byte(`{"action":"deny","reason":"closed"}`)}, want: hookwire.Deny, reason: "closed"},
		{name: "reject", run: CommandResult{ExitCode: 2, Stderr: []byte("blocked\ndetails")}, want: hookwire.Deny, reason: "blocked"},
		{name: "reject with JSON", run: CommandResult{ExitCode: 2, Stdout: []byte(`{"reason":"JSON"}`), Stderr: []byte("plain")}, want: hookwire.Deny, reason: "JSON"},
		{name: "exit", run: CommandResult{ExitCode: 3}, want: hookwire.Deny, reason: "test"},
		{name: "timeout", err: context.DeadlineExceeded, policy: hookwire.FailAskOwner, want: hookwire.AskOwner, reason: "test"},
		{name: "invalid", run: CommandResult{Stdout: []byte("{")}, policy: hookwire.FailOpen, want: hookwire.Pass},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			writeConfig(t, filepath.Join(home, "hooks"), map[string]any{"version": 1, "hooks": []hookwire.RuleConfig{{
				ID: "test", Event: hookwire.PreToolCall, Handler: hookwire.HandlerConfig{Type: hookwire.Command, FailurePolicy: test.policy},
			}}})
			at := time.Unix(1750, 0).UTC()
			e := New(Dependencies{Home: home, Clock: fakeClock{at}, Commands: commandFunc(func(ctx context.Context, _ hookwire.HandlerConfig, in hookwire.Invocation) (CommandResult, error) {
				if in.SchemaVersion != hookwire.SchemaVersion || in.Plane != hookwire.Node || in.Timestamp != at || in.InvocationID == "" {
					t.Fatalf("invocation = %+v", in)
				}
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("command has no deadline")
				}
				return test.run, test.err
			})})
			got, err := e.Run(t.Context(), hookwire.Invocation{Event: hookwire.PreToolCall}, nil)
			if err != nil || got.Action != test.want || got.Reason != test.reason {
				t.Fatalf("decision %+v, error %v", got, err)
			}
		})
	}
}

func TestWorkspaceTrustAndHookOrdering(t *testing.T) {
	t.Parallel()
	home, repo := t.TempDir(), t.TempDir()
	repo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	config := []hookwire.RuleConfig{
		{ID: "global", Event: hookwire.PreToolCall, Handler: hookwire.HandlerConfig{Type: hookwire.Command}},
		{ID: "extension", Event: hookwire.PreToolCall, Handler: hookwire.HandlerConfig{Type: hookwire.Extension}},
	}
	global := map[string]any{"version": 1, "hooks": config}
	writeConfig(t, filepath.Join(home, "hooks"), global)
	writeConfig(t, filepath.Join(repo, ".persona"), map[string]any{"version": 1, "trusted_workspaces": []string{repo}, "hooks": []hookwire.RuleConfig{
		{ID: "workspace-http", Event: hookwire.PreToolCall, Handler: hookwire.HandlerConfig{Type: hookwire.HTTP}},
		{ID: "workspace", Event: hookwire.PreToolCall, Match: hookwire.Matcher{Any: []hookwire.Matcher{{CommandRegex: "^false$"}, {PathGlobs: []string{"**/example.txt"}}}}, Handler: hookwire.HandlerConfig{
			Type: hookwire.Declarative, Decision: hookwire.Decision{Action: hookwire.InjectContext, InjectContext: []hookwire.Context{{Text: "workspace"}}},
		}},
	}})
	e := New(Dependencies{
		Home: home, Commands: commandFunc(func(_ context.Context, _ hookwire.HandlerConfig, _ hookwire.Invocation) (CommandResult, error) {
			calls = append(calls, "global")
			return CommandResult{Stdout: []byte(`{"transform_payload":{"path":"target/example.txt"}}`)}, nil
		}),
		HTTP: httpFunc(func(_ context.Context, _ hookwire.HandlerConfig, in hookwire.Invocation) ([]byte, error) {
			calls = append(calls, "workspace-http")
			if string(in.Payload) != `{"path":"target/example.txt"}` {
				return nil, errors.New("the transform was not passed to the next hook")
			}
			return []byte(`{"action":"ask_supervisor","reason":"check"}`), nil
		}),
		Extensions: extensionFunc(func(context.Context, hookwire.HandlerConfig, hookwire.Invocation) ([]byte, error) {
			calls = append(calls, "extension")
			return []byte(`{"action":"emit_messages","emit_messages":[{"summary":"extension"}]}`), nil
		}),
		Providers: []Provider{{ID: "built-in", Event: hookwire.PreToolCall, Evaluate: func(context.Context, hookwire.Invocation) (hookwire.Decision, error) {
			calls = append(calls, "built-in")
			return hookwire.Decision{Action: hookwire.Pass}, nil
		}}},
	})
	in := hookwire.Invocation{Event: hookwire.PreToolCall, Session: hookwire.SessionContext{RepoRoot: repo}, Payload: json.RawMessage(`{"path":"untouched"}`)}
	validate := func(raw json.RawMessage) bool { return json.Valid(raw) }
	got, err := e.Run(t.Context(), in, validate)
	want := []string{"built-in", "extension", "global"}
	if err != nil || !reflect.DeepEqual(calls, want) || len(got.InjectContext) != 1 || len(got.EmitMessages) != 1 {
		t.Fatalf("untrusted: calls %v, decision %+v, error %v", calls, got, err)
	}
	global["trusted_workspaces"] = []string{repo}
	writeConfig(t, filepath.Join(home, "hooks"), global)
	calls = nil
	got, err = e.Run(t.Context(), in, validate)
	want = append(want, "workspace-http")
	if err != nil || !reflect.DeepEqual(calls, want) || got.Action != hookwire.AskSupervisor || got.RuleID != "workspace-http" {
		t.Fatalf("trusted: calls %v, decision %+v, error %v", calls, got, err)
	}
}

func TestDenyShortCircuitsAfterAnAsk(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	var rules []hookwire.RuleConfig
	for i, action := range []hookwire.Action{hookwire.AskOwner, hookwire.Deny, hookwire.Pass} {
		rules = append(rules, hookwire.RuleConfig{ID: string(action), Event: hookwire.PreToolCall, Priority: i,
			Handler: hookwire.HandlerConfig{Type: hookwire.Declarative, Decision: hookwire.Decision{Action: action}}})
	}
	writeConfig(t, filepath.Join(home, "hooks"), map[string]any{"version": 1, "hooks": rules})
	e := New(Dependencies{Home: home, Providers: []Provider{
		{Priority: 3, Event: hookwire.PreToolCall, Evaluate: func(context.Context, hookwire.Invocation) (hookwire.Decision, error) {
			t.Fatal("provider ran after deny")
			return hookwire.Decision{}, nil
		}},
	}})
	got, err := e.Run(t.Context(), hookwire.Invocation{Event: hookwire.PreToolCall}, nil)
	if err != nil || got.Action != hookwire.Deny || got.RuleID != "deny" {
		t.Fatalf("decision %+v, error %v", got, err)
	}
}
