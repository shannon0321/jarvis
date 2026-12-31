package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type fakeClock struct{}

func TestWrappedLauncherCatalogSurvivesSlowInitializeAndPreservesResolvedModels(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		testWrappedCatalog(t)
	})
}

func testWrappedCatalog(t *testing.T) {
	f := connect(t)
	var catalog proto.LauncherModels
	done := make(chan error, 1)
	go func() {
		done <- f.peer.Call(f.ctx, "launchers.models", map[string]any{"launcher": "wrapped", "refresh": true}, &catalog)
	}()
	p := take(t, f.ctx, f.process)
	if p.spec.Binary != "launcher" || !slices.Equal(p.spec.Args[:2], []string{"--", "claude"}) ||
		!slices.Contains(p.spec.Env, "EXAMPLE_MODE=test") || !slices.Contains(p.spec.Args, "--no-session-persistence") {
		t.Fatalf("wrapper launch = %+v", p.spec)
	}
	var req struct {
		ID      string `json:"request_id"`
		Request struct{ Subtype string }
	}
	if err := json.Unmarshal(take(t, f.ctx, p.received), &req); err != nil || req.Request.Subtype != "initialize" {
		t.Fatalf("native catalog request = %+v, %v", req, err)
	}
	answer := fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"models":[
		{"value":"default","displayName":"Default (recommended)","resolvedModel":"claude-opus-5-5[1m]"},
		{"value":"opus","displayName":"Opus","resolvedModel":"claude-opus-5-5","supportedEffortLevels":["low","high"]},
		{"value":"claude-fable-5-2","displayName":"Fable 5.2","resolvedModel":"claude-fable-5-2"},
		{"value":"haiku","displayName":"Haiku"},
		{"value":"default","displayName":"Duplicate"},
		{"value":"","displayName":"Missing identifier"}
	]}}}`, req.ID)
	time.Sleep(28 * time.Second)
	p.emit(t, strings.ReplaceAll(answer, "\n", ""))
	if err := take(t, f.ctx, done); err != nil {
		t.Fatal(err)
	}
	if len(catalog.Models) != 4 {
		t.Fatalf("catalog = %+v", catalog.Models)
	}
	def, opus, fable, haiku := catalog.Models[0], catalog.Models[1], catalog.Models[2], catalog.Models[3]
	if !def.Default || def.ID != "default" || def.Resolved != "claude-opus-5-5[1m]" {
		t.Fatalf("default = %+v", def)
	}
	if opus.ID != "opus" || opus.Name != "Opus 5.5" || opus.Resolved != "claude-opus-5-5" ||
		opus.Series == nil || !slices.Equal(opus.Series.Version, []int{5, 5}) || !slices.Equal(opus.Efforts, []string{"low", "high"}) {
		t.Fatalf("opus = %+v", opus)
	}
	if fable.Name != "Fable 5.2" || fable.Series == nil || !slices.Equal(fable.Series.Version, []int{5, 2}) {
		t.Fatalf("fable = %+v", fable)
	}
	if haiku.Name != "Haiku" || haiku.Resolved != "" || haiku.Series != nil {
		t.Fatalf("unresolved haiku = %+v", haiku)
	}
}

func TestModelCatalogUsesTheConfiguredDefaultWhenTheCLIStalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan *childFake, 1)
		r := NewRuntime(Config{Spawner: spawnFake{started: started}, Launchers: func(string, string) []LauncherSpec {
			return []LauncherSpec{{Name: "configured", Model: "example-model"}}
		}})
		c := &connection{Runtime: r, ctx: t.Context()}
		value, err := c.models(t.Context(), params{Launcher: "configured"})
		if err != nil {
			t.Fatal(err)
		}
		models := value.(proto.LauncherModels).Models
		if len(models) != 1 || models[0].ID != "example-model" || !models[0].Default {
			t.Fatalf("default catalog: %+v", models)
		}
	})
}

func TestWrappedSessionStartsWhenNativeStdinOpensLate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan *childFake, 1)
		f := connect(t, func(cfg *Config) {
			cfg.Spawner = spawnFake{started: started, readDelay: 28 * time.Second}
		})
		var result struct{ Session proto.Session }
		f.call(t, "session.start", map[string]any{"cwd": "/fixture", "launcher": "wrapped", "prompt": "Check the build"}, &result)
		p := take(t, f.ctx, started)
		if input := take(t, f.ctx, p.received); !bytes.Contains(input, []byte("Check the build")) || result.Session.Launcher != "wrapped" {
			t.Fatalf("wrapped start: launcher=%q input=%s", result.Session.Launcher, input)
		}
	})
}

func TestRuntimeLogsACleanProcessExitDuringATurn(t *testing.T) {
	logged := make(chan string, 4)
	f := connect(t, func(cfg *Config) {
		cfg.Logf = func(format string, args ...any) { logged <- fmt.Sprintf(format, args...) }
	})
	const id = "9f0431b4-2d48-4c45-8a70-b74a418ca782"
	f.call(t, "session.start", map[string]any{"session_id": id, "cwd": "/fixture", "launcher": "wrapped", "prompt": "Check the build"}, nil)
	p := take(t, f.ctx, f.process)
	t.Cleanup(p.Stop)
	_, _ = io.WriteString(p.spec.Stderr, "permission denied for an earlier operation\n")
	_, _ = io.WriteString(p.spec.Stderr, "lease renewal failed for Bearer opaque-value\n")
	_, _ = io.WriteString(p.spec.Stderr, "authentication failed at https://example.com/private-path\n")
	_, _ = io.WriteString(p.spec.Stderr, "opaque-value\r\n")
	_ = p.stdout.Close()
	want := fmt.Sprintf(`claude: process exited: exit status 0 session_id=%q launcher="wrapped" stderr="lease renewal | authentication failure | [redacted]"`, id)
	if log := take(t, f.ctx, logged); log != want {
		t.Fatalf("process exit log = %q, want %q", log, want)
	}
}

func TestManagedSupervisorInitializesItsMCPBeforeInput(t *testing.T) {
	synctest.Test(t, testSlowSupervisorInitialize)
}

func testSlowSupervisorInitialize(t *testing.T) {
	started := make(chan *childFake, 1)
	f := connect(t, func(cfg *Config) {
		cfg.Spawner = spawnFake{started: started, readDelay: 28 * time.Second}
		cfg.TicketIssuer = func(string) (string, string, error) {
			return "fixture-ticket", "fixture-mcp.json", nil
		}
	})
	const id = "9f0431b4-2d48-4c45-8a70-b74a418ca782"
	f.call(t, "session.start", map[string]any{"session_id": id, "cwd": "/fixture"}, nil)
	p := take(t, f.ctx, started)
	if !slices.Contains(p.spec.Args, "--mcp-config") {
		t.Fatal("native startup did not mount the session MCP server")
	}
	done := make(chan error, 1)
	var result assistantwire.PrepareToolsResult
	go func() {
		done <- f.peer.Call(f.ctx, assistantwire.DeviceSessionPrepareTools,
			assistantwire.PrepareToolsRequest{SessionID: id, Role: assistantwire.ManagedRoleLeader}, &result)
	}()
	var req struct {
		ID      string `json:"request_id"`
		Request struct{ Subtype string }
	}
	if err := json.Unmarshal(take(t, f.ctx, p.received), &req); err != nil || req.Request.Subtype != "mcp_status" {
		t.Fatalf("native readiness request = %+v, %v", req, err)
	}
	p.emit(t, fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"mcpServers":[{"name":"persona","status":"connected"}]}}}`, req.ID))
	if err := take(t, f.ctx, done); err != nil || result.Reachable != "mcp" {
		t.Fatalf("native readiness = %+v, %v", result, err)
	}
}

