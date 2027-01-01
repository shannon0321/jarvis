package node

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	runtimeadapter "github.com/shannon0321/jarvis/server/internal/node/harness/runtime"
	"github.com/shannon0321/jarvis/server/internal/node/runnergen"
	"github.com/shannon0321/jarvis/server/internal/node/taskinput"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// runtimeRegistry is the node's registry of connected runtimes.
type runtimeRegistry struct {
	mu     sync.Mutex
	serial int
	conns  map[int]*runtimeConn
	// owner: session id -> the runtime listing it (the newest connection wins when two list the same id).
	owner  map[string]*runtimeConn
	idsGen uint64 // bumped whenever owner membership or ownership changes
	// watching: sessions the hub watches -> the last seq pushed for each, so a runtime that reconnects is asked to
	// watch them again from where the phone is.
	watching    map[string]int
	lastHistory map[string]string // the history each watched cursor belongs to
	// watchParents: the hub connection each watch belongs to, including a runtime-only watch before its transcript exists.
	watchParents map[string]context.Context
	// known: session id -> the runtime that listed it or said it has it, kept after it leaves the list. A runtime
	// lists only its recent sessions (DSH: the latest 80 of thousands), but an older one is still its own: calls
	// about it go to that runtime, never to the terminal host as a Claude session to resume (that sent a DSH
	// session's message to herdr, on a machine without herdr).
	known map[string]knownSession
	// unclaimed: ids no connected runtime had when asked, until when not to ask again, and what the runtime whose own
	// id it is answered then (runtimeFor).
	unclaimed map[string]unclaimedID
	// unlisted: runtime id -> the Claude transcripts it names as sessions of its own that it does not list, kept a
	// while after it left (runtimeunlisted.go).
	unlisted map[string]unlistedOf
	// away: runtime id -> the rows of its last list whose conversation is a Claude transcript here, listed as not
	// running for a while after it left (runtimeaway.go).
	away map[string]awayOf
	// logf reports what an operator should fix (a launcher two runtimes offer); nil: nowhere. warned: said once each.
	logf   func(format string, args ...any)
	warned map[string]bool
	// hostOff says a runtime is an engine host the serving node does not enable (Node.engineHostOff, set by attach):
	// its launchers are neither listed nor started. nil: every runtime may offer launchers.
	hostOff func(runtime string) bool
	// started: sessions the hub started through a runtime (session.start), by session id: the runtime that started
	// it and when. Another runtime that comes to run one (pi's companion starts sessions in pi-web) is told the hub
	// drove it (runtime.driven), so its cards go to the phone first as the starter's would.
	started     map[string]startedSession
	compactions map[string]*runtimeCompaction
	moving      func(string) bool
	committed   func(string) int64
}

// startedSession is who started a session for the hub, and when (runtimeRegistry.started).
type startedSession struct {
	runtime string
	at      time.Time
}

// drivenFor is how long after its start a session counts as driven from the hub (the runtime SDK's PHONE_DRIVEN_FOR).
const drivenFor = 6 * time.Hour

// maxStarted bounds runtimeRegistry.started; the oldest go first.
const maxStarted = 256

// noteStarted records that h started session id for the hub. Callers hold b.mu.
func (b *runtimeRegistry) noteStarted(h *runtimeConn, id string, now time.Time) {
	if b.started == nil {
		b.started = map[string]startedSession{}
	}
	b.started[id] = startedSession{runtime: h.hello.Runtime, at: now}
	for len(b.started) > maxStarted {
		oldest, at := "", now
		for k, v := range b.started {
			if !v.at.After(at) {
				oldest, at = k, v.at
			}
		}
		delete(b.started, oldest)
	}
}

// knownSession is the runtime a session belongs to, by the runtime's id (a reconnect is the same runtime).
type knownSession struct {
	runtime, label string
	at             time.Time
}

// unclaimedID is an id no connected runtime had (runtimeRegistry.unclaimed): until when it is not asked about again,
// and the not-found of the runtime whose own id it is, when that one said so (nil otherwise).
type unclaimedID struct {
	until time.Time
	gone  error
}

// maxKnown bounds the remembered sessions; the oldest go first.
const maxKnown = 8192

func newRuntimeRegistry() *runtimeRegistry {
	return &runtimeRegistry{conns: map[int]*runtimeConn{}, owner: map[string]*runtimeConn{}, watching: map[string]int{},
		lastHistory: map[string]string{}, watchParents: map[string]context.Context{}, known: map[string]knownSession{}, unclaimed: map[string]unclaimedID{}, warned: map[string]bool{}}
}

// warnOnce logs a message once per key. Callers hold b.mu.
func (b *runtimeRegistry) warnOnce(key, format string, args ...any) {
	if b.logf == nil || b.warned[key] {
		return
	}
	b.warned[key] = true
	b.logf(format, args...)
}

