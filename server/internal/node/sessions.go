package node

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harnesscaps"
	"github.com/shannon0321/jarvis/server/internal/node/listpace"
	"github.com/shannon0321/jarvis/server/internal/node/sessiondigest"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

func (n *Node) sessionDomain() *sessions.Domain {
	n.sessionsOnce.Do(func() {
		n.sessions = sessions.New(sessions.Dependencies{
			Clock: sessionClock{}, WatchClock: sessionClock{},
			NodeLock: &n.mu, EvictFiles: n.evictFiles, ListKey: sessiondigest.Key,
		})
	})
	return n.sessions
}

// hostNotices applies what the host says beyond the state: a failure notice (FailureReason, the state stays the
// turn's), and an attention the agent is past (a message came in after it: the turn's state, no reason). A host only
// clears its notices when a message comes through it; one sent another way leaves them standing.
func (n *Node) hostNotices(id string, s *proto.Session, a host.Agent) {
	if a.Failure == "" && a.AttentionAt.IsZero() {
		return
	}
	var promptAt time.Time
	if p := n.transcriptPath(id); p != "" {
		if st, err := os.Stat(p); err == nil {
			promptAt = n.meta(p, st).lastPromptAt
		}
	}
	if a.Failure != "" && (a.FailureAt.IsZero() || !promptAt.After(a.FailureAt)) {
		s.FailureReason = a.Failure
	}
	if !a.AttentionAt.IsZero() && promptAt.After(a.AttentionAt) && s.Status == proto.StatusBlocked {
		s.Status = a.TurnStatus
	}
}

// sessionList builds one inventory. Its native adapters share a lookup pass for this build.
func (n *Node) sessionList(ctx context.Context, refreshAgents bool) []proto.Session {
	return n.sessionListIn(ctx, refreshAgents, newListPass())
}

func (n *Node) sessionListIn(ctx context.Context, refreshAgents bool, pass *listPass) []proto.Session {
	source := sessionInventory{n: n, pass: pass}
	return n.sessionDomain().List(ctx, &source, refreshAgents)
}

type sessionInventory struct {
	n            *Node
	pass         *listPass
	liveClaudes  []claudeProc
	claudeStarts map[string]time.Time
	runtimePaths map[string]string // scoped recorder paths for this list
}