func (fakeClock) Now() time.Time { return time.Unix(126, 0).UTC() }

type spawnFake struct {
	menu      string
	started   chan *childFake
	version   string
	readDelay time.Duration
	waitErr   error
	banner    string // what the launcher prints before its CLI's first frame
}
type childFake struct {
	spec     LaunchSpec
	input    *io.PipeWriter
	output   *io.PipeReader
	stdout   *io.PipeWriter
	received chan json.RawMessage
	asks     chan json.RawMessage // requests for the context summary, which come beside what a test sends
	waitErr  error
}

func (f spawnFake) Spawn(_ context.Context, spec LaunchSpec) (Process, error) {
	in, input := io.Pipe()
	output, out := io.Pipe()
	p := &childFake{spec: spec, input: input, output: output, stdout: out, received: make(chan json.RawMessage, 20),
		asks: make(chan json.RawMessage, 64), waitErr: f.waitErr}
	go func() {
		time.Sleep(f.readDelay)
		if f.banner != "" {
			_, _ = fmt.Fprintln(out, f.banner)
		}
		sc := bufio.NewScanner(in)
		for sc.Scan() {
			if bytes.Contains(sc.Bytes(), []byte(`"request_id":"`+handshake+`"`)) {
				_, _ = fmt.Fprintf(out, `{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"claude_code_version":%q%s}}}`+"\n", handshake, f.version, f.menu)
				continue
			}
			to := p.received
			if bytes.Contains(sc.Bytes(), []byte(`"get_context_usage"`)) {
				to = p.asks
			}
			to <- bytes.Clone(sc.Bytes())
		}
		_ = in.Close()
	}()
	f.started <- p
	return p, nil
}

func (p *childFake) Input() io.Writer  { return p.input }
func (p *childFake) Output() io.Reader { return p.output }
func (p *childFake) Wait() error       { return p.waitErr }
func (p *childFake) Stop()             { _ = p.input.Close(); _ = p.output.Close(); _ = p.stdout.Close() }

func (p *childFake) emit(t *testing.T, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if _, err := fmt.Fprintln(p.stdout, line); err != nil {
			t.Fatal(err)
		}
	}
}

type pushEvent struct {
	kind string
	raw  json.RawMessage
}

type fixture struct {
	ctx          context.Context
	peer         *rpc.Peer
	hello        chan json.RawMessage
	events       chan pushEvent
	unhandled    chan UnhandledEvent
	interactions chan proto.Interaction
	withdrawn    chan string
	answer       chan proto.Resolution
	process      chan *childFake
}

