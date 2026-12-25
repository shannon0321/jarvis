package agyruntime

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A bypass server runs Persona's tools without asking. Background work keeps a
// server through other profile changes, but a session that leaves bypass gets a
// server that asks again on its next idle turn.
func TestLeavingBypassReplacesTheServerThatRunsPersonaToolsUnasked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		id, agent := f.started(t, map[string]any{"permission_mode": proto.ModeBypass})
		if !agent.profile.Bypass || agent.profile.ReadOnly {
			t.Fatalf("bypass session started with %+v", agent.profile)
		}
		if err := os.MkdirAll(filepath.Join(f.data, "conversations"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.data, "conversations", fixtureConversation+".db"), []byte("store"), 0o600); err != nil {
			t.Fatal(err)
		}
		f.r.mu.Lock()
		s := f.r.sessions[id]
		s.Background = []proto.BackgroundTask{{ID: "call-serve"}}
		f.r.sessions[id] = s
		f.r.mu.Unlock()
		if _, err := runtimeCall(t, f.r, "session.modes", id, map[string]any{"permission_mode": proto.ModeDefault}); err != nil {
			t.Fatal(err)
		}
		send := f.call(t, "session.send", id, map[string]any{"text": "ask me first"})
		next := f.agent(t)
		if next.profile.Bypass || next.profile.ReadOnly {
			t.Fatalf("default mode runs on a server started with %+v", next.profile)
		}
		<-agent.Done()
		next.open(t, acp.MethodSessionResume)
		next.expect(t, acp.MethodSessionPrompt)
		f.writeStep(t, 0, "USER_INPUT")
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		f.close()
	})
}
