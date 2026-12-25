package node

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// freshLaunchers stands in for the login shell's launcher list (launchers.go) for one test.
func freshLaunchers(t *testing.T, list ...proto.Launcher) {
	t.Helper()
	launcherCache.Lock()
	oldAt, oldList := launcherCache.at, launcherCache.list
	launcherCache.at, launcherCache.list = time.Now(), list
	launcherCache.Unlock()
	t.Cleanup(func() {
		launcherCache.Lock()
		launcherCache.at, launcherCache.list = oldAt, oldList
		launcherCache.Unlock()
	})
}

// companionCalls is what a structured companion of engine on n was asked to resume and to close.
type companionCalls struct {
	resumes chan map[string]any
	closes  chan string
}

// structuredCompanion is n's structured companion for engine (a fake): it resumes any session it is asked to, as running.
func structuredCompanion(t *testing.T, n *Node, engine string) (*runtimeConn, companionCalls) {
	t.Helper()
	if n.runtimes == nil {
		n.runtimes = newRuntimeRegistry()
		n.runtimeHost = &RuntimeHost{reg: n.runtimes, autoCompanions: true}
	}
	calls := companionCalls{resumes: make(chan map[string]any, 4), closes: make(chan string, 4)}
	h := switchRuntimeFixture(t, n, engine, func(method string, request map[string]any) (any, error) {
		id, _ := request["session_id"].(string)
		switch method {
		case "session.resume":
			calls.resumes <- request
			id, _ = request["resume_session_id"].(string)
			cwd, _ := request["cwd"].(string)
			return map[string]any{"session": proto.Session{SessionID: id, Agent: engine, Launcher: engine, Cwd: cwd,
				StartedByPersona: true, Status: proto.StatusWorking}}, nil
		case "session.close":
			calls.closes <- id
			return nil, nil
		case "session.send":
			return map[string]any{"accepted": true, "delivered": "sent"}, nil
		}
		return nil, &rpc.Error{Code: "unsupported"}
	})
	return h, calls
}

// offlineCompanionRow is a session a structured companion of engine lists as let go (offline).
func offlineCompanionRow(engine, cwd string) proto.Session {
	return proto.Session{SessionID: identity.NewUUID(), Agent: engine, Launcher: engine, Cwd: cwd, StartedByPersona: true,
		Status: proto.StatusOffline, Capabilities: &proto.SessionCapabilities{Read: true, Send: true, Close: proto.Bool(true)}}
}

// delegatedResume is the main conversation's resume of session id with a peer's message, as the manager delivers an
// A2A message to an Agent that is not running.
func delegatedResume(t *testing.T, n *Node, id, message string) error {
	t.Helper()
	_, err := request(t, n, "session.start", map[string]any{"resume_session_id": id, "resume_automatic": true,
		"resume_delegated": true, "prompt": "A peer's message", "client_msg_id": message,
		"message_source": map[string]any{"kind": "a2a"}})
	return err
}

// resumedWith checks that the companion resumed session id with the peer's message as its first input, and that the
// node expects that message's line under its client_msg_id (echo.go).
func resumedWith(t *testing.T, n *Node, calls companionCalls, id, message string) {
	t.Helper()
	select {
	case got := <-calls.resumes:
		if got["resume_session_id"] != id || got["prompt"] != "A peer's message" || got["client_msg_id"] != message {
			t.Fatalf("resume request = %v", got)
		}
	default:
		t.Fatal("the companion was not asked to resume the session")
	}
	if r, ok := n.echoes.record(id, message); !ok || r.Source == nil || r.Source.Kind != "a2a" {
		t.Fatalf("the message is not echo-tracked: %+v, %v", r, ok)
	}
	if cause := n.stopCause(id); cause != proto.StopUnknown {
		t.Fatalf("the resumed session kept stop cause %s", cause)
	}
}

// An offline session of a Claude Code or Codex companion comes back for the main conversation's resume: its
// companion resumes it with the peer's message as its first input, tracked by the message's client_msg_id.
func TestDelegatedResumeBringsBackAnOfflineCompanionSession(t *testing.T) {
	freshLaunchers(t, proto.Launcher{Name: "claude"})
	for _, engine := range []string{"claude", "codex"} {
		t.Run(engine, func(t *testing.T) {
			n, home := testNode(t)
			h, calls := structuredCompanion(t, n, engine)
			row := offlineCompanionRow(engine, mkdir(t, filepath.Join(home, "project")))
			n.runtimes.setSessions(h, []proto.Session{row})
			message := proto.A2ADeliveryPrefix + "7-1"
			if err := delegatedResume(t, n, row.SessionID, message); err != nil {
				t.Fatal(err)
			}
			resumedWith(t, n, calls, row.SessionID, message)
		})
	}
}

