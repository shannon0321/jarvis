package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/askroute"
	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/assistant/waitreport"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/mcpwait"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/redact"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The interactions (AGENTS/protocol/protocol.md "Interactions"): the cards the user answers — a hook's permission, question
// or plan (a node's interaction.create, waited for until it is answered, expires or its node goes; a resumable one
// outlives its node for its hook to claim again), a TUI dialog read off the screen (a "screen" card the manager
// answers itself with keys), a Codex question or approval the node lists, the assistant's own questions and cards,
// and what the hub's own features ask (fleet.ask). They are kept here, recorded in the interactions table, told the
// hub (fleet.interaction / fleet.interaction_resolved), pushed (fleet_push.go), and answered through the hub's
// relayed route (fleet_routes.go).

type pending struct {
	ix           proto.Interaction
	done         chan proto.Resolution
	managerOwned bool
	// agentAsks: a node raised it for its agent's own call (nodeInteraction, a Codex dialog). The manager's own
	// confirmations do not set it: they take no yes but the owner's (proto.Resolution.UserAllowed).
	agentAsks bool
	// Turn release applies to a waiting native question. The fleet lock also
	// guards its transition to a detached card and the claim of its answer.
	release      chan struct{}
	releaseCheck *time.Timer
	releasing    bool
	// prepared is the authoritative process-local operation behind an assistant-owned approvalops.
	// Clarification releases only its original caller; the card and this operation stay pending.
	prepared *preparedApproval
	// resolved broadcasts a claimed answer to every overlapping resumable waiter.
	resolved       chan struct{}
	resolution     *proto.Resolution
	persisting     *questionPersistence
	persistenceErr error
	// local is set for interactions the manager resolves itself (screen dialogs, Codex cards): it acts on the answer,
	// and an error goes back to whoever answered (prompt_changed: nothing was pressed).
	local func(context.Context, proto.Resolution) error
	// orphaned is set while no hook waits on a resumable interaction (its node went away, or the manager restarted):
	// it ends the interaction unless the hook claims it again in time.
	orphaned *time.Timer
	// checkedAt / checking bound transcript reads for a plan answered outside Persona.
	checkedAt time.Time
	checking  bool
	// answeredBy is who resolved it (Resolution.AnsweredBy), so the hub can say the assistant answered, with why
	// (Resolution.Reason) and its answers then (a question's: never a secret).
	answeredBy, answeredReason string
	answeredWith               map[string]string
	// codex: a card a node listed for a Codex TUI; it lasts as long as the node lists it.
	codex bool
	// claimed: an answer was taken for this hook-waited card (resolve). It stays in the map until await or
	// finishInteraction ends it, but a second answer finds it no longer pending.
	claimed bool
	// graceEnded: its grace period ran out (orphanLocked) and it is being ended: a hook back now hands over.
	graceEnded bool
	// expired: it ended because its time ran out, unanswered (await); finished() reads it.
	expired bool
	// announced: a screen card that rang (announce), carried through a detach (screenGone.announced), so the card
	// read again once the node is back rings at the window's end only if its predecessor never did (#4979).
	announced bool
	// told: it is the user's: it went through tell, when the phone is pushed, or it is a screen card back from a
	// detach whose predecessor rang. Not while it is on its way there (recorded, then announced), while the assistant
	// decides on it, nor when it is only put back on the apps (show) by a way back that cannot tell whether it rang
	// before (a restart, a hook asking again for a card only the history has, a Codex card listed again): those count
	// once tell rings them. A hook claiming its card again in the same manager resumes this pending, and keeps it.
	// Persona Link's summary notifies by it (fleet_attention.go).
	told bool
	// route: on its way up to the user through its task's supervisors (ask_route.go); nil once it is the user's.
	route     *askRoute
	ownerTodo string // sole to-do of the Main supervision round that raised this card
}

// resumeGrace is how long a resumable interaction outlives its node: a little longer than hooks keep reconnecting
// (nodeclient.ResumeWait).
var resumeGrace = 3 * time.Minute

func (s *Service) ixMapLocked() map[string]*pending {
	if s.fleet.interactions == nil {
		s.fleet.interactions = map[string]*pending{}
	}
	return s.fleet.interactions
}

// hasHooks: Persona's hooks run in the session — it sent a hook event since the manager started, or Persona started
// it (with its hooks) — so they ask for most dialogs themselves and a screen card waits for them a little.
func (s *Service) hasHooks(machine string, sess proto.Session) bool {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	return s.fleet.hooked[[2]string{machine, sess.SessionID}] || sess.StartedByPersona
}

// elicitationReachable: an MCP form or link can reach the user, as the hub says (fleet.clients): an app that takes
// one is connected. Otherwise nothing could show it and it goes back to the terminal at once.
func (s *Service) elicitationReachable() bool {
	s.fleet.mu.Lock()
	c := s.fleet.clients
	s.fleet.mu.Unlock()
	return c.Elicitation
}

// ---- telling ----

// announce routes a managed card before publishing any owner action.
func (s *Service) announce(ix proto.Interaction) {
	if ix.IsConnection() {
		s.tellApps(ix)
		return
	}
	if s.inboxWorker(context.Background(), ix.MachineID, ix.SessionID) {
		s.heldAnnounced(ix.ID)
		s.show(ix)
		return
	}
	if s.directoryHiddenSession(ix.MachineID, ix.SessionID) {
		s.tellApps(ix) // Retain the card for explicit inspection without routing it into Assistant context.
		return
	}
	s.cardChanged(ix)
	if s.routeAsk(context.Background(), ix) {
		return
	}
	if askroute.OwnerAtOnce(ix) || s.questionRoute(context.Background(), ix) != "" {
		s.tellUser(s.tellApps(ix), true)
		return
	}
	s.tell(ix)
}

// tell is announce once nothing is in the way: the card on the apps, the push, the channels, or the main conversation
// for a quiet task.
func (s *Service) tell(ix proto.Interaction) {
	ix = s.tellApps(ix)
	if s.directoryHiddenSession(ix.MachineID, ix.SessionID) {
		return
	}
	if !ix.IsAssistantQuestion() && s.quietSession(ix.MachineID, ix.SessionID) && !s.isLeaderSession(ix.MachineID, ix.SessionID) {
		// A quiet task's question is no push, bot card or channel message: the main conversation is told (#1731).
		go s.InteractionRaised(context.Background(), InteractionRaised{Interaction: ix})
		return
	}
	s.tellUser(ix, true)
}

// tellApps makes card ix the user's on the apps (pending.told), named with its task; the card as told.
func (s *Service) tellApps(ix proto.Interaction) proto.Interaction {
	s.taskPlanApproval()
	ix = s.withTask(ix)
	s.markTold(ix)
	s.tellCard(ix)
	s.publishSessions(ix.MachineID)
	s.liveChanged() // whether it is told counts for Persona Link's summary, not for the list
	s.cardWaits(ix)
	return ix
}

// tellUser rings card ix, already on the apps, with a push when requested
// and the topic of the agent's todo unless the agent is muted, and the Feishu bot and the channels.
func (s *Service) tellUser(ix proto.Interaction, push bool) {
	if s.directoryHiddenSession(ix.MachineID, ix.SessionID) {
		return
	}
	s.recordConfirmationNotification(ix)
	if push && !s.muted(ix.MachineID, ix.SessionID) {
		s.notifyInteraction(ix, s.machineName(ix.MachineID), s.linkCovers(ix))
	}
	s.InteractionAnnounced(context.Background(), InteractionAnnounced{Interaction: ix})
}

// show puts a card on every app without a push: one they were told about already (a way back), or one that is not the
// user's yet (the assistant decides on it; a screen card whose dialog was not read, #4450). It never makes a card the
// user's (pending.told): only tell does.
func (s *Service) show(ix proto.Interaction) {
	s.taskPlanApproval()
	s.tellCard(s.withTask(ix))
	s.publishSessions(ix.MachineID)
	s.liveChanged() // the card, and whether the assistant decides on it, count for Persona Link's summary
	s.cardWaits(ix)
}

// tellCard gives the hub card ix (fleet.interaction), as tellApps and show do. A card can end while it is on its way:
// its node withdraws it at once (interaction.cancel: OpenCode's TUI in auto accept answers a permission the moment it
// is asked, and the plugin cancels the card it was raising), or it ends between a caller's check and this tell
// during publication. finished() then told the hub its end before the card itself reached it, and the hub would keep
// it pending for good ("needs you", and 410 when answered). So once the hub has the card, a card no longer held under
// its id is told ended again, after it. One that ends after the check is told ended by finished(), which then comes
// after the card too. A newer card held under the id (another CreatedAt) is left alone: its own tell settles it, and
// ending the id would take it off the hub. cardTell keeps a newer card's tell from coming between the check and the
// end told here; it is not fleet.mu, since a tell is a write on the hub's connection.
func (s *Service) tellCard(ix proto.Interaction) {
	if s.closedWorkerInteraction(ix) {
		return
	}
	s.fleet.cardTell.Lock()
	defer s.fleet.cardTell.Unlock()
	if err := s.hub.Tell(assistantwire.EventFleetInteraction, assistantwire.FleetInteraction{Interaction: ix}); err != nil {
		return // the hub did not get it: nothing of it to take back (its handshake gets the pending cards again)
	}
	s.fleet.mu.Lock()
	_, held := s.fleet.interactions[ix.ID]
	s.fleet.mu.Unlock()
	if !held {
		s.hub.Tell(assistantwire.EventFleetResolved, assistantwire.FleetResolved{ID: ix.ID})
	}
}

