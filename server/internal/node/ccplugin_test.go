package node

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/filemeta"

	"github.com/shannon0321/jarvis/server/internal/node/harness/claude/peer"

	"github.com/shannon0321/jarvis/server/internal/acceptloop"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/testhome"
)

// pluginSocket serves n's node socket at a short path of its own (the node's own path is the user's), and gives a
// client for it: what the Persona plugin's $.http.fetch is, from this test's process (the claude whose sessions/<pid>.json
// writeOutsideClaude writes). Its cleanup returns once the accept loop and every connection it served have ended: none
// of them reads n, or logs to t, after the test.
func pluginSocket(t *testing.T, n *Node) *http.Client {
	t.Helper()
	path := filepath.Join(testhome.ShortDir(t), "n.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var served sync.WaitGroup
	served.Go(func() {
		acceptloop.Run(ctx, ln, t.Logf, func(c net.Conn) {
			served.Go(func() {
				defer context.AfterFunc(ctx, func() { _ = c.Close() })() // a read blocked on an idle client ends too
				n.serveSock(ctx, c)
			})
		})
	})
	t.Cleanup(func() { cancel(); _ = ln.Close(); served.Wait() })
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		}}}
}

// pluginPost is one request of the plugin's: the status and the JSON answer.
func pluginPost(t *testing.T, c *http.Client, what string, body map[string]any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	res, err := c.Post("http://persona/claude-plugin/v1/"+what, "application/json", strings.NewReader(string(b)))
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out
}

// fakePlugin is Persona's plugin in a session: it polls, and does with each message what its mode says. "submit"
// writes the prompt into the transcript as Claude Code does for a plugin's asUser prompt, then says submitted;
// "queue" writes the queue entry Claude Code writes for one submitted while a turn runs or a dialog waits, then says
// submitted; "refuse" says it did not submit; "silent" takes the message and does nothing.
type fakePlugin struct {
	t          *testing.T
	c          *http.Client
	session    string
	transcript string

	mu    sync.Mutex
	mode  string
	got   []map[string]any
	ready chan struct{} // the first authenticated HTTP poll completed
}

func startFakePlugin(t *testing.T, c *http.Client, session, transcript, mode string) *fakePlugin {
	return startFakePluginAs(t, c, session, transcript, mode, "0.1.0", nil)
}

// startFakePluginAs is startFakePlugin for a plugin of version with capabilities (0.2.0: busy_input, interrupt).
func startFakePluginAs(t *testing.T, c *http.Client, session, transcript, mode, version string, caps []string) *fakePlugin {
	p := &fakePlugin{t: t, c: c, session: session, transcript: transcript, mode: mode, ready: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })
	go func() {
		defer close(done)
		var ready sync.Once
		for ctx.Err() == nil {
			b, _ := json.Marshal(map[string]any{"session_id": session, "plugin_version": version, "engine_version": "2.1.308", "capabilities": caps, "wait_ms": 1000})
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://persona/claude-plugin/v1/poll", strings.NewReader(string(b)))
			res, err := c.Do(req)
			if err != nil {
				select {
				case <-ctx.Done():
				case <-time.After(20 * time.Millisecond):
				}
				continue
			}
			var answer struct {
				Messages []map[string]any `json:"messages"`
			}
			decodeErr := json.NewDecoder(res.Body).Decode(&answer)
			res.Body.Close()
			if res.StatusCode == http.StatusOK && decodeErr == nil {
				ready.Do(func() { close(p.ready) })
			}
			for _, m := range answer.Messages {
				p.take(m)
			}
		}
	}()
	return p
}

