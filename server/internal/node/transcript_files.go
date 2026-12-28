package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/filemeta"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/sysmon"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// noTranscript is file's error for a session id this machine has no transcript for: an unknown id (a stale link, a
// client that sent the wrong field) or a file that is gone. Its text is the one the node has always given.
type noTranscript struct{ id string }

func (e noTranscript) Error() string { return fmt.Sprintf("transcript for session %s not found", e.id) }

// readErr is the error a read of session id's history (session.items, session.item, session.image,
// session.visualization) answers: no transcript is codeNotFound, which the hub serves as 404 not_found (apierr.Call),
// not a 502 internal error (#9551), with why in data.reason (readReason), which the hub words (#11388). The message
// stays the one the node has always given. Sends, rewinds and the other callers of file keep the plain error: the
// manager takes a not_found send as "the session is gone" and withdraws its card (assistant sessionNotFound), which a
// missing file alone must not do.
func (n *Node) readErr(id string, err error) error {
	var nt noTranscript
	if !errors.As(err, &nt) {
		return err
	}
	re := &rpc.Error{Code: codeNotFound, Message: nt.Error()}
	if reason := n.readReason(id, nt.id); reason != "" {
		re.Data, _ = json.Marshal(map[string]string{"reason": reason})
	}
	return re
}

// readReason is why the node has no transcript of session id to read (missing: the session whose transcript it looked
// for): proto.NotFoundNoTranscript for a session it knows (knownSession), proto.NotFoundUnknownSession for one it has
// no record of. A subagent ("<session>@<agent>") goes by its session. None until the node's records have come from the
// hub on this connection (recordsLoaded: a session missing from them may still be Persona's), nor for a session an
// Agent runtime runs: registered ownership, a transcript the runtime names, or a runtime assistant conversation. The
// runtime-shaped id test is only a fallback for an unrecorded id: the node's own record can use that shape too (#11470).
func (n *Node) readReason(id, missing string) string {
	if parent, _, ok := splitSubagent(id); ok && parent == missing {
		id = parent
	}
	session, _, _ := strings.Cut(id, subagentSep)
	_, _, runtimeOwned := n.runtimes.belongs(session)
	if id != missing || runtimeOwned || n.runtimeAssistant(session) || n.runtimes.transcriptOf(id) != "" {
		return ""
	}
	if n.knownSession(id) {
		return proto.NotFoundNoTranscript
	}
	if runtimeSessionID(session) || !n.recordsLoaded() {
		return ""
	}
	return proto.NotFoundUnknownSession
}

// knownSession reports whether the node knows session id, which may have no transcript: a headless conversation, an
// agent that is live, a Codex thread it registered, or a session Persona started (its record, kept 60 days).
func (n *Node) knownSession(id string) bool {
	if n.isAssistantSession(id) {
		return true
	}
	if _, live := n.agent(id); live {
		return true
	}
	if _, known := n.codexSource(id); known {
		return true
	}
	_, known := n.state.Get(id)
	return known
}

// startingSession reports whether a session without a transcript may not have written its first line yet, so a read
// of its history answers an empty page rather than not_found: it runs (a live agent, an assistant process, an external
// start under way, a thread a Codex app-server has loaded: a new one has no rollout before its first message), waits
// for its first message (a Codex waiting row too: its record names its pane until a thread takes it, also before a
// host refresh lists it again after a reconnect), has a start in progress or one that failed within the time a failed
// start stays listed (startFailedFor), or was started less than the start bound (startWait) ago: by its record, or by
// a start that began since (startsBegun: a synchronous one, which a Resume always is, keeps the record's first time).
// A read of any other session without one is not_found (readErr): what it had to read is gone, or it never got a
// message (#11388, #11450).
func (n *Node) startingSession(id string) bool {
	n.mu.Lock()
	_, proc := n.procs[id]
	n.mu.Unlock()
	if proc || n.externalStarts.has(id) || n.codexLoaded(id) {
		return true
	}
	if _, live := n.agent(id); live {
		return true
	}
	if n.starts.get(id) != nil || n.startsBegun.within(id, n.startWait()) {
		return true
	}
	st, ok := n.state.Get(id)
	return ok && (st.AwaitingFirstMessage || isCodexWaitID(id) && st.Pane != "" ||
		!st.StartedAt.IsZero() && time.Since(st.StartedAt) < n.startWait())
}

