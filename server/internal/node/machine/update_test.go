package machine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The accepted commit's answer signals the restart once the whole of it reached the transport, never when its write
// failed or fell short: a line on its own, or the last frame of a framed connection.
func TestUpdateRestartsOnlyAfterSuccessfulRPCResponseWrite(t *testing.T) {
	for _, framed := range []bool{false, true} {
		for _, tc := range []struct {
			name   string
			writer io.Writer
			want   int
		}{
			{"written", new(bytes.Buffer), 1},
			{"failed", updateFailWriter{}, 0},
			{"short", updateShortWriter{}, 0},
		} {
			if framed && tc.want == 0 {
				continue // a writer that fails cannot take the switch: framed, it is the line case again
			}
			t.Run(fmt.Sprintf("%s framed=%t", tc.name, framed), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					var calls atomic.Int32
					p := rpc.New("n", tc.writer)
					p.OnResultWritten = UpdateResponseWritten(func(id string) {
						calls.Add(1)
						if id != "upload-1" {
							t.Fatal("wrong transaction acknowledged")
						}
						if b, ok := tc.writer.(*bytes.Buffer); ok && !bytes.Contains(b.Bytes(), []byte(`"accepted":true,"id":"upload-1"`)) {
							t.Fatal("restart signaled before complete reply reached transport")
						}
					})
					p.TrackReplies = true
					replied := make(chan struct{})
					p.OnRequest = func(ctx context.Context, method string, params json.RawMessage) (any, error) {
						rpc.AfterReply(ctx, func() { close(replied) })
						return UpdateRPC(ctx, &commitStager{}, true, func() bool { return false }, nil, method, params)
					}
					send, end := servePeer(t, p, framed)
					send(`{"id":"h1","method":"node.update.commit","params":{"id":"upload-1"}}`)
					defer end()
					select {
					case <-replied:
					case <-time.After(5 * time.Second):
						t.Fatal("no answer")
					}
					if int(calls.Load()) != tc.want {
						t.Fatalf("restart calls=%d, want %d", calls.Load(), tc.want)
					}
				})
			})
		}
	}
}

func TestUpdateResponseWrittenRequiresAnAcceptedCommit(t *testing.T) {
	t.Parallel()
	written := UpdateResponseWritten(func(id string) { t.Fatalf("unexpected restart for %q", id) })
	written("other", proto.NodeUpdateCommitResult{ID: "upload-1", Accepted: true})
	written(updateCommitMethod, proto.NodeUpdateCommitResult{ID: "upload-1"})
	written(updateCommitMethod, proto.NodeUpdateCommitResult{Accepted: true})
	written(updateCommitMethod, map[string]any{"id": "upload-1", "accepted": true})
}

type updateFailWriter struct{}

func (updateFailWriter) Write([]byte) (int, error) { return 0, errors.New("disconnected") }

type updateShortWriter struct{}

func (updateShortWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

func servePeer(t *testing.T, p *rpc.Peer, framed bool) (send func(line string), end func()) {
	t.Helper()
	r, w := io.Pipe()
	done := make(chan struct{})
	go func() { _ = p.Serve(context.Background(), r); close(done) }()
	send = func(line string) {
		if _, err := w.Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	if framed {
		p.EnableLanes(nodeproto.ControlLane, nodeproto.BulkLane)
		send(`{"id":"h0","method":"rpc.lanes","params":{"versions":[1]}}`)
		synctest.Wait()
		if !p.Framed() {
			t.Fatal("the output did not switch to frames")
		}
	}
	return send, func() { w.Close(); <-done }
}

type commitStager struct {
	UpdateStager
	err    error
	staged []string
}

func (*commitStager) Capability() (bool, string) { return true, "" }

func (s *commitStager) Commit(_ context.Context, id string, idle func() error) (proto.NodeUpdateCommitResult, error) {
	if idle != nil {
		if err := idle(); err != nil {
			return proto.NodeUpdateCommitResult{}, err
		}
	}
	if s.err != nil {
		return proto.NodeUpdateCommitResult{}, s.err
	}
	s.staged = append(s.staged, id)
	return proto.NodeUpdateCommitResult{Accepted: true, ID: id}, nil
}

func TestUpdateCommitGatesBusyStagingAndAppliesGraceOnSuccess(t *testing.T) {
	stager := &commitStager{}
	var grace []time.Duration
	busy := true
	call := func(handover bool, params string) error {
		_, err := UpdateRPC(t.Context(), stager, handover, func() bool { return busy }, func(d time.Duration) {
			grace = append(grace, d)
		}, "node.update.commit", json.RawMessage(params))
		return err
	}
	const ordinary = `{"id":"update-1","handoff_grace_seconds":8}`
	const stageWhileBusy = `{"id":"update-2","stage_while_busy":true,"handoff_grace_seconds":9}`
	for _, tc := range []struct {
		handover bool
		params   string
	}{{true, ordinary}, {false, stageWhileBusy}} {
		var rpcErr *rpc.Error
		err := call(tc.handover, tc.params)
		if !errors.As(err, &rpcErr) || rpcErr.Code != proto.CodeNodeUpdateBusy {
			t.Fatalf("busy commit returned %v", err)
		}
	}
	if err := call(true, `{"id":"update-1","handoff_grace_seconds":-1}`); err == nil {
		t.Fatal("accepted an invalid grace")
	}
	stager.err = errors.New("staging failed")
	if err := call(true, stageWhileBusy); !errors.Is(err, stager.err) {
		t.Fatalf("stager error = %v", err)
	}
	if len(stager.staged) != 0 || len(grace) != 0 {
		t.Fatalf("refused commit staged %v and changed grace %v", stager.staged, grace)
	}
	stager.err = nil
	if err := call(true, stageWhileBusy); err != nil {
		t.Fatal(err)
	}
	if len(stager.staged) != 1 || stager.staged[0] != "update-2" || len(grace) != 1 || grace[0] != 9*time.Second {
		t.Fatalf("accepted busy commit staged %v with grace %v", stager.staged, grace)
	}
}