func (p *fakePlugin) take(m map[string]any) {
	p.mu.Lock()
	p.got = append(p.got, m)
	mode := p.mode
	p.mu.Unlock()
	text, _ := m["text"].(string)
	switch mode {
	case "submit":
		line, _ := json.Marshal(map[string]any{"type": "user", "uuid": identity.NewUUID(), "sessionId": p.session,
			"timestamp": time.Now().UTC().Format(time.RFC3339Nano), "message": map[string]any{"role": "user", "content": text},
			"origin": map[string]any{"kind": "plugin", "name": "persona", "asUser": true}, "promptSource": "system"})
		f, err := os.OpenFile(p.transcript, os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.Write(append(line, '\n'))
			_ = f.Close()
		}
		pluginPost(p.t, p.c, "ack", map[string]any{"session_id": p.session, "id": m["id"], "submitted": true})
	case "queue":
		line, _ := json.Marshal(map[string]any{"type": "queue-operation", "operation": "enqueue", "sessionId": p.session,
			"timestamp": time.Now().UTC().Format(time.RFC3339Nano), "content": text})
		f, err := os.OpenFile(p.transcript, os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.Write(append(line, '\n'))
			_ = f.Close()
		}
		pluginPost(p.t, p.c, "ack", map[string]any{"session_id": p.session, "id": m["id"], "submitted": true})
	case "refuse":
		pluginPost(p.t, p.c, "ack", map[string]any{"session_id": p.session, "id": m["id"], "submitted": false, "reason": "late"})
	}
}

func (p *fakePlugin) messages() []map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]map[string]any(nil), p.got...)
}

// waitPolling waits until the node has the plugin's poll waiting.
func waitPolling(t *testing.T, n *Node, session string) {
	t.Helper()
	waitFor(t, "the plugin's poll", func() bool {
		return slices.ContainsFunc(n.ccPlugins.Status(nil), func(s peer.PluginStatus) bool {
			return s.SessionID == session && s.Polling
		})
	})
}

func shortPluginWaits(t *testing.T) {
	oldPick, oldSubmit, oldConfirm := ccPluginPickupWait, ccPluginSubmitWait, ccPluginConfirmWait
	ccPluginPickupWait, ccPluginSubmitWait, ccPluginConfirmWait = 500*time.Millisecond, 300*time.Millisecond, 600*time.Millisecond
	t.Cleanup(func() { ccPluginPickupWait, ccPluginSubmitWait, ccPluginConfirmWait = oldPick, oldSubmit, oldConfirm })
}

// The owner's own message to a Claude at rest in the desktop app goes in through Persona's plugin, as the person's
// input: the inbox gets nothing, the answer says so, and the session's row says the plugin is there.
func TestCCPluginTakesTheOwnersMessage(t *testing.T) {
	n, f, home := herdrNode(t)
	noPaneEnv(n)
	shortPeerWait(t, 2*time.Second)
	shortPluginWaits(t)
	p := bgTranscript(t, home, home, sidA, "plan")
	inbox := newFakeInbox(t, p)
	writeOutsideClaude(t, home, sidA, "cli", "idle", inbox, nil)
	f.reply("session.snapshot", snapshot(nil, nil, nil, nil))
	c := pluginSocket(t, n)

	if s := byID(listSessions(t, n))[sidA]; s.Capabilities == nil || s.Capabilities.PluginInput {
		t.Fatalf("plugin_input before any poll: %+v", s.Capabilities)
	}
	plugin := startFakePlugin(t, c, sidA, p, "submit")
	waitPolling(t, n, sidA)
	if s := byID(listSessions(t, n))[sidA]; s.Capabilities == nil || !s.Capabilities.PluginInput || !s.Capabilities.Send {
		t.Fatalf("plugin_input with the plugin polling: %+v", s.Capabilities)
	}

	res, err := request(t, n, "session.send", map[string]any{"session_id": sidA, "text": "yes, go ahead and merge", "client_msg_id": "m-1", "owner_input": true})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if res["ok"] != true || res["delivered_as"] != "user_input" || res["relay_reason"] != nil {
		t.Errorf("answer %v", res)
	}
	if got := plugin.messages(); len(got) != 1 || got[0]["text"] != "yes, go ahead and merge" {
		t.Errorf("the plugin got %v", got)
	}
	if len(inbox.users()) != 0 {
		t.Errorf("the inbox got %v as well", inbox.users())
	}
}

