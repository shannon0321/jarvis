package node

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/claude/peer"
	"github.com/shannon0321/jarvis/server/internal/node/peerreceipt"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A session open in a terminal Persona does not drive lists as running, with its status from its sessions/<pid>.json and its transcript as for
// any session; it can be sent to when its peer inbox is one the node can use, and says why not when it is not.
var peerSeen = peerreceipt.LegacySeen

func TestOutsideClaudeListedLive(t *testing.T) {
	n, f, home := herdrNode(t)
	noPaneEnv(n)
	p := bgTranscript(t, home, home, sidA, "plan the release")
	inbox := newFakeInbox(t, p)
	f.reply("session.snapshot", snapshot(nil, nil, nil, nil))

	for _, c := range []struct{ entrypoint, source string }{
		{"cli", proto.SourceClaudeTerminal},
	} {
		writeOutsideClaude(t, home, sidA, c.entrypoint, "busy", inbox, nil)
		s := byID(listSessions(t, n))[sidA]
		if s.SourceKind != c.source || s.Status != proto.StatusWorking || s.PaneID != "" || s.Title != "plan the release" ||
			s.LastText != "on it" || s.ReadOnlyReason != "" {
			t.Errorf("%s: %+v", c.entrypoint, s)
		}
		// The inbox accepts messages. Native control requires the plugin or a terminal.
		if cp := s.Capabilities; cp == nil || !cp.Read || !cp.Send || cp.Interrupt || cp.Approve || cp.Terminal || cp.Attach ||
			cp.Modes == nil || *cp.Modes || cp.QueueEdit == nil || *cp.QueueEdit || cp.QueueSendNow == nil || *cp.QueueSendNow {
			t.Errorf("%s capabilities = %+v", c.entrypoint, cp)
		}
	}

	for status, want := range map[string]string{"idle": proto.StatusIdle, "waiting": proto.StatusBlocked, "later": proto.StatusUnknown} {
		writeOutsideClaude(t, home, sidA, "cli", status, inbox, nil)
		s := byID(listSessions(t, n))[sidA]
		if s.Status != want {
			t.Errorf("status %s: listed %s, want %s", status, s.Status, want)
		}
		if (status == "waiting") != (s.AttentionReason == proto.AttentionClaudeComputer) {
			t.Errorf("status %s: attention %q", status, s.AttentionReason)
		}
	}

	// No inbox (an older Claude Code, or the feature off there): listed, read-only, saying why.
	writeOutsideClaude(t, home, sidA, "cli", "idle", nil, nil)
	if s := byID(listSessions(t, n))[sidA]; s.Capabilities == nil || s.Capabilities.Send || s.ReadOnlyReason != proto.ReadOnlyClaudeNoInbox {
		t.Errorf("no inbox: %+v", s)
	}
	// An inbox whose protocol the node does not speak.
	writeOutsideClaude(t, home, sidA, "cli", "idle", inbox, map[string]any{"peerProtocol": 2})
	if s := byID(listSessions(t, n))[sidA]; s.Capabilities.Send || s.ReadOnlyReason != proto.ReadOnlyClaudeInbox {
		t.Errorf("unknown protocol: %+v", s)
	}
	// A claude run from the SDK, or one that exited: not listed live.
	writeOutsideClaude(t, home, sidA, "sdk-ts", "busy", inbox, nil)
	if s, ok := byID(listSessions(t, n))[sidA]; ok && s.Status != proto.StatusOffline {
		t.Errorf("SDK claude listed live: %+v", s)
	}
	_ = os.Remove(filepath.Join(home, ".claude", "sessions", strconv.Itoa(os.Getpid())+".json"))
	writeClaudeProc(t, home, 999999, map[string]any{"sessionId": sidA, "cwd": home, "kind": "interactive", "entrypoint": "cli", "status": "busy"})
	if s, ok := byID(listSessions(t, n))[sidA]; ok && s.Status != proto.StatusOffline {
		t.Errorf("exited claude listed live: %+v", s)
	}
}