// withShell lets an assistant-capable runtime replace a discovered fallback.
// An agent-only catalog must not hide a native headless launcher. Agent starts
// and model discovery still select their own runtime through startRuntime.
func (b *runtimeRegistry) withShell(runtime, shell []proto.Launcher) []proto.Launcher {
	names := map[string]int{}
	for i, l := range shell {
		names[l.Name] = i
	}
	out := slices.Clone(shell)
	for _, l := range runtime {
		if i, exists := names[l.Name]; exists {
			if shell[i].RuntimeFallback {
				if l.Assistant {
					out[i] = l
				}
				continue
			}
			b.mu.Lock()
			b.warnOnce("shell launcher "+l.Name, "runtime %s: launcher %q has the name of a launcher in the login shell, which a start in a terminal host "+
				"runs instead; a start whose host is %s runs its own", l.Source, l.Name, l.Source)
			b.mu.Unlock()
			continue
		}
		out = append(out, l)
	}
	return out
}

// shellLauncherNames excludes discovered fallback commands from explicit shell overrides.
func shellLauncherNames() map[string]bool {
	launcherCache.Lock()
	defer launcherCache.Unlock()
	names := make(map[string]bool, len(launcherCache.list))
	for _, l := range launcherCache.list {
		if !l.RuntimeFallback {
			names[l.Name] = true
		}
	}
	return names
}

// hello records h's runtime.hello unless another process holds the same runtime id. A ready connection with that id
// and another instance is a second process configured alike: refused with runtime_conflict (one of them needs another
// id). One with the same instance is this process's earlier connection — it reconnected before the node saw the old
// socket close — returned as stale for the caller to close. A runtime that sends no instance (an older SDK) is let in
// as before: the newest connection answers for the id.
//
// The ids in daemons.json (reserved) are the daemons' (daemons.go): a runtime on the socket may not take one, and a
// daemon whose id a runtime on the socket already has stays out until that one leaves (it is dialed again). A daemon's
// link says hello with the config's id and an instance of its own, so its next connection is its own again.
func (b *runtimeRegistry) hello(h *runtimeConn, hello runtimeHello, reserved func(string) bool) (stale []*runtimeConn, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	h.mu.Lock()
	daemon := h.daemon
	h.mu.Unlock()
	switch {
	case daemon != "" && hello.Runtime != daemon:
		return nil, &rpc.Error{Code: "runtime_conflict", Message: fmt.Sprintf("daemon %s said hello as %q", daemon, hello.Runtime)}
	case daemon == "" && reserved != nil && reserved(hello.Runtime):
		return nil, &rpc.Error{Code: "runtime_conflict",
			Message: fmt.Sprintf("runtime id %q is reserved by a daemon in daemons.json; give this runtime another id", hello.Runtime)}
	}
	for _, o := range b.conns {
		if o == h {
			continue
		}
		o.mu.Lock()
		same := o.ready && o.hello.Runtime == hello.Runtime
		instance := o.hello.Instance
		onSocket := o.daemon == ""
		o.mu.Unlock()
		if !same {
			continue
		}
		if daemon != "" && onSocket {
			return nil, &rpc.Error{Code: "runtime_conflict",
				Message: fmt.Sprintf("runtime id %q is in use by a runtime on this machine's socket", hello.Runtime)}
		}
		if instance == "" || hello.Instance == "" || instance != hello.Instance && o.isRunner() && h.isRunner() {
			continue // generations of a runner kind run side by side while the older ones drain (runnergen)
		}
		if instance != hello.Instance {
			return nil, &rpc.Error{Code: "runtime_conflict",
				Message: fmt.Sprintf("another process is connected to this node as runtime %q", hello.Runtime)}
		}
		stale = append(stale, o)
	}
	hello.Caps.SendModelSettings = new(taskinput.SendModelSettings(hello.Caps.SendModelSettings, hello.Runtime == agyRuntimeID))
	h.mu.Lock()
	h.hello, h.ready = hello, true
	h.assistantPIDs = nil
	h.mu.Unlock()
	return stale, nil
}

// startedHere: a row of a session the runtime has, not one it lists only while it is starting it or after that start
// failed (#8130). Only the former is remembered as the runtime's (remember): a Claude session whose takeover failed is
// this machine's own again once its row leaves the list, so its next message takes it over again and its pages are
// its transcript's, rather than everything going on to a runtime that has no such session.
func startedHere(s proto.Session) bool {
	return !s.Starting && s.StartError == ""
}

// remember records that id belongs to h's runtime. Callers hold b.mu and h.mu.
func (b *runtimeRegistry) remember(h *runtimeConn, id string, now time.Time) {
	label := h.hello.Name
	if label == "" {
		label = h.hello.Runtime
	}
	b.known[id] = knownSession{runtime: h.hello.Runtime, label: label, at: now}
	delete(b.unclaimed, id)
	if len(b.known) > maxKnown {
		oldest := make([]string, 0, len(b.known))
		for k := range b.known {
			oldest = append(oldest, k)
		}
		sort.Slice(oldest, func(i, j int) bool { return b.known[oldest[i]].at.Before(b.known[oldest[j]].at) })
		for _, k := range oldest[:len(oldest)-maxKnown*3/4] {
			delete(b.known, k)
			if compact := b.compactions[k]; compact != nil && !compact.Running() {
				delete(b.compactions, k)
			}
		}
	}
}

