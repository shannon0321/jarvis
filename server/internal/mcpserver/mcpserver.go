// Package mcpserver is the stdio MCP server Claude Code starts (`personad mcp`); it proxies tools to the local node.
package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/mcptrace"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/prefixobs"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// notification is a JSON-RPC message the server sends unasked (no id): notifications/progress.
type notification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

// Serve answers MCP requests from in until it closes. Each request runs on its own: Claude Code calls tools in
// parallel, and one waiting for phone approval must not hold the others back. A tool call Claude
// Code gives up on (notifications/cancelled: the user stopped the turn) is cancelled: the node hears the hang-up and
// the hub takes its card off the phone, instead of leaving a card nobody waits for until it expires. A tool call that
// asks for progress gets notifications/progress while it waits (keepAlive), so the client's idle limit doesn't end it.
func Serve(ctx context.Context, version string, in io.Reader, out io.Writer) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64*1024), 32*1024*1024)
	enc := json.NewEncoder(out)
	var (
		mu       sync.Mutex // enc, inflight
		inflight = map[string]context.CancelFunc{}
		wg       sync.WaitGroup
		werr     error
		watching bool
	)
	write := func(message any) { // mu held; the first failure is kept
		if err := enc.Encode(message); err != nil && werr == nil {
			werr = err
		}
	}
	writeNotification := func(n notification) {
		mu.Lock()
		defer mu.Unlock()
		write(n)
	}
	observer := prefixobs.New(time.Now, log.Printf)
	catalog := progressiveCatalog{notify: func() { writeNotification(toolsChanged()) }}
	for sc.Scan() {
		var req request
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil || req.Method == "" {
			if id, rerr := rejectLine(sc.Bytes()); rerr != nil {
				mu.Lock()
				write(response{JSONRPC: "2.0", ID: id, Error: rerr})
				mu.Unlock()
			}
			continue
		}
		if len(req.ID) == 0 { // notification
			if req.Method == "notifications/cancelled" {
				var p struct {
					RequestID json.RawMessage `json:"requestId"`
				}
				_ = json.Unmarshal(req.Params, &p)
				mu.Lock()
				if cancel := inflight[idKey(p.RequestID)]; cancel != nil {
					cancel()
				}
				mu.Unlock()
			}
			continue
		}
		rctx, cancel := context.WithCancel(ctx)
		key := idKey(req.ID)
		mu.Lock()
		inflight[key] = cancel
		mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			token := progressToken(req)
			if token != nil {
				rctx = withMCPWait(rctx)
			}
			stopProgress := keepAlive(rctx, token, writeNotification)
			var listed *toolSnapshot
			var visible []declaration
			rctx = context.WithValue(rctx, toolsListedKey{}, func(snapshot toolSnapshot, tools []declaration) { listed, visible = &snapshot, tools })
			res, rerr := catalog.handle(rctx, version, req)
			stopProgress() // no progress line after the answer
			mu.Lock()
			defer mu.Unlock()
			cancelled := rctx.Err() != nil
			delete(inflight, key)
			cancel()
			if cancelled { // the client gave up on it: no answer (MCP: a cancelled request is not responded to)
				return
			}
			write(response{JSONRPC: "2.0", ID: req.ID, Result: res, Error: rerr})
			if listed != nil && werr == nil {
				listed.observe(observer, visible)
			}
			// Start only after the first list was sent. Older nodes/managers return no
			// revision and retain their original one-shot behavior, but for a session with
			// a ticket an empty list is only one for now (tools/list).
			if listed != nil && (listed.Revision != "" || ticketed(ctx) && len(listed.Tools) == 0) && !watching && werr == nil {
				watching = true
				wg.Add(1)
				go func(snapshot toolSnapshot) {
					defer wg.Done()
					catalog.watchTools(ctx, snapshot, writeNotification)
				}(*listed)
			}
		}()
	}
	// stdin closed: the client is gone, nobody reads the answers of what still runs.
	stop()
	wg.Wait()
	if werr != nil {
		return werr
	}
	return sc.Err()
}