func connect(t *testing.T, configure ...func(*Config)) fixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	f := fixture{ctx: ctx, hello: make(chan json.RawMessage, 1), events: make(chan pushEvent, 256), unhandled: make(chan UnhandledEvent, 16),
		withdrawn: make(chan string, 4), process: make(chan *childFake, 8), interactions: make(chan proto.Interaction, 4), answer: make(chan proto.Resolution, 1)}
	server, host := net.Pipe()
	t.Cleanup(func() { _ = host.Close(); _ = server.Close() })
	f.peer = rpc.New("fixture", host)
	f.peer.OnRequest = func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
		switch method {
		case "runtime.hello":
			f.hello <- bytes.Clone(raw)
			return nil, nil
		case "interaction.create":
			var p struct {
				Interaction proto.Interaction `json:"interaction"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, err
			}
			f.interactions <- p.Interaction
			select {
			case answer := <-f.answer:
				return answer, nil
			case <-ctx.Done():
				f.withdrawn <- p.Interaction.ID
				return nil, ctx.Err()
			}
		default:
			return nil, fmt.Errorf("unexpected host call %s", method)
		}
	}
	f.peer.OnEvent = func(kind string, raw json.RawMessage) { f.events <- pushEvent{kind, bytes.Clone(raw)} }
	cfg := Config{Spawner: spawnFake{started: f.process}, Clock: fakeClock{}, ControlTimeout: time.Second,
		Launchers: func(string, string) []LauncherSpec {
			return []LauncherSpec{{Name: "wrapped", Binary: "launcher", Args: []string{"--", "claude"}, Env: []string{"EXAMPLE_MODE=test"}}}
		},
		TicketIssuer:     func(id string) (string, string, error) { return "fixture-ticket", "mcp/" + id + ".json", nil },
		OnUnhandledEvent: func(e UnhandledEvent) { f.unhandled <- e },
	}
	for _, c := range configure {
		c(&cfg)
	}
	r := NewRuntime(cfg)
	go func() { _ = f.peer.Serve(ctx, host) }()
	go func() { _ = r.Serve(ctx, server) }()
	return f
}

func take[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-ctx.Done():
		t.Fatalf("timed out waiting for fixture event: %v", ctx.Err())
	}
	var zero T
	return zero
}

func (f fixture) call(t *testing.T, method string, p any, result any) {
	t.Helper()
	if err := f.peer.Call(f.ctx, method, p, result); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
}

func (f fixture) next(t *testing.T, kind string, match func(json.RawMessage) bool) {
	t.Helper()
	for {
		e := take(t, f.ctx, f.events)
		if e.kind == kind && match(e.raw) {
			return
		}
	}
}

func has(parts ...string) func(json.RawMessage) bool {
	return func(raw json.RawMessage) bool {
		for _, p := range parts {
			if !strings.Contains(string(raw), p) {
				return false
			}
		}
		return true
	}
}

const sid = "a1234567-1234-4234-8234-123456789abc"

func (f fixture) start(t *testing.T, initial string, images []proto.Image) *childFake {
	t.Helper()
	var got struct{ Session proto.Session }
	f.call(t, "session.start", map[string]any{"session_id": sid, "cwd": t.TempDir(), "launcher": "wrapped",
		"prompt": initial, "images": images, "client_msg_id": "first", "readonly": true, "model": "sonnet", "effort": "high"}, &got)
	if got.Session.SessionID != sid || got.Session.PermissionMode != proto.ModePlan {
		t.Fatalf("start row: %+v", got.Session)
	}
	if c := got.Session.Capabilities; c == nil || c.Harness == nil || !c.Harness.PersonaMcp {
		t.Fatalf("a session started with its Persona MCP server does not say so: %+v", c)
	}
	return take(t, f.ctx, f.process)
}

func TestRuntimeStartsStreamsMultimodalTurnsAndAcknowledgesLiveControls(t *testing.T) {
	t.Parallel()
	f := connect(t)
	hello := take(t, f.ctx, f.hello)
	if !has(`"runtime":"claude"`, `"agent":"claude"`, `"name":"wrapped"`, `"fork":true`, `"readonly":true`, `"history":true`)(hello) {
		t.Fatalf("hello = %s", hello)
	}
	p := f.start(t, "Review this", []proto.Image{{Mime: "image/png", Data: "AA=="}, {Mime: "image/jpeg", Data: "AQ=="}})
	if p.spec.Binary != "launcher" || !slices.Equal(p.spec.Args[:2], []string{"--", "claude"}) || !slices.Contains(p.spec.Env, "EXAMPLE_MODE=test") ||
		!slices.Contains(p.spec.Env, "PERSONA_SESSION_TOOL_TICKET=fixture-ticket") {
		t.Fatalf("launcher wrapper was lost: %+v", p.spec)
	}
	argv := strings.Join(p.spec.Args, " ")
	for _, flag := range []string{"-p --input-format stream-json --output-format stream-json --include-partial-messages --verbose",
		"--session-id " + sid, "--permission-mode plan", "--model sonnet", "--effort high", "--mcp-config mcp/" + sid + ".json", prompts.RenderInteractiveA2A()} {
		if !strings.Contains(argv, flag) {
			t.Fatalf("argv %q lacks %q", argv, flag)
		}
	}
	user := take(t, f.ctx, p.received)
	if !has(`"type":"user"`, `"role":"user"`, `"text":"Review this"`, `"media_type":"image/png"`, `"media_type":"image/jpeg"`, `"data":"AQ=="`)(user) {
		t.Fatalf("first turn = %s", user)
	}
	f.call(t, "session.watch", map[string]any{"session_id": sid}, nil)
	p.emit(t, `{"type":"system","subtype":"init","model":"sonnet","claude_code_version":"fixture"}`,
		`{"type":"stream_event","event":{"type":"ping"}}`,
		`{"type":"stream_event","event":{"type":"message_start","message":{"model":"sonnet","usage":{"input_tokens":15,"cache_read_input_tokens":3}}}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Considering"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_stop","index":0}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Live reply"}}}`)
	f.next(t, "session.delta", has(`"phase":"thinking"`, `"text":"Considering"`))
	f.next(t, "session.delta", has(`"phase":"answer"`, `"text":"Live reply"`))
	for _, ctl := range []struct {
		method, subtype string
		params          map[string]any
	}{
		{"session.modes", "set_model", map[string]any{"model": "opus"}},
		{"session.modes", "set_permission_mode", map[string]any{"permission_mode": "acceptEdits"}},
	} {
		ctl.params["session_id"] = sid
		done := make(chan error, 1)
		go func() { done <- f.peer.Call(f.ctx, ctl.method, ctl.params, nil) }()
		request := take(t, f.ctx, p.received)
		var control struct {
			ID      string `json:"request_id"`
			Request struct{ Subtype string }
		}
		if err := json.Unmarshal(request, &control); err != nil || control.ID == "" || control.Request.Subtype != ctl.subtype {
			t.Fatalf("control = %s (%v)", request, err)
		}
		p.emit(t, fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q}}`, control.ID))
		if err := take(t, f.ctx, done); err != nil {
			t.Fatal(err)
		}
	}
	p.emit(t, `{"type":"stream_event","event":{"type":"content_block_stop","index":1}}`,
		`{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"end_turn"}}}`,
		`{"type":"stream_event","event":{"type":"message_stop"}}`,
		`{"type":"assistant","uuid":"a0000000-0000-4000-8000-000000000001","message":{"model":"opus","content":[{"type":"thinking","thinking":"Considering"},{"type":"text","text":"Live reply"}]}}`,
		`{"type":"result","subtype":"success","duration_ms":35,"modelUsage":{"opus":{"outputTokens":4,"contextWindow":16000}}}`)
	f.next(t, "runtime.sessions", has(`"status":"idle"`, `"context_window":16000`, `"permission_mode":"acceptEdits"`))
	var pg page
	f.call(t, "session.items", map[string]any{"session_id": sid, "lazy_images": true}, &pg)
	texts := 0
	for _, it := range pg.Items {
		if it.Text == "Live reply" {
			texts++
		}
	}
	if texts != 1 || len(pg.Items) < 7 || pg.Items[0].ClientMsgID != "first" || !pg.Items[1].Image.Lazy ||
		pg.Items[len(pg.Items)-1].TurnDuration.DurationMS != 35 || pg.Items[len(pg.Items)-1].Usage[0].Output != 4 {
		t.Fatalf("items = %+v", pg.Items)
	}
	fields := pg.Items[len(pg.Items)-1].Usage[0].ReportedFields
	if fields == nil || fields.Input || fields.Cached || !fields.Output {
		t.Fatalf("expected a partial Claude usage report, got %+v", fields)
	}
	select {
	case event := <-f.unhandled:
		t.Fatalf("recognized stream event was recorded as unhandled: %+v", event)
	default:
	}
}

func TestRuntimeProjectsStreamErrorsBeforeFinalResult(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "First", nil)
	_ = take(t, f.ctx, p.received)
	f.call(t, "session.watch", map[string]any{"session_id": sid}, nil)
	p.emit(t, `{"type":"stream_event","event":{"type":"error","error":{"type":"overloaded_error","message":"Retry requested"}}}`,
		`{"type":"result","subtype":"success","duration_ms":35}`)
	f.next(t, "runtime.sessions", has(`"status":"idle"`))
	var pg page
	f.call(t, "session.items", map[string]any{"session_id": sid}, &pg)
	if !slices.ContainsFunc(pg.Items, func(item proto.Item) bool {
		return item.Text == "Retry requested" && item.Facets != nil && item.Facets.Notice != nil &&
			item.Facets.Notice.Code == proto.NoticeCodeAPIError
	}) {
		t.Fatalf("stream error missing from items: %+v", pg.Items)
	}
}

func TestRuntimeIgnoresClaudeTelemetryAndClassifiesAnInterruptedResult(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "First", nil)
	_ = take(t, f.ctx, p.received)
	f.call(t, "session.watch", map[string]any{"session_id": sid}, nil)
	p.emit(t, `{"type":"api-request"}`, `{"type":"api-request-blob"}`, `{"type":"api-request-shape"}`,
		`{"type":"atis-latch"}`, `{"type":"data-flow-records"}`, `{"type":"session-owner"}`, `{"type":"tools-used"}`,
		`{"type":"system","subtype":"vcs_state_changed","kind":"commit","cwd":"/work","branch":"main"}`,
		`{"type":"system","subtype":"session_state","state":"running"}`,
		`{"type":"system","subtype":"session_state_changed","state":"idle","waiting_on_user":false}`,
		`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["[ede_diagnostic] result_type=user last_content_type=n/a stop_reason=tool_use"]}`)
	f.next(t, "session.items", has(`"code":"interrupted"`))
	var pg page
	f.call(t, "session.items", map[string]any{"session_id": sid}, &pg)
	var interrupted bool
	for _, item := range pg.Items {
		if item.Facets == nil || item.Facets.Notice == nil {
			continue
		}
		switch item.Facets.Notice.Code {
		case proto.NoticeCodeInterrupted:
			interrupted = true
		case proto.NoticeCodeAPIError, proto.NoticeCodeUnknownEvent:
			t.Fatalf("metadata or interruption surfaced as an error: %+v", item)
		}
	}
	if !interrupted {
		t.Fatal("no interruption notice was recorded")
	}
}

func TestRuntimeKeepsQueueSubagentsBackgroundExitsAndUnhandledFrames(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "First", nil)
	_ = take(t, f.ctx, p.received)
	var send map[string]bool
	f.call(t, "session.send", map[string]any{"session_id": sid, "client_msg_id": "waiting", "text": "Wait here"}, &send)
	queued := take(t, f.ctx, p.received)
	if !send["queued"] || !has(`"text":"Wait here"`)(queued) {
		t.Fatalf("queued send = %+v %s", send, queued)
	}
	f.call(t, "session.send", map[string]any{"session_id": sid, "client_msg_id": "waiting", "text": "Wait here"}, &send)
	done := make(chan error, 1)
	go func() {
		done <- f.peer.Call(f.ctx, "session.cancel_async_message", map[string]any{"session_id": sid, "client_msg_id": "waiting"}, nil)
	}()
	var cancel struct {
		ID      string `json:"request_id"`
		Request struct {
			Subtype string
			UUID    string `json:"message_uuid"`
		}
	}
	var in struct{ UUID string }
	raw := take(t, f.ctx, p.received)
	if json.Unmarshal(queued, &in) != nil || json.Unmarshal(raw, &cancel) != nil || cancel.Request.Subtype != "cancel_async_message" || cancel.Request.UUID != in.UUID {
		t.Fatalf("queue cancellation = %s", raw)
	}
	p.emit(t, fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"cancelled":true}}}`, cancel.ID))
	if err := take(t, f.ctx, done); err != nil {
		t.Fatal(err)
	}
	p.emit(t, `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Agent","id":"agent-call","input":{"description":"Check tests","subagent_type":"Explore","model":"sonnet"}},{"type":"tool_use","name":"Bash","id":"shell-call","input":{"command":"make check","run_in_background":true}}]}}`)
	f.next(t, "runtime.sessions", has(`"id":"agent-call"`, `"running":true`, `"id":"shell-call"`, `"kind":"shell"`))
	p.emit(t, `{"type":"system","subtype":"task_started","task_type":"local_agent","task_id":"agent-task","tool_use_id":"agent-call"}`,
		`{"type":"system","subtype":"task_started","task_type":"local_bash","task_id":"shell-task","tool_use_id":"shell-call","output_file":"shell.log"}`,
		`{"type":"assistant","parent_tool_use_id":"agent-call","message":{"content":[{"type":"text","text":"Child reply"}]}}`,
		`{"type":"user","tool_use_result":{"agentId":"agent-task","status":"async_launched"},"message":{"content":[{"type":"tool_result","tool_use_id":"agent-call","content":"Dispatched"}]}}`,
		`{"type":"system","subtype":"task_progress","task_id":"agent-task","summary":"Checking the fixtures"}`,
		`{"type":"system","subtype":"task_notification","task_id":"agent-task","status":"completed","summary":"Agent finished"}`,
		`{"type":"user","isSynthetic":true,"message":{"content":"<task-notification><task-id>shell-task</task-id><status>failed</status><output-file>shell.log</output-file><summary>Background command failed (exit code 7)</summary></task-notification>"}}`,
		`{"type":"brand_new"}`, `{"type":"system","subtype":"brand_new_system"}`,
		`{"type":"stream_event","event":{"type":"brand_new_stream"}}`,
		`{"type":"control_request","request_id":"req-future","request":{"subtype":"brand_new_control"}}`,
		`{invalid`,
		`{"type":"result","subtype":"success","result":"Done"}`)
	f.next(t, "runtime.sessions", has(`"status":"idle"`, `"status":"completed"`, `"exit_code":7`, `"output_file":"shell.log"`))
	for _, kind := range []string{"brand_new", "system.brand_new_system", "stream_event.brand_new_stream", "control_request.brand_new_control", "invalid_json"} {
		e := take(t, f.ctx, f.unhandled)
		if e.EventKind != kind || e.Harness != "claude" || e.SessionID != sid || e.TurnID == "" || e.Reason == "" ||
			e.RawExcerpt == "" || !e.At.Equal(fakeClock{}.Now()) {
			t.Fatalf("unhandled event = %+v", e)
		}
	}
	var parent, child page
	f.call(t, "session.items", map[string]any{"session_id": sid}, &parent)
	f.call(t, "session.items", map[string]any{"session_id": sid + "@agent-call"}, &child)
	infoNotices, warnNotices, exit, spawn, result := 0, 0, false, false, false
	for _, it := range parent.Items {
		if it.Facets.Notice != nil && it.Facets.Notice.Code == proto.NoticeCodeUnknownEvent {
			switch it.Facets.Notice.Severity {
			case proto.NoticeSeverityInfo:
				infoNotices++
			case proto.NoticeSeverityWarning:
				warnNotices++
			}
		}
		if task := it.Facets.Task; task != nil && task.Status == proto.TaskStatusFailed && task.ExitCode != nil && *task.ExitCode == 7 {
			exit = true
		}
		if sub := it.Facets.Subagent; sub != nil && sub.Relation == proto.SubagentRelationSpawn && sub.AgentType == "Explore" && sub.Status == "running" {
			spawn = true
		}
		if tool := it.Facets.Tool; tool != nil && it.Kind == proto.KindToolResult && tool.Status == proto.ToolStatusCompleted {
			result = true
		}
	}
	if infoNotices != 4 || warnNotices != 1 || !exit || !spawn || !result || len(child.Items) != 1 || child.Items[0].Text != "Child reply" {
		t.Fatalf("bad summaries: infoNotices=%d warnNotices=%d exit=%v spawn=%v tool-result=%v child=%+v", infoNotices, warnNotices, exit, spawn, result, child.Items)
	}
}

