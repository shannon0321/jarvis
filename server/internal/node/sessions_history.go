package node

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/sessionhistory"
)

func init() { nodeRPC("sessions.history", (*Node).sessionsHistory) }

func (n *Node) sessionsHistory(ctx context.Context, raw json.RawMessage) (sessionhistory.Answer, error) {
	return n.sessionDomain().History(ctx, raw, sessionHistorySources{n})
}

type sessionHistorySources struct{ n *Node }

func (s sessionHistorySources) ClaudeHistory(q sessionhistory.Query) []sessionhistory.Item[sessionhistory.Row] {
	return s.n.claudeHistory(q)
}

func (s sessionHistorySources) CodexHistory(q sessionhistory.Query) []sessionhistory.Item[sessionhistory.Row] {
	return s.n.codexHistory(q)
}

func (s sessionHistorySources) HistoryRuntimes(yield func(sessions.HistoryRuntime) bool) {
	if s.n.runtimes == nil {
		return
	}
	for _, h := range s.n.runtimes.ready() {
		if !yield(sessionHistoryRuntime{s.n, h}) {
			return
		}
	}
}

func (s sessionHistorySources) HistoryBlocked(id, cwd string) bool {
	return s.n.listBlocked(id, cwd)
}

type sessionHistoryRuntime struct {
	n *Node
	h *runtimeConn
}

func (r sessionHistoryRuntime) HistoryCapability() (string, bool) {
	r.h.mu.Lock()
	defer r.h.mu.Unlock()
	return r.h.hello.Runtime, r.h.hello.Caps.History
}

func (r sessionHistoryRuntime) ReadHistory(ctx context.Context, q sessionhistory.Query) (sessions.RuntimeHistoryPage, error) {
	var page sessions.RuntimeHistoryPage
	err := r.h.peer.Call(ctx, "sessions.history", q.Params(), &page)
	return page, err
}

func (r sessionHistoryRuntime) NormalizeHistory(rows []proto.Session) []proto.Session {
	return normalizeRuntimeSessions(r.h, rows)
}

func (r sessionHistoryRuntime) EnrichHistoryRow(row *proto.Session, raw json.RawMessage) {
	if r.h.id() != agyRuntimeID {
		return
	}
	var fields runtimeAgyFields
	if json.Unmarshal(raw, &fields) != nil {
		return
	}
	if ref := fields.ref(r.h, r.n.home); ref.Conversation != "" {
		id := row.SessionID
		r.h.setAgyRefs(map[string]runtimeAgyFields{id: fields}, r.n.home, true)
		ref = r.h.agyOf(id)
		r.n.runtimes.claim(r.h, id)
		r.n.mergeRuntimeAgy(row, ref)
		r.n.markAgyExternalTerminal(row)
	}
}

// claudeHistory lists the Claude Code transcripts updated in the window, whatever their age, with the live list's
// filters on whose they are (scope, blocked directories, other platforms' and programs' runs, probes that never said
// anything). The assistant's conversations are not Agents' sessions: left out.
func (n *Node) claudeHistory(q sessionhistory.Query) []sessionhistory.Item[sessionhistory.Row] {
	type cand struct {
		path string
		st   os.FileInfo
	}
	n.mu.Lock()
	forked := maps.Clone(n.forked)
	n.mu.Unlock()
	own := n.assistantProject()
	persona := n.personaProjectDirs()
	unlisted := n.runtimes.unlistedTranscripts()
	newest := map[string]cand{} // an older copy in another config directory is the same session
	for _, p := range n.globProjects("*", "*.jsonl") {
		id := strings.TrimSuffix(filepath.Base(p), ".jsonl")
		if !validID(id) {
			continue
		}
		st, err := os.Stat(p)
		if err != nil || st.ModTime().UnixMilli() < q.Since.UnixMilli() || (st.Size() < 2048 && !forked[id]) {
			continue // a record last written before the window was not used in it
		}
		if isAssistantProject(filepath.Base(filepath.Dir(p)), own) {
			continue
		}
		if !forked[id] && (n.agentFiltered("claude", p) || !unlisted[id] && n.oneShotRun(id, filepath.Base(filepath.Dir(p)), p, st, persona)) {
			continue
		}
		if c, ok := newest[id]; ok && !st.ModTime().After(c.st.ModTime()) {
			continue
		}
		newest[id] = cand{p, st}
	}
	keep := n.keptSessions()
	var out []sessionhistory.Item[sessionhistory.Row]
	for id, c := range newest {
		m := n.meta(c.path, c.st)
		updated := lastUsed(m, c.st)
		if !q.In(updated) || isLauncherCheckRun(c.path, m) {
			continue
		}
		if !n.sessionScopeAllows(m.cwd) || n.restBlocked(id, m.cwd, keep) {
			continue
		}
		if m.lastText == "" && m.lastTextAt.IsZero() && m.title == "" && !forked[id] && c.st.Size() <= quickTail {
			continue
		}
		s := proto.Session{
			SessionID: id, Title: m.title, Cwd: m.cwd, Status: proto.StatusOffline, Model: m.model,
			Agent: "claude", AgentSurface: m.surface,
			LastText: snippet(m.lastText), UpdatedAt: updated, Rev: c.st.Size(),
			Capabilities: &proto.SessionCapabilities{Read: true},
		}
		untitled(&s, m)
		out = append(out, sessions.HistoryItem(sessionhistory.Row{Session: s, Source: sessionhistory.SourceClaude, ActiveAt: updated}))
	}
	return sessionhistory.Sorted(out)
}

