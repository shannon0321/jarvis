package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type spawnFixture func(context.Context, Launch) (io.ReadWriteCloser, error)

func (fn spawnFixture) Spawn(ctx context.Context, launch Launch) (io.ReadWriteCloser, error) {
	return fn(ctx, launch)
}

type ticketFixture struct{}

func (ticketFixture) Issue(context.Context, string) (string, error) { return "fixture-ticket", nil }

type clockFixture struct{}

func (clockFixture) Now() time.Time { return time.Unix(1000, 0) }

func TestAppServerPreservesGlobalOverrides(t *testing.T) {
	runtime := NewRuntime(Config{Dialect: "codex", PersonaExecutable: "/stage/personad", Instructions: "fixture"})
	profile := Profile{Name: "codex", Args: []string{"-c", `model_provider="custom"`}}
	launch := runtime.launch(profile, "/stage", &proto.Session{SessionID: "fixture-session", PermissionMode: proto.ModeDefault}, "fixture-ticket")
	if slices.Contains(launch.Args, `mcp_servers.persona.default_tools_approval_mode="approve"`) {
		t.Fatal("an interactive session changed the Persona MCP approval policy")
	}
	if !slices.Equal(launch.Args[:2], profile.Args) || !slices.Equal(launch.Args[len(launch.Args)-2:], []string{"app-server", "--stdio"}) {
		t.Fatalf("launcher and runtime overrides must share the global argument list: %v", launch.Args)
	}
}

type appFixture struct {
	t      *testing.T
	stream net.Conn
	read   *bufio.Scanner
}

func newAppFixture(t *testing.T) (io.ReadWriteCloser, *appFixture) {
	t.Helper()
	runtime, app := net.Pipe()
	t.Cleanup(func() { _ = runtime.Close(); _ = app.Close() })
	return runtime, &appFixture{t: t, stream: app, read: bufio.NewScanner(app)}
}

func (f *appFixture) receive(method string) Message {
	f.t.Helper()
	var message Message
	if !f.read.Scan() || json.Unmarshal(f.read.Bytes(), &message) != nil {
		f.t.Errorf("missing native request %s: %v", method, f.read.Err())
		return message
	}
	if message.Method != method {
		f.t.Errorf("native request = %q, want %q", message.Method, method)
	}
	return message
}

func (f *appFixture) write(message any) {
	f.t.Helper()
	if err := json.NewEncoder(f.stream).Encode(message); err != nil {
		f.t.Errorf("write native frame: %v", err)
	}
}

func (f *appFixture) event(method string, params map[string]any) {
	f.t.Helper()
	f.write(map[string]any{"method": method, "params": params})
}

func (f *appFixture) onThread(method string, params map[string]any) {
	f.t.Helper()
	params["threadId"] = "thread-main"
	f.event(method, params)
}

func (f *appFixture) answer(request Message, result any) {
	f.t.Helper()
	f.write(map[string]any{"id": request.ID, "result": result})
}

type runtimeFixtureEvent struct {
	method string
	raw    json.RawMessage
}

func callFixture(t *testing.T, ctx context.Context, peer *rpc.Peer, method string, params, result any) {
	t.Helper()
	if err := peer.Call(ctx, method, params, result); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
}

