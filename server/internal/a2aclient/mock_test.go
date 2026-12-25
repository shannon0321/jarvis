package a2aclient

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
)

// mockAgent is an A2A v1.0 agent answering both bindings: JSON-RPC 2.0 at /rpc and HTTP+JSON under /rest (with an
// optional tenant segment). Prefixes change its behaviour: /redirect/… answers 302 to /target, /big/… answers more
// than MaxResponse (or one stream event over MaxEvent). Every request must carry A2A-Version: 1.0.
//
// SendMessage starts a task (TASK_STATE_WORKING, or TASK_STATE_INPUT_REQUIRED when the first part's text is "need
// input") or continues the task its message names (then TASK_STATE_COMPLETED). SendStreamingMessage streams a task,
// WORKING, two chunks of one artifact, COMPLETED, then one more event a client must not read; a message "fail
// stream" streams a JSON-RPC error instead. The extended card needs "Authorization: Bearer card-token".
type mockAgent struct {
	t   *testing.T
	srv *httptest.Server

	mu         sync.Mutex
	tasks      map[string]*a2awire.Task
	next       int
	hits       int
	targetHits int
	sends      []a2awire.SendMessageRequest
	history    []string // the historyLength each GetTask asked for ("" for none)
	last       seenRequest
}

// seenRequest is what the agent saw of the last request.
type seenRequest struct {
	header http.Header
	query  url.Values
	tenant string
}

// agentErr is an A2A error as the agent answers it in either binding.
type agentErr struct {
	code   int
	reason string
	status int
}

func errTaskNotFound() *agentErr {
	return &agentErr{a2awire.CodeTaskNotFound, "TASK_NOT_FOUND", http.StatusNotFound}
}

func errNotCancelable() *agentErr {
	return &agentErr{a2awire.CodeTaskNotCancelable, "TASK_NOT_CANCELABLE", http.StatusBadRequest}
}

func newMockAgent(t *testing.T) *mockAgent {
	t.Helper()
	m := &mockAgent{t: t, tasks: map[string]*a2awire.Task{}}
	m.srv = httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(m.srv.Close)
	return m
}

// client is a Client for the agent's interface in binding, under prefix ("" or "/redirect", "/big").
func (m *mockAgent) client(binding, prefix string) *Client {
	path := "/rpc"
	if binding == a2awire.ProtocolHTTPJSON {
		path = "/rest"
	}
	return &Client{
		HTTP: m.srv.Client(),
		Interface: a2awire.AgentInterface{URL: m.srv.URL + prefix + path, ProtocolBinding: binding,
			ProtocolVersion: a2awire.Version},
	}
}

func (m *mockAgent) counts() (hits, targetHits int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hits, m.targetHits
}

// seenSends is every send the agent received, oldest first.
func (m *mockAgent) seenSends() []a2awire.SendMessageRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]a2awire.SendMessageRequest(nil), m.sends...)
}

// seenHistoryLengths is the historyLength of every GetTask ("" for none), oldest first.
func (m *mockAgent) seenHistoryLengths() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.history...)
}

func (m *mockAgent) seen() seenRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.last
}

func (m *mockAgent) serve(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	m.hits++
	m.last = seenRequest{header: r.Header.Clone(), query: r.URL.Query()}
	if r.URL.Path == "/target" {
		m.targetHits++
	}
	m.mu.Unlock()
	if got := r.Header.Get(a2awire.VersionHeader); got != a2awire.Version {
		m.t.Errorf("%s %s: %s = %q, want %q", r.Method, r.URL.Path, a2awire.VersionHeader, got, a2awire.Version)
	}
	path := r.URL.EscapedPath()
	switch {
	case path == "/target":
		w.Write([]byte(`{}`))
	case strings.HasPrefix(path, "/redirect/"):
		http.Redirect(w, r, m.srv.URL+"/target", http.StatusFound)
	case strings.HasPrefix(path, "/big/"):
		m.serveBig(w, r, strings.TrimPrefix(path, "/big"))
	case path == "/rpc":
		m.serveRPC(w, r)
	case strings.HasPrefix(path, "/rest/"):
		m.serveREST(w, r, strings.TrimPrefix(path, "/rest"))
	default:
		http.NotFound(w, r)
	}
}

