package node

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// forkable checks for a local terminal session that the node can copy.
func (n *Node) forkable(s proto.Session) bool {
	if !n.forkTarget(s) {
		return false
	}
	if _, codex := n.codexSource(s.SessionID); codex || s.SourceKind != "" || !claude.CanForkTranscript(s.Agent) || !validID(s.SessionID) || n.runtimeAssistant(s.SessionID) {
		return false
	}
	return n.claudeTranscript(s.SessionID, false) != ""
}

// runtimeForkable accepts native fork support or a validated local Claude transcript.
func (n *Node) runtimeForkable(s proto.Session, local bool) bool {
	return n.forkTarget(s) && (s.Capabilities != nil && s.Capabilities.Fork ||
		local && claude.CanForkTranscript(s.Agent))
}

func (n *Node) forkTarget(s proto.Session) bool {
	st, _ := n.state.Get(s.SessionID)
	return !st.IsMain && !s.Starting && !s.Archived && !s.IsSubagent && !strings.Contains(s.SessionID, subagentSep)
}

// claudeTranscript is session id's own Claude transcript (<id>.jsonl), or "". look: find it when it is not known yet;
// the session list does not (it has looked for every row already, and a glob per row on every rebuild is costly).
func (n *Node) claudeTranscript(id string, look bool) string {
	var p string
	if look {
		p = n.transcriptPath(id)
	} else {
		n.mu.Lock()
		p = n.paths[id]
		n.mu.Unlock()
	}
	if p == "" || filepath.Base(p) != id+".jsonl" {
		return ""
	}
	return p
}

// fork copies session id's transcript up to the turn of item at (a transcript item id, "<uuid>#<n>"; empty: all of
// it) into a new session and returns the new session's id.
func (n *Node) fork(ctx context.Context, id, at string) (string, error) {
	if h, _, _ := n.runtimes.belongs(id); h != nil {
		s, ok := h.row(id)
		if !ok {
			h.mu.Lock()
			s = proto.Session{SessionID: id, SourceKind: proto.SourceRuntime, Agent: h.hello.Agent}
			h.mu.Unlock()
		}
		return n.forkRuntime(ctx, s, at)
	}
	if !validID(id) {
		return "", fmt.Errorf("invalid session id %q", id)
	}
	a, live := n.agent(id)
	src := n.claudeTranscript(id, true)
	if src == "" || !n.forkable(proto.Session{SessionID: id, Agent: a.Agent}) {
		return "", refusal("fork_unsupported", "", nil)
	}
	uuid, _, _ := strings.Cut(at, "#")
	newID := identity.NewUUID()
	dst := filepath.Join(filepath.Dir(src), newID+".jsonl")
	var title, first string
	if st, err := os.Stat(src); err == nil {
		m := n.meta(src, st)
		title, first = m.title, m.first
	}
	whole, err := copyTranscriptUntil(src, dst, id, newID, uuid, forkTitle(title, first))
	if err != nil {
		return "", err
	}
	if whole && (live && a.AgentStatus == proto.StatusWorking || n.assistantBusy(id)) {
		// The turn is still being written: the copy could end on a tool call without its result.
		_ = os.Remove(dst)
		return "", refusal("fork_turn_running", "", nil)
	}
	if st, ok := n.state.Get(id); ok { // resumed with what the original ran on: launcher, directory, model
		// A guest conversation's branch is one too (assistant_guest.go); an assistant branch keeps its origin/profile metadata.
		next := sessions.Record{Launcher: st.Launcher, Cwd: st.Cwd, Model: st.Model, ModelFingerprint: st.ModelFingerprint, ModelEffort: st.ModelEffort, Guest: st.Guest}
		if identity.IsAssistantDir(st.Cwd) || n.isAssistantSession(id) {
			next.Origin, next.OriginKnown = st.Origin, st.OriginKnown
			next.ConfigDir = st.ConfigDir
			next.FollowsSetting = st.FollowsSetting
		}
		n.state.Put(newID, next)
	}
	n.forkMade(newID, dst)
	return newID, nil
}

