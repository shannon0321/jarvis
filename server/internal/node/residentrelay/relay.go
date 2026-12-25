// Package residentrelay is what `personad node --stdio` does when a resident node runs on the machine (node/attach.go):
// it pipes the hub's connection to the resident's socket, waiting through the resident's restart, so what the node
// starts runs in the resident (the login session, the runners it adopts) and not under the ssh connection.
package residentrelay

import (
	"context"
	"errors"
	"io"
	"net"
	"syscall"
	"time"
)

// Relay pipes r / w to the resident node listening on socket (node.AttachSocketPath), if one is. ok is false when there is none (the caller serves the
// connection itself); otherwise it returns when either side closes.
func Relay(ctx context.Context, socket string, r io.Reader, w io.Writer) (ok bool, err error) {
	c, err := dialResident(ctx, socket, residentRestartWait)
	if err != nil {
		return false, nil
	}
	defer c.Close()
	// hub -> node: when ssh's stdin ends, half-close so the node sees EOF and finishes. node -> hub decides when the
	// relay is over: everything the node wrote must reach the hub, even after the hub stopped sending.
	go func() { _, _ = io.Copy(c, r); _ = c.(*net.UnixConn).CloseWrite() }()
	back := make(chan error, 1)
	go func() { _, err := io.Copy(w, c); back <- err }()
	select {
	case <-ctx.Done():
		return true, ctx.Err()
	case err := <-back:
		return true, err
	}
}

// residentRestartWait: how long a relay waits for a resident node that is restarting (its socket is there, nobody
// answers: it is exec'ing a new binary, cmd/personad runResident) before serving the connection itself. Serving it
// here would put the assistant's conversations under this process, which ends with the hub's connection.
var residentRestartWait = 8 * time.Second

// dialResident dials the resident node's socket, again while it refuses (restarting) for up to wait; no socket at all
// (no resident node) returns at once. Once the socket has refused, a missing socket is the restarted node between
// removing the stale socket and listening on a new one (Attach), so that is waited for too.
func dialResident(ctx context.Context, path string, wait time.Duration) (net.Conn, error) {
	deadline := time.Now().Add(wait)
	restarting := false
	for {
		c, err := net.DialTimeout("unix", path, 2*time.Second)
		restarting = restarting || errors.Is(err, syscall.ECONNREFUSED)
		again := errors.Is(err, syscall.ECONNREFUSED) || restarting && errors.Is(err, syscall.ENOENT)
		if err == nil || !again || time.Now().After(deadline) {
			return c, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(200 * time.Millisecond):
		}
	}
}