func (a *sessionInventory) AppendLive(ctx context.Context, out []proto.Session, seen map[string]bool, refreshAgents bool) ([]proto.Session, time.Time) {
	n, pass := a.n, a.pass
	if refreshAgents {
		_ = n.refreshHosts(ctx)
	}
	n.mu.Lock()
	agents := make(map[string]host.Agent, len(n.agents))
	for id, agent := range n.agents {
		agents[id] = agent
	}
	onList := n.onAgentsList // replaced whole with n.agents (mergeHostAgents), never changed in place
	n.mu.Unlock()
	a.liveClaudes = n.liveClaudes()
	a.claudeStarts = claudeProcessStarts(a.liveClaudes)
	claudeStarts := a.claudeStarts
	now := time.Now()

	// In id order, not the map's: the list is sorted by UpdatedAt with a stable sort, and rows that tie on it (live panes
	// with no transcript yet all have none) came out in a new order on every pass, each one a whole new list for the hub.
	for _, id := range slices.Sorted(maps.Keys(agents)) {
		a := agents[id]
		if !onList[id] { // a pane on Claude's agents list stays idle: the transcript is its parked session's (claudebg.go)
			a.AgentStatus = n.liveStatus(id, a, now)
		}
		s := proto.Session{
			SessionID: id, Cwd: a.Cwd, Status: a.AgentStatus, PaneID: a.PaneID, TabID: a.TabID,
			WorkspaceID: a.WorkspaceID, AgentName: a.Name, Title: a.Title, Agent: a.Agent,
			ExternalURL: a.ExternalURL,
		}
		native := n.nativeHarness(a.Agent)
		nativeTitle := native != nil && native.UsesNativeTitle()
		if native != nil {
			native.DecorateSession(&s)
		}
		n.placeIn(&s, a)
		s.Ports = n.portsOf(a.PaneID)
		if a.Agent == "codex" && s.Status == proto.StatusWorking && n.codexTurnOver(id, time.Now()) {
			s.Status = proto.StatusDone
		}
		n.hostNotices(id, &s, a)
		n.mu.Lock()
		if n.driving[id] && s.Status == proto.StatusBlocked {
			s.Status = proto.StatusIdle
		}
		n.mu.Unlock()
		if onList[id] { // its pane is on Claude's agents list: shown in its tab, picked from in its terminal (claudebg.go)
			s.Capabilities, s.ReadOnlyReason = &proto.SessionCapabilities{Read: true, Terminal: true}, claudeAgentsList
		}
		if s.Status == proto.StatusBlocked { // only while it still waits (not once the phone drives it)
			s.AttentionReason = a.Attention
		}
		if why := n.lostFirstPrompt(id, s.Status); why != "" { // its first message did not go in (terminal_first_input.go)
			s.Status, s.AttentionReason = proto.StatusBlocked, why
		}
		if !onList[id] { // the list's prompt is no suggestion of its
			s.Suggestion = n.noteStatus(id, a.Agent, a.PaneID, s.Status) // suggestion.go
		}
		// rollout: a Codex pane's rollout meta, for its effort.
		var rollout quickMeta
		var rolloutPath string
		if p := n.transcriptPathIn(id, pass); p != "" {
			if st, err := os.Stat(p); err == nil {
				m := n.meta(p, st)
				if sp := identity.SpaceAt(m.cwd); sp != "" {
					s.Space = sp
				}
				rolloutPath = p
				rollout = m
				if m.title != "" && !nativeTitle {
					s.Title = m.title
				}
				if s.Title == "" || s.Title == "Claude Code" && !m.titleManual {
					s.Title = ""
					untitled(&s, m)
				}
				s.Model, s.LastText, s.UpdatedAt, s.Rev = m.model, snippet(m.lastText), lastUsed(m, st), st.Size()
				s.AgentSurface = m.surface
				s.AsksRead = true // no question is read off the words: an older hub takes this as the node's word that none is put
				if !nativeTitle {
					s.Model = n.shownModel(id, m.model) // the pick made in the app until a reply shows the real one (model_switch.go)
				}
				m.turnErr.set(&s)
				s.Activity, s.ActivityAt = m.activityOf()
				n.setSessionContext(&s, m)
				s.ModelFallback = m.modelFallback
				s.WokeByTask = m.wake
				if s.Status == proto.StatusWorking || s.Status == proto.StatusBlocked {
					s.Queued = m.queue // an idle agent has taken everything; stale entries are from outside the tail
				}
				// Background shells keep running after the turn ends; background subagents are listed as subagents.
				n.setBackground(&s, m)
				s.Loop, s.Goal, s.Plan = m.loop, m.goal, m.plan
				s.Subagents = n.subagentsSince(id, claudeStarts[id])
			}
		}
		if m, rev, ok := n.indexedHistoryMeta(id); ok {
			s.LastText, s.Rev, s.Plan = snippet(m.lastText), rev, m.plan
			if m.contextTokens > 0 {
				n.setSessionContext(&s, m)
			}
		}
		native.DecorateTerminal(&s, func() { n.terminalModesRow(&s, rollout) })
		blockedSince := n.noteBlockedAt(id, s.Status == proto.StatusBlocked, now)
		if a.Agent == "codex" && s.Status == proto.StatusBlocked &&
			n.codexRolloutWorkingOverBlocked(ctx, id, a.PaneID, rolloutPath, rollout, blockedSince, now) {
			s.Status = proto.StatusWorking
			s.AttentionReason = ""
		}
		if a.Agent == "codex" {
			if _, thread, err := n.codexOwner(id); err == nil && thread.model != "" {
				s.Model = thread.model
			}
			n.codexRewindRow(id, &s)
			s.Capabilities.Sandbox = rollout.sandbox
			if mode := codex.PermissionMode(rollout.mode, rollout.sandbox); mode != "" { // its latest turn's, over its start's
				s.PermissionMode = mode
			}
			s.Capabilities.NativeSlashCommands = host.ParsePane(a.PaneID).Kind == host.Herdr && s.Capabilities.Send
			if c, thread, driven := n.codexEffortThread(id); driven {
				s.Model = n.codexModelNow(id, c, thread, s.Model)
				s.Capabilities.Model = proto.Bool(true)
			} else if s.Capabilities.Send && !s.Assistant && n.terminalCodexSettings(id, a) {
				s.Capabilities.Model = proto.Bool(true)
			}
			n.codexEffortRow(id, &s.Efforts, &s.Effort, rollout) // joined on its app-server: its effort (codex_effort.go)
			n.codexSpeedRow(&s)
		}
		if otherAgent(a) {
			s.ReadOnlyReason = otherNoReader(a.Agent)
		}
		if n.codexBlocked(id) {
			markCodexConflict(&s)
		}
		n.decorateIn(&s, pass)
		out = append(out, s)
		seen[id] = true
	}

	return out, now
}

