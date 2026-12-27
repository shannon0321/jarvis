package node

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/modelretry"
	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// A failed turn is recovered before its idle state reaches the manager and the scheduled-run watcher. Its budget
// belongs to the conversation across any process replacement.
type assistantTurnRecovery struct {
	budget   assistantrt.RecoveryBudget
	schedule assistantrt.RecoverySchedule
	proc     *assistantProc // working-status placeholder while a model switch has no registered process
	liveOnly bool           // one direct owner-turn 5xx continuation in the original live process
	// launcher and from: what the conversation was asked to run when this chain began; switched: it moved to another
	// model. probeFrom is the first concrete identity of a requested launcher default, captured once for this chain.
	// A switched chain that answers holds the conversation there (assistant_fallback_hold.go). Under Node.mu.
	launcher  string
	from      modelExecution
	probeFrom string
	switched  bool
	// lastResult and lastReset are the most recent failure's words and any recovery time they named, kept so the
	// model-recovery marker (#7824) can say why the chain switched and when the configured model is back.
	lastResult string
	lastReset  *time.Time
}

// newAssistantRecovery is a conversation's chain begun by a failure of launcher running execution (key and current as
// recoverAssistantResultFor has them), stored on n. Refused again soon after a fallback answered, the same-model retry
// is spent already: a resend carries the refused turns again (#3788). n.mu is held.
func (n *Node) newAssistantRecovery(id, launcher string, execution modelExecution, key, current, replyModel string) *assistantTurnRecovery {
	r := &assistantTurnRecovery{launcher: launcher, from: execution}
	if execution.Model == "" || execution.Model == "default" {
		r.probeFrom = replyModel // an unresolved launcher default may still name its concrete model in message_start
	}
	if current != "" {
		r.budget.RecordModel(current)
	}
	if from, l, ok := n.recentFallback(id); ok && l == launcher && !execution.NewModelChoice {
		held := n.fallbacks[id]
		if sameModelChoice(execution, from) || held != nil && sameModelChoice(execution, held.to) {
			r.from = from // what the user's setting asks for, not the fallback a failure there came from
			r.budget.SkipRetry(key)
		}
	}
	if n.recoveries == nil {
		n.recoveries = map[string]*assistantTurnRecovery{}
	}
	n.recoveries[id] = r
	return r
}

type assistantRecoveryContextKey struct{}

// assistantRecordKind is an internal second error-kind entry: the agent's record classified the failed turn, so its
// kind (kinds[0], "" for none) is the whole answer on a usage limit and the words are not read for one (#3788).
const assistantRecordKind = "record"

type assistantRecoveryCall struct {
	recovery *assistantTurnRecovery
	restart  bool
}

var (
	errAssistantRecoveryCancelled = errors.New("assistant recovery superseded")
	errAssistantRecoveryTasks     = errors.New("assistant background tasks are running or not explicitly known to be empty")
)

func withAssistantRecovery(ctx context.Context, recovery *assistantTurnRecovery, restart bool) context.Context {
	return context.WithValue(ctx, assistantRecoveryContextKey{}, assistantRecoveryCall{recovery: recovery, restart: restart})
}

func assistantRecoveryOf(ctx context.Context) (*assistantTurnRecovery, bool) {
	call, _ := ctx.Value(assistantRecoveryContextKey{}).(assistantRecoveryCall)
	return call.recovery, call.restart
}

// noteAssistantRecoveryProcess follows the current process through a model replacement. During keeper handover it
// distinguishes a current result from a replaced process's late result; the latter must not overwrite pending work.
func (n *Node) noteAssistantRecoveryProcess(ctx context.Context, p *assistantProc) {
	recovery, _ := assistantRecoveryOf(ctx)
	if recovery == nil || p == nil {
		return
	}
	n.mu.Lock()
	if n.recoveries[p.id] == recovery {
		recovery.proc = p
	}
	n.mu.Unlock()
}

var (
	assistantServerError = lazyre.New(`\b5[0-9][0-9]\b`)
	assistantRateLimit   = lazyre.New(`\b429\b`)
)

