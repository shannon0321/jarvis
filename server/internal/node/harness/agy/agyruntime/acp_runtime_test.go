package agyruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const (
	fixtureCascade      = "11111111-2222-4333-8444-555555555555"
	fixtureConversation = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	fixtureChild        = "99999999-8888-4777-8666-555555555555"
)

func runtimeCall(t *testing.T, r *Runtime, method, id string, fields map[string]any) (any, error) {
	t.Helper()
	if fields == nil {
		fields = make(map[string]any)
	}
	fields["session_id"] = id
	body, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return r.request(t.Context(), method, body)
}

type agentFrame struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *acp.Error      `json:"error,omitempty"`
}

// fakeAgent is an ACP server in memory whose frames the test answers.
type fakeAgent struct {
	profile ServerProfile
	frames  chan agentFrame
	out     *io.PipeWriter
	clientR *io.PipeReader
	clientW *io.PipeWriter
	done    chan struct{}
	stop    sync.Once
	writeMu sync.Mutex
	// hold, when set, keeps Stop from ending the server until it is closed: a server slow to exit.
	hold atomic.Pointer[chan struct{}]
}

func newFakeAgent(profile ServerProfile) *fakeAgent {
	clientR, out := io.Pipe()
	in, clientW := io.Pipe()
	a := &fakeAgent{profile: profile, frames: make(chan agentFrame, 64), out: out, clientR: clientR, clientW: clientW, done: make(chan struct{})}
	go func() {
		defer close(a.frames)
		dec := json.NewDecoder(in)
		for {
			var f agentFrame
			if dec.Decode(&f) != nil {
				return
			}
			a.frames <- f
		}
	}()
	return a
}

func (a *fakeAgent) Input() io.WriteCloser { return a.clientW }
func (a *fakeAgent) Output() io.ReadCloser { return a.clientR }
func (a *fakeAgent) Done() <-chan struct{} { return a.done }

func (a *fakeAgent) Stop() error {
	if hold := a.hold.Load(); hold != nil {
		<-*hold
	}
	a.stop.Do(func() {
		_ = a.clientW.Close()
		_ = a.out.Close()
		close(a.done)
	})
	return nil
}

func (a *fakeAgent) next(t *testing.T) agentFrame {
	t.Helper()
	f, ok := <-a.frames
	if !ok {
		t.Fatal("the client closed the agent's input")
	}
	return f
}

func (a *fakeAgent) expect(t *testing.T, method string) agentFrame {
	t.Helper()
	f := a.next(t)
	if f.Method != method {
		t.Fatalf("agent received %q %s %s, want %q", f.Method, f.Params, f.Result, method)
	}
	return f
}

func (a *fakeAgent) send(t *testing.T, frame map[string]any) {
	t.Helper()
	frame["jsonrpc"] = "2.0"
	line, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	if _, err := a.out.Write(append(line, '\n')); err != nil {
		t.Fatalf("agent write: %v", err)
	}
}

func (a *fakeAgent) reply(t *testing.T, id json.RawMessage, result any) {
	t.Helper()
	a.send(t, map[string]any{"id": id, "result": result})
}

func (a *fakeAgent) fail(t *testing.T, id json.RawMessage, code int, message string) {
	t.Helper()
	a.send(t, map[string]any{"id": id, "error": map[string]any{"code": code, "message": message}})
}

func (a *fakeAgent) update(t *testing.T, update map[string]any) {
	t.Helper()
	a.send(t, map[string]any{"method": "session/update", "params": map[string]any{"sessionId": fixtureConversation, "update": update}})
}

func (a *fakeAgent) chunk(t *testing.T, kind, text string) {
	t.Helper()
	a.update(t, map[string]any{"sessionUpdate": kind, "content": map[string]string{"type": "text", "text": text}})
}

func fixtureModels() map[string]any {
	return map[string]any{"currentModelId": "example-neon-high", "availableModels": []map[string]string{
		{"modelId": "example-neon-high", "name": "Example Neon (High)"},
		{"modelId": "example-neon-xhigh", "name": "Example Neon (XHigh)"},
		{"modelId": "example-neon-low", "name": "Example Neon (Low)"},
	}}
}