// forkRuntime routes native forks to their owner. Legacy external recorders
// that only provide a Claude transcript keep the local copy path.
func (n *Node) forkRuntime(ctx context.Context, s proto.Session, at string) (string, error) {
	if h, _, _ := n.runtimes.belongs(s.SessionID); h != nil {
		h.mu.Lock()
		caps := h.hello.Caps
		h.mu.Unlock()
		if caps.Fork {
			if !n.forkTarget(s) || s.Capabilities == nil || !s.Capabilities.Fork {
				return "", refusal("fork_unsupported", "", nil)
			}
			return n.forkOnRuntime(ctx, h, s, at)
		}
	}
	t := n.runtimes.transcriptOf(s.SessionID)
	src := ""
	if t != "" {
		src = n.claudeTranscript(t, true)
	}
	if src == "" || !n.runtimeForkable(s, !n.runtimeAssistant(s.SessionID)) {
		return "", refusal("fork_unsupported", "", nil)
	}
	uuid, _, _ := strings.Cut(at, "#")
	newID := identity.NewUUID()
	dst := filepath.Join(filepath.Dir(src), newID+".jsonl")
	var first string
	if st, err := os.Stat(src); err == nil {
		first = n.meta(src, st).first
	}
	whole, err := copyTranscriptUntil(src, dst, t, newID, uuid, forkTitle(s.Title, first))
	if err != nil {
		return "", err
	}
	if whole && (s.Status == proto.StatusWorking || s.Status == proto.StatusBlocked) {
		// The turn is still being written: the copy could end on a tool call without its result.
		_ = os.Remove(dst)
		return "", refusal("fork_turn_running", "", nil)
	}
	n.state.Put(newID, sessions.Record{Launcher: s.Launcher, Cwd: s.Cwd, Model: s.Model})
	n.forkMade(newID, dst)
	return newID, nil
}

func (n *Node) forkOnRuntime(ctx context.Context, h *runtimeConn, source proto.Session, at string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, runtimeCallTimeout)
	defer cancel()
	var out struct {
		ID      string          `json:"session_id"`
		Session json.RawMessage `json:"session"`
	}
	assistant := n.runtimeAssistant(source.SessionID)
	if err := h.peer.Call(ctx, "session.fork", map[string]any{"session_id": source.SessionID, "at_item_id": at, "assistant": assistant}, &out); err != nil {
		return "", err
	}
	var row *proto.Session
	var fields runtimeAgyFields
	if len(out.Session) > 0 {
		if err := json.Unmarshal(out.Session, &row); err != nil {
			return "", err
		}
		_ = json.Unmarshal(out.Session, &fields)
	}
	if !runtimeIDRe.MatchString(out.ID) || out.ID == source.SessionID || row != nil && row.SessionID != out.ID {
		return "", errors.New("runtime returned an invalid forked session")
	}
	n.runtimes.claim(h, out.ID)
	if assistant || row != nil && identity.IsAssistantDir(row.Cwd) {
		st, _ := n.state.Get(source.SessionID)
		st.Cwd = firstNonEmpty(st.Cwd, source.Cwd)
		st.Launcher = firstNonEmpty(st.Launcher, source.Launcher)
		st.Model = firstNonEmpty(st.Model, source.Model)
		if row != nil {
			st.Cwd = firstNonEmpty(st.Cwd, row.Cwd)
			st.Launcher = firstNonEmpty(st.Launcher, row.Launcher)
		}
		n.state.Put(out.ID, sessions.Record{Cwd: st.Cwd, Launcher: st.Launcher, Model: st.Model,
			ModelFingerprint: st.ModelFingerprint, ModelEffort: st.ModelEffort, AppMode: st.AppMode, AppEffort: st.AppEffort,
			Origin: st.Origin, OriginKnown: true, StartedAt: time.Now().UTC()})
	}
	if row != nil {
		if _, err := n.listStarted(h, *row, "", fields); err != nil {
			return "", err
		}
	}
	return out.ID, nil
}

