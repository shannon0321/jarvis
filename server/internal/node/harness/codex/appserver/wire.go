package appserver

import (
	"io"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
)

type Wire struct{ *codex.Wire }
type Message = codex.Message
type RPCError = codex.RPCError

func (c *Client) Bind(write func([]byte) error, ended <-chan struct{}, notify func(Message)) *Wire {
	return &Wire{codex.BindWire(write, ended, notify)}
}

// AcknowledgeInitialization completes the app-server handshake.
func (w *Wire) AcknowledgeInitialization() error {
	return w.Send(struct {
		JSONRPC string   `json:"jsonrpc"`
		Method  string   `json:"method"`
		Params  struct{} `json:"params"`
	}{JSONRPC: "2.0", Method: "initialized"})
}

func NoActiveTurn(err error) bool { return codex.NoActiveTurn(err) }

func ReadMessages(r io.Reader, limit int, receive func(Message)) error {
	return codex.ReadMessages(r, limit, receive)
}