// assistantSafeguardsRefusal: the provider's safeguards refused the turn. Newer CLIs do not name the safeguard: they
// stop on a frontier model's refusal and tell the user to start a new session, the refused prompt being stuck in the
// resumed context.
func assistantSafeguardsRefusal(result string) bool {
	t := strings.ToLower(result)
	return strings.Contains(t, "safeguards flagged") ||
		strings.Contains(t, "can't help with this") && strings.Contains(t, "start a new session to continue")
}

// assistantModelUnavailable: the model asked for does not exist there, or this account cannot use it (Claude Code's
// "There's an issue with the selected model (…). It may not exist or you may not have access to it.", model_not_found).
func assistantModelUnavailable(result string) bool {
	t := strings.ToLower(result)
	return strings.Contains(t, "issue with the selected model") || strings.Contains(t, "model_not_found") ||
		strings.Contains(t, "model not found") || strings.Contains(t, "model does not exist")
}

// recoverySwitched: conversation id's chain has moved it to another model.
func (n *Node) recoverySwitched(id string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	r := n.recoveries[id]
	return r != nil && r.switched
}

// claudeResultKinds is what the transcript says of the failed turn that just ended (transcript.claudeErrorKind): a
// result carries only its text, and a usage limit's text need not say "usage limit" (#3495), nor is every text that
// says it one (#3788). A turn Claude Code says it goes on with by itself after the reset counts as a usage limit:
// typing into it would cancel that. A turn error read there comes with assistantRecordKind. Read fresh, not from the
// list's cache, which keeps a growing transcript's meta for a few seconds.
func (n *Node) claudeResultKinds(id string) []string {
	path := n.transcriptPath(id)
	if path == "" {
		return nil
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil
	}
	f := readQuickMeta(path, st).turnErr
	if f.resumes {
		return []string{proto.TurnErrorUsageLimit, assistantRecordKind}
	}
	if f.text == "" {
		return nil // no failed turn written (yet): the words decide
	}
	if f.kind == proto.TurnErrorUsageLimit && turnmodel.GatewayQuotaText(f.text) {
		st, _ := n.state.Get(id)
		if !n.recoveryProtected(id) || st.TaskExecution {
			// A gateway throttle differs from a native subscription reset.
			return []string{proto.TurnErrorTransient, assistantRecordKind}
		}
		// Protected conversations retain the reset time for display.
	}
	return []string{f.kind, assistantRecordKind}
}

// clearAssistantRecovery ends p's chain on a result that needs no recovery. answered: the turn succeeded, so a chain
// that had moved to another model holds the conversation on it (assistant_fallback_hold.go).
func (n *Node) clearAssistantRecovery(p *assistantProc, answered bool) {
	if p == nil || p.id == "" {
		return
	}
	p.mu.Lock()
	launcher, model := p.launcher, p.model
	p.mu.Unlock()
	n.mu.Lock()
	if n.recoveryClosed && n.procs[p.id] != p {
		if r := n.recoveries[p.id]; r != nil && (r.proc == nil || r.proc == p) {
			r.schedule.FinishDuringHandoff() // the result handler may clear busy only after adopt has inspected it
		}
		owner := p.ownerOr(n)
		n.mu.Unlock()
		if owner != n { // the result handler read the old owner before adoption; finish on the current one
			owner.clearAssistantRecovery(p, answered)
		}
		return
	}
	needPersist := false
	var completed *assistantTurnRecovery
	if n.procs[p.id] == p { // a replaced process's late result cannot clear its replacement's recovery
		r := n.recoveries[p.id]
		completed = r
		if answered && r != nil && r.switched && r.launcher == launcher {
			// Answering on the configured model again ends the recovery marker; answering on the fallback keeps it so
			// the apps keep naming the model that actually answers and why it switched (#7824). n.mu is already held,
			// so do only the locked half; persist and notify after the unlock below (a reentrant lock would deadlock).
			if r.from.Model == model.Model {
				needPersist = n.releaseModelRecoveryLocked(p.id, r.from.Model)
			}
			// Write the hold after any release: a configured-model answer makes a from→from sticky record, which the
			// release's fallback cleanup must not immediately delete (#3788).
			n.holdFallback(p.id, launcher, r.from, model)
		}
		delete(n.recoveries, p.id)
	}
	n.mu.Unlock()
	p.mu.Lock()
	if completed != nil && p.turnRecovery == completed {
		p.turnRecovery = nil // the next queued turn must not inherit the finished turn's chain
	}
	p.mu.Unlock()
	if needPersist {
		n.persistModelRecovery(p.id)
		n.notifySessions()
	}
}

