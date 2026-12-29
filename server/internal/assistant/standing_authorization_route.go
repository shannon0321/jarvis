package assistant

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/askroute"
	"github.com/shannon0321/jarvis/server/internal/assistant/effectgate"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type standingResolution struct {
	grant         StandingAuthorization
	decision      managerstore.TodoDecisionRow
	taskUpdatedAt time.Time
}

type standingInteractionStore interface {
	FinishStandingInteraction(context.Context, string, string, proto.Interaction, proto.Resolution, managerstore.TodoDecisionRow, time.Time) error
	GetTodo(context.Context, string) (*managerstore.TodoRow, error)
}

// approveStandingInteraction answers question card ix for the owner when one of their standing authorizations covers
// what Main said going ahead on it does (intent): its actions, target and paths, checked on the session's node and task,
// never read off the card. True when it did.
func (s *Service) approveStandingInteraction(ix proto.Interaction, intent askroute.StandingIntent) bool {
	question, picked, ok := askroute.StandingAnswer(ix, intent)
	if !ok || ix.ToolName == workCardTool || s.isLeaderSession(ix.MachineID, ix.SessionID) {
		return false
	}
	// Runtime-owned local dialogs cannot atomically persist their node-side effect with the manager's decision.
	s.fleet.mu.Lock()
	p := s.fleet.interactions[ix.ID]
	eligible := p != nil && !p.claimed && !p.told && p.local == nil && p.ix.CreatedAt.Equal(ix.CreatedAt)
	s.fleet.mu.Unlock()
	if !eligible {
		return false
	}
	store, ok := s.store().(standingInteractionStore)
	if !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, guest, err := s.guestOf(ctx, ix.MachineID, ix.SessionID)
	if err != nil || guest {
		return false
	}
	task, ok := s.taskOf(ctx, ix.MachineID, ix.SessionID)
	if !ok || s.isLeaderSession(ix.MachineID, ix.SessionID) {
		return false
	}
	session, ok := s.session(ctx, ix.MachineID, ix.SessionID)
	if !ok || session.Assistant || session.IsSupervisor() {
		return false
	}
	taskRow, err := store.GetTodo(ctx, task.ID)
	if err != nil || taskRow.DoneAt != nil {
		return false
	}
	task.Title, task.Notes, task.PlanID = taskRow.Title, taskRow.Notes, taskRow.PlanID
	cwd := session.Cwd
	if session.WorkspaceCwd != "" {
		cwd = session.WorkspaceCwd
	}
	// The interaction's cwd is supplied by the agent; the node's current session directory is authoritative.
	grants, err := s.standingForDirectory(ctx, ix.MachineID, cwd)
	if err != nil {
		s.logf("standing authorization lookup: %v", err)
		return false
	}
	taskCwd := ""
	for _, binding := range task.Agents {
		if binding.MachineID == ix.MachineID && binding.SessionID == ix.SessionID && binding.ReleasedAt == nil && binding.DismissedAt == nil {
			taskCwd = binding.Cwd
			break
		}
	}
	if len(grants) == 0 {
		return false
	}
	for _, action := range intent.Actions {
		if !s.standingTaskAllows(ctx, task, action) {
			return false
		}
	}
	for _, grant := range grants {
		matches, matchErr := s.standingScopeMatches(ctx, ix.MachineID, grant.Directory, taskCwd)
		if matchErr != nil || !matches || !standingCovers(grant, intent.Actions) || !s.standingPathsMatch(ctx, ix.MachineID, grant.Directory, cwd, intent.Paths) {
			continue
		}
		if !s.standingConditions(ctx, ix.MachineID, cwd, strings.Join(intent.Actions, ","), intent.Target, grant.Conditions) {
			continue
		}
		s.standingMu.Lock()
		// A phone revocation while the condition read was in flight must win. The DB transaction checks again under a row lock.
		current, readErr := s.standingForDirectory(ctx, ix.MachineID, cwd)
		active := readErr == nil && slices.ContainsFunc(current, func(g StandingAuthorization) bool { return g.ID == grant.ID })
		if !active {
			s.standingMu.Unlock()
			continue
		}
		l := s.lang(ctx)
		reason := i18n.T(l, "assistant-standing_authorizations.basis", i18n.Args{"id": grant.ID, "quote": grant.Quote, "source": grant.Source})
		answer := i18n.T(l, "assistant-standing_authorizations.continue")
		choice := picked
		if choice == "" { // a question without options takes the answer in words
			choice = answer + "\n" + reason
		}
		r := proto.Resolution{AnsweredBy: proto.AnsweredByAssistant, Reason: answer + "\n" + reason, Answers: map[string]string{question: choice}}
		at := decisionNow()
		resolution := &standingResolution{grant: grant, taskUpdatedAt: taskRow.UpdatedAt, decision: managerstore.TodoDecisionRow{ID: "dec_" + randomHex(8), TodoID: task.ID,
			Question: decisionText(question), Choice: decisionText(answer), Reason: decisionText(reason), Source: managerstore.DecisionAgent,
			SourceMachine: ix.MachineID, SourceSession: ix.SessionID, SourceMessage: ix.ID, CreatedAt: at}}
		err := s.resolveWithStanding(ix.ID, r, false, resolution)
		s.standingMu.Unlock()
		if err != nil {
			s.logf("standing authorization %s, interaction %s: %v", grant.ID, ix.ID, err)
			return false
		}
		s.decisionsChanged(ctx, task.ID, at)
		s.workEvent(ix.MachineID, ix.SessionID, "standing_authorized", map[string]any{"todo": task.ID, "authorization": grant.ID,
			"actions": intent.Actions, "target": intent.Target, "interaction": ix.ID})
		return true
	}
	return false
}