// A send its sender may repeat under one once_id goes once, without a client_msg_id that would make the line read as
// the owner's (bound_todo's Inbox sends, the manager's relays).
func TestSessionSendHonoursOnceID(t *testing.T) {
	n, f, home := herdrNode(t)
	noPaneEnv(n)
	shortPeerWait(t, 2*time.Second)
	p := bgTranscript(t, home, home, sidA, "plan")
	inbox := newFakeInbox(t, p)
	writeOutsideClaude(t, home, sidA, "cli", "idle", inbox, nil)
	f.reply("session.snapshot", snapshot(nil, nil, nil, nil))

	for _, id := range []string{"inbox-run-1", "inbox-run-1", "inbox-run-2"} {
		if _, err := request(t, n, "session.send", map[string]any{"session_id": sidA, "text": "new review comment", "once_id": id}); err != nil {
			t.Fatalf("send %s: %v", id, err)
		}
	}
	if got := len(inbox.users()); got != 2 {
		t.Fatalf("the inbox got %d messages, want 2", got)
	}
}

// Everyone else's message keeps the inbox, the plugin there or not: one without owner_input never reaches the plugin
// and its answer says nothing of the way it went.
func TestCCPluginOnlyForTheOwner(t *testing.T) {
	n, f, home := herdrNode(t)
	noPaneEnv(n)
	shortPeerWait(t, 2*time.Second)
	shortPluginWaits(t)
	p := bgTranscript(t, home, home, sidA, "plan")
	inbox := newFakeInbox(t, p)
	writeOutsideClaude(t, home, sidA, "cli", "idle", inbox, nil)
	f.reply("session.snapshot", snapshot(nil, nil, nil, nil))
	plugin := startFakePlugin(t, pluginSocket(t, n), sidA, p, "submit")
	waitPolling(t, n, sidA)

	res, err := request(t, n, "session.send", map[string]any{"session_id": sidA, "text": "the assistant says hi", "client_msg_id": "m-1"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if res["delivered_as"] != nil || len(plugin.messages()) != 0 || len(inbox.users()) != 1 {
		t.Errorf("answer %v, plugin %v, inbox %d", res, plugin.messages(), len(inbox.users()))
	}
}

// The node hands a session's messages only to the claude that has it open: a poll naming another session is refused,
// and a claude the node does not deliver to this way (one an SDK runs) is told to come back much later.
func TestCCPluginPollsAreTheSessionsOwn(t *testing.T) {
	n, f, home := herdrNode(t)
	noPaneEnv(n)
	p := bgTranscript(t, home, home, sidA, "plan")
	writeOutsideClaude(t, home, sidA, "cli", "idle", newFakeInbox(t, p), nil)
	f.reply("session.snapshot", snapshot(nil, nil, nil, nil))
	c := pluginSocket(t, n)

	status, out := pluginPost(t, c, "poll", map[string]any{"session_id": sidB, "wait_ms": 100})
	if status != http.StatusForbidden || out["error"] != "not_this_session" {
		t.Errorf("another session's poll: %d %v", status, out)
	}
	if status, _ := pluginPost(t, c, "poll", map[string]any{"session_id": "../x", "wait_ms": 100}); status != http.StatusBadRequest {
		t.Errorf("a poll with no session id: %d", status)
	}
	if status, _ := pluginPost(t, c, "nothing", map[string]any{"session_id": sidA}); status != http.StatusNotFound {
		t.Errorf("an unknown request: %d", status)
	}
	status, out = pluginPost(t, c, "poll", map[string]any{"session_id": sidA, "wait_ms": 100})
	if status != http.StatusOK || out["retry_ms"] != nil {
		t.Errorf("its own poll: %d %v", status, out)
	}

	writeOutsideClaude(t, home, sidA, "sdk-ts", "idle", nil, nil)
	status, out = pluginPost(t, c, "poll", map[string]any{"session_id": sidA, "wait_ms": 100})
	if status != http.StatusOK || out["retry_ms"] != float64(ccPluginOtherRetry.Milliseconds()) {
		t.Errorf("an SDK's claude: %d %v", status, out)
	}
}

// claude-plugin.status lists the sessions whose plugin polls, for installers and the doctor.
func TestCCPluginStatus(t *testing.T) {
	n, f, home := herdrNode(t)
	noPaneEnv(n)
	p := bgTranscript(t, home, home, sidA, "plan")
	writeOutsideClaude(t, home, sidA, "cli", "idle", newFakeInbox(t, p), nil)
	f.reply("session.snapshot", snapshot(nil, nil, nil, nil))
	c := pluginSocket(t, n)
	ask := func() map[string]any {
		path := filepath.Join(testhome.ShortDir(t), "n.sock")
		ln, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		go func() {
			if s, err := ln.Accept(); err == nil {
				n.serveSock(context.Background(), s)
			}
		}()
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		fmt.Fprintln(conn, `{"kind":"claude-plugin.status"}`)
		line, _ := bufio.NewReader(conn).ReadBytes('\n')
		out := map[string]any{}
		_ = json.Unmarshal(line, &out)
		return out
	}
	if out := ask(); out["protocol"] != float64(1) || len(out["sessions"].([]any)) != 0 {
		t.Errorf("before a poll: %v", out)
	}
	startFakePlugin(t, c, sidA, p, "submit")
	waitPolling(t, n, sidA)
	out := ask()
	list, _ := out["sessions"].([]any)
	if len(list) != 1 {
		t.Fatalf("status %v", out)
	}
	s := list[0].(map[string]any)
	if s["session_id"] != sidA || s["pid"] != float64(os.Getpid()) || s["plugin_version"] != "0.1.0" || s["engine_version"] != "2.1.308" || s["polling"] != true {
		t.Errorf("status entry %v", s)
	}
}

// Only an HTTP request line is the plugin's; the JSON requests keep their way.
func TestIsHTTPRequestLine(t *testing.T) {
	for line, want := range map[string]bool{
		"POST /claude-plugin/v1/poll HTTP/1.1\r\n": true,
		"GET / HTTP/1.1\r\n":                       true,
		`{"kind":"ping"}` + "\n":                   false,
		"POSTAL\n":                                 false,
	} {
		if isHTTPRequestLine([]byte(line)) != want {
			t.Errorf("%q", line)
		}
	}
}

// A 0.2.0 plugin advertising busy_input and interrupt queues owner follow-ups as user input while a turn runs (setting
// queued: true without touching the peer inbox) and aborts the active turn on OwnerInterrupt.
func TestCCPluginQueuesBusyOwnerMessageAndAbortsTurn(t *testing.T) {
	n, f, home := herdrNode(t)
	noPaneEnv(n)
	shortPeerWait(t, 2*time.Second)
	shortPluginWaits(t)
	p := bgTranscript(t, home, home, sidA, "auto")
	inbox := newFakeInbox(t, p)
	inbox.setMode(peerModeBypass) // would reject/hold unattested peer messages in headless desktop mode
	writeOutsideClaude(t, home, sidA, "cli", "busy", inbox, nil)
	f.reply("session.snapshot", snapshot(nil, nil, nil, nil))
	c := pluginSocket(t, n)

	var mu sync.Mutex
	var queuedMsgs []string
	var interrupts []string
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			b, _ := json.Marshal(map[string]any{
				"session_id":     sidA,
				"plugin_version": "0.2.0",
				"engine_version": "2.1.326",
				"capabilities":   []string{"busy_input", "interrupt"},
				"wait_ms":        1000,
			})
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://persona/claude-plugin/v1/poll", strings.NewReader(string(b)))
			res, err := c.Do(req)
			if err != nil {
				continue
			}
			var answer struct {
				Messages  []map[string]any `json:"messages"`
				Interrupt map[string]any   `json:"interrupt"`
			}
			_ = json.NewDecoder(res.Body).Decode(&answer)
			res.Body.Close()
			if answer.Interrupt != nil {
				id, _ := answer.Interrupt["id"].(string)
				mu.Lock()
				interrupts = append(interrupts, id)
				mu.Unlock()
				pluginPost(t, c, "ack", map[string]any{"session_id": sidA, "id": id, "submitted": true})
			}
			for _, m := range answer.Messages {
				text, _ := m["text"].(string)
				mu.Lock()
				queuedMsgs = append(queuedMsgs, text)
				mu.Unlock()
				line, _ := json.Marshal(map[string]any{
					"type":      "queue-operation",
					"operation": "enqueue",
					"content":   text,
				})
				if tf, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
					_, _ = tf.Write(append(line, '\n'))
					_ = tf.Close()
				}
				pluginPost(t, c, "ack", map[string]any{"session_id": sidA, "id": m["id"], "submitted": true})
			}
		}
	}()
	waitPolling(t, n, sidA)

	res, err := request(t, n, "session.send", map[string]any{
		"session_id":    sidA,
		"text":          "keep going and check tests",
		"client_msg_id": "m-busy-1",
		"owner_input":   true,
	})
	if err != nil {
		t.Fatalf("busy owner send: %v", err)
	}
	if res["ok"] != true || res["delivered_as"] != "user_input" || res["queued"] != true {
		t.Fatalf("busy owner send result: %v", res)
	}

	waitPolling(t, n, sidA)
	writeOutsideClaude(t, home, sidA, "cli", "waiting", inbox, nil)
	if _, err := request(t, n, "session.interrupt", map[string]any{"session_id": sidA}); err != nil {
		t.Fatalf("supervisory interrupt: %v", err)
	}
	mu.Lock()
	gotMsgs, gotInts := append([]string(nil), queuedMsgs...), append([]string(nil), interrupts...)
	mu.Unlock()
	if len(gotMsgs) != 1 || gotMsgs[0] != "keep going and check tests" {
		t.Fatalf("queued messages: %v", gotMsgs)
	}
	if len(gotInts) != 1 {
		t.Fatalf("interrupts: %v", gotInts)
	}
	if len(inbox.users()) != 0 {
		t.Fatalf("peer inbox should not have been used: %v", inbox.users())
	}
}