// rejectLine is the JSON-RPC error for a line that is not a request, and the id to send it under: -32700 for a line
// that is not JSON, -32600 for JSON that is not a request object (an array, a scalar, an object without a method).
// A blank line, or an object without an id (a notification nobody waits on), gets no answer: nil.
func rejectLine(line []byte) (json.RawMessage, *rpcError) {
	null := json.RawMessage("null")
	if len(bytes.TrimSpace(line)) == 0 {
		return nil, nil
	}
	if !json.Valid(line) {
		return null, &rpcError{Code: -32700, Message: "Parse error"}
	}
	invalid := &rpcError{Code: -32600, Message: "Invalid Request"}
	var m map[string]json.RawMessage
	if json.Unmarshal(line, &m) != nil || m == nil {
		return null, invalid
	}
	id, ok := m["id"]
	if !ok {
		return nil, nil
	}
	// Echo the id only when it is one JSON-RPC allows (a string or a number); otherwise it cannot be trusted.
	var v any
	_ = json.Unmarshal(id, &v)
	switch v.(type) {
	case string, float64:
		return id, invalid
	}
	return null, invalid
}

// CallTimeout bounds local calls. The hub and manager provide the operation's own deadline.
const CallTimeout = 2*time.Hour + 10*time.Minute

// progressEvery is how often a tool call still waiting sends progress (keepAlive). Claude Code gives up on a stdio
// MCP call that sends "no response or progress" for 30 minutes (CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT); progress
// restarts that clock, and a minute leaves room for a shorter setting.
var progressEvery = time.Minute

type progressTicker interface {
	ticks() <-chan time.Time
	Stop()
}

type wallProgressTicker struct{ *time.Ticker }

func (t wallProgressTicker) ticks() <-chan time.Time { return t.C }

// newProgressTicker is swapped for a manual ticker by tests.
var newProgressTicker = func(every time.Duration) progressTicker {
	return wallProgressTicker{time.NewTicker(every)}
}

// progressToken is the token a tools/call asks for progress under (MCP: params._meta.progressToken, a string or a
// number), or nil when it asks for none: progress may only be sent for a token the client gave.
func progressToken(req request) json.RawMessage {
	if req.Method != "tools/call" {
		return nil
	}
	var p struct {
		Meta struct {
			ProgressToken json.RawMessage `json:"progressToken"`
		} `json:"_meta"`
	}
	if json.Unmarshal(req.Params, &p) != nil {
		return nil
	}
	var v any
	if json.Unmarshal(p.Meta.ProgressToken, &v) != nil {
		return nil
	}
	switch v.(type) {
	case string, float64:
		return p.Meta.ProgressToken
	}
	return nil
}

// keepAlive sends notifications/progress for token every progressEvery until the returned stop is called or ctx
// ends (#1498). Each beat keeps a pending call alive while it awaits an operation or a phone approval. progress
// counts the beats as MCP requires. stop prevents further progress lines before the final response. With no token
// there is no progress notification.
func keepAlive(ctx context.Context, token json.RawMessage, send func(notification)) (stop func()) {
	if token == nil {
		return func() {}
	}
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := newProgressTicker(progressEvery)
		defer tick.Stop()
		for beat := 1; ; beat++ {
			select {
			case <-ctx.Done():
				return
			case <-quit:
				return
			case <-tick.ticks():
				// Whichever ended while the tick was due wins over it.
				select {
				case <-ctx.Done():
					return
				case <-quit:
					return
				default:
				}
				send(notification{JSONRPC: "2.0", Method: "notifications/progress", Params: map[string]any{
					"progressToken": token, "progress": beat, "message": mcpWaitMessage(ctx),
				}})
			}
		}
	}()
	return func() {
		close(quit)
		<-done
	}
}