// byRuntime follows the generation coordinator for runners, which can reconnect
// in any order. Keep the elected runner visible during a role change so a
// new start gets a temporary refusal instead of a missing launcher.
// Other runtimes use their newest connection. Callers hold b.mu.
func (b *runtimeRegistry) byRuntime(rt string) *runtimeConn {
	var newest *runtimeConn
	var runners []runnergen.Conn
	for _, h := range b.conns {
		h.mu.Lock()
		if h.ready && h.hello.Runtime == rt {
			if h.runner != nil {
				runners = append(runners, h.generationLocked())
			} else if newest == nil || h.serial > newest.serial {
				newest = h
			}
		}
		h.mu.Unlock()
	}
	if current, ok := runnergen.Current(runners); ok {
		if current.Drain != runnergen.Serving {
			for _, runner := range runners {
				if runner.Drain == runnergen.Serving {
					return b.conns[runner.Serial]
				}
			}
		}
		return b.conns[current.Serial]
	}
	return newest
}

// belongs is the runtime a session belongs to: the connection listing it, else the connected runtime that listed it
// before; known: it belongs to a runtime (connected or not), with that runtime's name. A subagent of a runtime's
// session ("<parent>@<child>", splitRuntimeChild) belongs to the parent's runtime, which answers for it.
//
// A session its runtime no longer lists and names as one of its Claude transcripts instead (unlisted_transcripts: an
// agent archived in Paseo, runtimeunlisted.go) is no longer the runtime's to answer for, whatever it listed before:
// it is a Claude session not running, read from its transcript, which a message has the machine's engine take over
// (continueInRuntime). Sent to the runtime, every call about it was refused until the node restarted and forgot it.
func (b *runtimeRegistry) belongs(id string) (h *runtimeConn, label string, known bool) {
	if b == nil || id == "" {
		return nil, "", false
	}
	if parent, _, ok := splitRuntimeChild(id); ok {
		id = parent
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if o := b.owner[id]; o != nil {
		return o, "", true
	}
	k, ok := b.known[id]
	if !ok || b.namesUnlisted(k.runtime, id) {
		return nil, "", false
	}
	return b.byRuntime(k.runtime), k.label, true
}

// owns: the session's calls and pushes are h's (it lists the session, or listed or claimed it before).
func (b *runtimeRegistry) owns(h *runtimeConn, id string) bool {
	got, _, _ := b.belongs(id)
	return got != nil && got == h
}

// claim records that h has the session (it answered for it).
func (b *runtimeRegistry) claim(h *runtimeConn, id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	h.mu.Lock()
	b.remember(h, id, time.Now())
	h.mu.Unlock()
}

// askable are the connections to ask about a session nobody claimed yet, newest first; none while the id was asked
// about lately.
func (b *runtimeRegistry) askable(id string) []*runtimeConn {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if u, ok := b.unclaimed[id]; ok && time.Now().Before(u.until) {
		return nil
	}
	var out []*runtimeConn
	for _, h := range b.conns {
		h.mu.Lock()
		if h.ready {
			out = append(out, h)
		}
		h.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].serial > out[j].serial })
	return out
}

// unclaim: no runtime had the session; it is not asked about again for a minute. gone: the not-found of the runtime
// whose own id it is, given meanwhile for it (goneOf); nil when none said so.
func (b *runtimeRegistry) unclaim(id string, gone error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for k, u := range b.unclaimed {
		if time.Now().After(u.until) {
			delete(b.unclaimed, k)
		}
	}
	b.unclaimed[id] = unclaimedID{until: time.Now().Add(time.Minute), gone: gone}
}

// goneOf is the not-found the runtime whose own id it is gave for session id when it was asked lately (unclaim); nil
// when none did, or longer ago than a minute.
func (b *runtimeRegistry) goneOf(id string) error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if u, ok := b.unclaimed[id]; ok && u.gone != nil && time.Now().Before(u.until) {
		return u.gone
	}
	return nil
}

// ready are the connections that said hello.
func (b *runtimeRegistry) ready() []*runtimeConn {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []*runtimeConn
	for _, h := range b.conns {
		h.mu.Lock()
		if h.ready {
			out = append(out, h)
		}
		h.mu.Unlock()
	}
	return out
}

// resetWatches forgets what the hub watched (another hub connection, or none, from now on). Runtimes are not asked to
// stop: an unwatch could reach one after the next hub has watched the session again, and what they push meanwhile is
// harmless (the hub drops items nobody subscribed to).
func (b *runtimeRegistry) resetWatches() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.watching = map[string]int{}
	b.lastHistory = map[string]string{}
	b.watchParents = map[string]context.Context{}
	for _, h := range b.conns {
		h.mu.Lock()
		h.watches = map[string]runtimeWatchState{}
		h.mu.Unlock()
	}
}