func TestCompanionStreamsAndSteers(t *testing.T) {
	t.Parallel()
	const dialect = "codex"
	// An app-server without thread/revert rewinds by rolling back instead.
	for _, rewinds := range []string{"thread/revert", "thread/rollback"} {
		t.Run(rewinds, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			native, app := newAppFixture(t)
			catalogNative, catalogApp := newAppFixture(t)
			events := make(chan runtimeFixtureEvent, 128)
			unknown := make(chan UnhandledEvent, 12)
			launches := make(chan Launch, 4)
			profile := dialect + "-relay"
			invocation := "builtin eval -- '" + profile + ` "$@"'`
			r := NewRuntime(Config{
				Dialect: dialect, Clock: clockFixture{}, PersonaExecutable: filepath.Join(string(filepath.Separator), "fixture", "personad"),
				Profiles:     []Profile{{Name: profile, Model: "fixture", Shell: "bash", Command: invocation, Args: []string{"-c", "model_provider=fixture"}}},
				TicketIssuer: ticketFixture{}, OnUnhandledEvent: func(event UnhandledEvent) { unknown <- event },
				Spawner: spawnFixture(func(_ context.Context, spec Launch) (io.ReadWriteCloser, error) {
					if !slices.Contains(spec.Env, "PERSONA_SESSION_TOOL_TICKET=fixture-ticket") {
						return catalogNative, nil
					}
					launches <- spec
					return native, nil
				}),
			})
			runtimeSide, nodeSide := net.Pipe()
			defer runtimeSide.Close()
			defer nodeSide.Close()
			node := rpc.New("node", nodeSide)
			node.OnRequest = func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
				switch method {
				case "runtime.hello":
					events <- runtimeFixtureEvent{method, raw}
					return map[string]bool{"ok": true}, nil
				case "interaction.create":
					var p struct{ Interaction proto.Interaction }
					if json.Unmarshal(raw, &p) != nil || p.Interaction.Kind == "" {
						return nil, errors.New("invalid interaction")
					}
					events <- runtimeFixtureEvent{method, raw}
					if p.Interaction.Kind == proto.IxQuestion {
						return proto.Resolution{Answers: map[string]string{"Which option?": "One"}}, nil
					}
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return nil, errors.New("unexpected runtime request")
			}
			node.OnEvent = func(method string, raw json.RawMessage) { events <- runtimeFixtureEvent{method, raw} }
			go func() { _ = node.Serve(ctx, nodeSide) }()
			go func() { _ = r.Serve(ctx, runtimeSide) }()
			wait := func(method string, matches func(json.RawMessage) bool) json.RawMessage {
				t.Helper()
				for {
					select {
					case event := <-events:
						if event.method == method && (matches == nil || matches(event.raw)) {
							return event.raw
						}
					case <-ctx.Done():
						t.Fatalf("timed out waiting for %s", method)
						return nil
					}
				}
			}
			wait("runtime.hello", nil)
			go func() {
				catalogApp.answer(catalogApp.receive("initialize"), map[string]any{})
				catalogApp.receive("initialized")
				request := catalogApp.receive("model/list")
				catalogApp.write(map[string]any{"id": request.ID, "error": map[string]any{"code": -32600, "message": "Model discovery unavailable"}})
			}()
			var catalog proto.LauncherModels
			callFixture(t, ctx, node, "launchers.models", map[string]string{"launcher": profile}, &catalog)
			if len(catalog.Models) != 1 || catalog.Models[0].ID != "fixture" || !catalog.Models[0].Default {
				t.Fatalf("configured model missing after catalog failure: %+v", catalog)
			}
			steer := make(chan struct{})
			release := make(chan struct{})
			releaseEvents := make(chan struct{})
			unknownAnswered := make(chan struct{})
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				app.answer(app.receive("initialize"), map[string]any{})
				app.receive("initialized")
				app.write(map[string]string{"method": "account/updated"})
				app.event("account/rateLimits/updated", map[string]any{})
				app.event("mcpServer/startupStatus/updated", map[string]any{})
				start := app.receive("thread/start")
				if !strings.Contains(string(start.Params), `"model":"fixture"`) {
					t.Errorf("start omitted configured model: %s", start.Params)
				}
				app.event("thread/started", map[string]any{"thread": map[string]string{"id": "thread-main"}})
				app.answer(start, map[string]any{"thread": map[string]string{"id": "thread-main"}, "model": "fixture"})
				app.event("remoteControl/status/changed", map[string]any{"threadId": "unrelated"})
				app.event("thread/status/changed", map[string]any{"threadId": "child-before-registration", "status": "active"})
				app.event("warning", map[string]any{"threadId": "child-before-registration"})
				turn := app.receive("turn/start")
				var params struct {
					Input []map[string]any
				}
				_ = json.Unmarshal(turn.Params, &params)
				if len(params.Input) != 2 || params.Input[1]["type"] != "image" || params.Input[1]["url"] != "data:image/png;base64,YQ==" {
					t.Errorf("multimodal input = %s", turn.Params)
				}
				app.onThread("turn/started", map[string]any{"turn": map[string]string{"id": "turn-main"}})
				app.answer(turn, map[string]any{"turn": map[string]string{"id": "turn-main"}})
				app.onThread("item/completed", map[string]any{"turnId": "turn-main", "item": map[string]any{
					"id": "input", "type": "userMessage", "content": params.Input,
				}})
				app.onThread("item/agentMessage/delta", map[string]any{"itemId": "reply", "turnId": "turn-main", "delta": "par"})
				app.onThread("item/agentMessage/delta", map[string]any{"itemId": "reply", "turnId": "turn-main", "delta": "tial"})
				request := app.receive("turn/steer")
				if !strings.Contains(string(request.Params), `"expectedTurnId":"turn-main"`) {
					t.Errorf("steer params = %s", request.Params)
				}
				app.answer(request, map[string]string{"turnId": "turn-main"})
				close(steer)
				select {
				case <-release:
				case <-ctx.Done():
					return
				}
				app.write(map[string]any{"id": "question", "method": "item/tool/requestUserInput", "params": map[string]any{
					"threadId": "thread-main", "turnId": "turn-main", "itemId": "ask",
					"questions": []map[string]string{{"id": "option", "question": "Which option?"}},
				}})
				question := app.receive("")
				if !strings.Contains(string(question.Result), `"option":{"answers":["One"]}`) {
					t.Errorf("question response = %s", question.Result)
				}
				app.write(map[string]any{"id": 44, "method": "item/commandExecution/requestApproval", "params": map[string]any{
					"threadId": "thread-main", "turnId": "turn-main", "itemId": "command", "command": "fixture",
				}})
				select {
				case <-releaseEvents:
				case <-ctx.Done():
					return
				}
				app.onThread("serverRequest/resolved", map[string]any{"requestId": 44})
				app.onThread("item/started", map[string]any{"turnId": "turn-main", "item": map[string]any{
					"type": "commandExecution", "id": "command", "status": "inProgress", "processId": "worker", "command": "fixture", "background": true,
				}})
				app.onThread("item/commandExecution/outputDelta", map[string]any{"turnId": "turn-main", "itemId": "command", "delta": "live output"})
				app.onThread("item/completed", map[string]any{"turnId": "turn-main", "item": map[string]any{
					"type": "collabAgentToolCall", "id": "spawn", "tool": "spawn_agent", "receiverThreadIds": []string{"child"},
				}})
				app.event("thread/started", map[string]any{"thread": map[string]any{"id": "child", "source": map[string]any{
					"subAgent": map[string]any{"thread_spawn": map[string]string{"parent_thread_id": "thread-main"}},
				}}})
				app.onThread("item/completed", map[string]any{"turnId": "turn-main", "item": map[string]any{
					"type": "reasoning", "id": "reasoning", "content": []string{"Reasoning from the native item"},
				}})
				app.onThread("turn/completed", map[string]any{"turn": map[string]string{"id": "turn-main", "status": "completed"}})
				app.event("turn/completed", map[string]any{"threadId": "child", "turn": map[string]string{"id": "child-turn", "status": "completed"}})
				app.event("process/exited", map[string]any{"processHandle": "worker", "exitCode": 7})
				app.onThread("item/completed", map[string]any{"turnId": "turn-main", "item": map[string]string{"type": "agentMessage", "id": "reply", "text": "Finished"}})
				app.onThread("future/notification", map[string]any{})
				app.onThread("item/completed", map[string]any{"item": map[string]string{"type": "futureItem", "id": "future"}})
				_, _ = io.WriteString(app.stream, "{malformed\n")
				app.write(map[string]any{"id": 99, "method": "future/request", "params": map[string]any{"threadId": "thread-main"}})
				if response := app.receive(""); response.Error == nil {
					t.Error("unknown native server request had no error reply")
				}
				close(unknownAnswered)
				app.answer(app.receive("thread/compact/start"), map[string]any{})
				app.answer(app.receive("thread/archive"), map[string]any{})
				app.answer(app.receive("thread/unarchive"), map[string]any{})
				rewind, field := "thread/revert", `"beforeTurnId":"turn-main"`
				if rewinds == "thread/rollback" {
					missing := app.receive("thread/revert")
					app.write(map[string]any{"id": missing.ID, "error": map[string]any{"code": -32601, "message": "Method not found"}})
					rewind, field = "thread/rollback", `"numTurns":1`
				}
				request = app.receive(rewind)
				if !strings.Contains(string(request.Params), field) {
					t.Errorf("rewind params = %s", request.Params)
				}
				app.answer(request, map[string]any{"thread": map[string]any{"id": "thread-main", "turns": []any{}}})
			}()
			const allocatedID = "c7ad4dc4-e656-41ff-b443-9caddd36aa1c"
			var started struct{ Session proto.Session }
			callFixture(t, ctx, node, "session.start", map[string]string{"launcher": profile, "session_id": allocatedID, "permission_mode": proto.ModeDefault}, &started)
			if started.Session.SessionID != allocatedID {
				t.Fatalf("session ID = %q, want %q", started.Session.SessionID, allocatedID)
			}
			select {
			case spec := <-launches:
				command := strings.Join(spec.Args, " ")
				if spec.Program != "bash" || spec.Args[1] != invocation || !slices.Equal(spec.Args[len(spec.Args)-2:], []string{"app-server", "--stdio"}) ||
					!strings.Contains(command, prompts.RenderInteractiveA2A()) ||
					!strings.Contains(command, "model_provider=fixture") || !strings.Contains(command, "features.default_mode_request_user_input=true") ||
					!strings.Contains(command, `mcp_servers.persona.env_vars=["PERSONA_HOME","PERSONA_SESSION_TOOL_TICKET","PERSONA_SESSION_ID"]`) ||
					!slices.Contains(spec.Env, "PERSONA_SESSION_ID="+started.Session.SessionID) ||
					!slices.Contains(spec.Env, "PERSONA_SESSION_TOOL_TICKET=fixture-ticket") || strings.Contains(command, "fixture-ticket") {
					t.Fatalf("invalid %s launch: %#v", dialect, spec)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			id := started.Session.SessionID
			callFixture(t, ctx, node, "session.watch", map[string]string{"session_id": id}, nil)
			callFixture(t, ctx, node, "session.send", map[string]any{
				"session_id": id, "text": "start", "client_msg_id": "first", "images": []proto.Image{{Mime: "image/png", Data: "YQ=="}},
			}, nil)
			wait("session.delta", func(raw json.RawMessage) bool { return strings.Contains(string(raw), `"text":"partial"`) })
			select {
			case event := <-unknown:
				t.Fatalf("normal turn produced an unhandled event: %+v", event)
			default:
			}
			callFixture(t, ctx, node, "session.send", map[string]string{"session_id": id, "client_msg_id": "first", "text": "start"}, nil)
			callFixture(t, ctx, node, "session.send", map[string]string{"session_id": id, "text": "steer", "model": "next-model", "effort": "high"}, nil)
			var active proto.Session
			callFixture(t, ctx, node, "session.info", map[string]string{"session_id": id}, &active)
			if active.Model != "fixture" || active.PendingSwitch == nil || active.PendingSwitch.Model != "next-model" || active.PendingSwitch.Effort != "high" {
				t.Fatalf("steer changed the active model %q or lost its next turn settings: %+v", active.Model, active.PendingSwitch)
			}
			select {
			case <-steer:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			close(release)
			wait("interaction.create", func(raw json.RawMessage) bool { return strings.Contains(string(raw), `"tool_use_id":"command"`) })
			close(releaseEvents)
			wait("interaction.cancel", nil)
			wait("runtime.sessions", func(raw json.RawMessage) bool {
				return strings.Contains(string(raw), `"background_ended"`) && strings.Contains(string(raw), `"status":"completed"`)
			})
			for range 4 {
				select {
				case event := <-unknown:
					if event.SessionID != id {
						t.Fatalf("unhandled event was unattributed: %+v", event)
					}
				case <-ctx.Done():
					t.Fatal("missing unknown event callback")
				}
			}
			var page struct{ Items []proto.Item }
			callFixture(t, ctx, node, "session.items", map[string]string{"session_id": id}, &page)
			var notices, subagent, task, answer, image, reasoning int
			for _, item := range page.Items {
				if item.Facets == nil {
					continue
				}
				if f := item.Facets.Notice; f != nil && f.Code == proto.NoticeCodeUnknownEvent {
					notices++
				}
				if f := item.Facets.Subagent; f != nil && (f.Relation == "spawn" || f.Relation == "result") {
					subagent++
				}
				if f := item.Facets.Task; f != nil && (f.Status == "running" || f.Status == "failed" && f.ExitCode != nil && *f.ExitCode == 7) {
					task++
				}
				if item.Text == "Finished" && item.Kind == proto.KindText {
					answer++
				}
				if item.Kind == proto.KindImage && item.Image != nil && item.Image.Data == "YQ==" {
					image++
				}
				if item.Kind == proto.KindThinking && item.Text == "Reasoning from the native item" {
					reasoning++
				}
			}
			if notices != 4 || subagent < 2 || task < 2 || answer != 1 || image != 1 || reasoning != 1 {
				t.Fatalf("notices=%d subagent=%d task=%d answer=%d image=%d reasoning=%d", notices, subagent, task, answer, image, reasoning)
			}
			select {
			case <-unknownAnswered:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			for _, operation := range []string{"session.compact", "session.archive", "session.unarchive"} {
				callFixture(t, ctx, node, operation, map[string]string{"session_id": id}, nil)
			}
			callFixture(t, ctx, node, "session.rewind", map[string]any{
				"session_id": id, "prompt": "start", "occurrence": 1, "prompts_after": 0, "restore": "conversation",
			}, nil)
			callFixture(t, ctx, node, "session.items", map[string]string{"session_id": id}, &page)
			if len(page.Items) != 0 {
				t.Fatalf("rewound history has %d items", len(page.Items))
			}
			select {
			case <-finished:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}