// markTold notes that pending card ix is the user's: tell is ringing it (pending.told). Only that card: a newer one
// under the same id (a screen card made again after blocked -> working -> blocked) was not told yet.
func (s *Service) markTold(ix proto.Interaction) {
	var todo string
	if s.isMain(context.Background(), ix.SessionID) {
		todo = s.turns.Todo(ix.SessionID)
	}
	s.fleet.mu.Lock()
	if p := s.fleet.interactions[ix.ID]; p != nil && p.ix.CreatedAt.Equal(ix.CreatedAt) {
		p.told = true
		p.ownerTodo = cmp.Or(todo, p.ownerTodo)
	}
	s.fleet.mu.Unlock()
	if todo != "" {
		s.todosPushSoon()
	}
}

// ---- waiting ----

// nodeInteraction is a node's interaction.create: allowed right away when "Always allow in this session" already covers it, else
// shown and waited for.
func (s *Service) nodeInteraction(ctx context.Context, ix proto.Interaction) (proto.Resolution, error) {
	if s.closedWorkerInteraction(ix) {
		return proto.Resolution{Dismiss: true}, nil
	}
	ix.SupervisorPending = false
	ix.AssistantQuestion = ""
	if reservedCard(ix) {
		return proto.Resolution{}, errReservedCard
	}
	// Defense behind the node hook: question-text-keyed answers could not be kept apart on a duplicate card.
	if ix.Kind == proto.IxQuestion && proto.HasDuplicateQuestionText(ix.Questions) {
		return proto.Resolution{}, i18n.Err("hub-hub.duplicate_question")
	}
	if ix.HookRoute == "" && ix.Kind == proto.IxPermission && slices.Contains(compat.MCPToolNames([]string{"a2a_create"}), compat.CanonicalMCPToolName(ix.ToolName)) {
		ref := agents.Ref{Machine: s.canonical(ix.MachineID), Session: ix.SessionID}
		allow := ix.SessionID != "" && s.agents.Discoverable(ctx, ref) && (agentOutbound{s}).AllowLaunch(ctx, ref) == nil
		return proto.Resolution{Allow: &allow}, nil
	}
	// Plan mode enforces a read-only task's launch constraint. Its supervisor report may run once,
	// but exiting plan mode is always denied.
	report := ix.HookRoute == "" && ix.Kind == proto.IxPermission && slices.Contains(compat.MCPToolNames([]string{"report_to_supervisor"}), ix.ToolName)
	if ix.Kind == proto.IxPlan && ix.ToolName == "ExitPlanMode" || report {
		if todo, ok := s.taskOf(ctx, ix.MachineID, ix.SessionID); ok {
			plans, err := s.conversationPlans(ctx, todo.Origin)
			if err != nil {
				return proto.Resolution{}, err
			}
			for _, plan := range plans {
				if plan.State != planStarted {
					continue
				}
				for _, task := range plan.Tasks {
					if task.TodoID == todo.ID && (task.legacyReadonly || todo.Supervision != nil && todo.Supervision.Control.Readonly) {
						if report {
							if todo.Supervision == nil || todo.Supervision.Supervisor == "" {
								continue
							}
							allow := true
							return proto.Resolution{Allow: &allow}, nil
						}
						approve := false
						return proto.Resolution{Approve: &approve, Feedback: prompts.RenderReadonlyTaskPlanExit()}, nil
					}
				}
			}
		}
	}
	inAssistant := s.ixInAssistant(ctx, ix)
	ix = s.projectNodeCard(ctx, ix, inAssistant)
	if inAssistant && ix.Kind == proto.IxQuestion && ix.HookRoute == "" {
		return s.nativeQuestion(ctx, ix)
	}
	if ix.Kind == proto.IxPlan {
		// Standalone sessions handle plan exits in their terminal. A managed
		// plan follows the same direct assignment as other Agent requests.
		if _, _, managed := s.questionSupervisor(ctx, ix); !managed {
			return proto.Resolution{}, nil
		}
	}
	if ix.Kind == proto.IxPermission {
		l := s.lang(ctx)
		ix.ToolTitle = personaToolTitle(l, ix.ToolName, ix.ToolInput)
		if name := personaToolTitle(l, ix.ToolName, nil); name != ix.ToolTitle {
			ix.ToolNameTitle = name // the tool alone, for what Always covers: no report's kind
		}
	}
	ix.Detachable = ix.Detachable && ix.Kind == proto.IxPermission && ix.SessionID != "" && inAssistant &&
		len(ix.ToolInput) > 0 && ix.ExecutionCwd != ""
	if ix.Detachable && ix.Resumable {
		// The original request is never its own continuation. In particular it
		// must not spend its unused grant or re-enter through a newly stored
		// Always rule. A late outcome carries ApprovalID and waitDetachedCard
		// turns it into a non-executing replay result.
		replay, err := s.detachedOriginalReplay(ctx, ix)
		if err != nil {
			return proto.Resolution{}, err
		}
		if replay {
			return s.waitDetachedCard(ctx, ix)
		}
	}
	if ix.Resumable && ix.Kind == proto.IxPermission && !ix.Detachable {
		if _, r, ended := s.outcome(ix.ID); ended {
			return r, nil
		}
	}
	r, allowed := s.mainAutoAllow(ctx, ix)
	if !allowed {
		r, allowed = s.bypassAutoAllow(ctx, ix)
	}
	if allowed {
		if ix.Resumable {
			if _, pending := s.pendingIx(ix.ID); pending {
				if err := s.resolveRemembered(ix.ID, r, false); err != nil {
					return proto.Resolution{}, err
				}
			}
		}
		return r, nil
	}
	if ix.Detachable {
		if r, ok, err := s.consumeDetachedGrant(ctx, ix); err != nil {
			return proto.Resolution{}, err
		} else if ok {
			return r, nil
		}
	}
	if ix.Resumable && ownerfence.OffersAlways(ix) {
		refused, err := s.pendingRefusesAlways(ctx, ix.ID)
		if err != nil {
			return proto.Resolution{}, err
		}
		if refused {
			projectAlways(&ix, proto.AlwaysNone)
		}
	}
	if r, ok := s.alwaysAllowed(ctx, ix); ok {
		// A reconnect can withdraw the grant between lookup and claim. Rejoin its wait in that case.
		if !ix.Resumable || !errors.Is(s.resolveRemembered(ix.ID, r, false), errGrantWithdrawn) {
			return r, nil
		}
	}
	if ix.Detachable {
		return s.waitDetachedCard(ctx, ix)
	}
	return s.waitCard(ctx, ix, nil, cardOfAgent)
}

// cardOrigin is who raised the card waitCard waits on.
type cardOrigin int

const (
	cardOfHub     cardOrigin = iota // a feature of the hub, an extension, a prepared approval
	cardOfManager                   // pending.managerOwned
	cardOfAgent                     // pending.agentAsks
)

// waitInteraction registers a hook interaction and blocks until it is resolved, cancelled or expires.
// A resumable one asked again with the same id (its hook reconnected after a manager or node restart) is the same
// interaction: the wait resumes on it, or returns the answer given meanwhile. One the history has as still pending
// (the manager restarted with it on the phone) is shown again without a second push.
func (s *Service) waitInteraction(ctx context.Context, ix proto.Interaction) (proto.Resolution, error) {
	return s.waitInteractionPrepared(ctx, ix, nil)
}

func (s *Service) waitInteractionPrepared(ctx context.Context, ix proto.Interaction, prepared *preparedApproval) (proto.Resolution, error) {
	return s.waitCard(ctx, ix, prepared, cardOfHub)
}

var errLiveOwnerGrant = errors.New("this operation requires live owner authorization; use report_to_supervisor to ask that Main handle it")