func (a *sessionInventory) AppendPending(out []proto.Session, seen map[string]bool) []proto.Session {
	n, pass := a.n, a.pass
	for _, s := range n.starts.listed(seen) { // starting.go
		s.ControllerDriven = true // a start this host makes, which its reload waits for (reload.HostWork)
		n.namePlace(&s, "")
		n.decorateIn(&s, pass)
		out = append(out, s)
		seen[s.SessionID] = true
	}
	for _, s := range n.switches().listed(seen) { // an agent moving to another launcher, between its two (switch_share.go)
		s.ControllerDriven = true
		n.decorateIn(&s, pass)
		out = append(out, s)
		seen[s.SessionID] = true
	}

	return out
}

func (n *Node) runtimeOfflineKey(s *proto.Session, rm runtimeRowMeta, idsGen uint64) (sessions.RuntimeOfflineKey, bool) {
	if s.Status != proto.StatusOffline || rm.rowVersion == 0 {
		return sessions.RuntimeOfflineKey{}, false
	}
	st, stVer, _ := n.state.GetVersioned(s.SessionID)
	if st.PendingSwitch != nil || st.AwaitingFirstMessage {
		return sessions.RuntimeOfflineKey{}, false
	}
	n.mu.Lock()
	m := n.modes[s.SessionID]
	_, liveProc := n.procs[s.SessionID]
	livePane := n.agents[s.SessionID].PaneID != ""
	n.mu.Unlock()
	if liveProc || livePane || n.externalStarts.has(s.SessionID) {
		return sessions.RuntimeOfflineKey{}, false
	}
	var compactState, compactErr string
	var compactStart, compactEnd int64
	if s.Compaction != nil {
		compactState, compactErr = s.Compaction.State, s.Compaction.Error
		if !s.Compaction.StartedAt.IsZero() {
			compactStart = s.Compaction.StartedAt.UnixNano()
		}
		if s.Compaction.FinishedAt != nil && !s.Compaction.FinishedAt.IsZero() {
			compactEnd = s.Compaction.FinishedAt.UnixNano()
		}
	}
	var rowGen uint64
	if rm.transcript != "" && rm.transcript != s.SessionID {
		rowGen = idsGen
	}
	return sessions.RuntimeOfflineKey{
		ConnSerial:       rm.connSerial,
		RowVersion:       rm.rowVersion,
		StateVersion:     stVer,
		Transcript:       rm.transcript,
		AgyRoot:          rm.agy.Root,
		AgyConv:          rm.agy.Conversation,
		Mode:             m.Mode,
		ModeAt:           m.ModeAt.UnixNano(),
		Effort:           m.Effort,
		EffortAt:         m.EffortAt.UnixNano(),
		RowIDsGen:        rowGen,
		ControllerDriven: s.ControllerDriven,
		RunnerDriven:     s.RunnerDriven,
		RunnerStale:      s.RunnerStale,
		CompactionState:  compactState,
		CompactionError:  compactErr,
		CompactionStart:  compactStart,
		CompactionEnd:    compactEnd,
	}, true
}

