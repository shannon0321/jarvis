package interactivetty

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/ttyexec"
)

const resultFile = "result"

type runnerReply struct {
	Error string `json:"error,omitempty"`
}

// exchange leases the child process to a single node call. EOF on the write side tells the runner to terminate it.
func exchange(ctx context.Context, ln *osproc.UnixListener, dir string, req Request) ttyexec.Reply {
	_ = ln.SetDeadline(time.Now().Add(startTimeout))
	defer context.AfterFunc(ctx, func() { _ = ln.Close() })()
	conn, err := ln.AcceptUnix()
	if err != nil {
		return ttyexec.Reply{Error: "interactive terminal runner did not connect"}
	}
	defer conn.Close()
	_ = ln.Close()

	_ = conn.SetWriteDeadline(time.Now().Add(startTimeout))
	defer context.AfterFunc(ctx, func() {
		_ = conn.SetReadDeadline(time.Now().Add(closeTimeout))
		_ = conn.CloseWrite()
	})()
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return ttyexec.Reply{Error: "could not send the interactive command to its terminal"}
	}
	var reply runnerReply
	if json.NewDecoder(io.LimitReader(conn, 4096)).Decode(&reply) != nil {
		return ttyexec.Reply{Error: "interactive terminal closed before the command finished"}
	}
	if reply.Error != "" {
		return ttyexec.Reply{Error: reply.Error}
	}
	f, err := os.Open(filepath.Join(dir, resultFile))
	if err != nil {
		return ttyexec.Reply{Error: "interactive command result is unavailable"}
	}
	defer f.Close()
	var result Result
	if json.NewDecoder(io.LimitReader(f, 6*outputLimit+4096)).Decode(&result) != nil {
		return ttyexec.Reply{Error: "invalid interactive command result"}
	}
	return ttyexec.Reply{Result: &result}
}
