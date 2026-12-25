package node

import (
	"log"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/osproc"
)

// A resident node keeps its headless conversations when the hub's connection ends:
// a hub restart or a reconnect replaces the connection, and with it the Node serving it (attach.go), but the assistant
// processes go on — their turn, their background tasks and monitors — and the Node serving the next connection takes
// them over: what they say from then on reaches the new hub, the answer being generated included. Without a resident
// node (`node --stdio` serving the hub itself) the process ends with the connection, and so do they: Serve returns
// only once reapAssistants has stopped them and they have exited (stopAndWait), or they would go on without a node
// beside the processes the next node starts for the same conversations (#4259).

// liveAssistants tracks children even while a resident has no active Hub connection.
var liveAssistants assistantrt.LiveProcesses[*assistantProc]

// AssistantsBusy reports whether a resident restart would interrupt a turn, background task or compaction.
func AssistantsBusy() bool { return liveAssistants.Busy() }

func (p *assistantProc) BusyForRestart() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.alive() && (p.busy || p.compacting || p.inventory.HasTasks())
}

// keeperStopGrace is how long stopAndWait gives conversations to end on SIGTERM before it kills their process
// groups; keeperKillWait bounds the wait after that SIGKILL. Variables so tests can shorten them.
var (
	keeperStopGrace = 5 * time.Second
	keeperKillWait  = 2 * time.Second
)

// stopAll ends what is kept: the resident node itself is ending (stopAndWait).
func (k *assistantKeeper) stopAll() {
	kept := k.parked.TakeProcesses()
	procs := make([]*assistantProc, 0, len(kept))
	for _, p := range kept {
		procs = append(procs, p)
	}
	if left := stopAndWait(procs); left > 0 {
		log.Printf("node: %d kept conversations still running after SIGKILL", left)
	}
}

// stopAndWait waits for the CLI children so no child keeps a conversation's files or gate after the node exits.
func stopAndWait(procs []*assistantProc) int {
	children := make([]assistantrt.Child, len(procs))
	for i, p := range procs {
		children[i] = p.child()
	}
	return assistantrt.NewShutdown(osproc.StopGroup).Drain(children, keeperStopGrace, keeperKillWait)
}

// assistantKeeper holds the conversations between two connections of a resident node.
type assistantKeeper struct {
	parked *assistantrt.Keeper[*assistantProc, *Node, *assistantFallback]

	// The resident gate proxy stays bound to the kept processes across connections.
	mu sync.Mutex
	gp *gateProxy
}

func newAssistantKeeper() *assistantKeeper {
	return &assistantKeeper{parked: assistantrt.NewKeeper[*assistantProc, *Node, *assistantFallback]()}
}

func (p *assistantProc) KeepOnReconnect() bool {
	route := harness.BuiltinStartRoute(p.agent)
	return p.alive() && (route == harness.StartClaude || route == harness.StartCodex)
}

// carryRecovery is called while the disconnecting owner's mu is held.
func (k *assistantKeeper) carryRecovery(p *assistantProc, owner *Node) bool {
	return k.parked.CarryRecovery(p.id, p, owner)
}

// adopt lets the Node serving the new connection observe existing processes and publish failures carried by the keeper.
func (k *assistantKeeper) adopt(n *Node) []*assistantProc {
	parked := k.parked.Take()
	kept, recoveryOwners := parked.Processes, parked.RecoveryOwners
	fallbacks, unavailable := parked.Fallbacks, parked.Unavailable
	if len(unavailable) > 0 {
		n.mu.Lock()
		if n.unavailable == nil {
			n.unavailable = map[string]time.Time{}
		}
		for key, until := range unavailable {
			n.unavailable[key] = until
		}
		n.mu.Unlock()
	}
	if len(fallbacks) > 0 {
		n.mu.Lock()
		if n.fallbacks == nil {
			n.fallbacks = map[string]*assistantFallback{}
		}
		for id, f := range fallbacks {
			n.fallbacks[id] = f
		}
		n.mu.Unlock()
	}
	var out []*assistantProc
	var failures []adoptedFailure
	for id, p := range kept {
		if !p.alive() {
			continue
		}
		previous := recoveryOwners[id]
		if previous == n {
			previous = nil // tests and embedders do not normally readopt into the same Node
		}
		if previous != nil {
			previous.mu.Lock()
		}
		var r *assistantTurnRecovery
		var pending *assistantrt.RecoveryFailure
		if previous != nil {
			r = previous.recoveries[id]
			if r != nil {
				pending = r.schedule.Pending()
				p.mu.Lock()
				busy := p.busy
				p.mu.Unlock()
				if !r.schedule.Adopt(busy) {
					r = nil // a result completed between handover and adoption; there is nothing left to recover
				} else {
					r.proc = p // pending stays until finishAdoptedFailures publishes the result
				}
				delete(previous.recoveries, id)
			}
		}
		n.mu.Lock()
		p.owner.Store(n)
		p.mu.Lock()
		p.ownerTurn = false // a new connection may display the turn but cannot continue its input
		p.mu.Unlock()
		n.procs[id] = p
		if p.cx != nil {
			n.akeys[p.cx.key] = p
		}
		if r != nil {
			if n.recoveries == nil {
				n.recoveries = map[string]*assistantTurnRecovery{}
			}
			n.recoveries[id] = r
		}
		n.mu.Unlock()
		if previous != nil {
			previous.mu.Unlock()
		}
		out = append(out, p)
		if pending != nil && r != nil {
			failures = append(failures, adoptedFailure{p, r})
		}
	}
	n.mu.Lock()
	n.adoptedFailures = append(n.adoptedFailures, failures...)
	n.mu.Unlock()
	return out
}