func TestRuntimeCreatesQuestionAndForwardsTheNativeAnswer(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Ask", nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t, `{"type":"control_request","request_id":"q1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","tool_use_id":"tool-q1","input":{"questions":[{"question":"Proceed?","options":[{"label":"Yes"},{"label":"No"}]}]}}}`)
	ix := take(t, f.ctx, f.interactions)
	if ix.Kind != proto.IxQuestion || ix.SessionID != sid || len(ix.Questions) != 1 {
		t.Fatalf("interaction = %+v", ix)
	}
	f.answer <- proto.Resolution{Answers: map[string]string{"Proceed?": "Yes"}}
	response := take(t, f.ctx, p.received)
	if !has(`"type":"control_response"`, `"request_id":"q1"`, `"behavior":"allow"`, `"answers":{"Proceed?":"Yes"}`)(response) {
		t.Fatalf("native answer = %s", response)
	}
}

// A permission prompt says what it asks and why: never blank, whatever the tool, and marked as Claude Code's own.
func TestPermissionPromptCarriesItsSummaryAndReason(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Clean up", nil)
	_ = take(t, f.ctx, p.received)
	for i, tc := range []struct{ request, summary, reason string }{
		{`"tool_name":"Bash","input":{"command":"rm -rf build"},"decision_reason":" This command deletes files "`, "rm -rf build", "This command deletes files"},
		{`"tool_name":"Write","input":{"file_path":"/code/app/.env","content":"x"}`, "/code/app/.env", ""},
		{`"tool_name":"Bash","input":{}`, "Bash", ""},
		{`"tool_name":"mcp__x__call","input":{"token":"fake-token","count":3}`, `{"count":3,"token":"***"}`, ""},
	} {
		id := fmt.Sprintf("ask-%d", i)
		p.emit(t, `{"type":"control_request","request_id":"`+id+`","request":{"subtype":"can_use_tool","tool_use_id":"tool-`+id+`",`+tc.request+`}}`)
		ix := take(t, f.ctx, f.interactions)
		if ix.Kind != proto.IxPermission || !ix.AgentPrompt || ix.AlwaysScope != proto.AlwaysNone || ix.Summary != tc.summary || ix.Reason != tc.reason || ix.ID != sid+"-"+id {
			t.Fatalf("prompt %d = %+v", i, ix)
		}
		yes := true
		f.answer <- proto.Resolution{Allow: &yes}
		if response := take(t, f.ctx, p.received); !has(`"request_id":"`+id+`"`, `"behavior":"allow"`)(response) {
			t.Fatalf("answer %d = %s", i, response)
		}
	}
}

