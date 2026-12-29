package mcpbroker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type pipeEnd struct {
	*io.PipeReader
	*io.PipeWriter
}

func (p pipeEnd) Close() error {
	return errors.Join(p.PipeReader.Close(), p.PipeWriter.Close())
}

func TestBuiltinStdioCallCancellationAndIdleReap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clientRead, peerWrite := io.Pipe()
		peerRead, clientWrite := io.Pipe()
		other := pipeEnd{peerRead, peerWrite}
		defer other.Close()
		const idle = 5 * time.Minute
		d := New(nil, WithBuiltin(nodeproto.AndroidSource, idle, func(context.Context) (io.ReadWriteCloser, error) {
			return pipeEnd{clientRead, clientWrite}, nil
		}))
		defer d.Close()
		key := proto.MCPSourceKey{SourceID: nodeproto.AndroidSource, Generation: "generation"}
		launch := proto.MCPSourceDiscoverRequest{MCPSourceKey: key, DeadlineMS: 1000, IdleTimeoutMS: 1,
			Launch: &proto.MCPSourceLaunch{Builtin: nodeproto.AndroidSource}}
		handle := func(method string, body any) (any, error) {
			raw, err := json.Marshal(body)
			if err != nil {
				return nil, err
			}
			return d.Handle(t.Context(), method, raw)
		}
		launch.Launch.Command = []string{"/example"}
		if _, err := handle(nodeproto.MCPSourceDiscover, launch); err == nil {
			t.Fatal("native source accepted caller-provided executable")
		}
		launch.Launch.Command = nil

		dec := json.NewDecoder(other)
		enc := json.NewEncoder(other)
		receive := func(method string) json.RawMessage {
			t.Helper()
			var msg struct {
				ID     json.RawMessage
				Method string
			}
			if err := dec.Decode(&msg); err != nil || msg.Method != method {
				t.Fatalf("want %s, got %+v, err=%v", method, msg, err)
			}
			return msg.ID
		}
		reply := func(id json.RawMessage, body string) {
			t.Helper()
			if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": json.RawMessage(body)}); err != nil {
				t.Fatal(err)
			}
		}
		done := make(chan error, 1)
		go func() {
			_, err := handle(nodeproto.MCPSourceDiscover, launch)
			done <- err
		}()
		reply(receive("initialize"), `{"protocolVersion":"2025-11-25","serverInfo":{"name":"test","version":"1"},"capabilities":{"tools":{}}}`)
		receive("notifications/initialized")
		reply(receive("tools/list"), `{"tools":[{"name":"test_tool","inputSchema":{"type":"object"}}]}`)
		if err := <-done; err != nil {
			t.Fatal(err)
		}

		call := proto.MCPSourceCallRequest{MCPSourceKey: key, DeadlineMS: 1000, CallID: "first",
			Tool: "test_tool", Args: json.RawMessage(`{}`)}
		type result struct {
			v   any
			err error
		}
		called := make(chan result, 1)
		doCall := func(req proto.MCPSourceCallRequest) {
			v, err := handle(nodeproto.MCPSourceCall, req)
			called <- result{v, err}
		}
		go doCall(call)
		reply(receive("tools/call"), `{"content":[{"type":"text","text":"example result"}]}`)
		got := <-called
		wire, _ := json.Marshal(got.v)
		if got.err != nil || string(wire) != `{"content":[{"type":"text","text":"example result"}],"isError":false}` {
			t.Fatalf("call result = %s, err = %v", wire, got.err)
		}

		call.CallID = "cancelled"
		go doCall(call)
		receive("tools/call")
		// The pipe reader can finish before Write returns. Cancel while waiting for the reply,
		// after the writer has disarmed its interrupt (a cancelled write closes the transport).
		synctest.Wait()
		call.Cancel = true
		if _, err := handle(nodeproto.MCPSourceCall, call); err != nil {
			t.Fatal(err)
		}
		receive("notifications/cancelled")
		var rpcErr *rpc.Error
		if got := <-called; !errors.As(got.err, &rpcErr) || rpcErr.Code != nodeproto.CodeMCPSourceAmbiguous {
			t.Fatalf("cancelled call = %+v", got)
		}

		d.mu.Lock()
		s := d.sources[key]
		d.mu.Unlock()
		if s == nil {
			t.Fatal("source disappeared before idle deadline")
		}
		before := time.NewTimer(idle - time.Millisecond)
		<-before.C
		select {
		case <-s.done:
			t.Fatal("reaped before five minutes")
		default:
		}
		<-s.done
		if _, err := other.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Fatalf("stdio still open after reap: %v", err)
		}
	})
}

func TestCancelledBuiltinDiscoveryStopsStartup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, closed := make(chan struct{}), make(chan struct{})
		d := New(nil, WithBuiltin(nodeproto.AndroidSource, 5*time.Minute, func(ctx context.Context) (io.ReadWriteCloser, error) {
			close(started)
			<-ctx.Done()
			close(closed)
			return nil, ctx.Err()
		}))
		defer d.Close()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := d.Handle(ctx, nodeproto.MCPSourceDiscover, json.RawMessage(
				`{"source_id":"android","generation":"generation","launch":{"builtin":"android"},"deadline_ms":30000}`))
			done <- err
		}()
		<-started
		now := time.Now()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled discovery = %v", err)
		}
		<-closed
		if elapsed := time.Since(now); elapsed != 0 {
			t.Fatalf("startup cancellation took %s", elapsed)
		}
	})
}