// When a desktop Claude process starts after an earlier seeded transcript mode (e.g. "auto") with explicit
// --permission-mode=bypassPermissions on its command line, peerSessionClass honors the live process flag.
func TestPeerSessionClassHonorsNewerProcessPermissionMode(t *testing.T) {
	n, _, home := herdrNode(t)
	noPaneEnv(n)
	oldTime := time.Date(2026, 11, 20, 4, 0, 0, 0, time.UTC)
	p := writeTranscript(t, home, home, sidA, oldTime,
		`{"type":"user","permissionMode":"auto","uuid":"u1","timestamp":"2026-11-20T04:00:00Z","cwd":"`+home+`","sessionId":"`+sidA+`","message":{"role":"user","content":"seed"}}`)
	_ = p

	oldArgv := processArgv
	processArgv = func(pid int) ([]string, error) {
		return []string{"claude", "--resume", sidA, "--permission-mode=bypassPermissions"}, nil
	}
	t.Cleanup(func() { processArgv = oldArgv })

	proc := claudeProc{
		pid:        os.Getpid(),
		SessionID:  sidA,
		StartedAt:  oldTime.Add(5 * time.Minute).UnixMilli(),
		Entrypoint: "cli",
		dir:        filepath.Join(home, ".claude", "sessions"),
	}
	if got := peerSessionClass(n, proc, sidA); got != peerModeBypass {
		t.Fatalf("peerSessionClass = %q, want %q", got, peerModeBypass)
	}
}

