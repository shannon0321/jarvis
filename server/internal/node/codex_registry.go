package node

import (
	"cmp"
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver/external"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/desktop"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

type codexRegistry struct {
	mu                   sync.Mutex
	config               proto.CodexConfig
	usageHomes           []string // nil until an authoritative list arrives from the hub
	discoveredUsageHomes []string
	claudeIDs            map[string]bool
	liveRollouts         map[string]string // rollout id → what holds it open (codexHolder)
	byPane               map[string]string
	threads              map[string]codexSource
	goals                codex.GoalCache
	remotes              map[string]*codexRemote
	retries              external.Backoff
	report               func(proto.CodexConfig)
	// handed: the hub handed this connection the inventory it keeps for the computer (node.configure's codex, every
	// connection: devices.connected). Until then the registry is a new Node's, without the threads the user joined, the
	// homes and the app-servers the hub kept, and the hub would store it over what it kept: reports wait for it
	// (rememberCodex), and held says one did.
	handed, held bool
	kick         chan struct{}
	scan         func() []codexProcess
	// checked lists the processes as scan does, and says whether it could (scanCodexProcessesChecked); nil: scan's
	// list, taken as complete.
	checked func() ([]codexProcess, bool)
	open    func([]codexProcess) map[int][]string // the rollouts each process holds open (openCodexRollouts)
}

type codexSource struct{ home, thread, path string }

func newCodexRegistry() *codexRegistry {
	return &codexRegistry{threads: map[string]codexSource{}, remotes: map[string]*codexRemote{}, scan: scanCodexProcesses, checked: scanCodexProcessesChecked, open: openCodexRollouts, kick: make(chan struct{}, 1)}
}

func (n *Node) configureCodex(c proto.CodexConfig) {
	if n.sessionScope != nil {
		discovery := false
		c = proto.CodexConfig{Homes: []string{n.sessionScope.codex}, LegacyHome: n.sessionScope.codex, Discovery: &discovery}
	}
	r := n.codices
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// The hub's record has other patterns than this node (changed while it was away): report it (codexHanded).
	r.held = r.held || !slices.Equal(c.BlockedHomes, r.config.BlockedHomes)
	codex.MergeInventory(&r.config, c, n.home, n.codexHome(), len(r.threads) != 0)
	if c.UsageHomes != nil {
		r.usageHomes = codex.CanonicalUsageHomes(*c.UsageHomes, n.home)
	}
}

func (n *Node) codexInventory() proto.CodexConfig {
	if n.codices == nil {
		return proto.CodexConfig{}
	}
	n.codices.mu.Lock()
	defer n.codices.mu.Unlock()
	return n.codices.config.Clone()
}

// rememberCodex reports the inventory for the hub to keep, once the hub handed this connection what it kept
// (codexHanded); before that it only notes that a report waits.
func (n *Node) rememberCodex() {
	r := n.codices
	if r == nil {
		return
	}
	r.mu.Lock()
	if !r.handed {
		r.held = true
		r.mu.Unlock()
		return
	}
	cfg, report := r.config.Clone(), r.report
	r.mu.Unlock()
	if report != nil {
		report(cfg)
	}
}

// codexHanded: node.configure handed the inventory the hub keeps (configureCodex merged it). A report that waited for
// it goes now, with what the node found meanwhile added to the hub's.
func (n *Node) codexHanded() {
	r := n.codices
	if r == nil {
		return
	}
	r.mu.Lock()
	held := r.held // before the hand-over a report waited; after it, configureCodex owes one
	r.handed, r.held = true, false
	r.mu.Unlock()
	if held {
		n.rememberCodex()
	}
}

// setBlockedCodexHomes takes the patterns of the Codex homes kept out on this computer (node.configure
// codex_homes_blocked, proto.CodexConfig.BlockedHomes): their homes, app-servers and threads leave the registry, their
// connections close, and the inventory goes to the hub, which then keeps none of them either.
func (n *Node) setBlockedCodexHomes(patterns []string) {
	r := n.codices
	if r == nil {
		return
	}
	patterns = proto.CodexHomePatterns(patterns, n.home, realPath)
	r.mu.Lock()
	if slices.Equal(r.config.BlockedHomes, patterns) {
		r.mu.Unlock()
		return
	}
	r.config.BlockedHomes = patterns
	r.config = r.config.WithoutBlockedHomes()
	r.discoveredUsageHomes = slices.DeleteFunc(r.discoveredUsageHomes, r.blocks)
	maps.DeleteFunc(r.threads, func(_ string, s codexSource) bool { return r.blocks(s.home) })
	maps.DeleteFunc(r.byPane, func(_, home string) bool { return r.blocks(home) })
	var closing []*codexRemote
	for id, c := range r.remotes {
		if r.blocks(c.spec.Home) {
			closing = append(closing, c)
			delete(r.remotes, id)
		}
	}
	r.mu.Unlock()
	for _, c := range closing {
		c.close()
	}
	n.rememberCodex()
}

// blocks: home is a blocked Codex home (setBlockedCodexHomes). r.mu is held.
func (r *codexRegistry) blocks(home string) bool { return r.config.HomeBlocked(home) }

// codexHomeBlocked is blocks for a caller without the registry's lock.
func (n *Node) codexHomeBlocked(home string) bool {
	n.codices.mu.Lock()
	defer n.codices.mu.Unlock()
	return n.codices.blocks(home)
}

func (n *Node) registerCodex(home, thread, path string) string {
	if n.codices == nil || !validID(thread) {
		return ""
	}
	return n.registerCanonicalCodex(codex.CanonicalHome(home, n.home), thread, path)
}

// registerCanonicalCodex is registerCodex for a home canonicalCodexHome already resolved: the loops that register every
// rollout of a home resolve it once, not once per rollout (each resolution walks the home's path with a stat per part).
func (n *Node) registerCanonicalCodex(home, thread, path string) string {
	r := n.codices
	if r == nil || !validID(thread) {
		return ""
	}
	if n.sessionScope != nil && !sameScopePath(home, n.sessionScope.codex) {
		return ""
	}
	if home == "" || !n.scopedTranscript(path) && path != "" {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.blocks(home) { // a blocked home's threads are not the user's to see (setBlockedCodexHomes)
		return ""
	}
	id := codex.SourceID(home, thread, r.config.LegacyHome)
	old := r.threads[id]
	path = codex.LatestRolloutPath(old.path, path)

	r.threads[id] = codexSource{home, thread, path}
	return id
}

func (n *Node) codexSource(id string) (codexSource, bool) {
	r := n.codices
	if r == nil {
		return codexSource{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.threads[id]
	return s, ok
}

func (n *Node) externalCodex(id string) bool {
	if n.codexBlocked(id) {
		return true
	}
	if n.isAssistantSession(id) {
		return false
	}
	if a, live := n.agent(id); live && a.Agent == "codex" {
		return false
	}
	if _, ok := n.codexSource(id); ok {
		return true
	}
	// An old opaque key must never fall through to Claude, even before inventory finishes loading.
	return strings.HasPrefix(id, "c0de-")
}

func (n *Node) discoverCodex() {
	if n.sessionScope != nil {
		return
	}
	r := n.codices
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.config.Discovery != nil && !*r.config.Discovery {
		r.mu.Unlock()
		return
	}
	scan, checked, open := r.scan, r.checked, r.open
	trackUsage := r.usageHomes != nil && checked != nil
	r.mu.Unlock()
	claudeIDs := map[string]bool{}
	for _, path := range n.globProjects("*", "*.jsonl") {
		claudeIDs[strings.TrimSuffix(filepath.Base(path), ".jsonl")] = true
	}
	r.mu.Lock()
	r.claudeIDs = claudeIDs
	r.mu.Unlock()
	var found []codexProcess
	complete := true
	if trackUsage {
		found, complete = checked()
	} else {
		found = scan()
	}
	found = slices.DeleteFunc(found, func(p codexProcess) bool { // a blocked home's are not looked at
		return n.codexHomeBlocked(codex.CanonicalHome(firstNonEmpty(p.home, n.codexHome()), n.home))
	})
	changed := false
	liveRollouts := map[string]string{}
	for pid, paths := range open(found) {
		for _, p := range found {
			if p.pid != pid {
				continue
			}
			holder := codexHolderCLI
			if p.endpoint != "" {
				holder = codexHolderAppServer
			}
			home := codex.CanonicalHome(firstNonEmpty(p.home, n.codexHome()), n.home)
			for _, path := range paths {
				if !pathWithin(path, home) { // Windows paths do not tell case apart (codex_desktop.go)
					continue
				}
				if thread := codexRolloutIndex.ThreadID(home, path); thread != "" {
					id := n.registerCodex(home, thread, path)
					liveRollouts[id] = holder
				}
			}
		}
	}
	r.mu.Lock()
	r.liveRollouts = liveRollouts
	r.mu.Unlock()
	byPane := map[string]string{}
	var usageHomes []string
	for _, p := range found {
		home := codex.CanonicalHome(firstNonEmpty(p.home, n.codexHome()), n.home)
		if home == "" {
			continue
		}
		usageHomes = append(usageHomes, home)
		if p.pane != "" {
			byPane[n.herdrPaneIn(p.pane, p.herdrSession)] = home
		}
		endpoint := codex.ProcessEndpoint(home, p.endpoint)

		changed = r.discovered(home, endpoint, func(s proto.CodexServer) bool { return s.Home == home && s.Endpoint == endpoint }) || changed
	}
	r.mu.Lock()
	r.byPane = byPane
	maps.DeleteFunc(r.byPane, func(_, home string) bool { return r.blocks(home) }) // blocked while discovery looked
	if complete {
		r.discoveredUsageHomes = slices.DeleteFunc(usageHomes, r.blocks)
	}
	r.mu.Unlock()
	cfg := n.codexInventory()
	// Existing official control sockets are discoverable without starting a daemon.
	for _, home := range cfg.Homes {
		socket := filepath.Join(home, "app-server-control", "app-server-control.sock")
		// 0.163's socket is an alias to one in a shared private directory (codexSocketPath).
		if p, err := appserver.SocketPath(socket); err != nil {
			continue
		} else if st, err := os.Lstat(p); err == nil && st.Mode()&os.ModeSocket != 0 {
			endpoint := "unix://" + socket
			changed = r.discovered(home, endpoint, func(s proto.CodexServer) bool { return s.Endpoint == endpoint }) || changed
		}
	}
	if changed {
		n.rememberCodex()
	}
}

// discovered adds home, and its app-server at endpoint unless one is listed already (same), to the inventory; false
// when nothing was added. Discovery looks without the lock: patterns that came meanwhile (setBlockedCodexHomes) win.
func (r *codexRegistry) discovered(home, endpoint string, same func(proto.CodexServer) bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return codex.RecordDiscovery(&r.config, home, endpoint, same)
}

func (n *Node) runCodex(ctx context.Context) {
	n.configureCodex(proto.CodexConfig{})
	go n.publishCodex(ctx)
	n.rememberCodex()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	scanAt := time.Time{}
	for {
		// Also scan right after the Claude scan took a newer process snapshot, so both share one walk of /proc.
		if time.Since(scanAt) >= 30*time.Second || procSnapshotAfter(scanAt) {
			n.discoverCodex()
			scanAt = time.Now()
		}
		cfg := n.codexInventory()
		for _, home := range cfg.Homes {
			n.registerRollouts(home)
		}
		for _, s := range cfg.Servers {
			n.ensureCodexRemote(ctx, s)
		}
		select {
		case <-ctx.Done():
			n.codices.mu.Lock()
			remotes := slices.Collect(maps.Values(n.codices.remotes))
			n.codices.mu.Unlock()
			for _, c := range remotes {
				c.close()
			}
			return
		case <-tick.C:
		}
	}
}

// registerRollouts registers the rollouts rollouts(home) lists, with home resolved once for all of them.
func (n *Node) registerRollouts(home string) {
	if n.codexHomeBlocked(home) { // blocked since the caller listed its homes: its sessions are not read
		return
	}
	list := codexRolloutIndex.List(home)
	if len(list) == 0 {
		return
	}
	canonical := codex.CanonicalHome(home, n.home)
	for _, f := range list {
		n.registerCanonicalCodex(canonical, f.ID, f.Path)
	}
}

// What holds a rollout open, as the read-only reason names it.
const (
	codexHolderAppServer = "app-server"
	codexHolderCLI       = "Codex"
)

// listPass is one session-list rebuild's snapshot (sessionList, codexSessions): what every harness looks up once per
// pass instead of once per row. The list is rebuilt every second, and with a few hundred rollouts each thread resolved
// its directory's symlinks (a stat per part of the path, a readlink per link), stat'ed its rollout up to three times,
// looked for the Codex App's socket and rebuilt the assistant's project name with a regexp: about 19 stat calls per
// rollout per pass. Every Claude row's decoration (ultracodeRow) also resolved the data directory and rebuilt that
// name. It lives for one pass of one caller, so nothing in it is shared or needs invalidating. A nil pass looks
// everything up each time.
type listPass struct {
	real    map[string]string    // directory → realPath
	stats   map[string]codexStat // rollout path → os.Stat
	desktop map[string]bool      // Codex home → codexDesktopAvailable
	own     string               // assistantProject, once ownSet
	ownSet  bool
	// runtimes is the runtime session each Codex thread is listed as (thread → session, runtimecodex.go): the list
	// has that session's row, so the thread's own is left out and its subagents hang off the session.
	runtimes map[string]codexClaim
	// paginated is codexPaginatedThreads by Codex home, once per pass (#5970).
	paginated map[string]map[string]codex.AppThread
	// apps is loadCodexAppState by Codex home: every App row asked for it twice, and each ask globbed the home for the
	// App's state database first, 1,100 globs a second with 550 rows.
	apps     map[string]*desktop.Sidebar
	rollouts codex.RolloutLookup
	// offlineForkable caches fork support for offline rows that already came from OfflineCache / RuntimeOfflineCache
	// so DecorateKeptRow does not stat transcript files on disk every tick.
	offlineForkable map[string]bool
}

// runtimeOf is the runtime session that names Codex thread as its conversation; the zero claim when none does.
func (p *listPass) runtimeOf(thread string) codexClaim {
	if p == nil || thread == "" {
		return codexClaim{}
	}
	return p.runtimes[thread]
}

type codexStat struct {
	info os.FileInfo
	err  error
}

func newListPass() *listPass {
	return &listPass{real: map[string]string{}, stats: map[string]codexStat{}, desktop: map[string]bool{},
		paginated: map[string]map[string]codex.AppThread{}, apps: map[string]*desktop.Sidebar{}}
}

func (p *listPass) realPath(dir string) string {
	if p == nil {
		return realPath(dir)
	}
	real, ok := p.real[dir]
	if !ok {
		real = realPath(dir)
		p.real[dir] = real
	}
	return real
}

func (p *listPass) stat(path string) (os.FileInfo, error) {
	if p == nil {
		return os.Stat(path)
	}
	st, ok := p.stats[path]
	if !ok {
		st.info, st.err = os.Stat(path)
		p.stats[path] = st
	}
	return st.info, st.err
}

func (p *listPass) desktopAvailable(home string) bool {
	if p == nil {
		return codexDesktopAvailable(home)
	}
	up, ok := p.desktop[home]
	if !ok {
		up = codexDesktopAvailable(home)
		p.desktop[home] = up
	}
	return up
}

// appState is loadCodexAppState with each home's state looked up once per pass.
func (p *listPass) appState(home string) *desktop.Sidebar {
	if p == nil {
		return loadCodexAppState(home)
	}
	app, ok := p.apps[home]
	if !ok {
		app = loadCodexAppState(home)
		p.apps[home] = app
	}
	return app
}

// paginatedThreadOf is codexPaginatedThreadOf with each home's paginated threads looked up once per pass.
func (p *listPass) paginatedThreadOf(src codexSource) (codex.AppThread, bool) {
	if p == nil {
		return codexPaginatedThreadOf(src)
	}
	home := codexRolloutIndex.Physical(src.home, &p.rollouts)
	threads, ok := p.paginated[home]
	if !ok {
		threads = codexPaginatedThreads(home)
		p.paginated[home] = threads
	}
	t, ok := threads[src.thread]
	return t, ok
}

func (p *listPass) assistantProject(n *Node) string {
	if p == nil {
		return n.assistantProject()
	}
	if !p.ownSet {
		p.own, p.ownSet = n.assistantProject(), true
	}
	return p.own
}

// codexSessionsIn lists the Codex threads as offline rows, looking up through pass (nil: each time).
func (n *Node) codexSessionsIn(seen map[string]bool, pass *listPass) []proto.Session {
	if n.codices == nil {
		return nil
	}
	cfg := n.codexInventory()
	for _, home := range cfg.Homes {
		n.registerRollouts(home)
		n.registerCodexAppThreads(home, pass) // the App's chats whose rollout is old or gone (codex_appdb.go)
	}
	n.codices.mu.Lock()
	sources, liveRollouts := maps.Clone(n.codices.threads), maps.Clone(n.codices.liveRollouts)
	n.codices.mu.Unlock()
	var out []proto.Session
	projects := map[string]string{}
	// Threads a runtime's session names (runtimecodex.go). own: those listed as their own row all the same, because
	// another program has them now. adopted: subagent rows whose parent or root thread a session names, by their
	// place in out: they hang off that session unless the thread's own row is listed.
	own := map[string]bool{}
	type adoption struct {
		row          int
		parent, root string
	}
	var adopted []adoption
	for id, src := range sources {
		src, visible := n.listedCodexSource(id, src, pass)
		if !visible || seen[id] || n.isAssistantSessionIn(id, pass) || n.ownedAssistantSource(src.thread) {
			continue
		}
		// A runtime's session is this thread: the conversation is listed once, as that session. While the session
		// runs, always; once it does not, unless another program has the thread (elsewhere, below).
		claim := pass.runtimeOf(src.thread)
		if claim.live {
			continue
		}
		elsewhere := false
		desktopViewOnly := false
		if n.programRun(id, src, pass) {
			continue
		}
		origin := codexThreadOrigin(src)
		if origin.Guardian { // an approval review of a tool call, not an Agent (#5486), its rollout gone too (#8191)
			continue
		}
		if n.agentFiltered("codex", src.path) && !n.keptSessions()[id] { // another platform's runs (agentfilters.go)
			continue
		}
		s := proto.Session{SessionID: id, Agent: "codex", SourceKind: "codex_history", SourceThreadID: src.thread, Status: proto.StatusOffline,
			Capabilities: &proto.SessionCapabilities{Read: true}, ReadOnlyReason: "仅查看：未发现可共享的 app-server 入口，请在电脑上打开会话"}
		var m quickMeta
		var firstPrompt string
		readPath := src.path
		if readPath != "" {
			if st, err := pass.stat(readPath); err == nil {
				m = n.meta(readPath, st)
				if m.codex {
					firstPrompt = m.first
				}
				if !n.sessionScopeAllows(m.cwd) {
					continue
				}
				if identity.IsAssistantDir(m.cwd) {
					continue
				}
				s.Cwd, s.Model, s.LastText, s.UpdatedAt, s.Rev = m.cwd, m.model, snippet(m.lastText), lastUsed(m, st), st.Size()
				s.AsksRead = m.codex && m.lastText != "" // no question is read off the words: an older hub's sign that none is put
				s.AgentSurface = m.surface
				s.Effort = m.effort
				s.PermissionMode = codex.PermissionMode(m.mode, m.sandbox) // the App's Full access too
				s.Capabilities.Sandbox = m.sandbox
				m.turnErr.set(&s)
				s.Title = threadTitle(src.home, src.thread)
				untitled(&s, m)
				setContext(&s, m)
			}
		} else if t, ok := codexAppThreadOf(src); ok {
			// A Codex App chat whose rollout is gone: its row in the App's database (codex_appdb.go).
			if !n.sessionScopeAllows(t.Cwd) || identity.IsAssistantDir(t.Cwd) {
				continue
			}
			s.Cwd, s.Title, s.UpdatedAt, s.Rev = t.Cwd, t.Title, t.Updated(), t.UpdatedAtMs
			s.TitleSource = t.TitleSource
			firstPrompt = t.OpeningPrompt
		}
		s.AgentName = filepath.Base(src.home)
		holder := liveRollouts[id]
		var heldAt time.Time
		if holder != "" {
			if st, err := pass.stat(src.path); err == nil {
				heldAt = st.ModTime()
				if m.activity.After(heldAt) {
					heldAt = m.activity
				}
			}
		}
		codex.ApplyRolloutActivity(&s, holder, time.Now(), heldAt, m.turnActivityAt, m.turnOpen, m.turnClosed, codexFreshWorking)
		n.setBackground(&s, m)
		if c, t, err := n.codexOwner(id); err == nil {
			t.Overview.Apply(&s)
			elsewhere = true
			s.SourceKind, s.SourceInstanceID, s.Status, s.Attached = "codex_app_server", c.spec.ID, t.status, t.joined
			s.AgentName = cmp.Or(c.spec.Name, s.AgentName)
			if t.Failure != "" { // turn/completed said it failed before the rollout recorded it
				reported(t.Failure, t.FailureKind, m.turnErr).set(&s)
			}
			if t.releasedDesktop {
				s.AgentName, s.AgentSurface = "Codex App", transcript.SurfaceDesktop
				n.placeCodexDesktopIn(&s, src, src.thread, false, pass)
			}
			var rolloutParent string
			if t.parent == "" {
				rolloutParent = codexOrigins.Read(src.path).Parent
			}
			external.ApplySession(&s, external.SessionDetails{
				Title: t.title, Cwd: t.cwd, Model: t.model, Thread: t.nativeTurn(), Joined: t.joined, HasHistory: src.path != "",
			}, rolloutParent, firstPrompt)
			if cOwner, tOwner, driven := n.codexEffortThread(id); driven {
				s.Model = n.codexModelNow(id, cOwner, tOwner, s.Model)
				s.Capabilities.Model = proto.Bool(true)
			}
			n.codexEffortRow(id, &s.Efforts, &s.Effort, m) // codex_effort.go
			n.codexSpeedRow(&s)
			n.codexRewindRow(id, &s)
		} else if err != errCodexNoOwner {
			s.ReadOnlyReason = err.Error()
		} else if codexDesktopChatIn(src, pass) {
			// Retain App identity and grouping when an update removes its bus, including database-only chats.
			s.AgentName, s.AgentSurface = "Codex App", transcript.SurfaceDesktop
			s.Capabilities.Send = pass.desktopAvailable(src.home)
			elsewhere, desktopViewOnly = s.Capabilities.Send, !s.Capabilities.Send
			s.ReadOnlyReason = i18n.T(i18n.Default, codexDesktopUnavailableKey)
			n.placeCodexDesktopIn(&s, src, src.thread, false, pass)
			if s.Capabilities.Send {
				s.ReadOnlyReason = ""
				n.codexDesktopEffortRow(&s, src, m) // codex_desktop_effort.go
			}
		} else if o := codexThreadOrigin(src); o.Desktop { // a subagent whose rollout is gone too: its database row (#8191)
			if o.Parent != "" {
				s.AgentName, s.ParentThreadID, s.AgentSurface = "Codex App", o.Parent, transcript.SurfaceDesktop
				s.ReadOnlyReason = "仅查看：这个子 Agent 由父 Agent 驱动"
				n.placeCodexDesktopIn(&s, src, o.Parent, true, pass)
			}
		} else if o.CLI {
			s.AgentName, s.AgentSurface = "Codex CLI", transcript.SurfaceCLI
		}
		if claim.session != "" {
			if !elsewhere {
				continue // nothing else has the thread: the runtime's session, though not running, is the conversation
			}
			own[src.thread] = true
		}
		n.decorateCodexSessionIn(&s, src, cfg.LegacyHome, projects, pass)
		if s.IsSubagent && pass != nil && len(pass.runtimes) > 0 {
			if root := codexThreadOrigin(src).Root; pass.runtimeOf(s.ParentThreadID).session != "" || pass.runtimeOf(root).session != "" {
				adopted = append(adopted, adoption{len(out), s.ParentThreadID, root})
			}
		}
		if !desktopViewOnly && s.SourceKind == "codex_history" && !s.Capabilities.Send && !s.IsSubagent && s.Status == proto.StatusOffline && n.codexResumableIn(context.Background(), id, pass) {
			s.Capabilities.Terminal = true
			s.Capabilities.StopCause = n.stopCause(id)
			s.Capabilities.DelegatedResume = s.Capabilities.StopCause.AllowsDelegatedResume()
			_, resume := n.terminalExitLaunch(id)
			s.Capabilities.ResumeBy = proto.ResumeActors(s.Capabilities.StopCause, s.Capabilities.DelegatedResume, resume && !s.Archived)
			if resume && !s.Archived {
				s.Capabilities.Send = true
				s.ReadOnlyReason = ""
			} else {
				s.ReadOnlyReason = stoppedReason
			}
		}
		if s.SourceKind == "codex_history" && !s.Capabilities.Send && !s.IsSubagent && !n.codexBlocked(id) {
			if desktopViewOnly || (s.SpaceKind == "codex_app" && codexDesktopContinuationChat(src, pass) &&
				!pass.desktopAvailable(src.home)) {
				s.Capabilities.Takeover = n.releasedCodexDesktopRow(src, &s, pass)
			} else {
				s.Capabilities.Takeover = n.codexTakeoverRow(id, src, m, liveRollouts[id] != "" || s.Status == proto.StatusWorking)
			}
		}
		if n.codexBlocked(id) {
			markCodexConflict(&s)
		}
		if s.IsSubagent || origin.Subagent {
			// A fork can inherit the parent's first prompt and working directory.
			if name := origin.SubagentName(); name != "" {
				s.Title, s.TitleSource = name, proto.TitleSourceUnknown
			} else if s.Title == filepath.Base(s.Cwd) || s.Title == m.title {
				s.Title, s.TitleSource = "", proto.TitleSourceUnknown
			}
		} else if s.Title == "" {
			if s.Cwd != "" {
				s.Title = filepath.Base(s.Cwd)
			} else {
				s.Title = "Codex"
			}
		}
		seen[id] = true
		out = append(out, s)
	}
	// A subagent of a thread a runtime's session is (codex_thread): that session is its parent and its root, in place
	// of the thread's own row, which is not listed.
	for _, a := range adopted {
		if c := pass.runtimeOf(a.parent); c.session != "" && !own[a.parent] {
			out[a.row].ParentSessionID = c.session
		}
		if c := pass.runtimeOf(a.root); c.session != "" && !own[a.root] {
			out[a.row].RootSessionID = c.session
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
	codex.ResolveHierarchy(out)
	slotCodexDesktop(out)
	return out
}