func TestRuntimeForksAtANativeMessageAndResumesTheSameConversation(t *testing.T) {
	t.Parallel()
	state := filepath.Join(t.TempDir(), "claude.json")
	f := connect(t, withState(state))
	p := f.start(t, "First", nil)
	take(t, f.ctx, p.received)
	const boundary = "a0000000-0000-4000-8000-000000000001"
	p.emit(t, `{"type":"assistant","uuid":"`+boundary+`","message":{"content":[{"type":"text","text":"First reply"}]}}`,
		`{"type":"result","subtype":"success"}`)
	f.next(t, "runtime.sessions", has(`"status":"idle"`, `"last_text":"First reply"`))
	var pg page
	f.call(t, "session.items", map[string]any{"session_id": sid}, &pg)
	var reply string
	for _, it := range pg.Items {
		if it.Text == "First reply" {
			reply = it.ID
		}
	}
	if reply == "" {
		t.Fatal("missing first reply")
	}
	var fork struct {
		ID string `json:"session_id"`
	}
	f.call(t, "session.fork", map[string]any{"session_id": sid, "at_item_id": reply}, &fork)
	branch := take(t, f.ctx, f.process)
	argv := strings.Join(branch.spec.Args, " ")
	if !validUUID(fork.ID) || fork.ID == sid || !strings.Contains(argv, "--resume "+sid+" --fork-session --resume-session-at "+boundary+" --session-id "+fork.ID) {
		t.Fatalf("fork %q argv = %q", fork.ID, argv)
	}
	f.call(t, "session.close", map[string]any{"session_id": sid}, nil)
	f.call(t, "session.resume", map[string]any{"resume_session_id": sid, "prompt": "Next", "client_msg_id": "next"}, nil)
	resumed := take(t, f.ctx, f.process)
	if !strings.Contains(strings.Join(resumed.spec.Args, " "), "--resume "+sid) || slices.Contains(resumed.spec.Args, "--fork-session") {
		t.Fatalf("resume argv: %v", resumed.spec.Args)
	}
	if next := take(t, f.ctx, resumed.received); !has(`"text":"Next"`)(next) {
		t.Fatalf("resumed turn = %s", next)
	}
	resumed.emit(t, `{"type":"assistant","uuid":"a0000000-0000-4000-8000-000000000002","message":{"content":[{"type":"text","text":"Second reply"}]}}`,
		`{"type":"result","subtype":"success"}`)
	f.next(t, "runtime.sessions", func(raw json.RawMessage) bool {
		var rows struct{ Sessions []proto.Session }
		return json.Unmarshal(raw, &rows) == nil && slices.ContainsFunc(rows.Sessions, func(row proto.Session) bool {
			return row.SessionID == sid && row.Status == proto.StatusIdle && row.LastText == "Second reply"
		})
	})
	f.call(t, "session.rewind", map[string]any{"session_id": sid, "prompt": "Next", "restore": "conversation"}, nil)
	rewound := take(t, f.ctx, f.process)
	if !strings.Contains(strings.Join(rewound.spec.Args, " "), "--resume "+sid+" --fork-session --resume-session-at "+boundary) {
		t.Fatalf("rewind argv: %v", rewound.spec.Args)
	}
	f.call(t, "session.items", map[string]any{"session_id": sid}, &pg)
	if len(pg.Items) != 3 || pg.Items[1].Text != "First reply" {
		t.Fatalf("rewind items = %+v", pg.Items)
	}

	restarted := connect(t, withState(state))
	restarted.call(t, "session.items", map[string]any{"session_id": fork.ID}, &pg)
	if !slices.ContainsFunc(pg.Items, func(it proto.Item) bool { return it.Text == "First reply" }) ||
		slices.ContainsFunc(pg.Items, func(it proto.Item) bool { return it.Text == "Second reply" }) {
		t.Fatalf("fork history after restart: %+v", pg.Items)
	}
	restarted.call(t, "session.resume", map[string]any{"resume_session_id": fork.ID, "prompt": "Continue branch"}, nil)
	child := take(t, restarted.ctx, restarted.process)
	argv = strings.Join(child.spec.Args, " ")
	if !strings.Contains(argv, "--resume "+sid+" --fork-session --resume-session-at "+boundary+" --session-id "+fork.ID) {
		t.Fatalf("pending fork after restart: %q", argv)
	}
	take(t, restarted.ctx, child.received)
	child.emit(t, `{"type":"assistant","uuid":"a0000000-0000-4000-8000-000000000003","message":{"content":[{"type":"text","text":"Child reply"}]}}`,
		`{"type":"result","subtype":"success"}`)
	restarted.next(t, "runtime.sessions", has(`"status":"idle"`, `"last_text":"Child reply"`))
	resumedChild := connect(t, withState(state))
	resumedChild.call(t, "session.resume", map[string]any{"resume_session_id": fork.ID}, nil)
	continued := take(t, resumedChild.ctx, resumedChild.process)
	argv = strings.Join(continued.spec.Args, " ")
	if !strings.Contains(argv, "--resume "+fork.ID) || slices.Contains(continued.spec.Args, "--fork-session") {
		t.Fatalf("materialized child after restart: %q", argv)
	}
}