func (m *mockAgent) serveRPC(w http.ResponseWriter, r *http.Request) {
	if ct := r.Header.Get("Content-Type"); ct != "application/json" {
		m.t.Errorf("JSON-RPC Content-Type = %q", ct)
	}
	var req a2awire.JSONRPCRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.JSONRPC != "2.0" || len(req.ID) == 0 {
		m.t.Errorf("not a JSON-RPC 2.0 request: %v %+v", err, req)
		writeRPC(w, req.ID, nil, &agentErr{code: -32600})
		return
	}
	switch req.Method {
	case a2awire.MethodSendMessage:
		var p a2awire.SendMessageRequest
		mustDecode(m.t, req.Params, &p)
		res, aerr := m.sendMessage(p, p.Tenant)
		writeRPC(w, req.ID, res, aerr)
	case a2awire.MethodSendStreamingMessage:
		if accept := r.Header.Get("Accept"); accept != "text/event-stream" {
			m.t.Errorf("streaming Accept = %q", accept)
		}
		var p a2awire.SendMessageRequest
		mustDecode(m.t, req.Params, &p)
		m.stream(w, p, p.Tenant, "\r\n", func(ev a2awire.StreamResponse) []byte {
			return mustJSON(m.t, a2awire.JSONRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: mustJSON(m.t, ev)})
		}, func() []byte {
			return mustJSON(m.t, a2awire.JSONRPCResponse{JSONRPC: "2.0", ID: req.ID,
				Error: &a2awire.JSONRPCError{Code: a2awire.CodeUnsupportedOperation, Message: "stream failed"}})
		})
	case a2awire.MethodGetTask:
		var p a2awire.GetTaskRequest
		mustDecode(m.t, req.Params, &p)
		hl := ""
		if p.HistoryLength != nil {
			hl = strconv.Itoa(int(*p.HistoryLength))
		}
		res, aerr := m.getTask(p.ID, hl, p.Tenant)
		writeRPC(w, req.ID, res, aerr)
	case a2awire.MethodCancelTask:
		var p a2awire.CancelTaskRequest
		mustDecode(m.t, req.Params, &p)
		res, aerr := m.cancelTask(p.ID, p.Tenant)
		writeRPC(w, req.ID, res, aerr)
	case a2awire.MethodGetExtendedAgentCard:
		if !m.cardAllowed(w, r) {
			return
		}
		writeRPC(w, req.ID, json.RawMessage(mockCard), nil)
	default:
		writeRPC(w, req.ID, nil, &agentErr{code: -32601})
	}
}

func (m *mockAgent) serveREST(w http.ResponseWriter, r *http.Request, path string) {
	if r.Method == http.MethodPost {
		if ct := r.Header.Get("Content-Type"); ct != a2awire.ContentType {
			m.t.Errorf("HTTP+JSON Content-Type = %q", ct)
		}
	}
	tenant := ""
	if first, rest, ok := strings.Cut(strings.TrimPrefix(path, "/"), "/"); ok && first != "tasks" {
		tenant, path = first, "/"+rest
	} else if !ok && !strings.HasPrefix(first, "message:") && first != "extendedAgentCard" && first != "tasks" {
		http.NotFound(w, r)
		return
	}
	switch {
	case r.Method == http.MethodPost && path == a2awire.PathSendMessage:
		var p a2awire.SendMessageRequest
		mustDecode(m.t, mustRead(m.t, r.Body), &p)
		res, aerr := m.sendMessage(p, tenant)
		writeREST(w, res, aerr)
	case r.Method == http.MethodPost && path == a2awire.PathSendStreamingMessage:
		if accept := r.Header.Get("Accept"); accept != "text/event-stream" {
			m.t.Errorf("streaming Accept = %q", accept)
		}
		var p a2awire.SendMessageRequest
		mustDecode(m.t, mustRead(m.t, r.Body), &p)
		m.stream(w, p, tenant, "\n", func(ev a2awire.StreamResponse) []byte { return mustJSON(m.t, ev) }, func() []byte {
			return []byte(`{"error":{"code":400,"message":"stream failed","details":[{"@type":` +
				`"type.googleapis.com/google.rpc.ErrorInfo","reason":"UNSUPPORTED_OPERATION","domain":"a2a-protocol.org"}]}}`)
		})
	case r.Method == http.MethodGet && path == a2awire.PathExtendedAgentCard:
		if m.cardAllowed(w, r) {
			w.Header().Set("Content-Type", a2awire.ContentType)
			w.Write([]byte(mockCard))
		}
	case strings.HasPrefix(path, a2awire.PathTasks):
		escaped := strings.TrimPrefix(path, a2awire.PathTasks)
		cancel := r.Method == http.MethodPost && strings.HasSuffix(escaped, a2awire.SuffixCancel)
		escaped = strings.TrimSuffix(escaped, a2awire.SuffixCancel)
		if strings.Contains(escaped, ":") {
			m.t.Errorf("task id segment %q carries a raw colon", escaped)
		}
		id, err := url.PathUnescape(escaped)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if cancel {
			res, aerr := m.cancelTask(id, tenant)
			writeREST(w, res, aerr)
			return
		}
		res, aerr := m.getTask(id, r.URL.Query().Get("historyLength"), tenant)
		writeREST(w, res, aerr)
	default:
		http.NotFound(w, r)
	}
}