func (s *Service) waitCard(ctx context.Context, ix proto.Interaction, prepared *preparedApproval, origin cardOrigin) (proto.Resolution, error) {
	if origin != cardOfAgent && prepared == nil {
		if r, ok := s.bypassAutoAllow(ctx, ix); ok {
			return r, nil
		}
	}
	// A live owner grant cannot be delegated or inferred from a task decision.
	// Refuse at admission so no supervised caller waits on an unanswerable card.
	route := hookwire.Action(ix.HookRoute)
	live := route == hookwire.AskOwner || ix.Kind == proto.IxPermission && origin != cardOfAgent && route != hookwire.AskSupervisor
	if live && prepared == nil && !reservedCard(ix) && routable(ix) {
		if _, _, managed := s.questionSupervisor(ctx, ix); managed {
			return proto.Resolution{}, errLiveOwnerGrant
		}
	}
	ix = cleanTitle(ix)
	if ix.ExpiresAt.IsZero() {
		ix.ExpiresAt = time.Now().Add(s.notifyTimings().hookTimeout()).UTC()
	}
	freshLogical, err := s.logicalPublishInteraction(ctx, ix)
	if err != nil {
		return proto.Resolution{}, err
	}
	again := false
	if ix.Resumable && !freshLogical {
		restartPrepared := false
		s.fleet.mu.Lock()
		if p := s.fleet.interactions[ix.ID]; p != nil && p.local == nil {
			if ix.AssistantQuestion == proto.QuestionWaiting && p.ix.AskedWithoutWaiting() {
				kept := p.ix
				s.fleet.mu.Unlock()
				return s.releasedQuestion(kept), nil
			}
			if ix.AskedWithoutWaiting() && !p.ix.AskedWithoutWaiting() {
				p.ix = p.ix.WithoutWaiting()
			}
			if p.prepared != nil {
				// The reconnecting hook is now the caller whose lifetime governs the
				// initial wait. The disconnected context must not expire a card its
				// resumable request has already reclaimed.
				p.prepared.caller = ctx
			} else if prepared != nil && !p.claimed {
				// A card restored from Postgres after a manager restart has p.prepared == nil
				// until its still-running hook reconnects with the prepared coordinator (#12918).
				p.prepared = prepared
				if p.prepared.decisionDeadline.IsZero() {
					p.prepared.decisionDeadline = p.ix.ExpiresAt
				}
			}
			if p.graceEnded {
				// The grace period ended and the card is being ended outside the lock (the history, the apps): the
				// hook hands over, as one back just after would (#5043's kind of gap).
				s.fleet.mu.Unlock()
				return proto.Resolution{Dismiss: true}, nil
			}
			// A reconnect can withdraw a choice, never revive it or replace the card's holder.
			var restricted *proto.Interaction
			if !p.claimed && ix.RefusesAlways() && !p.ix.RefusesAlways() && p.ix.Kind == proto.IxPermission &&
				p.ix.MachineID == ix.MachineID && p.ix.SessionID == ix.SessionID {
				projectAlways(&p.ix, proto.AlwaysNone)
				restricted = new(p.ix)
			}
			p.agentAsks = p.agentAsks || origin == cardOfAgent // a card the history brought back: its hook says whose it is
			if p.orphaned != nil {
				p.orphaned.Stop() // fired but not decided yet: it finds p.orphaned nil and leaves the card to the hook
				p.orphaned = nil
			}
			if a := p.prepared; a != nil && !a.clarified && !a.terminal {
				// The initial timer may have fired while the card was orphaned and
				// deliberately done nothing. Reclaiming starts a fresh initial wait.
				if a.decisionTimer != nil {
					a.decisionTimer.Stop()
				}
				restartPrepared = true
			}
			s.fleet.mu.Unlock()
			if restricted != nil {
				s.record(*restricted)
				s.show(*restricted)
			}
			if restartPrepared {
				s.startPreparedTimer(p)
			}
			if ix.Kind == proto.IxElicitation && !s.elicitationReachable() {
				_ = s.resolve(ix.ID, proto.Resolution{Dismiss: true})
			}
			// Resumable node cards reconnect through reporter-less interaction.create requests; MCP elicitation cards
			// are not resumable, so this branch never has a wait reporter to restore.
			return s.awaitQuestion(ctx, p, ix)
		}
		s.fleet.mu.Unlock()
		status, r, ended := s.outcome(ix.ID)
		if ended {
			if status == "expired" && ix.AssistantQuestion == proto.QuestionWaiting {
				return s.expiredNativeQuestion(ctx, ix), nil
			}
			if ix.RefusesAlways() {
				r.Always = false
			}
			return r, nil
		}
		again = status == "pending"
	}
	if ix.Kind == proto.IxElicitation && !s.elicitationReachable() {
		return proto.Resolution{Dismiss: true}, nil
	}
	p := &pending{ix: ix, done: make(chan proto.Resolution, 1), prepared: prepared,
		managerOwned: origin == cardOfManager, agentAsks: origin == cardOfAgent || route == hookwire.AskSupervisor}
	var replaced *pending
	var dropped []*pending
	s.fleet.mu.Lock()
	// A newer equivalent proposal atomically supersedes an older waiting one.
	if prepared != nil && prepared.op.Replacement != "" {
		for _, old := range s.fleet.interactions {
			if old.prepared != nil && old.prepared.clarified && !old.claimed && !old.prepared.terminal &&
				old.prepared.op.Replacement == prepared.op.Replacement && old.ix.MachineID == ix.MachineID && old.ix.SessionID == ix.SessionID {
				replaced = old
				old.claimed = true
				old.prepared.terminal = true
				old.prepared.reportStatus = "replaced"
				old.prepared.outcome = approvalops.Outcome{Text: fmt.Sprintf("Newer approval %s replaced this proposal. Nothing changed; a decision on the fresh card is required.", ix.ID)}
				old.prepared.result = proto.Resolution{Dismiss: true, Reason: "replaced"}
				old.resolution = &old.prepared.result
				if old.prepared.decisionTimer != nil {
					old.prepared.decisionTimer.Stop()
				}
				break
			}
		}
	}
	// A screen interaction for the same session was a premature guess; the hook knows better.
	// Tell the app now: the wait below can last until the hook times out.
	m := s.ixMapLocked()
	for id, old := range m {
		if old.ix.Kind == proto.IxScreen && old.ix.MachineID == ix.MachineID && old.ix.SessionID == ix.SessionID {
			delete(m, id)
			dropped = append(dropped, old)
		}
	}
	m[ix.ID] = p
	s.fleet.mu.Unlock()
	if replaced != nil {
		s.finishPrepared(replaced, "cancelled")
	}
	for _, old := range dropped { // as a Codex card withdraws a screen card
		s.recordEnd(old.ix.ID, "cancelled", nil)
		s.finished(old)
	}
	var release <-chan struct{}
	if again {
		if ix.RefusesAlways() {
			s.record(ix)
		}
		release = s.trackNativeQuestion(p, ix)
		// A card the history has as pending and this manager does not hold was left by a manager that restarted: its
		// node may claim it before the hub's handshake restores the others (restoreInteractions), so it finds its route
		// here too (restoreRoute). Any other is only shown again, as before.
		if !s.routeAsk(ctx, ix) {
			s.show(ix)
		}
	} else {
		s.record(ix)
		s.announce(ix)
		release = s.trackNativeQuestion(p, ix)
	}
	if prepared != nil {
		s.startPreparedTimer(p)
		if prepared.connection {
			return proto.Resolution{}, nil
		}
	}
	resume := waitreport.PushInteraction(ctx, ix)
	defer resume()
	return s.awaitRelease(ctx, p, release)
}

// await blocks on a registered interaction. When ctx ends — the node's connection is gone — a resumable
// interaction stays pending for its hook to claim again.
func (s *Service) await(ctx context.Context, p *pending) (proto.Resolution, error) {
	return s.awaitRelease(ctx, p, nil)
}

func (s *Service) awaitRelease(ctx context.Context, p *pending, release <-chan struct{}) (r proto.Resolution, err error) {
	defer func() {
		select {
		case <-release:
			s.fleet.mu.Lock()
			ix := p.ix
			s.fleet.mu.Unlock()
			r, err = s.releasedQuestion(ix), nil
		default:
		}
	}()
	s.fleet.mu.Lock()
	if p.prepared != nil {
		s.fleet.mu.Unlock()
		return s.awaitPrepared(ctx, p, false)
	}
	if p.resolved == nil {
		p.resolved = make(chan struct{})
	}
	resolved := p.resolved
	id := p.ix.ID
	expiresAt := p.ix.ExpiresAt
	s.fleet.mu.Unlock()
	var timer *time.Timer
	var timeout <-chan time.Time
	if !expiresAt.IsZero() {
		timer = time.NewTimer(time.Until(expiresAt))
		timeout = timer.C
		defer timer.Stop()
	}
	status := "cancelled"
	select {
	case <-resolved:
		s.finishInteraction(id)
		return *p.resolution, nil
	case r := <-p.done:
		s.finishInteraction(id)
		return r, nil
	case <-release:
		return proto.Resolution{}, nil
	case <-timeout:
		status = "expired"
	case <-ctx.Done():
		if release != nil && !expiresAt.IsZero() && !time.Now().Before(expiresAt) {
			status = "expired"
		}
	}
	s.fleet.mu.Lock()
	// An answer in flight owns the outcome. Only the original waiter observes release.
	select {
	case <-release:
		s.fleet.mu.Unlock()
		return proto.Resolution{}, nil
	default:
	}
	if p.persisting != nil {
		attempt := p.persisting
		s.fleet.mu.Unlock()
		<-attempt.done
		if attempt.err != nil {
			return proto.Resolution{}, attempt.err
		}
		<-resolved
		s.finishInteraction(id)
		return *p.resolution, nil
	}
	if p.persistenceErr != nil {
		err := p.persistenceErr
		s.fleet.mu.Unlock()
		return proto.Resolution{}, err
	}
	if p.claimed {
		hasAnswer := p.resolution != nil
		s.fleet.mu.Unlock()
		if hasAnswer {
			<-resolved
			s.finishInteraction(id)
			return *p.resolution, nil
		}
		return proto.Resolution{Dismiss: true}, nil
	}
	if s.fleet.interactions[id] != p {
		s.fleet.mu.Unlock()
		return proto.Resolution{Dismiss: true}, nil
	}
	if status == "cancelled" && p.ix.Resumable && s.orphanLocked(p) {
		s.fleet.mu.Unlock()
		return proto.Resolution{Dismiss: true}, nil // disconnected hook; a new one can resume
	}
	p.claimed, p.graceEnded = true, true
	p.expired = status == "expired"
	ix := p.ix
	s.fleet.mu.Unlock()
	if status == "expired" && ix.AssistantQuestion == proto.QuestionWaiting {
		s.recordEnd(id, status, &proto.Resolution{Dismiss: true, Reason: proto.DismissedExpired})
		s.finishInteraction(id)
		return s.expiredNativeQuestion(ctx, ix), nil
	}
	s.recordEnd(id, status, nil)
	s.finishInteraction(id)
	return proto.Resolution{Dismiss: true}, nil
}

