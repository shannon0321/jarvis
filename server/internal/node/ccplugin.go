package node

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/filemeta"

	"github.com/shannon0321/jarvis/server/internal/node/harness/claude/peer"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Persona's Claude Code plugin (internal/claudeplugin/plugin; docs/integrations/claude-integration.md "Owner input
// through the Persona plugin"). A claude outside Persona's terminals — a terminal no engine runs, a background
// session — has no pane to type into, and its peer inbox tells the model that what comes through it is
// another session's, never the person's approval. The plugin, loaded in such a claude, asks this node for messages,
// owner turn interrupts and session-scoped model / effort overrides over the node socket while the session lives:
// messages go in with $.prompt.submit({asUser: true}), interrupts abort the active main-loop turn, and model / effort
// overrides rewrite main-loop turn.step calls without touching global settings files.
//
// Only the owner's own messages go that way (session.send's owner_input, which the devices manager sets for a message
// typed in the owner's app, devices.go ownerInputParams). With the plugin's busy_input capability they go at rest and
// while a turn runs; an older plugin gets them only at rest. One waiting on a dialog gets the message through the inbox
// as before (it queues there, or answers its question), and so does everyone else's message. Owner-attested interrupts
// use the plugin's interrupt capability, with the inbox as fallback. When the plugin does not take a message in time or
// says it did not submit it, it goes through the inbox too, and session.send says which way it went (delivered_as,
// relay_reason).
//
// The wire is HTTP/1.1 on the node socket (serveCCPluginHTTP), since a plugin's only local transport is $.http.fetch over
// a Unix socket: POST /claude-plugin/v1/poll and /ack, JSON both ways (the plugin's README.md). The node answers only
// the claude process that has the session open: the socket's other end, as the system names it (ccPluginPeerPID), must
// be the pid of that session's sessions/<pid>.json. No other process of the user, and no other session, can take a
// session's messages; and nothing that comes in on the socket ever becomes a message, which only session.send makes.

// ccPluginProtocol is the plugin protocol this node speaks (claude-plugin.status).
const ccPluginProtocol = 1

// ccPluginPrefix leads the plugin's endpoints.
const ccPluginPrefix = "/claude-plugin/v1/"

const (
	// ccPluginPollMost bounds how long a poll is held: under the 30 s after which Claude Code's fetch gives up.
	ccPluginPollMost = 25 * time.Second
	// ccPluginOtherRetry is how long a claude whose session the node does not deliver to this way (one in an engine's
	// pane, the assistant's own, an SDK's) waits before it asks again.
	ccPluginOtherRetry = 5 * time.Minute
	// ccPluginStrangerRetry is how long a caller the node does not take for the session it names waits: a claude that
	// has not written its sessions/<pid>.json yet asks again soon.
	ccPluginStrangerRetry = 15 * time.Second
	// ccPluginBodyMost bounds a request's body, and ccPluginRequestMost the whole request with its headers.
	ccPluginBodyMost    = 64 << 10
	ccPluginRequestMost = 256 << 10
)

var (
	// ccPluginPickupWait is how long a message waits for the session's plugin to take it: an idle plugin's next poll
	// comes within moments of the last one ending.
	ccPluginPickupWait = 3 * time.Second
	// ccPluginRejoinWindow and ccPluginRejoinWait: for this long after the node started, a session whose claude can
	// have the plugin (it is installed in that claude's config directory) but has not polled this node yet gets up to
	// ccPluginRejoinWait for its first poll. A node that just restarted (an update, a deploy) knows no plugin until
	// each polls again, which a plugin's backoff after the node went away puts a few seconds off; a message sent then
	// went through the inbox (no_plugin), where a busy session can drop it without a trace.
	ccPluginRejoinWindow = 3 * time.Minute
	ccPluginRejoinWait   = 10 * time.Second
	// ccPluginSubmitWait is the deadline the plugin gets: it submits nothing later than this after it was handed over.
	ccPluginSubmitWait = 5 * time.Second
	// ccPluginConfirmWait is how long the node looks for the prompt in the transcript, past ccPluginSubmitWait: only a
	// message the plugin can no longer submit goes through the inbox instead.
	ccPluginConfirmWait = 10 * time.Second
)