// open answers the handshake and the session/new or session/resume that follows.
func (a *fakeAgent) open(t *testing.T, method string) agentFrame {
	t.Helper()
	init := a.expect(t, acp.MethodInitialize)
	a.reply(t, init.ID, map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": true}})
	f := a.expect(t, method)
	a.reply(t, f.ID, map[string]any{"sessionId": fixtureConversation, "models": fixtureModels(),
		"modes": map[string]any{"currentModeId": "default", "availableModes": []map[string]string{{"id": "default"}, {"id": "plan"}}}})
	return f
}

type hostEvent struct {
	method string
	params json.RawMessage
}

// fakeHost is the node side of the runtime connection.
type fakeHost struct {
	mu      sync.Mutex
	events  []hostEvent
	tools   []proto.Tool
	cards   chan proto.Interaction
	answers chan proto.Resolution
}

func (h *fakeHost) serve(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	switch method {
	case "runtime.hello":
		h.record(method, raw)
		return map[string]any{}, nil
	case "runtime.session_mcp":
		return map[string]string{"token": "fixture"}, nil
	case "mcp.tools":
		h.mu.Lock()
		defer h.mu.Unlock()
		return map[string]any{"tools": h.tools}, nil
	case "interaction.create":
		var p struct {
			Interaction proto.Interaction `json:"interaction"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		h.cards <- p.Interaction
		select {
		case answer := <-h.answers:
			return answer, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, errors.New("unexpected request " + method)
}

func (h *fakeHost) record(method string, params json.RawMessage) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, hostEvent{method, append(json.RawMessage(nil), params...)})
}

func (h *fakeHost) of(method string) []json.RawMessage {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []json.RawMessage
	for _, e := range h.events {
		if e.method == method {
			out = append(out, e.params)
		}
	}
	return out
}

type fixture struct {
	r      *Runtime
	host   *fakeHost
	data   string
	cwd    string
	agents chan *fakeAgent
	cancel context.CancelFunc
}

// newTestRuntime is NewRuntime whose State writes end before the test's
// directories are removed.
func newTestRuntime(t *testing.T, cfg RuntimeConfig) *Runtime {
	t.Helper()
	r := NewRuntime(cfg)
	t.Cleanup(func() { _ = r.syncState() })
	return r
}

func newFixture(t *testing.T, edit func(*RuntimeConfig)) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{data: filepath.Join(root, "data"), cwd: filepath.Join(root, "work"), agents: make(chan *fakeAgent, 4),
		host: &fakeHost{cards: make(chan proto.Interaction, 4), answers: make(chan proto.Resolution, 4)}}
	for _, dir := range []string{f.data, f.cwd} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := RuntimeConfig{Instance: "fixture", State: filepath.Join(root, "sessions.json"), Home: root, Data: f.data, Logf: t.Logf,
		Start: func(_ context.Context, _, _, _, ticket string, profile ServerProfile) (Server, error) {
			if ticket != "fixture" {
				t.Errorf("server started with ticket %q", ticket)
			}
			agent := newFakeAgent(profile)
			f.agents <- agent
			return agent, nil
		}}
	if edit != nil {
		edit(&cfg)
	}
	f.r = newTestRuntime(t, cfg)
	controller, node := net.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	f.cancel = func() {
		cancel()
		_ = controller.Close()
		_ = node.Close()
	}
	t.Cleanup(f.cancel)
	peer := rpc.New("node", node)
	peer.OnRequest = f.host.serve
	peer.OnEvent = f.host.record
	go func() { _ = peer.Serve(ctx, node) }()
	go func() { _ = f.r.Serve(ctx, controller) }()
	synctest.Wait()
	return f
}

// close stops the controller and waits for its goroutines to finish writing.
func (f *fixture) close() {
	f.cancel()
	synctest.Wait()
}

func (f *fixture) agent(t *testing.T) *fakeAgent {
	t.Helper()
	select {
	case a := <-f.agents:
		return a
	case <-time.After(time.Minute):
		t.Fatal("no server was started")
		return nil
	}
}

type pending struct{ done chan error }

func (f *fixture) call(t *testing.T, method, id string, fields map[string]any) pending {
	p := pending{done: make(chan error, 1)}
	go func() {
		_, err := runtimeCall(t, f.r, method, id, fields)
		p.done <- err
	}()
	return p
}

func (p pending) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-p.done:
		return err
	case <-time.After(time.Minute):
		t.Fatal("the call did not return")
		return nil
	}
}

func (f *fixture) writeStep(t *testing.T, index int, kind string, content ...string) {
	t.Helper()
	path := transcriptPath(f.data, fixtureConversation, "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	line, _ := json.Marshal(map[string]any{"step_index": index, "type": kind, "status": "DONE", "created_at": time.Now().UTC().Format(time.RFC3339Nano), "content": strings.Join(content, "")})
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.Write(append(line, '\n')); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) session(id string) row {
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	return f.r.sessions[id]
}

// started opens a Persona session on a fresh server and returns its agent.
func (f *fixture) started(t *testing.T, fields map[string]any) (string, *fakeAgent) {
	t.Helper()
	id := "agy-" + fixtureCascade
	if fields == nil {
		fields = map[string]any{}
	}
	fields["cwd"] = f.cwd
	start := f.call(t, "session.start", id, fields)
	agent := f.agent(t)
	agent.open(t, acp.MethodSessionNew)
	if err := start.wait(t); err != nil {
		t.Fatal(err)
	}
	return id, agent
}

// prompted sends text and has the agent export its input as step index.
func (f *fixture) prompted(t *testing.T, agent *fakeAgent, id, text, client string, index int) agentFrame {
	t.Helper()
	send := f.call(t, "session.send", id, map[string]any{"text": text, "client_msg_id": client})
	prompt := agent.expect(t, acp.MethodSessionPrompt)
	f.writeStep(t, index, "USER_INPUT")
	if err := send.wait(t); err != nil {
		t.Fatal(err)
	}
	return prompt
}

func decode[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return v
}

func TestStrippedInputFrameWarnsAndCorrectsOnlyTheNextPrompt(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var data string
		var warnings []string
		f := newFixture(t, func(cfg *RuntimeConfig) {
			data = cfg.Data
			cfg.Logf = func(format string, args ...any) {
				if line := fmt.Sprintf(format, args...); strings.Contains(line, "stripped") {
					warnings = append(warnings, line)
				}
			}
			reader := agy.New(agy.Dependencies{Logf: cfg.Logf})
			cfg.History = func(id string) (*agy.Projection, error) {
				return reader.Read(agy.Ref{Root: data, Conversation: id})
			}
		})
		id, agent := f.started(t, nil)
		p := f.prompted(t, agent, id, "check", "", 0)
		f.writeStep(t, 1, "PLANNER_RESPONSE", "Ready.\nuser\n<USER_REQUEST>private result</USER_REQUEST>")
		agent.reply(t, p.ID, map[string]any{"stopReason": acp.StopEndTurn})
		synctest.Wait()
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateCommands, "availableCommands": []any{map[string]string{"name": "compact"}}})
		synctest.Wait()
		f.call(t, "session.send", id, map[string]any{"text": "/compact"})
		p = agent.expect(t, acp.MethodSessionPrompt)
		if text := decode[acp.PromptRequest](t, p.Params).Prompt[0].Text; text != "/compact" {
			t.Errorf("rewrote slash command: %q", text)
		}
		agent.reply(t, p.ID, map[string]any{"stopReason": acp.StopEndTurn})
		synctest.Wait()
		// A second prompt can be accepted before the first is exported.
		for i := 0; i < 2; i++ {
			f.call(t, "session.send", id, map[string]any{"text": "continue"})
			p = agent.expect(t, acp.MethodSessionPrompt)
			text := decode[acp.PromptRequest](t, p.Params).Prompt[0].Text
			if !strings.HasSuffix(text, "continue") || strings.Contains(text, "private result") || strings.Contains(text, "input frame") != (i == 0) {
				t.Errorf("prompt %d: %q", i, text)
			}
			agent.reply(t, p.ID, map[string]any{"stopReason": acp.StopEndTurn})
			synctest.Wait()
		}
		if len(warnings) != 1 || strings.Contains(warnings[0], "private result") {
			t.Fatalf("warnings: %v", warnings)
		}
	})
}

func TestAReplyStreamsAnchoredToTheExportedInputAndEndsTheTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, nil)
		if s := f.session(id); s.Conversation != fixtureConversation || !slices.Contains(s.Aliases(), "agy-"+fixtureConversation) {
			t.Fatalf("started row = %+v", s)
		}
		prompt := f.prompted(t, agent, id, "hello", "message-1", 0)
		if p := decode[acp.PromptRequest](t, prompt.Params); p.SessionID != fixtureConversation || len(p.Prompt) != 1 || p.Prompt[0].Text != "hello" {
			t.Fatalf("prompt = %s", prompt.Params)
		}
		agent.chunk(t, acp.UpdateThoughtChunk, "Considering")
		agent.chunk(t, acp.UpdateAgentChunk, "Hel")
		agent.chunk(t, acp.UpdateAgentChunk, "lo")
		agent.update(t, map[string]any{"sessionUpdate": "session_info_update", "title": "Greeting"})
		agent.update(t, map[string]any{"sessionUpdate": "usage_update", "used": 9000, "size": 1048576})
		synctest.Wait()
		if s := f.session(id); s.Status != proto.StatusWorking || !s.ActiveApplied || s.Title != "Greeting" || s.ContextTokens != 9000 || s.ContextWindow != 1048576 {
			t.Fatalf("working row = %+v", s)
		}
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 10, "inputTokens": 8, "outputTokens": 2}})
		synctest.Wait()
		started := f.host.of(proto.EventTurnStarted)
		if len(started) != 1 || decode[proto.TurnBoundary](t, started[0]) != (proto.TurnBoundary{SessionID: id, Turn: 1, InputSeq: 1, ClientMessageID: "message-1"}) {
			t.Fatalf("turn started = %s", started)
		}
		var texts []string
		var revs []uint32
		for _, raw := range f.host.of("session.delta") {
			delta := decode[proto.SessionTextDelta](t, raw)
			texts, revs = append(texts, delta.Text), append(revs, delta.Rev)
		}
		// The usage that ends the model step retires its words; the turn's end follows.
		if !slices.Equal(texts, []string{"Hel", "Hello", "", ""}) || !slices.IsSorted(revs) || revs[0] == 0 {
			t.Fatalf("live reply = %q, revisions %v", texts, revs)
		}
		if ended := f.host.of(proto.EventTurnEnded); len(ended) != 1 || decode[proto.TurnBoundary](t, ended[0]) != decode[proto.TurnBoundary](t, started[0]) {
			t.Fatalf("turn ended = %s", ended)
		}
		if s := f.session(id); s.Status != proto.StatusIdle || s.ActiveTurn != nil || s.TurnErrorCode != "" || s.ForkHistory != forkHasReply {
			t.Fatalf("finished row = %+v", s)
		}
		f.close()
	})
}

func TestTurnCompletionNotifiesQuotaRefreshForNormalAndQuotaFailureTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var launches []string
		f := newFixture(t, func(cfg *RuntimeConfig) {
			cfg.OnTurnCompleted = func(_ context.Context, launcher string) { launches = append(launches, launcher) }
		})
		id, agent := f.started(t, map[string]any{"launcher": "agy-custom"})
		prompt := f.prompted(t, agent, id, "hello", "message-1", 0)
		agent.chunk(t, acp.UpdateAgentChunk, "Hello")
		synctest.Wait()
		if len(launches) != 0 {
			t.Fatalf("notified before turn completed: %v", launches)
		}
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn"})
		synctest.Wait()
		if !slices.Equal(launches, []string{"agy-custom"}) {
			t.Fatalf("completed launches = %v, want [agy-custom]", launches)
		}

		// A cancelled turn should not trigger a quota refresh.
		cancelled := f.prompted(t, agent, id, "stop me", "message-2", 1)
		agent.reply(t, cancelled.ID, map[string]any{"stopReason": acp.StopCancelled})
		synctest.Wait()
		if len(launches) != 1 {
			t.Fatalf("cancelled turn triggered refresh: %v", launches)
		}

		// A quota exhaustion error should trigger a refresh so the sidebar reflects the hit limit.
		limited := f.prompted(t, agent, id, "again", "message-3", 2)
		agent.chunk(t, acp.UpdateAgentChunk, "\n⚠ RESOURCE_EXHAUSTED: 5-hour usage limit reached\n")
		agent.reply(t, limited.ID, map[string]any{"stopReason": "end_turn"})
		synctest.Wait()
		if !slices.Equal(launches, []string{"agy-custom", "agy-custom"}) {
			t.Fatalf("quota-limit launches = %v, want two refreshes", launches)
		}
		f.close()
	})
}

func TestAFailureTheCLIReportsAsReplyTextBecomesTheTurnError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, nil)
		prompt := f.prompted(t, agent, id, "hello", "", 0)
		agent.chunk(t, acp.UpdateAgentChunk, "\n⚠ agent executor error: generating and executing: transport error (PermissionDenied, HTTP 403): This service has been disabled in this account for violation of Terms of Service.\n")
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn"})
		synctest.Wait()
		s := f.session(id)
		if s.Status != proto.StatusIdle || s.TurnErrorCode == "" || !strings.Contains(s.TurnError, "403") {
			t.Fatalf("failed row = %+v", s)
		}
		for _, raw := range f.host.of("session.delta") {
			if strings.Contains(string(raw), "⚠") || strings.Contains(string(raw), "403") {
				t.Fatalf("the failure was shown as reply text: %s", raw)
			}
		}
		f.close()
	})
}

func TestReplyTextThatOnlyLooksLikeANoticeIsShown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, nil)
		prompt := f.prompted(t, agent, id, "hello", "", 0)
		agent.chunk(t, acp.UpdateAgentChunk, "⚠ Careful: the tests are slow.")
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		deltas := f.host.of("session.delta")
		if len(deltas) != 2 || decode[proto.SessionTextDelta](t, deltas[0]).Text != "⚠ Careful: the tests are slow." {
			t.Fatalf("deltas = %s", deltas)
		}
		if s := f.session(id); s.TurnErrorCode != "" {
			t.Fatalf("a reply was taken for a failure: %+v", s)
		}
		f.close()
	})
}

func TestAWaitingPromptLeavesTheRunningTurnAlone(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		active := f.prompted(t, agent, id, "first", "first", 0)
		send := f.call(t, "session.send", id, map[string]any{"text": "second", "client_msg_id": "second"})
		// No card of the session is open: the refusal is a moment the owner cannot see, tried again a few times.
		for range 1 + len(promptRetries) {
			prompt := agent.expect(t, acp.MethodSessionPrompt)
			agent.fail(t, prompt.ID, acp.CodeInternal, "Can't add this prompt to session "+fixtureConversation+": the running prompt is waiting for a permission or question answer; answer it or send session/cancel, then send this prompt again")
		}
		var failure *rpc.Error
		if err := send.wait(t); !errors.As(err, &failure) || failure.Code != proto.CodeInteractionPending || string(failure.Data) != `{"delivered":"none"}` {
			t.Fatalf("waiting prompt: %v, want interaction_pending with no delivery", err)
		}
		synctest.Wait()
		s := f.session(id)
		if s.ActiveTurn == nil || s.ActiveTurn.ClientMessage != "first" || len(s.PendingInputs) != 0 || len(agent.frames) != 0 {
			t.Fatal("the refusal displaced the active turn, left a pending input or sent a control frame")
		}
		agent.reply(t, active.ID, map[string]any{"stopReason": "end_turn"})
		synctest.Wait()
	})
}

func TestOnlyAnExplicitInteractionRefusalCanWait(t *testing.T) {
	t.Parallel()
	const reason = "running prompt is waiting for a permission or question answer"
	for _, tc := range []struct {
		err             error
		code, delivered string
	}{
		{&acp.Error{Code: acp.CodeInternal, Message: reason}, proto.CodeInteractionPending, "none"},
		{&acp.Error{Code: acp.CodeInternal, Message: "Can't add this prompt to session " + fixtureConversation + ": the " + reason + "; answer it or send session/cancel, then send this prompt again"}, proto.CodeInteractionPending, "none"},
		{&acp.Error{Code: acp.CodeInternal, Message: "Can't add this prompt to session " + fixtureConversation + ": the running prompt is being cancelled; wait for it to finish, then send this prompt again"}, assistantwire.CodeConversationBusy, "none"},
		{&acp.Error{Code: acp.CodeInternal, Message: "the running prompt is being cancelled"}, assistantwire.CodeConversationBusy, "none"},
		{&acp.Error{Code: acp.CodeInternal, Message: "Can't add this prompt to session " + fixtureConversation + ": the running prompt is being cancelled", Data: json.RawMessage(`{"delivered":"unknown"}`)}, assistantwire.CodeDeliveryUnknown, "unknown"},
		{&acp.Error{Code: acp.CodeInternal, Message: "Can't add this prompt to session " + fixtureConversation + ": other internal error"}, "failed_precondition", "none"},
		{&acp.Error{Code: acp.CodeInternal, Message: "Can't add this prompt to session " + fixtureConversation + ": the " + reason + " from another session"}, "failed_precondition", "none"},
		{&acp.Error{Code: acp.CodeNotFound, Message: "Can't add this prompt to session " + fixtureConversation + ": the running prompt is being cancelled"}, "not_found", "none"},
		{&acp.Error{Code: acp.CodeInternal, Message: "other internal error"}, "failed_precondition", "none"},
		{&acp.Error{Code: acp.CodeInternal, Message: reason + " from another session"}, "failed_precondition", "none"},
		{&acp.Error{Code: acp.CodeNotFound, Message: reason}, "not_found", "none"},
		{&acp.Error{Code: acp.CodeInternal, Message: reason, Data: json.RawMessage(`{"delivered":"unknown"}`)}, assistantwire.CodeDeliveryUnknown, "unknown"},
		{errors.New(reason), assistantwire.CodeDeliveryUnknown, "unknown"},
	} {
		var re *rpc.Error
		if err := nativeSendFailure(tc.err); !errors.As(err, &re) || re.Code != tc.code || string(re.Data) != `{"delivered":"`+tc.delivered+`"}` {
			t.Errorf("%v: got %v, want %s/%s", tc.err, err, tc.code, tc.delivered)
		}
	}
}

func TestARefusedPromptIsWithdrawnAndReportsNothingDelivered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, nil)
		send := f.call(t, "session.send", id, map[string]any{"text": "hello"})
		prompt := agent.expect(t, acp.MethodSessionPrompt)
		agent.fail(t, prompt.ID, acp.CodeNotFound, "Session not found")
		err := send.wait(t)
		var failure *rpc.Error
		if !errors.As(err, &failure) || failure.Code != "not_found" || string(failure.Data) != `{"delivered":"none"}` {
			t.Fatalf("send error = %v", err)
		}
		synctest.Wait()
		if s := f.session(id); s.Status != proto.StatusIdle || s.ActiveTurn != nil || len(f.host.of(proto.EventTurnStarted)) != 0 {
			t.Fatalf("refused row = %+v", s)
		}
		f.close()
	})
}

func TestInterruptCancelsTheConversationAndSettlesAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, nil)
		prompt := f.prompted(t, agent, id, "hello", "", 0)
		f.r.mu.Lock()
		row := f.r.sessions[id]
		row.PendingInputs = []*turnCursor{{ClientMessage: "waiting", DispatchID: "waiting-grant"}}
		f.r.sessions[id] = row
		f.r.mu.Unlock()
		raw, err := runtimeCall(t, f.r, "session.interrupt", id, map[string]any{"cancel_queued": true})
		if err != nil {
			t.Fatal(err)
		}
		wire, _ := json.Marshal(raw)
		var receipt struct {
			Cancelled int `json:"cancelled_queued"`
		}
		if json.Unmarshal(wire, &receipt) != nil || receipt.Cancelled != 1 || len(f.session(id).PendingInputs) != 0 {
			t.Fatalf("interrupted queue: %s", wire)
		}
		if s := f.session(id); s.Status != proto.StatusIdle || s.ActiveTurn != nil || s.InterruptedAt.IsZero() || !s.forList().TurnInterrupted {
			t.Fatalf("interrupted row = %+v", s)
		}
		cancel := agent.expect(t, acp.MethodSessionCancel)
		if decode[acp.SessionID](t, cancel.Params).SessionID != fixtureConversation {
			t.Fatalf("cancel = %s", cancel.Params)
		}
		agent.chunk(t, acp.UpdateAgentChunk, "Already in flight")
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "cancelled"})
		synctest.Wait()
		if outcomes := f.host.of(assistantwire.SegmentInputOutcome); len(outcomes) != 1 || !decode[assistantwire.InputOutcome](t, outcomes[0]).Cancelled {
			t.Fatalf("missing cancellation: %+v", outcomes)
		}
		if s := f.session(id); s.Status != proto.StatusIdle || s.TurnErrorCode != "" || s.Facets != nil && s.Facets.TurnPhase != "" {
			t.Fatalf("settled status=%q error=%q facets=%+v", s.Status, s.TurnErrorCode, s.Facets)
		}
		if log := proto.Session(f.session(id).sessionRow).TurnReceipts(); log == nil || log.Foreground != 1 || len(log.Pending) != 1 {
			t.Fatalf("native cancellation did not settle its foreground: %+v", log)
		}
		next := f.prompted(t, agent, id, "continue", "", 1)
		agent.reply(t, next.ID, map[string]any{"stopReason": "end_turn"})
		synctest.Wait()
		if _, err := runtimeCall(t, f.r, "session.interrupt", id, nil); err != nil {
			t.Fatal(err)
		}
		if s := f.session(id).forList(); s.Status != proto.StatusIdle || s.TurnInterrupted {
			t.Fatalf("interrupt after a natural turn end = %+v", s)
		}
		f.close()
	})
}

func TestCancelledSendWaitStillTracksTheNativePrompt(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan error, 1)
		go func() { result <- f.r.send(ctx, id, parameters{Text: "hello", MessageID: "input"}) }()
		frame := agent.expect(t, acp.MethodSessionPrompt)
		cancel()
		if err := <-result; err == nil {
			t.Fatal("cancelled wait succeeded")
		}
		if s := f.session(id); s.ActiveTurn == nil || s.Status != proto.StatusWorking {
			t.Error("withdrew a prompt the server still owns")
		}
		agent.chunk(t, acp.UpdateAgentChunk, "Done")
		agent.reply(t, frame.ID, map[string]any{"stopReason": "end_turn"})
		synctest.Wait()
		if s := f.session(id); s.Status != proto.StatusIdle || s.hasInput() || s.Facets.TurnPhase != "" {
			t.Errorf("late reply: status=%s phase=%q", s.Status, s.Facets.TurnPhase)
		}
	})
}

func TestSteeredInputFinishingFirstLeavesNoPendingTurn(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		first := f.prompted(t, agent, id, "start", "first", 0)
		agent.chunk(t, acp.UpdateAgentChunk, "Working")
		second := f.prompted(t, agent, id, "steer", "second", 1)
		third := f.prompted(t, agent, id, "continue", "third", 2)
		finish := func(frame agentFrame) {
			agent.reply(t, frame.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
			synctest.Wait()
		}
		finish(second)
		s := f.session(id)
		if s.ActiveTurn == nil || s.ActiveTurn.ClientMessage != "first" || !s.ActiveApplied || s.Facets.TurnPhase != proto.TurnPhaseResponding ||
			len(s.PendingInputs) != 1 || s.firstPending().ClientMessage != "third" {
			t.Errorf("out-of-order completion: active=%+v pending=%d phase=%q", s.ActiveTurn, len(s.PendingInputs), s.Facets.TurnPhase)
		}
		if log := proto.Session(s.sessionRow).TurnReceipts(); log == nil || len(log.Pending) != 1 || log.Pending[0].InputSeq != 2 || log.Foreground != 0 {
			t.Fatalf("out-of-order applied input lost its position: %+v", log)
		}
		finish(first)
		if s := f.session(id); s.ActiveTurn == nil || s.ActiveTurn.ClientMessage != "third" || !s.ActiveApplied || len(s.PendingInputs) != 0 {
			t.Errorf("next turn: active=%+v applied=%t pending=%d", s.ActiveTurn, s.ActiveApplied, len(s.PendingInputs))
		}
		agent.chunk(t, acp.UpdateAgentChunk, "Done")
		finish(third)
		for _, s := range []row{f.session(id), decodeInventoryRow(t, f.r, id)} {
			if s.Status != proto.StatusIdle || s.ActiveTurn != nil || len(s.PendingInputs) != 0 || s.Facets != nil && s.Facets.TurnPhase != "" {
				t.Errorf("finished: status=%s active=%+v pending=%d facets=%+v", s.Status, s.ActiveTurn, len(s.PendingInputs), s.Facets)
			}
		}
		if _, err := f.r.Release(id); err != nil {
			t.Errorf("release after the last reply: %v", err)
		}
	})
}

func decodeInventoryRow(t *testing.T, r *Runtime, id string) row {
	t.Helper()
	if err := r.syncState(); err != nil {
		t.Fatal(err)
	}
	rows, err := r.readInventory()
	if err != nil {
		t.Fatal(err)
	}
	return rows[id]
}

func TestGoldenHistoryRecordsWhichInputSteeredARunningPrompt(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		raw, err := os.ReadFile("testdata/mid_turn.jsonl")
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.SplitAfter(string(raw), "\n")
		path := transcriptPath(f.data, fixtureConversation, "transcript_full.jsonl")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, input := range []struct {
			client string
			end    int
		}{{"decision", 3}, {"report", 9}, {"owner", 10}} {
			send := f.call(t, "session.send", id, map[string]any{"text": input.client, "client_msg_id": input.client})
			agent.expect(t, acp.MethodSessionPrompt)
			if err := os.WriteFile(path, []byte(strings.Join(lines[:input.end], "")), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := send.wait(t); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		history, err := agy.New(agy.Dependencies{}).Read(agy.Ref{Root: f.data, Conversation: fixtureConversation})
		if err != nil {
			t.Fatal(err)
		}
		// Main replays the same item stream in SupervisionReportCard.test.tsx.
		var inputs []string
		var wire strings.Builder
		encoder := json.NewEncoder(&wire)
		for _, item := range agy.LightItems(history.Items()) {
			if item.Facets.Input != nil {
				inputs = append(inputs, item.ClientMsgID+"/"+item.Facets.Input.Via+"/"+item.Facets.TurnID)
				item.Injected = prompts.DisplayInjection(item)
				item.Source = prompts.ItemSource(item)
			}
			if err := encoder.Encode(item); err != nil {
				t.Fatal(err)
			}
		}
		if !slices.Equal(inputs, []string{"decision/typed/t0", "report/steer/t3", "owner/steer/t9"}) {
			t.Fatalf("input order, delivery and native turns = %v", inputs)
		}
		const golden = "testdata/mid_turn.golden.jsonl"
		if os.Getenv("UPDATE_GOLDEN") == "1" {
			if err := os.WriteFile(golden, []byte(wire.String()), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if want, err := os.ReadFile(golden); err != nil || wire.String() != string(want) {
			t.Fatalf("mid-turn transcript differs from %s (regenerate with UPDATE_GOLDEN=1): %v", golden, err)
		}
	})
}

func TestInputWhileWorkingSteersAndBecomesTheNextTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, nil)
		first := f.prompted(t, agent, id, "count", "message-1", 0)
		agent.chunk(t, acp.UpdateAgentChunk, "1 2 3")
		steer := f.call(t, "session.send", id, map[string]any{"text": "stop at 3", "client_msg_id": "message-2"})
		second := agent.expect(t, acp.MethodSessionPrompt)
		agent.reply(t, first.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		f.writeStep(t, 2, "USER_INPUT")
		if err := steer.wait(t); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		s := f.session(id)
		if s.Status != proto.StatusWorking || s.ActiveTurn == nil || s.ActiveTurn.ClientMessage != "message-2" || len(s.PendingInputs) != 0 {
			t.Fatalf("steered row = %+v", s)
		}
		agent.chunk(t, acp.UpdateAgentChunk, "Stopped.")
		agent.reply(t, second.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		var turns []uint32
		for _, raw := range f.host.of(proto.EventTurnStarted) {
			turns = append(turns, decode[proto.TurnBoundary](t, raw).Turn)
		}
		if !slices.Equal(turns, []uint32{1, 3}) || len(f.host.of(proto.EventTurnEnded)) != 2 {
			t.Fatalf("turns = %v, ended %d", turns, len(f.host.of(proto.EventTurnEnded)))
		}
		if s := f.session(id); s.Status != proto.StatusIdle || s.ActiveTurn != nil {
			t.Fatalf("finished row = %+v", s)
		}
		f.close()
	})
}

// Each input looks for its own step in the export, on a timer of its own. The newer one's fires first here, after
// both steps appeared at once.
func TestInputsExportedTogetherKeepTheirOwnMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		send := func(message string) agentFrame {
			f.call(t, "session.send", id, map[string]any{"text": message, "client_msg_id": message})
			return agent.expect(t, acp.MethodSessionPrompt)
		}
		first := send("first")
		time.Sleep(admissionWait + 50*time.Millisecond)
		second := send("second")
		time.Sleep(60 * time.Millisecond)
		f.writeStep(t, 0, "USER_INPUT")
		f.writeStep(t, 1, "USER_INPUT")
		time.Sleep(200 * time.Millisecond)
		for _, prompt := range []agentFrame{first, second} {
			agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
			synctest.Wait()
		}
		var started []string
		for _, raw := range f.host.of(proto.EventTurnStarted) {
			turn := decode[proto.TurnBoundary](t, raw)
			started = append(started, fmt.Sprintf("%d %s", turn.Turn, turn.ClientMessageID))
		}
		if !slices.Equal(started, []string{"1 first", "2 second"}) {
			t.Fatalf("turns = %q", started)
		}
	})
}

func permissionRequest(name, kind string, input map[string]any, locations ...string) map[string]any {
	call := map[string]any{"toolCallId": "call-" + name, "name": name, "kind": kind, "title": name, "rawInput": input}
	if len(locations) != 0 {
		var paths []map[string]string
		for _, path := range locations {
			paths = append(paths, map[string]string{"path": path})
		}
		call["locations"] = paths
	}
	return map[string]any{"sessionId": fixtureConversation, "toolCall": call, "options": []map[string]string{
		{"optionId": "allow", "name": "Allow", "kind": "allow_once"}, {"optionId": "deny", "name": "Deny", "kind": "reject_once"}}}
}

func (a *fakeAgent) permission(t *testing.T, id string, params map[string]any) {
	t.Helper()
	a.send(t, map[string]any{"id": id, "method": acp.MethodRequestPermission, "params": params})
}

func (a *fakeAgent) chosen(t *testing.T, id string) string {
	t.Helper()
	f := a.next(t)
	if string(f.ID) != `"`+id+`"` || f.Method != "" {
		t.Fatalf("agent received %s %s, want the answer to %s", f.Method, f.ID, id)
	}
	answer := decode[acp.RequestPermissionResponse](t, f.Result)
	return answer.Outcome.Outcome + ":" + answer.Outcome.OptionID
}

func TestAssistantRecognizesItsToolsAndCanLeavePlanMode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, map[string]any{"assistant": true, "permission_mode": proto.ModeDefault})
		s := f.session(id)
		if !agent.profile.Assistant || permissionPolicy(s, false, acp.ToolCallRef{Name: "mcp_persona_tool_info"}) != allowAction {
			t.Errorf("assistant tool required approval with profile %+v", agent.profile)
		}
		for _, mode := range []string{proto.ModePlan, proto.ModeBypass, proto.ModeDefault} {
			if _, err := runtimeCall(t, f.r, "session.modes", id, map[string]any{"permission_mode": mode}); err != nil {
				t.Fatal(err)
			}
			if got := f.session(id); got.PermissionMode != mode || got.Conversation != s.Conversation {
				t.Errorf("wanted %s on the same conversation, got %s on %s", mode, got.PermissionMode, got.Conversation)
			}
		}
	})
}

func TestApprovalsAskTheOwnerAndBypassAllowsTools(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, map[string]any{"permission_mode": proto.ModeDefault})
		f.prompted(t, agent, id, "build", "", 0)
		agent.permission(t, "p1", permissionRequest("run_command", "execute", map[string]any{"CommandLine": "make test"}))
		card := <-f.host.cards
		if card.Kind != proto.IxPermission || card.ToolName != "run_command" || string(card.ToolInput) != `{"command":"make test"}` || card.SessionID != id {
			t.Fatalf("card = %+v %s", card, card.ToolInput)
		}
		synctest.Wait()
		if s := f.session(id); s.Status != proto.StatusBlocked {
			t.Fatalf("waiting row = %+v", s)
		}
		allow := true
		f.host.answers <- proto.Resolution{Allow: &allow}
		if got := agent.chosen(t, "p1"); got != "selected:allow" {
			t.Fatalf("answer = %s", got)
		}
		synctest.Wait()
		if s := f.session(id); s.Status != proto.StatusWorking {
			t.Fatalf("resumed row = %+v", s)
		}
		if _, err := runtimeCall(t, f.r, "session.modes", id, map[string]any{"permission_mode": proto.ModeBypass}); err != nil {
			t.Fatal(err)
		}
		agent.permission(t, "p2", permissionRequest("edit_file", "edit", map[string]any{"Path": filepath.Join(f.cwd, "a.go")}))
		if got := agent.chosen(t, "p2"); got != "selected:allow" {
			t.Fatalf("bypass answer = %s", got)
		}
		if len(f.host.cards) != 0 {
			t.Fatal("bypass asked the owner")
		}
		f.close()
	})
}

func TestPlanModeRunsAReadOnlyServerThatRefusesChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, map[string]any{"readonly": true})
		if !agent.profile.ReadOnly || f.session(id).PermissionMode != proto.ModePlan {
			t.Fatalf("plan session started with %+v", agent.profile)
		}
		f.prompted(t, agent, id, "review", "", 0)
		agent.permission(t, "w", permissionRequest("write_file", "edit", map[string]any{"Path": filepath.Join(f.cwd, "a.go")}))
		if got := agent.chosen(t, "w"); got != "selected:deny" {
			t.Fatalf("write answer = %s", got)
		}
		agent.permission(t, "c", permissionRequest("run_command", "execute", map[string]any{"CommandLine": "ls"}))
		if got := agent.chosen(t, "c"); got != "selected:deny" {
			t.Fatalf("command answer = %s", got)
		}
		agent.permission(t, "r", permissionRequest("read_file", "read", map[string]any{"Path": filepath.Join(f.cwd, "a.go")}, filepath.Join(f.cwd, "a.go")))
		if got := agent.chosen(t, "r"); got != "selected:allow" {
			t.Fatalf("workspace read answer = %s", got)
		}
		agent.permission(t, "o", permissionRequest("read_file", "read", map[string]any{"Path": "/etc/hosts"}, "/etc/hosts"))
		if card := <-f.host.cards; card.ToolName != "permission" || card.Reason != "read_file" {
			t.Fatalf("outside read card = %+v", card)
		}
		f.host.answers <- proto.Resolution{Cancel: true}
		if got := agent.chosen(t, "o"); got != "selected:deny" {
			t.Fatalf("cancelled read answer = %s", got)
		}
		f.close()
	})
}

func TestEnteringPlanModeRestartsTheServerReadOnlyOnTheNextIdleTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, nil)
		if agent.profile.ReadOnly {
			t.Fatal("a default session started read-only")
		}
		if err := os.MkdirAll(filepath.Join(f.data, "conversations"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.data, "conversations", fixtureConversation+".db"), []byte("store"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := runtimeCall(t, f.r, "session.modes", id, map[string]any{"permission_mode": proto.ModePlan}); err != nil {
			t.Fatal(err)
		}
		send := f.call(t, "session.send", id, map[string]any{"text": "now plan"})
		next := f.agent(t)
		if !next.profile.ReadOnly {
			t.Fatal("plan mode kept the writable server")
		}
		<-agent.Done()
		resume := next.open(t, acp.MethodSessionResume)
		if decode[acp.SessionRequest](t, resume.Params).SessionID != fixtureConversation {
			t.Fatalf("resume = %s", resume.Params)
		}
		next.expect(t, acp.MethodSessionPrompt)
		f.writeStep(t, 0, "USER_INPUT")
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		f.close()
	})
}

func TestChangingTheWindowRestartsTheServerOnTheNextIdleTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, map[string]any{"is_main": true, "main_compact_window": 400_000})
		if agent.profile.Window != 400_000 {
			t.Fatalf("first server window = %d, want the main conversation's 400000", agent.profile.Window)
		}
		if err := os.MkdirAll(filepath.Join(f.data, "conversations"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.data, "conversations", fixtureConversation+".db"), []byte("store"), 0o600); err != nil {
			t.Fatal(err)
		}
		// A busy session keeps its running server whatever window its input carries.
		first := f.prompted(t, agent, id, "count", "message-1", 0)
		steer := f.call(t, "session.send", id, map[string]any{"text": "and more", "client_msg_id": "message-2", "is_main": true, "main_compact_window": 1_000_000})
		second := agent.expect(t, acp.MethodSessionPrompt)
		agent.reply(t, first.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		f.writeStep(t, 2, "USER_INPUT")
		if err := steer.wait(t); err != nil {
			t.Fatal(err)
		}
		agent.reply(t, second.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		select {
		case extra := <-f.agents:
			t.Fatalf("a busy session restarted its server with window %d", extra.profile.Window)
		default:
		}
		if s := f.session(id); s.Status != proto.StatusIdle || !s.Main || s.Window != 1_000_000 {
			t.Fatalf("row after the busy turn = status:%s main:%v window:%d", s.Status, s.Main, s.Window)
		}
		// The next idle turn runs on a server with the new window, above the old 800000 clamp, resuming the conversation.
		send := f.call(t, "session.send", id, map[string]any{"text": "next", "is_main": true, "main_compact_window": 1_000_000})
		next := f.agent(t)
		if next.profile.Window != 1_000_000 || next.profile.ReadOnly {
			t.Fatalf("restarted server profile = %+v, want window 1000000", next.profile)
		}
		<-agent.Done()
		resume := next.open(t, acp.MethodSessionResume)
		if decode[acp.SessionRequest](t, resume.Params).SessionID != fixtureConversation {
			t.Fatalf("resume = %s", resume.Params)
		}
		next.expect(t, acp.MethodSessionPrompt)
		f.writeStep(t, 4, "USER_INPUT")
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		f.close()
	})
}

func TestTheMainWindowIsBoundedOnlyByItsModelsRoom(t *testing.T) {
	t.Parallel()
	r := newTestRuntime(t, RuntimeConfig{Window: func(_, launcher, _ string) int {
		if launcher == "owner-1m" {
			return 1_000_000
		}
		return 0
	}})
	session := func(main bool, window uint32, size int32, launcher string) row {
		return row{nativeRow: nativeRow{Main: main, Window: window},
			sessionRow: sessionRow{SessionID: "agy-" + fixtureCascade, Model: "example-neon-high", Launcher: launcher, ContextWindow: size}}
	}
	for _, tc := range []struct {
		name string
		s    row
		want uint32
	}{
		{"a main window its model holds passes through", session(true, 1_000_000, 2_097_152, "agy"), 1_000_000},
		{"a main window above its model's room is bounded by it", session(true, 2_000_000, 1_048_576, "agy"), 1_048_576 - 65_536},
		{"a main window on a model of unknown size is kept", session(true, 1_000_000, 0, "agy"), 1_000_000},
		{"a main conversation without a window lets the runtime select it", session(true, 0, 2_097_152, "agy"), 0},
		{"another session without a window lets the runtime select it", session(false, 0, 2_097_152, "agy"), 0},
		{"another session's preset keeps its bound", session(false, 0, 2_097_152, "owner-1m"), 960_000},
		{"a main conversation following the owner's preset keeps its bound", session(true, 0, 2_097_152, "owner-1m"), 960_000},
	} {
		if got := r.profileFor(tc.s).Window; got != tc.want {
			t.Errorf("%s: window = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestQuestionFormsRoundTripChoicesAndWriteIns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, nil)
		f.prompted(t, agent, id, "ask me", "", 0)
		form := map[string]any{"sessionId": fixtureConversation, "toolCallId": "call-ask", "mode": "form", "message": "The agent has 2 questions.",
			"requestedSchema": json.RawMessage(`{"type":"object","properties":{
				"q1":{"type":"string","title":"Which color?","oneOf":[{"const":"1","title":"(Recommended) Red"},{"const":"2","title":"Blue"}]},
				"q1_other":{"type":"string","title":"Other","description":"Optional free-form answer to: Which color?"},
				"q2":{"type":"array","title":"Which sizes?","items":{"anyOf":[{"const":"1","title":"S"},{"const":"2","title":"M"},{"const":"3","title":"L, wide"}]}},
				"q2_other":{"type":"string","title":"Other"}}}`)}
		for _, tc := range []struct {
			answer proto.Resolution
			want   string
		}{
			{proto.Resolution{Answers: map[string]string{"Which color?": "Red", "Which sizes?": "S, L, wide"}}, `{"action":"accept","content":{"q1":"1","q2":["1","3"]}}`},
			{proto.Resolution{Answers: map[string]string{"Which color?": "Purple", "Which sizes?": "M"}}, `{"action":"accept","content":{"q1_other":"Purple","q2":["2"]}}`},
			{proto.Resolution{Dismiss: true, Message: "Ask me later"}, `{"action":"accept","content":{"q1_other":"Ask me later"}}`},
			{proto.Resolution{Cancel: true}, `{"action":"cancel"}`},
		} {
			agent.send(t, map[string]any{"id": "form", "method": acp.MethodElicitationCreate, "params": form})
			card := <-f.host.cards
			if card.Kind != proto.IxQuestion || len(card.Questions) != 2 || card.Questions[0].Recommend != "Red" || !card.Questions[1].MultiSelect ||
				card.Questions[1].Options[2].Label != "L, wide" {
				t.Fatalf("card = %+v", card)
			}
			f.host.answers <- tc.answer
			reply := agent.next(t)
			var got map[string]any
			if err := json.Unmarshal(reply.Result, &got); err != nil {
				t.Fatal(err)
			}
			want := map[string]any{}
			_ = json.Unmarshal([]byte(tc.want), &want)
			if a, b := mustJSON(got), mustJSON(want); a != b {
				t.Fatalf("answer = %s, want %s", a, b)
			}
		}
		f.close()
	})
}

func mustJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func TestAServerThatExitsMidTurnLeavesTheTurnUnobserved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, nil)
		f.prompted(t, agent, id, "hello", "", 0)
		_ = agent.Stop()
		synctest.Wait()
		s := f.session(id)
		if s.Status != proto.StatusIdle || s.TurnErrorCode != turnUnobserved {
			t.Fatalf("orphaned row = %+v", s)
		}
		f.close()
	})
}

func TestModelChoicesReachTheConversationBeforeItsPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		hello := decode[struct{ Caps map[string]any }](t, f.host.of("runtime.hello")[0])
		if hello.Caps["send_model_settings"] != true {
			t.Error("missing send_model_settings")
		}
		id, agent := f.started(t, nil)
		send := f.call(t, "session.send", id, map[string]any{"text": "think hard", "model": "example-neon-high", "effort": "xhigh"})
		set := agent.expect(t, acp.MethodSessionSetModel)
		if decode[acp.SetModelRequest](t, set.Params).ModelID != "example-neon-xhigh" {
			t.Fatalf("set model = %s", set.Params)
		}
		agent.reply(t, set.ID, map[string]any{})
		agent.expect(t, acp.MethodSessionPrompt)
		f.writeStep(t, 0, "USER_INPUT")
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		if s := f.session(id); s.Model != "example-neon-xhigh" || s.Effort != "xhigh" {
			t.Fatalf("model row = %+v", s)
		}
		f.close()
	})
}

func TestSessionsWithCollaborationToolsGetTheirRoutingRule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		f.host.tools = []proto.Tool{{Name: "a2a_create"}}
		start := f.call(t, "session.start", "agy-"+fixtureCascade, map[string]any{"cwd": f.cwd})
		agent := f.agent(t)
		created := agent.open(t, acp.MethodSessionNew)
		if err := start.wait(t); err != nil {
			t.Fatal(err)
		}
		var meta struct {
			Meta struct {
				Antigravity struct {
					SystemPrompt struct{ Append string }
				}
			} `json:"_meta"`
		}
		if err := json.Unmarshal(created.Params, &meta); err != nil || meta.Meta.Antigravity.SystemPrompt.Append != prompts.RenderInteractiveA2A() {
			t.Fatalf("session/new = %s", created.Params)
		}
		f.close()
	})
}

func TestBackgroundCommandsAndSubagentsAppearAsLiveWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, nil)
		prompt := f.prompted(t, agent, id, "serve and delegate", "", 0)
		agent.update(t, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-serve", "name": "run_command", "kind": "execute",
			"status": "in_progress", "rawInput": map[string]any{"CommandLine": "npm run dev", "toolSummary": "Dev server"}})
		agent.chunk(t, acp.UpdateAgentChunk, "The server runs in the background.")
		agent.update(t, map[string]any{"sessionUpdate": "tool_call", "toolCallId": fixtureChild + ":call-1", "name": "run_command", "kind": "execute", "status": "completed"})
		synctest.Wait()
		s := f.session(id)
		if len(s.Background) != 1 || s.Background[0].ID != "call-serve" || len(s.Subagents) != 1 || !s.Subagents[0].Running || s.ForkHistory != forkInvokedSubagents {
			t.Fatalf("working row = %+v / %+v", s.Background, s.Subagents)
		}
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		if s = f.session(id); len(s.Background) != 1 || len(s.Subagents) != 1 || s.Subagents[0].Running {
			t.Fatalf("after the prompt = %+v / %+v", s.Background, s.Subagents)
		}
		agent.update(t, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-serve", "status": "completed", "rawOutput": map[string]any{"exit_code": 0}})
		synctest.Wait()
		if s = f.session(id); len(s.Background) != 0 {
			t.Fatalf("finished command still running: %+v", s.Background)
		}
		f.close()
	})
}

func TestTurnsNoServerSurvivedSettleWhenTheControllerStarts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := filepath.Join(t.TempDir(), "sessions.json")
		working := row{nativeRow: nativeRow{Conversation: fixtureConversation, ActiveTurn: &turnCursor{Before: 3}},
			sessionRow: sessionRow{SessionID: "agy-" + fixtureCascade, Status: proto.StatusWorking, StartedByPersona: true, Agent: "agy"}}
		raw, err := json.Marshal(map[string]row{working.SessionID: working})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(state, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		f := newFixture(t, func(cfg *RuntimeConfig) { cfg.State = state })
		s := f.session(working.SessionID)
		if s.Status != proto.StatusIdle || s.ActiveTurn != nil || s.TurnErrorCode != turnUnobserved {
			t.Fatalf("restored row = %+v", s)
		}
		f.close()
	})
}

func TestForkCopiesTheConversationIntoItsOwnSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		history := []proto.Item{
			{ID: "input", Seq: 1, Role: "user", Kind: proto.KindText},
			{ID: "reply", Seq: 2, Role: "assistant", Kind: proto.KindText},
		}
		f := newFixture(t, func(cfg *RuntimeConfig) {
			cfg.History = func(string) (*agy.Projection, error) { return new(agy.Projection).WithItems(history), nil }
		})
		id, agent := f.started(t, nil)
		prompt := f.prompted(t, agent, id, "hello", "", 0)
		agent.chunk(t, acp.UpdateAgentChunk, "Hi")
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		fork := f.call(t, "session.fork", id, map[string]any{"at_item_id": "reply"})
		request := agent.expect(t, acp.MethodSessionFork)
		const forked = "12121212-3434-4565-8787-909090909090"
		agent.reply(t, request.ID, map[string]any{"sessionId": forked})
		closing := agent.expect(t, acp.MethodSessionClose)
		agent.reply(t, closing.ID, map[string]any{})
		if err := fork.wait(t); err != nil {
			t.Fatal(err)
		}
		if s := f.session("agy-" + forked); s.Conversation != forked || !s.StartedByPersona || s.Status != proto.StatusIdle {
			t.Fatalf("fork row = %+v", s)
		}
		history = append(history, proto.Item{ID: "later", Seq: 4, Role: "user", Kind: proto.KindText})
		if _, err := runtimeCall(t, f.r, "session.fork", id, map[string]any{"at_item_id": "reply"}); err == nil {
			t.Fatal("forked from a reply before the latest turn")
		}
		if _, err := runtimeCall(t, f.r, "session.rewind", id, map[string]any{"prompt": "hello", "occurrence": 1}); err == nil {
			t.Fatal("rewound a conversation the CLI cannot rewind")
		}
		f.close()
	})
}

func TestBackgroundWorkEndsWithTheServerThatRanIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, nil)
		prompt := f.prompted(t, agent, id, "serve", "", 0)
		agent.update(t, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-serve", "name": "run_command", "kind": "execute",
			"status": "in_progress", "rawInput": map[string]any{"CommandLine": "npm run dev"}})
		agent.update(t, map[string]any{"sessionUpdate": "tool_call", "toolCallId": fixtureChild + ":call-1", "name": "run_command", "kind": "execute", "status": "in_progress"})
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		if s := f.session(id); len(s.Background) != 1 {
			t.Fatalf("background before the exit = %+v", s.Background)
		}
		_ = agent.Stop()
		synctest.Wait()
		s := f.session(id)
		if len(s.Background) != 0 || s.BackgroundWorking || slices.ContainsFunc(s.Subagents, func(child proto.Subagent) bool { return child.Running }) {
			t.Fatalf("work outlived its server: %+v / %+v", s.Background, s.Subagents)
		}
		f.close()
	})
}

func TestAServerWithBackgroundWorkIsKeptAndPlanModeStillRefusesChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, map[string]any{"permission_mode": proto.ModeDefault})
		prompt := f.prompted(t, agent, id, "serve", "", 0)
		agent.update(t, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call-serve", "name": "run_command", "kind": "execute",
			"status": "in_progress", "rawInput": map[string]any{"CommandLine": "npm run dev"}})
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		if _, err := runtimeCall(t, f.r, "session.modes", id, map[string]any{"permission_mode": proto.ModePlan}); err != nil {
			t.Fatal(err)
		}
		send := f.call(t, "session.send", id, map[string]any{"text": "now review"})
		agent.expect(t, acp.MethodSessionPrompt)
		f.writeStep(t, 2, "USER_INPUT")
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		if len(f.agents) != 0 {
			t.Fatal("entering plan mode restarted a server that runs background work")
		}
		agent.permission(t, "w", permissionRequest("write_file", "edit", map[string]any{"Path": filepath.Join(f.cwd, "a.go")}))
		if got := agent.chosen(t, "w"); got != "selected:deny" {
			t.Fatalf("write answer in plan mode = %s", got)
		}
		f.close()
	})
}

func TestAPlanServerTellsTheModelItCanOnlyPlan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, readonly := range []bool{true, false} {
			f := newFixture(t, nil)
			start := f.call(t, "session.start", "agy-"+fixtureCascade, map[string]any{"cwd": f.cwd, "readonly": readonly})
			opened := f.agent(t).open(t, acp.MethodSessionNew)
			if err := start.wait(t); err != nil {
				t.Fatal(err)
			}
			if told := strings.Contains(string(opened.Params), prompts.RenderPlanMode()); told != readonly {
				t.Fatalf("read-only %v server opened with %s", readonly, opened.Params)
			}
			f.close()
		}
	})
}

func TestUpdatesAboutAForkStayOffTheUnhandledReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		history := []proto.Item{{ID: "input", Seq: 1, Role: "user", Kind: proto.KindText}, {ID: "reply", Seq: 2, Role: "assistant", Kind: proto.KindText}}
		var unhandled []UnhandledEvent
		var mu sync.Mutex
		f := newFixture(t, func(cfg *RuntimeConfig) {
			cfg.History = func(string) (*agy.Projection, error) { return new(agy.Projection).WithItems(history), nil }
			cfg.OnUnhandledEvent = func(e UnhandledEvent) {
				mu.Lock()
				unhandled = append(unhandled, e)
				mu.Unlock()
			}
		})
		id, agent := f.started(t, nil)
		prompt := f.prompted(t, agent, id, "hello", "", 0)
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		fork := f.call(t, "session.fork", id, map[string]any{"at_item_id": "reply"})
		request := agent.expect(t, acp.MethodSessionFork)
		const forked = "12121212-3434-4565-8787-909090909090"
		note := func(session string) {
			agent.send(t, map[string]any{"method": "session/update", "params": map[string]any{"sessionId": session,
				"update": map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{}}}})
		}
		note(forked)
		agent.reply(t, request.ID, map[string]any{"sessionId": forked})
		closing := agent.expect(t, acp.MethodSessionClose)
		note(forked)
		agent.reply(t, closing.ID, map[string]any{})
		if err := fork.wait(t); err != nil {
			t.Fatal(err)
		}
		note("34343434-5656-4787-8989-010101010101")
		synctest.Wait()
		mu.Lock()
		defer mu.Unlock()
		if len(unhandled) != 1 || unhandled[0].Reason != "other_session" {
			t.Fatalf("unhandled = %+v", unhandled)
		}
		f.close()
	})
}

func TestWorkspaceReadsMatchThroughLinks(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "data", "work")
	outside := filepath.Join(root, "secret")
	for _, dir := range []string{real, outside} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	linked := filepath.Join(root, "home")
	if err := os.Symlink(filepath.Join(root, "data"), linked); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(real, "escape")); err != nil {
		t.Fatal(err)
	}
	read := func(path string) acp.ToolCallRef {
		raw, _ := json.Marshal(map[string]string{"Path": path})
		return acp.ToolCallRef{Name: "read_file", Kind: "read", RawInput: raw}
	}
	cwd := filepath.Join(linked, "work")
	for path, inside := range map[string]bool{
		filepath.Join(real, "new.py"):                true, // the CLI's real path of a file not yet written
		filepath.Join(cwd, "pkg", "new.py"):          true,
		"pkg/new.py":                                 true,
		filepath.Join(real, "escape", "key"):         false, // a link out of the workspace
		filepath.Join(outside, "key"):                false,
		filepath.Join(real, "..", "work-other", "x"): false,
	} {
		if got := insideWorkspace(cwd, read(path)); got != inside {
			t.Errorf("insideWorkspace(%s) = %v, want %v", path, got, inside)
		}
	}
}

func TestANewSessionKeepsTheNativeWindowDefault(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, nil)
		if agent.profile.Window != 0 {
			t.Fatalf("first server window = %d before any size was known", agent.profile.Window)
		}
		prompt := f.prompted(t, agent, id, "hello", "", 0)
		agent.update(t, map[string]any{"sessionUpdate": "usage_update", "used": 9000, "size": 1048576})
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		const second = "21212121-4343-4565-8787-090909090909"
		start := f.call(t, "session.start", "agy-"+second, map[string]any{"cwd": f.cwd})
		next := f.agent(t)
		init := next.expect(t, acp.MethodInitialize)
		next.reply(t, init.ID, map[string]any{"protocolVersion": 1})
		opened := next.expect(t, acp.MethodSessionNew)
		next.reply(t, opened.ID, map[string]any{"sessionId": second, "models": fixtureModels()})
		if err := start.wait(t); err != nil {
			t.Fatal(err)
		}
		if next.profile.Window != 0 || next.profile.ContextPreset != "" || next.profile.CompactOverride != "" {
			t.Fatalf("second server overrides native defaults: %+v", next.profile)
		}
		f.close()
	})
}

func TestASessionSignsInWithCredentialsTheEnvironmentHolds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id := "agy-" + fixtureCascade
		start := f.call(t, "session.start", id, map[string]any{"cwd": f.cwd})
		agent := f.agent(t)
		init := agent.expect(t, acp.MethodInitialize)
		agent.reply(t, init.ID, map[string]any{"protocolVersion": 1, "authMethods": []map[string]string{
			{"id": "oauth-personal", "name": "Log in"}, {"id": "example-api-key", "name": "API key"}, {"id": "agent-platform", "name": "Agent Platform"}}})
		first := agent.expect(t, acp.MethodSessionNew)
		agent.fail(t, first.ID, acp.CodeAuthRequired, "Authentication required")
		var tried []string
		for _, answer := range []bool{false, true} {
			auth := agent.expect(t, acp.MethodAuthenticate)
			tried = append(tried, decode[acp.AuthenticateRequest](t, auth.Params).MethodID)
			if answer {
				agent.reply(t, auth.ID, map[string]any{})
			} else {
				agent.fail(t, auth.ID, acp.CodeAuthRequired, "no key")
			}
		}
		if !slices.Equal(tried, []string{"example-api-key", "agent-platform"}) {
			t.Fatalf("signed in with %v", tried)
		}
		again := agent.expect(t, acp.MethodSessionNew)
		agent.reply(t, again.ID, map[string]any{"sessionId": fixtureConversation, "models": fixtureModels()})
		if err := start.wait(t); err != nil {
			t.Fatal(err)
		}
		f.close()
	})
}

func TestPreparingToolsRestartsAServerOnlyWhenTheCatalogChanged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		f.host.tools = []proto.Tool{{Name: "example_tool"}}
		id, agent := f.started(t, nil)
		if err := os.MkdirAll(filepath.Join(f.data, "conversations"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.data, "conversations", fixtureConversation+".db"), []byte("store"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := f.r.prepareSupervisorTools(t.Context(), assistantwire.PrepareToolsRequest{SessionID: id}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(f.agents) != 0 {
			t.Fatal("an unchanged catalog restarted the server")
		}
		f.host.mu.Lock()
		f.host.tools = append(f.host.tools, proto.Tool{Name: "another_tool"})
		f.host.mu.Unlock()
		prepared := make(chan error, 1)
		go func() {
			_, err := f.r.prepareSupervisorTools(t.Context(), assistantwire.PrepareToolsRequest{SessionID: id})
			prepared <- err
		}()
		next := f.agent(t)
		<-agent.Done()
		next.open(t, acp.MethodSessionResume)
		if err := <-prepared; err != nil {
			t.Fatal(err)
		}
		f.close()
	})
}

func TestAReplyStillStreamingWhenANewerMessageArrivesStaysWithItsTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, nil)
		first := f.prompted(t, agent, id, "story", "message-1", 0)
		agent.chunk(t, acp.UpdateAgentChunk, "Once")
		steer := f.call(t, "session.send", id, map[string]any{"text": "stop", "client_msg_id": "message-2"})
		second := agent.expect(t, acp.MethodSessionPrompt)
		// agy answers the first prompt at once, without usage, and records the
		// newer input while the first reply is still streaming.
		agent.reply(t, first.ID, map[string]any{"stopReason": "end_turn"})
		f.writeStep(t, 2, "USER_INPUT")
		if err := steer.wait(t); err != nil {
			t.Fatal(err)
		}
		agent.chunk(t, acp.UpdateAgentChunk, " upon a time.")
		synctest.Wait()
		if ended := f.host.of(proto.EventTurnEnded); len(ended) != 0 {
			t.Fatalf("the released turn ended before its reply did: %s", ended)
		}
		agent.update(t, map[string]any{"sessionUpdate": "usage_update", "used": 100, "size": 1000})
		synctest.Wait()
		agent.chunk(t, acp.UpdateAgentChunk, "Stopped.")
		agent.reply(t, second.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		texts := map[uint32]string{}
		var order []string
		f.host.mu.Lock()
		for _, e := range f.host.events {
			switch e.method {
			case "session.delta":
				var d proto.SessionTextDelta
				_ = json.Unmarshal(e.params, &d)
				if d.Text != "" {
					texts[d.Turn] = d.Text
				}
			case proto.EventTurnStarted, proto.EventTurnEnded:
				var b proto.TurnBoundary
				_ = json.Unmarshal(e.params, &b)
				order = append(order, e.method+":"+strconv.Itoa(int(b.Turn)))
			}
		}
		f.host.mu.Unlock()
		if texts[1] != "Once upon a time." || texts[3] != "Stopped." {
			t.Fatalf("live replies by turn = %v", texts)
		}
		want := []string{proto.EventTurnStarted + ":1", proto.EventTurnEnded + ":1", proto.EventTurnStarted + ":3", proto.EventTurnEnded + ":3"}
		if !slices.Equal(order, want) {
			t.Fatalf("turn boundaries = %v, want %v", order, want)
		}
		if s := f.session(id); s.Status != proto.StatusIdle || s.ActiveTurn != nil {
			t.Fatalf("finished row = %+v", s)
		}
		f.close()
	})
}

func TestReleasedMultiStepReplyKeepsItsTurnWithAccumulatedUsage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		first := f.prompted(t, agent, id, "Inspect the build", "message-1", 0)
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateToolCall, "toolCallId": "check", "status": acp.ToolInProgress})
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateUsage, "used": 100, "size": 1000})
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateToolCallUpdate, "toolCallId": "check", "status": acp.ToolCompleted})
		f.writeStep(t, 1, "PLANNER_RESPONSE")
		f.writeStep(t, 2, "GENERIC")

		steer := f.call(t, "session.send", id, map[string]any{"text": "Inspect the release", "client_msg_id": "message-2"})
		second := agent.expect(t, acp.MethodSessionPrompt)
		// The release of the first RPC already includes the tool step's
		// usage. Its second generation has yet to send its first token.
		agent.reply(t, first.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 100}})
		synctest.Wait()
		agent.chunk(t, acp.UpdateAgentChunk, "The build ")
		agent.chunk(t, acp.UpdateAgentChunk, "passed.")
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateUsage, "used": 150, "size": 1000})
		f.writeStep(t, 3, "PLANNER_RESPONSE")
		agent.chunk(t, acp.UpdateThoughtChunk, "Checking the release")
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateToolCall, "toolCallId": "release", "status": acp.ToolInProgress})
		f.writeStep(t, 4, "USER_INPUT")
		if err := steer.wait(t); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond) // the runtime looks for the exported input every 100 ms
		synctest.Wait()

		var got []proto.SessionTextDelta
		for _, raw := range f.host.of("session.delta") {
			if delta := decode[proto.SessionTextDelta](t, raw); delta.Text != "" {
				got = append(got, delta)
			}
		}
		want := []proto.SessionTextDelta{
			{SessionID: id, Text: "The build ", LiveAnchor: proto.LiveAnchor{Turn: 1, InputSeq: 1, Rev: 1}},
			{SessionID: id, Text: "The build passed.", LiveAnchor: proto.LiveAnchor{Turn: 1, InputSeq: 1, Rev: 2}},
		}
		if !slices.Equal(got, want) {
			t.Errorf("text before the follow-up's first answer = %+v, want %+v", got, want)
		}
		if starts := f.host.of(proto.EventTurnStarted); len(starts) != 2 || decode[proto.TurnBoundary](t, starts[1]).Turn != 5 {
			t.Errorf("turn starts before the follow-up's first answer = %s", starts)
		}
		agent.chunk(t, acp.UpdateAgentChunk, "The release is ready.")
		agent.reply(t, second.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 60}})
		synctest.Wait()
		deltas := f.host.of("session.delta")
		if len(deltas) != 6 {
			t.Fatalf("want two old snapshots, the retirement of their segment at its usage, one new snapshot and two clears, got %s", deltas)
		}
		lastAnswer := decode[proto.SessionTextDelta](t, deltas[len(deltas)-2])
		if lastAnswer.Turn != 5 || lastAnswer.InputSeq != 5 || lastAnswer.Rev != 1 || lastAnswer.Text != "The release is ready." {
			t.Errorf("first follow-up answer = %+v", lastAnswer)
		}
	})
}

func TestTurnStartOnlyPublishesBufferedTextFromAnOpenSegment(t *testing.T) {
	for _, boundary := range []string{acp.UpdateThoughtChunk, acp.UpdateToolCallUpdate, acp.UpdateUsage, "open"} {
		t.Run(boundary, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, nil)
				defer f.close()
				id, agent := f.started(t, nil)
				send := f.call(t, "session.send", id, map[string]any{"text": "Inspect the build", "client_msg_id": "message-1"})
				prompt := agent.expect(t, acp.MethodSessionPrompt)
				agent.chunk(t, acp.UpdateAgentChunk, "Checking the build.")
				switch boundary {
				case acp.UpdateThoughtChunk:
					agent.chunk(t, boundary, "Reviewing the results.")
				case acp.UpdateToolCallUpdate:
					agent.update(t, map[string]any{"sessionUpdate": boundary, "toolCallId": "check", "status": acp.ToolCompleted})
				case acp.UpdateUsage:
					agent.update(t, map[string]any{"sessionUpdate": boundary, "used": 100, "size": 1000})
				}
				f.writeStep(t, 0, "USER_INPUT")
				if err := send.wait(t); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				deltas := f.host.of("session.delta")
				if boundary == "open" {
					if len(deltas) != 1 || decode[proto.SessionTextDelta](t, deltas[0]).Text != "Checking the build." {
						t.Errorf("open segment was not published: %s", deltas)
					}
				} else if len(deltas) != 0 {
					t.Errorf("closed segment was published at turn start: %s", deltas)
				}
				agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 100}})
				synctest.Wait()
			})
		})
	}
}

func TestMetadataDoesNotKeepACompletedWakeWorking(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		f.turned(t, agent, id)
		agent.chunk(t, acp.UpdateAgentChunk, "late update")
		synctest.Wait()
		if f.session(id).Status != proto.StatusWorking {
			t.Fatal("wake never started")
		}
		for i := range 4 {
			time.Sleep(time.Second)
			agent.update(t, map[string]any{"sessionUpdate": acp.UpdateUsage, "used": i + 1, "size": 1024})
			synctest.Wait()
		}
		if s := f.session(id); s.Status != proto.StatusIdle || s.ActiveTurn != nil {
			t.Fatalf("metadata kept wake active: %s", s.Status)
		}
	})
}

func TestLiveHistoryBoundsCompletedWorkWithoutLosingActiveCommands(t *testing.T) {
	w := (&Runtime{live: make(map[string]*liveWork)}).liveLocked("s")
	record := func(id, status string) {
		w.record(workEvent{task: &proto.TaskFacet{ID: id, Kind: proto.TaskKindShell, Status: status}})
	}
	record("active", proto.TaskStatusRunning)
	for i := range 4 * liveTail {
		id := strconv.Itoa(i)
		record(id, proto.TaskStatusRunning)
		record(id, proto.TaskStatusCompleted)
	}
	if len(w.items) > 2*liveTail || len(w.latest) > 2*liveTail || w.items[len(w.items)-1].Seq != 8*liveTail+1 {
		t.Fatalf("kept %d events, %d keys, position %d", len(w.items), len(w.latest), w.seq)
	}
	if active := w.reducer.Snapshot().Background; len(active) != 1 || active[0].ID != "active" {
		t.Fatalf("active after trim: %+v", active)
	}
	record("active", proto.TaskStatusCompleted)
	if len(w.reducer.Snapshot().Background) != 0 {
		t.Fatal("lost active command's completion")
	}
}

func TestPreparingToolsUpdatesSwappedConversationAndAliases(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		f.host.tools = []proto.Tool{{Name: "example_tool"}}
		id, agent := f.started(t, nil)
		f.host.mu.Lock()
		f.host.tools = append(f.host.tools, proto.Tool{Name: "another_tool"})
		f.host.mu.Unlock()
		const swapped = "bbbbbbbb-cccc-4ddd-8eee-ffffffffffff"
		prepared := make(chan error, 1)
		go func() {
			_, err := f.r.prepareSupervisorTools(t.Context(), assistantwire.PrepareToolsRequest{SessionID: id})
			prepared <- err
		}()
		next := f.agent(t)
		<-agent.Done()
		initReq := next.expect(t, acp.MethodInitialize)
		next.reply(t, initReq.ID, map[string]any{"protocolVersion": acp.ProtocolVersion})
		newReq := next.expect(t, acp.MethodSessionNew)
		next.reply(t, newReq.ID, map[string]any{"sessionId": swapped})
		if err := <-prepared; err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		s := f.session(id)
		if s.Conversation != swapped {
			t.Fatalf("prepared conversation = %q, want %q", s.Conversation, swapped)
		}
		if !slices.Equal(s.Aliases(), []string{"agy-" + swapped}) {
			t.Fatalf("prepared aliases = %v, want [agy-%s]", s.Aliases(), swapped)
		}
		f.close()
	})
}

func TestMidToolChainCLIFailureNoticeWithPriorUsageBecomesTurnError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, nil)
		prompt := f.prompted(t, agent, id, "inspect", "", 0)
		agent.update(t, map[string]any{
			"sessionUpdate": acp.UpdateToolCall,
			"toolCallId":    "tc-1",
			"title":         "Read file",
			"kind":          "read",
			"status":        "completed",
		})
		agent.chunk(t, acp.UpdateAgentChunk, "\n⚠ agent executor error: transport error (Unavailable, HTTP 503): stream disconnected\n")
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 120}})
		synctest.Wait()
		s := f.session(id)
		if s.Status != proto.StatusIdle || s.TurnErrorCode == "" || !strings.Contains(s.TurnError, "503") {
			t.Fatalf("mid-tool-chain error row = %+v, want TurnError with 503", s)
		}
		f.close()
	})
}

// A level is a variant of the model here. While the CLI has named no models there is none to switch to, so a message
// that asks for a level goes out as the session is, and the session does not show a level nobody applied.
func TestSendShowsNoEffortItCannotApply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id := "agy-" + fixtureCascade
		start := f.call(t, "session.start", id, map[string]any{"cwd": f.cwd})
		agent := f.agent(t)
		agent.reply(t, agent.expect(t, acp.MethodInitialize).ID, map[string]any{"protocolVersion": 1})
		agent.reply(t, agent.expect(t, acp.MethodSessionNew).ID, map[string]any{"sessionId": fixtureConversation})
		if err := start.wait(t); err != nil {
			t.Fatal(err)
		}
		f.call(t, "session.send", id, map[string]any{"text": "hello", "client_msg_id": "first", "effort": "xhigh"})
		agent.expect(t, acp.MethodSessionPrompt)
		synctest.Wait()
		if got := f.session(id).Effort; got != "" {
			t.Fatalf("the session shows effort %q", got)
		}
	})
}

func TestArchivedAgentAcceptsInputAfterNativeRestore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		if _, err := runtimeCall(t, f.r, "session.archive", id, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := runtimeCall(t, f.r, "session.send", id, map[string]any{"text": "follow-up"}); err == nil {
			t.Fatal("the archived session accepted input ahead of its restore")
		}
		if _, err := runtimeCall(t, f.r, "session.unarchive", id, nil); err != nil {
			t.Fatal(err)
		}
		prompt := f.prompted(t, agent, id, "follow-up", "message-restore", 0)
		request := decode[acp.PromptRequest](t, prompt.Params)
		if request.SessionID != fixtureConversation || len(request.Prompt) != 1 || request.Prompt[0].Text != "follow-up" {
			t.Fatalf("native prompt reached a different conversation or input: %s", prompt.Params)
		}
		agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn})
		synctest.Wait()
	})
}

func TestSegmentGrantWaitsForNativeStartAfterAdmissionDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		sent := f.call(t, "session.send", id, map[string]any{"text": "hello", "client_msg_id": "owner", "dispatch_id": "grant"})
		frame := agent.expect(t, acp.MethodSessionPrompt)
		var wire *rpc.Error
		if err := sent.wait(t); !errors.As(err, &wire) || wire.Code != assistantwire.CodeDeliveryUnknown || len(f.host.of(assistantwire.SegmentInputOutcome)) != 0 {
			t.Fatalf("unobserved grant: %v", err)
		}
		f.writeStep(t, 0, "USER_INPUT")
		agent.chunk(t, acp.UpdateAgentChunk, "Ready")
		agent.reply(t, frame.ID, map[string]any{"stopReason": "end_turn"})
		synctest.Wait()
		events := f.host.of(assistantwire.SegmentInputOutcome)
		if len(events) != 1 {
			t.Fatalf("native outcomes: %s", events)
		}
		outcome := decode[assistantwire.InputOutcome](t, events[0])
		if outcome.Cancelled || outcome.Dispatch != "grant" || outcome.Client != "owner" {
			t.Fatalf("unexpected outcome %+v", outcome)
		}
	})
}