// cancelAssistantRecovery lets a user's newer message take over. Release the old turn's held busy flag too: if that
// newer send is itself refused before delivery, the old conversation must not remain working forever. No idle event is
// published here; a successful new send marks itself working, and a refused one is returned to its caller as before.
// A recovery turn already delivered is answering: its busy is the process's own, and clearing it would let the newer
// message restart the process mid-answer (#3495).
func (n *Node) cancelAssistantRecovery(id string) {
	if id == "" {
		return
	}
	n.mu.Lock()
	r := n.recoveries[id]
	held := r != nil && r.schedule.Held()
	p := n.procs[id]
	if r != nil && p != nil {
		p.mu.Lock()
		p.turnRecovery = r // cancellation of the map entry does not rewrite this process's busy turn
		p.mu.Unlock()
	}
	delete(n.recoveries, id)
	n.mu.Unlock()
	if held && p != nil {
		p.mu.Lock()
		p.busy = false
		p.mu.Unlock()
	}
}

// recoverAssistantResult reserves this model's same-model retry, or a move to the next model after that retry failed.
// True means the caller must keep the turn working: publishing the error now would let a scheduled run fail (and rerun
// the whole task) before recovery ends.
func (n *Node) recoverAssistantResult(p *assistantProc, failed bool, result string, kinds ...string) bool {
	return n.recoverAssistantResultFor(p, nil, failed, result, 0, kinds...)
}