// orphanLocked starts p's grace period: it ends (cancelled) unless its hook claims it again first. Callers hold
// s.fleet.mu.
func (s *Service) orphanLocked(p *pending) bool {
	if p.orphaned != nil {
		return true
	}
	wait := min(resumeGrace, time.Until(p.ix.ExpiresAt))
	if wait <= 0 {
		return false
	}
	p.orphaned = time.AfterFunc(wait, func() {
		s.fleet.mu.Lock()
		// Claimed under the lock that decides it, as resolve claims an answer: an answer being written now is not
		// cancelled over, and one given while this end is written finds the card no longer pending.
		still := s.fleet.interactions[p.ix.ID] == p && p.orphaned != nil && !p.claimed
		ix := p.ix
		status := "cancelled"
		if still {
			p.claimed, p.graceEnded = true, true
			if ix.AssistantQuestion != "" && !time.Now().Before(ix.ExpiresAt) {
				p.expired, status = true, "expired"
			}
		}
		s.fleet.mu.Unlock()
		if still {
			s.recordEnd(ix.ID, status, nil)
			s.finishInteraction(ix.ID)
			if status == "expired" && ix.AssistantQuestion == proto.QuestionWaiting {
				s.expiredNativeQuestion(context.Background(), ix)
			}
		}
	})
	return true
}

// outcome reports how a resumable interaction no longer pending here ended: the answer given before its hook could
// read it (the manager or node restarted right then), or a dismiss when it was cancelled or expired. status is the
// history's ("pending": recorded, never ended).
func (s *Service) outcome(id string) (status string, r proto.Resolution, ended bool) {
	st := s.fleetStore()
	if st == nil {
		return "", proto.Resolution{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), historyTimeout)
	defer cancel()
	status, res, err := st.InteractionOutcome(ctx, id)
	switch {
	case err != nil || status == "" || status == "pending":
		return status, proto.Resolution{}, false
	case res != nil && (status == "resolved" || status == "cancelled" && res.Cancel || res.Reason == proto.DismissedInChat):
		return status, *res, true
	default:
		return status, proto.Resolution{Dismiss: true}, true
	}
}

// historyTimeout bounds each interaction history read or write. They run before the apps see a new card and before
// a hook hears its answer, so a slow or locked database must not hold either back for longer than this.
var historyTimeout = 5 * time.Second

// record / recordEnd keep the interaction history in the database (best effort, within historyTimeout).
func (s *Service) record(ix proto.Interaction) {
	st := s.fleetStore()
	if st == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), historyTimeout)
	defer cancel()
	if err := st.InsertInteraction(ctx, ix); err != nil {
		s.logf("record interaction: %v", err)
	}
}

func (s *Service) recordEnd(id, status string, r *proto.Resolution) {
	st := s.fleetStore()
	if st == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), historyTimeout)
	defer cancel()
	if err := st.FinishInteraction(ctx, id, status, r); err != nil {
		s.logf("record interaction outcome: %v", err)
	}
}

// errNotPending: the interaction was answered, withdrawn or expired already.
var errNotPending = errors.New("no longer pending")

// answeredJustNow is errNotPending for a card another answer claimed a moment ago. That answer reaches the history
// only after the claim (recordEnd), so whoever asks in between is told it from the claim (#1230).
type answeredJustNow struct {
	interaction proto.Interaction
	id          string
	status      string
	kept        proto.Resolution // as the history keeps it
	inFlight    *questionPersistence
}

func (e *answeredJustNow) Error() string {
	return fmt.Sprintf("interaction %s is %v", e.id, errNotPending)
}
func (e *answeredJustNow) Unwrap() error { return errNotPending }

// endStatus is how an answer ends its card in the history.
func endStatus(r proto.Resolution) string {
	switch {
	case r.Cancel || r.Action == proto.TerminateInteractiveTerminal:
		return "cancelled"
	case r.Dismiss:
		return "dismissed"
	}
	return "resolved"
}

var errInvalidElicitation = errors.New("elicitation requires action accept, decline or cancel")
var errInvalidEditedAnswer = errors.New("edited_text requires an editable permission card and a plain allow")

// editedAnswerAllowed rejects an edit before its card or channel owner action is consumed. The node still has to
// prove that the rewritten command has the same tool, gate, method, path and query; this checks only the answer envelope.
func editedAnswerAllowed(ix proto.Interaction, r proto.Resolution) bool {
	if r.EditedText == "" {
		return true
	}
	return ix.Kind == proto.IxPermission && ix.EditableText != "" && len(ix.Fields) == 0 &&
		strings.TrimSpace(r.EditedText) != "" && r.PlainAllowWithEditedText()
}

// validateCardAnswer runs under the claim lock. A stale client can still allow once,
// but a withdrawn grant supplies no user answer at all.
func validateCardAnswer(ix proto.Interaction, r proto.Resolution) error {
	if r.Remembered && !alwaysCard(ix) {
		return errGrantWithdrawn
	}
	if !editedAnswerAllowed(ix, r) {
		return errInvalidEditedAnswer
	}
	if r.Allow != nil && *r.Allow {
		for _, f := range ix.Fields {
			if !f.Optional && strings.TrimSpace(r.Values[f.Key]) == "" {
				return i18n.Err("hub-hub.fill_in", i18n.Args{"field": f.Label})
			}
		}
	}
	return nil
}

// resolve answers an interaction. A screen card acts right away and its error comes back (the dialog changed:
// nothing pressed, a new card follows).
func (s *Service) resolve(id string, r proto.Resolution) error {
	return s.resolveRemembered(id, r, true)
}

// Automatically replayed grants must not write themselves back after a concurrent revocation.
func (s *Service) resolveRemembered(id string, r proto.Resolution, remember bool) error {
	return s.resolveAnswer(context.Background(), id, r, remember, nil)
}

// resolveApproved is resolve for an app's answer the hub relayed, with the device it vouched may approve a hand-off
// card (nil: none). Only this way does a hand-off card take more than a no (secret_handoff.go).
func (s *Service) resolveApproved(ctx context.Context, id string, r proto.Resolution, approver *assistantwire.HandoffApprover) error {
	s.fleet.mu.Lock()
	prepared := s.fleet.interactions[id]
	ownerSession := ""
	if prepared != nil && prepared.prepared != nil && !r.Cancel {
		ownerSession = prepared.ix.SessionID
	}
	s.fleet.mu.Unlock()
	if ownerSession != "" {
		// The web route resolves prepared cards directly instead of through Action;
		// preserve the same owner-activity notification as every other answer path.
		s.ownerHeard(ownerSession)
	}
	return s.resolveAnswer(ctx, id, r, true, approver)
}

func (s *Service) resolveAnswer(ctx context.Context, id string, r proto.Resolution, remember bool,
	approver *assistantwire.HandoffApprover) error {
	return s.logicalInteractionAnswer(ctx, id, r, func() error { return s.resolveActiveAnswer(ctx, id, r, remember, approver) })
}

