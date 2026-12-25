// Package a2aclient is a standard A2A v1.0 client (Persona's binding standard-a2a-v1): it talks to one interface
// of an agent over the JSON-RPC 2.0 or the HTTP+JSON binding, streams over Server-Sent Events, and authenticates
// with a Credential bound to the interface's origin (bearer, basic, API key, or OAuth 2.0 client credentials).
//
// It takes the HTTP client from its caller, which builds it with the egress policy of the peer; whatever that
// client does, an RPC never follows a redirect and never uses a cookie jar, and every response is bounded.
package a2aclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
)

// The bounds on what an agent may answer.
const (
	// MaxResponse bounds a unary response body.
	MaxResponse = 1 << 20
	// MaxEvent bounds the data of one stream event.
	MaxEvent = 1 << 20
	// maxErrorBody is how much of a non-2xx body is read to find the error in it.
	maxErrorBody = 64 << 10
	// maxMessage bounds an agent's error message kept in an error.
	maxMessage = 512
)

// The media types of the bindings.
const (
	mediaJSON        = "application/json"
	mediaEventStream = "text/event-stream"
)

// Client talks to one interface of an agent. HTTP is the caller's egress-guarded client (required). Credential,
// when set, authenticates every request and must be bound to the interface's origin. NewID makes JSON-RPC request
// ids (nil: random hex). A Client holds no state of its own and may be used concurrently.
type Client struct {
	HTTP       *http.Client
	Interface  a2awire.AgentInterface
	Credential *Credential
	NewID      func() string
}

// SendMessage sends a message that starts a task or continues one (Message.TaskID and ContextID set). A missing
// messageId is generated, a missing role is ROLE_USER, and the interface's tenant is set.
func (c *Client) SendMessage(ctx context.Context, req a2awire.SendMessageRequest) (a2awire.SendMessageResponse, error) {
	req = c.prepare(req)
	var out a2awire.SendMessageResponse
	var err error
	switch c.binding() {
	case a2awire.ProtocolJSONRPC:
		err = c.rpc(ctx, a2awire.MethodSendMessage, req, &out)
	case a2awire.ProtocolHTTPJSON:
		req.Tenant = "" // in the path
		err = c.rest(ctx, http.MethodPost, a2awire.PathSendMessage, nil, req, req.Message.TaskID != "", &out)
	default:
		err = c.unsupported()
	}
	if err != nil {
		return a2awire.SendMessageResponse{}, err
	}
	switch {
	case out.Task != nil && out.Task.ID != "":
	case out.Task == nil && out.Message != nil:
	default:
		return a2awire.SendMessageResponse{}, fmt.Errorf("%w: SendMessage answered neither a task nor a message",
			ErrInvalidResponse)
	}
	return out, nil
}