// adoptedFailure is a failed turn awaiting final publication across a reconnect.
type adoptedFailure struct {
	p *assistantProc
	r *assistantTurnRecovery
}

// finishAdoptedFailures publishes interrupted recoveries without starting a new turn after reconnect.
func (n *Node) finishAdoptedFailures() {
	n.mu.Lock()
	failures := n.adoptedFailures
	n.adoptedFailures = nil
	n.mu.Unlock()
	for _, item := range failures {
		n.finishAssistantRecovery(item.p, item.r)
	}
}

// forget drops a kept process that exited between two connections.
func (k *assistantKeeper) forget(p *assistantProc) {
	k.parked.Forget(p.id, p)
}

// ownerOr is the Node a process reports to: the one serving the hub now if it was taken over, else n (which started
// it).
func (p *assistantProc) ownerOr(n *Node) *Node {
	if o := p.owner.Load(); o != nil {
		return o
	}
	return n
}

// resumeAssistants: the Node serving a new connection took kept conversations over. Their state goes to the hub
// (which lost nothing it had been told, but this Node's state starts from what the hub has), and the text being
// generated is sent again so an app that reconnects sees the answer go on where it was.
func (n *Node) resumeAssistants(adopted []*assistantProc) {
	for _, p := range adopted {
		p.mu.Lock()
		tasks := append([]string(nil), p.inventory.Tasks()...)
		text := p.partial.String()
		busy := p.busy
		p.mu.Unlock()
		n.rememberTasks(p.id, tasks)
		if busy && text != "" {
			n.emitDelta(p.id, text)
		}
	}
	if len(adopted) > 0 {
		n.logger.Printf("took over %d running conversations from the last hub connection", len(adopted))
		n.notifySessions()
	}
}

// handOverAssistants leaves this Node's conversations to the next connection (Serve's end, before the next one
// starts: attach.go waits for it) and stops what cannot be kept.
func (n *Node) handOverAssistants() {
	n.mu.Lock()
	n.recoveryClosed, n.ended = true, true
	recovering := make([]string, 0, len(n.recoveries))
	for id := range n.recoveries {
		recovering = append(recovering, id)
	}
	n.mu.Unlock()
	for _, id := range recovering {
		for {
			n.mu.Lock()
			r := n.recoveries[id]
			var done <-chan struct{}
			if r != nil {
				done = r.schedule.Receipt()
			}
			n.mu.Unlock()
			if r == nil || done == nil {
				break
			}
			<-done // the active send has delivered or the chain has published its final state; no old sender remains
		}
		// Also serialize with any ordinary in-flight send before the process changes owner.
		unlock := n.typing.lock(id)
		unlock()
	}
	n.mu.Lock()
	// Recovery stays in the old Node's closed map until adoption, so results can still arrive during the gap.
	stop := n.keeper.parked.Keep(n, n.procs, func(id string) bool { return n.recoveries[id] != nil }, n.fallbacks, n.unavailable)
	n.fallbacks, n.unavailable = nil, nil
	n.procs = map[string]*assistantProc{}
	n.akeys = map[string]*assistantProc{}
	n.mu.Unlock()
	for _, p := range stop {
		p.stop()
	}
}