// assistantRow checks the location of this publication, including a compaction
// boundary whose incoming transcript is not yet visible to independent callers.
func (n *Node) assistantRow(s *proto.Session, transcript, path string, pass *listPass) bool {
	if assistant, known := n.assistantSessionState(s.SessionID); known {
		return assistant
	}
	if transcript == "" {
		path = n.ownTranscriptPath(s.SessionID)
	}
	return n.assistantTranscript(path, pass) || identity.IsAssistantDir(s.Cwd)
}

func (a *sessionInventory) AppendRuntime(out []proto.Session, seen map[string]bool) ([]proto.Session, int) {
	from := len(out)
	out, inventory := a.n.runtimes.appendSessionsMeta(out)
	if a.pass != nil {
		a.pass.runtimes = inventory.threads
	}
	return a.mergeRuntimeRows(out, from, inventory, seen)
}

// mergeRuntimeRows decorates the snapshot after the registry locks have been released.
func (a *sessionInventory) mergeRuntimeRows(out []proto.Session, from int, inventory runtimeInventory, seen map[string]bool) ([]proto.Session, int) {
	peak := len(out)
	j := from
	for i := from; i < len(out); i++ {
		s := &out[i]
		if seen[s.SessionID] {
			continue
		}
		var rm runtimeRowMeta
		if i-from < len(inventory.meta) {
			rm = inventory.meta[i-from]
		}
		hidden, path := a.mergeRuntimeRow(s, rm, &inventory)
		if path != "" {
			if a.runtimePaths == nil {
				a.runtimePaths = make(map[string]string)
			}
			a.runtimePaths[s.SessionID] = path
		}
		for _, id := range hidden {
			seen[id] = true
		}
		seen[s.SessionID] = true
		if j != i {
			out[j] = *s
		}
		j++
	}
	out = append(out[:from], harness.DeduplicateRuntimeMirrors(out[from:j], func(id string) string { return a.n.runtimes.agyOf(id).Conversation })...)
	clear(out[len(out):peak])

	return out, peak
}

// mergeRuntimeRow returns hidden IDs and the scoped path used for final turn and subagent state.
func (a *sessionInventory) mergeRuntimeRow(s *proto.Session, rm runtimeRowMeta, inventory *runtimeInventory) ([]string, string) {
	n := a.n
	cacheKey, cacheable := n.runtimeOfflineKey(s, rm, inventory.idsGen)
	if cacheable {
		if cached, ok := n.lookupRuntimeOffline(s.SessionID, cacheKey); ok {
			*s = cached.Row
			s.SetForkSupport(cached.Forkable)
			return cached.Hidden, cached.TranscriptPath
		}
	}

	path := n.claudeFile(rm.transcript)
	assistant := runtimeSessionID(s.SessionID) && n.assistantRow(s, rm.transcript, path, a.pass)
	st, _ := n.decorateState(s, false)
	if !assistant {
		n.markRuntimeStopped(s, st.StopCause, inventory.owners[s.SessionID])
	}
	if pick := st.PendingSwitch; pick != nil && time.Since(pick.At) <= switchMaxAge {
		s.PendingSwitch = pick
	}
	if assistant {
		if mode := n.assistantModeOf(s.SessionID); mode != "" { // the assistant keeps its mode (assistant_runtime.go)
			s.PermissionMode = mode
		}
	}
	var hidden []string
	// A conversation in a Claude transcript here (runtimetranscript.go): what it says, and its own row goes. Under
	// an id of its own, the ids it went by go too, named on the row for the manager's archive (runtimealiases.go).
	merged := path != "" && n.mergeRuntimeTranscript(s, path)
	if merged {
		if rm.transcript != s.SessionID {
			hidden = n.aliasesOf(s.SessionID, rm.transcript, path, inventory.listed)
			s.SetAliases(hidden)
		}
	} else {
		n.mergeRuntimeAgy(s, rm.agy)
		if s.Agent == agyAgent && s.SourceInstanceID == agyRuntimeID {
			n.markAgyExternalTerminal(s)
		}
	}
	forkable := n.runtimeForkable(*s, merged && !assistant && isClaudeTranscript(path, rm.transcript))
	if cacheable {
		n.putRuntimeOffline(s.SessionID, sessions.RuntimeOfflineEntry{
			Key:            cacheKey,
			Row:            *s,
			Hidden:         hidden,
			Forkable:       forkable,
			TranscriptPath: path,
		})
	}
	s.SetForkSupport(forkable)
	return hidden, path
}