// SendStreamingMessage sends a message and calls fn with every StreamResponse of the agent's stream, in order. It
// returns nil when the stream ends, when fn returns false, or after an event that leaves the task terminal or
// interrupted (input or authentication required) or a direct message that answers the send; ctx's error when ctx
// ends; an *RPCError when the agent streams one. An event that does not decode is skipped.
func (c *Client) SendStreamingMessage(ctx context.Context, req a2awire.SendMessageRequest,
	fn func(a2awire.StreamResponse) bool) error {
	req = c.prepare(req)
	var (
		httpReq *http.Request
		err     error
		rpcID   string
	)
	switch c.binding() {
	case a2awire.ProtocolJSONRPC:
		rpcID = c.newID()
		var body []byte
		if body, err = rpcBody(rpcID, a2awire.MethodSendStreamingMessage, req); err == nil {
			httpReq, err = c.newRequest(ctx, http.MethodPost, c.Interface.URL, mediaJSON, body, mediaEventStream)
		}
	case a2awire.ProtocolHTTPJSON:
		req.Tenant = ""
		var u string
		var body []byte
		if u, err = c.restURL(a2awire.PathSendStreamingMessage, nil); err == nil {
			if body, err = json.Marshal(req); err == nil {
				httpReq, err = c.newRequest(ctx, http.MethodPost, u, a2awire.ContentType, body, mediaEventStream)
			}
		}
	default:
		err = c.unsupported()
	}
	if err != nil {
		return err
	}
	resp, err := c.send(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return statusError(resp, req.Message.TaskID != "")
	}
	if mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt != mediaEventStream {
		// An agent that fails before streaming may answer one JSON-RPC error instead.
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		var r a2awire.JSONRPCResponse
		if json.Unmarshal(raw, &r) == nil && r.JSONRPC == a2awire.JSONRPCVersion && r.Error != nil {
			return &RPCError{Code: r.Error.Code, Message: clipText(r.Error.Message), HTTPStatus: resp.StatusCode}
		}
		return fmt.Errorf("%w: stream answered %q, not %s", ErrInvalidResponse, clipText(mt), mediaEventStream)
	}
	first := true
	err = readEvents(resp.Body, MaxEvent, func(data []byte) (bool, error) {
		if err := ctx.Err(); err != nil { // events already buffered are not delivered after ctx ends
			return false, err
		}
		ev, ok, rpcErr := decodeEvent(c.binding(), data)
		if rpcErr != nil {
			rpcErr.HTTPStatus = resp.StatusCode
			return false, rpcErr
		}
		if !ok {
			return true, nil
		}
		if !fn(ev) {
			return false, nil
		}
		last := final(ev, first)
		first = false
		return !last, nil
	})
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// decodeEvent reads one event's data: a JSON-RPC response whose result is a StreamResponse (JSONRPC) or a
// StreamResponse (HTTP+JSON). ok is false for data that does not decode to a known event; an error the agent
// streams is an *RPCError.
func decodeEvent(binding string, data []byte) (a2awire.StreamResponse, bool, *RPCError) {
	var ev a2awire.StreamResponse
	if binding == a2awire.ProtocolJSONRPC {
		var r a2awire.JSONRPCResponse
		if json.Unmarshal(data, &r) != nil {
			return ev, false, nil
		}
		if r.Error != nil {
			return ev, false, &RPCError{Code: r.Error.Code, Message: clipText(r.Error.Message)}
		}
		data = r.Result
	} else if code, msg, ok := parseStatusBody(data); ok {
		return ev, false, &RPCError{Code: code, Message: msg}
	}
	if json.Unmarshal(data, &ev) != nil {
		return ev, false, nil
	}
	known := ev.Task != nil || ev.Message != nil || ev.StatusUpdate != nil || ev.ArtifactUpdate != nil
	return ev, known, nil
}

// final reports whether the stream ends after ev: a task or status that is terminal or interrupted, or the direct
// message a send is answered with (a stream's first event).
func final(ev a2awire.StreamResponse, first bool) bool {
	ended := func(s a2awire.TaskState) bool { return s.Terminal() || s.Interrupted() }
	switch {
	case ev.StatusUpdate != nil:
		return ended(ev.StatusUpdate.Status.State)
	case ev.Task != nil:
		return ended(ev.Task.Status.State)
	case ev.Message != nil:
		return first
	}
	return false
}

// GetTask reads a task, with at most historyLength messages of its history when set.
func (c *Client) GetTask(ctx context.Context, id string, historyLength *int32) (a2awire.Task, error) {
	if id == "" {
		return a2awire.Task{}, errors.New("a2aclient: GetTask needs a task id")
	}
	var out a2awire.Task
	var err error
	switch c.binding() {
	case a2awire.ProtocolJSONRPC:
		err = c.rpc(ctx, a2awire.MethodGetTask,
			a2awire.GetTaskRequest{Tenant: c.Interface.Tenant, ID: id, HistoryLength: historyLength}, &out)
	case a2awire.ProtocolHTTPJSON:
		var q url.Values
		if historyLength != nil {
			q = url.Values{"historyLength": {strconv.Itoa(int(*historyLength))}}
		}
		err = c.rest(ctx, http.MethodGet, taskPath(id, ""), q, nil, true, &out)
	default:
		err = c.unsupported()
	}
	return checkTask(out, err)
}

// CancelTask asks the agent to cancel a task and returns the task as the agent left it. A task the agent cannot
// cancel any more answers an error IsNotCancelable recognises.
func (c *Client) CancelTask(ctx context.Context, id string) (a2awire.Task, error) {
	if id == "" {
		return a2awire.Task{}, errors.New("a2aclient: CancelTask needs a task id")
	}
	var out a2awire.Task
	var err error
	switch c.binding() {
	case a2awire.ProtocolJSONRPC:
		err = c.rpc(ctx, a2awire.MethodCancelTask, a2awire.CancelTaskRequest{Tenant: c.Interface.Tenant, ID: id}, &out)
	case a2awire.ProtocolHTTPJSON:
		err = c.rest(ctx, http.MethodPost, taskPath(id, a2awire.SuffixCancel), nil, struct{}{}, true, &out)
	default:
		err = c.unsupported()
	}
	return checkTask(out, err)
}

func checkTask(t a2awire.Task, err error) (a2awire.Task, error) {
	if err != nil {
		return a2awire.Task{}, err
	}
	if t.ID == "" {
		return a2awire.Task{}, fmt.Errorf("%w: a task without an id", ErrInvalidResponse)
	}
	return t, nil
}

// GetExtendedAgentCard reads the card the agent shows an authenticated client, as raw JSON (a JSON object) for
// the caller's card checks.
func (c *Client) GetExtendedAgentCard(ctx context.Context) ([]byte, error) {
	var out json.RawMessage
	var err error
	switch c.binding() {
	case a2awire.ProtocolJSONRPC:
		err = c.rpc(ctx, a2awire.MethodGetExtendedAgentCard,
			a2awire.GetExtendedAgentCardRequest{Tenant: c.Interface.Tenant}, &out)
	case a2awire.ProtocolHTTPJSON:
		err = c.rest(ctx, http.MethodGet, a2awire.PathExtendedAgentCard, nil, nil, false, &out)
	default:
		err = c.unsupported()
	}
	if err != nil {
		return nil, err
	}
	if trimmed := bytes.TrimSpace(out); len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("%w: the extended agent card is not a JSON object", ErrInvalidResponse)
	}
	return bytes.Clone(out), nil
}