// What session.send says about how a message for the owner went in (delivered_as), and why it went through the inbox
// (relay_reason). Only messages that carried owner_input to a claude outside Persona's terminals have them.
const (
	deliveredUserInput = "user_input" // the plugin submitted it as the person's words
	deliveredRelayed   = "relayed"    // through the session's peer inbox, as another session's message

	relayNoPlugin = "no_plugin" // no plugin polls from this session's claude
	relayBusy     = "busy"      // the session is in a state the plugin does not deliver in (its status file says neither)
	// relayOutdated: the session works or waits on a dialog, and the plugin it loaded is one from before busy_input
	// (0.1.0): it would hold its poll until the turn ends. Claude Code keeps the plugin a session loaded until that
	// session starts again (an update says "Restart to apply changes"), so the app says what to do on the computer.
	relayOutdated    = "plugin_outdated"
	relayUnavailable = "plugin_unavailable" // the plugin did not take it in time
	relayRefused     = "plugin_refused"     // the plugin took it and did not submit it
	relayUnconfirmed = "plugin_unconfirmed" // taken, and nothing showed it went in before its deadline
)

// ccPluginServes: the node hands the owner's messages to the plugin in claude c, a claude outside Persona's terminals
// (a variable so the live test can serve the stream-json claude it starts, which an SDK's entrypoint names).
var ccPluginServes = func(n *Node, c claudeProc) bool { return n.outsideSource(c) != "" }

// ccPluginInput: session id, open in claude pid, has the plugin (its session row's capabilities.plugin_input).
func (n *Node) ccPluginInput(id string, pid int) bool {
	return n.ccPlugins.Present(id, pid)
}

// ccPluginSettingsCapable: session id, open in claude pid, has a polling plugin that supports session-scoped
// model / effort switching.
func (n *Node) ccPluginSettingsCapable(id string, pid int) bool {
	return n.ccPlugins.SettingsCapable(id, pid)
}

// ccPluginSetSettings sends a session-scoped model / effort switch to a live outside Claude session via Persona's
// plugin.
func (n *Node) ccPluginSetSettings(ctx context.Context, id, model, effort string) (handled bool, err error) {
	if c, ok := n.outsideClaude(id); ok && n.outsidePane(c) == "" {
		if !n.ccPlugins.SettingsCapable(id, c.pid) {
			return false, nil
		}
		upd := peer.PluginSettings{
			ID:     strings.ReplaceAll(identity.NewUUID(), "-", ""),
			Model:  model,
			Effort: effort,
		}
		acks := n.ccPlugins.Expect(id, upd.ID)
		defer n.ccPlugins.Settle(id, upd.ID)
		if !n.ccPlugins.HandOver(ctx, id, c.pid, peer.PluginDelivery{Messages: []peer.PluginMessage{}, Settings: &upd}, ccPluginPickupWait) {
			// Poll is momentarily reconnecting: queue it for the next poll rather than dropping the user's pick.
			n.ccPlugins.QueueSettings(id, model, effort)
			return true, nil
		}
		timer := time.NewTimer(ccPluginSubmitWait)
		defer timer.Stop()
		select {
		case a := <-acks:
			if !a.Submitted {
				return true, fmt.Errorf("claude plugin rejected settings (%s)", a.Reason)
			}
			return true, nil
		case <-timer.C:
			return true, nil
		case <-ctx.Done():
			return true, ctx.Err()
		}
	}
	return false, nil
}

// ccPluginInstalledFor: Persona's plugin is installed and on in Claude Code config directory dir, so a claude started
// there since has it loaded (a variable: tests stand in for the installer's status).
var ccPluginInstalledFor = func(n *Node, dir string) bool {
	st := n.claudePluginStatus()
	if st == nil {
		return false
	}
	for _, d := range st.ConfigDirs {
		if (d.State == proto.ClaudePluginInstalled || d.State == proto.ClaudePluginOutdated) && filemeta.SamePath(d.Path, dir) {
			return true
		}
	}
	return false
}