func (a *sessionInventory) AppendNative(out []proto.Session, seen map[string]bool) []proto.Session {
	n := a.n
	for _, s := range n.assistantSessions() {
		if !seen[s.SessionID] {
			out = append(out, s)
			seen[s.SessionID] = true
		}
	}
	for _, s := range n.claudeSessions(a.liveClaudes, seen) { // claudes outside Persona's panes (claudebg.go)
		out = append(out, s)
		seen[s.SessionID] = true
	}
	for _, s := range n.codexSessionsIn(seen, a.pass) {
		out = append(out, s)
	}
	for _, s := range n.codexAssistantsAtRest(seen) {
		out = append(out, s)
		seen[s.SessionID] = true
	}
	return out
}

func (a *sessionInventory) AppendResting(ctx context.Context, out []proto.Session, seen map[string]bool) []proto.Session {
	n, pass := a.n, a.pass
	from := len(out)
	out = n.appendOffline(out, seen)
	n.markInterrupted(out[from:], seen) // the restart cut these off (#1917)
	for i := from; i < len(out); i++ {
		n.decorateIn(&out[i], pass)
		n.markStopped(&out[i]) // read-only (stopped.go, #4754)
	}
	return out
}

func (a *sessionInventory) JoinEngineHistory(rows []proto.Session) map[string]bool {
	codex.ResolveHierarchy(rows) // Terminal-owned parents were seen before history was added. Resolve before removing rows.
	if chains := a.n.state.EngineHistories(); chains != nil {
		return joinStretches(rows, chains)
	}
	return nil
}

func (a *sessionInventory) ObserveRunning(s *proto.Session) {
	a.n.observedRunning(s.SessionID)
	a.n.noteGatewayRunning(s)
}

func (a *sessionInventory) ScopeAllows(cwd string) bool { return a.n.sessionScopeAllows(cwd) }

func (a *sessionInventory) ListBlocked(id, cwd string) bool { return a.n.listBlocked(id, cwd) }

func (a *sessionInventory) ToolLoop(id string) *proto.ToolLoop { return a.n.toolLoopOf(id) }

func (a *sessionInventory) DecorateKeptRow(s *proto.Session) {
	n := a.n
	s.WorkspaceCwd = n.sessionWorkspaceCwd(s.Cwd)
	n.fillDiscoveredGitPlace(s, "")
	if s.SourceKind != proto.SourceRuntime {
		s.SetForkSupport(n.forkable(*s))
	}
	if s.Capabilities != nil && s.Capabilities.Harness == nil {
		harnesscaps.Decorate(s)
	}
	n.nativeHarness(s.Agent).DecorateChannels(s)
	if s.SourceKind == proto.SourceRuntime && s.Capabilities != nil && s.Capabilities.Harness != nil && s.Capabilities.Harness.SlashCommands {
		if h := n.runtimes.ownerOf(s.SessionID); h != nil && h.supportsCatalog() {
			s.Capabilities.Harness.SessionCatalog = true
		}
	}
}

