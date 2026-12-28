package node

import (
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const offlineWindow = sessions.OfflineWindow

// The offline discovery snapshot is shared by a resident node's successive hub connections.
var offlineCache struct {
	sync.Mutex
	sessions.OfflineCache
	runtime sessions.RuntimeOfflineCache
}

func (n *Node) lookupRuntimeOffline(id string, key sessions.RuntimeOfflineKey) (sessions.RuntimeOfflineEntry, bool) {
	offlineCache.Lock()
	defer offlineCache.Unlock()
	return offlineCache.runtime.Lookup(sessionClock{}, n.offlineCacheKey(), id, key)
}

func (n *Node) putRuntimeOffline(id string, entry sessions.RuntimeOfflineEntry) {
	offlineCache.Lock()
	defer offlineCache.Unlock()
	offlineCache.runtime.Put(sessionClock{}, n.offlineCacheKey(), id, entry)
}

func (n *Node) appendOffline(dst []proto.Session, live map[string]bool) []proto.Session {
	offlineCache.Lock()
	defer offlineCache.Unlock()
	return offlineCache.Append(sessionClock{}, n.offlineCacheKey(), dst, live, n.scanOffline)
}

// setKept replaces the sessions that are always listed; the next list has them.
func (n *Node) setKept(ids []string) {
	m := map[string]bool{}
	for _, id := range ids {
		if validID(id) {
			m[id] = true
		}
	}
	n.mu.Lock()
	n.kept = m
	n.mu.Unlock()
	forgetOfflineScan()
}

// forgetOfflineScan drops the cached scan of offline transcripts: the next list scans again.
func forgetOfflineScan() {
	offlineCache.Lock()
	offlineCache.Invalidate()
	offlineCache.runtime.Invalidate()
	offlineCache.Unlock()
}

func (n *Node) keptSessions() map[string]bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.kept
}

func (n *Node) scanOffline() []proto.Session {
	paths := n.globProjects("*", "*.jsonl")
	n.maybePruneGoneMetas(paths)
	keep := n.keptSessions()
	n.mu.Lock()
	forked := maps.Clone(n.forked)
	n.mu.Unlock()
	reader := offlineClaudeReader{n: n, project: n.assistantProject(), persona: n.personaProjectDirs(), keep: keep}
	source := sessions.ClaudeOfflineFiles{Paths: paths, Kept: keep, Forked: forked, Unlisted: n.runtimes.unlistedTranscripts()}
	return n.sessionDomain().ScanOfflineClaude(source, &reader)
}

type offlineClaudeReader struct {
	n       *Node
	project string
	persona []string
	keep    map[string]bool
}

func (r *offlineClaudeReader) AssistantProject(project string) bool {
	return isAssistantProject(project, r.project)
}

func (r *offlineClaudeReader) FilteredClaude(path string) bool {
	return r.n.agentFiltered("claude", path)
}

func (r *offlineClaudeReader) ClaudeOneShot(id, project, path string, info os.FileInfo) bool {
	return r.n.oneShotRun(id, project, path, info, r.persona)
}

func (r *offlineClaudeReader) RestingClaudeRow(id, path string, info os.FileInfo, assistant, kept bool) (proto.Session, bool) {
	n := r.n
	m := n.meta(path, info)
	if isLauncherCheckRun(path, m) {
		return proto.Session{}, false // a launcher health check's run, a hundred a day on each computer: no session of the user's (#2959)
	}
	// Where the session is: an assistant conversation's start directory, before the filters look at it.
	title, cwd := m.title, n.assistantHome(id, m.cwd)
	if assistant && !identity.IsAssistantDir(cwd) && !identity.InSpace(cwd) {
		base := filepath.Base(filepath.Dir(path))
		if dir := n.assistantDirOfProject(base); dir != "" {
			cwd = dir
		} else if !isMeetingRoomProject(base) {
			if strings.HasSuffix(base, "-assistant") {
				cwd = identity.AssistantDir(n.home)
			}
		}
	}
	if !n.sessionScopeAllows(cwd) {
		return proto.Session{}, false
	}
	// A blocked Agent folder never takes the assistant's own conversations or the sessions the hub keeps out, at
	// rest as in the live list (sessions.go); a blocked Claude config folder still does here.
	if n.restBlocked(id, cwd, r.keep) {
		return proto.Session{}, false
	}
	// Sessions that never produced output (hook probes): small files read whole with no title and no words. A bigger
	// one only had its tail read, and a tail of tool calls under one huge line says nothing; the main conversation is
	// listed whatever its tail holds. Dropping it left the app and the web with no session for the main chat, and its composer
	// disabled (#1163: its last turn stopped mid tool call, under a 377 KB line).
	if m.lastText == "" && m.lastTextAt.IsZero() && m.title == "" && !kept && info.Size() <= quickTail {
		return proto.Session{}, false
	}
	n.setPath(id, path)
	s := proto.Session{
		SessionID: id, Title: title, Cwd: cwd, Status: proto.StatusOffline, Model: n.shownModel(id, m.model),
		Agent: "claude", AgentSurface: m.surface,
		LastText: snippet(m.lastText), UpdatedAt: lastUsed(m, info), Rev: info.Size(),
	}
	s.Activity, s.ActivityAt = m.activityOf()
	setContext(&s, m)
	m.turnErr.set(&s) // Preserve the full gateway error and its reset after the terminal Agent exits.
	s.ModelFallback = m.modelFallback
	n.setModelRestore(&s, path, m)
	n.terminalModesRow(&s, m)
	untitled(&s, m)
	return s, true
}