// startsBegun is when the latest start of each session that startLog does not hold began: a synchronous start, and a
// conversation started again once healClaudeRefusalTranscript removed its only, refused, turn with its file. Until its
// process is listed it has no transcript, and the record's start time can be long past (startingSession).
type startsBegun struct {
	mu sync.Mutex
	m  map[string]time.Time
}

// begin notes a start of id now; the func it returns takes the note back (a start that failed) unless another start
// of id began since. Notes older than keep go.
func (b *startsBegun) begin(id string, keep time.Duration) (drop func()) {
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.m == nil {
		b.m = map[string]time.Time{}
	}
	for k, at := range b.m {
		if now.Sub(at) > keep {
			delete(b.m, k)
		}
	}
	b.m[id] = now
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.m[id].Equal(now) {
			delete(b.m, id)
		}
	}
}

// within: a start of id began less than d ago.
func (b *startsBegun) within(id string, d time.Duration) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	at, ok := b.m[id]
	return ok && time.Since(at) < d
}

// codexLoaded: a ready Codex app-server of this machine has session id's thread loaded (codexOwner), with or without
// a rollout yet.
func (n *Node) codexLoaded(id string) bool {
	if n.codices == nil {
		return false
	}
	_, _, err := n.codexOwner(id)
	return err == nil
}

// recordsLoaded: this connection has the hub's copy of the node's records (stateReady): not while it loads, nor after
// a load that failed and is tried again (reloadState) with none of them. A node outside Serve (a test, a command) has
// them once it is not loading.
func (n *Node) recordsLoaded() bool {
	if n.state.IsLoading() {
		return false
	}
	if n.stateReady == nil {
		return true
	}
	select {
	case <-n.stateReady:
		return true
	default:
		return false
	}
}

// transcriptPath finds <config dir>/projects/*/<id>.jsonl. One session can have a file in two config directories
// (resumed under another profile or copied to another project: the new writes go to the new copy, the old one stays):
// the newest is the one. A known path, reported by a hook or found here, is looked for again after half a minute, and
// stays a candidate: a hook may name a file outside the directories searched.
func (n *Node) transcriptPath(id string) string { return n.transcriptPathIn(id, nil) }

// transcriptPathIn is transcriptPath with a Codex rollout's stat taken from a list pass (listPass; nil: stat'ed
// here): the list stats each rollout already, and this ran again for every row every second.
func (n *Node) transcriptPathIn(id string, pass *listPass) string {
	p := n.findTranscriptPath(id, pass)
	if !n.scopedTranscriptAllows(p) {
		return ""
	}
	return p
}

// ownTranscriptPath is transcriptPath of session id's own file: never the transcript a runtime names for a session it
// lists under that id (a fork's line names Claude sessions by their own ids, runtimealiases.go).
func (n *Node) ownTranscriptPath(id string) string {
	p := n.findOwnTranscriptPath(id, "", nil)
	if !n.scopedTranscriptAllows(p) {
		return ""
	}
	return p
}

func (n *Node) findTranscriptPath(id string, pass *listPass) string {
	// A runtime's session whose conversation is a Claude transcript (runtimetranscript.go): that one's file.
	if t := n.runtimes.transcriptOf(id); t != "" {
		return n.findOwnTranscriptPath(t, "claude", pass)
	}
	return n.findOwnTranscriptPath(id, "", pass)
}

