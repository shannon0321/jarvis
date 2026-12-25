package mcpclient

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"unicode/utf8"
)

const maxFrameBytes = 16 << 20

type rpcMethod struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError is a confirmed error response from the peer. Its details are untrusted.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("MCP JSON-RPC error %d", e.Code)
}

func (e *RPCError) UnmarshalJSON(data []byte) error {
	var wire struct {
		Code    *int            `json:"code"`
		Message *string         `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if decodeObject(data, &wire) != nil || wire.Code == nil || wire.Message == nil {
		return ErrProtocol
	}
	*e = RPCError{Code: *wire.Code, Message: *wire.Message, Data: wire.Data}
	return nil
}

// Progress is an update correlated with the current tool call.
type Progress struct {
	Progress float64  `json:"progress"`
	Total    *float64 `json:"total"`
	Message  string   `json:"message"`
}

func (m message) progress() (uint64, Progress) {
	if m.Method != "notifications/progress" || len(m.ID) != 0 {
		return 0, Progress{}
	}
	var p struct {
		Progress
		Token uint64 `json:"progressToken"`
	}
	if decodeObject(m.Params, &p) != nil {
		return 0, Progress{}
	}
	p.Message = clipDescription(p.Message)
	return p.Token, p.Progress
}

func cancellation(id uint64) rpcMethod {
	return rpcMethod{JSONRPC: "2.0", Method: "notifications/cancelled", Params: struct {
		RequestID uint64 `json:"requestId"`
	}{id}}
}

// serverReply implements the protocol ping and refuses all other upstream requests.
func (m message) serverReply() any {
	if m.Method == "" || len(m.ID) == 0 {
		return nil
	}
	reply := message{JSONRPC: "2.0", ID: m.ID}
	if m.Method == "ping" {
		reply.Result = json.RawMessage(`{}`)
	} else {
		reply.Error = &RPCError{Code: -32601, Message: "Method not found"}
	}
	return reply
}

func encode(v any) ([]byte, error) {
	frame, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot encode MCP message", ErrProtocol)
	}
	if len(frame) > maxFrameBytes {
		return nil, ErrLimit
	}
	return frame, nil
}

func decode(frame []byte) (message, error) {
	var m message
	if len(frame) > maxFrameBytes {
		return m, ErrLimit
	}
	if !utf8.Valid(frame) || decodeObject(frame, &m) != nil || m.JSONRPC != "2.0" {
		return m, ErrProtocol
	}
	hasID := len(m.ID) != 0
	if hasID && m.ID[0] != '"' && !jsonInteger(m.ID) {
		return m, ErrProtocol
	}
	hasResult, hasError := m.Result != nil, m.Error != nil
	if m.Method != "" && (hasResult || hasError) || m.Method == "" && (!hasID || hasResult == hasError) {
		return m, ErrProtocol
	}
	return m, nil
}

func jsonInteger(id []byte) bool {
	if id[0] == '-' {
		id = id[1:]
	}
	return len(id) > 0 && bytes.IndexFunc(id, func(c rune) bool { return c < '0' || c > '9' }) < 0
}

func decodeObject(data []byte, dst any) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' || json.Unmarshal(data, dst) != nil {
		return ErrProtocol
	}
	return nil
}

func (m message) responseID() uint64 {
	id, _ := strconv.ParseUint(string(m.ID), 10, 64)
	return id
}

func newFrameScanner(r io.Reader) *bufio.Scanner {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 4096), maxFrameBytes+2)
	return s
}

func scannerEnd(s *bufio.Scanner) error {
	switch err := s.Err(); {
	case errors.Is(err, bufio.ErrTooLong):
		return ErrLimit
	case err != nil:
		return err
	default:
		return io.EOF
	}
}