func (m *mockAgent) sendMessage(p a2awire.SendMessageRequest, tenant string) (any, *agentErr) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p.Tenant = tenant
	m.sends = append(m.sends, p)
	m.last.tenant = tenant
	if p.Message.TaskID != "" {
		t := m.tasks[p.Message.TaskID]
		if t == nil {
			return nil, errTaskNotFound()
		}
		if p.Message.ContextID != t.ContextID {
			return nil, &agentErr{code: -32602, status: http.StatusBadRequest}
		}
		t.History = append(t.History, p.Message)
		t.Status = a2awire.TaskStatusSnapshot{State: a2awire.TaskStateCompleted}
		out := cloneTask(t)
		return a2awire.SendMessageResponse{Task: &out}, nil
	}
	t := m.newTaskLocked(p.Message)
	if text := firstText(p.Message); text == "need input" {
		reply := a2awire.TextPart("which one?")
		t.Status = a2awire.TaskStatusSnapshot{State: a2awire.TaskStateInputRequired, Message: &a2awire.Message{
			MessageID: "agent-1", Role: a2awire.RoleAgent, Parts: []a2awire.Part{reply}, TaskID: t.ID,
			ContextID: t.ContextID}}
	}
	out := cloneTask(t)
	return a2awire.SendMessageResponse{Task: &out}, nil
}

func (m *mockAgent) newTaskLocked(msg a2awire.Message) *a2awire.Task {
	m.next++
	t := &a2awire.Task{
		ID: fmt.Sprintf("task:%d", m.next), ContextID: fmt.Sprintf("ctx-%d", m.next),
		Status: a2awire.TaskStatusSnapshot{State: a2awire.TaskStateWorking}, History: []a2awire.Message{msg},
	}
	m.tasks[t.ID] = t
	return t
}

// stream writes the task's stream through encode (one event's data) in the SSE framing a client must cope with:
// comments, ignored fields, a line that is no field, JSON split over two data lines, eol (CRLF or LF) ending every
// line, and an event whose data is no JSON.
func (m *mockAgent) stream(w http.ResponseWriter, p a2awire.SendMessageRequest, tenant, eol string,
	encode func(a2awire.StreamResponse) []byte, failure func() []byte) {
	m.mu.Lock()
	p.Tenant = tenant
	m.sends = append(m.sends, p)
	t := cloneTask(m.newTaskLocked(p.Message))
	m.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	flush := func() {
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	write := func(payload []byte) {
		fmt.Fprintf(w, ": keep-alive%sevent: update%sid: 7%snot a field%sretry: 10%s", eol, eol, eol, eol, eol)
		fmt.Fprintf(w, "data: %s%sdata:%s%s%s", payload[:1], eol, payload[1:], eol, eol)
		flush()
	}
	if firstText(p.Message) == "fail stream" {
		write(failure())
		return
	}
	submitted := t
	submitted.Status = a2awire.TaskStatusSnapshot{State: a2awire.TaskStateSubmitted}
	status := func(s a2awire.TaskState) a2awire.StreamResponse {
		return a2awire.StreamResponse{StatusUpdate: &a2awire.TaskStatusUpdateEvent{TaskID: t.ID, ContextID: t.ContextID,
			Status: a2awire.TaskStatusSnapshot{State: s}}}
	}
	chunk := func(text string, appendTo, last bool) a2awire.StreamResponse {
		return a2awire.StreamResponse{ArtifactUpdate: &a2awire.TaskArtifactUpdateEvent{TaskID: t.ID,
			ContextID: t.ContextID, Artifact: a2awire.Artifact{ArtifactID: "report", Parts: []a2awire.Part{
				a2awire.TextPart(text)}}, Append: appendTo, LastChunk: last}}
	}
	write(encode(a2awire.StreamResponse{Task: &submitted}))
	write(encode(status(a2awire.TaskStateWorking)))
	write(encode(chunk("chunk 1", false, false)))
	fmt.Fprintf(w, "data: {not json%s%s", eol, eol) // tolerated: skipped
	write(encode(chunk("chunk 2", true, true)))
	write(encode(status(a2awire.TaskStateCompleted)))
	write(encode(chunk("after the end", true, false))) // never read: the stream ended at COMPLETED
}

func (m *mockAgent) getTask(id, historyLength, tenant string) (any, *agentErr) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.history = append(m.history, historyLength)
	m.last.tenant = tenant
	t := m.tasks[id]
	if t == nil {
		return nil, errTaskNotFound()
	}
	out := cloneTask(t)
	if n, err := strconv.Atoi(historyLength); err == nil && n < len(out.History) {
		out.History = out.History[len(out.History)-n:]
	}
	return out, nil
}

