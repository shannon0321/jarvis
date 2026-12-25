package mcpclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

const demoInitialize = `{"protocolVersion":"2025-06-18","serverInfo":{"name":"demo","version":"1"},"capabilities":{"tools":{"listChanged":true}}}`

var demoClient = Implementation{Name: "demo", Version: "1"}

type pipeEnd struct {
	*io.PipeReader
	*io.PipeWriter
	closes atomic.Int32
}

func (p *pipeEnd) Close() error {
	p.closes.Add(1)
	return errors.Join(p.PipeReader.Close(), p.PipeWriter.Close())
}

type peer struct {
	t *testing.T
	*pipeEnd
	scanner *bufio.Scanner
}

func stdioPair(t *testing.T) (*Client, *peer, *pipeEnd) {
	t.Helper()
	clientRead, peerWrite := io.Pipe()
	peerRead, clientWrite := io.Pipe()
	conn := &pipeEnd{PipeReader: clientRead, PipeWriter: clientWrite}
	other := &peer{t: t, pipeEnd: &pipeEnd{PipeReader: peerRead, PipeWriter: peerWrite}, scanner: newFrameScanner(peerRead)}
	client := NewStdio(conn)
	t.Cleanup(func() {
		_ = other.Close()
		if err := client.Close(); err != nil || conn.closes.Load() != 1 {
			t.Errorf("client teardown: %v, closes = %d", err, conn.closes.Load())
		}
	})
	return client, other, conn
}

func (p *peer) recv(method string) message {
	p.t.Helper()
	if !p.scanner.Scan() {
		p.t.Fatalf("waiting for %q: %v", method, scannerEnd(p.scanner))
	}
	m, err := decode(p.scanner.Bytes())
	if err != nil || m.Method != method {
		p.t.Fatalf("received method %q while waiting for %q: %v", m.Method, method, err)
	}
	return m
}

func (p *peer) send(line string) {
	p.t.Helper()
	if _, err := io.WriteString(p, line+"\n"); err != nil {
		p.t.Fatal(err)
	}
}

func (p *peer) result(id json.RawMessage, body string) {
	p.t.Helper()
	p.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, id, body))
}

type outcome[T any] struct {
	value T
	err   error
}

func async[T any](call func() (T, error)) <-chan outcome[T] {
	ch := make(chan outcome[T], 1)
	go func() {
		value, err := call()
		ch <- outcome[T]{value, err}
	}()
	return ch
}

func initializeStdio(t *testing.T, c *Client, p *peer) {
	t.Helper()
	result := async(func() (ServerInfo, error) { return c.Initialize(t.Context(), demoClient) })
	init := p.recv("initialize")
	var params struct {
		Capabilities map[string]any `json:"capabilities"`
		Version      string         `json:"protocolVersion"`
	}
	if err := json.Unmarshal(init.Params, &params); err != nil || params.Capabilities == nil || len(params.Capabilities) != 0 || params.Version != protocolVersion {
		t.Fatalf("unexpected initialize params: %s", init.Params)
	}
	p.result(init.ID, demoInitialize)
	p.recv("notifications/initialized")
	info := <-result
	if info.err != nil || info.value.ProtocolVersion != "2025-06-18" || info.value.Capabilities.Tools == nil || !info.value.Capabilities.Tools.ListChanged {
		t.Fatalf("initialize: %+v", info)
	}
}

func TestStdioNegotiatesThe20241105ProtocolVersion(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c, p, _ := stdioPair(t)
		initialized := async(func() (ServerInfo, error) { return c.Initialize(t.Context(), demoClient) })
		req := p.recv("initialize")
		p.result(req.ID, strings.Replace(demoInitialize, "2025-06-18", "2024-11-05", 1))
		p.recv("notifications/initialized")
		if got := <-initialized; got.err != nil || got.value.ProtocolVersion != "2024-11-05" {
			t.Fatalf("initialize stdio: %+v", got)
		}
		call := async(func() (ToolResult, error) { return c.CallTool(t.Context(), "demo", nil, nil) })
		req = p.recv("tools/call")
		p.result(req.ID, `{"content":[{"type":"text","text":"demo"}]}`)
		if got := <-call; got.err != nil || len(got.value.Content) != 1 {
			t.Fatalf("call after initialize: %+v", got)
		}
	})
}