// Claude Code's queue edit and send-now are keys on its own screen: for a session the desktop app has open (no pane)
// a call that comes anyway is refused with its reason rather than failing as not running, which the hub answers with
// 502 (#12789). A session no claude has open still fails as before.
func TestOutsideClaudeQueueCallsWithoutPane(t *testing.T) {
	n, f, home := herdrNode(t)
	noPaneEnv(n)
	p := bgTranscript(t, home, home, sidA, "plan the release")
	f.reply("session.snapshot", snapshot(nil, nil, nil, nil))
	writeOutsideClaude(t, home, sidA, "cli", "busy", newFakeInbox(t, p), nil)

	ctx := context.Background()
	if err := n.sendQueuedNow(ctx, sidA); codeOf(err) != "send_now_unsupported" {
		t.Errorf("send now: %v", err)
	}
	if _, err := n.editQueue(ctx, sidA, []int{0}); codeOf(err) != "queue_edit_unsupported" {
		t.Errorf("edit: %v", err)
	}
	if err := n.sendQueuedNow(ctx, sidB); err == nil || codeOf(err) != "" {
		t.Errorf("a session no claude has open: %v", err)
	}
}

// A claude in a pane its engine lists with a claude in it is that engine's, not one outside. A claude whose pane
// variable names a pane no engine lists as a claude (a pane herdr does not list, a claude its process scan missed) is
// listed live as a terminal claude, never left to the offline list.
func TestClaudeInEnginePaneNotOutside(t *testing.T) {
	n, f, home := herdrNode(t)
	n.paneEnv = func(int) map[string]string { return map[string]string{herdrPaneEnv: "w9:p9"} }
	p := bgTranscript(t, home, home, sidA, "inside")
	writeOutsideClaude(t, home, sidA, "cli", "busy", newFakeInbox(t, p), nil)
	f.reply("session.snapshot", snapshot(nil, nil, []any{claudeAgent("", proto.StatusWorking, "w9:p9", "w9:t9", "w9", home, "")}, nil))
	if s, ok := byID(listSessions(t, n))[sidA]; ok && s.SourceKind != "" {
		t.Errorf("a claude in an engine pane listed as outside: %+v", s)
	}

	// A herdr pane herdr does not list: nothing lists it. Just seen, it is left to its engine for a moment (an engine
	// reports a claude typed into its pane a little after it starts); then it is a live terminal claude.
	n.paneEnv = func(int) map[string]string { return map[string]string{herdrPaneEnv: "w8:p8"} }
	f.reply("session.snapshot", snapshot(nil, nil, nil, nil))
	if s, ok := byID(listSessions(t, n))[sidA]; ok && s.SourceKind != "" {
		t.Errorf("a claude just seen in an engine pane listed as outside: %+v", s)
	}
	oldGrace := outsidePaneGrace
	outsidePaneGrace = 0
	t.Cleanup(func() { outsidePaneGrace = oldGrace })
	if s := byID(listSessions(t, n))[sidA]; s.SourceKind != proto.SourceClaudeTerminal || s.Status != proto.StatusWorking {
		t.Errorf("a claude in a pane no engine lists: %+v", s)
	}
	// The pane is listed but its engine saw no claude there (its scan missed it): still live.
	n.paneEnv = func(int) map[string]string { return map[string]string{herdrPaneEnv: "w9:p9"} }
	f.reply("session.snapshot", snapshot(nil, nil, []any{agentOf("", "", "", "w9:p9", "w9:t9", "w9", home, "")}, nil))
	if s := byID(listSessions(t, n))[sidA]; s.SourceKind != proto.SourceClaudeTerminal || s.Status != proto.StatusWorking {
		t.Errorf("a claude in a pane whose engine saw no claude: %+v", s)
	}
}