func TestRuntimeKeepsLongToolInputInItsToolAndDropsStartupAndTaskChatter(t *testing.T) {
	t.Parallel()
	f := connect(t, func(cfg *Config) {
		launcher := cfg.Spawner.(spawnFake)
		launcher.banner = "Launcher environment loaded for the configured profile"
		cfg.Spawner = launcher
	})
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Review the design", nil)
	_ = take(t, f.ctx, p.received)

	p.emit(t, `{"type":"system","subtype":"init","model":"sonnet"}`,
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1","model":"sonnet"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"design-call","name":"Bash","input":{}}}}`)
	command := "WT=/workspace; sed -n '/^### 3.6/,/^### 3.7/p;/^## UI change self-check/,$p' \"$WT/docs/design/DESIGN_SYSTEM.md\" # " + strings.Repeat("long-argument ", 7000)
	body, err := json.Marshal(map[string]string{"command": command})
	if err != nil {
		t.Fatal(err)
	}
	for start := 0; start < len(body); start += 4000 {
		end := min(start+4000, len(body))
		p.emit(t, fmt.Sprintf(`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":%q}}}`, body[start:end]))
	}
	p.emit(t, `{"type":"stream_event","event":{"type":"content_block_stop","index":0}}`,
		fmt.Sprintf(`{"type":"assistant","message":{"id":"m1","content":[{"type":"tool_use","id":"design-call","name":"Bash","input":%s}]}}`, body),
		`{"type":"system","subtype":"task_started","task_id":"background","task_type":"local_bash","description":"Run tests"}`)
	for range 20 {
		p.emit(t, `{"type":"system","subtype":"task_progress","task_id":"background","status":"running"}`,
			`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`)
	}
	p.emit(t, `{"type":"system","subtype":"task_updated","task_id":"background","patch":{"status":"completed"},"summary":"Tests completed"}`,
		`{"type":"result","subtype":"success"}`)
	f.next(t, "runtime.sessions", has(`"status":"idle"`, `"status":"completed"`))
	var pg page
	f.call(t, "session.items", map[string]any{"session_id": sid}, &pg)

	var calls, updates int
	for _, it := range pg.Items {
		if it.Kind == proto.KindToolUse {
			calls++
			var input map[string]string
			if json.Unmarshal(it.ToolInput, &input) != nil || input["command"] != command {
				t.Fatal("long JSONL tool input was not retained whole")
			}
		}
		if it.Kind == proto.KindText && strings.Contains(it.Text, "sed -n") {
			t.Fatal("command escaped into transcript prose")
		}
		if n := it.Facets.Notice; n != nil && n.Code == proto.NoticeCodeTaskUpdate {
			updates++
		}
	}
	if calls != 1 || updates != 2 {
		t.Fatalf("got %d calls and %d task updates", calls, updates)
	}
	select {
	case e := <-f.unhandled:
		t.Fatalf("unexpected protocol diagnostic: %s (%s)", e.EventKind, e.Reason)
	default:
	}
}

func TestStopBackgroundTaskOnlyTargetsTheWorkersActiveNativeHandle(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Start the checks", nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t, `{"type":"system","subtype":"init","claude_code_version":"2.1.330"}`,
		`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"native-task","task_type":"local_bash","command":"make check"}]}`)
	f.next(t, "runtime.sessions", has(`"id":"native-task"`, `"can_stop":true`))

	request := proto.BackgroundTaskStopParams{SessionID: sid, TaskID: "other-task"}
	if err := f.peer.Call(f.ctx, proto.MethodBackgroundTaskStop, request, nil); err == nil {
		t.Fatal("a task outside the worker's inventory was accepted")
	}

	request.TaskID = "native-task"
	done := make(chan error, 1)
	go func() { done <- f.peer.Call(f.ctx, proto.MethodBackgroundTaskStop, request, nil) }()
	raw := take(t, f.ctx, p.received)
	var command struct {
		ID      string `json:"request_id"`
		Request struct {
			Subtype string `json:"subtype"`
			TaskID  string `json:"task_id"`
		}
	}
	if err := json.Unmarshal(raw, &command); err != nil || command.Request.Subtype != "stop_task" || command.Request.TaskID != request.TaskID {
		t.Fatalf("native task stop = %s (%v)", raw, err)
	}
	p.emit(t, fmt.Sprintf(`{"type":"control_response","response":{"request_id":%q,"subtype":"success","response":{}}}`, command.ID),
		`{"type":"system","subtype":"task_notification","task_id":"native-task","task_type":"local_bash","status":"stopped"}`)
	if err := take(t, f.ctx, done); err != nil {
		t.Fatal(err)
	}
	f.next(t, "runtime.sessions", has(`"background_ended"`, `"id":"native-task"`))
}

func TestOverviewKeepsTheFinalAssistantRequestUsageSeparateFromTurnTotals(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Check usage", nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t, `{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1","model":"fixture","usage":{"input_tokens":10,"output_tokens":1}}}}`,
		`{"type":"assistant","message":{"id":"m1","model":"fixture","usage":{"input_tokens":20,"cache_creation_input_tokens":30,"cache_read_input_tokens":50,"output_tokens":60},"content":[{"type":"text","text":"Done"}]}}`,
		`{"type":"result","subtype":"success","modelUsage":{"fixture":{"inputTokens":5000,"outputTokens":6000,"contextWindow":200000}}}`)
	f.next(t, "runtime.sessions", has(`"status":"idle"`, `"context":{"used":100,"window":200000,"input_tokens":20,"output_tokens":60,"cache_read_tokens":50`))
}

func TestInterruptWithdrawsPendingPermission(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "First", nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t, `{"type":"control_request","request_id":"ask-1","request":{"subtype":"can_use_tool","tool_name":"Bash","tool_use_id":"tool-1","input":{}}}`)
	ix := take(t, f.ctx, f.interactions)
	if ix.ToolName != "Bash" {
		t.Fatalf("unexpected interaction: %+v", ix)
	}
	f.call(t, "session.interrupt", map[string]string{"session_id": sid}, nil)
	if id := take(t, f.ctx, f.withdrawn); id != ix.ID {
		t.Fatalf("withdrew %s, want %s", id, ix.ID)
	}
	var control struct {
		ID      string `json:"request_id"`
		Request struct{ Subtype string }
	}
	if raw := take(t, f.ctx, p.received); json.Unmarshal(raw, &control) != nil || control.Request.Subtype != "interrupt" {
		t.Fatalf("expected interrupt, got %s", raw)
	}
	p.emit(t, fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q}}`, control.ID),
		`{"type":"result","subtype":"error_during_execution","is_error":true,"result":"Interrupted by user"}`)
	f.call(t, "session.send", map[string]string{"session_id": sid, "text": "Follow-up"}, nil)
	if input := take(t, f.ctx, p.received); !has(`"text":"Follow-up"`)(input) {
		t.Fatalf("expected follow-up, got %s", input)
	}
}

