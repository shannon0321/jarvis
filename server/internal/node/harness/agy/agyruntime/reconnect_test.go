package agyruntime

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A host can go away before it answers what a runner asks as it comes: a reload does that to the runner of the build it
// installs, which has just started. Only the next host can answer then, so the runner dials it at once and lists there.
// It waited half a minute for an answer that could not come, and the next host for it.
func TestARunnerWhoseHostGoesAwayMidQuestionDialsTheNextOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := t.TempDir()
		ctx, cancel := context.WithCancel(t.Context())
		var r *Runtime
		r = newTestRuntime(t, RuntimeConfig{Instance: "fixture", State: filepath.Join(root, "sessions.json"), Home: root, Data: root, Logf: t.Logf,
			Known: func() (known []KnownSession) { // as noderunner.RemoteAgyHooks asks
				ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()
				_ = r.HostCall(ctx, "runner.agy", nil, &known)
				return known
			}})
		r.Live(ctx)
		serve := func(answer func(context.Context, string, json.RawMessage) (any, error), event func(string, json.RawMessage)) (gone func(), ended chan struct{}) {
			runner, host := net.Pipe()
			peer := rpc.New("node", host)
			peer.OnRequest, peer.OnEvent = answer, event
			go func() { _ = peer.Serve(ctx, host) }()
			ended = make(chan struct{})
			go func() { _ = r.Serve(ctx, runner); close(ended) }()
			synctest.Wait()
			return func() { _ = host.Close(); synctest.Wait() }, ended
		}
		asked := false
		gone, ended := serve(func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
			if method == "runner.agy" {
				asked = true
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return map[string]any{}, nil
		}, nil)
		if !asked {
			t.Fatal("the runner did not ask the host what it knows")
		}
		gone()
		select {
		case <-ended:
		default:
			t.Fatal("the runner stays with a host that is gone, for the answer it owes")
		}
		next := &fakeHost{}
		gone, ended = serve(next.serve, next.record)
		if len(next.of("runtime.sessions")) == 0 {
			t.Fatal("the next host was not told what the runner has")
		}
		gone()
		<-ended
		cancel()
		synctest.Wait()
	})
}