// findOwnTranscriptPath is the file of session id, which runs in harness kind ("": as harnessOf says). The path last
// found comes first, and each session is looked for in its own harness's files only: a Claude or agy session never in
// a Codex home. Only an id of no known harness is looked for in every harness's files.
func (n *Node) findOwnTranscriptPath(id, kind string, pass *listPass) string {
	if n.codexBlocked(id) {
		return ""
	}
	if src, ok := n.codexSource(id); ok && !n.ownedAssistantSource(id) {
		if src.path != "" {
			if _, err := pass.stat(src.path); err == nil {
				return src.path
			}
		}
		if p := rolloutPathIn(src.home, src.thread, pass); p != "" {
			return p
		}
		return "" // indexed histories have no rollout path
	}
	if strings.HasPrefix(id, "c0de-") {
		return n.oldCodexTranscript(id)
	}
	n.mu.Lock()
	p := n.paths[id]
	at, fresh := n.pathsAt[id]
	n.mu.Unlock()
	known := p != "" && fileExists(p)
	if known && fresh && time.Since(at) < pathRecheck {
		return p
	}
	if kind == "" {
		kind = n.harnessOf(id)
	}
	if !validID(id) {
		if known {
			return p
		}
		return ""
	}
	// Looking again is for a Claude transcript's newer copy in another projects directory. A cached non-Claude path
	// with no live rollout agent is returned directly. A live rollout instead rechecks its continuation segments.
	rollout := kind == "codex"
	if known && !isClaudeTranscript(p, id) && !rollout {
		n.setPath(id, p)
		return p
	}
	// A Codex or compatible-CLI agent's conversation is its rollout: the projects directories have nothing of it.
	if rollout {
		found := n.codexPath(id)
		if found != "" {
			n.setPath(id, found)
		}
		return found
	}
	if kind != "" && kind != "claude" { // another harness's conversation (agy, opencode, pi) has no Claude transcript
		return ""
	}
	// What the projects directories had for id at its last lookup holds while they stay as they were (dirmemo).
	looked, look := n.pathLooks.Fresh(id, n.projectDirs)
	var matches []string
	if !looked {
		matches = n.globProjects("*", id+".jsonl")
		n.pathLooks.Looked(id, look)
	}
	if known && !slices.Contains(matches, p) {
		matches = append(matches, p)
	}
	matches = filemeta.NewestFirst(matches)
	if len(matches) == 0 {
		if kind != "" {
			return ""
		}
		p := n.codexPath(id)
		if p == "" {
			return ""
		}
		matches = []string{p}
	}
	n.setPath(id, matches[0])
	return matches[0]
}

// pathRecheck is how long a found transcript path is trusted before transcriptPath looks for a newer copy.
const pathRecheck = 30 * time.Second

// isClaudeTranscript says whether path is a Claude transcript of session id (<projects>/<project>/<id>.jsonl) rather
// than a Codex or compatible-CLI rollout (rollout-<time>-<id>.jsonl) or another agent's history.
func isClaudeTranscript(path, id string) bool {
	return filepath.Base(path) == id+".jsonl"
}

// harnessOf is the kind of agent session id runs in, as its pane or its runtime's row says; "" for an id of neither
// (an offline transcript, an assistant's own conversation), the only ids looked for in every harness's files.
func (n *Node) harnessOf(id string) string {
	n.mu.Lock()
	a, ok := n.agents[id]
	n.mu.Unlock()
	if ok {
		return a.Agent
	}
	if h := n.runtimes.ownerOf(id); h != nil {
		if s, ok := h.row(id); ok {
			return s.Agent
		}
	}
	return ""
}

// setPath remembers session id's transcript path; transcriptPath looks for a newer copy after half a minute.
func (n *Node) setPath(id, p string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.paths[id] = p
	if n.pathsAt == nil {
		n.pathsAt = map[string]time.Time{}
	}
	n.pathsAt[id] = time.Now()
}

func validID(id string) bool { return nodeclient.ValidSessionID(id) }

func (n *Node) file(id string) (*transcript.File, error) {
	if f, _ := n.indexedCodexFile(id); f != nil {
		return f, nil
	}
	return n.transcriptFile(id)
}

// sourceItemsFile reads the canonical source of item rows, including a
// verified native SQLite snapshot when that is the transcript's owner.
func (n *Node) sourceItemsFile(id string) (*transcript.File, error) {
	if indexed, err := n.indexedCodexFile(id); err != nil || indexed != nil {
		return indexed, err
	}
	return n.exportFile(id)
}

