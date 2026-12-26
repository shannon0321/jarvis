// Package wsrelay handles the browser WebSocket transport and transcript frames.
package wsrelay

import (
	"context"
	"net/http"

	"github.com/coder/websocket"
)

// Connection owns one upgraded socket and joins its writer at teardown.
type Connection struct {
	Conn    *websocket.Conn
	Context context.Context
	Cancel  context.CancelFunc

	writerDone chan struct{}
}

// New upgrades a request. The caller supplies the response writer used to capture the transport.
func New(w http.ResponseWriter, r *http.Request) (*Connection, error) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(64 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	return &Connection{Conn: conn, Context: ctx, Cancel: cancel}, nil
}

// StartWriter runs the writer until it stops or the connection closes.
func (c *Connection) StartWriter(write func()) {
	c.writerDone = make(chan struct{})
	go func() {
		defer close(c.writerDone)
		defer c.Cancel()
		write()
	}()
}

// Close interrupts both sides and waits for a started writer to finish.
func (c *Connection) Close() {
	c.Cancel()
	_ = c.Conn.CloseNow()
	if c.writerDone != nil {
		<-c.writerDone
	}
}

// Read dispatches incoming frames in order and reports whether the peer closed cleanly.
func (c *Connection) Read(handle func([]byte)) (bool, error) {
	for {
		_, data, err := c.Conn.Read(c.Context)
		if err != nil {
			status := websocket.CloseStatus(err)
			return status == websocket.StatusNormalClosure || status == websocket.StatusGoingAway, err
		}
		handle(data)
	}
}
