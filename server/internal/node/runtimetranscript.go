package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime"
	"github.com/shannon0321/jarvis/server/internal/node/harness/slashcommands"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// runtimeTranscripts reads transcript identities from SDK runtimes with an external
// native recorder. Built-in managed runtimes own their item projection themselves.
func runtimeTranscripts(params json.RawMessage) map[string]string {
	var p struct {
		Sessions []struct {
			SessionID  string `json:"session_id"`
			Transcript string `json:"transcript"`
		} `json:"sessions"`
	}
	if json.Unmarshal(params, &p) != nil {
		return nil
	}
	out := map[string]string{}
	for _, s := range p.Sessions {
		if namesTranscript(s.SessionID, s.Transcript) {
			out[s.SessionID] = s.Transcript
		}
	}
	return out
}

// namesTranscript: a row of session id names Claude session t as its transcript.
func namesTranscript(id, t string) bool {
	return t != "" && validID(t) && runtimeIDRe.MatchString(id)
}

// foundTranscripts keeps the transcripts this machine has. One not written yet (a session's first turn just started,
// or a config directory the node does not know) leaves the session's content with the runtime until it is there; the
// next list that names it then moves the session to it (transcriptMoved).
func (n *Node) foundTranscripts(m map[string]string) map[string]string {
	for id, t := range m {
		if n.claudeFile(t) == "" {
			delete(m, id)
		}
	}
	return m
}

// claudeFile is the file of Claude session t that a runtime names, wherever a runtime lists t itself: while a session
// moves between two runners of a kind (runnergen), the runner it leaves names no transcript for it any more.
func (n *Node) claudeFile(t string) string {
	if p := n.findOwnTranscriptPath(t, "claude", nil); n.scopedTranscriptAllows(p) {
		return p
	}
	return ""
}

// setTranscripts replaces the transcripts this runtime's sessions are in and returns the sessions whose transcript
// changed (a new one, another one, or none any more).
func (h *runtimeConn) setTranscripts(m map[string]string) (changed []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, t := range m {
		if h.transcripts[id] != t {
			changed = append(changed, id)
		}
	}
	for id := range h.transcripts {
		if _, ok := m[id]; !ok {
			changed = append(changed, id)
		}
	}
	h.transcripts = m
	return changed
}