func TestStdioPaginatesAndBoundsTheCompleteCatalog(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c, p, _ := stdioPair(t)
		initializeStdio(t, c, p)

		list := async(func() ([]Tool, error) { return c.ListTools(t.Context()) })
		page := p.recv("tools/list")
		description := strings.Repeat("a", maxDescriptionBytes-1) + "\u754c"
		largeTool := Tool{Name: "demo", Description: description, InputSchema: json.RawMessage(`{"type":"object","description":"` + strings.Repeat("a", maxSchemaBytes) + `"}`)}
		raw, err := json.Marshal(largeTool)
		if err != nil {
			t.Fatal(err)
		}
		p.result(page.ID, `{"tools":[`+string(raw)+`],"nextCursor":"demo-page"}`)
		page = p.recv("tools/list")
		if string(page.Params) != `{"cursor":"demo-page"}` {
			t.Fatalf("unexpected list cursor: %s", page.Params)
		}
		regularTool := `{"name":"demo_next","inputSchema":{"type":"object"}}`
		p.result(page.ID, `{"tools":[`+regularTool+`]}`)
		got := <-list
		if got.err != nil || len(got.value) != 2 || got.value[0].Description != description[:maxDescriptionBytes-1] ||
			string(got.value[0].InputSchema) != oversizedSchema || string(got.value[1].InputSchema) != `{"type":"object"}` {
			t.Fatalf("unexpected bounded catalog: %d tools, %v", len(got.value), got.err)
		}

		list = async(func() ([]Tool, error) { return c.ListTools(t.Context()) })
		page = p.recv("tools/list")
		p.result(page.ID, `{"tools":[`+strings.Repeat(regularTool+",", maxTools-1)+regularTool+`],"nextCursor":"demo-page"}`)
		page = p.recv("tools/list")
		p.result(page.ID, `{"tools":[`+regularTool+`]}`)
		if got := <-list; !errors.Is(got.err, ErrLimit) || got.value != nil {
			t.Fatalf("catalog overflow: %d tools, %v", len(got.value), got.err)
		}
	})
}

func TestStdioRoutesConcurrentCallsAndRefusesUpstreamRequests(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c, p, _ := stdioPair(t)
		initializeStdio(t, c, p)

		var updates []Progress
		first := async(func() (ToolResult, error) {
			return c.CallTool(t.Context(), "demo_first", nil, func(update Progress) { updates = append(updates, update) })
		})
		a := p.recv("tools/call")
		if !strings.Contains(string(a.Params), `"progressToken":`+string(a.ID)) {
			t.Fatalf("missing progress token: %s", a.Params)
		}
		second := async(func() (ToolResult, error) {
			return c.CallTool(t.Context(), "demo_second", json.RawMessage(`{"count":9007199254740993}`), nil)
		})
		b := p.recv("tools/call")
		if !strings.Contains(string(b.Params), "9007199254740993") || string(a.ID) == string(b.ID) {
			t.Fatalf("call arguments or IDs changed: %s %s", a.ID, b.Params)
		}

		for _, method := range []string{"elicitation/create", "sampling/createMessage", "roots/list", "ping"} {
			p.send(fmt.Sprintf(`{"jsonrpc":"2.0","method":%q,"id":"demo-server"}`, method))
			reply := p.recv("")
			if string(reply.ID) != `"demo-server"` {
				t.Fatalf("refusal ID: %s", reply.ID)
			}
			if method == "ping" {
				if string(reply.Result) != "{}" {
					t.Fatalf("ping reply: %s", reply.Result)
				}
			} else if reply.Error == nil || reply.Error.Code != -32601 {
				t.Fatalf("%s was accepted: %+v", method, reply)
			}
		}

		p.send(fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":%s,"progress":1,"total":2,"message":"demo"}}`, a.ID))
		p.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"demo"}}`, b.ID))
		p.result(a.ID, `{"content":[{"type":"text","text":"demo-first"}],"structuredContent":{"demo":true}}`)
		if got := <-first; got.err != nil || string(got.value.StructuredContent) != `{"demo":true}` || len(updates) != 1 || updates[0].Progress != 1 {
			t.Fatalf("first reply: %+v, progress %v", got, updates)
		}
		var rpcErr *RPCError
		if got := <-second; !errors.As(got.err, &rpcErr) || rpcErr.Code != -32602 || errors.Is(got.err, ErrAmbiguousOutcome) {
			t.Fatalf("second reply: %+v", got)
		}
	})
}

func TestStdioCancelsTimedOutCallAndDiscardsItsLateReply(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c, p, _ := stdioPair(t)
		initializeStdio(t, c, p)

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		call := async(func() (ToolResult, error) { return c.CallTool(ctx, "demo_slow", nil, nil) })
		request := p.recv("tools/call")
		cancelled := p.recv("notifications/cancelled")
		if string(cancelled.Params) != `{"requestId":`+string(request.ID)+"}" {
			t.Fatalf("cancellation: %s", cancelled.Params)
		}
		if got := <-call; !errors.Is(got.err, context.DeadlineExceeded) || !errors.Is(got.err, ErrAmbiguousOutcome) {
			t.Fatalf("call deadline: %+v", got)
		}
		p.result(request.ID, `{"content":[{"type":"text","text":"demo-late"}]}`)
		next := async(func() (ToolResult, error) { return c.CallTool(t.Context(), "demo_next", nil, nil) })
		request = p.recv("tools/call")
		p.result(request.ID, `{"content":[],"isError":true}`)
		if got := <-next; got.err != nil || !got.value.IsError {
			t.Fatalf("subsequent call: %+v", got)
		}
	})
}

func TestStdioProgressBurstLeavesOtherCallsUsable(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c, p, _ := stdioPair(t)
		initializeStdio(t, c, p)

		entered, release := make(chan struct{}), make(chan struct{})
		var updates []float64
		chatty := async(func() (ToolResult, error) {
			return c.CallTool(t.Context(), "demo_chatty", nil, func(update Progress) {
				if update.Progress == 1 {
					close(entered)
					<-release
				}
				updates = append(updates, update.Progress)
			})
		})
		chattyReq := p.recv("tools/call")
		sendProgress := func(n int) {
			p.send(fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":%s,"progress":%d}}`, chattyReq.ID, n))
		}
		last := stdioQueueSize + 5
		func() {
			defer close(release)
			sendProgress(1)
			<-entered
			other := async(func() (ToolResult, error) { return c.CallTool(t.Context(), "demo_other", nil, nil) })
			otherReq := p.recv("tools/call")
			for n := 2; n <= last; n++ {
				sendProgress(n)
			}
			p.result(otherReq.ID, `{"content":[]}`)
			if got := <-other; got.err != nil {
				t.Fatalf("concurrent call was interrupted: %+v", got)
			}
			p.result(chattyReq.ID, `{"content":[]}`)
		}()
		if got := <-chatty; got.err != nil || len(updates) != stdioQueueSize+1 || updates[len(updates)-1] != float64(last) {
			t.Fatalf("chatty call: %+v, progress %v", got, updates)
		}
	})
}