// assistantIn is the connected runtime that runs assistant conversations (caps.assistant in its hello) whose process
// is one of pids, nil when none is.
func (b *runtimeRegistry) assistantIn(pids []int) *runtimeConn {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, h := range b.conns {
		h.mu.Lock()
		ok := h.ready && h.hello.Caps.Assistant && h.pid > 0 && slices.Contains(pids, h.pid)
		h.mu.Unlock()
		if ok {
			return h
		}
	}
	return nil
}

func (b *runtimeRegistry) clearAssistantPIDs() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, h := range b.conns {
		h.mu.Lock()
		h.assistantPIDs = nil
		h.mu.Unlock()
	}
}

func (b *runtimeRegistry) setAssistantPIDs(h *runtimeConn, reports map[string]int, isAssistant func(string) bool) {
	h.mu.Lock()
	pid := h.pid
	ready := h.ready && h.hello.Caps.Assistant
	h.mu.Unlock()
	if !ready || pid <= 0 {
		return
	}
	verified := make(map[string]int)
	counts := make(map[int]int)
	// A process reported for two sessions is shared, even when one of those
	// sessions is an ordinary Agent. Never grant it assistant authority.
	for _, worker := range reports {
		counts[worker]++
	}
	for id, worker := range reports {
		if counts[worker] == 1 && runtimeSessionID(id) && strictDescendant(worker, pid, parentPID) && isAssistant(id) {
			verified[id] = worker
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conns[h.serial] != h {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ready && h.hello.Caps.Assistant && h.pid == pid {
		h.assistantPIDs = verified
	}
}

type runtimeAssistantWorker struct {
	host            *runtimeConn
	runtimePID, pid int
	session         string
}

func (b *runtimeRegistry) assistantWorkers() []runtimeAssistantWorker {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var workers []runtimeAssistantWorker
	for _, h := range b.conns {
		if h.peer != nil {
			select {
			case <-h.peer.Done():
				continue
			default:
			}
		}
		h.mu.Lock()
		if h.ready && h.hello.Caps.Assistant && h.pid > 0 {
			for id, worker := range h.assistantPIDs {
				workers = append(workers, runtimeAssistantWorker{host: h, runtimePID: h.pid, pid: worker, session: id})
			}
		}
		h.mu.Unlock()
	}
	return workers
}

func (b *runtimeRegistry) add(peer *rpc.Peer) *runtimeConn {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.serial++
	h := &runtimeConn{serial: b.serial, connectedAt: uint32(time.Now().Unix()), peer: peer, watches: map[string]runtimeWatchState{}}
	b.conns[h.serial] = h
	return h
}

func (b *runtimeRegistry) remove(h *runtimeConn) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.conns, h.serial)
	h.mu.Lock()
	id := h.hello.Runtime
	h.assistantPIDs = nil
	h.mu.Unlock()
	if id != "" { // Only an admitted runtime can own rows or launchers.
		b.leftUnlisted(id)
		b.leftRows(h, id)
		b.recomputeOwners()
	}
	return id
}

// recomputeOwners picks, for every listed session, the connection that answers for it. Two runtimes can list the
// same session: pi's web server lists sessions it can open from disk (status offline) while a pi in a terminal has
// one of them running. The one at work on it wins — a send must not reach a second writer of a file pi does not lock,
// nor an answer the runtime that did not ask — then one that has it open, and among equals the newest connection (a
// runtime that reconnected). Two runners of older builds connect in any order when the host starts: there it is the one
// of the newer build, for a conversation moves only that way and the other one's is a copy. Callers hold b.mu.
func (b *runtimeRegistry) recomputeOwners() {
	type claim struct {
		h         *runtimeConn
		has       int // 2: at work on it, 1: open, 0: offline
		committed bool
		draining  bool // a runner that drains answers for a session only while it has more of it than the current one (runnergen)
	}
	newer := func(c, o *runtimeConn) bool {
		if c.runner != nil && o.runner != nil {
			return c.runner.At.After(o.runner.At)
		}
		return c.serial > o.serial
	}
	wins := func(c, o claim) bool {
		switch {
		case c.committed != o.committed:
			return c.committed
		case c.has != o.has:
			return c.has > o.has
		case c.draining != o.draining:
			return !c.draining
		default:
			return newer(c.h, o.h)
		}
	}
	best := map[string]claim{}
	for _, h := range b.conns {
		h.mu.Lock()
		for i := range h.sessions { // by index: a range value copies every (large) session it passes
			s, c := &h.sessions[i], claim{h: h, draining: h.drain == runnergen.Draining}
			switch {
			case runtimeSessionAtWork(s):
				c.has = 2
			case s.Status != proto.StatusOffline:
				c.has = 1
			}
			if b.committed != nil && h.runner != nil {
				c.committed = b.committed(s.SessionID) == h.runner.At.UnixNano()
			}
			o, seen := best[s.SessionID]
			if !seen || wins(c, o) {
				best[s.SessionID] = c
			}
		}
		h.mu.Unlock()
	}
	prev := b.owner
	changed := len(prev) != len(best)
	b.owner = make(map[string]*runtimeConn, len(best))
	for id, c := range best {
		b.owner[id] = c.h
		if !changed && prev[id] != c.h {
			changed = true
		}
	}
	if changed {
		b.idsGen++
	}
}

// Runtime work keeps ownership while a timer is scheduled or a compaction is running between turns.
func runtimeSessionAtWork(s *proto.Session) bool {
	return s.AtWork() || s.Status == proto.StatusBlocked ||
		s.Facets != nil && len(s.Facets.Timers) != 0 ||
		s.Compaction != nil && s.Compaction.State == proto.CompactionRunning
}

// runtimeWatchAttempt is one registered session.watch RPC. The token changes for every explicit or automatic attempt;
// since is the sequence to resume from, and row the session as it was listed then (empty: not listed). A failure changes
// the connection's watch only while that still belongs to this attempt.
type runtimeWatchAttempt struct {
	since int
	token uint64
	row   proto.Session
}

// runtimeWatchState is a connection's latest watch of a session: under way or established, unless the runtime refused it.
type runtimeWatchState struct {
	token   uint64
	refused *proto.Session // the row it was refused for
}

// beginWatchLocked installs a fresh attempt, which suppresses duplicate automatic calls from here on, including while
// the RPC is pending. Callers hold b.mu and h.mu.
func (b *runtimeRegistry) beginWatchLocked(h *runtimeConn, id string, row proto.Session, since int) runtimeWatchAttempt {
	h.nextWatchToken++
	if h.watches == nil {
		h.watches = map[string]runtimeWatchState{}
	}
	h.watches[id] = runtimeWatchState{token: h.nextWatchToken}
	return runtimeWatchAttempt{since: since, token: h.nextWatchToken, row: row}
}

// compactionsFinished reports indexes of incoming rows on h whose compaction just transitioned from running to finished while the
// session stayed alive (not offline). Used to arm post-compaction recovery for runtime supervisor sessions.
func (b *runtimeRegistry) compactionsFinished(h *runtimeConn, list []proto.Session) []int {
	h.mu.Lock()
	defer h.mu.Unlock()
	var running map[string]bool
	for i := range h.sessions {
		if c := h.sessions[i].Compaction; c != nil && c.State == proto.CompactionRunning {
			if running == nil {
				running = map[string]bool{}
			}
			running[h.sessions[i].SessionID] = true
		}
	}
	if len(running) == 0 {
		return nil
	}
	var done []int
	for i := range list {
		id := list[i].SessionID
		if running[id] && (list[i].Compaction == nil || list[i].Compaction.State != proto.CompactionRunning) && list[i].Status != proto.StatusOffline {
			done = append(done, i)
		}
	}
	return done
}

// publishSessions replaces the rows and their transcript references in one registry transaction.
func (b *runtimeRegistry) publishSessions(h *runtimeConn, list []proto.Session, refs rowExtras) (map[string]runtimeWatchAttempt, []string, []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	h.mu.Lock()
	if h.drain == runnergen.Draining && b.moving != nil {
		// Keep the predecessor's row visible until the handover changes routing. Index
		// the published IDs once even when every row in the old list is in flight.
		published := make(map[string]bool, len(list))
		for i := range list {
			published[list[i].SessionID] = true
		}
		list = slices.Clip(list)
		for i := range h.sessions {
			row := &h.sessions[i]
			if !published[row.SessionID] && b.moving(row.SessionID) {
				list = append(list, *row)
				published[row.SessionID] = true
			}
		}
	}
	h.setSessionsLocked(list)
	moved := h.setTranscriptsLocked(refs.transcripts)
	h.codexThreads = refs.threads
	h.listed = true
	rt := h.hello.Runtime
	h.mu.Unlock()
	b.forgetAway(rt) // its rows while it was away (runtimeaway.go): this list says what it has
	b.recomputeOwners()
	rewatch := map[string]runtimeWatchAttempt{}
	var driven []string
	now := time.Now()
	h.mu.Lock()
	for _, s := range list {
		if b.owner[s.SessionID] != h {
			continue // another runtime has it running (recomputeOwners)
		}
		if startedHere(s) {
			b.remember(h, s.SessionID, now)
		}
		if compact := b.compactions[s.SessionID]; compact != nil && compact.runtime == h {
			compact.Observe(s)
		}
		if st, ok := b.started[s.SessionID]; ok && st.runtime != h.hello.Runtime && now.Sub(st.at) < drivenFor &&
			s.Status != proto.StatusOffline && !h.drivenTold[s.SessionID] {
			if h.drivenTold == nil {
				h.drivenTold = map[string]bool{}
			}
			h.drivenTold[s.SessionID] = true
			driven = append(driven, s.SessionID)
		}
		if since, ok := b.watching[s.SessionID]; ok {
			last, asked := h.watches[s.SessionID]
			if !asked || last.refused != nil && !runtimeadapter.SameRow(*last.refused, s) {
				rewatch[s.SessionID] = b.beginWatchLocked(h, s.SessionID, s, since)
			}
		}
	}
	h.mu.Unlock()
	return rewatch, driven, moved
}

func (b *runtimeRegistry) ownerOf(id string) *runtimeConn {
	if b == nil || id == "" {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.owner[id]
}

type runtimeRowMeta struct {
	connSerial int
	rowVersion uint64
	transcript string
	agy        agy.Ref
}

// walkOwnersLocked visits the winning rows in connection order with both registry and
// connection locked. The visitor only reads local state. Callers hold b.mu.
func (b *runtimeRegistry) walkOwnersLocked(visit func(*runtimeConn, *proto.Session)) {
	conns := make([]*runtimeConn, 0, len(b.conns))
	for _, h := range b.conns {
		conns = append(conns, h)
	}
	sort.Slice(conns, func(i, j int) bool { return conns[i].serial < conns[j].serial })
	for _, h := range conns {
		h.mu.Lock()
		for i := range h.sessions {
			s := &h.sessions[i]
			if b.owner[s.SessionID] == h {
				visit(h, s)
			}
		}
		h.mu.Unlock()
	}
}

type runtimeInventory struct {
	owners  map[string]*runtimeConn // recomputeOwners replaces the map as a whole
	away    map[string]bool
	meta    []runtimeRowMeta
	threads runtimeThreads
	idsGen  uint64
}

func (inv *runtimeInventory) listed(id string) bool {
	return inv.owners[id] != nil || inv.away[id]
}

// appendSessionsMeta writes straight into the caller's buffer. Metadata indexes
// start after the caller's prefix and stop at the last row that needs any.
func (b *runtimeRegistry) appendSessionsMeta(dst []proto.Session) ([]proto.Session, runtimeInventory) {
	var inv runtimeInventory
	if b == nil {
		return dst, inv
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	base := len(dst)
	appendRow := func(row *proto.Session, m runtimeRowMeta) {
		idx := len(dst) - base
		dst = append(dst, *row)
		if row.Status != proto.StatusOffline && m.transcript == "" && m.agy == (agy.Ref{}) {
			return
		}
		if inv.meta == nil {
			inv.meta = make([]runtimeRowMeta, 0, len(b.owner))
		}
		inv.meta = append(inv.meta, make([]runtimeRowMeta, idx+1-len(inv.meta))...)
		inv.meta[idx] = m
	}
	b.walkOwnersLocked(func(h *runtimeConn, s *proto.Session) {
		id := s.SessionID
		row := *s
		h.stampDriverLocked(&row)
		if compact := b.compactions[id]; compact != nil {
			row.Compaction = compact.State()
		}
		inv.threads.claim(h.codexThreads[id], s)
		appendRow(&row, runtimeRowMeta{
			connSerial: h.serial, rowVersion: h.rowVers[id],
			transcript: h.transcripts[id], agy: h.agys[id],
		})
	})
	inv.owners = b.owner
	inv.away = b.walkAwayLocked(func(s *proto.Session, transcript string) {
		appendRow(s, runtimeRowMeta{transcript: transcript})
	})
	inv.idsGen = b.idsGen
	return dst, inv
}

// launcherOwners offers only the current generation of each runner. Among runtimes
// offering the same launcher, the first connection wins so the form and session.start agree. The others'
// launcher of that name is not offered (logged once). A disabled engine runtime (b.hostOff) is left out before it can
// claim a name, so it never hides an enabled runtime's launcher of the same name. Callers hold b.mu.
func (b *runtimeRegistry) launcherOwners() map[string]*runtimeConn {
	conns := make([]*runtimeConn, 0, len(b.conns))
	for _, h := range b.conns {
		conns = append(conns, h)
	}
	sort.Slice(conns, func(i, j int) bool { return conns[i].serial < conns[j].serial })
	owners := map[string]*runtimeConn{}
	ownerIDs := map[string]string{}
	for _, h := range conns {
		h.mu.Lock()
		rt, runner := h.hello.Runtime, h.runner != nil
		ok := h.ready && h.hello.Caps.Start
		h.mu.Unlock()
		if !ok || b.hostOff != nil && b.hostOff(rt) || runner && b.byRuntime(rt) != h {
			continue
		}
		for _, l := range h.launcherList() {
			name := l.Name
			if owners[name] != nil {
				b.warnOnce(fmt.Sprintf("launcher %d %s", h.serial, name), "runtime %s #%d: launcher %q is offered by runtime %s already; not offered twice",
					rt, h.serial, name, ownerIDs[name])
				continue
			}
			owners[name], ownerIDs[name] = h, rt
		}
	}
	return owners
}

// launchers are the runtimes' entries for the new-session form.
func (b *runtimeRegistry) launchers() []proto.Launcher {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	owners := b.launcherOwners()
	b.mu.Unlock()
	launcherCache.Lock()
	discovered := slices.Clone(launcherCache.list)
	launcherCache.Unlock()
	var out []proto.Launcher
	for name, h := range owners {
		// Bundled drivers can be connected for history even when their CLI is absent.
		if builtinStructuredKind(h.builtin) &&
			!slices.ContainsFunc(discovered, func(l proto.Launcher) bool { return l.Name == name }) &&
			(name != h.builtin || structuredExecutable(name) == "") {
			continue
		}
		l, _ := h.launcherNamed(name)
		h.mu.Lock()
		out = append(out, h.formLauncherLocked(l))
		h.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// formLauncherLocked is h's launcher l as the new-session form lists it. Agent, as for a Codex launcher
// (proto.Launcher.Agent): what it starts is not Claude Code, so the apps do not offer it where only Claude Code or
// Codex can run (the Persona assistant). The permission modes it lists only then: Claude Code's are the apps' own
// five (#8261). Callers hold h.mu.
func (h *runtimeConn) formLauncherLocked(l runtimeLauncher) proto.Launcher {
	agent := l.Agent
	if agent == "" {
		agent = h.hello.Agent
	}
	if agent == "" {
		agent = h.hello.Runtime
	}
	modes := l.PermissionModes
	if agent == "claude" {
		agent, modes = "", 0
	}
	assistant := h.hello.Caps.Assistant && l.Name == h.hello.Launcher
	assistantFor := ""
	if assistant && l.AssistantFor != l.Name { // only the launcher that runs the assistant says what it runs it for
		assistantFor = l.AssistantFor
	}
	builtinCompanion := h.builtinAgy && h.daemon == "" && h.hello.Runtime == agyRuntimeID && agent == agyAgent
	return proto.Launcher{Name: l.Name, Model: l.Model, Source: h.hello.Runtime, Agent: agent, PromptOptional: l.PromptOptional,
		Assistant: assistant, AssistantFor: assistantFor, AutoAccept: l.AutoAccept, DisplayName: l.DisplayName, PermissionModes: modes,
		BuiltinCompanion: builtinCompanion, Harness: l.Harness}
}

// launcherRuntime is the runtime offering a launcher name, nil when none does.
func (b *runtimeRegistry) launcherRuntime(name string) *runtimeConn {
	if b == nil || name == "" {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.launcherOwners()[name]
}

func (b *runtimeRegistry) watch(h *runtimeConn, id string, since int, history string, parent context.Context) runtimeWatchAttempt {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cur, ok := b.watching[id]; !ok || since > cur || history != "" && history != b.lastHistory[id] {
		b.watching[id] = since
	}
	if history != "" {
		b.lastHistory[id] = history
	}
	if parent != nil {
		b.watchParents[id] = parent
	} else {
		delete(b.watchParents, id)
	}
	row, _ := h.row(id)
	h.mu.Lock()
	defer h.mu.Unlock()
	return b.beginWatchLocked(h, id, row, since)
}

// watchFailed ends a failed attempt. One that got no answer is released, so the next list asks again. A refusal with a
// code is the runtime's answer about the session as it was listed, and is kept with that row: the session is asked about
// again once its row differs, or by the next connection that has it.
//
// h.watches is connection-private: ending h's current attempt cannot touch another owner's state, whether this connection
// is temporarily not the owner or another connection has taken over. The registered serial fences a departed connection,
// while the token fences newer attempts and unwatch/reset generations. Success deliberately has no registry write: an
// attempt nothing ended is under way or established.
func (b *runtimeRegistry) watchFailed(h *runtimeConn, id string, attempt runtimeWatchAttempt, err error) {
	if b == nil || h == nil || attempt.token == 0 {
		return
	}
	if h.onWatchFailed != nil {
		defer h.onWatchFailed()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conns[h.serial] != h {
		return
	}
	if _, ok := b.watching[id]; !ok {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.watches[id].token != attempt.token {
		return
	}
	if rpcCode(err) == "" {
		delete(h.watches, id)
		return
	}
	h.watches[id] = runtimeWatchState{token: attempt.token, refused: &attempt.row}
}

func (b *runtimeRegistry) unwatch(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.watching, id)
	delete(b.lastHistory, id)
	delete(b.watchParents, id)
	for _, h := range b.conns {
		h.mu.Lock()
		delete(h.watches, id)
		h.mu.Unlock()
	}
}

// watchParent is the connection a transcriptMoved watch must inherit, including when the original watch was runtime-only.
// A parent already gone is forgotten rather than given a persistent replacement.
func (b *runtimeRegistry) watchParent(id string) context.Context {
	b.mu.Lock()
	defer b.mu.Unlock()
	parent := b.watchParents[id]
	if parent != nil && parent.Err() != nil {
		delete(b.watchParents, id)
		return nil
	}
	return parent
}

// lastPushed is the last seq pushed for a watched session (0: not watched, or nothing yet).
func (b *runtimeRegistry) lastPushed(id string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.watching[id]
}

// pushed tracks the current history's cursor, including replacements that shorten it.
func (b *runtimeRegistry) pushed(id string, seq int, history string, reset bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	cur, ok := b.watching[id]
	if !ok {
		return
	}
	if reset || history != "" && history != b.lastHistory[id] || seq > cur {
		b.watching[id] = seq
	}
	if history != "" {
		b.lastHistory[id] = history
	}
}

// rowOf is the row of the runtime that answers for session id (ownerOf), with that runtime.
func (b *runtimeRegistry) rowOf(id string) (proto.Session, *runtimeConn, bool) {
	h := b.ownerOf(id)
	if h == nil {
		return proto.Session{}, nil, false
	}
	s, ok := h.row(id)
	return s, h, ok
}

// runners are the ready connections of runners (noderunner).
func (b *runtimeRegistry) runners() []*runtimeConn {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []*runtimeConn
	for _, h := range b.conns {
		if h.isRunner() {
			out = append(out, h)
		}
	}
	return out
}

// heard: the runner with this instance has told this host its sessions (runnergen.Rejoin).
func (b *runtimeRegistry) heard(instance string) bool {
	return slices.ContainsFunc(b.runners(), func(h *runtimeConn) bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.listed && h.runner.Instance == instance
	})
}

// quiet are the sessions h lists that run no turn and hold no question: those a draining runner lets go, each with
// its record, whichever runner answers for it now (a session neither runs is listed by both, from their state).
func (b *runtimeRegistry) quiet(h *runtimeConn) []string {
	live, offline := b.quietByLiveness(h)
	return append(live, offline...)
}

func (b *runtimeRegistry) quietByLiveness(h *runtimeConn) (live, offline []string) {
	h.mu.Lock()
	for i := range h.sessions {
		s := &h.sessions[i]
		if !s.IsSubagent && !runtimeSessionAtWork(s) {
			if s.Status == proto.StatusOffline {
				offline = append(offline, s.SessionID)
			} else {
				live = append(live, s.SessionID)
			}
		}
	}
	h.mu.Unlock()
	slices.Sort(live)
	slices.Sort(offline)
	return live, offline
}

// movedOffline switches the batch's routing in one registry transaction. Preserve any rows the successor has
// already published, and carry over the old offline rows until the successor lists the rest.
func (b *runtimeRegistry) movedOffline(ids []string, from, to *runtimeConn) {
	moved := make(map[string]bool, len(ids))
	for _, id := range ids {
		moved[id] = true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	released := make([]proto.Session, 0, min(len(ids), from.listLen()))
	from.mu.Lock()
	kept := make([]proto.Session, 0, len(from.sessions))
	for i := range from.sessions {
		s := &from.sessions[i]
		if moved[s.SessionID] && !runtimeSessionAtWork(s) {
			released = append(released, *s)
		} else {
			kept = append(kept, *s)
		}
	}
	if len(released) != 0 {
		from.setSessionsLocked(kept)
	}
	from.mu.Unlock()
	to.mu.Lock()
	rows := slices.Clip(to.sessions)
	for i := range released {
		row := &released[i]
		if _, exists := to.rowIndex[row.SessionID]; !exists {
			harness.MarkOffline(row)
			rows = append(rows, *row)
		}
	}
	if len(rows) != len(to.sessions) {
		to.setSessionsLocked(rows)
	}
	to.mu.Unlock()
	b.recomputeOwners()
}

// allOffline reports whether h has published its session list and every listed session is offline (zero live
// processes or active turns).
func (b *runtimeRegistry) allOffline(h *runtimeConn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.listed {
		return false
	}
	for i := range h.sessions {
		if s := &h.sessions[i]; s.Status != proto.StatusOffline || runtimeSessionAtWork(s) {
			return false
		}
	}
	return true
}

// moved routes calls to the successor until it publishes its own inventory. One that has the session open already says
// itself how it stands.
func (b *runtimeRegistry) moved(id string, from, to *runtimeConn) {
	b.mu.Lock()
	defer b.mu.Unlock()
	from.mu.Lock()
	sessions, row, found := harness.TakeSession(from.sessions, id)
	if found {
		from.setSessionsLocked(sessions)
	}
	from.mu.Unlock()
	if found {
		harness.MarkOffline(&row)
		to.mu.Lock()
		keepExisting := false
		if idx, exists := to.rowIndex[id]; exists {
			existing := &to.sessions[idx]
			keepExisting = existing.Status != proto.StatusOffline ||
				(!existing.UpdatedAt.IsZero() && !row.UpdatedAt.After(existing.UpdatedAt))
		}
		if !keepExisting {
			to.setSessionsLocked(harness.UpsertSession(to.sessions, row))
		}
		to.mu.Unlock()
	}
	b.recomputeOwners()
}

// dropSession removes an absent session row from h's inventory (for example when a draining runner answers
// not_found during handover) so the host does not keep retrying handover on stale inventory.
func (b *runtimeRegistry) dropSession(id string, h *runtimeConn) {
	b.mu.Lock()
	defer b.mu.Unlock()
	h.mu.Lock()
	sessions, _, found := harness.TakeSession(h.sessions, id)
	if found {
		h.setSessionsLocked(sessions)
	}
	h.mu.Unlock()
	if found {
		b.recomputeOwners()
	}
}
