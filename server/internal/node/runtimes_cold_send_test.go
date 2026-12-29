package node

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A message to a session that is asleep starts its Agent first, so the node waits for its outcome as long as for a
// start's. A shorter wait loses the driver's answer: a message that went in is then in doubt, and so is one that a
// failed launch never took.
func TestAMessageThatWakesAnAgentIsWaitedForAsAStart(t *testing.T) {
	m := newAgyMachine(t)
	synctest.Test(t, func(t *testing.T) {
		m.t = t
		m.host()
		m.generation("v1", noderunner.Installed()).dial()
		if err := m.start(time.Minute, "agy"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		m.open()[0].finish()
		if err := m.manager.Call(t.Context(), "session.close", map[string]any{"session_id": agyMain}, nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if row, _, _ := m.n.runtimes.rowOf(agyMain); row.Status != proto.StatusOffline {
			t.Fatalf("the session is %s, not asleep", row.Status)
		}
		m.opensIn(65 * time.Second)
		begun := time.Now()
		err := m.manager.Call(t.Context(), "session.send", map[string]any{"session_id": agyMain, "text": "Go on", "client_msg_id": "m1"}, nil)
		if err != nil || m.steps != 2 {
			t.Fatalf("the send ended after %s with %#v; the Agent took %d messages, want 2", time.Since(begun), err, m.steps)
		}
	})
}

func TestOnlyAMessageToAnAgentThatRunsHasTheShorterWait(t *testing.T) {
	for _, tc := range []struct {
		row  proto.Session
		want time.Duration
	}{
		{proto.Session{}, runtimeCallTimeout},
		{proto.Session{Status: proto.StatusOffline}, runtimeStartTimeout},
		{proto.Session{Status: proto.StatusIdle, Starting: true}, runtimeStartTimeout},
		{proto.Session{Status: proto.StatusIdle}, runtimeCallTimeout},
		{proto.Session{Status: proto.StatusWorking}, runtimeCallTimeout},
	} {
		if got := runtimeSendWait(tc.row); got != tc.want {
			t.Errorf("%s, starting %t: %s, want %s", tc.row.Status, tc.row.Starting, got, tc.want)
		}
	}
}

// An assistant conversation on a runtime that is asleep waits for its cold start as long as a start (not the 30s
// running-call or 3s interject budget).
func TestAssistantRuntimeColdSendWaitsAsAStart(t *testing.T) {
	m := newAgyMachine(t)
	synctest.Test(t, func(t *testing.T) {
		m.t = t
		m.host()
		m.generation("v1", noderunner.Installed()).dial()
		if err := m.start(time.Minute, "agy"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		m.open()[0].finish()
		if err := m.manager.Call(t.Context(), "session.close", map[string]any{"session_id": agyMain}, nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		row, h, ok := m.n.runtimes.rowOf(agyMain)
		if !ok || row.Status != proto.StatusOffline {
			t.Fatalf("the session is %s (ok=%t), not asleep", row.Status, ok)
		}
		m.opensIn(65 * time.Second)
		begun := time.Now()
		_, err := m.n.assistantSendRuntime(t.Context(), h, agyMain, row.Cwd, "agy", "Wake up", nil, "", false, false, assistantrt.CompanionModel{Main: true}, nil, nil, true)
		if err != nil || m.steps != 2 {
			t.Fatalf("assistantSendRuntime ended after %s with %#v; steps=%d, want 2", time.Since(begun), err, m.steps)
		}
	})
}