// The owner's close of a companion's session is their Stop (as a terminal's is): it is recorded, its offline row says
// so and takes no delegated resume, a peer's message does not bring it back, and the main conversation's resume is
// refused with nothing asked of the companion. The owner's own message still does, and the stop goes with it.
func TestClosingACompanionSessionIsTheOwnersStop(t *testing.T) {
	n, home := testNode(t)
	h, calls := structuredCompanion(t, n, "codex")
	row := offlineCompanionRow("codex", mkdir(t, filepath.Join(home, "project")))
	row.Status = proto.StatusIdle
	n.runtimes.setSessions(h, []proto.Session{row})
	if _, err := request(t, n, "session.close", map[string]any{"session_id": row.SessionID}); err != nil {
		t.Fatal(err)
	}
	if got := <-calls.closes; got != row.SessionID {
		t.Fatalf("closed %q", got)
	}
	if cause := n.stopCause(row.SessionID); cause != proto.StopUser {
		t.Fatalf("stop cause after the owner's close = %q", cause)
	}
	row.Status = proto.StatusOffline // the companion let it go
	n.runtimes.setSessions(h, []proto.Session{row})
	listed := listedRows(t, n)[row.SessionID]
	if c := listed.Capabilities; c == nil || c.StopCause != proto.StopUser || c.DelegatedResume || c.Harness == nil {
		t.Fatalf("offline row capabilities = %+v", c)
	}

	err := delegatedResume(t, n, row.SessionID, proto.A2ADeliveryPrefix+"8-1")
	if code, _ := refusalOf(t, err); code != "resume_not_allowed" || len(calls.resumes) != 0 {
		t.Fatalf("delegated resume after the owner's Stop = %v", err)
	}
	_, err = request(t, n, "session.send", map[string]any{"session_id": row.SessionID, "text": "A peer's message",
		"client_msg_id": proto.A2ADeliveryPrefix + "8-2"})
	if code, data := refusalOf(t, err); code != proto.CodeAgentStopped || data["delivered"] != "none" {
		t.Fatalf("a peer's message to the stopped session = %v", err)
	}

	raw, _ := json.Marshal(map[string]any{"session_id": row.SessionID, "text": "Carry on", "owner_input": true})
	if _, err := nodeCallRaw(t, n, "session.send", raw); err != nil {
		t.Fatalf("the owner's own message: %v", err)
	}
	if cause := n.stopCause(row.SessionID); cause != proto.StopUnknown {
		t.Fatalf("the owner's message left stop cause %q", cause)
	}
}

// A session a companion lets go without an owner's Stop (no record of its own) says it takes a delegated resume.
func TestAnOfflineCompanionRowTakesADelegatedResume(t *testing.T) {
	n, home := testNode(t)
	h, _ := structuredCompanion(t, n, "claude")
	row := offlineCompanionRow("claude", mkdir(t, filepath.Join(home, "project")))
	n.runtimes.setSessions(h, []proto.Session{row})
	if c := listedRows(t, n)[row.SessionID].Capabilities; c == nil || c.StopCause != proto.StopUnknown || !c.DelegatedResume {
		t.Fatalf("offline row capabilities = %+v", c)
	}
}

// A terminal Claude Code or Codex session that ended without an owner's Stop (on its own, an idle or finished task's
// close, a restart, told to quit) comes back for the main conversation's resume in its structured companion, with the
// peer's message as its first input; the owner's Stop is refused with nothing asked of the companion.
func TestDelegatedResumeBringsBackAnOfflineTerminalSession(t *testing.T) {
	freshLaunchers(t, proto.Launcher{Name: "claude"}, proto.Launcher{Name: "codex", Agent: "codex"})
	for _, engine := range []string{"claude", "codex"} {
		for _, cause := range []proto.StopCause{proto.StopUnknown, proto.StopIdle, proto.StopTaskCompleted, proto.StopRestart,
			proto.StopExit, proto.StopUser} {
			t.Run(engine+"/"+cause.String(), func(t *testing.T) {
				n, home := testNode(t)
				n.metas, n.bgScans = map[string]quickMeta{}, map[string]*bgScan{} // the transcript's metadata is read
				cwd := mkdir(t, filepath.Join(home, "project"))
				id := identity.NewUUID()
				if engine == "codex" {
					writeThread(t, home, id, cwd, "First task")
				} else {
					writeTranscript(t, home, cwd, id, time.Now().Add(-time.Hour),
						`{"type":"user","cwd":"`+cwd+`","message":{"role":"user","content":"First task"},"uuid":"u1"}`)
				}
				n.state.Put(id, sessions.Record{Launcher: engine, Cwd: cwd, Pane: "w1:p1"})
				if cause != proto.StopUnknown {
					n.state.Stopped(id, cause)
				}
				_, calls := structuredCompanion(t, n, engine)
				message := proto.A2ADeliveryPrefix + "9-1"
				err := delegatedResume(t, n, id, message)
				if cause == proto.StopUser {
					if code, _ := refusalOf(t, err); code != "resume_not_allowed" || len(calls.resumes) != 0 {
						t.Fatalf("delegated resume of the owner's Stop = %v", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				resumedWith(t, n, calls, id, message)
			})
		}
	}
}

func TestBuiltInIdleRetirementDoesNotGrantResumeOrOverrideAnOwnerStop(t *testing.T) {
	n, home := testNode(t)
	h, _ := structuredCompanion(t, n, "codex")
	row := offlineCompanionRow("codex", mkdir(t, filepath.Join(home, "project")))
	row.Capabilities.StopCause = proto.StopIdle
	if got := normalizeRuntimeSessions(&runtimeConn{}, []proto.Session{row})[0].Capabilities.StopCause; got != proto.StopUnknown {
		t.Fatalf("untrusted stop cause %q", got)
	}
	n.runtimes.setSessions(h, normalizeRuntimeSessions(h, []proto.Session{row}))
	if got := listedRows(t, n)[row.SessionID].Capabilities.StopCause; got != proto.StopIdle || n.stopCause(row.SessionID) != proto.StopUnknown {
		t.Fatalf("idle indication changed recovery authority: %q", got)
	}
	if err := n.saveRuntimeStop(t.Context(), h, row.SessionID); err != nil {
		t.Fatal(err)
	}
	if caps := listedRows(t, n)[row.SessionID].Capabilities; caps.StopCause != proto.StopUser || caps.DelegatedResume {
		t.Fatalf("lost owner stop: %+v", caps)
	}
}

// listedRows is the node's list now, by id, its offline scan read again.
func listedRows(t *testing.T, n *Node) map[string]proto.Session {
	t.Helper()
	forgetOfflineScan()
	return byID(n.sessionList(context.Background(), false))
}