// recoverAssistantResultFor optionally requires the recovery that captured a pending result to still own the session.
// That identity check prevents a result delayed by process replacement from restarting a turn the user has cancelled.
func (n *Node) recoverAssistantResultFor(p *assistantProc, expected *assistantTurnRecovery, failed bool, result string, status int, kinds ...string) bool {
	if proto.IsExternalLauncher(p.launcher) {
		return false // an explicit adapter pick never enters automatic model recovery
	}
	// A model this chain switched to that the gateway does not have was the recovery's pick, not the user's: it is
	// spent, remembered for the launcher, and the chain goes on to the next one (#4283, #5234). One the user asked for
	// stays theirs to fix, unless it answered here within the hour: then the gateway failed for a moment (#5234).
	missing := failed && assistantModelUnavailable(result)
	unavailable := missing && n.recoverySwitched(p.id)
	p.mu.Lock()
	executionProtected := strictProtectedExecution(p.model)
	strict := p.model.Strict
	blockedKind := len(kinds) > 0 && (kinds[0] == proto.TurnErrorUser || kinds[0] == proto.TurnErrorUsageLimit)
	serverError := failed && modelretry.TransientHTTP5xx(result, status)
	live5xx := serverError && p.busy && p.ownerTurn && p.alive() && !blockedKind
	transient404 := missing && !unavailable && p.replyModel != "" && !p.repliedAt.IsZero() &&
		time.Since(p.repliedAt) < assistantAnsweredRecently
	p.mu.Unlock()
	if serverError && !live5xx {
		return false
	}
	safeguards := failed && (len(kinds) == 0 || kinds[0] != proto.TurnErrorUsageLimit) && assistantSafeguardsRefusal(result)
	ordinary := live5xx || unavailable || transient404 || safeguards
	// The endpoint refused Claude Code's tool search (#10365): remembered for the launcher and model, so their next
	// start loads every tool, and the turn resent once in such a process, unseen. A process that started that way and
	// is refused again ends the turn on the refusal (nothing loops).
	toolSearch := failed && p.agent == "claude" && !p.toolSearch.forceOff && turnmodel.ToolSearchRefused(result)
	if toolSearch && n.noteToolSearchRefused(p.launcher, p.model.Model, p.endpoint) {
		n.logger.Printf("assistant %s: %s refused tool search for model %q: remembered, its next start loads every tool", short(p.id), p.launcher, p.model.Model)
	}
	// In owner-selected main and supervisor conversations, preserve the selected model.
	// Tool search has one independent same-model restart below.
	if !live5xx && !strict && !toolSearch && (executionProtected || n.recoveryProtected(p.id)) {
		return false
	}
	if !ordinary && !toolSearch {
		return false
	}
	p.mu.Lock()
	if p.manual || p.compacting {
		p.mu.Unlock()
		return false
	}
	launcher, cwd, execution := p.launcher, p.cwd, p.model
	replyModel := p.replyModel
	busy, turnRecovery := p.busy, p.turnRecovery
	key := execution.Model // the launcher's default stays one budget even when its concrete name arrives on a later attempt
	current := key
	if current == "" {
		current = replyModel // used only to locate that default in the launcher's ordered list
	}
	p.mu.Unlock()

	n.mu.Lock()
	r := n.recoveries[p.id]
	if busy && turnRecovery != nil && (expected == nil || turnRecovery == expected) {
		// The busy process's own chain is authoritative even if a newer request has already entered the map.
		r = turnRecovery
	}
	if r != nil && r.probeFrom == "" && (r.from.Model == "" || r.from.Model == "default") &&
		(execution.Model == "" || execution.Model == "default") {
		r.probeFrom = replyModel // a retry may be the first attempt that names the concrete launcher default
	}
	if n.recoveryClosed {
		if live5xx {
			n.mu.Unlock()
			return false
		}
		if r == nil {
			owner := p.ownerOr(n)
			if owner != n { // a result that read the old owner just before adoption continues on the new one
				n.mu.Unlock()
				return owner.recoverAssistantResultFor(p, expected, failed, result, status, kinds...)
			}
			// Queue a first failure in the gap for the keeper to publish. Only while the
			// next adopt will see it: the process is not handed to the keeper yet, or the keeper still holds it.
			if expected != nil || n.procs[p.id] != p && (n.keeper == nil || !n.keeper.carryRecovery(p, n)) {
				n.mu.Unlock()
				return false
			}
			r = n.newAssistantRecovery(p.id, launcher, execution, key, current, replyModel)
		}
		if (expected != nil && r != expected) || (r.proc != nil && r.proc != p) {
			n.mu.Unlock()
			return false
		}
		n.recoveries[p.id] = r
		// The keeper carries the failure to the next connection for publication.
		r.schedule.BufferDuringHandoff(assistantrt.RecoveryFailure{Text: result, Kinds: kinds, Status: status})
		r.lastResult = result
		if t, ok := GatewayAvailableAgain(result, time.Now()); ok {
			t := t
			r.lastReset = &t
		}
		r.proc = p
		n.mu.Unlock()
		p.mu.Lock()
		p.busy = true
		p.mu.Unlock()
		return true
	}
	if n.procs[p.id] != p || (expected != nil && r != expected) || r != nil && r.liveOnly && !r.schedule.Active() {
		n.mu.Unlock()
		return false
	}
	if r == nil {
		r = n.newAssistantRecovery(p.id, launcher, execution, key, current, replyModel)
	}
	n.recoveries[p.id] = r
	r.proc = p
	if r.schedule.Active() {
		r.schedule.Buffer(assistantrt.RecoveryFailure{Text: result, Kinds: kinds, Status: status})
		r.lastResult = result
		if t, ok := GatewayAvailableAgain(result, time.Now()); ok {
			t := t
			r.lastReset = &t
		}
		n.mu.Unlock()
		p.mu.Lock()
		p.busy = true
		p.mu.Unlock()
		return true
	}
	if toolSearch && r.budget.ReserveToolSearchRetry() {
		// The same model in a new process (runAssistantRecovery restarts a stale one); no other budget spent.
		attempt := r.schedule.Reserve()
		n.mu.Unlock()
		p.mu.Lock()
		p.busy = true
		p.mu.Unlock()
		n.logger.Printf("assistant %s: resent once with every tool loaded", short(p.id))
		n.dispatchAssistantRecovery(r, attempt, func() {
			n.runAssistantRecovery(p, r, launcher, cwd, execution, current, true)
		})
		return true
	}
	if !ordinary { // a refusal again, its one retry spent: the user's to see
		n.mu.Unlock()
		return false
	}
	if unavailable {
		n.noteUnavailable(launcher, key)
		if replyModel != "" && replyModel != key {
			n.noteUnavailable(launcher, replyModel)
		}
	}
	// Claude continues its own safeguards refusal once. A retry here would be its third attempt.
	skipSame := unavailable || harness.BuiltinStartRoute(p.agent) == harness.StartClaude && assistantSafeguardsRefusal(result)
	same, allowed := r.budget.ReserveModelRetry(key, current, replyModel, skipSame, execution.Strict || live5xx)
	if !allowed {
		// Leave the chain for the result handler to clear from both the Node and the process.
		n.mu.Unlock()
		return false
	}
	r.liveOnly = live5xx
	r.lastResult = result
	if t, ok := GatewayAvailableAgain(result, time.Now()); ok {
		t := t
		r.lastReset = &t
	}
	attempt := r.schedule.Reserve()
	n.mu.Unlock()

	p.mu.Lock()
	p.busy = true // before the goroutine can finish: the caller must never overwrite an already-published final idle
	p.mu.Unlock()
	n.dispatchAssistantRecovery(r, attempt, func() {
		n.runAssistantRecovery(p, r, launcher, cwd, execution, current, same)
	})
	return true
}