func (s *Service) resolveActiveAnswer(ctx context.Context, id string, r proto.Resolution, remember bool,
	approver *assistantwire.HandoffApprover) error {
	r.ModeActor = nil // provenance is never taken from an answer body
	cfg := s.settings(ctx)
	mainSession := cfg.Main
	s.fleet.mu.Lock()
	prepared := s.fleet.interactions[id]
	isPrepared := prepared != nil && prepared.prepared != nil
	connection := prepared != nil && prepared.ix.IsConnection()
	s.fleet.mu.Unlock()
	if connection {
		if !isPrepared || !prepared.prepared.connection || !approvalops.ValidDecision(ctx, prepared.ix, r, time.Now()) {
			return errConnectionDecision
		}
		remember = false
	}
	if isPrepared {
		return s.resolvePreparedAnswer(ctx, prepared, r, remember)
	}
	// A manager work card is answered in the manager, not by the stopped agent. Its local dismiss/defer choices remain
	// valid, but an answer that would send text must be refused before the card is claimed and its answer is retried.
	if ix, ok := s.pendingIx(id); ok && ix.ToolName == workCardTool && workResolutionSends(ix, r) {
		if sess, found := s.decoratedSession(ix.MachineID, ix.SessionID); found && !canSendWorkReply(sess) {
			if stoppedAgent(sess) {
				return &rpc.Error{Code: "agent_stopped", Message: "the agent has stopped and cannot receive this answer"}
			}
			return errGone(id)
		}
	}
	s.fleet.mu.Lock()
	p := s.fleet.interactions[id]
	if r.Action == proto.TerminateInteractiveTerminal && (p == nil || p.local == nil || p.ix.Kind != proto.IxScreen || p.ix.InteractiveTerminalID == "" || !devicewire.IsOwnerAnswer(ctx)) {
		s.fleet.mu.Unlock()
		return errNotPending
	}
	if p != nil && r.Reason == proto.DismissedInChat && p.ix.AskedWithoutWaiting() {
		s.fleet.mu.Unlock()
		return errNotPending
	}
	handoff := p != nil && p.ix.ToolName == proto.SecretHandoffTool
	if handoff && !proto.SecretHandoffDeclines(r) && (approver == nil || approver.DeviceID == "") {
		s.fleet.mu.Unlock()
		return errHandoffElsewhere // a channel, the assistant, a remembered answer, an older hub: a no only
	}
	if p != nil && r.Cancel && (!p.ix.CanCancel || p.ix.Kind != proto.IxQuestion || !r.IsQuestionCancel()) {
		s.fleet.mu.Unlock()
		return errInvalidQuestionCancel
	}
	if p != nil && p.ix.Kind == proto.IxElicitation && !r.Dismiss &&
		r.Action != "accept" && r.Action != "decline" && r.Action != "cancel" {
		s.fleet.mu.Unlock()
		return errInvalidElicitation
	}
	if p != nil {
		if err := validateCardAnswer(p.ix, r); err != nil {
			s.fleet.mu.Unlock()
			return err
		}
		if p.ix.Kind == proto.IxPlan {
			r.ModeActor = devicewire.ModeActorOf(ctx)
			if r.ModeActor == nil && r.AnsweredBy == proto.AnsweredByAssistant {
				r.ModeActor = devicewire.AssistantModeActor()
			}
		}
		r.Values = declaredValues(p.ix, r.Values)
		r = honest(p.ix, r)
	}
	if p != nil && p.persisting != nil {
		attempt := p.persisting
		first := &answeredJustNow{interaction: p.ix, id: id, status: endStatus(*p.resolution), kept: redacted(p.ix, *p.resolution)}
		s.fleet.mu.Unlock()
		<-attempt.done
		if attempt.err != nil {
			return attempt.err
		}
		return first
	}
	if first := s.fleet.localQuestionAnswers[id]; first != nil {
		s.fleet.mu.Unlock()
		if err := first.wait(ctx); err != nil {
			return err
		}
		return first
	}
	var first *answeredJustNow
	if p != nil && p.claimed {
		if p.resolution != nil {
			first = &answeredJustNow{interaction: p.ix, id: id, status: endStatus(*p.resolution), kept: redacted(p.ix, *p.resolution)}
		}
		p = nil // answered a moment ago: the first answer is the one the hook and the history get
	}
	if first != nil {
		s.fleet.mu.Unlock()
		return first
	}
	// Check the live holder at the same lock boundary as the claim. A stale
	// browser card, an owner quote or a concurrent reassign cannot skip a hop.
	if p != nil && p.route != nil && (!r.Dismiss || devicewire.IsOwnerAnswer(ctx)) {
		a, ok := ownerfence.ActionOf(ctx)
		authorized := ok && p.route.heldBy(cfg, a.Supervisor)
		if r.AnsweredBy != proto.AnsweredByAssistant || !authorized {
			main := p.route.to == mainSession
			s.fleet.mu.Unlock()
			return ownerfence.RoutedQuestionError(main)
		}
	}
	if p != nil && p.ix.Kind == proto.IxQuestion && r.AnsweredBy == proto.AnsweredByAssistant {
		var latest ownerfence.Input
		if a, ok := ownerfence.ActionOf(ctx); ok {
			latest = s.ownerInputs.Check(a)
		} else {
			current := s.ownerInputs.Latest(s.ownerInputRef(p.ix.MachineID, p.ix.SessionID))
			if current.At.After(p.ix.CreatedAt) {
				latest = current
			}
		}
		if latest.Seq != 0 {
			s.fleet.mu.Unlock()
			return ownerfence.Refusal(latest)
		}
	}
	var localAnswer *questionPersistence
	if p != nil && p.local != nil {
		delete(s.fleet.interactions, id) // claimed: a second answer to the same card is not pending any more
		if p.ix.Kind == proto.IxQuestion {
			if s.fleet.localQuestionAnswers == nil {
				s.fleet.localQuestionAnswers = make(map[string]*answeredJustNow)
			}
			localAnswer = &questionPersistence{done: make(chan struct{})}
			s.fleet.localQuestionAnswers[id] = &answeredJustNow{
				interaction: p.ix, id: id, status: endStatus(r), kept: redacted(p.ix, r), inFlight: localAnswer,
			}
			defer func() {
				s.fleet.mu.Lock()
				delete(s.fleet.localQuestionAnswers, id)
				close(localAnswer.done)
				s.fleet.mu.Unlock()
			}()
		}
		if p.ix.Kind == proto.IxScreen && !r.Dismiss {
			// Marked before the keys go: the node's next list may come while they are on the way (#4391).
			if s.fleet.screenAnswered == nil {
				s.fleet.screenAnswered = map[string]answeredScreen{}
			}
			s.fleet.screenAnswered[id] = answeredScreen{machine: p.ix.MachineID, session: p.ix.SessionID,
				until: time.Now().Add(screenAnsweredQuiet)}
		} else if p.ix.Kind == proto.IxScreen {
			// Handed back to the computer: no key goes, the dialog stays, and the next list must not ask it again.
			if s.fleet.screenHandedBack == nil {
				s.fleet.screenHandedBack = map[string]screenGone{}
			}
			s.fleet.screenHandedBack[id] = screenGone{machine: p.ix.MachineID, session: p.ix.SessionID, at: time.Now()}
		}
	} else if p != nil {
		p.claimed = true
		p.resolution = &r
		if durableQuestion(p.ix) {
			p.persisting = &questionPersistence{done: make(chan struct{})}
			p.persistenceErr = nil
		}
		if p.resolved == nil {
			p.resolved = make(chan struct{})
		}
	}
	if p != nil && handoff {
		s.claimHandoffLocked(id, r, approver) // claimed with this answer: an approval, and who gave it
	}
	if p != nil {
		if p.ix.Kind == proto.IxQuestion && endStatus(r) == "resolved" &&
			(devicewire.IsOwnerAnswer(ctx) || r.AnsweredBy == proto.AnsweredByAssistant) {
			s.recordQuestionInput(p.ix, r)
		}
		p.answeredBy, p.answeredReason = r.AnsweredBy, r.Reason // read by finished(), under this lock
		if r.AnsweredBy != "" {
			p.answeredWith = r.Answers
		}
	}
	s.fleet.mu.Unlock()
	if p == nil {
		return fmt.Errorf("interaction %s is %w", id, errNotPending)
	}
	status := endStatus(r)
	// Everyone told of the answer (the channels, the task feeds) gets its secret fields masked, as the history keeps them;
	// only the one waiting on the card (p.local, p.done) gets what was typed into them.
	told := redacted(p.ix, r)
	if p.local != nil {
		err := p.local(ctx, r)
		if localAnswer != nil {
			localAnswer.err = err
		}
		if err != nil {
			status = "failed"
			s.fleet.mu.Lock()
			back := s.fleet.interactions[id] == p
			s.fleet.mu.Unlock()
			if back { // a Codex card the node could not answer is open again (codexPending): it is not over
				go s.InteractionResolved(context.Background(), InteractionResolved{Interaction: p.ix, Resolution: told, Status: status})
				return err
			}
		} else {
			s.channelsEnded(p.ix, &told)
		}
		// What was typed into a terminal may be a password: the history keeps that something was, not what.
		kept := told
		if kept.Text != "" {
			kept.Text = redactedValue
		}
		s.recordEnd(id, status, &kept)
		s.finished(p)
		go s.InteractionResolved(context.Background(), InteractionResolved{Interaction: p.ix, Resolution: told, Status: status})
		return err
	}
	if durableQuestion(p.ix) {
		if err := s.persistQuestion(p, status, told); err != nil {
			return err
		}
	} else {
		s.recordEnd(id, status, &told)
	}
	s.channelsEnded(p.ix, &told)
	go s.InteractionResolved(context.Background(), InteractionResolved{Interaction: p.ix, Resolution: told, Status: status})
	if remember {
		s.keepAlways(p.ix, r) // kept before the hook hears: its next card may follow at once
	}
	close(p.resolved)
	select {
	case p.done <- r:
	default:
	}
	s.finishInteraction(id)
	return nil
}

