package node

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Starts on a machine whose engine is a runtime (Paseo) that must survive a lost answer or a takeover (#8130): the id
// the hub names for a new session reaches the runtime, rows of sessions Persona started say so, a branch goes on with
// the launcher its session ran on, and a session taken over while the hub watches it is watched in the runtime too.

// The id the hub names for a new session goes to the runtime (session_id), which gives its session that id: a start
// whose answer the hub never got is found by it. An id the node would not take is not passed on.
func TestRuntimeStartCarriesTheNamedSession(t *testing.T) {
	n, _ := runtimeNode(t)
	host := dialRuntime(t, n, paseoEngineHello())
	host.answer = func(method string, params json.RawMessage) (any, error) {
		var p struct {
			SessionID string `json:"session_id"`
			Resume    string `json:"resume"`
		}
		_ = json.Unmarshal(params, &p)
		id := p.SessionID
		if id == "" {
			id = "paseo-own"
		}
		if p.Resume != "" {
			id = p.Resume
		}
		return map[string]any{"session": map[string]any{"session_id": id, "status": "idle", "cwd": "/w/app", "started_by_persona": true}}, nil
	}
	const named = "bbbbbbbb-0000-4000-8000-000000000042"
	raw, err := nodeCall(t, n, "session.start", map[string]any{"cwd": "/w/app", "launcher": "paseo-claude", "session_id": named, "prompt": "go"})
	if err != nil {
		t.Fatal(err)
	}
	var res struct {
		Session proto.Session `json:"session"`
	}
	_ = json.Unmarshal(raw, &res)
	if res.Session.SessionID != named || !res.Session.StartedByPersona {
		t.Fatalf("started %s", raw)
	}
	params := func(i int) map[string]any {
		var m map[string]any
		_ = json.Unmarshal(host.got("session.start")[i], &m)
		return m
	}
	if params(0)["session_id"] != named {
		t.Fatalf("the runtime was not told the session's id: %v", params(0))
	}
	if _, err := nodeCall(t, n, "session.start", map[string]any{"cwd": "/w/app", "launcher": "paseo-claude", "session_id": "../not-an-id"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := params(1)["session_id"]; ok {
		t.Fatalf("an id the node would not take was passed on: %v", params(1))
	}
}

// A row a runtime says Persona started stays so (Paseo knows by the label on its agent, also after the node restarts in
// the middle of a start); the rest are not, and a daemon's never are: its sessions are another machine's or user's.
func TestRuntimeRowsSayWhichSessionsPersonaStarted(t *testing.T) {
	n, _ := runtimeNode(t)
	host := dialRuntime(t, n, paseoEngineHello())
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{
		{"session_id": "paseo-mine", "status": "idle", "started_by_persona": true},
		{"session_id": "paseo-theirs", "status": "idle"},
	}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["paseo-theirs"]; return ok })
	if got := listed(t, n); !got["paseo-mine"].StartedByPersona || got["paseo-theirs"].StartedByPersona {
		t.Fatalf("started_by_persona: mine %v, theirs %v", got["paseo-mine"].StartedByPersona, got["paseo-theirs"].StartedByPersona)
	}
	daemon := &runtimeConn{daemon: "dmn", hello: runtimeHello{Runtime: "dmn"}}
	if rows := normalizeRuntimeSessions(daemon, []proto.Session{{SessionID: "dmn.s1", StartedByPersona: true}}); rows[0].StartedByPersona {
		t.Fatal("a daemon's session said Persona started it")
	}
}

// A session a runtime listed only while starting it, or after that start failed, is not remembered as the runtime's
// once it leaves the list: a Claude session whose takeover failed is this machine's again (its next message takes it
// over again, its pages are its transcript's). One it listed as its own is remembered as before.
func TestRuntimeRowsOnlyStartingAreNotRemembered(t *testing.T) {
	n, _ := runtimeNode(t)
	host := dialRuntime(t, n, paseoEngineHello())
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{
		{"session_id": sdkSession, "status": "idle", "starting": true},
		{"session_id": "paseo-failed", "status": "offline", "start_error": "Paseo did not start this session: no"},
		{"session_id": "paseo-ran", "status": "idle"},
	}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["paseo-ran"]; return ok })
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{}})
	waitFor(t, "off the list", func() bool { _, ok := listed(t, n)["paseo-ran"]; return !ok })
	for id, want := range map[string]bool{sdkSession: false, "paseo-failed": false, "paseo-ran": true} {
		if _, _, known := n.runtimes.belongs(id); known != want {
			t.Errorf("%s remembered as the runtime's: %v, want %v", id, known, want)
		}
	}
}

// A takeover the runtime had under way when it left (Paseo still importing the session, or the import failed) stays
// listed as the conversation it is, not running: not as starting, nor as a start that failed, for as long as the node
// keeps the rows of a runtime that left.
func TestRuntimeAwayDropsATakeoverUnderWay(t *testing.T) {
	const (
		importing = "5d510000-0000-4000-8000-0000000000d1"
		failed    = "5d510000-0000-4000-8000-0000000000d2"
	)
	t.Setenv("PERSONA_HOME", "")
	n, _ := runtimeNode(t)
	t.Cleanup(freshOffline)
	dir := filepath.Join(n.home, ".claude", "projects", "-src-app")
	writeClaudeRun(t, dir, importing, time.Minute, "sdk-cli", "sdk-cli")
	writeClaudeRun(t, dir, failed, 2*time.Minute, "sdk-cli", "sdk-cli")
	host := dialRuntime(t, n, paseoHello())
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{
		{"session_id": importing, "transcript": importing, "agent": "claude", "cwd": "/src/app", "status": "idle", "starting": true},
		{"session_id": failed, "transcript": failed, "agent": "claude", "cwd": "/src/app", "status": "offline",
			"start_error": "Paseo did not start this session: no"},
	}, "unlisted_transcripts": []string{}})
	waitFor(t, "listed by Paseo", func() bool { return listed(t, n)[importing].Starting })
	_ = host.conn.Close()
	waitFor(t, "the runtime left", func() bool { return runtimeGone(n, "paseo") && !listed(t, n)[importing].Starting })
	freshOffline()
	got := listed(t, n)
	for _, id := range []string{importing, failed} {
		if s, ok := got[id]; !ok || s.Status != proto.StatusOffline || s.Starting || s.StartError != "" {
			t.Fatalf("%s while Paseo is away: listed %v, %+v", id, ok, s)
		}
	}
}