func (a *sessionInventory) FinalizeRows(ctx context.Context, out []proto.Session, now time.Time) []proto.Session {
	n := a.n
	n.applyCodexGoals(ctx, out, now, codex.ReadGoals)
	n.joinFolderSpaces(out) // one folder, one space, whichever app placed a session there (folderspace.go)
	a.applyTurnSnapshots(out, now)
	for i := range out {
		n.decorateCompanion(&out[i])
		n.nativeHarness(out[i].Agent).ProjectSession(&out[i])
	}
	sortNewestFirst(out)
	return out
}

func (a *sessionInventory) applyTurnSnapshots(rows []proto.Session, now time.Time) {
	for i := range rows {
		row := &rows[i]
		a.applyTurnSnapshot(row)
		if row.Status == proto.StatusOffline || row.Status == proto.StatusInterrupted {
			row.Background = nil
		}
		turnmodel.ApplyContext(row)
	}
	a.reconcileSessionSubagents(rows, now)
}

// applyTurnSnapshot uses local state for a runtime only when this row names
// its recorder. A file cached under the same public ID can belong to a predecessor.
func (a *sessionInventory) applyTurnSnapshot(row *proto.Session) {
	n := a.n
	path := a.runtimePaths[row.SessionID]
	if row.SourceKind == proto.SourceRuntime && path == "" {
		return
	}
	n.mu.Lock()
	source := n.files[row.SessionID]
	if row.SourceKind != proto.SourceRuntime {
		path = n.paths[row.SessionID]
	}
	scan := n.bgScans[path]
	n.mu.Unlock()
	if row.SourceKind == proto.SourceRuntime && source != nil && source.Where() != path {
		source = nil
	}
	if source != nil {
		prevBg, prevEnded := row.Background, row.BackgroundEnded()
		source.TurnSnapshot().Apply(row)
		if n.nativeHarness(row.Agent).ReadsSidechainFiles() || row.Attached && row.SourceKind == "codex_app_server" {
			row.Background = prevBg // the live adapter has already reconciled work against its native lifecycle
			row.SetBackgroundEnded(prevEnded)
		}
	} else if scan != nil {
		scan.mu.Lock()
		if !scan.pending && scan.off == row.Rev {
			// The selective reader sees all plan mutations as well as the file-backed preview.
			scan.meta.TurnState().ApplyPlan(row)
		}
		scan.mu.Unlock()
	}
}

var sortNewestFirst, snippet, promptTitle = harness.SortNewestFirst, harness.Snippet, harness.PromptTitle

func (n *Node) decorate(s *proto.Session) { n.decorateIn(s, nil) }

// decorateIn is decorate looking up through a list pass (listPass; nil: each time).
func (n *Node) decorateIn(s *proto.Session, pass *listPass) {
	if s.PaneID != "" && s.Host == "" {
		s.Host = host.ParsePane(s.PaneID).Kind // the host it runs in (#2576)
	}
	if st, ok := n.decorateState(s, true); ok {
		s.Compaction = st.Compaction
		s.PendingSwitch = st.PendingSwitch   // launcher_switch.go
		s.SetEngineHistory(st.EngineHistory) // engine_switch.go
	}
	if active := n.runtimes.compactionState(s.SessionID); active != nil {
		s.Compaction = active
	}
	n.decorateModelRecovery(s) // node-owned recovery marker, and the shipped fallback-card projection (#7824)
	if s.PendingSwitch == nil {
		s.PendingSwitch = n.unrecordedSwitch(s.SessionID)
	}
	if ps := s.PendingSwitch; ps != nil && time.Since(ps.At) > switchMaxAge {
		s.PendingSwitch = nil // dropped by the next message that would carry it out: not shown as waiting meanwhile
	}
	if s.Launcher == "" {
		s.Launcher = n.inferLauncher(s.SessionID)
	}
	sessions.NormalizeRowModel(s) // keep the echoed model for display, clearing stand-in markers ("<synthetic>")
	n.applyLauncherContextWindow(s)
	if s.Title == "" && s.HerdrTabName() == "" {
		s.Title = filepath.Base(s.Cwd)
	}
	s.BypassAvailable = n.hooks.canBypass(s.SessionID) // modes.go claudeCanBypass
	n.modeRestartRow(s)                                // mode_restart.go
	n.ultracodeRow(s, pass)
	n.wakeEffortChange(s)
}

