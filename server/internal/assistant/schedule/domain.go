package schedule

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type Store interface {
	Setting(context.Context, string, any) (bool, error)
	PutSetting(context.Context, string, any) error
}

type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
	NewTimer(time.Duration) Timer
}

type Timer interface {
	Done() <-chan time.Time
	Stop() bool
}

type Dispatch interface {
	// DispatchTask sends an admitted run and records where it stands: running, settled or skipped.
	DispatchTask(Task, ScheduleRun) (proto.Session, error)
	// RunInterrupted settles a run the manager before this one may or may not have sent.
	RunInterrupted(Task, ScheduleRun)
	// RunResumed: a run that manager sent is watched on from here.
	RunResumed(Task, ScheduleRun)
	Standby(context.Context) bool
	OwnerPresence(time.Time) map[string]time.Time
	RunHold(map[string]time.Time, Task, time.Time, time.Time) time.Duration
	RoutineCheck(context.Context, string, proto.RoutineCheckParams) (proto.RoutineCheckResult, error)
	PushStreak(Task, int, ScheduleRun) bool
}

type Conversations interface {
	Main(context.Context) (string, bool)
	HomeMachine(context.Context) string
	SelfSpace(context.Context, string) (string, bool)
	SpaceAllowed(context.Context, string) bool
	Session(context.Context, string, string) (proto.Session, bool)
	SessionDeleted(context.Context, string, string) bool
	ConversationAvailable(context.Context, string, string) error
	Page(context.Context, string, string, int) ([]proto.Item, bool)
	LastItemID(context.Context, string, string) (string, bool)
	LastTurnError(context.Context, string, string) string
	TurnPoll() time.Duration
	SilentScheduledTurn(context.Context, string, string, Task, bool) bool
}

type Configuration interface {
	EnrichExecutionView(context.Context, *Task)
	ResolveAgentTarget(context.Context, json.RawMessage, bool) (*assistantwire.AgentTarget, bool, error)
	ValidateSavedAgentTarget(*assistantwire.AgentTarget, bool) (*assistantwire.AgentTarget, error)
	SameAgentTarget(*assistantwire.AgentTarget, *assistantwire.AgentTarget) bool
	DescribeAgentTarget(context.Context, Task) string
	CheckSourceRestore(context.Context, Task, Task) error
	ValidateScheduleTodo(context.Context, string, *string) error
	ValidateTaskModel(context.Context, string, *string, *string, *string) error
	SetTaskModel(context.Context, string, *string, *string, *string) error
	ForgetTaskModel(context.Context, string)
	PrepareEdit(context.Context, Task, *Task, map[string]json.RawMessage, bool) (ModelEdit, error)
	ModelRevision(context.Context, string) (int64, error)
	LockModels()
	UnlockModels()
}

type ModelEdit struct {
	Revision int64
	Key      string
	Document json.RawMessage
}

type InputValidationError struct{ Err error }

func (e InputValidationError) Error() string { return e.Err.Error() }
func (e InputValidationError) Unwrap() error { return e.Err }

type Notifications interface {
	ScheduleChanged(context.Context)
	KeepScheduledSessions(context.Context)
	CoverFinishedPush(string)
	// RunEnded: the watch of a run is over. seen is false when its turn was not seen to end; streakTold says that the
	// streak notice already reported its failure.
	RunEnded(ctx context.Context, t Task, run ScheduleRun, seen, streakTold bool)
}

type Dependencies struct {
	Store                  func() Store
	Clock                  Clock
	Dispatch               Dispatch
	Conversations          Conversations
	Configuration          Configuration
	Notifications          Notifications
	Language               func(context.Context) i18n.Lang
	RequestLanguage        func(*http.Request) i18n.Lang
	RequestContextLanguage func(context.Context) i18n.Lang
	FullRole               func(*http.Request) bool
	Location               func(context.Context) *time.Location
	Logf                   func(string, ...any)
	ModelConflict          error
	NewID                  func(int) string
}

type Domain struct {
	state schedule
	deps  Dependencies
}

func New(deps Dependencies) *Domain {
	return &Domain{deps: deps}
}

func (s *Domain) mayBeMainNow(ctx context.Context) func(string) bool {
	main, known := s.deps.Conversations.Main(ctx)
	return func(session string) bool { return !known || session == main }
}

func (s *Domain) Tasks(ctx context.Context) ([]Task, error) {
	sc, err := s.lockedSchedule(ctx)
	if err != nil {
		return nil, err
	}
	defer sc.mu.Unlock()
	return slices.Clone(sc.tasks), nil
}

// Snapshot returns the persisted schedule in its stored order. A failed load leaves the prior state unavailable.
func (s *Domain) Snapshot(ctx context.Context) ([]Task, []ScheduleRun, error) {
	sc, err := s.lockedSchedule(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer sc.mu.Unlock()
	return slices.Clone(sc.tasks), slices.Clone(sc.runs), nil
}

func (s *Domain) MissedRuns(ctx context.Context, since time.Time) []ScheduleRun {
	sc, err := s.lockedSchedule(ctx)
	if err != nil {
		return nil
	}
	defer sc.mu.Unlock()
	return sc.missedRuns(since)
}

// Sending: a run's message is going out.
func (s *Domain) Sending() bool {
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	return slices.ContainsFunc(s.state.runs, func(r ScheduleRun) bool { return r.Phase == PhaseStarting })
}

func (s *Domain) MarkWait(id, key string) (alreadyTold bool) {
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	if key == "" {
		delete(s.state.waitTold, id)
		return false
	}
	if s.state.waitTold == nil {
		s.state.waitTold = map[string]string{}
	}
	alreadyTold = s.state.waitTold[id] == key
	s.state.waitTold[id] = key
	return alreadyTold
}

func (s *Domain) AdoptConversation(id, machine, session, launcher string, agentSpec *string, execution *TaskExecution) {
	if sc, err := s.lockedSchedule(context.Background()); err == nil {
		if i := sc.indexLocked(id); i >= 0 {
			t := &sc.tasks[i]
			t.RunMachineID, t.RunSessionID, t.RunLauncher = machine, session, launcher
			if agentSpec != nil {
				t.RunAgentSpec = *agentSpec
			}
			if execution != nil {
				t.RunExecution = execution
			}
			// A live conversation remains observed after a write failure. Recording the run retries the save.
			_ = s.saveLocked(sc, change{tasks: sc.tasks})
		}
		sc.mu.Unlock()
	}
	go s.deps.Notifications.KeepScheduledSessions(context.Background())
}

func (s *Domain) WaitForDueRuns() { s.state.inflight.Wait() }

func (s *Domain) ReadTask(ctx context.Context, id string) (Task, bool, error) {
	sc, err := s.lockedSchedule(ctx)
	if err != nil {
		return Task{}, false, err
	}
	defer sc.mu.Unlock()
	if i := sc.indexLocked(id); i >= 0 {
		return sc.tasks[i], true, nil
	}
	return Task{}, false, nil
}