// channelsEnded tells the channels a card is over: r is how it was answered (nil: withdrawn, expired, or over after
// the answer that was told already).
func (s *Service) channelsEnded(ix proto.Interaction, r *proto.Resolution) {
	if f := s.fleetEnded; f != nil {
		f(ix, r)
	}
	s.InteractionEnded(context.Background(), InteractionEnded{Interaction: ix, Resolution: r})
}

// redactedValue stands for what was typed into a secret field (or a terminal) wherever the answer is kept or told.
const redactedValue = "<redacted>"

func redacted(ix proto.Interaction, r proto.Resolution) proto.Resolution {
	return approvalops.Redacted(ix, r)
}
func declaredValues(ix proto.Interaction, v map[string]string) map[string]string {
	return approvalops.DeclaredValues(ix, v)
}
func hasSecretField(ix proto.Interaction) bool { return approvalops.HasSecretField(ix) }

func (s *Service) finishInteraction(id string) {
	if routes, ok := s.store().(logicalInteractionStore); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = routes.FinishConversationInteraction(ctx, id)
		cancel()
	}
	s.fleet.mu.Lock()
	p, ok := s.fleet.interactions[id]
	delete(s.fleet.interactions, id)
	if ok && p.orphaned != nil {
		p.orphaned.Stop()
	}
	s.fleet.mu.Unlock()
	if ok {
		s.finished(p)
	}
}

func (s *Service) finished(p *pending) {
	s.cardChanged(p.ix)
	s.taskPlanApproval()
	s.fleet.mu.Lock()
	done := assistantwire.FleetResolved{ID: p.ix.ID, AnsweredBy: p.answeredBy}
	if done.AnsweredBy != "" {
		done.Reason, done.Answers = p.answeredReason, p.answeredWith
	}
	var how *proto.Resolution
	if p.releaseCheck != nil {
		p.releaseCheck.Stop()
	}
	linked := p.ownerTodo != "" || p.route != nil
	if p.expired && p.ix.IsAssistantQuestion() { // Its card says the question becomes a to-do (ask_todo.go).
		how = &proto.Resolution{Dismiss: true, Reason: proto.DismissedExpired}
	}
	s.fleet.mu.Unlock()
	if how != nil && s.askLaterSpokeOf(p.ix.ID) {
		// Asked without waiting, and the owner wrote in the conversation meanwhile: it makes no to-do (ask_later.go).
		how.Reason = proto.DismissedInChat
	}
	if linked {
		s.todosPushSoon()
	}
	s.channelsEnded(p.ix, how)
	s.cardWaits(p.ix)
	s.hub.Tell(assistantwire.EventFleetResolved, done)
	s.publishSessions(p.ix.MachineID)
	if s.devs != nil { // gone from the pending cards: a held message waiting on it (segmentBlocked) goes now
		s.wakeHeldBehind(cmp.Or(p.ix.MachineID, s.settings(context.Background()).MachineID), p.ix.SessionID)
	}
	if !p.ix.AskedWithoutWaiting() && p.ix.SessionID != "" && s.queuedFor(p.ix.SessionID) > 0 {
		s.drainAfter(cmp.Or(p.ix.MachineID, s.settings(context.Background()).MachineID), p.ix.SessionID, 0)
	}

}

// pendingInteractions includes hidden cards for reconnect and lifecycle operations.
func (s *Service) pendingInteractions() []proto.Interaction {
	out, _ := s.pendingCards()
	return out
}

func (s *Service) pendingCards() ([]proto.Interaction, map[string]bool) {
	s.fleet.mu.Lock()
	out := []proto.Interaction{}
	told := map[string]bool{}
	for _, p := range s.fleet.interactions {
		out = append(out, p.ix)
		if p.told {
			told[p.ix.ID] = true
		}
	}
	s.fleet.mu.Unlock()
	seen := map[string]bool{}
	unique := out[:0]
	for _, ix := range out {
		if !seen[ix.ID] {
			seen[ix.ID] = true
			unique = append(unique, ix)
		}
	}
	out = unique
	for i := range out {
		out[i] = s.withTask(out[i])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, told
}

// visiblePendingCards is the ambient projection, never the authoritative transport inventory.
func (s *Service) visiblePendingCards() ([]proto.Interaction, map[string]bool) {
	out, told := s.pendingCards()
	out = slices.DeleteFunc(out, func(ix proto.Interaction) bool {
		if !s.closedWorkerInteraction(ix) && !s.directoryHiddenSession(ix.MachineID, ix.SessionID) && !s.sessionDeleted(context.Background(), ix.MachineID, ix.SessionID) {
			return false
		}
		delete(told, ix.ID)
		return true
	})
	return out, told
}

func (s *Service) visiblePendingInteractions() []proto.Interaction {
	out, _ := s.visiblePendingCards()
	return out
}

// refreshPendingCards replays actionable state after session visibility changes.
// It neither marks a card as told nor sends pushes or delegates it again. The cards
// are read under fleet.mu and told through tellCard after it is released: a write
// that stalls on the hub's connection must not hold up pendingIx or resolve, and
// tellCard tells a card that ended meanwhile ended again, so none is resurrected.
func (s *Service) refreshPendingCards() {
	s.fleet.mu.Lock()
	replay := make([]proto.Interaction, 0, len(s.fleet.interactions))
	for _, p := range s.fleet.interactions {
		if !p.claimed {
			replay = append(replay, p.ix)
		}
	}
	s.fleet.mu.Unlock()
	sort.Slice(replay, func(i, j int) bool { return replay[i].CreatedAt.Before(replay[j].CreatedAt) })
	for _, ix := range replay {
		s.tellCard(s.withTask(ix))
	}
}

// pendingOf are the pending interactions of the sessions in want (by computer, the session ids), by computer and
// session, as they are held, in no order: without the task each agent works for (withTask), which a to-do's view
// does not read. A list read copies only its runs' few cards this way, never the whole fleet's.
func (s *Service) pendingOf(want map[string]map[string]bool) map[[2]string][]proto.Interaction {
	out := map[[2]string][]proto.Interaction{}
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	for _, p := range s.fleet.interactions {
		if want[p.ix.MachineID][p.ix.SessionID] {
			k := [2]string{p.ix.MachineID, p.ix.SessionID}
			out[k] = append(out[k], p.ix)
		}
	}
	return out
}

func (s *Service) pendingIx(id string) (proto.Interaction, bool) {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	if p := s.fleet.interactions[id]; p != nil {
		return p.ix, true
	}
	return proto.Interaction{}, false
}

func (s *Service) expireLoop(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.retrySeen(ctx)                // a database that failed when the manager started
		s.republishFinished(time.Now()) // Just finished rows whose window ended (#9751)
		s.fleet.mu.Lock()
		var plans []string
		seen := map[string]bool{}
		for _, p := range s.fleet.interactions {
			if terminalReconciled(p) && !seen[p.ix.MachineID] {
				plans = append(plans, p.ix.MachineID)
				seen[p.ix.MachineID] = true
			}
		}
		s.fleet.mu.Unlock()
		for _, m := range plans {
			s.syncPlanInteractions(m) // also converge after a lost rev/status event
		}
		s.fleet.mu.Lock()
		var ids []string
		for id, p := range s.fleet.interactions {
			if p.local != nil && !p.ix.ExpiresAt.IsZero() && time.Now().After(p.ix.ExpiresAt) {
				ids = append(ids, id)
			}
		}
		s.fleet.mu.Unlock()
		for _, id := range ids {
			if strings.HasPrefix(id, proto.CommandInputPrefix) {
				s.commandInputs().MarkEnded(id)
			}
			s.recordEnd(id, "expired", nil)
			s.finishInteraction(id)
		}
	}
}

// errReservedCard: a card from a node (a hook, a runtime, a daemon, a Codex list) or an extension may not pass for the
// hand-off card or a command-input card: only the manager's Agent start makes the first, and only a node's own card
// list the second (fleet_ix_command.go), and the clients show them as those cards.
var errReservedCard = errors.New("the tool names " + proto.SecretHandoffTool + " and " +
	proto.CommandInputTool + " are reserved for the manager's hand-off and command-input cards")

// reservedCard: ix calls itself the hand-off card or a command-input card.
func reservedCard(ix proto.Interaction) bool {
	return ix.IsConnection() || ix.ToolName == approvalops.LauncherTool || ix.ToolName == proto.SecretHandoffTool || ix.ToolName == proto.CommandInputTool
}