// decorateState restores metadata recorded when Persona started the session.
func (n *Node) decorateState(s *proto.Session, managesModel bool) (sessions.Record, bool) {
	st, ok := n.state.Get(s.SessionID)
	if ok && isCodexWaitID(s.SessionID) && st.Launcher == "" {
		return sessions.Record{}, false // a manually discovered waiting row's pane binding is not an app start
	}
	if ok {
		s.StartedByPersona = true
		if s.SourceKind == proto.SourceRuntime {
			s.AwaitingFirstMessage = st.AwaitingFirstMessage
		}
		s.Launcher = st.Launcher
		s.SetCreationID(st.CreationID)
		if st.ContextBinding != nil && contextpolicy.Binding(*s) == nil {
			var facets proto.SessionFacets
			if s.Facets != nil {
				facets = *s.Facets
			}
			facets.ContextBinding = st.ContextBinding
			s.Facets = &facets
		}
		s.OffLauncher = n.offLauncher(s.SessionID) // its claude not started by Persona's command (offlauncher.go)
		if st.TaskExecution {
			classifyTaskTurnFailure(s)
		}
		if managesModel {
			model := st.Model
			s.RequestedModel = &model
		}
		// A row without a pane is listed where its record says it started, when that is an assistant or space
		// directory: not where a `cd` in its transcript left it (#2368). A pane's directory is its host's.
		if sp := identity.SpaceAt(st.Cwd); sp != "" {
			s.Space = sp
		}
		if s.Cwd == "" || s.PaneID == "" && identity.IsAssistantDir(st.Cwd) {
			s.Cwd = st.Cwd
		}
	}
	return st, ok
}

const (
	pollFailBackoffFirst = 2 * time.Second
	pollFailBackoffMax   = 30 * time.Second
)

// hostFailBackoff throttles repeated snapshot attempts for a host that is failing to answer (for example herdr on a
// computer where it is not installed or not running). A watcher kick or a successful snapshot resets the host at once.
type hostFailBackoff struct {
	gap     map[string]time.Duration
	retryAt map[string]time.Time
}

func newHostFailBackoff() *hostFailBackoff {
	return &hostFailBackoff{gap: map[string]time.Duration{}, retryAt: map[string]time.Time{}}
}

func (b *hostFailBackoff) skip(kind string, now time.Time, kicked bool) bool {
	if kicked {
		delete(b.gap, kind)
		delete(b.retryAt, kind)
		return false
	}
	until, ok := b.retryAt[kind]
	return ok && now.Before(until)
}

func (b *hostFailBackoff) record(kind string, failed bool, now time.Time) {
	if !failed {
		delete(b.gap, kind)
		delete(b.retryAt, kind)
		return
	}
	next := min(max(2*b.gap[kind], pollFailBackoffFirst), pollFailBackoffMax)
	b.gap[kind] = next
	b.retryAt[kind] = now.Add(next)
}