func TestInterruptSettlesWhileAnotherOperationAndNativeControlAreBlocked(t *testing.T) {
	t.Parallel()
	state := filepath.Join(t.TempDir(), "claude.json")
	f := connect(t, func(cfg *Config) { cfg.State = state })
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "First", nil)
	_ = take(t, f.ctx, p.received)
	f.call(t, "session.watch", map[string]any{"session_id": sid}, nil)
	f.next(t, "runtime.sessions", has(`"status":"working"`))

	readControl := func(expected string) string {
		t.Helper()
		var ctl struct {
			ID      string `json:"request_id"`
			Request struct{ Subtype string }
		}
		raw := take(t, f.ctx, p.received)
		if json.Unmarshal(raw, &ctl) != nil || ctl.ID == "" || ctl.Request.Subtype != expected {
			t.Fatalf("expected %s control, got %s", expected, raw)
		}
		return ctl.ID
	}
	ack := func(id string) {
		p.emit(t, fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q}}`, id))
	}
	modes := make(chan error, 1)
	go func() {
		modes <- f.peer.Call(f.ctx, "session.modes", map[string]any{"session_id": sid, "model": "opus"}, nil)
	}()
	modeID := readControl("set_model")
	start := time.Now()
	stopCtx, cancel := context.WithTimeout(f.ctx, 200*time.Millisecond)
	defer cancel()
	var receipt struct{ Settled bool }
	if err := f.peer.Call(stopCtx, "session.interrupt", map[string]string{"session_id": sid}, &receipt); err != nil || !receipt.Settled {
		t.Fatalf("interrupt = %+v, %v", receipt, err)
	}
	f.next(t, "runtime.sessions", has(`"status":"idle"`, `"turn_interrupted":true`))
	if took := time.Since(start); took >= 300*time.Millisecond {
		t.Fatalf("idle published after %s", took)
	}
	stopID := readControl("interrupt")
	p.emit(t, `{"type":"stream_event","event":{"type":"message_start","message":{"id":"old"}}}`,
		`{"type":"assistant","uuid":"discard","message":{"content":[{"type":"text","text":"Discard old output"}]}}`)
	ack(modeID)
	if err := take(t, f.ctx, modes); err != nil {
		t.Fatal(err)
	}
	sent := make(chan error, 1)
	go func() {
		sent <- f.peer.Call(f.ctx, "session.send", map[string]string{"session_id": sid, "text": "Follow-up"}, nil)
	}()
	p.emit(t, `{"type":"result","subtype":"error_during_execution","is_error":true,"result":"Interrupted by user"}`)
	ack(stopID)
	next := take(t, f.ctx, p.received)
	if !has(`"text":"Follow-up"`)(next) {
		t.Fatalf("next input = %s", next)
	}
	if err := take(t, f.ctx, sent); err != nil {
		t.Fatal(err)
	}
	records, err := (&Runtime{cfg: Config{State: state}}).readState()
	if err != nil || len(records) != 1 || records[0].LastStatus != proto.StatusWorking || records[0].TurnInterrupted {
		t.Fatalf("persisted follow-up = %+v, %v", records, err)
	}
	f.next(t, "runtime.sessions", has(`"status":"working"`))
	p.emit(t, `{"type":"assistant","uuid":"new-answer","message":{"content":[{"type":"text","text":"New output"}]}}`,
		`{"type":"result","subtype":"success"}`)
	f.next(t, "runtime.sessions", has(`"status":"idle"`))
	var pg page
	f.call(t, "session.items", map[string]string{"session_id": sid}, &pg)
	for _, item := range pg.Items {
		if item.Text == "Discard old output" {
			t.Fatal("the old worker output reached the new turn")
		}
	}
}

func TestQueuedStreamJSONInputLetsTheFinalReplyFinish(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "First prompt", nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t, `{"type":"stream_event","event":{"type":"message_start","message":{"model":"sonnet"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"First reply, "}}}`)
	f.next(t, "session.delta", has(`"text":"First reply, "`))
	var reply map[string]bool
	f.call(t, "session.send", map[string]string{"session_id": sid, "text": "Follow-up prompt", "client_msg_id": "second"}, &reply)
	native := take(t, f.ctx, p.received)
	var sent struct{ UUID string }
	if json.Unmarshal(native, &sent) != nil || sent.UUID == "" ||
		!has(`"type":"user"`, `"text":"Follow-up prompt"`)(native) || !reply["queued"] {
		t.Fatalf("native queued frame = %s, reply %v", native, reply)
	}
	p.emit(t, `{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"with its final words."}}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"First reply, with its final words."}]}}`,
		`{"type":"result","subtype":"success"}`,
		fmt.Sprintf(`{"type":"command_lifecycle","command_uuid":%q,"state":"started"}`, sent.UUID),
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Full follow-up reply."}]}}`,
		`{"type":"result","subtype":"success"}`)
	f.next(t, "session.delta", has(`"text":"First reply, with its final words."`))
	f.next(t, proto.EventTurnEnded, has(`"turn":1`))
	f.next(t, proto.EventTurnEnded, func(raw json.RawMessage) bool { return !has(`"turn":1`)(raw) })
	var history page
	f.call(t, "session.items", map[string]string{"session_id": sid}, &history)
	var texts []string
	for _, item := range history.Items {
		if item.Kind == proto.KindText {
			if item.Queued {
				t.Fatalf("a consumed input is still queued: %+v", item)
			}
			texts = append(texts, item.Text)
		}
	}
	if got := strings.Join(texts, "|"); got != "First prompt|First reply, with its final words.|Follow-up prompt|Full follow-up reply." {
		t.Fatalf("transcript after follow-up = %q", got)
	}
}