// ccPluginRejoined: no plugin of session id's claude c has polled this node yet, the node started a moment ago, and c
// can have one (ccPluginRejoinWindow); true once its first poll came within ccPluginRejoinWait.
func (n *Node) ccPluginRejoined(ctx context.Context, c claudeProc, id string) bool {
	if time.Since(n.bootAt) > ccPluginRejoinWindow || c.dir == "" || !ccPluginInstalledFor(n, filepath.Dir(c.dir)) {
		return false
	}
	deadline := time.Now().Add(ccPluginRejoinWait)
	for !n.ccPlugins.Present(id, c.pid) {
		if time.Now().After(deadline) {
			log.Printf("send %s: claude %d can have Persona's plugin and none polled within %s of this node starting", id, c.pid, ccPluginRejoinWait)
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
	return true
}

// withOwnerRoute adds how the owner's message went (delivered_as, relay_reason) to a send's coded error, as a send that
// went says them in its answer: a message the inbox read and the session did not take still says why it went through
// the inbox (an outdated plugin, none), so the app can say what would have delivered it. Other errors are as they are.
func withOwnerRoute(err error, owner *ownerDelivery) error {
	var re *rpc.Error
	if owner == nil || owner.as == "" || !errors.As(err, &re) || re.Code == "" {
		return err
	}
	data := map[string]any{}
	if len(re.Data) > 0 && json.Unmarshal(re.Data, &data) != nil {
		return err
	}
	data["delivered_as"] = owner.as
	if owner.reason != "" {
		data["relay_reason"] = owner.reason
	}
	b, merr := json.Marshal(data)
	if merr != nil {
		return err
	}
	out := *re
	out.Data = b
	return &out
}

// ccPluginStatusNow is claude-plugin.status's answer.
func (n *Node) ccPluginStatusNow() map[string]any {
	live := map[string]int{}
	for _, c := range n.liveClaudes() {
		live[c.SessionID] = c.pid
	}
	return map[string]any{"protocol": ccPluginProtocol, "sessions": n.ccPlugins.Status(live)}
}

// isHTTPRequestLine: the socket's first line is an HTTP request's (the plugin's), not a JSON request.
func isHTTPRequestLine(line []byte) bool {
	return bytes.HasPrefix(line, []byte("POST /")) || bytes.HasPrefix(line, []byte("GET /"))
}

// serveCCPluginHTTP answers one HTTP request on the node socket: the plugin's. first is the request's start, already
// read; rest the connection's reader after it.
func (n *Node) serveCCPluginHTTP(ctx context.Context, c net.Conn, first []byte, rest *bufio.Reader) {
	// A request is small: its line, a few headers and a body of at most ccPluginBodyMost. What is past this bound is
	// never read, so no caller makes the node keep more.
	br := bufio.NewReader(io.LimitReader(io.MultiReader(bytes.NewReader(first), rest), ccPluginRequestMost))
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	body, err := io.ReadAll(io.LimitReader(req.Body, ccPluginBodyMost+1))
	if err != nil || len(body) > ccPluginBodyMost {
		writeCCPluginHTTP(c, http.StatusRequestEntityTooLarge, map[string]any{"error": "too_large"})
		return
	}
	// The plugin going away (its session ended, a reload) ends a poll it left waiting.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		_, _ = br.ReadByte()
		cancel()
	}()
	status, out := n.ccPluginRequest(ctx, c, req.Method, req.URL.Path, body)
	writeCCPluginHTTP(c, status, out)
}

// ccPluginRequest is one of the plugin's requests, answered with a status and a JSON body.
func (n *Node) ccPluginRequest(ctx context.Context, c net.Conn, method, path string, body []byte) (int, any) {
	what, ok := strings.CutPrefix(path, ccPluginPrefix)
	if !ok || method != http.MethodPost || (what != "poll" && what != "ack") {
		return http.StatusNotFound, map[string]any{"error": "unknown"}
	}
	var in struct {
		SessionID     string   `json:"session_id"`
		PluginVersion string   `json:"plugin_version"`
		EngineVersion string   `json:"engine_version"`
		Capabilities  []string `json:"capabilities"`
		WaitMS        int64    `json:"wait_ms"`
		ID            string   `json:"id"`
		Submitted     bool     `json:"submitted"`
		Reason        string   `json:"reason"`
	}
	if json.Unmarshal(body, &in) != nil || !validID(in.SessionID) {
		return http.StatusBadRequest, map[string]any{"error": "invalid"}
	}
	pid, err := ccPluginPeerPID(c)
	if err != nil || pid <= 0 {
		// A system that does not say who is at the other end: nothing is handed to anyone.
		return http.StatusForbidden, map[string]any{"error": "peer_unknown", "retry_ms": ccPluginOtherRetry.Milliseconds()}
	}
	claude, ok := n.liveClaudeOf(pid)
	if !ok || claude.SessionID != in.SessionID {
		return http.StatusForbidden, map[string]any{"error": "not_this_session", "retry_ms": ccPluginStrangerRetry.Milliseconds()}
	}
	if what == "ack" {
		n.ccPlugins.Acked(in.SessionID, pid, in.ID, peer.PluginAck{Submitted: in.Submitted, Reason: clipReason(in.Reason)})
		return http.StatusOK, map[string]any{"ok": true}
	}
	if !ccPluginServes(n, claude) {
		// A pane's claude takes typing, and the assistant's or an SDK's is driven by its own host: none of them gets
		// messages this way.
		return http.StatusOK, map[string]any{"messages": []peer.PluginMessage{}, "retry_ms": ccPluginOtherRetry.Milliseconds()}
	}
	wait := time.Duration(in.WaitMS) * time.Millisecond
	if wait <= 0 || wait > ccPluginPollMost {
		wait = ccPluginPollMost
	}
	caps := peer.PluginCaps{
		BusyInput: slices.Contains(in.Capabilities, "busy_input"),
		Interrupt: slices.Contains(in.Capabilities, "interrupt"),
		Settings:  slices.Contains(in.Capabilities, "settings"),
	}
	poll, done, immediate, changed := n.ccPlugins.Polled(in.SessionID, pid, clipReason(in.PluginVersion), clipReason(in.EngineVersion), caps)
	if changed {
		n.notifySessions()
	}
	if immediate != nil {
		return http.StatusOK, peer.PluginDelivery{Messages: []peer.PluginMessage{}, Settings: immediate}
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case d := <-poll:
		return http.StatusOK, d
	case <-done:
	case <-t.C:
	case <-ctx.Done():
	}
	if !n.ccPlugins.PollEnded(in.SessionID, poll) {
		select {
		case d := <-poll: // handed over as the poll ended
			return http.StatusOK, d
		default:
		}
	}
	return http.StatusOK, peer.PluginDelivery{Messages: []peer.PluginMessage{}}
}

// clipReason keeps a short word from the plugin (a version, a reason) short.
func clipReason(s string) string {
	if len(s) > 64 {
		return s[:64]
	}
	return s
}

// writeCCPluginHTTP writes one HTTP response with a JSON body and closes the exchange.
func writeCCPluginHTTP(c net.Conn, status int, body any) {
	b, _ := json.Marshal(body)
	_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, _ = fmt.Fprintf(c, "HTTP/1.1 %d %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		status, http.StatusText(status), len(b), b)
}

// liveClaudeOf is the running claude whose process is pid.
func (n *Node) liveClaudeOf(pid int) (claudeProc, bool) {
	for _, c := range n.liveClaudes() {
		if c.pid == pid {
			return c, true
		}
	}
	return claudeProc{}, false
}

// ownerInputExact: params carry the owner mark exactly as the devices manager writes it, "owner_input": true, and no
// other key that encoding/json would also read as it (OWNER_INPUT, Owner_Input…: its field match ignores case). The
// devices manager strips every such key a caller sent (devices/owner_input.go); this keeps a node from honouring a
// variant that reached it some other way (#9607).
func ownerInputExact(params json.RawMessage) bool {
	decoder := json.NewDecoder(bytes.NewReader(params))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	owner := false
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		var value json.RawMessage
		if err != nil || !ok || decoder.Decode(&value) != nil {
			return false
		}
		if strings.EqualFold(key, "owner_input") {
			if owner || key != "owner_input" || string(value) != "true" {
				return false
			}
			owner = true
		}
	}
	if _, err := decoder.Token(); err != nil {
		return false
	}
	_, err := decoder.Token()
	return owner && err == io.EOF
}

// ownerDelivery is where the send says how the owner's message went in (a tmux pane, the plugin or the inbox), for
// session.send's answer.
type ownerDelivery struct{ as, reason string }

type ownerDeliveryKey struct{}

// withOwnerDelivery marks a send as the owner's own message (owner_input): an outside Claude's tmux pane takes it as
// terminal input; without a pane, sendOutside may hand it to the plugin.
func withOwnerDelivery(ctx context.Context) (context.Context, *ownerDelivery) {
	d := new(ownerDelivery)
	return context.WithValue(ctx, ownerDeliveryKey{}, d), d
}

// ownerDeliveryOf is the send's ownerDelivery, nil for a message that is not the owner's own.
func ownerDeliveryOf(ctx context.Context) *ownerDelivery {
	d, _ := ctx.Value(ownerDeliveryKey{}).(*ownerDelivery)
	return d
}

// ccPluginSend hands text, the owner's own message, to the plugin in claude c, which has session id open. true when the
// session took it as the person's input: the transcript shows the prompt (or its queue entry), or the plugin said it
// submitted it. false with why it did not, nothing submitted (the caller sends it through the inbox).
//
// At rest the prompt starts a turn. While a turn runs, and while the session waits on a dialog (a permission prompt, a
// plan to approve: sendOutside sends the answer to a question at priority now, never here), Claude Code writes the
// prompt's queue entry at once and runs it as the person's words when the turn ends; a session in bypassPermissions
// mode does not hold it, as it can hold an inbox message (measured with Claude Code 2.1.329, 2026-11-22: docs/
// integrations/claude-integration.md "Owner input through the Persona plugin"). Only a plugin that says busy_input
// gets it then: an older one waits on its submit until that turn, polling nothing meanwhile.
func (n *Node) ccPluginSend(ctx context.Context, c claudeProc, id, text string) (bool, string) {
	if !n.ccPlugins.Present(id, c.pid) && !n.ccPluginRejoined(ctx, c, id) {
		return false, relayNoPlugin
	}
	idle := claudeBgStatus[c.Status] == proto.StatusIdle
	working := c.Status == "busy" || c.Status == "waiting"
	switch {
	case idle:
	case working && n.ccPlugins.BusyInputCapable(id, c.pid):
	case working:
		return false, relayOutdated
	default:
		return false, relayBusy
	}
	path := n.transcriptPath(id)
	var offset int64
	if st, err := os.Stat(path); err == nil {
		offset = st.Size()
	}
	m := peer.PluginMessage{ID: strings.ReplaceAll(identity.NewUUID(), "-", ""), Text: text, DeadlineMS: time.Now().Add(ccPluginSubmitWait).UnixMilli()}
	acks := n.ccPlugins.Expect(id, m.ID)
	defer n.ccPlugins.Settle(id, m.ID)
	if !n.ccPlugins.HandOver(ctx, id, c.pid, peer.PluginDelivery{Messages: []peer.PluginMessage{m}}, ccPluginPickupWait) {
		return false, relayUnavailable
	}
	needle := peer.PluginReceiptPrefix(text)
	deadline := time.Now().Add(ccPluginConfirmWait)
	submitted := false
	for {
		if path == "" {
			path = n.transcriptPath(id)
		}
		if path != "" && peer.SawPluginReceipt(path, offset, needle) {
			return true, ""
		}
		if submitted && !idle {
			return true, "" // queued via $.prompt.submit behind the running turn or dialog; the ack confirmed it
		}
		if time.Now().After(deadline) {
			if submitted {
				return true, "" // its turn started with it (the plugin's submit resolves then); the line is late
			}
			log.Printf("send %s: the plugin took it and nothing showed it went in within %s", id, ccPluginConfirmWait)
			return false, relayUnconfirmed
		}
		select {
		case a := <-acks:
			if !a.Submitted {
				log.Printf("send %s: the plugin did not submit it (%s)", id, a.Reason)
				return false, relayRefused
			}
			submitted = true
		case <-ctx.Done():
			return false, relayUnconfirmed
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// peer.PluginInterrupt asks Persona's plugin in claude c to abort the running main-loop turn via $.turn.abort.
// It reports whether the plugin confirmed the abort or the turn settled during the request.
func (n *Node) ccPluginInterrupt(ctx context.Context, c claudeProc, id string) bool {
	if !n.canAbortOutsideClaude(c) {
		return false
	}
	req := peer.PluginInterrupt{
		ID:         strings.ReplaceAll(identity.NewUUID(), "-", ""),
		DeadlineMS: time.Now().Add(ccPluginSubmitWait).UnixMilli(),
	}
	acks := n.ccPlugins.Expect(id, req.ID)
	defer n.ccPlugins.Settle(id, req.ID)
	if !n.ccPlugins.HandOver(ctx, id, c.pid, peer.PluginDelivery{Messages: []peer.PluginMessage{}, Interrupt: &req}, ccPluginPickupWait) {
		return false
	}
	deadline := time.Now().Add(ccPluginSubmitWait)
	for {
		if now, ok := n.outsideClaude(id); !ok || now.pid != c.pid || !outsideClaudeActive(now) {
			log.Printf("interrupt %s: claude %d settled after Persona's plugin took the stop", id, c.pid)
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case a := <-acks:
			if a.Submitted {
				log.Printf("interrupt %s: claude %d aborted its turn through Persona's plugin", id, c.pid)
				return true
			}
			log.Printf("interrupt %s: the plugin did not abort (%s)", id, a.Reason)
			return false
		case <-ctx.Done():
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
}
