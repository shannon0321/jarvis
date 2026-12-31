package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"testing"
)

type recorder struct {
	mu        sync.Mutex
	notes     []string
	malformed []string
	serve     func(method string, params json.RawMessage) (any, error)
}

func (r *recorder) Notification(method string, params json.RawMessage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.notes = append(r.notes, method+" "+string(params))
}

func (r *recorder) Request(_ context.Context, method string, params json.RawMessage) (any, error) {
	return r.serve(method, params)
}

func (r *recorder) Malformed(line []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.malformed = append(r.malformed, string(line))
}

// agent is the far end of a connection: it reads what the client wrote and writes frames back.
type agent struct {
	in  *bufio.Reader
	out io.WriteCloser
}

func pair(t *testing.T, h Handler) (*Conn, agent) {
	t.Helper()
	clientRead, agentWrite := io.Pipe()
	agentRead, clientWrite := io.Pipe()
	c := Start(clientRead, clientWrite, clientWrite, h)
	t.Cleanup(func() {
		_ = agentWrite.Close()
		_ = c.Close()
	})
	return c, agent{in: bufio.NewReader(agentRead), out: agentWrite}
}

func (a agent) next(t *testing.T) frame {
	t.Helper()
	line, err := a.in.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read client frame: %v", err)
	}
	var f frame
	if err := json.Unmarshal(line, &f); err != nil {
		t.Fatalf("decode client frame %q: %v", line, err)
	}
	return f
}

func (a agent) send(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(a.out, line+"\n"); err != nil {
		t.Fatalf("write agent frame: %v", err)
	}
}

func TestCallsCorrelateResultsAndErrorsByID(t *testing.T) {
	c, a := pair(t, &recorder{})
	type outcome struct {
		result SessionState
		err    error
	}
	first, second := make(chan outcome, 1), make(chan outcome, 1)
	go func() {
		var s SessionState
		err := c.Call(context.Background(), MethodSessionNew, NewSessionRequest{Cwd: "/work"}, &s)
		first <- outcome{s, err}
	}()
	one := a.next(t)
	go func() {
		err := c.Call(context.Background(), MethodSessionPrompt, PromptRequest{SessionID: "s"}, nil)
		second <- outcome{err: err}
	}()
	two := a.next(t)
	if one.Method != MethodSessionNew || two.Method != MethodSessionPrompt || string(one.ID) == string(two.ID) {
		t.Fatalf("requests = %+v, %+v", one, two)
	}
	a.send(t, `{"jsonrpc":"2.0","id":`+string(two.ID)+`,"error":{"code":-32002,"message":"Session not found"}}`)
	a.send(t, `{"jsonrpc":"2.0","id":`+string(one.ID)+`,"result":{"sessionId":"abc"}}`)
	if got := <-first; got.err != nil || got.result.SessionID != "abc" {
		t.Fatalf("session/new = %+v", got)
	}
	if got := <-second; !IsCode(got.err, CodeNotFound) {
		t.Fatalf("session/prompt error = %v", got.err)
	}
}

func TestNotificationsKeepOrderAndAgentRequestsAreAnswered(t *testing.T) {
	h := &recorder{serve: func(method string, params json.RawMessage) (any, error) {
		if method == MethodRequestPermission {
			return Selected("allow"), nil
		}
		return nil, &Error{Code: CodeMethodNotFound, Message: "unsupported"}
	}}
	_, a := pair(t, h)
	a.send(t, `{"jsonrpc":"2.0","method":"session/update","params":{"n":1}}`)
	a.send(t, `{"jsonrpc":"2.0","method":"session/update","params":{"n":2}}`)
	a.send(t, `{"jsonrpc":"2.0","id":7,"method":"session/request_permission","params":{}}`)
	answer := a.next(t)
	if string(answer.ID) != "7" || answer.Error != nil || string(answer.Result) != `{"outcome":{"outcome":"selected","optionId":"allow"}}` {
		t.Fatalf("permission answer = %+v %s", answer, answer.Result)
	}
	a.send(t, `{"jsonrpc":"2.0","id":"x","method":"fs/read_text_file","params":{}}`)
	refused := a.next(t)
	if refused.Error == nil || refused.Error.Code != CodeMethodNotFound {
		t.Fatalf("unsupported request answer = %+v", refused)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.notes) != 2 || h.notes[0] != `session/update {"n":1}` || h.notes[1] != `session/update {"n":2}` {
		t.Fatalf("notifications = %q", h.notes)
	}
}