// pollAgents refreshes the hosts' state every second (only the ones due) and pushes sessions.changed when anything
// visible changes. Each watcher host is snapshotted on its own stream's changes and at most every slowSnapshot while
// its stream is live, independently of the other hosts (the combined engine): a herdr-core event never snapshots
// herdr and vice versa.
func (n *Node) pollAgents(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	last := map[string]time.Time{} // host kind → its last snapshot
	backoff := newHostFailBackoff()
	var listed time.Time
	working := true // the last list had a row at work, which moves with time: the next tick builds whatever else did
	for {
		kicked, ok := nextChange(ctx, t.C, n.hostSig, listed)
		if !ok {
			return
		}
		now := time.Now()
		var due []host.Host
		for _, h := range n.hosts.All() {
			if backoff.skip(h.Kind(), now, kicked[h.Kind()]) {
				continue
			}
			if n.hostDue(h.Kind(), last[h.Kind()], kicked[h.Kind()]) {
				due = append(due, h)
			}
		}
		// The transcripts (revs) are checked every tick regardless; a host that does not answer (not installed or not
		// running) does not stop the list: runtimes, the assistant and the transcripts do not need it. Its agents stay
		// as last seen (refreshHosts).
		if len(due) > 0 {
			failed, _ := n.refreshHostsWithFailures(ctx, due...)
			now = time.Now()
			for _, h := range due {
				last[h.Kind()] = now
				backoff.record(h.Kind(), failed[h.Kind()], now)
			}
		}
		// The tick builds only when no asked build just read the same, and what the list reads moved, a row is at work
		// or slowSnapshot passed: an idle node reads a few stats a second, not every row's files (listpace).
		key := ""
		if !working {
			key = n.listInputs()
		}
		if !n.listPush.Tick(key) {
			continue
		}
		list := n.sessionList(ctx, false)
		listed = time.Now()
		working = slices.ContainsFunc(list, func(s proto.Session) bool { // Background lists running tasks only
			return s.Status == proto.StatusWorking || s.Status == proto.StatusBlocked || len(s.Background) > 0 ||
				slices.ContainsFunc(s.Subagents, runningSubagent)
		})
		if revs := n.publish(list); len(revs) > 0 {
			n.kickPorts() // a tool call ran: it may have started (or stopped) a server (ports.go)
		}
	}
}

// listInputs fingerprints what a list reads that tells of no change of its own: each transcript's size and time (one
// grows), the agents the hosts report, and the projects directories a new transcript appears in (pollAgents).
func (n *Node) listInputs() string {
	n.mu.Lock()
	paths := slices.Sorted(maps.Values(n.paths))
	agents, _ := json.Marshal(n.agents)
	n.mu.Unlock()
	return listpace.Fingerprint(paths, string(agents), n.pathLooks.Stamp(n.projectDirs))
}

func runningSubagent(a proto.Subagent) bool { return a.Running }

// publish pushes a rebuilt list to the hub: the whole list when anything it shows changed, else only the revs that
// moved (a transcript grew: a few bytes instead of the list, so the app can pull those sessions). It returns the
// revs that moved. Runtimes (runtimes.go) publish through it too when their list changes.
func (n *Node) publish(list []proto.Session) map[string]int64 {
	n.cuaSessions.Observe(list) // a driver session whose owner failed or ended is let go (cuadriver)
	changed, revs := n.sessionDomain().TrackInventory(list, false)
	if n.peer == nil {
		return revs
	}
	if changed {
		n.sendSessions(list)
	} else if len(revs) > 0 {
		n.sessionDomain().SendRevisions(n.peer, revs)
	}
	return revs
}

// listBlocked: the live list leaves session sid out for its working folder cwd: a blocked Agent folder or Claude config
// folder, except the assistant's own conversations and the sessions the hub keeps.
func (n *Node) listBlocked(sid, cwd string) bool {
	return cwd != "" && n.cwdBlocked(cwd) && !n.isAssistantSession(sid) && !n.keptSessions()[sid]
}

func (n *Node) markAgyExternalTerminal(s *proto.Session) {
	if s.PaneID == "" && s.Capabilities != nil && s.Capabilities.Send {
		n.agyPresence(s.SessionID).Apply(s)
	}
}