// rpc makes one JSON-RPC 2.0 call and decodes its result into out.
func (c *Client) rpc(ctx context.Context, method string, params, out any) error {
	id := c.newID()
	body, err := rpcBody(id, method, params)
	if err != nil {
		return err
	}
	req, err := c.newRequest(ctx, http.MethodPost, c.Interface.URL, mediaJSON, body, mediaJSON)
	if err != nil {
		return err
	}
	raw, err := c.unary(req, method == a2awire.MethodGetTask || method == a2awire.MethodCancelTask)
	if err != nil {
		return err
	}
	var r a2awire.JSONRPCResponse
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("%w: %s answered no JSON-RPC response", ErrInvalidResponse, method)
	}
	if r.Error != nil {
		return &RPCError{Code: r.Error.Code, Message: clipText(r.Error.Message), HTTPStatus: http.StatusOK}
	}
	var gotID string
	if json.Unmarshal(r.ID, &gotID) != nil || gotID != id {
		return fmt.Errorf("%w: %s answered another request's id", ErrInvalidResponse, method)
	}
	if len(r.Result) == 0 || string(r.Result) == "null" {
		return fmt.Errorf("%w: %s answered no result", ErrInvalidResponse, method)
	}
	if err := json.Unmarshal(r.Result, out); err != nil {
		return fmt.Errorf("%w: %s result: %v", ErrInvalidResponse, method, err)
	}
	return nil
}

func rpcBody(id, method string, params any) ([]byte, error) {
	p, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("a2aclient: %s params: %w", method, err)
	}
	rawID, _ := json.Marshal(id)
	return json.Marshal(a2awire.JSONRPCRequest{JSONRPC: a2awire.JSONRPCVersion, ID: rawID, Method: method, Params: p})
}

// rest makes one HTTP+JSON call (body nil for none) and decodes the answer into out.
func (c *Client) rest(ctx context.Context, method, path string, query url.Values, body any, taskScoped bool,
	out any) error {
	u, err := c.restURL(path, query)
	if err != nil {
		return err
	}
	var payload []byte
	contentType := ""
	if body != nil {
		if payload, err = json.Marshal(body); err != nil {
			return fmt.Errorf("a2aclient: %s body: %w", path, err)
		}
		contentType = a2awire.ContentType
	}
	req, err := c.newRequest(ctx, method, u, contentType, payload, a2awire.ContentType+", "+mediaJSON)
	if err != nil {
		return err
	}
	raw, err := c.unary(req, taskScoped)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrInvalidResponse, path, err)
	}
	return nil
}