func TestStdioDisconnectSettlesPendingCallsAndClosesOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c, p, conn := stdioPair(t)
		initializeStdio(t, c, p)
		call := func() (ToolResult, error) { return c.CallTool(t.Context(), "demo", nil, nil) }
		a, b := async(call), async(call)
		p.recv("tools/call")
		p.recv("tools/call")
		_ = p.PipeWriter.Close()
		for _, result := range []<-chan outcome[ToolResult]{a, b} {
			if got := <-result; !errors.Is(got.err, io.EOF) || !errors.Is(got.err, ErrAmbiguousOutcome) {
				t.Fatalf("disconnect: %+v", got)
			}
		}
		if _, err := call(); !errors.Is(err, io.EOF) || errors.Is(err, ErrAmbiguousOutcome) {
			t.Fatalf("call after disconnect: %v", err)
		}
		if err := c.Close(); err != nil || conn.closes.Load() != 1 {
			t.Fatalf("close: %v, closes = %d", err, conn.closes.Load())
		}
	})
}

func TestStdioBlockedWriteReleasesTheTransportOnDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c, p, conn := stdioPair(t)
		initializeStdio(t, c, p)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		// The peer deliberately leaves stdin unread.
		_, err := c.CallTool(ctx, "demo", nil, nil)
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrAmbiguousOutcome) {
			t.Fatalf("blocked write: %v", err)
		}
		if err := c.Close(); err != nil || conn.closes.Load() != 1 {
			t.Fatalf("blocked write teardown: %v, closes = %d", err, conn.closes.Load())
		}
	})
}

func TestStdioRejectsAnOversizedFrameDuringACall(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c, p, _ := stdioPair(t)
		initializeStdio(t, c, p)
		call := async(func() (ToolResult, error) { return c.CallTool(t.Context(), "demo", nil, nil) })
		p.recv("tools/call")
		_, _ = io.WriteString(p, strings.Repeat(" ", maxFrameBytes+2)+"\n")
		if got := <-call; !errors.Is(got.err, ErrLimit) || !errors.Is(got.err, ErrAmbiguousOutcome) {
			t.Fatalf("oversized frame: %+v", got)
		}
	})
}

type completedWrite struct {
	cancel context.CancelFunc
	closed atomic.Bool
}

func (w *completedWrite) Read([]byte) (int, error) { return 0, io.EOF }
func (w *completedWrite) Write(data []byte) (int, error) {
	if w.cancel != nil {
		w.cancel()
		w.cancel = nil
	}
	return len(data), nil
}
func (w *completedWrite) Close() error { w.closed.Store(true); return nil }

func TestStdioCancellationQueuedAsWriteCompletesDoesNotCloseConnection(t *testing.T) {
	// Cancellation launches the callback while Write is returning. One processor
	// keeps the completed Write and its caller together before that runnable callback.
	previous := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(previous)
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		conn := &completedWrite{cancel: cancel}
		s := &stdioTransport{conn: conn, done: make(chan struct{})}
		if res := s.writeFrame(ctx, []byte("{}")); res.err != nil || !res.started {
			t.Fatalf("completed write: %+v", res)
		}
		synctest.Wait()
		if conn.closed.Load() {
			t.Fatal("queued cancellation closed the connection after the write completed")
		}
		if res := s.writeFrame(t.Context(), []byte("{}")); res.err != nil || !res.started {
			t.Fatalf("next write: %+v", res)
		}
	})
}
