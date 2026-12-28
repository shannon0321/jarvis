package agyruntime

import (
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A server that never answers, as one a Mac holds in front of its folder or any other hang: before, its start kept the
// session's locks for good, since the node's cancel does not reach a runner, and every later send waited behind it.
func TestAServerThatNeverOpensIsEndedAndTheSessionGoesOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id := "agy-" + fixtureCascade
		start := f.call(t, "session.start", id, map[string]any{"cwd": f.cwd})
		first := f.agent(t)
		f.stored(t)
		first.open(t, acp.MethodSessionNew)
		if err := start.wait(t); err != nil {
			t.Fatal(err)
		}
		_ = first.Stop()
		synctest.Wait()

		begun := time.Now()
		one := f.call(t, "session.send", id, map[string]any{"text": "one"})
		hung := f.agent(t)
		hung.expect(t, acp.MethodInitialize)
		two := f.call(t, "session.send", id, map[string]any{"text": "two"})

		time.Sleep(harness.SessionOpenTimeout - time.Second)
		synctest.Wait()
		if stopped(hung) {
			t.Fatal("ended before the limit")
		}
		err := one.wait(t)
		var refused *rpc.Error
		var data struct {
			Delivered string `json:"delivered"`
		}
		if !errors.As(err, &refused) || refused.Code != "agy_start_timeout" || json.Unmarshal(refused.Data, &data) != nil || data.Delivered != "none" {
			t.Fatalf("error = %#v, want agy_start_timeout with nothing delivered", err)
		}
		if waited := time.Since(begun); waited != harness.SessionOpenTimeout || !stopped(hung) {
			t.Fatalf("waited %s (limit %s), hung server stopped %t", waited, harness.SessionOpenTimeout, stopped(hung))
		}

		next := f.agent(t)
		next.open(t, acp.MethodSessionResume)
		next.expect(t, acp.MethodSessionPrompt)
		f.writeStep(t, 0, "USER_INPUT")
		if err := two.wait(t); err != nil {
			t.Fatal(err)
		}
		f.close()
	})
}
