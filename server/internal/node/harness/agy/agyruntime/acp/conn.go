// Package acp is a client of the Agent Client Protocol: JSON-RPC 2.0 over
// newline-delimited JSON on a child agent's standard input and output.
package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
)

// JSON-RPC error codes the agent returns.
const (
	CodeAuthRequired   = -32000
	CodeNotFound       = -32002
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternal       = -32603
)

// maxLine bounds one frame. A replayed history can carry inline images.
const maxLine = 64 << 20

// ErrClosed reports a request that cannot complete because the agent exited
// or the connection was closed.
var ErrClosed = errors.New("acp: connection closed")

// ErrUnwritten is a closed connection that accepted no bytes of this frame.
var ErrUnwritten = fmt.Errorf("%w", ErrClosed)

// Error is a JSON-RPC error returned by the agent.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *Error) Error() string { return fmt.Sprintf("acp: %s (%d)", e.Message, e.Code) }

// IsCode reports an agent error with code.
func IsCode(err error, code int) bool {
	var failure *Error
	return errors.As(err, &failure) && failure.Code == code
}

// Handler receives what the agent sends on its own initiative. Notification
// runs on the reading goroutine in arrival order and must not block. Request
// runs on its own goroutine; its result or error is the reply.
type Handler interface {
	Notification(method string, params json.RawMessage)
	Request(ctx context.Context, method string, params json.RawMessage) (any, error)
	Malformed(line []byte)
}

type frame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

type reply struct {
	result json.RawMessage
	err    error
}

// Request tracks the native ID of a written request. A refusal withdraws
// the ID before later ACP frames can be attributed to a retry.
type Request struct{ id atomic.Pointer[string] }

func (r *Request) ID() string {
	if id := r.id.Load(); id != nil {
		return *id
	}
	return ""
}

type pendingCall struct {
	request  *Request
	done     chan reply
	observed func(json.RawMessage, error) error
}

// Conn is one client connection to an agent.
type Conn struct {
	handler Handler
	ctx     context.Context
	cancel  context.CancelFunc

	writeMu sync.Mutex
	w       io.Writer
	closer  io.Closer

	mu      sync.Mutex
	next    int64
	pending map[string]pendingCall
	err     error
	done    chan struct{}
}

// Start reads frames from r and writes requests to w until r ends or Close.
func Start(r io.Reader, w io.Writer, closer io.Closer, h Handler) *Conn {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Conn{handler: h, ctx: ctx, cancel: cancel, w: w, closer: closer, pending: make(map[string]pendingCall), done: make(chan struct{})}
	go c.read(r)
	return c
}

// Done closes when the connection ends; Err then reports why.
func (c *Conn) Done() <-chan struct{} { return c.done }

func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close ends the connection and fails every request still waiting.
func (c *Conn) Close() error {
	var err error
	if c.closer != nil {
		err = c.closer.Close()
	}
	c.finish(ErrClosed)
	return err
}

func (c *Conn) finish(err error) {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	pending := c.pending
	c.pending = nil
	close(c.done)
	c.mu.Unlock()
	c.cancel()
	for _, call := range pending {
		call.done <- reply{err: ErrClosed}
	}
}

// Call sends a request and decodes its result into out, which may be nil.
func (c *Conn) Call(ctx context.Context, method string, params, out any) error {
	result, err := c.call(ctx, method, params, nil, nil)
	if err != nil {
		return err
	}
	if out != nil && len(result) > 0 && !bytes.Equal(result, []byte("null")) {
		return json.Unmarshal(result, out)
	}
	return nil
}

// CallObserved applies a result or RPC error on the reader before it dispatches
// later notifications. Like Handler.Notification, observed must not block on
// the connection.
func (c *Conn) CallObserved(ctx context.Context, method string, params any, request *Request, observed func(json.RawMessage, error) error) error {
	_, err := c.call(ctx, method, params, request, observed)
	return err
}