// A message from the phone goes through the inbox: the auth line first (with the token from the key file), then the
// message, wrapped and signed as Persona's, for this session. It counts once the session wrote that it took it; herdr
// is never asked to start anything.
func TestOutsideClaudeSend(t *testing.T) {
	n, f, home := herdrNode(t)
	noPaneEnv(n)
	shortPeerWait(t, 3*time.Second)
	p := bgTranscript(t, home, home, sidA, "plan")
	inbox := newFakeInbox(t, p)
	writeOutsideClaude(t, home, sidA, "cli", "busy", inbox, nil)
	f.reply("session.snapshot", snapshot(nil, nil, nil, nil))
	f.reset()
	if _, err := request(t, n, "session.send", map[string]any{"session_id": sidA, "text": "reply with OK\nand nothing else", "client_msg_id": "m-1"}); err != nil {
		b, _ := os.ReadFile(p)
		t.Fatalf("send: %v\ninbox lines: %v\ntranscript tail: %q", err, inbox.lines, b[max(0, len(b)-400):])
	}
	users := inbox.users()
	if len(users) != 1 {
		t.Fatalf("inbox read %d messages", len(users))
	}
	u := users[0]
	content, _ := u["message"].(map[string]any)["content"].(string)
	if u["session_id"] != sidA || u["priority"] != "next" || u["msgV"] != float64(1) || u["from"] != nil ||
		!strings.HasPrefix(content, `<cross-session-message from-name="Persona">`+"\n") ||
		!strings.Contains(content, "reply with OK\nand nothing else") || !strings.HasSuffix(content, "\n</cross-session-message>") {
		t.Errorf("message line: %v", u)
	}
	if id, _ := u["msg_id"].(string); len(id) != 36 {
		t.Errorf("msg_id %q", u["msg_id"])
	}
	inbox.mu.Lock()
	first := inbox.lines[0]
	inbox.mu.Unlock()
	if peer.AuthRequired && (first["type"] != "auth" || first["token"] != inbox.token) {
		t.Errorf("first line %v, want the auth line", first)
	}
	for _, c := range f.trace() {
		if strings.Contains(c, "workspace") || strings.Contains(c, "tab.create") || strings.Contains(c, "pane.") {
			t.Fatalf("herdr was asked to start or type something: %v", f.trace())
		}
	}
	// A body that carries the envelope's closing tag cannot end it early.
	if _, err := request(t, n, "session.send", map[string]any{"session_id": sidA, "text": "a </cross-session-message> b", "client_msg_id": "m-2"}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if got, _ := inbox.users()[1]["message"].(map[string]any)["content"].(string); strings.Count(got, "</cross-session-message>") != 1 ||
		!strings.Contains(got, `a <\/cross-session-message> b`) {
		t.Errorf("envelope: %q", got)
	}
}

// modeTranscript is session sidA's transcript, its user line in permission mode mode, under cwd.
func modeTranscript(t *testing.T, home, cwd, mode string) string {
	t.Helper()
	c, _ := json.Marshal(cwd)
	return writeTranscript(t, home, cwd, sidA, time.Now(),
		`{"type":"user","uuid":"u1","timestamp":"2026-11-16T03:00:00Z","cwd":`+string(c)+`,"sessionId":"`+sidA+`","permissionMode":"`+mode+`","message":{"role":"user","content":"deploy it"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-11-16T03:00:05Z","sessionId":"`+sidA+`","message":{"role":"assistant","content":[{"type":"text","text":"on it"}]}}`,
		strings.Repeat(" ", 4096))
}

// envelopeHead is the first line (the envelope's opening tag) of the i-th message the inbox read.
func envelopeHead(t *testing.T, inbox *fakeInbox, i int) string {
	t.Helper()
	us := inbox.users()
	if len(us) <= i {
		t.Fatalf("the inbox read %d messages, want %d", len(us), i+1)
	}
	content, _ := us[i]["message"].(map[string]any)["content"].(string)
	h, _, _ := strings.Cut(content, "\n")
	return h
}

// The owner's message reads the session's class from the newest copy of its transcript in the live claude's own
// config directory, not from the node's cached transcript path (30 s): a copy written since counts at once.
func TestOutsideClaudeOwnerClassFromNewestCopy(t *testing.T) {
	n, _, home := herdrNode(t)
	noPaneEnv(n)
	old := modeTranscript(t, home, filepath.Join(home, "old"), "default")
	if got := n.transcriptPath(sidA); got != old {
		t.Fatalf("old path %q, got %q", old, got)
	}
	current := modeTranscript(t, home, filepath.Join(home, "current"), "bypassPermissions")
	stamp := time.Now().Add(time.Minute)
	if err := os.Chtimes(current, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	writeOutsideClaude(t, home, sidA, "cli", "idle", nil, nil)
	c, ok := n.outsideClaude(sidA)
	if !ok {
		t.Fatal("no outside claude")
	}
	if got := peerSessionClass(n, c, sidA); got != peerModeBypass {
		t.Errorf("class with an older copy cached: %q", got)
	}
}

// The envelope is one Claude Code 2.1.326 parses, with from-mode read back as stated, and a body carrying the closing
// tag still parses as one message.
func TestPeerEnvelopeParsedAsClaudeCodeDoes(t *testing.T) {
	for _, mode := range []string{"", peerModeBypass} {
		env := peer.Envelope("hello\na </cross-session-message> b", mode)
		m := claudeEnvelopeRe.FindStringSubmatch(env)
		if m == nil || m[4] != "Persona" || m[5] != mode || m[7] != `hello`+"\n"+`a <\/cross-session-message> b` {
			t.Errorf("from-mode %q: %q parsed as %q", mode, env, m)
		}
	}
	if !claudeTakes(peerModeBypass, peer.Envelope("x", peerModeBypass)) || claudeTakes(peerModeBypass, peer.Envelope("x", "")) ||
		!claudeTakes("prompting", peer.Envelope("x", "")) || claudeTakes("prompting", peer.Envelope("x", peerModeBypass)) {
		t.Error("claudeTakes does not follow Claude Code's rule")
	}
}

// A session waiting on a permission prompt or another dialog takes the message into its queue, but reads it only once
// that is answered at the computer: the send succeeds and says so (waits_on_computer); one that is working or idle
// does not. (One waiting on its own question takes the message as the answer: claudepeer_stop_test.go.)
func TestOutsideClaudeSendBehindDialog(t *testing.T) {
	n, f, home := herdrNode(t)
	noPaneEnv(n)
	shortPeerWait(t, 3*time.Second)
	p := bgTranscript(t, home, home, sidA, "plan")
	inbox := newFakeInbox(t, p)
	f.reply("session.snapshot", snapshot(nil, nil, nil, nil))
	for i, c := range []struct {
		status string
		waits  bool
	}{{"waiting", true}, {"busy", false}, {"idle", false}} {
		writeOutsideClaude(t, home, sidA, "cli", c.status, inbox, nil)
		res, err := request(t, n, "session.send", map[string]any{"session_id": sidA, "text": "why nothing to tap? " + c.status,
			"client_msg_id": "m-" + strconv.Itoa(i)})
		if err != nil {
			t.Fatalf("%s: %v", c.status, err)
		}
		if res["ok"] != true || (res["waits_on_computer"] == true) != c.waits {
			t.Errorf("%s: answer %v", c.status, res)
		}
	}
}

// Refusals say why and send nothing, never falling back to a second claude: no key file (Windows needs its token), an
// inbox that is not there, an unknown protocol, a slash command (the inbox runs none), a message too long for a line.
func TestOutsideClaudeSendRefusals(t *testing.T) {
	n, f, home := herdrNode(t)
	noPaneEnv(n)
	shortPeerWait(t, 300*time.Millisecond)
	p := bgTranscript(t, home, home, sidA, "plan")
	inbox := newFakeInbox(t, p)
	f.reply("session.snapshot", snapshot(nil, nil, nil, nil))
	sent := 0
	send := func(text string) error {
		f.reset()
		sent++ // each its own client_msg_id: a send that went is remembered by its id
		_, err := request(t, n, "session.send", map[string]any{"session_id": sidA, "text": text, "client_msg_id": "m-" + strconv.Itoa(sent)})
		for _, c := range f.trace() {
			if strings.Contains(c, "tab.create") || strings.Contains(c, "pane.") {
				t.Fatalf("herdr was asked to start or type something: %v", f.trace())
			}
		}
		return err
	}

	writeOutsideClaude(t, home, sidA, "cli", "idle", inbox, map[string]any{"peerProtocol": 2})
	if err := send("hi"); !isRefusal(err, peer.Unsupported) {
		t.Errorf("unknown protocol: %v", err)
	}

	writeOutsideClaude(t, home, sidA, "cli", "idle", inbox, nil)
	if err := send("/model opus"); !isRefusal(err, peerCommand) {
		t.Errorf("slash command: %v", err)
	}
	if err := send(strings.Repeat("x", peer.LineLimit)); !isRefusal(err, peer.TooLong) {
		t.Errorf("too long: %v", err)
	}

	writeOutsideClaude(t, home, sidA, "cli", "idle", inbox, map[string]any{"messagingSocketPath": goneInboxPath(inbox.path)})
	if err := send("hi"); !isRefusal(err, peer.Unreachable) {
		t.Errorf("no inbox there: %v", err)
	}

	if peer.AuthRequired {
		writeOutsideClaude(t, home, sidA, "cli", "idle", inbox, nil)
		_ = os.Remove(filepath.Join(home, ".claude", "sessions", peer.KeyName(os.Getpid(), inbox.path)))
		if err := send("hi"); !isRefusal(err, peer.Unreachable) {
			t.Errorf("no key: %v", err)
		}
	}
	if len(inbox.users()) != 0 {
		t.Errorf("the inbox read %d messages", len(inbox.users()))
	}

	// No inbox at all (an older Claude Code): refused as open elsewhere, as before.
	writeOutsideClaude(t, home, sidA, "cli", "idle", nil, nil)
	if err := send("hi"); !isRefusal(err, openElsewhere) {
		t.Errorf("no inbox: %v", err)
	}
}

// A line longer than peerSeen decodes (a user line with pasted images inline, a large tool result) is read past: the
// queue-operation after it still counts, and nothing is made up when none follows.
func TestPeerSeenPastALongLine(t *testing.T) {
	long := `{"type":"user","message":{"content":"` + strings.Repeat("A", 9<<20) + `"}}` + "\n"
	taken := `{"type":"queue-operation","operation":"enqueue","content":"say \"hi\""}` + "\n"
	for _, c := range []struct {
		name, after string
		want        bool
	}{
		{"taken after it", taken, true},
		{"nothing after it", `{"type":"assistant","message":{"content":"ok"}}` + "\n", false},
		{"taken, no newline yet", strings.TrimSuffix(taken, "\n"), true},
	} {
		p := filepath.Join(t.TempDir(), "s.jsonl")
		if err := os.WriteFile(p, []byte(`{"type":"summary"}`+"\n"+long+c.after), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := peerSeen(p, int64(len(`{"type":"summary"}`)+1), `say "hi"`); got != c.want {
			t.Errorf("%s: peerSeen = %v, want %v", c.name, got, c.want)
		}
	}
	// A long line that fits is still decoded: a peer's message with a long body.
	p := filepath.Join(t.TempDir(), "s.jsonl")
	body := `say "hi" ` + strings.Repeat("x", 200<<10)
	line, _ := json.Marshal(map[string]any{"type": "user", "origin": map[string]string{"kind": "peer", "body": body}})
	if err := os.WriteFile(p, append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if !peerSeen(p, 0, `say "hi"`) {
		t.Error("a 200 KiB peer line was not decoded")
	}
}

// A message sent through a claude's inbox comes back in its transcript as a peer's message signed Persona (a hidden
// line when the session rested, a queued command while it worked): that line is the send's copy, tied to its
// client_msg_id, while another Claude session's message with the same words is not.
func TestEchoTiesAPeerSend(t *testing.T) {
	t0 := time.Now()
	var l echoLog
	l.expect(echoRecord{SessionID: "s", ClientMsgID: "P", Text: "reply with OK", SentAt: t0, AfterSeq: 1})
	l.expect(echoRecord{SessionID: "s", ClientMsgID: "Q", Text: "and then stop", SentAt: t0, AfterSeq: 1})
	peer := func(uuid, from, body string) string {
		return `{"type":"user","uuid":"` + uuid + `","timestamp":"` + t0.Add(time.Second).UTC().Format(time.RFC3339Nano) +
			`","isMeta":true,"message":{"role":"user","content":"Another Claude session sent a message:\n<cross-session-message from-name=\"` +
			from + `\">\n` + body + `\n</cross-session-message>"},"origin":{"kind":"peer","name":"` + from + `","body":"` + body + `"}}`
	}
	queued := `{"type":"attachment","uuid":"q1","timestamp":"` + t0.Add(2*time.Second).UTC().Format(time.RFC3339Nano) +
		`","attachment":{"type":"queued_command","prompt":"<cross-session-message from-name=\"Persona\">\nand then stop\n</cross-session-message>","origin":{"kind":"peer","name":"Persona","body":"and then stop"}}}`
	items := echoItems(t,
		assistantLine("a0", t0.Add(-time.Second), "working"),
		peer("o1", "release-bot", "reply with OK"), // another session, same words: not this send
		peer("p1", "Persona", "reply with OK"),
		queued,
	)
	l.match("s", echoInTranscript, items)
	sameTags(t, l.tag("s", echoInTranscript, items), map[string]string{"p1#0": "P", "q1#0": "Q"})
}

// A mode or effort change for a Claude outside Persona's terminals is refused with a reason that says where to change
// it (#1843): the peer inbox takes messages only and no message gives it a pane, so "send a message first" was wrong.
// A session nothing runs keeps the not-running refusal, now with a code the hub words in the request's language.
func TestOutsideClaudeModesRefused(t *testing.T) {
	n, f, home := herdrNode(t)
	noPaneEnv(n)
	p := bgTranscript(t, home, home, sidA, "plan the release")
	inbox := newFakeInbox(t, p)
	f.reply("session.snapshot", snapshot(nil, nil, nil, nil))
	for _, entrypoint := range []string{"cli"} {
		writeOutsideClaude(t, home, sidA, entrypoint, "idle", inbox, nil)
		for _, m := range []map[string]any{{"permission_mode": "plan"}, {"effort": "high"}, {"model": "opus"}} {
			m["session_id"] = sidA
			if _, err := request(t, n, "session.modes", m); !isRefusal(err, proto.CodeModesOnComputer) {
				t.Errorf("%s %v: %v", entrypoint, m, err)
			}
		}
	}
	_ = os.Remove(filepath.Join(home, ".claude", "sessions", strconv.Itoa(os.Getpid())+".json"))
	if _, err := request(t, n, "session.modes", map[string]any{"session_id": sidA, "permission_mode": "plan"}); !isRefusal(err, proto.CodeModesNotRunning) {
		t.Errorf("not running: %v", err)
	}
}

func TestOwnerInputExactRejectsDuplicateKeys(t *testing.T) {
	for _, params := range []string{
		`{"owner_input":true,"owner_input":true}`,
		`{"owner_input":false,"owner_input":true}`,
		`{"owner_input":false,"owner\u005finput":true}`,
		`{"OWNER_INPUT":false,"owner_input":true}`,
		`{"owner_input":true}{}`,
	} {
		if ownerInputExact(json.RawMessage(params)) {
			t.Errorf("accepted invalid owner mark: %s", params)
		}
	}
	if !ownerInputExact(json.RawMessage(`{"owner_input":true,"nested":{"owner_input":false}}`)) {
		t.Error("a nested key counted as a top-level owner mark")
	}
}