func (n *Node) dispatchAssistantRecovery(r *assistantTurnRecovery, attempt *assistantrt.RecoveryAttempt, work func()) {
	attempt.Dispatch(work, func() {
		n.mu.Lock()
		r.schedule.Release(attempt)
		n.mu.Unlock()
	})
}

// assistantExecutionForModel keeps the requested effort when the fallback supports it. Otherwise it follows the
// launcher's default, matching the model picker instead of making the new model refuse an unsupported level.
func assistantExecutionForModel(execution modelExecution, list proto.LauncherModels, id string) modelExecution {
	execution.Model = id
	if execution.Effort == "" || execution.Effort == effortAuto {
		return execution
	}
	i := slices.IndexFunc(list.Models, func(m proto.AgentModel) bool { return m.ID == id })
	if i < 0 || !slices.Contains(list.Models[i].Efforts, execution.Effort) {
		execution.Effort = effortAuto
	}
	return execution
}

// assistantRecoveryModels reads existing launcher metadata for an automatic continuation.
var assistantRecoveryModels = func(n *Node, p *assistantProc, launcher string) proto.LauncherModels {
	res := proto.LauncherModels{Agent: p.agent}
	_, kind, revision := n.catalogSpec(launcher, p.agent)
	if cached, ok := n.modelCatalogCache().Peek(n.launcherModelsKey(launcher, kind), revision, false); ok {
		return cached
	}
	if managed, ok := n.managedLauncher(launcher); ok && len(managed.Models) > 0 {
		policy := modelcatalog.ForLauncher(launcher, p.agent).Catalog
		for _, model := range managed.Models {
			row := policy.ProviderModel(model)
			row.Default = row.ID == managed.Model
			res.Models = append(res.Models, row)
		}
	} else if home := n.recoveryCodexHome(p.id, launcher, p.agent); home != "" {
		res.Models = codex.ReadHomeModels(home)
	}
	return modelcatalog.Project(launcher, res)
}