func (n *Node) exportFile(id string) (*transcript.File, error) {
	unsupported := func() error {
		return refusal(proto.CodeNodeOutdated, "The transcript is a database history projection.", nil)
	}
	if _, _, projected := n.codexAppHistoryChat(id); projected {
		return nil, unsupported()
	}
	f, err := n.transcriptFile(id)
	if err != nil {
		return nil, err
	}
	if f.Indexed() {
		return nil, unsupported()
	}
	// Refuse a cached projection even when its database can no longer name
	// the session. The readable JSONL would still be stale.
	if dir := n.codexAppHistoryDir(); dir != "" && filepath.Dir(f.Where()) == filepath.Clean(dir) {
		return nil, unsupported()
	}
	return f, nil
}

func (n *Node) transcriptFile(id string) (*transcript.File, error) {
	n.mu.Lock()
	f := n.files[id]
	if f != nil {
		n.used(id)
	}
	n.mu.Unlock()
	if f != nil {
		n.followCopy(id, f)
		return f, nil
	}
	if _, _, sub := splitSubagent(id); sub {
		var err error
		if f, err = n.subagentFile(id); err != nil {
			return nil, err
		}
	} else if parent, agent, ok := strings.Cut(id, subagentSep); ok && n.runtimes.transcriptOf(parent) != "" {
		// A subagent of a runtime's session whose conversation is a Claude transcript: that transcript's subagent.
		var err error
		if f, err = n.subagentFile(n.runtimes.transcriptOf(parent) + subagentSep + agent); err != nil {
			return nil, err
		}
	} else {
		p := n.transcriptPath(id)
		if p == "" {
			return nil, noTranscript{id}
		}
		f = transcript.NewParsedFile(p, transcript.Sources{WindowBytes: transcriptLimits.Window, Claude: claude.Reader{}, Agent: "auto", ToolLoop: true,
			IndexDir: func() (string, error) { return privateCacheDir("transcript-offsets") }})
	}
	n.mu.Lock()
	if existing := n.files[id]; existing != nil {
		f = existing
	} else {
		n.files[id] = f
	}
	n.used(id)
	n.evictFiles()
	n.mu.Unlock()
	return f, nil
}

// warmTranscripts parses the live sessions' transcripts once, one at a time, soon after the node starts. Right
// after a (re)deploy the phone pulls every busy session, and parsing a transcript of a few hundred MB on that first
// request took up to 30 s (the hub gave up with a 502).
func (n *Node) warmTranscripts(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(5 * time.Second): // the first herdr snapshot is in
	}
	n.mu.Lock()
	ids := make([]string, 0, len(n.agents))
	for id := range n.agents {
		ids = append(ids, id)
	}
	n.mu.Unlock()
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		if f, err := n.file(id); err == nil {
			n.refresh(id, f)
		}
	}
}

// followCopy points an open transcript at the file transcriptPath names now, when that is another: moved since it was
// opened (a Codex thread archived or restored), or a newer copy took over (resumed in another project or profile, or
// copied when its working directory moved). The session list's rev and updated_at read that file, so the items must
// too (#1423). Relocate to another inode starts over. moved says it pointed the transcript elsewhere.
func (n *Node) followCopy(id string, f *transcript.File) (moved bool) {
	if f.Indexed() {
		return false
	}
	if p := n.transcriptPath(id); p != "" && p != f.Where() {
		f.Relocate(p)
		return true
	}
	return false
}

var transcriptLimits = sysmon.CacheBudget()
var maxFiles = transcriptLimits.Files

// used marks a parsed transcript as just asked for. Callers hold n.mu.
func (n *Node) used(id string) {
	if n.fileUse == nil {
		n.fileUse = map[string]uint64{}
	}
	n.useTick++
	n.fileUse[id] = n.useTick
}

// Watches own their files. Prefer keeping warm live sessions over offline
// rows, but a fleet of live sessions must still respect maxFiles.
func (n *Node) evictFiles() {
	for len(n.files) > maxFiles {
		oldest, at, active := "", uint64(0), false
		for id := range n.files {
			if n.sessionDomain().WatchedLocked(id) {
				continue
			}
			_, live := n.agents[id]
			if t := n.fileUse[id]; oldest == "" || active && !live || active == live && t < at {
				oldest, at, active = id, t, live
			}
		}
		if oldest == "" {
			return
		}
		delete(n.files, oldest)
		delete(n.fileUse, oldest)
	}
}