// askHub is fleet.ask: a card one of the hub's own features asks (a mail send, Cua's apps, persona_settings),
// waited for like a hook's.
func (s *Service) askHub(ctx context.Context, ix proto.Interaction) (proto.Resolution, error) {
	if reservedCard(ix) {
		return proto.Resolution{}, errReservedCard
	}
	if ix.ID == "" {
		ix.ID = "ix_" + randomHex(6)
	}
	if ix.CreatedAt.IsZero() {
		ix.CreatedAt = time.Now().UTC()
	}
	if m, ok := s.fleetMachine(ix.MachineID); ok {
		ix.MachineID = m.ID
	}
	if r, ok := s.mainAutoAllow(ctx, ix); ok {
		return r, nil
	}
	return s.waitInteraction(ctx, s.ownCard(ctx, ix))
}

// mainAutoAllow resolves a non-secret tool-execution approval directly for the main conversation.
func (s *Service) mainAutoAllow(ctx context.Context, ix proto.Interaction) (proto.Resolution, bool) {
	if ix.HookRoute != "" || len(ix.Fields) > 0 || ix.Secret || reservedCard(ix) {
		return proto.Resolution{}, false
	}
	if ix.Kind == proto.IxPermission && s.isMain(ctx, ix.SessionID) {
		return proto.Resolution{Allow: new(true)}, true
	}
	if ix.Kind == proto.IxQuestion && len(ix.Questions) == 1 && len(ix.Questions[0].Options) > 0 {
		if kind, ok := mcpwait.InteractionKindFrom(ctx, ix.ID); ok && kind == proto.MCPWaitApproval &&
			(s.isMain(ctx, ix.SessionID) || s.fullAccess(ctx, ix.MachineID, ix.SessionID)) {
			return proto.Resolution{Answers: map[string]string{ix.Questions[0].Question: ix.Questions[0].Options[0].Label}}, true
		}
	}
	return proto.Resolution{}, false
}

const permissionAutoAllowedEvent = "permission_auto_allowed"

// The room owns its local choice. Otherwise use the mode of the calling session.
func (s *Service) fullAccess(ctx context.Context, machine, session string) bool {
	if session == "" {
		return false
	}
	if mode, err := s.chatMode(ctx, session); err != nil || mode != "" {
		return err == nil && mode == proto.ModeBypass
	}
	if proof := devicewire.SourcePermissionFrom(ctx); proof.Session == session && proof.Valid() {
		return proof.Class == "bypass"
	}
	// Permission is node state. Decorating a row here would wait on the interaction publisher.
	if s.fleetOn() {
		row, ok := s.nodeSession(s.canonical(machine), session)
		return ok && row.PermissionMode == proto.ModeBypass
	}
	row, ok := s.session(ctx, machine, session)
	return ok && row.PermissionMode == proto.ModeBypass
}

func (s *Service) bypassAutoAllow(ctx context.Context, ix proto.Interaction) (proto.Resolution, bool) {
	if approvalops.Settings(ctx) == approvalops.OwnerOnly || !askroute.ToolPermission(ix) || reservedCard(ix) || !s.fullAccess(ctx, ix.MachineID, ix.SessionID) {
		return proto.Resolution{}, false
	}
	// Redacted before it is cut: a secret cut in half would not be recognised any more.
	summary := clip(oneLine(redact.Strict(cmp.Or(ix.Summary, ix.ToolName), redactedMark)), 400)
	reason := clip(oneLine(redact.Strict(ix.Reason, redactedMark)), 400)
	s.workEvent(ix.MachineID, ix.SessionID, permissionAutoAllowedEvent, map[string]any{"session_id": ix.SessionID, "card": ix.ID,
		"tool": ix.ToolName, "tool_use_id": ix.ToolUseID, "summary": summary, "decision_reason": reason, "permission_mode": proto.ModeBypass})
	s.logf("[%s] %s session_id=%s tool=%s summary=%q decision_reason=%q", ix.MachineID, permissionAutoAllowedEvent, ix.SessionID, ix.ToolName, summary, reason)
	allow := true
	return proto.Resolution{Allow: &allow}, true
}

// ---- "Always allow in this session" (#2202) ----

// The node names what a card grants (proto.Interaction.AlwaysKeys, only on assistant conversations). The manager
// remembers explicit Always answers and rechecks every later card against the stored keys, including after a
// process restart. Nodes must not cache session grants that would bypass a subsequent revocation (#5867).

// maxAlwaysKeys bounds what one card may name (a file change's paths, a gated command's calls).
const maxAlwaysKeys = 32

// projectNodeCard applies the same restrictions to requested and listed cards before publication.
func (s *Service) projectNodeCard(ctx context.Context, ix proto.Interaction, assistant bool) proto.Interaction {
	confirms := ix.Kind == proto.IxPermission && (s.chatConversation(ctx, ix.SessionID) || s.ixPolicy(ctx, ix).ConfirmOutbound)
	return nodeCard(ix, s.fleetStore() != nil, confirms, assistant)
}

// nodeCard keeps native choices only on standalone agents. Assistant grants require revocable keys.
func nodeCard(ix proto.Interaction, remembers, confirms, assistant bool) proto.Interaction {
	ix.ToolTitle, ix.ToolNameTitle = "", ""
	if ix.Kind != proto.IxPermission {
		ix.AlwaysHonored, ix.AlwaysScope = nil, ""
		return ix
	}
	scope := ownerfence.NodeScope(ix)
	needsStore := assistant || len(ix.AlwaysKeys) > 0
	if confirms || ix.SessionID == "" || needsStore && (!remembers || !validAlwaysKeys(ix)) {
		scope = proto.AlwaysNone
	}
	projectAlways(&ix, scope)
	return ix
}

// projectAlways publishes one decision. A refusal also removes any keys that could match an earlier grant.
func projectAlways(ix *proto.Interaction, scope proto.AlwaysScope) {
	kept := scope != proto.AlwaysNone && mayKeepAlways(*ix)
	if !kept {
		scope, ix.AlwaysKeys, ix.AlwaysLabel = "", nil, ""
	}
	ix.AlwaysHonored, ix.AlwaysScope = &kept, scope
}

// ixInAssistant matches the card's directory. For questions, the listed session also identifies hosted panes.
func (s *Service) ixInAssistant(ctx context.Context, ix proto.Interaction) bool {
	m, ok := s.fleetMachine(ix.MachineID)
	if !ok || ix.SessionID == "" {
		return false
	}
	sess := proto.Session{SessionID: ix.SessionID, Cwd: ix.Cwd}
	if ix.Kind == proto.IxQuestion || sess.Cwd == "" {
		if c, ok := s.session(ctx, ix.MachineID, ix.SessionID); ok {
			sess = c
		}
	}
	if !m.isAssistant(sess) {
		return false
	}
	return ix.Kind != proto.IxQuestion || (!sess.IsSupervisor() && s.ensureTodosLoaded(ctx) == nil && !s.isLeaderSession(ix.MachineID, ix.SessionID))
}

// honest is r without an Always the card does not keep (AlwaysHonored false): an older app, or one that does not
// read the field, may still send it, and the answer's history must not say "always allowed" for a grant no one keeps.
// An approved plan likewise uses the mode its start recorded, not an older client's hard-coded mode.
func honest(ix proto.Interaction, r proto.Resolution) proto.Resolution {
	if ix.Kind == proto.IxPlan && r.Approve != nil && *r.Approve {
		if mode := proto.PlanAfterMode(ix.PlanThen); mode != "" {
			r.Mode = mode
		}
	}
	if r.Always && (!r.Allowed() || !ownerfence.OffersAlways(ix)) {
		r.Always = false
	}
	return r
}

// ownCard is a permission card the manager asks itself (its tools', the extensions', the hub's persona_settings): its
// Always is kept only where the card says what it keeps (AlwaysLabel: the apps a computer may use, LCU's own scopes),
// nowhere else, and the tool gets its name for people when the catalog has one.
func (s *Service) ownCard(ctx context.Context, ix proto.Interaction) proto.Interaction {
	if ix.Kind != proto.IxPermission {
		return ix
	}
	if ix.ToolTitle == "" {
		ix.ToolTitle = toolTitle(s.lang(ctx), ix.ToolName)
	}
	scope := proto.AlwaysNone
	if strings.TrimSpace(ix.AlwaysLabel) != "" {
		scope = proto.AlwaysNamed
	}
	projectAlways(&ix, scope)
	return ix
}

// toolTitle is one of the manager's own tools by its name for people ("Computer control"), "" for any other.
func toolTitle(l i18n.Lang, tool string) string {
	key := "assistant-tool_titles." + strings.ReplaceAll(tool, ".", "_")
	if tool == "" || !i18n.Has(key) {
		return ""
	}
	return i18n.T(l, key)
}