// restURL is the interface URL, the tenant's path segment when the interface names one, then path and query.
func (c *Client) restURL(path string, query url.Values) (string, error) {
	base, err := url.Parse(c.Interface.URL)
	if err != nil || base.RawQuery != "" || base.Fragment != "" {
		return "", fmt.Errorf("a2aclient: interface URL %q cannot take HTTP+JSON paths", clipText(c.Interface.URL))
	}
	u := strings.TrimRight(c.Interface.URL, "/")
	if c.Interface.Tenant != "" {
		u += "/" + pathSegment(c.Interface.Tenant)
	}
	u += path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	return u, nil
}

// taskPath is /tasks/{id}{suffix}. The id is one escaped segment, its colons too, so an id never reads as a
// custom method (":cancel").
func taskPath(id, suffix string) string { return a2awire.PathTasks + pathSegment(id) + suffix }

func pathSegment(s string) string { return strings.ReplaceAll(url.PathEscape(s), ":", "%3A") }

// newRequest builds a request with the A2A version header, the content and accepted media types, and the
// credential. A credential for another origin fails the request before anything is sent.
func (c *Client) newRequest(ctx context.Context, method, rawURL, contentType string, body []byte,
	accept string) (*http.Request, error) {
	if c.HTTP == nil {
		return nil, errors.New("a2aclient: no HTTP client")
	}
	u, err := url.Parse(rawURL)
	if err != nil || Origin(u) == "" || u.User != nil {
		return nil, fmt.Errorf("a2aclient: interface URL is not an absolute http(s) URL without user info")
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, rd)
	if err != nil {
		return nil, fmt.Errorf("a2aclient: %s request: %w", method, err)
	}
	req.Header.Set(a2awire.VersionHeader, a2awire.Version)
	req.Header.Set("Accept", accept)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if c.Credential != nil {
		if err := c.Credential.Apply(ctx, req); err != nil {
			return nil, err
		}
	}
	return req, nil
}

// send sends req without following a redirect: a 3xx is ErrRedirect. A transport error names the URL without its
// query, where an API key may travel.
func (c *Client) send(req *http.Request) (*http.Response, error) {
	resp, err := noRedirects(c.HTTP).Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			redacted := *req.URL
			redacted.RawQuery, redacted.ForceQuery = "", false
			ue.URL = redacted.String()
		}
		return nil, err
	}
	if resp.StatusCode >= 300 && resp.StatusCode <= 399 {
		resp.Body.Close()
		return nil, fmt.Errorf("%w: HTTP %d", ErrRedirect, resp.StatusCode)
	}
	return resp, nil
}

// unary sends req and reads its 2xx body, at most MaxResponse bytes; a non-2xx answer is an *RPCError.
func (c *Client) unary(req *http.Request, taskScoped bool) ([]byte, error) {
	resp, err := c.send(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, statusError(resp, taskScoped)
	}
	if resp.ContentLength > MaxResponse {
		return nil, fmt.Errorf("%w: %d bytes announced", ErrResponseTooLarge, resp.ContentLength)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponse+1))
	if err != nil {
		return nil, fmt.Errorf("a2aclient: reading the response: %w", err)
	}
	if len(raw) > MaxResponse {
		return nil, fmt.Errorf("%w: over %d bytes", ErrResponseTooLarge, MaxResponse)
	}
	return raw, nil
}

// prepare fills what the protocol requires of a send and the caller may leave out.
func (c *Client) prepare(req a2awire.SendMessageRequest) a2awire.SendMessageRequest {
	if req.Message.MessageID == "" {
		req.Message.MessageID = c.newID()
	}
	if req.Message.Role == "" {
		req.Message.Role = a2awire.RoleUser
	}
	if req.Tenant == "" {
		req.Tenant = c.Interface.Tenant
	}
	return req
}

func (c *Client) newID() string {
	if c.NewID != nil {
		return c.NewID()
	}
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// binding is the interface's protocol binding in its canonical spelling ("" for one this client does not speak).
func (c *Client) binding() string {
	switch {
	case strings.EqualFold(c.Interface.ProtocolBinding, a2awire.ProtocolJSONRPC):
		return a2awire.ProtocolJSONRPC
	case strings.EqualFold(c.Interface.ProtocolBinding, a2awire.ProtocolHTTPJSON):
		return a2awire.ProtocolHTTPJSON
	}
	return ""
}

func (c *Client) unsupported() error {
	return fmt.Errorf("%w: %q", ErrUnsupportedBinding, clipText(c.Interface.ProtocolBinding))
}