// codexAssistantsAtRest lists the assistant's Codex conversations whose process has been let go (assistantIdleTimeout).
// scanOffline reads only Claude's projects and codexSessions keeps the assistant's out of Agents, so such a conversation
// had no row at all, and every client turned its composer off, with nothing left to send the message that resumes it (#2126).
func (n *Node) codexAssistantsAtRest(seen map[string]bool) []proto.Session {
	if n.state == nil || n.codices == nil {
		return nil
	}

	cwds := map[string]string{}
	for id, st := range n.state.Records {
		if !seen[id] && validID(id) && identity.IsAssistantDir(st.Cwd) {
			cwds[id] = st.Cwd
		}
	}

	keep := n.keptSessions()
	type cand struct {
		id, path string
		st       os.FileInfo
	}
	var cands []cand
	for id := range cwds {
		path := n.codexPath(id)
		if path == "" {
			continue
		}
		st, err := os.Stat(path)
		if err != nil || !keep[id] && time.Since(st.ModTime()) > sessions.OfflineWindow {
			continue
		}
		cands = append(cands, cand{id, path, st})
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].st.ModTime().After(cands[j].st.ModTime()) })
	var out []proto.Session
	quiet := 0
	for _, c := range cands {
		if !keep[c.id] {
			if quiet++; quiet > sessions.MaxAssistantOffline {
				continue
			}
		}
		m := n.meta(c.path, c.st)
		s := proto.Session{
			SessionID: c.id, Title: m.title, Cwd: cwds[c.id], Status: proto.StatusOffline, Model: m.model, Agent: "codex",
			LastText: snippet(m.lastText), UpdatedAt: lastUsed(m, c.st), Rev: c.st.Size(),
		}
		s.Activity, s.ActivityAt = m.activityOf()
		setContext(&s, m)
		s.ModelFallback = m.modelFallback
		s.PermissionMode, s.Effort = n.currentModes(c.id, m)
		untitled(&s, m)
		n.decorate(&s)
		out = append(out, s)
	}
	return out
}

var nonAlnum = lazyre.New(`[^A-Za-z0-9]`)

// assistantProject is the projects directory name Claude Code keeps for this node's assistant directory.
func (n *Node) assistantProject() string {
	return nonAlnum.ReplaceAllString(identity.AssistantDir(n.home), "-")
}

// assistantDirOfProject is the directory of this node's assistant whose projects directory
// Claude Code names base, "" for any other. Only this node's own names map back: the projects directory's name is
// lossy ("/", ".", "-" and "_" all become "-"), so the former state directory's or a symlinked home's cannot be told
// apart from another directory's (assistant-bin, another manager's assistant-m-<hex>).
func (n *Node) assistantDirOfProject(base string) string {
	if base == n.assistantProject() {
		return identity.AssistantDir(n.home)
	}
	return ""
}

// assistantHome is the directory session id is listed in at rest: the directory its node record says it started in,
// when that is an assistant or space directory (the unresolved path its running process and resumes use), else cwd
// (what its transcript says: where an assistant conversation started, an agent's latest directory, #2368).
func (n *Node) assistantHome(id, cwd string) string {
	if n.state == nil {
		return cwd
	}
	if st, ok := n.state.Get(id); ok && (identity.IsAssistantDir(st.Cwd) || identity.InSpace(st.Cwd)) {
		return st.Cwd
	}
	return cwd
}

// isAssistantProject: base is the name of the projects directory Claude Code keeps for the assistant's directory
// (own: this node's, assistantProject). The assistant may have run under ~/.persona or the former state directory
// (compat.StateDir), through a symlinked home, so the name is matched by its end as well (#1423: a copy under the
// former name is the assistant's too).
func isAssistantProject(base, own string) bool {
	if base == own {
		return true
	}
	if isMeetingRoomProject(base) { // a meeting's room (assistant_guest.go): an assistant conversation, whatever runs it now
		return true
	}
	for _, suffix := range assistantProjectSuffixes() {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	return false
}

// isMeetingRoomProject: base is the projects folder of a meeting room's directory (guest-meeting/<recording id> in the
// node's state directory, either spelling).
func isMeetingRoomProject(base string) bool {
	former := "-" + nonAlnum.ReplaceAllString(compat.StateDir, "-")
	for _, mark := range []string{"--persona-guest-meeting-", former + "-guest-meeting-"} {
		if i := strings.LastIndex(base, mark); i >= 0 && uuidRe.MatchString(base[i+len(mark):]) {
			return true
		}
	}
	return false
}

// assistantProjectSuffixes are the ends isAssistantProject matches, built on first use (not at start: every short
// personad command would pay for the regexp) instead of on every call, once per Codex thread and transcript per list.
var assistantProjectSuffixes = sync.OnceValue(func() []string {
	former := "-" + nonAlnum.ReplaceAllString(compat.StateDir, "-") // "." becomes "-" as in the project's name
	return []string{"--persona-assistant", former + "-assistant"}
})

// isLauncherCheckRun: the transcript at path is a launcher health check's: its directory — a temp directory the check
// made and removed when it ended — no longer exists, and the run started there (the head's start directory, which
// Claude Code names even after `cd`s; the check never runs a Bash that could move). A directory of the user's own with
// a similar name exists, so the name alone is not enough (#2959). The head is the meta the listing has already read.
func isLauncherCheckRun(path string, m quickMeta) bool {
	if !isLauncherCheckProject(filepath.Base(filepath.Dir(path))) {
		return false
	}
	if st, err := os.Stat(m.start); err == nil && st.IsDir() {
		return false // the directory exists: not one of the check's
	}
	// Before a big first read the head is still running: it holds the check's prompt or nothing, never a start
	// directory; decide on what is known, and let the next pass (the read finishes) be exact.
	return m.start == "" || isLauncherCheckDir(m.start)
}