// codexHistory lists the Codex rollouts (every configured home, archived ones too) updated in the window, whatever
// their age: the conversations only, not their subagents' threads or programs' one-shot runs (codex exec), with the
// live list's filters on whose they are. The assistant's conversations are left out.
func (n *Node) codexHistory(q sessionhistory.Query) []sessionhistory.Item[sessionhistory.Row] {
	if n.codices == nil {
		return nil
	}
	type cand struct {
		home, path, thread string
		st                 os.FileInfo
		archived           bool
	}
	newest := map[string]cand{}
	for _, home := range n.codexInventory().Homes {
		live, _ := filepath.Glob(filepath.Join(home, "sessions", "*", "*", "*", "rollout-*.jsonl"))
		archived, _ := filepath.Glob(filepath.Join(home, "archived_sessions", "rollout-*.jsonl"))
		for i, p := range append(live, archived...) {
			thread := codex.RolloutID(p)
			if thread == "" {
				continue
			}
			st, err := os.Stat(p)
			if err != nil || st.ModTime().UnixMilli() < q.Since.UnixMilli() {
				continue
			}
			if meta := metaOf(home, p); meta.Subagent || identity.IsAssistantDir(meta.Cwd) || codexOrigins.Read(p).Exec {
				continue
			}
			id := n.codexPublicID(home, thread)
			if c, ok := newest[id]; ok && !st.ModTime().After(c.st.ModTime()) {
				continue
			}
			newest[id] = cand{home, p, thread, st, i >= len(live)}
		}
	}
	keep := n.keptSessions()
	var out []sessionhistory.Item[sessionhistory.Row]
	for id, c := range newest {
		if n.isAssistantSession(id) || n.agentFiltered("codex", c.path) && !keep[id] || n.codexBlocked(id) {
			continue
		}
		m := n.meta(c.path, c.st)
		updated := lastUsed(m, c.st)
		if !q.In(updated) || !n.sessionScopeAllows(m.cwd) || n.restBlocked(id, m.cwd, keep) {
			continue
		}
		s := proto.Session{
			SessionID: id, Agent: "codex", SourceKind: "codex_history", SourceThreadID: c.thread, Status: proto.StatusOffline,
			Cwd: m.cwd, Model: m.model, LastText: snippet(m.lastText), UpdatedAt: updated, Rev: c.st.Size(),
			AgentSurface: m.surface, Title: threadTitle(c.home, c.thread), AgentName: filepath.Base(c.home),
			Archived: c.archived, Capabilities: &proto.SessionCapabilities{Read: true},
		}
		untitled(&s, m)
		out = append(out, sessions.HistoryItem(sessionhistory.Row{Session: s, Source: sessionhistory.SourceCodex, ActiveAt: updated}))
	}
	return sessionhistory.Sorted(out)
}