func TestForegroundTimeoutKeepsNativeTaskAfterClaudeTurnEnds(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Run checks", nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t, `{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1","model":"fixture"}}}`)
	f.next(t, "runtime.sessions", has(`"turn_phase":"thinking"`))
	p.emit(t, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"first-call","name":"Bash","input":{"command":"make check"}},{"type":"tool_use","id":"second-call","name":"Bash","input":{"command":"make lint"}}]}}`)
	f.next(t, "runtime.sessions", has(`"turn_phase":"executing"`))
	p.emit(t, `{"type":"user","tool_use_result":{"backgroundTaskId":"native-receipt","timedOutAfterMs":1000},"message":{"content":[{"type":"tool_result","tool_use_id":"first-call","content":"Deferred"}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"second-call","content":"Command running in background with ID: text-receipt."}]}}`,
		`{"type":"result","subtype":"success"}`)
	f.next(t, "runtime.sessions", func(raw json.RawMessage) bool {
		return has(`"status":"idle"`, `"id":"native-receipt"`, `"id":"text-receipt"`)(raw) && !bytes.Contains(raw, []byte(`"turn_phase"`))
	})
	p.emit(t, `{"type":"system","subtype":"task_notification","task_id":"native-receipt","task_type":"local_bash","status":"completed"}`)
	f.next(t, "runtime.sessions", has(`"status":"idle"`, `"background_ended"`, `"id":"native-receipt"`))
	p.emit(t, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"stop-call","name":"TaskStop","input":{"task_id":"text-receipt"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"stop-call","content":"Stopped task"}]}}`)
	f.next(t, "runtime.sessions", func(raw json.RawMessage) bool {
		return has(`"background_ended"`, `"id":"text-receipt"`, `"status":"cancelled"`)(raw) && !bytes.Contains(raw, []byte(`"background":`))
	})
}

func TestRuntimeDistinguishesAndDeduplicatesRateLimitWarningsWhileKeepingRejections(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Run diagnostics", nil)
	_ = take(t, f.ctx, p.received)
	f.call(t, "session.watch", map[string]any{"session_id": sid}, nil)

	p.emit(t,
		`{"type":"system","subtype":"init","model":"sonnet"}`,
		`{"type":"rate_limit_event","uuid":"r-allow-1","rate_limit_info":{"status":"allowed"}}`,
		`{"type":"assistant","uuid":"a1","message":{"content":[{"type":"thinking","thinking":"First check"},{"type":"tool_use","id":"bash-1","name":"Bash","input":{"command":"pwd"}},{"type":"tool_use","id":"agent-call","name":"Agent","input":{"description":"Inspect","subagent_type":"Explore"}}]}}`,
		`{"type":"rate_limit_event","uuid":"r-warn-1","rate_limit_info":{"status":"allowed_warning"}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"bash-1","content":"/fixture"}]}}`,
		`{"type":"assistant","uuid":"a2","message":{"content":[{"type":"thinking","thinking":"Second check"},{"type":"tool_use","id":"bash-2","name":"Bash","input":{"command":"ls"}}]}}`,
		`{"type":"rate_limit_event","uuid":"r-warn-2","rate_limit_info":{"status":"allowed_warning"}}`,
		`{"type":"rate_limit_event","uuid":"r-warn-3","rate_limit_info":{"status":"allowed_warning"}}`,
		`{"type":"rate_limit_event","uuid":"r-child-warn-1","parent_tool_use_id":"agent-call","rate_limit_info":{"status":"allowed_warning"}}`,
		`{"type":"rate_limit_event","uuid":"r-child-warn-2","parent_tool_use_id":"agent-call","rate_limit_info":{"status":"allowed_warning"}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"bash-2","content":"README.md"},{"type":"tool_result","tool_use_id":"agent-call","content":"Checked"}]}}`,
		`{"type":"rate_limit_event","uuid":"r-allow-2","rate_limit_info":{"status":"allowed"}}`,
		`{"type":"assistant","uuid":"a3","message":{"content":[{"type":"text","text":"Recovered then warned again"}]}}`,
		`{"type":"rate_limit_event","uuid":"r-warn-after-recovery","rate_limit_info":{"status":"allowed_warning"}}`,
		`{"type":"rate_limit_event","uuid":"r-warn-after-recovery-dup","rate_limit_info":{"status":"allowed_warning"}}`,
		`{"type":"rate_limit_event","uuid":"r-reject-1","rate_limit_info":{"status":"rejected"}}`,
		`{"type":"rate_limit_event","uuid":"r-reject-2","rate_limit_info":{"status":"rejected"}}`,
		`{"type":"result","subtype":"success","result":"Done"}`,
	)
	f.next(t, "runtime.sessions", has(`"status":"idle"`))

	var parent, child page
	f.call(t, "session.items", map[string]any{"session_id": sid}, &parent)
	f.call(t, "session.items", map[string]any{"session_id": sid + "@agent-call"}, &child)

	collectNoticeCodes := func(items []proto.Item) ([]string, int) {
		var codes []string
		var silentMarks int
		for _, it := range items {
			if it.Facets != nil && it.Facets.Notice != nil {
				codes = append(codes, it.Facets.Notice.Code+":"+it.Facets.Notice.Args["status"])
			} else if it.Kind == proto.KindNotice && it.Facets != nil && it.Facets.Native != nil && it.Facets.Native.Type == "rate_limit_event" {
				if it.Text != "" {
					t.Fatalf("silent rate_limit_event mark carried text: %+v", it)
				}
				silentMarks++
			}
		}
		return codes, silentMarks
	}

	parentCodes, parentMarks := collectNoticeCodes(parent.Items)
	wantParent := []string{
		proto.NoticeCodeUsageLimitWarning + ":allowed_warning",
		proto.NoticeCodeUsageLimitWarning + ":allowed_warning",
		proto.NoticeCodeUsageLimit + ":rejected",
		proto.NoticeCodeUsageLimit + ":rejected",
	}
	if !slices.Equal(parentCodes, wantParent) {
		t.Fatalf("parent rate-limit notices = %v, want %v", parentCodes, wantParent)
	}
	if parentMarks != 5 {
		t.Fatalf("parent silent rate-limit marks = %d, want 5", parentMarks)
	}

	childCodes, childMarks := collectNoticeCodes(child.Items)
	wantChild := []string{proto.NoticeCodeUsageLimitWarning + ":allowed_warning"}
	if !slices.Equal(childCodes, wantChild) || childMarks != 1 {
		t.Fatalf("child rate-limit notices = %v (marks=%d), want %v (marks=1)", childCodes, childMarks, wantChild)
	}

	select {
	case event := <-f.unhandled:
		t.Fatalf("rate_limit_event recorded as unhandled: %+v", event)
	default:
	}
}

func TestInterruptCancelsNativeQueueBeforeStopping(t *testing.T) {
	t.Parallel()
	for _, accepted := range []bool{true, false} {
		t.Run(fmt.Sprint(accepted), func(t *testing.T) {
			t.Parallel()
			f := connect(t)
			_ = take(t, f.ctx, f.hello)
			p := f.start(t, "First", nil)
			_ = take(t, f.ctx, p.received)
			var ids []string
			for _, text := range []string{"Old A", "Old B"} {
				f.call(t, "session.send", map[string]any{"session_id": sid, "client_msg_id": text, "text": text}, nil)
				var msg struct{ UUID string }
				if json.Unmarshal(take(t, f.ctx, p.received), &msg) != nil || msg.UUID == "" {
					t.Fatal("missing native input")
				}
				ids = append(ids, msg.UUID)
			}
			var receipt struct {
				Settled   bool
				Cancelled int `json:"cancelled_queued"`
			}
			done := make(chan error, 1)
			go func() {
				done <- f.peer.Call(f.ctx, "session.interrupt", map[string]any{"session_id": sid, "cancel_queued": true}, &receipt)
			}()
			for _, id := range ids {
				var ctl struct {
					ID      string `json:"request_id"`
					Request struct {
						Subtype string
						UUID    string `json:"message_uuid"`
					}
				}
				raw := take(t, f.ctx, p.received)
				if json.Unmarshal(raw, &ctl) != nil || ctl.Request.Subtype != "cancel_async_message" || ctl.Request.UUID != id {
					t.Fatalf("expected cancel %s, got %s", id, raw)
				}
				p.emit(t, fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"cancelled":%t}}}`, ctl.ID, accepted))
			}
			err := take(t, f.ctx, done)
			if !accepted {
				if err == nil || receipt.Settled {
					t.Fatalf("unconfirmed cancellation: %+v %v", receipt, err)
				}
				return
			}
			if err != nil || !receipt.Settled || receipt.Cancelled != 2 {
				t.Fatalf("stop %+v %v", receipt, err)
			}
			raw := take(t, f.ctx, p.received)
			if !has(`"subtype":"interrupt"`)(raw) {
				t.Fatalf("unexpected command %s", raw)
			}
			f.next(t, "runtime.sessions", has(`"status":"idle"`))
		})
	}
}