// transcriptOf is the Claude session holding the conversation of session id, as the runtime answering for it lists it,
// or as a runtime that left listed it last (runtimeaway.go); "" for any other session. A subagent of such a session
// ("<session>@<agent>") is not one: callers split it.
func (b *runtimeRegistry) transcriptOf(id string) string {
	if b == nil || id == "" {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	h := b.owner[id]
	if h == nil {
		return b.awayTranscript(id)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.transcripts[id]
}

// runtimeTranscript is the transcript the node serves session id's content from: its runtime names one and this
// machine has it. A subagent ("<session>@<agent>") goes with its session.
func (n *Node) runtimeTranscript(id string) string {
	parent := id
	if p, _, ok := strings.Cut(id, subagentSep); ok {
		parent = p
	}
	t := n.runtimes.transcriptOf(parent)
	if t == "" || n.claudeFile(t) == "" {
		return ""
	}
	return t
}

// transcriptCalls are the calls about a session that its transcript answers when the runtime names one.
var transcriptCalls = map[string]bool{"session.items": true, "session.item": true, "session.image": true, "session.visualization": true}

// runtimeTranscriptCall serves the watch and the session info of a session of h whose conversation is a transcript
// here (runtimeTranscript); handled is false for the calls the runtime answers as for any of its sessions.
func (n *Node) runtimeTranscriptCall(ctx context.Context, h *runtimeConn, method string, p runtimeCallParams,
	call func(m string, params any) (json.RawMessage, error)) (res any, err error, handled bool) {
	parent, _, sub := strings.Cut(p.SessionID, subagentSep)
	switch {
	case method == "session.watch":
		// The transcript's lines from the node, the live text from the runtime (it pushes no items for this session).
		connCtx := rpc.ConnContext(ctx)
		if err := n.watchFor(connCtx, p.SessionID, p.SinceSeq); err != nil {
			return nil, err, true
		}
		if !sub {
			attempt := n.runtimes.watch(h, p.SessionID, 0, "", connCtx)
			if _, err := call("session.watch", map[string]any{"session_id": p.SessionID, "since_seq": 0, "transcript": true}); err != nil {
				n.logf("runtime %s: watch %s: %v", h.id(), p.SessionID, err)
				n.runtimes.watchFailed(h, p.SessionID, attempt.token)
			}
		}
		return okResult(nil), nil, true
	case method == "session.unwatch":
		n.unwatch(p.SessionID)
		if !sub {
			n.runtimes.unwatch(p.SessionID)
			_, _ = call("session.unwatch", map[string]any{"session_id": p.SessionID})
		}
		return okResult(nil), nil, true
	case method == "session.info":
		info, err := n.sessionInfo(ctx, p.SessionID)
		if err != nil || sub {
			return info, err, true
		}
		// What the runtime runs the session with now: a change from the phone shows before the next prompt.
		if s, ok := h.row(parent); ok {
			for k, v := range map[string]string{"model": s.Model, "permission_mode": s.PermissionMode, "effort": s.Effort} {
				if v != "" {
					info[k] = v
				}
			}
		}
		return info, nil, true
	}
	return nil, nil, false
}

// transcriptMoved follows a session whose transcript the runtime changed (it names one now, another one, or none
// any more: a session created from the phone has none until its first turn): what the node read of the old one goes,
// and while the hub watches the session the watch moves to where its items come from now. The pushes from there carry
// another history, so the apps take the conversation again from the start (AGENTS/protocol/protocol.md "Continuity of items").
func (n *Node) transcriptMoved(h *runtimeConn, id string) {
	n.forgetFile(id)
	if !n.runtimes.isWatched(id) {
		return
	}
	n.unwatch(id)
	parent := n.runtimes.watchParent(id)
	if parent == nil {
		return
	}
	if n.runtimeTranscript(id) != "" {
		if err := n.watchFor(parent, id, 0); err != nil {
			n.logf("runtime %s: watch %s's transcript: %v", h.id(), id, err)
		}
	}
	attempt := n.runtimes.watch(h, id, 0, "", parent)
	go func() {
		if err := n.runtimeWatch(h, id, attempt.since); err != nil {
			n.runtimes.watchFailed(h, id, attempt.token)
		}
	}()
}

// forgetFile drops what was read of session id's transcript (it moved to another file).
func (n *Node) forgetFile(id string) {
	n.mu.Lock()
	delete(n.files, id)
	delete(n.fileUse, id)
	delete(n.paths, id)
	delete(n.pathsAt, id)
	n.mu.Unlock()
}

// isWatched: the hub watches session id, one of a runtime's.
func (b *runtimeRegistry) isWatched(id string) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.watching[id]
	return ok
}

// mergeRuntimeTranscript completes the row of a runtime session whose conversation is a transcript on this machine
// with what the transcript says, as for an agent in a terminal: the last words, what it is doing, background tasks,
// subagents, the revision the apps pull on. The runtime's status, title, model and modes stay, and so does the
// background work it lists itself, beside the transcript's: what the runtime started for the session outside Claude
// Code (Paseo: the agents this one created, #4494). Returns the Claude session id the transcript is (its own row is
// left out of the list), "" when the row has none here.
func (n *Node) mergeRuntimeTranscript(s *proto.Session, pass *listPass) string {
	t := n.runtimes.transcriptOf(s.SessionID)
	if t == "" {
		return ""
	}
	p := n.transcriptPathIn(s.SessionID, pass)
	if p == "" {
		return ""
	}
	st, err := os.Stat(p)
	if err != nil {
		return ""
	}
	m := n.meta(p, st)
	if s.Title == "" || s.Title == "Claude Code" {
		s.Title = m.title
	}
	if s.Model == "" {
		s.Model = m.model
	}
	if s.PermissionMode == "" && s.Effort == "" {
		s.PermissionMode, s.Effort = n.currentModes(s.SessionID, m)
	}
	n.setRuntimeSessionContext(s, m)
	s.ModelFallback = m.modelFallback
	s.LastText, s.Rev = snippet(m.lastText), st.Size()
	if u := lastUsed(m, st); u.After(s.UpdatedAt) {
		s.UpdatedAt = u.UTC()
	}
	s.Activity, s.ActivityAt = m.activityOf()
	s.WokeByTask = m.wake
	if s.Status == proto.StatusWorking || s.Status == proto.StatusBlocked {
		s.Queued = m.queue
	}
	own := s.Background
	n.setBackground(s, m) // as for a pane's session: its workflows, and the background tasks not shown as them
	// Paseo's native inventory can name the same Claude task as the transcript. Keep the transcript's richer
	// details (including its local output file), and add only work it does not already describe.
	seen := make(map[string]bool, len(s.Background)+len(own))
	for _, task := range s.Background {
		seen[task.ID] = true
	}
	for _, task := range own {
		if !seen[task.ID] {
			s.Background = append(s.Background, task)
			seen[task.ID] = true
		}
	}
	s.Loop, s.Goal, s.Plan = m.loop, m.goal, m.plan
	s.Subagents = n.subagents(s.SessionID)
	return t
}

// runtimeAgyFields never enters proto.Session: neither the hub nor daemons can name a local brain.
type runtimeAgyFields struct {
	Conversation json.RawMessage `json:"agy_conversation"`
	Root         json.RawMessage `json:"agy_root"`
}

func (f runtimeAgyFields) ref(h *runtimeConn, home string) agy.Ref {
	var id string
	if h.isDaemon() || json.Unmarshal(f.Conversation, &id) != nil || id == "" {
		return agy.Ref{}
	}
	var dir string
	switch h.id() {
	case agyRuntimeID:
		if len(f.Root) != 0 {
			return agy.Ref{}
		}
		dir = agyruntime.ConversationRoot(agyDataRootFor(home), noderunner.AgyHistory(identity.DataDir(home)), id)
	default:
		return agy.Ref{}
	}
	ref := agy.Ref{Root: dir, Conversation: id}
	if ref.Valid() {
		return ref
	}
	return agy.Ref{}
}

func (h *runtimeConn) agyOf(id string) agy.Ref {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.agys[id]
}

func (b *runtimeRegistry) agyOf(id string) agy.Ref {
	if owner, _, _ := b.belongs(id); owner != nil {
		return owner.agyOf(id)
	}
	return agy.Ref{}
}

// setAgyRefs updates the names the runtime actually sent. A row dropping its reference returns to runtime content;
// a row merely outside the recent list keeps its validated reference, just as it keeps its runtime ownership.
func (h *runtimeConn) setAgyRefs(rows map[string]runtimeAgyFields, home string, retain ...bool) (moved []string) {
	refs := make(map[string]agy.Ref, len(rows))
	for id, fields := range rows {
		refs[id] = fields.ref(h, home)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, ref := range refs {
		if len(retain) != 0 && retain[0] && h.agys[id].Conversation != "" {
			continue
		}
		if h.agys[id] != ref {
			moved = append(moved, id)
		}
		h.setAgyRefLocked(id, ref)
	}
	return moved
}

func (h *runtimeConn) setAgyRefLocked(id string, ref agy.Ref) {
	if ref.Conversation == "" {
		delete(h.agys, id)
		return
	}
	if h.agys == nil {
		h.agys = make(map[string]agy.Ref)
	}
	h.agys[id] = ref
}

// agyContextUsagePolicy supplies the session's model window for usage reporting.
func (n *Node) agyContextUsagePolicy(id, explicitLauncher, model string, runtimeWindow int) agy.ContextUsagePolicy {
	var policy agy.ContextUsagePolicy
	if runtimeWindow > 0 {
		policy.Window, policy.WindowNative = runtimeWindow, true
	} else if l, ok := n.sessionManagedLauncher(id, explicitLauncher); ok {
		if w := launcherContextWindow(l, model); w > 0 {
			policy.Window = w
		}
	}
	return policy
}

func (n *Node) mergeRuntimeAgy(s *proto.Session, ref agy.Ref) {
	if ref.Conversation == "" {
		if s.Agent == agyAgent && s.ContextWindow == 0 {
			policy := n.agyContextUsagePolicy(s.SessionID, s.Launcher, s.Model, 0)
			s.ContextWindow = proto.Tokens32(agy.WindowForModel(s.Model, policy.Window))
		}
		return
	}
	if h, err := n.agyReader().Summary(ref); err == nil && n.runtimes.agyOf(s.SessionID) == ref {
		model := s.Model
		if model == "" {
			model, _ = h.Model()
		}
		policy := n.agyContextUsagePolicy(s.SessionID, s.Launcher, model, int(s.ContextWindow))
		h.ApplyWithPolicy(s, false, policy)
		agy.ExpireTimers(s, time.Now())
		n.agyCheckpointed(s.SessionID, h)
		if h.Kind() == agy.Subagent {
			s.IsSubagent = true
		}
	}
}

func (n *Node) runtimeAgyCall(ctx context.Context, h *runtimeConn, method string, p runtimeCallParams, raw json.RawMessage,
	call func(string, any) (json.RawMessage, error)) (any, error, bool) {
	switch method {
	case "session.send":
		if len(p.Images) == 0 && agyTerminalWord(p.Text) != "" {
			return nil, i18n.Err("node-agy.terminal_only_command"), true
		}
	case "session.items", "session.item", "session.image":
		var page agy.PageParams
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, err, true
		}
		return n.agyContentCall(method, p.SessionID, page)
	case "session.watch":
		parent := rpc.ConnContext(ctx)
		n.watchAgy(parent, p.SessionID, p.SinceSeq, p.History)
		attempt := n.runtimes.watch(h, p.SessionID, p.SinceSeq, p.History, parent)
		if _, err := call(method, map[string]any{"session_id": p.SessionID, "since_seq": 0, "transcript": true}); err != nil {
			n.runtimes.watchFailed(h, p.SessionID, attempt.token)
			n.logf("runtime %s: watch %s: %v", h.id(), p.SessionID, err)
		}
		return okResult(nil), nil, true
	case "session.unwatch":
		n.unwatch(p.SessionID)
		n.runtimes.unwatch(p.SessionID)
		_, _ = call(method, map[string]any{"session_id": p.SessionID, "transcript": true})
		return okResult(nil), nil, true
	}
	return nil, nil, false
}

func (n *Node) agyContentCall(method, id string, p agy.PageParams) (any, error, bool) {
	ref := n.runtimes.agyOf(id)
	var projection *agy.Projection
	if ref.Conversation != "" {
		h, err := n.agyReader().Read(ref)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read conversation transcript: %w", err), true
		}
		if h != nil && n.runtimes.agyOf(id) == ref {
			projection = n.agyEchoed(id, ref.Conversation, h)
		}
	}
	var live []proto.Item
	if p.StrictRead && p.SourceRows {
		if projection == nil || projection.ModTime().IsZero() {
			return nil, n.readErr(id, os.ErrNotExist), true
		}
	} else {
		live = n.agyLiveItems(id)
	}
	projection = agy.WithLiveItems(projection, ref, id, live)
	switch method {
	case "session.item", "session.image":
		var out any
		var err error
		if method == "session.item" {
			out, err = projection.Item(p.ItemID)
		} else {
			out, err = projection.Image(p.ItemID)
		}
		if n.runtimes.agyOf(id) != ref || errors.Is(err, agy.ErrNotFound) {
			return nil, &rpc.Error{Code: codeNotFound, Message: "no item"}, true
		}
		return out, err, true
	}
	return projection.Page(p), nil, true
}

