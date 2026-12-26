package mcpscript

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/mcpclient"
	"github.com/shannon0321/jarvis/server/internal/redact"
)

type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		ProtocolVersion string          `json:"protocolVersion"`
		RequestID       json.RawMessage `json:"requestId"`
		Name            string          `json:"name"`
		Arguments       json.RawMessage `json:"arguments"`
	} `json:"params"`
}

func serve(ctx context.Context, in io.ReadCloser, out io.Writer, tools []mcpclient.Tool, run execute) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	unblock := context.AfterFunc(ctx, func() { _ = in.Close() })
	defer unblock()
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 4096), 1<<20)
	enc := json.NewEncoder(out)
	var mu sync.Mutex
	var workers sync.WaitGroup
	pending := map[string]context.CancelFunc{}
	var writeErr error
	reply := func(id json.RawMessage, result any, rpcErr *mcpclient.RPCError) {
		if id == nil {
			id = json.RawMessage("null")
		}
		message := map[string]any{"jsonrpc": "2.0", "id": id}
		if rpcErr != nil {
			message["error"] = rpcErr
		} else {
			message["result"] = result
		}
		if writeErr == nil {
			writeErr = enc.Encode(message)
			if writeErr != nil {
				stop()
			}
		}
	}
	for lines.Scan() {
		var q request
		mu.Lock()
		if json.Unmarshal(lines.Bytes(), &q) != nil {
			reply(nil, nil, &mcpclient.RPCError{Code: -32700, Message: "invalid JSON-RPC request"})
		} else if len(q.ID) == 0 {
			if q.Method == "notifications/cancelled" {
				if cancel := pending[string(q.Params.RequestID)]; cancel != nil {
					cancel()
				}
			}
		} else {
			switch q.Method {
			case "initialize":
				version := q.Params.ProtocolVersion
				switch version {
				case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25":
				default:
					version = "2025-11-25"
				}
				reply(q.ID, map[string]any{"protocolVersion": version, "serverInfo": mcpclient.Implementation{Name: "persona-mcp-script", Version: "1"},
					"capabilities": map[string]any{"tools": struct{}{}}}, nil)
			case "ping":
				reply(q.ID, struct{}{}, nil)
			case "tools/list":
				reply(q.ID, map[string]any{"tools": tools}, nil)
			case "tools/call":
				args := bytes.TrimSpace(q.Params.Arguments)
				if len(args) == 0 || bytes.Equal(args, []byte("null")) {
					args = []byte("{}")
				}
				id := string(q.ID)
				if args[0] != '{' || !slices.ContainsFunc(tools, func(t mcpclient.Tool) bool { return t.Name == q.Params.Name }) ||
					pending[id] != nil || len(pending) == 8 {
					reply(q.ID, nil, &mcpclient.RPCError{Code: -32602, Message: "invalid script tool call"})
					break
				}
				call, cancel := context.WithTimeout(ctx, 300*time.Second)
				pending[id] = cancel
				workers.Go(func() {
					defer cancel()
					stdout, stderr, err := run(call, q.Params.Name, args, 1<<20)
					mu.Lock()
					defer mu.Unlock()
					delete(pending, id)
					if call.Err() != context.Canceled {
						reply(q.ID, result(stdout, stderr, err), nil)
					}
				})
			default:
				reply(q.ID, nil, &mcpclient.RPCError{Code: -32601, Message: "unknown MCP method"})
			}
		}
		mu.Unlock()
	}
	stop()
	workers.Wait()
	if writeErr != nil {
		return writeErr
	}
	if !errors.Is(lines.Err(), os.ErrClosed) {
		return lines.Err()
	}
	return nil
}

func result(stdout, stderr []byte, err error) mcpclient.ToolResult {
	if err != nil {
		// The Manager also redacts the exact values in the approved environment.
		return textResult(redact.Text(err.Error()+"\n"+string(bytes.TrimSpace(stderr)), "[redacted]"), true)
	}
	var formatted struct {
		mcpclient.ToolResult
		Text *string `json:"text"`
	}
	if json.Unmarshal(stdout, &formatted) == nil {
		if formatted.Content != nil {
			return formatted.ToolResult
		}
		if formatted.Text != nil {
			return textResult(*formatted.Text, formatted.IsError)
		}
	}
	return textResult(string(bytes.TrimSpace(stdout)), false)
}

func textResult(text string, failed bool) mcpclient.ToolResult {
	raw, _ := json.Marshal(map[string]string{"type": "text", "text": text})
	return mcpclient.ToolResult{Content: []json.RawMessage{raw}, IsError: failed}
}