func (m *mockAgent) cancelTask(id, tenant string) (any, *agentErr) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.last.tenant = tenant
	t := m.tasks[id]
	if t == nil {
		return nil, errTaskNotFound()
	}
	if t.Status.State.Terminal() {
		return nil, errNotCancelable()
	}
	t.Status = a2awire.TaskStatusSnapshot{State: a2awire.TaskStateCanceled}
	return cloneTask(t), nil
}

func (m *mockAgent) cardAllowed(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Authorization") == "Bearer card-token" {
		return true
	}
	w.Header().Set("Content-Type", a2awire.ContentType)
	w.WriteHeader(http.StatusUnauthorized)
	w.Write([]byte(`{"error":{"code":401,"status":"UNAUTHENTICATED","message":"credentials required"}}`))
	return false
}

// serveBig answers more than the client accepts: a body over MaxResponse (its length announced for HTTP+JSON,
// chunked for JSON-RPC) or, for a stream, one event over MaxEvent.
func (m *mockAgent) serveBig(w http.ResponseWriter, r *http.Request, path string) {
	raw := mustRead(m.t, r.Body)
	if path == "/rest"+a2awire.PathSendStreamingMessage || strings.Contains(string(raw), a2awire.MethodSendStreamingMessage) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"task\":{\"id\":\"%s\"}}\n\n", strings.Repeat("a", MaxEvent))
		return
	}
	body := `{"jsonrpc":"2.0","id":"x","result":{"task":{"id":"` + strings.Repeat("a", MaxResponse) + `"}}}`
	if strings.HasPrefix(path, "/rest") {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	}
	io.WriteString(w, body)
}

const mockCard = `{"name":"Mock agent","description":"extended","version":"1.0","supportedInterfaces":[]}`

func writeRPC(w http.ResponseWriter, id json.RawMessage, result any, aerr *agentErr) {
	resp := a2awire.JSONRPCResponse{JSONRPC: "2.0", ID: id}
	if aerr != nil {
		resp.Error = &a2awire.JSONRPCError{Code: aerr.code, Message: "agent says " + aerr.reason}
	} else {
		resp.Result, _ = json.Marshal(result)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func writeREST(w http.ResponseWriter, result any, aerr *agentErr) {
	w.Header().Set("Content-Type", a2awire.ContentType)
	if aerr == nil {
		json.NewEncoder(w).Encode(result)
		return
	}
	w.WriteHeader(aerr.status)
	fmt.Fprintf(w, `{"error":{"code":%d,"message":"agent says %s","details":[{"@type":`+
		`"type.googleapis.com/google.rpc.ErrorInfo","reason":%q,"domain":"a2a-protocol.org"}]}}`,
		aerr.status, aerr.reason, aerr.reason)
}

func cloneTask(t *a2awire.Task) a2awire.Task {
	out := *t
	out.History = append([]a2awire.Message(nil), t.History...)
	return out
}

func firstText(msg a2awire.Message) string {
	if len(msg.Parts) == 0 || msg.Parts[0].Text == nil {
		return ""
	}
	return *msg.Parts[0].Text
}

func mustDecode(t *testing.T, raw []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Errorf("decode %s: %v", raw, err)
	}
}

func mustRead(t *testing.T, r io.Reader) []byte {
	t.Helper()
	raw, err := io.ReadAll(r)
	if err != nil {
		t.Errorf("read body: %v", err)
	}
	return raw
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Errorf("encode %T: %v", v, err)
	}
	return raw
}

// forBothBindings runs fn once per binding, in parallel subtests.
func forBothBindings(t *testing.T, fn func(t *testing.T, binding string)) {
	t.Helper()
	for _, b := range []string{a2awire.ProtocolJSONRPC, a2awire.ProtocolHTTPJSON} {
		t.Run(b, func(t *testing.T) {
			t.Parallel()
			fn(t, b)
		})
	}
}
