package knowledgemcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/knowledge"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

const maxMessage = assistantwire.KnowledgeMCPMaxBody

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}
type response struct {
	JSONRPC       string          `json:"jsonrpc"`
	ID            json.RawMessage `json:"id"`
	Result        any             `json:"result,omitempty"`
	Error         *rpcError       `json:"error,omitempty"`
	searchOutcome string
}

func supported(version string) bool {
	switch version {
	case "2025-03-26", "2025-06-18", "2025-11-25":
		return true
	}
	return false
}

func (s *Server) respond(ctx context.Context, data []byte) *response {
	var r request
	out := &response{JSONRPC: "2.0"}
	fail := func(code int, message string) *response { out.Error = &rpcError{code, message}; return out }
	if !json.Valid(data) {
		return fail(-32700, "Parse error")
	}
	if json.Unmarshal(data, &r) != nil || r.JSONRPC != "2.0" || r.Method == "" {
		return fail(-32600, "Invalid request")
	}
	if r.ID == nil {
		if strings.HasPrefix(r.Method, "notifications/") {
			return nil
		}
		return fail(-32600, "Request id required")
	}
	var id any
	if json.Unmarshal(r.ID, &id) != nil {
		return fail(-32600, "Invalid id")
	}
	switch id.(type) {
	case float64, string:
	default:
		return fail(-32600, "Invalid id")
	}
	out.ID = r.ID
	switch r.Method {
	case "initialize":
		var params struct {
			Version string `json:"protocolVersion"`
		}
		if json.Unmarshal(r.Params, &params) != nil || params.Version == "" {
			return fail(-32602, "Missing protocolVersion")
		}
		if !supported(params.Version) {
			params.Version = "2025-11-25"
		}
		out.Result = map[string]any{"protocolVersion": params.Version, "capabilities": map[string]any{"tools": struct{}{}}, "serverInfo": map[string]string{"name": "persona-knowledge", "version": "1.0.0"}}
	case "ping":
		out.Result = struct{}{}
	case "tools/list":
		out.Result = map[string]any{"tools": tools()}
	case "tools/call":
		var call struct {
			Name      string
			Arguments json.RawMessage
		}
		if json.Unmarshal(r.Params, &call) != nil || !slices.Contains(prompts.KnowledgeTools, call.Name) {
			return fail(-32602, "Unknown knowledge tool")
		}
		result, err := s.Call(ctx, call.Name, call.Arguments)
		if call.Name == "knowledge_search" {
			out.searchOutcome = searchOutcome(result, err)
		}
		text, failed := resultText(result, err)
		out.Result = map[string]any{"isError": failed, "content": []map[string]string{{"type": "text", "text": text}}}
	default:
		return fail(-32601, "Method not found")
	}
	return out
}

func searchOutcome(result any, err error) string {
	switch {
	case err == nil:
		return strconv.Itoa(result.(knowledge.Results).Focus.ResultCount)
	case errors.Is(err, errInvalidToolArguments), errors.Is(err, errSearchLimit):
		return "invalid_arguments"
	case errors.Is(err, knowledge.ErrBusy):
		return "busy"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		return "search_failed"
	}
}

// ServeHTTP implements stateless Streamable HTTP with one JSON reply per
// request. Machine clients omit Origin. Browser origins are not accepted.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if len(r.Header.Values("Origin")) != 0 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if version := r.Header.Get("MCP-Protocol-Version"); version != "" && !supported(version) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMessage))
	if err != nil {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	reply := s.respond(r.Context(), data)
	if reply == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if reply.searchOutcome != "" {
		w.Header().Set(assistantwire.KnowledgeSearchOutcomeHeader, reply.searchOutcome)
	}
	w.Header().Set("Content-Type", "application/json")
	if reply.Error != nil && reply.ID == nil {
		w.WriteHeader(http.StatusBadRequest)
	}
	_ = json.NewEncoder(w).Encode(reply)
}

// ServeStdio answers requests from in until it closes. Tool calls run on their own, so that a
// notifications/cancelled reaches the call it names while it runs; a cancelled call gets no reply.
func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	lines := bufio.NewScanner(in)
	lines.Buffer(nil, maxMessage)
	enc := json.NewEncoder(out)
	var (
		mu      sync.Mutex // enc, running, failed
		running = map[string]context.CancelFunc{}
		failed  error
		calls   sync.WaitGroup
	)
	answer := func(ctx context.Context, reply *response) {
		mu.Lock()
		defer mu.Unlock()
		if reply != nil && ctx.Err() == nil && failed == nil {
			failed = enc.Encode(reply)
		}
	}
	broken := func() error {
		mu.Lock()
		defer mu.Unlock()
		return failed
	}
	defer calls.Wait()
	for lines.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		data := bytes.Clone(lines.Bytes())
		var message struct {
			ID     json.RawMessage
			Method string
			Params struct {
				RequestID json.RawMessage `json:"requestId"`
			}
		}
		_ = json.Unmarshal(data, &message)
		switch {
		case message.Method == "notifications/cancelled":
			mu.Lock()
			if cancel := running[string(message.Params.RequestID)]; cancel != nil {
				cancel()
			}
			mu.Unlock()
		case message.Method == "tools/call" && message.ID != nil:
			key := string(message.ID)
			call, cancel := context.WithCancel(ctx)
			mu.Lock()
			running[key] = cancel
			mu.Unlock()
			calls.Go(func() {
				defer cancel()
				answer(call, s.respond(call, data))
				mu.Lock()
				delete(running, key)
				mu.Unlock()
			})
		default:
			answer(ctx, s.respond(ctx, data))
		}
		if err := broken(); err != nil {
			return err
		}
	}
	calls.Wait()
	return errors.Join(broken(), lines.Err())
}
