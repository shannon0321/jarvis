package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func serveMCP(t *testing.T, serve func(http.ResponseWriter, *http.Request, message)) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			serve(w, r, message{Method: "delete"})
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		m, err := decode(body)
		if err != nil {
			t.Errorf("decode client message: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		serve(w, r, m)
	}))
	t.Cleanup(server.Close)
	return server
}

func jsonResult(w http.ResponseWriter, id json.RawMessage, body string) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, id, body)
}

func initializeHTTP(t *testing.T, srv *httptest.Server, headers http.Header) *Client {
	t.Helper()
	c, err := NewHTTP(srv.URL, headers, srv.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	if _, err := c.Initialize(t.Context(), demoClient); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestHTTPNegotiatesSessionHeadersAcrossJSONRequestsAndClose(t *testing.T) {
	t.Parallel()
	var deleted atomic.Int32
	srv := serveMCP(t, func(w http.ResponseWriter, r *http.Request, m message) {
		if r.Header.Get("X-Demo") != "demo" || r.Header.Get("Accept") != "application/json, text/event-stream" {
			t.Error("missing caller or protocol headers")
		}
		if m.Method == "initialize" {
			if r.Header.Get(sessionHeader) != "" || r.Header.Get(versionHeader) != "" {
				t.Error("initialize sent session headers")
			}
			w.Header().Set(sessionHeader, "demo-session")
			jsonResult(w, m.ID, demoInitialize)
			return
		}
		if r.Header.Get(sessionHeader) != "demo-session" || r.Header.Get(versionHeader) != "2025-06-18" {
			t.Error("negotiated session headers were omitted")
		}
		switch m.Method {
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			jsonResult(w, m.ID, `{"tools":[{"name":"demo","inputSchema":{"type":"object"}}]}`)
		case "tools/call":
			jsonResult(w, m.ID, `{"content":[{"type":"text","text":"demo"}]}`)
		case "delete":
			deleted.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %q", m.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	headers := http.Header{}
	headers.Set("X-Demo", "demo")
	headers.Set(sessionHeader, "demo-untrusted")
	headers.Set(versionHeader, "demo-untrusted")
	c := initializeHTTP(t, srv, headers)
	headers.Set("X-Demo", "demo-updated")
	tools, err := c.ListTools(t.Context())
	if err != nil || len(tools) != 1 || tools[0].Name != "demo" {
		t.Fatalf("list tools: %+v, %v", tools, err)
	}
	result, err := c.CallTool(t.Context(), "demo", nil, nil)
	if err != nil || len(result.Content) != 1 || string(result.Content[0]) != `{"type":"text","text":"demo"}` {
		t.Fatalf("call: %+v, %v", result, err)
	}
	if err := c.Close(); err != nil || deleted.Load() != 1 {
		t.Fatalf("close: %v, deletes = %d", err, deleted.Load())
	}
	if _, err := c.CallTool(t.Context(), "demo", nil, nil); !errors.Is(err, ErrClosed) || errors.Is(err, ErrAmbiguousOutcome) {
		t.Fatalf("call after close: %v", err)
	}
}

func TestHTTPStreamForwardsProgressAndRefusesUpstreamRequests(t *testing.T) {
	t.Parallel()
	refused := make(chan struct{}, 1)
	srv := serveMCP(t, func(w http.ResponseWriter, r *http.Request, m message) {
		switch m.Method {
		case "initialize":
			jsonResult(w, m.ID, demoInitialize)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			fmt.Fprint(w, "\ufeff: demo\r\nid: demo-stream\r\ndata:\r\n\r\n")
			fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\rdata: \"method\":\"notifications/progress\",\"params\":{\"progressToken\":%s,\"progress\":2,\"total\":3}}\r\r", m.ID)
			fmt.Fprint(w, "data: {\"jsonrpc\":\"2.0\",\"id\":\"demo-remote\",\"method\":\"sampling/createMessage\"}\n\n")
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Error(err)
				return
			}
			select {
			case <-refused:
			case <-r.Context().Done():
				return
			}
			fmt.Fprintf(w, "event: message\rdata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[],\"structuredContent\":{\"demo\":true}}}\r\r", m.ID)
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		case "":
			if string(m.ID) != `"demo-remote"` || m.Error == nil || m.Error.Code != -32601 {
				t.Errorf("unexpected refusal: %+v", m)
			}
			refused <- struct{}{}
			w.WriteHeader(http.StatusAccepted)
		default:
			t.Errorf("unexpected %q", m.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	c := initializeHTTP(t, srv, nil)
	var updates []Progress
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	result, err := c.CallTool(ctx, "demo", nil, func(update Progress) { updates = append(updates, update) })
	if err != nil || string(result.StructuredContent) != `{"demo":true}` || len(updates) != 1 || updates[0].Progress != 2 || updates[0].Total == nil || *updates[0].Total != 3 {
		t.Fatalf("SSE result: %+v, progress %+v, error %v", result, updates, err)
	}
}

func TestHTTPRejectsTheVersionBeforeStreamableHTTP(t *testing.T) {
	t.Parallel()
	srv := serveMCP(t, func(w http.ResponseWriter, _ *http.Request, m message) {
		if m.Method != "initialize" {
			t.Errorf("unexpected %q", m.Method)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		jsonResult(w, m.ID, strings.Replace(demoInitialize, "2025-06-18", "2024-11-05", 1))
	})
	c, err := NewHTTP(srv.URL, nil, srv.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if _, err := c.Initialize(t.Context(), demoClient); !errors.Is(err, ErrProtocol) {
		t.Fatalf("expected unsupported protocol version, got %v", err)
	}
}

func TestHTTPRejectsUserinfoAndDoesNotFollowRedirects(t *testing.T) {
	t.Parallel()
	if _, err := NewHTTP("https://demo:demo@example.com/mcp", nil, nil); err == nil || strings.Contains(err.Error(), "demo") {
		t.Fatalf("userinfo validation: %v", err)
	}
	var original, redirected atomic.Int32
	srv := serveMCP(t, func(w http.ResponseWriter, r *http.Request, m message) {
		if r.URL.Path == "/redirected" {
			redirected.Add(1)
			w.WriteHeader(http.StatusAccepted)
			return
		}
		switch m.Method {
		case "initialize":
			jsonResult(w, m.ID, demoInitialize)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			original.Add(1)
			http.Redirect(w, r, "/redirected", http.StatusSeeOther)
		}
	})
	c := initializeHTTP(t, srv, nil)
	var status *HTTPError
	_, err := c.CallTool(t.Context(), "demo", nil, nil)
	if !errors.As(err, &status) || status.StatusCode != http.StatusSeeOther || original.Load() != 1 || redirected.Load() != 0 {
		t.Fatalf("redirect: %v, original = %d, redirected = %d", err, original.Load(), redirected.Load())
	}
}

func TestHTTPBoundsBodiesAndDistinguishesRPCErrorFromDisconnect(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name string
		send func(http.ResponseWriter, message)
		want error
	}{
		{"oversized JSON", func(w http.ResponseWriter, _ message) {
			w.Header().Set("Content-Type", "application/json")
			_ = http.NewResponseController(w).Flush()
			io.WriteString(w, strings.Repeat(" ", maxFrameBytes+1))
		}, ErrLimit},
		{"oversized SSE event", func(w http.ResponseWriter, _ message) {
			w.Header().Set("Content-Type", "text/event-stream")
			line := "data: " + strings.Repeat(" ", 4096) + "\n"
			for range maxFrameBytes/4096 + 1 {
				if _, err := io.WriteString(w, line); err != nil {
					return
				}
			}
			io.WriteString(w, "\n")
		}, ErrLimit},
		{"disconnect before result", func(w http.ResponseWriter, m message) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progressToken\":%s,\"progress\":1}}\n\n", m.ID)
		}, io.EOF},
		{"RPC error", func(w http.ResponseWriter, m message) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"demo"}}`, m.ID)
		}, nil},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			srv := serveMCP(t, func(w http.ResponseWriter, _ *http.Request, m message) {
				switch m.Method {
				case "initialize":
					jsonResult(w, m.ID, demoInitialize)
				case "notifications/initialized":
					w.WriteHeader(http.StatusAccepted)
				case "tools/call":
					calls.Add(1)
					scenario.send(w, m)
				}
			})
			c := initializeHTTP(t, srv, nil)
			_, err := c.CallTool(t.Context(), "demo", nil, nil)
			if scenario.want != nil {
				if !errors.Is(err, scenario.want) || !errors.Is(err, ErrAmbiguousOutcome) {
					t.Fatalf("expected ambiguous %v, got %v", scenario.want, err)
				}
			} else {
				var rpcErr *RPCError
				if !errors.As(err, &rpcErr) || rpcErr.Code != -32602 || errors.Is(err, ErrAmbiguousOutcome) {
					t.Fatalf("expected confirmed JSON-RPC error, got %v", err)
				}
			}
			if n := calls.Load(); n != 1 {
				t.Fatalf("call was dispatched %d times", n)
			}
		})
	}
}

type signalledDeadline struct{ context.Context }

func (d signalledDeadline) Err() error {
	if d.Context.Err() != nil {
		return context.DeadlineExceeded
	}
	return nil
}

func TestHTTPCancellationPostsTheRequestIDAfterTheCallEnds(t *testing.T) {
	t.Parallel()
	for _, deadline := range []bool{false, true} {
		t.Run(fmt.Sprintf("deadline=%t", deadline), func(t *testing.T) {
			t.Parallel()
			started, cancelled := make(chan string, 1), make(chan string, 1)
			srv := serveMCP(t, func(w http.ResponseWriter, r *http.Request, m message) {
				switch m.Method {
				case "initialize":
					jsonResult(w, m.ID, demoInitialize)
				case "notifications/initialized":
					w.WriteHeader(http.StatusAccepted)
				case "tools/call":
					w.Header().Set("Content-Type", "text/event-stream")
					_ = http.NewResponseController(w).Flush()
					started <- string(m.ID)
					<-r.Context().Done()
				case "notifications/cancelled":
					cancelled <- string(m.Params)
					w.WriteHeader(http.StatusAccepted)
				}
			})
			c := initializeHTTP(t, srv, nil)
			var ctx context.Context
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			want := context.Canceled
			if deadline {
				ctx = signalledDeadline{ctx}
				want = context.DeadlineExceeded
			}
			call := async(func() (ToolResult, error) { return c.CallTool(ctx, "demo", nil, nil) })
			id := <-started
			cancel()
			if got := <-call; !errors.Is(got.err, want) || !errors.Is(got.err, ErrAmbiguousOutcome) {
				t.Fatalf("cancelled call: %+v", got)
			}
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			select {
			case params := <-cancelled:
				if params != `{"requestId":`+id+"}" {
					t.Fatalf("cancellation: %s", params)
				}
			default:
				t.Fatal("missing cancellation notification")
			}
		})
	}
}