type agyWatch struct {
	history string
	since   int
	last    *agy.Projection
	native  atomic.Bool
}

func (n *Node) watchAgy(parent context.Context, id string, since int, history string) {
	var feed *watch
	registered, _ := n.sessionDomain().OpenWatch(parent, id, false, func(ctx context.Context) sessions.WatchFeed {
		feed = &watch{ctx: ctx, id: id, n: n, agy: &agyWatch{since: since, history: history}}
		return feed
	})
	if registered == nil {
		return
	}
	go func() {
		n.armAgyWatch(feed)
		registered.Arm()
	}()
}

func (n *Node) armAgyWatch(w *watch) {
	n.agyReader().WatchChanges(w.ctx, n.runtimes.agyOf(w.id), func() { n.pollAgyTranscript(w) }, &w.agy.native)
	if !w.agy.native.Load() {
		n.pollAgyTranscript(w)
	}
}

func (n *Node) pollAgyTranscript(w *watch) {
	defer n.pushLock(w.id)()
	if w.ctx.Err() != nil {
		return
	}
	a := w.agy
	ref := n.runtimes.agyOf(w.id)
	var h *agy.Projection
	if ref.Conversation != "" {
		var err error
		h, err = n.agyReader().Read(ref)
		if (err != nil && !errors.Is(err, os.ErrNotExist)) || n.runtimes.agyOf(w.id) != ref {
			return
		}
	}
	h = agy.WithLiveItems(h, ref, w.id, n.agyLiveItems(w.id))
	if h == a.last && a.since >= h.Seq() {
		return
	}
	since, reset := harness.WatchStart(a.since, h.Seq(), a.history, h.History())
	echoed := n.agyEchoed(w.id, ref.Conversation, h)
	if updated := echoed.Updates(a.last, since); !reset && len(updated) > 0 {
		span := transcript.Span{History: h.History(), From: since, To: since}
		if !n.pushAgy(w, ref, agy.LightItems(updated), span, false) {
			return
		}
	}
	if !harness.ReplayWatch(since, h.Seq(), reset, func(from int, final bool) (int, bool) {
		items, span, more := echoed.After(from)
		return span.To, n.pushAgy(w, ref, items, span, final && more)
	}) {
		return
	}
	if a.last != nil && a.last.LastText() != h.LastText() {
		n.notifySessionsSoon()
	}
	a.history, a.last, a.since = h.History(), h, h.Seq()
}