// assistantRecoverySend is the ordinary assistantSend recovery path, replaceable by a deterministic process handoff test.
var assistantRecoverySend func(context.Context, *Node, *assistantProc, string, string, modelExecution) error

func init() {
	assistantRecoverySend = sendAssistantRecovery
}

func sendAssistantRecovery(ctx context.Context, n *Node, p *assistantProc, launcher, cwd string, execution modelExecution) error {
	r, _ := assistantRecoveryOf(ctx)
	if r != nil && (r.liveOnly || p.cx != nil) {
		defer n.typing.lock(p.id)()
		defer n.assistantLife.lock(p.id)()
		n.mu.Lock()
		current := !n.recoveryClosed && n.recoveries[p.id] == r && n.procs[p.id] == p
		n.mu.Unlock()
		p.mu.Lock()
		live := (!r.liveOnly || p.ownerTurn) && p.busy && p.alive() && !p.manual && !p.compacting
		if current && live {
			p.turnRecovery = r
		}
		p.mu.Unlock()
		if !current || !live {
			return errAssistantRecoveryCancelled
		}
		text := prompts.RenderModelRetry()
		if p.cx != nil {
			if r.liveOnly {
				return p.cx.deliver(ctx, "", text, nil)
			}
			st, _ := n.state.Get(p.id)
			if origin, known := assistantInputOrigin(st, execution, true); !known || origin == originInbox || st.SegmentRetired {
				return errAssistantRecoveryCancelled
			}
			if err := n.checkExecution(ctx, launcher, "codex", execution); err != nil {
				return err
			}
			p.mu.Lock()
			previous, fingerprint := p.model, p.fingerprint
			if fingerprint != n.executionFingerprint(launcher, previous) {
				p.mu.Unlock()
				return errAssistantRecoveryCancelled
			}
			p.model, p.fingerprint = execution, n.executionFingerprint(launcher, execution)
			p.mu.Unlock()
			if err := p.cx.deliver(ctx, "", text, nil); err != nil {
				p.mu.Lock()
				p.model, p.fingerprint = previous, fingerprint
				p.mu.Unlock()
				return err
			}
			if !sameModelChoice(previous, execution) {
				n.state.Update(p.id, func(st *sessions.Record) bool {
					st.Model, st.ModelFingerprint, st.ModelEffort = execution.Model, execution.Fingerprint, execution.Effort
					return true
				})
			}
			return nil
		}
		return p.writeInput(assistantrt.Input{
			Text: text, Content: []map[string]any{{"type": "text", "text": text}},
		})
	}
	execution.OriginDecisionRequired = true
	_, err := n.assistantSend(ctx, p.id, cwd, launcher, prompts.RenderModelRetry(), nil, "", "", execution)
	return err
}