func (c *Conn) call(ctx context.Context, method string, params any, request *Request, observed func(json.RawMessage, error) error) (json.RawMessage, error) {
	ch := make(chan reply, 1)
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return nil, ErrUnwritten
	}
	c.next++
	id := strconv.FormatInt(c.next, 10)
	c.pending[id] = pendingCall{request: request, done: ch, observed: observed}
	c.mu.Unlock()
	if err := c.write(frame{JSONRPC: "2.0", ID: json.RawMessage(id), Method: method, Params: encode(params)}); err != nil {
		c.forget(id)
		return nil, err
	}
	if request != nil {
		c.mu.Lock()
		if _, ok := c.pending[id]; ok {
			request.id.Store(&id)
		}
		c.mu.Unlock()
	}
	select {
	case r := <-ch:
		return r.result, r.err
	case <-ctx.Done():
		c.forget(id)
		return nil, ctx.Err()
	}
}

func (c *Conn) forget(id string) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

// Notify sends a notification, which has no reply.
func (c *Conn) Notify(method string, params any) error {
	if err := c.Err(); err != nil {
		return ErrClosed
	}
	return c.write(frame{JSONRPC: "2.0", Method: method, Params: encode(params)})
}

func encode(v any) json.RawMessage {
	if v == nil {
		return json.RawMessage("{}")
	}
	if raw, ok := v.(json.RawMessage); ok {
		return raw
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("{}")
	}
	return raw
}

func (c *Conn) write(f frame) error {
	line, err := json.Marshal(f)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.Err() != nil {
		return ErrUnwritten
	}
	if n, err := c.w.Write(append(line, '\n')); err != nil {
		c.finish(err)
		if n == 0 {
			return ErrUnwritten
		}
		return ErrClosed
	}
	return nil
}

func (c *Conn) read(r io.Reader) {
	reader := bufio.NewReaderSize(r, 64<<10)
	var err error
	for {
		var line []byte
		line, err = readLine(reader)
		if len(line) > 0 {
			c.dispatch(line)
		}
		if err != nil {
			break
		}
	}
	if errors.Is(err, io.EOF) {
		err = ErrClosed
	}
	c.finish(err)
}

func readLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(line)+len(chunk) > maxLine {
			// Drop the oversized frame through its end of line.
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = r.ReadSlice('\n')
			}
			return []byte("\x00oversized"), err
		}
		line = append(line, chunk...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return bytes.TrimSpace(line), err
		}
	}
}

func (c *Conn) dispatch(line []byte) {
	var f frame
	// A login shell can print banners before the agent starts.
	if line[0] != '{' || json.Unmarshal(line, &f) != nil {
		c.handler.Malformed(line)
		return
	}
	switch {
	case f.Method != "" && len(f.ID) > 0:
		go c.serve(f)
	case f.Method != "":
		c.handler.Notification(f.Method, f.Params)
	case len(f.ID) > 0:
		c.mu.Lock()
		id := string(f.ID)
		call, ok := c.pending[id]
		delete(c.pending, id)
		if call.request != nil {
			if f.Error != nil {
				call.request.id.Store(nil)
			} else {
				call.request.id.Store(&id)
			}
		}
		c.mu.Unlock()
		if !ok {
			return
		}
		r := reply{result: f.Result}
		if f.Error != nil {
			r.err = f.Error
		}
		if call.observed != nil {
			r.err = call.observed(f.Result, r.err)
		}
		call.done <- r
	default:
		c.handler.Malformed(line)
	}
}

func (c *Conn) serve(f frame) {
	result, err := c.handler.Request(c.ctx, f.Method, f.Params)
	answer := frame{JSONRPC: "2.0", ID: f.ID}
	if err != nil {
		var failure *Error
		if !errors.As(err, &failure) {
			failure = &Error{Code: CodeInternal, Message: err.Error()}
		}
		answer.Error = failure
	} else {
		answer.Result = encode(result)
		if result == nil {
			answer.Result = json.RawMessage("null")
		}
	}
	_ = c.write(answer)
}