// A session waiting on a permission prompt or a plan to approve takes the owner's message through a busy_input plugin
// too: Claude Code queues the prompt behind the dialog (measured with 2.1.329), so it goes in as the person's words
// once the dialog is answered, and the answer says it is queued and waits on the computer. Before, it went through the
// inbox, which a bypass session can drop without a trace.
func TestCCPluginQueuesBehindADialog(t *testing.T) {
	n, f, home := herdrNode(t)
	noPaneEnv(n)
	shortPeerWait(t, 2*time.Second)
	shortPluginWaits(t)
	p := bgTranscript(t, home, home, sidA, "plan")
	inbox := newFakeInbox(t, p)
	writeOutsideClaude(t, home, sidA, "cli", "waiting", inbox, map[string]any{"waitingFor": "permission prompt"})
	f.reply("session.snapshot", snapshot(nil, nil, nil, nil))
	plugin := startFakePluginAs(t, pluginSocket(t, n), sidA, p, "queue", "0.2.0", []string{"busy_input", "interrupt"})
	waitPolling(t, n, sidA)

	res, err := request(t, n, "session.send", map[string]any{"session_id": sidA, "text": "use the staging bucket", "client_msg_id": "m-1", "owner_input": true})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if res["ok"] != true || res["delivered_as"] != "user_input" || res["queued"] != true || res["waits_on_computer"] != true {
		t.Errorf("answer %v", res)
	}
	if got := plugin.messages(); len(got) != 1 || got[0]["text"] != "use the staging bucket" {
		t.Errorf("the plugin got %v", got)
	}
	if len(inbox.users()) != 0 {
		t.Errorf("the inbox got %v as well", inbox.users())
	}
}