// standingPathsMatch: every directory Main said going ahead acts in lies in the grant's directory, as the session's node
// resolves it. Nothing here runs a shell: a variable, or a "~" that is not the home directory's prefix, keeps the card
// manual.
func (s *Service) standingPathsMatch(ctx context.Context, machine, directory, cwd string, paths []string) bool {
	if !path.IsAbs(cwd) {
		return false
	}
	for _, dir := range paths {
		if dir == "" || strings.ContainsAny(dir, "$\\{}") || strings.Contains(dir, "~") && dir != "~" && !strings.HasPrefix(dir, "~/") {
			return false
		}
		if !path.IsAbs(dir) && dir != "~" && !strings.HasPrefix(dir, "~/") {
			dir = cwd + "/" + dir
		}
		// Resolve on the session's node, including home and symlinks. An old or
		// unavailable node cannot prove scope and must retain manual confirmation.
		var identity proto.RepositoryIdentity
		if s.call(ctx, machine, "git.status", map[string]any{"cwd": dir, "identity_only": true}, &identity) != nil || identity.Version != 1 || !identity.PathResolved || !path.IsAbs(identity.Cwd) {
			return false
		}
		matches, err := s.standingScopeMatches(ctx, machine, directory, identity.Cwd)
		if err != nil || !matches {
			return false
		}
	}
	return true
}

// Conditions are checked against the current branch's complete PR snapshot, never statements in the asking card.
// Unknown user conditions remain useful instructions, but cannot grant automatic approval.
func (s *Service) standingConditions(ctx context.Context, machine, cwd, action, target string, conditions []string) bool {
	if !effectgate.ConditionsKnown(conditions) {
		return false
	} else if len(conditions) == 0 && target == "" {
		return true
	}
	var snapshot struct {
		PR *effectgate.PR `json:"pr"`
	}
	if err := s.call(ctx, machine, "git.pr", map[string]any{"cwd": cwd}, &snapshot); err != nil || snapshot.PR == nil || !effectgate.ConditionsHold(*snapshot.PR, target, conditions) {
		return false
	} else if len(conditions) == 0 || !effectgate.HeadBound(action) {
		return true
	}
	var identity proto.RepositoryIdentity
	err := s.call(ctx, machine, "git.status", map[string]any{"cwd": cwd, "identity_only": true}, &identity)
	return err == nil && identity.Version == 1 && identity.HeadOID != "" && identity.HeadOID == snapshot.PR.HeadOID
}

func (s *Service) persistStandingInteraction(p *pending, r proto.Resolution, a *standingResolution) error {
	st, ok := s.store().(standingInteractionStore)
	var err error
	if !ok {
		err = fmt.Errorf("standing authorization outcome store unavailable")
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), historyTimeout)
		defer cancel()
		err = st.FinishStandingInteraction(ctx, standingAuthorizationsKey, a.grant.ID, p.ix, r, a.decision, a.taskUpdatedAt)
	}
	return s.finishQuestionPersistence(p, err)
}

// standingTaskAllows: task's declared effects allow action (effectgate.TaskAllows), and no call of the owner's or a
// supervisor's is recorded on it. Such a call is their words, which may narrow the task and are not read here: the
// card stays theirs, as it does for a task that declared no effects.
func (s *Service) standingTaskAllows(ctx context.Context, task Todo, action string) bool {
	st := s.todoDB()
	if st == nil {
		return false
	}
	decisions, err := st.ListTodoDecisions(ctx, task.ID, false)
	if err != nil {
		return false
	}
	for _, decision := range decisions {
		switch decision.Source {
		case managerstore.DecisionAgent, managerstore.DecisionOutcome, managerstore.DecisionReported: // an agent's own call, a standing answer, what it came to
		default:
			return false
		}
	}
	effects, readonly, ok := s.declaredEffects(ctx, task)
	return ok && effectgate.TaskAllows(effects, readonly, action)
}

// declaredEffects are the effects task t declared (effectgate.IsEffect): its planned task's, with those its brief's
// scope changes added (todo_update's effects), and whether that planned task is read-only. ok is false when its plan
// cannot be read: then nothing it declared is known.
func (s *Service) declaredEffects(ctx context.Context, t Todo) (effects []string, readonly, ok bool) {
	if t.PlanID != "" {
		plan, err := s.loadPlan(ctx, t.PlanID)
		if err != nil || plan == nil {
			return nil, false, false
		}
		i := slices.IndexFunc(plan.Tasks, func(p PlanTask) bool { return p.TodoID == t.ID })
		if i < 0 {
			return nil, false, false
		}
		effects, readonly = slices.Clone(plan.Tasks[i].Effects), plan.Tasks[i].legacyReadonly
	}
	if brief, found := s.briefOfTodo(t.ID); found {
		for _, e := range brief.Log {
			effects = append(effects, e.Effects...)
		}
	}
	return effects, readonly || t.Supervision != nil && t.Supervision.Control.Readonly, true
}

// effectGate keeps verification and effect apart (assistant/effectgate) over the owner's standing authorizations and
// what each session works on.
func (s *Service) effectGate() *effectgate.Gate {
	return effectgate.New(effectgate.Dependencies{Grants: effectGrants{s}, Assignments: effectAssignments{s}})
}

// effectGrants: an owner's standing authorization on the machine (by name or id) whose scope holds cwd covers action.
type effectGrants struct{ s *Service }

func (g effectGrants) Covers(ctx context.Context, machine, cwd, action string) bool {
	if m, ok := g.s.machineByName(ctx, machine); ok {
		machine = m.ID
	}
	grants, err := g.s.standingForDirectory(ctx, machine, cwd)
	return err == nil && slices.ContainsFunc(grants, func(x StandingAuthorization) bool { return effectgate.GrantCovers(x.Actions, x.Reversible, action) })
}