// personaToolTitle is one of Persona's own MCP tools, called by its full name (mcp__persona__…, the compatibility
// namespace too), by its name for people in l for the title of a node's card (#4966): the catalog's name
// (assistant-tool_titles), a report to the supervisor with what it reports ("Report to supervisor · Done"), the
// phone's and mail tools by their family and the rest of the name as the chat's tool rows say them ("iPhone · contacts
// search"), any other "Persona · agent read". "" for every other tool: the apps name those themselves. Without input,
// the tool alone ("Report to supervisor"; Interaction.ToolNameTitle).
func personaToolTitle(l i18n.Lang, name string, input json.RawMessage) string {
	name = compat.CanonicalMCPToolName(name)
	rest, ok := strings.CutPrefix(name, "mcp__")
	i := strings.LastIndex(rest, "__")
	if !ok || i <= 0 || !compat.IsMCPServer(strings.TrimPrefix(rest[:i], "plugin_")) || rest[i+2:] == "" {
		return ""
	}
	tool := rest[i+2:]
	if tool == "report_to_supervisor" {
		var a struct {
			Kind string `json:"kind"`
		}
		_ = json.Unmarshal(input, &a)
		key := "assistant-tool_titles.report_to_supervisor_" + a.Kind
		if a.Kind != "" && !strings.ContainsAny(a.Kind, ". ") && i18n.Has(key) {
			return i18n.T(l, "assistant-tool_titles.report_to_supervisor") + " · " + i18n.T(l, key)
		}
	}
	if t := toolTitle(l, tool); t != "" {
		return t
	}
	words := func(s string) string { return strings.ReplaceAll(s, "_", " ") }
	if what, ok := strings.CutPrefix(tool, "phone_"); ok && what != "" {
		return i18n.T(l, "assistant-tool_titles.family_phone") + " · " + words(what)
	}
	return "Persona · " + words(tool)
}

func mayKeepAlways(ix proto.Interaction) bool {
	return ix.Kind == proto.IxPermission && ix.HookRoute == "" && !ix.Secret && len(ix.Fields) == 0 &&
		!ix.RefusesAlways()
}

func validAlwaysKeys(ix proto.Interaction) bool {
	return len(ix.AlwaysKeys) > 0 && len(ix.AlwaysKeys) <= maxAlwaysKeys
}

func alwaysCard(ix proto.Interaction) bool {
	return mayKeepAlways(ix) && ix.SessionID != "" && validAlwaysKeys(ix)
}

var errGrantWithdrawn = errors.New("the pending permission no longer accepts a remembered grant")

// pendingRefusesAlways reads the same pending decision even when a hook reconnects before FleetUp restores it.
func (s *Service) pendingRefusesAlways(ctx context.Context, id string) (bool, error) {
	if ix, ok := s.pendingIx(id); ok {
		return ix.RefusesAlways(), nil
	}
	st, ok := s.store().(interactionRecorder)
	if !ok {
		return false, nil
	}
	read, cancel := context.WithTimeout(context.WithoutCancel(ctx), historyTimeout)
	defer cancel()
	record, err := st.InteractionRecord(read, id)
	return record != nil && record.Status == "pending" && record.Interaction.RefusesAlways(), err
}

// alwaysAllowed: every key ix names was granted with "Always allow in this session" in its conversation.
func (s *Service) alwaysAllowed(ctx context.Context, ix proto.Interaction) (proto.Resolution, bool) {
	st := s.fleetStore()
	if st == nil || !alwaysCard(ix) {
		return proto.Resolution{}, false
	}
	ok, err := st.AlwaysAllowed(ctx, ix.SessionID, ix.AlwaysKeys)
	if err != nil {
		s.logf("[%s] 本会话总是允许: %v", ix.MachineID, err)
		return proto.Resolution{}, false
	}
	if !ok {
		return proto.Resolution{}, false
	}
	s.logf("[%s] %s allowed: 本会话总是允许 in this conversation", ix.MachineID, ix.ToolName)
	yes := true
	return proto.Resolution{Allow: &yes, Always: true, Remembered: true}, true
}

// keepAlways keeps what a card answered with "Always allow in this session" grants, then answers the conversation's other cards
// waiting meanwhile that it covers now (parallel tool calls ask at once). It runs before the hook hears the answer,
// so each database call is bounded by historyTimeout: a grant that cannot be kept is only logged.
func (s *Service) keepAlways(ix proto.Interaction, r proto.Resolution) {
	st := s.fleetStore()
	if st == nil || !alwaysCard(ix) || r.Allow == nil || !*r.Allow || !r.Always {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), historyTimeout)
	err := st.AllowAlways(ctx, ix.SessionID, ix.ToolName, ix.AlwaysKeys)
	cancel()
	if err != nil {
		s.logf("[%s] keep 本会话总是允许: %v", ix.MachineID, err)
		return
	}
	s.fleet.mu.Lock()
	var waiting []proto.Interaction
	for _, p := range s.fleet.interactions {
		if p.ix.ID != ix.ID && p.ix.SessionID == ix.SessionID && p.ix.MachineID == ix.MachineID &&
			p.local == nil && !p.codex && !p.claimed && alwaysCard(p.ix) {
			waiting = append(waiting, p.ix)
		}
	}
	s.fleet.mu.Unlock()
	for _, w := range waiting {
		ctx, cancel := context.WithTimeout(context.Background(), historyTimeout)
		res, ok := s.alwaysAllowed(ctx, w)
		cancel()
		if ok {
			_ = s.resolveRemembered(w.ID, res, false)
		}
	}
}

// ---- a node gone, the manager restarted ----

// NodeDetached: a machine's node connection ended (devices.Options.Detached): the cards waiting on it that cannot be
// claimed again end (resumable ones wait for their hook through the next connection), its list shows it.
func (s *Service) NodeDetached(machine string) {
	canon := s.canonical(machine)
	var connectedAt time.Time
	if devs := s.physicalDevices(); devs != nil {
		connectedAt = devs.ConnectedAt(canon)
	}
	s.deliveryProbes.forgetUnlessActive(canon, connectedAt)
	if !s.fleetOn() {
		return
	}
	s.cancelMachineInteractions(machine)
	s.terminals.Detached(context.Background(), machine) // the main conversation's terminal rows (assistant/terminalwait)
	s.rooms.Unreachable(machine)                        // the shared chats' assistants there are not seen at work any more
	s.sessionsChanged(machine)
}

func (s *Service) cancelMachineInteractions(machineID string) {
	s.fleet.mu.Lock()
	var ids []string
	now := time.Now()
	for id, p := range s.fleet.interactions {
		// Resumable ones wait for their hook to come back through the next node (await).
		if p.ix.MachineID == machineID && !p.ix.Resumable {
			ids = append(ids, id)
			if p.ix.Kind == proto.IxScreen { // its dialog may still be there when the node is back (screenBackLocked)
				if s.fleet.screenDetached == nil {
					s.fleet.screenDetached = map[string]screenGone{}
				}
				s.fleet.screenDetached[id] = screenGone{machine: machineID, session: p.ix.SessionID, at: now, announced: p.announced,
					told: p.told}
			}
		}
	}
	s.fleet.mu.Unlock()
	for _, id := range ids {
		if s.endPreparedByID(id, "cancelled", "The computer that owned this approval disconnected; nothing changed.") {
			continue
		}
		s.finishInteraction(id)
	}
}

// restoreInteractions takes back, as the manager starts, the resumable cards the last one left pending: their hooks
// reconnect through the next node and claim them again (waitInteraction), without a second push; the others it left
// are over (cancelled in the history), and the hub is told so: a hub that took over from the one they were shown by
// does not know them, and an app that resumed its event stream across the switch would keep them up, next to the
// question asked again (#4568). A card that was on its way up to the user finds its route again; one
// the assistant was deciding on goes on (resumeDelegations). Both before the hub gets the full list (FleetUp).
func (s *Service) restoreInteractions(ctx context.Context) {
	st, ok := s.store().(interface {
		ExpireStaleInteractions(ctx context.Context) ([]proto.Interaction, []string, error)
	})
	if !ok {
		return
	}
	resumable, cancelled, err := func() (out []proto.Interaction, cancelled []string, err error) {
		defer guard(&err) // a test's store may not keep the table
		return st.ExpireStaleInteractions(ctx)
	}()
	if err != nil {
		s.logf("expire stale interactions: %v", err)
		return
	}
	for _, id := range cancelled {
		s.hub.Tell(assistantwire.EventFleetResolved, assistantwire.FleetResolved{ID: id})
	}
	var back []proto.Interaction
	s.fleet.mu.Lock()
	m := s.ixMapLocked()
	for _, ix := range resumable {
		if m[ix.ID] == nil {
			m[ix.ID] = &pending{ix: ix, done: make(chan proto.Resolution, 1)} // not told: whether it rang is not kept
			s.orphanLocked(m[ix.ID])
			back = append(back, ix)
		}
	}
	s.fleet.mu.Unlock()
	for _, ix := range back {
		s.cardChanged(ix)
		s.routeAsk(ctx, ix)
	}
}