// Right after the node starts, a session whose claude can have the plugin gets a moment for the plugin's first poll
// (its backoff after the node went away) before the owner's message goes through the inbox as no_plugin.
func TestCCPluginWaitsForARestartedNodesPlugin(t *testing.T) {
	for _, c := range []struct {
		name               string
		installed, fresh   bool
		as, reason         string
		pluginGets, inboxN int
	}{
		{"plugin installed, node just started", true, true, deliveredUserInput, "", 1, 0},
		{"plugin not installed there", false, true, deliveredRelayed, relayNoPlugin, 0, 1},
		{"node running for a while", true, false, deliveredRelayed, relayNoPlugin, 0, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			n, f, home := herdrNode(t)
			noPaneEnv(n)
			shortPeerWait(t, 2*time.Second)
			shortPluginWaits(t)
			oldWait, oldInstalled := ccPluginRejoinWait, ccPluginInstalledFor
			ccPluginRejoinWait = 3 * time.Second
			entered := make(chan struct{})
			var installed sync.Once
			ccPluginInstalledFor = func(_ *Node, dir string) bool {
				present := c.installed && filemeta.SamePath(dir, filepath.Join(home, ".claude"))
				if present {
					installed.Do(func() { close(entered) })
				}
				return present
			}
			t.Cleanup(func() { ccPluginRejoinWait, ccPluginInstalledFor = oldWait, oldInstalled })
			n.bootAt = time.Now()
			if !c.fresh {
				n.bootAt = time.Now().Add(-time.Hour)
			}
			p := bgTranscript(t, home, home, sidA, "plan")
			inbox := newFakeInbox(t, p)
			writeOutsideClaude(t, home, sidA, "cli", "idle", inbox, nil)
			f.reply("session.snapshot", snapshot(nil, nil, nil, nil))
			client := pluginSocket(t, n)
			var plugin *fakePlugin
			params := map[string]any{"session_id": sidA, "text": "carry on", "client_msg_id": "m-1", "owner_input": true}
			var res map[string]any
			var err error
			if c.fresh && c.installed {
				type result struct {
					res map[string]any
					err error
				}
				finished := make(chan result, 1)
				go func() {
					answer, sendErr := request(t, n, "session.send", params)
					finished <- result{answer, sendErr}
				}()
				select {
				case <-entered:
				case early := <-finished:
					t.Fatalf("send finished before waiting for the returning plugin: %v, %v", early.res, early.err)
				}
				plugin = startFakePlugin(t, client, sidA, p, "submit")
				answer := <-finished
				res, err = answer.res, answer.err
			} else {
				res, err = request(t, n, "session.send", params)
				// A plugin arriving after a non-rejoining send must not receive that earlier message.
				plugin = startFakePlugin(t, client, sidA, p, "submit")
				waitPolling(t, n, sidA)
			}
			if err != nil {
				t.Fatalf("send: %v", err)
			}
			if res["delivered_as"] != c.as || (c.reason != "" && res["relay_reason"] != c.reason) {
				t.Errorf("answer %v", res)
			}
			if len(plugin.messages()) != c.pluginGets || len(inbox.users()) != c.inboxN {
				t.Errorf("plugin %v, inbox %d", plugin.messages(), len(inbox.users()))
			}
		})
	}
}