// idKey names a JSON-RPC id the same however it was spaced (a number or a string).
func idKey(id json.RawMessage) string {
	var v any
	if json.Unmarshal(id, &v) != nil {
		return string(id)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func (c *progressiveCatalog) handle(ctx context.Context, version string, req request) (any, *rpcError) {
	ticket, agy := ctx.Value(agyGatewayKey{}).(func() (string, error))
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.ProtocolVersion == "" {
			p.ProtocolVersion = "2025-06-18"
		}
		res := map[string]any{
			"protocolVersion": p.ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": true}},
			"serverInfo":      map[string]any{"name": "persona", "version": version},
		}
		text := prompts.RenderMCPInstructions(prompts.MCPInstructions{
			Assistant: isAssistant(), Guest: isGuest(), Agy: agy, InteractiveTTY: os.Getenv("PERSONA_INTERACTIVE_TTY") == "1",
		})
		// Managed terminal sessions use this handshake to add system instructions without changing their shell launch.
		if agy && ticket == nil || !agy && !isAssistant() && !isGuest() &&
			nodeclient.HookPane(os.Getenv) != "" && os.Getenv("PERSONA_SESSION_TOOL_TICKET") == "" {
			listCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			tools, _ := listToolsOnce(listCtx, toolSnapshot{})
			cancel()
			if findTool(tools, "a2a_create") != nil && findTool(tools, "a2a_send") != nil {
				text = strings.TrimSpace(text + "\n\n" + prompts.RenderInteractiveA2A())
			}
		}
		if text != "" {
			res["instructions"] = text
		}
		return res, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		snapshot, err := listTools(ctx)
		if err != nil && !ticketed(ctx) {
			return nil, &rpcError{Code: -32603, Message: "Persona tools are unavailable: " + err.Error()}
		}
		// With a ticket the node may still be finding out which runner has the session. A client that is given an error asks
		// no more: it has an empty list for now, and watchTools tells it once there is one.
		tools, _ := c.declarations(snapshot, agy)
		if listed, ok := ctx.Value(toolsListedKey{}).(func(toolSnapshot, []declaration)); ok {
			listed(snapshot, tools)
		}
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		if rerr := checkCallParams(&p.Name, &p.Arguments); rerr != nil {
			return nil, rerr
		}
		if p.Name == prompts.PersonaCall {
			return c.call(ctx, p.Arguments, agy)
		}
		return callTool(ctx, p.Name, p.Arguments), nil
	}
	return nil, &rpcError{Code: -32601, Message: "method not found: " + req.Method}
}

func callTool(ctx context.Context, name string, args json.RawMessage) (result map[string]any) {
	if os.Getenv(hookwire.HookEnv) == "1" {
		return toolResult(proto.TextResult(hookwire.HookRefusal, true))
	}
	// A user may need time to reach the device for an approval.
	ctx, cancel := context.WithTimeout(ctx, CallTimeout)
	defer cancel()
	// When the caller has no session id, the node can identify the agent by its pane.
	call := map[string]any{"kind": "mcp.call", "away_ok": true, "name": name, "args": args,
		"session_id": sessionID(), "assistant": isAssistant(), "guest": isGuest(), "pane": nodeclient.HookPane(os.Getenv)}
	if err := setSessionToolTicket(ctx, call); err != nil {
		return toolResult(proto.TextResult(err.Error(), true))
	}
	if mcpWaitFrom(ctx) != nil {
		call["wait_updates"] = true // an older node ignores this and returns only its final line
	}
	trace := rand.Text()
	call["trace_id"] = trace
	call["attempt"] = nodeclient.NewAttempt()
	ctx, done := mcptrace.Start(ctx, log.Printf, "mcp", name, trace)
	defer func() { done(mcptrace.Outcome(ctx, mcptrace.Result(result["isError"] == true))) }()
	line, err := callNode(ctx, call)
	line, err = resumeCall(ctx, call, line, err)
	if err != nil {
		return toolResult(proto.TextResult(callFailure(ctx, err), true))
	}
	var res proto.ToolResult
	if err := json.Unmarshal(line, &res); err != nil {
		return toolResult(proto.TextResult(fmt.Sprintf("bad response from Persona node (%v)", err), true))
	}
	return toolResult(res)
}

// checkCallParams rejects a tools/call the node must not run (MCP: invalid params are -32602): the tool handlers
// decode their arguments leniently and would act on zero values. Absent or null arguments become {}, so the node
// and hub always get an object. The tool is named as Persona does (compat.MCPCallToolName).
func checkCallParams(name *string, args *json.RawMessage) *rpcError {
	if strings.TrimSpace(*name) == "" {
		return &rpcError{Code: -32602, Message: "tools/call: name is required"}
	}
	*name = compat.MCPCallToolName(*name)
	a := bytes.TrimSpace(*args)
	if len(a) == 0 || bytes.Equal(a, []byte("null")) {
		*args = json.RawMessage(`{}`)
		return nil
	}
	if a[0] != '{' {
		return &rpcError{Code: -32602, Message: "tools/call: arguments must be a JSON object"}
	}
	return nil
}

// dialNode and retryEvery are swapped out by tests. dialNode hangs up when its ctx is cancelled, so a cancelled tool
// call ends on the node too (and with it the hub's call and its card, rpc.Peer.Cancels).
var (
	dialNode   = nodeclient.DialInterruptible
	retryEvery = 500 * time.Millisecond
)

// callNode is dialNode for a tool call, tried again only while no node listens (nothing was sent): a resident node's
// socket belongs to the Node serving the hub's connection, so it is gone for a moment while a hub restart replaces
// that connection. A call that reached the node is never sent twice.
func callNode(ctx context.Context, req any) ([]byte, error) {
	deadline := time.Now().Add(callRedialFor)
	for {
		line, err := dialNode(ctx, req)
		if err == nil || !errors.Is(err, nodeclient.ErrNoNode) || time.Now().After(deadline) {
			return line, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(retryEvery):
		}
	}
}

// ledgerNode: a node answered a call with call_ledger (node/mcpledger), so a call lost after it was sent can be asked
// again by its attempt: the node and the manager answer it once (assistant/mcpdedupe), never run it twice. A node
// that never said so (an older one) is not re-asked: it would run the call again.
var ledgerNode atomic.Bool

// resumeEvery is how often resumeCall asks again; nodeclient.ResumeWait bounds how long.
var resumeEvery = time.Second

// resumeCall finishes a call whose answer did not come: the node said retry (it hands over to a new host), or the
// connection broke after the call was sent to a node that keeps a ledger (a host swap or crash). Each try carries the
// call's attempt, marked resume; a socket that is gone meanwhile is the next host starting, waited for.
func resumeCall(ctx context.Context, call map[string]any, line []byte, err error) ([]byte, error) {
	var until time.Time
	for {
		var answer struct {
			Retry      bool `json:"retry"`
			CallLedger bool `json:"call_ledger"`
		}
		decoded := err == nil && json.Unmarshal(line, &answer) == nil
		if decoded && (answer.Retry || answer.CallLedger) {
			ledgerNode.Store(true) // only a node with a ledger says either
		}
		switch {
		case err == nil && !(decoded && answer.Retry):
			return line, nil
		case err != nil && until.IsZero() && (errors.Is(err, nodeclient.ErrNoNode) || !ledgerNode.Load()):
			return line, err // nothing was sent (callNode waited for a node already), or a node with no ledger
		}
		if until.IsZero() {
			until = time.Now().Add(nodeclient.ResumeWait)
		}
		if !time.Now().Before(until) {
			if err == nil {
				err = errors.New("the node did not take the call back in time")
			}
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(resumeEvery):
		}
		call["resume"] = true
		line, err = dialNode(ctx, call)
	}
}

// callFailure is the tool result text for a call callNode could not complete. Only ErrNoNode means nothing was sent;
// any other error came after the request reached the node, so the tool (agent_send, ...) may have run and
// the model must check its effect rather than retry blindly.
func callFailure(ctx context.Context, err error) string {
	switch {
	case errors.Is(err, nodeclient.ErrNoNode):
		return fmt.Sprintf("Persona node is not reachable (%v), so the call was not run. Is the hub connected to this machine?", err)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "The Persona node timed out before returning the result; the call may still have run, so check its effect before retrying."
	}
	return fmt.Sprintf("Lost the connection to the Persona node after sending the call; it may have run, so check its effect before retrying (%v).", err)
}

// callRedialFor: how long callNode waits for the node's socket to come back.
var callRedialFor = 15 * time.Second

// listTools asks the local node for the tools until ctx ends: the node may still be starting or reconnecting to the hub.
func listTools(ctx context.Context) (toolSnapshot, error) {
	for {
		tools, err := listToolsOnce(ctx, toolSnapshot{})
		if err == nil {
			return tools, nil
		}
		select {
		case <-ctx.Done():
			return toolSnapshot{}, err
		case <-time.After(retryEvery):
		}
	}
}

// ticketed: this server is a managed session's, which proves itself to the node with a ticket.
func ticketed(ctx context.Context) bool {
	if read, ok := ctx.Value(agyGatewayKey{}).(func() (string, error)); ok {
		return read != nil
	}
	return os.Getenv("PERSONA_SESSION_TOOL_TICKET") != ""
}

func setSessionToolTicket(ctx context.Context, req map[string]any) error {
	if read, ok := ctx.Value(agyGatewayKey{}).(func() (string, error)); ok {
		if read == nil {
			req["agy_pane"] = true
			return nil
		}
		ticket, err := read()
		if err != nil {
			return err
		}
		req["session_tool_ticket"] = ticket
		return nil
	}
	if token := os.Getenv("PERSONA_SESSION_TOOL_TICKET"); token != "" {
		req["session_tool_ticket"] = token
	}
	return nil
}

func listToolsOnce(ctx context.Context, previous toolSnapshot) (toolSnapshot, error) {
	req := map[string]any{"kind": "mcp.tools", "away_ok": true, "assistant": isAssistant(), "session_id": sessionID(), "guest": isGuest(),
		"pane": nodeclient.HookPane(os.Getenv), "input": map[string]string{"revision": previous.Revision, "session": previous.Session}}
	if err := setSessionToolTicket(ctx, req); err != nil {
		return toolSnapshot{}, err
	}
	res, err := fetchTools(ctx, req)
	if err != nil {
		return toolSnapshot{}, err
	}
	// Older residents successfully validate the ticket but relay an anonymous
	// discovery until the runtime publishes its ownership. Ask the Manager for
	// the reserved ID through the existing metadata-only path. Invalid tickets
	// yield no catalog/revision and never use this path. Calls always use the ticket.
	if req["session_tool_ticket"] != nil && sessionID() != "" && res.Session == "" && res.Revision != "" {
		delete(req, "session_tool_ticket")
		req["input"] = map[string]string{"revision": previous.Revision, "session": previous.Session}
		res, err = fetchTools(ctx, req)
		if err != nil {
			return toolSnapshot{}, err
		}
	}
	if res.Unchanged {
		previous.Revision, previous.Session = res.Revision, res.Session
		return previous, nil
	}
	assistant := isAssistant()
	if res.Assistant != nil {
		assistant = *res.Assistant
	}
	guest := isGuest()
	assistant = assistant && !guest
	guide := false
	if assistant && slices.ContainsFunc(res.Tools, func(t proto.Tool) bool { return t.WorkGuideTool }) {
		cwd, err := os.Getwd()
		guide = err == nil && assistantskills.WorkGuideReady(cwd)
	}
	return snapshotOf(res, assistant, guest, guide), nil
}

// Declared names the tools a conversation's `personad mcp` declares of the Manager's list, in order: to Claude Code, or
// with agy to Antigravity, which takes only so many bytes. The manager says what would not fit before a change of the
// owner's tool policy.
func Declared(res proto.MCPToolsSnapshot, agy bool) []string {
	snapshot := snapshotOf(res, res.Assistant != nil && *res.Assistant, false, false)
	declared, _ := (&progressiveCatalog{}).declarations(snapshot, agy)
	names := make([]string, len(declared))
	for i, tool := range declared {
		names[i] = tool.Name
	}
	return names
}

// snapshotOf is what this server makes of the Manager's list for a conversation: assistant or guest as verified, guide
// when the work guide is ready to load.
func snapshotOf(res proto.MCPToolsSnapshot, assistant, guest, guide bool) toolSnapshot {
	ordered := slices.ContainsFunc(res.Tools, func(t proto.Tool) bool { return t.CoreRank > 0 || t.Exposure != "" })
	snapshot := toolSnapshot{Tools: make([]declaration, 0, len(res.Tools)), Progressive: assistant, Ordered: ordered,
		Revision: res.Revision, Session: res.Session, Disabled: res.Disabled}
	for _, t := range res.Tools {
		if t.Name == prompts.PersonaCall { // An older manager may still send its own definition.
			continue
		}
		tool := declaration{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema,
			deferred: !guest && (t.DeferLoading || guide && t.WorkGuideTool)}
		if len(t.InputSchema) == 0 {
			tool.InputSchema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		// An agent's ranked tools load up front too. The rank, unlike the exposure, passes through an older node.
		if !t.DeferLoading && (assistant || t.CoreRank > 0) {
			tool.Meta = map[string]bool{claudeAlwaysLoad: true}
		}
		// The manager's ranked tools go first in its order (assistant/sessioncap), and ahead of them a command gate's
		// tool the node adds to a runtime's chat, which that chat's instructions name.
		switch {
		case t.CoreRank > 0:
			tool.rank = t.CoreRank + 1
		case ordered && len(t.Shell) > 0:
			tool.rank = 1
		}
		snapshot.Tools = append(snapshot.Tools, tool)
	}
	return snapshot
}

func fetchTools(ctx context.Context, req map[string]any) (proto.MCPToolsSnapshot, error) {
	var res proto.MCPToolsSnapshot
	line, err := dialNode(ctx, req)
	if err != nil {
		return res, fmt.Errorf("Persona node is not reachable: %w", err)
	}
	if err := json.Unmarshal(line, &res); err != nil {
		return res, fmt.Errorf("bad response from Persona node: %w", err)
	}
	if res.CallLedger {
		ledgerNode.Store(true) // before the first call: one lost after it was sent is asked again (resumeCall)
	}
	if res.Error != "" {
		return res, fmt.Errorf("Persona node could not list tools: %s", res.Error)
	}
	return res, nil
}

// The assistant's processes start this server with PERSONA_ASSISTANT / PERSONA_SESSION_ID (node/assistant.go): it
// asks for the assistant-only tools, which the node gives only when this process is one it runs for the assistant
// (node/clicall.go mcpAssistantOf). The hub receives the originating conversation with each tool call.
func isAssistant() bool { return identity.Getenv("PERSONA_ASSISTANT") == "1" }

// isGuest: a guest conversation's process (node/assistant_guest.go). The hub knows its guests itself; this is its word
// for one the hub cannot tell about, which then gets nothing.
func isGuest() bool { return identity.Getenv("PERSONA_GUEST") == "1" }

func sessionID() string {
	if id := identity.Getenv("PERSONA_SESSION_ID"); id != "" {
		return id
	}
	return os.Getenv("CLAUDE_SESSION_ID")
}

func toolResult(r proto.ToolResult) map[string]any {
	content := []map[string]any{}
	hasText := false
	for _, c := range r.Content {
		switch c.Type {
		case "image":
			content = append(content, map[string]any{"type": "image", "data": c.Data, "mimeType": c.MimeType})
		default:
			if r.IsError && strings.TrimSpace(c.Text) == "" {
				continue
			}
			content = append(content, map[string]any{"type": "text", "text": c.Text})
			hasText = true
		}
	}
	if r.IsError && !hasText {
		content = slices.Insert(content, 0, map[string]any{"type": "text", "text": i18n.T(i18n.En, "rpc-errors.tool_error_missing_detail")})
	}
	out := map[string]any{"content": content, "isError": r.IsError}
	if len(r.StructuredContent) > 0 {
		out["structuredContent"] = r.StructuredContent
	}
	return out
}