// forkMade lists a new branch at once: its transcript, however short, and its first message starting it.
func (n *Node) forkMade(newID, dst string) {
	n.setPath(newID, dst)
	n.mu.Lock()
	if n.forked == nil {
		n.forked = map[string]bool{}
	}
	n.forked[newID] = true // listed however short it is (scanOffline skips files under 2 KB)
	if n.freshForks == nil {
		n.freshForks = map[string]bool{}
	}
	n.freshForks[newID] = true // its first message starts it (stopped.go)
	n.mu.Unlock()
	forgetOfflineScan()
	n.notifySessions()
}

// forkTitle is the copy's name: the original's (else its first prompt, cut to 40 characters) with the Chinese "Branch · " prefix in front,
// once.
func forkTitle(title, first string) string {
	title = strings.TrimSpace(title)
	if title == "" || title == "Claude Code" {
		title = snippet(first)
		if r := []rune(title); len(r) > 40 {
			title = string(r[:40]) + "…"
		}
	}
	if title == "" {
		return ""
	}
	if strings.HasPrefix(title, "分支 · ") {
		return title
	}
	return "分支 · " + title
}

// copyTranscriptUntil writes dst (a new file) with src's complete lines, oldID's sessionId replaced by newID, up to the
// end of the turn the line with uuid is in: the line before the next prompt the user typed. An empty uuid copies every
// line. A title adds a custom-title line, the name /rename would give it. whole: the copy ran to the end of src (the
// turn may still be going on). Lines are copied as they are, only the id swapped, so nothing else in them changes.
func copyTranscriptUntil(src, dst, oldID, newID, uuid, title string) (whole bool, err error) {
	in, err := os.Open(src)
	if err != nil {
		return false, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false, err
	}
	ok := false
	defer func() {
		if !ok {
			out.Close()
			_ = os.Remove(dst)
		}
	}()
	w := bufio.NewWriterSize(out, 1<<16)
	r := bufio.NewReaderSize(in, 1<<16)
	found := uuid == ""
	lines := 0
	oldKey, newKey := []byte(`"sessionId":"`+oldID+`"`), []byte(`"sessionId":"`+newID+`"`)
	whole = true
	for {
		line, err := r.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return false, err
		}
		if !bytes.HasSuffix(line, []byte("\n")) { // the end of the file, or a line still being written
			break
		}
		var e map[string]json.RawMessage
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		if found && uuid != "" && typedPrompt(e) {
			whole = false
			break // the next turn starts here
		}
		if !found && string(e["uuid"]) == `"`+uuid+`"` {
			found = true
		}
		line = bytes.ReplaceAll(line, oldKey, newKey)
		if _, err := w.Write(line); err != nil {
			return false, err
		}
		lines++
	}
	if !found {
		return false, refusal("fork_item_missing", "找不到要分支的那条消息", nil)
	}
	if lines == 0 {
		return false, errors.New("the conversation is empty")
	}
	if title != "" {
		b, _ := json.Marshal(map[string]string{"type": "custom-title", "customTitle": title, "sessionId": newID})
		if _, err := w.Write(append(b, '\n')); err != nil {
			return false, err
		}
	}
	if err := w.Flush(); err != nil {
		return false, err
	}
	if err := out.Close(); err != nil {
		return false, err
	}
	ok = true
	return whole, nil
}

// assistantBusy: id is an assistant conversation answering right now.
func (n *Node) assistantBusy(id string) bool {
	n.mu.Lock()
	p := n.procs[id]
	n.mu.Unlock()
	if p == nil || !p.alive() {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.busy
}

// typedPrompt: the transcript line is a message the user sent (a turn's start), not a tool's result, a hook's note or
// a subagent's line.
func typedPrompt(e map[string]json.RawMessage) bool {
	if string(e["type"]) != `"user"` || string(e["isMeta"]) == "true" || string(e["isSidechain"]) == "true" {
		return false
	}
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(e["message"], &m) != nil {
		return false
	}
	var text string
	if json.Unmarshal(m.Content, &text) == nil {
		return true
	}
	var blocks []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(m.Content, &blocks) != nil {
		return false
	}
	for _, b := range blocks {
		if b.Type != "tool_result" {
			return true
		}
	}
	return false
}