func (n *Node) runAssistantRecovery(p *assistantProc, r *assistantTurnRecovery, launcher, cwd string, execution modelExecution, current string, same bool) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if !same && (strictProtectedExecution(execution) || n.recoveryProtected(p.id)) {
		// A recovery queued before an upgrade/handover must obey the current policy too.
		n.finishAssistantRecovery(p, r)
		return
	}
	if !same {
		list := assistantRecoveryModels(n, p, launcher)
		if resolved := assistantrt.ResolvedDefault(list, current); resolved != "" {
			r.budget.Exclude(resolved) // the default that failed before naming its model: never selected again (#3495)
		}
		n.mu.Lock()
		n.excludeUnavailable(launcher, &r.budget) // a model another chain found the gateway does not serve (#5234)
		n.mu.Unlock()
		fit := n.assistantFallbackFit(p.id, launcher, list, r.from.Model, current)
		need, knownWindows := fit.Requirement()
		next, ok := r.budget.Next(list, current, fit)
		if !ok {
			if need > 0 && knownWindows {
				n.logger.Printf("assistant %s: no fallback model left whose window holds %d tokens", short(p.id), need)
			}
			n.finishAssistantRecovery(p, r)
			return
		}
		if w := fit.CatalogWindow(next); w > 0 {
			n.logger.Printf("assistant %s: fallback %s (window %d) for a conversation needing %d", short(p.id), next, w, need)
		}
		execution = assistantExecutionForModel(execution, list, next)
		r.budget.RecordModel(next)
		n.mu.Lock()
		r.switched = true
		n.mu.Unlock()

	}
	// Claude may need a fresh process for a different model or disabled tool search. Codex reuses its app-server.
	err := assistantRecoverySend(withAssistantRecovery(ctx, r, !same || !r.liveOnly && n.toolSearchStale(p)), n, p, launcher, cwd, execution)
	var pending *assistantrt.RecoveryFailure
	var currentProc *assistantProc
	n.mu.Lock()
	if n.recoveries[p.id] == r {
		pending = r.schedule.FinishSend()
		currentProc = n.procs[p.id]
	}
	n.mu.Unlock()
	if err == nil {
		if pending != nil {
			// A model switch replaces assistantProc. Its first result may already be pending when the send returns;
			// retry that current process, not the old process that started this recovery attempt.
			if currentProc != nil && n.recoverAssistantResultFor(currentProc, r, true, pending.Text, pending.Status, pending.Kinds...) {
				return
			}
			if currentProc == nil {
				currentProc = p
			}
			n.finishAssistantRecovery(currentProc, r)
		}
		return
	}
	n.logger.Printf("assistant %s: model recovery did not start: %v", short(p.id), err)
	if currentProc == nil {
		currentProc = p
	}
	n.finishAssistantRecovery(currentProc, r)
}

// finishAssistantRecoveryOnExit waits for an in-flight send before treating a process exit as final. A failed starter
// may be replaced by assistantSend's own missing-command retry; its old exit event must not clear the replacement's recovery.
func (n *Node) finishAssistantRecoveryOnExit(p *assistantProc, r *assistantTurnRecovery) {
	defer n.typing.lock(p.id)()
	n.mu.Lock()
	current := n.procs[p.id]
	valid := n.recoveries[p.id] == r
	n.mu.Unlock()
	if valid && current == nil {
		n.finishAssistantRecovery(p, r)
	} else if !valid { // cancelled meanwhile (a Stop): the exit is the last word, as without a recovery (#3495)
		n.emitDelta(p.id, "")
		n.notifySessions()
	}
}

// finishAssistantRecovery publishes the exhausted or undeliverable recovery's final idle state. Its transcript keeps
// the original upstream error; the scheduled-run watcher can fail only now, not between two recovery attempts.
func (n *Node) finishAssistantRecovery(p *assistantProc, r *assistantTurnRecovery) {
	n.mu.Lock()
	if n.recoveries[p.id] != r {
		n.mu.Unlock()
		return
	}
	r.schedule.Stop()
	current := n.procs[p.id] == p
	delete(n.recoveries, p.id) // an exhausted chain leaves no per-conversation bookkeeping behind
	n.mu.Unlock()
	// The failure card needs the exhausted marker so it can offer Retry with the cause and reset time. A chain that
	// switched keeps its From/To on the record; one that never moved leaves them empty. A chain that only resent a
	// tool-search refusal (#10365) records none: the model service did not fail, and the hub words that error itself.
	if r.budget.ShowsExhaustion(r.switched) {
		n.recordRecoveryExhausted(p.id, ModelRecoveryReason(r.lastResult), r.lastReset, r.budget.Tried())
	}
	if current {
		p.mu.Lock()
		p.busy, p.ownerTurn = false, false
		if r.liveOnly && p.turnError == "" {
			p.turnError, p.turnErrorKind = r.lastResult, proto.TurnErrorTransient
		}
		if pending := r.schedule.Pending(); pending != nil && p.turnError == "" {
			p.turnError = pending.Text
			if len(pending.Kinds) > 0 {
				p.turnErrorKind = pending.Kinds[0]
			}
		}
		p.lastActive = time.Now()
		if p.turnRecovery == r {
			p.turnRecovery = nil
		}
		p.mu.Unlock()
	}
	n.emitDelta(p.id, "")
	n.notifySessions()
}