func (n *Node) pushAgy(w *watch, ref agy.Ref, items []proto.Item, span transcript.Span, more bool) bool {
	if n.runtimes.agyOf(w.id) != ref || w.ctx.Err() != nil {
		return false
	}
	if n.peer != nil {
		if err := n.peer.NotifyContext(w.ctx, "session.items", withSpan(map[string]any{"session_id": w.id, "items": items, "more_after": more}, span, true)); err != nil {
			return false
		}
	}
	n.runtimes.pushed(w.id, span.To, span.History, span.From == 0)
	return true
}

func (n *Node) agyEchoed(id, conversation string, h *agy.Projection) *agy.Projection {
	if !n.echoes.known(id) || len(h.Items()) == 0 {
		return h
	}
	if conversation != "" {
		n.echoes.syncAgyConversation(id, conversation, h.History())
	}
	if from, ok := n.echoes.waitingFrom(id, echoInTranscript); ok {
		items := h.Items()
		for _, r := range n.echoes.match(id, echoInTranscript, items[agy.AfterIndex(items, from):]) {
			n.notifyEcho(r)
		}
	}
	return h.WithItems(n.echoes.tag(id, echoInTranscript, h.Items()))
}

func (n *Node) pollWatchedAgyTranscript(id string) {
	w, ok := n.sessionDomain().Feed(id).(*watch)
	if ok && w.agy != nil {
		n.pollAgyTranscript(w)
	}
}

func (n *Node) agyEchoBase(id string) echoAfter {
	n.pollWatchedAgyTranscript(id)
	defer n.pushLock(id)()
	ref := n.runtimes.agyOf(id)
	if ref.Conversation == "" {
		return echoAfter{in: echoInTranscript}
	}
	h, err := n.agyReader().Read(ref)
	if err != nil || n.runtimes.agyOf(id) != ref {
		return echoAfter{in: echoInTranscript}
	}
	n.agyEchoed(id, ref.Conversation, h)
	return echoAfter{seq: h.Seq(), in: echoInTranscript, history: h.History()}
}

func agyTerminalWord(text string) string {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "/") && !strings.ContainsAny(text, "\r\n") {
		for word := range strings.FieldsSeq(text) {
			if slashcommands.AgyTerminalCommand(word) {
				return word
			}
			break
		}
	}
	return ""
}
