package assistantrt

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

type ControlTimeoutError struct {
	Stage string
	Wait  time.Duration
}

func (e *ControlTimeoutError) Error() string {
	return i18n.T(i18n.Default, "node-assistant-start."+e.Stage, i18n.Args{"wait": e.Wait.Round(100 * time.Millisecond).String()})
}

func (e *ControlTimeoutError) Unwrap() error { return context.DeadlineExceeded }

type ControlResponse struct {
	RequestID string          `json:"request_id"`
	Subtype   string          `json:"subtype"`
	Error     string          `json:"error"`
	Response  json.RawMessage `json:"response"` // what a request answers besides success (cancel_async_message's cancelled)
}

// ControlChannel correlates Claude stream-json requests with explicit acknowledgements.
type ControlChannel struct {
	mu      sync.Mutex
	next    uint64
	pending map[string]chan ControlResponse
}

type ControlTransport struct {
	Write      func([]byte) error
	Exited     <-chan struct{}
	Ready      <-chan struct{}
	Born       time.Time
	ShellReady func() bool
}

type ControlTimeouts struct {
	Response time.Duration
	Startup  time.Duration
}

// Request waits for the answer Claude gave, null when it gave none.
func (c *ControlChannel) Request(ctx context.Context, transport ControlTransport, timeouts ControlTimeouts, request map[string]any) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	started := time.Now()
	wait := timeouts.Response
	var ready <-chan struct{}
	if transport.Ready != nil && !transport.Born.IsZero() {
		// Do not wait for stdout before writing: some CLIs emit nothing until
		// they read a request. Stderr from shell plugins is never readiness.
		ready = transport.Ready
		wait = max(timeouts.Response, time.Until(transport.Born.Add(timeouts.Startup)))
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	stage := "control_write_timeout"
	timedOut := func() error {
		if ready != nil {
			shellReady := transport.ShellReady()
			stage = "shell_start_timeout"
			if shellReady {
				stage = "assistant_ready_timeout"
			}
		}
		return &ControlTimeoutError{Stage: stage, Wait: time.Since(started)}
	}
	result := make(chan ControlResponse, 1)
	c.mu.Lock()
	c.next++
	id := fmt.Sprintf("persona-%d", c.next)
	if c.pending == nil {
		c.pending = map[string]chan ControlResponse{}
	}
	c.pending[id] = result
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()
	line, _ := json.Marshal(map[string]any{"type": "control_request", "request_id": id, "request": request})
	// A child that stops reading stdin must not hold the settings RPC past its deadline.
	// The caller retires the process on transport failure, closing stdin and releasing this writer.
	written := make(chan error, 1)
	go func() { written <- transport.Write(line) }()
	for {
		select {
		case err := <-written:
			if err != nil {
				return nil, err
			}
			written = nil
			stage = "control_response_timeout"
		case response := <-result:
			if response.Subtype == "success" {
				return response.Response, nil
			}
			return nil, controlRefusal(response.Error)
		case <-ready:
			ready = nil
			// The assistant is now servicing its protocol. Give this request
			// the full normal response budget, regardless of shell startup time.
			timer.Reset(timeouts.Response)
		case <-timer.C:
			return nil, timedOut()
		case <-ctx.Done():
			// A shorter caller deadline must retain the phase and elapsed wait
			// too; assistantSend sees ctx.Err and never retries that deadline.
			if ctx.Err() == context.DeadlineExceeded {
				return nil, timedOut()
			}
			return nil, ctx.Err()
		case <-transport.Exited:
			return nil, io.EOF
		}
	}
}

func (c *ControlChannel) Receive(response ControlResponse) {
	if response.Subtype != "success" && response.Subtype != "error" {
		return
	}
	c.mu.Lock()
	result := c.pending[response.RequestID]
	delete(c.pending, response.RequestID)
	c.mu.Unlock()
	if result != nil {
		result <- response
	}
}

// Pending returns the number of outstanding requests, including a request still writing to stdin.
func (c *ControlChannel) Pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending)
}