func TestObservedResultPrecedesTheNextNotification(t *testing.T) {
	h := &recorder{serve: func(string, json.RawMessage) (any, error) { return nil, nil }}
	c, a := pair(t, h)
	done := make(chan error, 1)
	go func() {
		done <- c.CallObserved(t.Context(), MethodSessionPrompt, PromptRequest{SessionID: "s"}, nil, func(result json.RawMessage, err error) error {
			h.Notification("prompt result", result)
			return err
		})
	}()
	req := a.next(t)
	a.send(t, `{"jsonrpc":"2.0","method":"session/update","params":{"n":1}}`)
	a.send(t, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{"stopReason":"end_turn"}}`)
	a.send(t, `{"jsonrpc":"2.0","method":"session/update","params":{"n":2}}`)
	a.send(t, `{"jsonrpc":"2.0","id":7,"method":"test/barrier","params":{}}`)
	a.next(t)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.notes) != 3 || h.notes[0] != `session/update {"n":1}` || h.notes[1] != `prompt result {"stopReason":"end_turn"}` || h.notes[2] != `session/update {"n":2}` {
		t.Fatalf("events = %q", h.notes)
	}
}

func TestBannerLinesAreReportedAndTheConnectionContinues(t *testing.T) {
	h := &recorder{}
	c, a := pair(t, h)
	done := make(chan error, 1)
	go func() {
		done <- c.Call(context.Background(), MethodInitialize, InitializeRequest{ProtocolVersion: ProtocolVersion}, nil)
	}()
	req := a.next(t)
	a.send(t, "Welcome to the login shell")
	a.send(t, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":{"protocolVersion":1}}`)
	if err := <-done; err != nil {
		t.Fatalf("initialize: %v", err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.malformed) != 1 || h.malformed[0] != "Welcome to the login shell" {
		t.Fatalf("malformed = %q", h.malformed)
	}
}

func TestTheAgentExitingFailsWaitingCalls(t *testing.T) {
	c, a := pair(t, &recorder{})
	done := make(chan error, 1)
	go func() { done <- c.Call(context.Background(), MethodSessionPrompt, PromptRequest{SessionID: "s"}, nil) }()
	a.next(t)
	_ = a.out.Close()
	if err := <-done; !errors.Is(err, ErrClosed) {
		t.Fatalf("call after exit = %v", err)
	}
	<-c.Done()
	if err := c.Call(context.Background(), MethodSessionCancel, nil, nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("call on closed connection = %v", err)
	}
}

func TestSessionPlanUpdateRoundTripsNativeEntryFields(t *testing.T) {
	t.Parallel()
	const raw = `{"sessionId":"s","update":{"sessionUpdate":"plan","entries":[{"content":"Review the change","priority":"high","status":"in_progress"}]}}`
	var notification SessionNotification
	if err := json.Unmarshal([]byte(raw), &notification); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(notification)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != raw {
		t.Fatalf("plan update = %s, want %s", encoded, raw)
	}
}

func TestConfigOptionValuesAcceptGroupedAndFlatLists(t *testing.T) {
	var flat, grouped ConfigOption
	if err := json.Unmarshal([]byte(`{"id":"model","name":"Model","currentValue":"a","options":[{"value":"a","name":"A"},{"value":"b","name":"B"}]}`), &flat); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"id":"model","name":"Model","currentValue":"b","options":[{"group":"g","name":"G","options":[{"value":"a","name":"A"},{"value":"b","name":"B"}]}]}`), &grouped); err != nil {
		t.Fatal(err)
	}
	for _, option := range []ConfigOption{flat, grouped} {
		values := option.Values()
		if len(values) != 2 || values[0].Value != "a" || values[1].Name != "B" {
			t.Fatalf("values of %s = %+v", option.Options, values)
		}
	}
	if flat.Current() != "a" || grouped.Current() != "b" {
		t.Fatalf("current = %q, %q", flat.Current(), grouped.Current())
	}
}

func TestFormSchemaKeepsTheAgentsFieldOrder(t *testing.T) {
	var req ElicitationRequest
	if err := json.Unmarshal([]byte(`{"sessionId":"s","message":"Pick","requestedSchema":{"type":"object","properties":{"zeta":{"type":"string","enum":["x","y"]},"alpha":{"type":"array","items":{"type":"string","anyOf":[{"const":"1","title":"One"}]}}}}}`), &req); err != nil {
		t.Fatal(err)
	}
	order := req.RequestedSchema.Order
	if len(order) != 2 || order[0] != "zeta" || order[1] != "alpha" {
		t.Fatalf("order = %q", order)
	}
	if choices := req.RequestedSchema.Properties["alpha"].Choices(); len(choices) != 1 || choices[0].Title != "One" {
		t.Fatalf("choices = %+v", choices)
	}
}
