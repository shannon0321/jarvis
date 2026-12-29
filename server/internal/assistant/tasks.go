package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/tasks"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/effectgate"
	"github.com/shannon0321/jarvis/server/internal/assistant/hookengine"
	"github.com/shannon0321/jarvis/server/internal/assistant/membership"
	"github.com/shannon0321/jarvis/server/internal/assistant/planwire"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Tasks dispatched with task_plan belong to the originating conversation. Each dispatched
// task has a to-do and a worker Agent, with updates recorded in the conversation feed.

// PlanReroute is the persisted detour shown on a task card.
type PlanReroute = tasks.Reroute

// PlanTask is one task of a plan, as the assistant proposed it and the user may have edited it.
type PlanTask struct {
	seatClaim    *tasks.Start
	seatLaunch   managerstore.TaskSeatLaunch
	seatClosedAt *time.Time
	seatPrevious []TodoAgent
	seatReused   bool
	// seatRecord is what the Agent filling the task's seat is told ahead of the task's own text (launchTaskSeat); nil for
	// one beside the seat, such as another worker or an attached supervisor.
	seatRecord *prompts.TaskSuccessor
	// directory is what the task's computer said of Cwd (resolveTaskRepo).
	directory tasks.Directory

	ContextPolicy *proto.ContextPolicy            `json:"context_policy,omitempty"`
	Causal        hookwire.CausalContext          `json:"causal,omitzero"`
	Resources     []assistantwire.ResourceRequest `json:"resources,omitempty"`
	CheckIn       string                          `json:"check_in,omitempty"`
	Title         string                          `json:"title"`
	Prompt        string                          `json:"prompt"`
	// RoomID is the chat shared with a colleague the task is for, "" for none, and PublicTitle what the others in it
	// read about it (assistant/rooms/roomagent).
	RoomCall    string `json:"room_call,omitempty"` // Manager-authored address of the call behind a public check.
	RoomID      string `json:"room_id,omitempty"`
	PublicTitle string `json:"public_title,omitempty"`
	// Guarded checks the owner's room policy at each start of work caused by a colleague or replacing such work.
	Guarded bool   `json:"guarded,omitempty"`
	Machine string `json:"machine"`
	// MachinePolicy defaults to fixed; only explicit flexible tasks may move to another machine.
	MachinePolicy string `json:"machine_policy,omitempty"`
	Cwd           string `json:"cwd"`
	CreateDir     bool   `json:"create_dir,omitempty"`
	// Repo: the Git repository the task runs in on Machine (taskRunDir: the workspace it resolved to, which can be
	// another repository than Cwd's), named by its main checkout, so that every worktree of one repository is one kind
	// the user can let start without asking (trustKey, #8259). "" when that folder is in no repository or the machine
	// could not say: the kind is then the exact folder. The hub's (resolveTaskRepo), set when the plan is made, again
	// at dispatch, and once more by a start whose folder dispatch did not ask about (homeSeat), saved with its Cwd; never
	// what a tool call or an edit says. It is about Cwd on Machine alone: a task that moves leaves it behind (moveTo).
	Repo              string                 `json:"repo,omitempty"`
	Workspace         *TaskWorkspace         `json:"workspace,omitempty"`
	WorkspaceResolved *TaskWorkspaceResolved `json:"workspace_resolved,omitempty"`
	// Hub-owned identity for the default branch's preview, before a todo exists.
	RelatedTo      []string `json:"related_to,omitempty"`
	ReservedTodoID string   `json:"reserved_todo_id,omitempty"`
	Launcher       string   `json:"launcher,omitempty"`
	// NamedLauncher: the launcher Main named for the task, for the owner (nameTaskLauncher). While Launcher is still that
	// one it goes with the task to every computer; any other was fitted to, or picked on, the task's own.
	NamedLauncher string `json:"named_launcher,omitempty"`
	Model         string `json:"model,omitempty"`
	Effort        string `json:"effort,omitempty"`
	Speed         string `json:"speed,omitempty"`
	Tier          string `json:"tier,omitempty"`
	Permission    string `json:"permission,omitempty"`
	// Ultracode: the agent starts with Claude Code's ultracode on (#12). A pointer so that an edit from the card can
	// turn it off, and one from a client that does not know it keeps the assistant's choice.
	Ultracode *bool  `json:"ultracode,omitempty"`
	Why       string `json:"why,omitempty"` // placement's own reason (a health detour, a note), never what a tool call says
	// Phase: verify (checks, tests and reports; no irreversible action) or effect (the irreversible action, after an accepted verify task);
	// Effects: the irreversible actions it declared it may take (task_plan's effects, effectgate.IsEffect), sorted; a
	// task planned before tasks declared them has none, and none of its actions is authorized by them.
	// Unenforced lists configured effect commands the selected node cannot gate.
	Phase      string   `json:"phase,omitempty"`
	Effects    []string `json:"effects,omitempty"`
	Unenforced []string `json:"unenforced,omitempty"`
	// CloseTabOnAccept is kept for historical plans that opted into terminal cleanup on acceptance.
	CloseTabOnAccept   bool               `json:"close_tab_on_accept,omitempty"`
	TerminalTarget     taskTerminalTarget `json:"terminal_target,omitzero"`
	TerminalCleanup    string             `json:"terminal_cleanup,omitempty"`
	TerminalAuthorized bool               `json:"terminal_authorized,omitempty"`
	// Schedule is the scheduled routine whose conversation planned this task (model_source.go).
	Schedule string `json:"schedule,omitempty"`
	// Reroute is set once a flexible task has been moved to another machine; nil while it runs where it was asked.
	// Repeated moves keep the original FromMachine and refresh ToMachine and Reason (#2271).
	Reroute *PlanReroute `json:"reroute,omitempty"`
	// DoneWhen: what done means, criteria the supervisor checks before it accepts the work. ExpectMinutes is an optional
	// override of the hub-selected estimate; EstimateSource records which automatic estimate the brief owns (#11685).
	DoneWhen []string `json:"done_when,omitempty"`
	// Workers: the Agents that share this task's one to-do, each a member with its part and its criteria (membership).
	// The first runs as this task; the others join its to-do once this task's Agent is linked (startPlanWorkers). Its
	// criteria are kept as the to-do's texts. Nil: the task is one Agent's, as every task was before.
	StartedAgents    []agents.Ref          `json:"started_agents,omitzero"`
	Workers          []planwire.Worker     `json:"workers,omitempty"`
	ExpectMinutes    int                   `json:"expect_minutes,omitempty"`
	EstimateSource   string                `json:"estimate_source,omitempty"`
	EstimateEvidence *TaskEstimateEvidence `json:"estimate_evidence,omitempty"`
	// EstimateCalibration is set only by task_plan and stored with the task.
	// Direct owner starts and older plans have no calibration provenance.
	EstimateCalibration bool `json:"estimate_calibration,omitempty"`
	// The brief (#3822, task_brief.go) is the hub's: the brief as it will be kept, shown on the plan card so that
	// "Start" confirms it; never what the tool call or a card's edit says.
	Brief *TaskBrief `json:"brief,omitempty"`
	// Supervisor: optional initial direction lead chosen by main. Otherwise a planning lead supervises its own
	// work and ordinary conversations use main. The durable task ledger takes precedence after a transfer.
	Supervisor     string `json:"supervisor,omitempty"`
	AutoSupervisor bool   `json:"auto_supervisor,omitempty"`
	// ReuseTodo: the todo this task runs on instead of a new one (task_plan's todo_id, #5279): one this conversation
	// opened that has no agent yet, such as the todo a Lark topic opened (feishu_thread_open.go). Checked when the
	// plan is made and again when it starts; it is not what the apps send back with an edit.
	ReuseTodo string `json:"reuse_todo,omitempty"`
	// Agent: the Agent the planner named for the task (task_plan's agent), which takes its seat; Wake, whether it ran
	// already or is resumed for it; PlannedBy, whose word it gets: the owner's own to that Agent comes first (ownerfence).
	// NewAgent: why the planner wants a new one instead. Follows: the finished to-do on the same subject, whose record a
	// new Agent is pointed to.
	Agent     *agents.Ref `json:"agent,omitempty"`
	Wake      string      `json:"wake,omitempty"`
	PlannedBy agents.Ref  `json:"planned_by,omitzero"`
	NewAgent  string      `json:"new_agent,omitempty"`
	Follows   string      `json:"follows,omitempty"`
	who       string      // task_plan's agent as the call gave it
	asked     bool        // planned by a model's call, which chooses before somebody new starts on a known subject
	joins     bool        // the named Agent joins the Agents at work on ReuseTodo (startJoin)
	runs      startPick   // the launcher and model the task would start on
	// Supersedes: the open to-do this task replaces (task_plan's supersedes), closed when its to-do starts (task_brief.go supersedeOnStart).
	Supersedes string `json:"supersedes,omitempty"`
	// Role distinguishes workers from internally attached supervisors and supervisors in legacy stored plans.
	// Parent is the supervisor's task ID in a stored worker plan.
	Role   string `json:"role,omitempty"`
	Parent string `json:"parent,omitempty"`
	// AssignedRole is the derived role (tool_policy's extends) the task's Agents are born with, "" for none.
	AssignedRole string `json:"assigned_role,omitempty"`
	OnDone       string `json:"on_done,omitempty"` // "wake": its acceptance sends the planning conversation one message (uplink)
	// PartOf and After: the request the task's to-do is a piece of and the pieces of it the to-do waits for
	// (todo_pieces.go), checked when the plan is made and written on the to-do when the task starts; left out, a task on
	// a to-do (todo_id) keeps that to-do's own. Not what the apps send back with an edit.
	PartOf      string   `json:"part_of,omitempty"`
	After       []string `json:"after,omitempty"`
	RequestGate string   `json:"request_gate,omitempty"`
	// Stored with a standalone task whose plan named a parent title. The
	// next plan for the title can group it without recreating the task.
	DeferredParentTitle string `json:"deferred_parent_title,omitempty"`
	// Project: the knowledge-base project the task's todo goes in (#2581, todo_project.go): a task leader's worker keeps
	// its task's; the hub's, never what a tool call says.
	Project string `json:"project,omitempty"`
	// Attachments: pictures and files the user gave the assistant for this task, by their paths on AttachFrom, the
	// assistant's computer (#2437, attachments.go); Mentioned: those of them the prompt names by path without listing
	// them. Checked when the plan is made; copied to the task's computer when it starts. AttachFrom and Mentioned are
	// the server's, never what the tool call says.
	Attachments []string `json:"attachments,omitempty"`
	Mentioned   []string `json:"mentioned,omitempty"`
	AttachFrom  string   `json:"attach_from,omitempty"`
	// Set once started: the todo the task is, and why its agent did not start. TodoID is cleared when another plan
	// takes over that to-do; ReuseTodo keeps the historical target. ErrorCode and ErrorArgs: the start's
	// coded refusal when it was one (launcher_missing, claude_missing… with its details, as a session's
	// start_error_code / start_error_args), for a card to offer its remedy (#1642). ErrorArgs' launcher is the launcher
	// that start ran, added by the hub when the refusal does not name it, also with no code (ranLauncher, #10365).
	TodoID    string            `json:"todo_id,omitempty"`
	Error     string            `json:"error,omitempty"`
	ErrorCode string            `json:"error_code,omitempty"`
	ErrorArgs map[string]string `json:"error_args,omitempty"`
	// RetryWith: when its start failed because of its launcher on that computer, the other launchers there a retry may
	// start it with (start_retry_launcher.go, #10365), plain claude first. The task card offers these launchers.
	// The hub sets them on failure and clears them on the next start.
	RetryWith []string `json:"retry_with,omitempty"`
	// Start: the start being remedied after its agent did not start, or how that ended (start_remedy.go, #2570).
	Start *StartRemedy `json:"start,omitempty"`
	// Queue is set while the admission gate has refused this start for now: the task stays open (not failed, no
	// failure receipt) and the admission queue loop retries it on a timer (task_queue.go, #6909). Cleared the moment
	// a retry starts; the task's card reads as waiting with the queue's reason while it is set.
	Queue *TaskQueue `json:"queue,omitempty"`

	// RepoHint is task_plan's repo. StandingRepos, Rules and Catalog are the repositories recognized for the task, the
	// names of the owner's rules and the L1 catalog entity IDs it is handed (assistant/knowledge); rulesReceipt groups
	// the tasks handed the same rules in task_plan's answer.
	RepoHint      string   `json:"repo_hint,omitempty"`
	StandingRepos []string `json:"standing_repos,omitempty"`
	Rules         []string `json:"rules,omitempty"`
	Catalog       []string `json:"catalog,omitempty"`
	rulesReceipt  string

	// defaulted: Launcher was filled in from a default by an earlier try of this start (startTaskAgent), not named by
	// whoever planned the task, so a retry may still swap it for one its computer has (launcher_fit.go).
	defaulted bool
	// inPane is the kept tab this retry starts in. Empty means a new tab.
	inPane    string
	planID    string
	planIndex int
	// planFirst: start defaults asked for the self-planning constraint in the prompt (start_defaults.go); never
	// serialized, this try only.
	planFirst bool
	// supervising: a supervisor Agent the hub attached to a request under way: its first message names what it supervises.
	supervising bool
	// member: the part this start's Agent does of a task several Agents share: Workers[0] for the task's own start, its own
	// for another worker's (startPlanWorkers). Never serialized.
	member *planwire.Worker
	// callerPick: the launcher, model, effort, tier, permission mode and ultracode the task named itself, kept from its
	// first start try in this process, so every try starts from them again whichever start-defaults rule fits it.
	// Never serialized: the task as stored keeps its own launch, not what a tier, Model configuration › Agents or a
	// policy filled in for a start (storedLaunch, #12618).
	callerPick *startPick
	// startFilled: what the start-defaults policy filled in on this start try (start_defaults.go): the next try goes
	// back to callerPick first, and the plan keeps the task's own value for exactly those. Never serialized.
	startFilled startFill
	// startNamed: what this start try put in place of the launch resolved for the task, which the task names from then
	// on as its card shows it (storedLaunch). Never serialized; this try only.
	startNamed startNamed
	// startedAgent is the kind this start's answer reported, or the explicitly resolved launcher kind when that answer omitted it.
	// Historical plans still inform review and permission checks for already dispatched tasks.
	legacyReadonly bool
	// Kept only until the Agent is linked; never serialized.
	startedAgent    string
	preparedSession *assistantwire.SessionBinding
	// admissionRelease, once the admission gate passed, releases this start's held machine/direction slot. It is kept
	// across the whole start (not the session.start RPC alone) and run when the agent is linked or the start failed for
	// good, so the slot stays counted through the metrics/ledger gap. Never serialized (admission.go).
	admissionRelease func()
}

// UnmarshalJSON drops the launch mode inferred by older read-only plans.
func (t *PlanTask) UnmarshalJSON(data []byte) error {
	type task PlanTask
	in := struct {
		*task
		Readonly bool `json:"readonly"`
	}{task: (*task)(t)}
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	t.legacyReadonly = in.Readonly
	if in.Readonly {
		t.Permission = ""
	}
	t.Unenforced = slices.DeleteFunc(t.Unenforced, func(kind string) bool { return kind == "readonly" })
	return nil
}

// memberPart is the part this start's Agent does of a task several Agents share (member), nil for a task one Agent does.
func (t PlanTask) memberPart() *planwire.Worker {
	if t.member != nil {
		return t.member
	}
	if len(t.Workers) > 0 {
		return &t.Workers[0]
	}
	return nil
}

// memberAssignment is what worker w answers for on the to-do: its role and the criteria it was planned with.
func memberAssignment(w planwire.Worker, since time.Time) *membership.Assignment {
	return &membership.Assignment{Title: w.Title, Criteria: slices.Clone(w.DoneWhen), State: membership.StateWorking, Since: since}
}

// AssignedTodo returns the durable to-do ID of this execution, if assigned.
func (t PlanTask) AssignedTodo() string { return t.TodoID }

// HistoricalEffects includes the legacy effect phase even when no actions were named.
func (t PlanTask) HistoricalEffects() (string, []string) {
	if t.Phase == effectgate.PhaseEffect && len(t.Effects) == 0 {
		return t.ReuseTodo, []string{t.Phase}
	}
	return t.ReuseTodo, t.Effects
}

type planHistoryReader = tasks.HistoryReader[PlanTask]
type planHistory = tasks.PlanHistory[PlanTask]

// TaskPlan preserves the Manager's existing type for plans of assistant tasks.
type TaskPlan = tasks.Plan[PlanTask]

const (
	planOpen      = "open"
	planStarted   = tasks.PlanStarted
	planDismissed = "dismissed"
)

// FeedItem is one item the hub inserted into an assistant conversation; AfterSeq is its transcript position when present.
type FeedItem struct {
	ID           string          `json:"id"`
	Conversation string          `json:"conversation"`
	AfterSeq     *int            `json:"after_seq,omitempty"`
	At           time.Time       `json:"at"`
	Kind         string          `json:"kind"` // feedPlan, feedTask, feedAnswered, feedReceipt, feedRouted
	Ref          string          `json:"ref,omitempty"`
	Body         json.RawMessage `json:"body,omitempty"`
}

const (
	feedPlan     = "plan"     // ref: the plan id
	feedTask     = "task"     // ref: the todo id; body: taskCardBody, a wake for a task that did not start its Agent (taskCard)
	feedAnswered = "answered" // ref: the todo id; body: answeredBody (answered.go)
	feedReceipt  = "receipt"  // ref: the todo id; body: title, state, summary, pr, machine
	feedRouted   = "routed"   // ref: the todo id; body: text, interrupted (agent_send with interrupt stopped its turn first), from
	feedReport   = "report"   // ref: the todo id; body: reportBody (a supervised task's agent reported, agent_control.go)
	feedRule     = "rule"     // ref: the line it undoes, else empty; body: knowledge.RuleChange (fleet_tools.go)
	feedMemory   = "memory"   // body: knowledge.MemoryChange (fleet_tools.go)
)

// routedFromAssistant is a routed item's from when Persona wrote it to the task's agent (a message on its
// task, an interrupt's text, a rework): the apps draw it folded, as Persona's, not as the user's bubble (#1542). What the
// user sent (a task card's Message, a decision relayed from Lark) has no from.
const routedFromAssistant = "assistant"

// settleDelay is how long a task's agents stay still before it counts as done: as long as the hub waits before its
// own finished push.
func (s *Service) settleDelay(ctx context.Context) time.Duration {
	return time.Duration(s.hello(ctx).DoneDelayMS) * time.Millisecond
}

type tasksState struct {
	mu sync.Mutex
	// recoverBefore excludes starts admitted by this service before its background loops begin.
	recoverBefore time.Time
	// planApprovalMu serializes taskPlanApproval snapshots of runtime proto.IxPlan cards (task_stages.go).
	planApprovalMu sync.Mutex
	// completionMu serializes a resumed turn with committing an earlier judgment.
	completionMu sync.Mutex
	// Without a store (unit tests) plans and the feed live here.
	plans tasks.MemoryPlans[PlanTask]
	feed  map[string][]FeedItem
	// working: when one of a task's agents last started a turn; receipted: when its last receipt went out. A
	// receipt is due when the task settles after working since the last one.
	working   map[string]time.Time
	receipted map[string]time.Time
	// wakes: the turns that Agents of parked to-dos began on their own and that are not decided yet (tasks_follow.go).
	wakes supervision.Wakes
	// awaitingAnswer remembers a stopped status whose transcript still ends in a tool.
	awaitingAnswer map[SessionRef]bool
	awaiting       supervision.AwaitingBook
	awaitingGrace  time.Duration
	// limitLooks: when a task agent's usage-limit wait is looked at again (taskTurnEndedAfter), one look per agent
	// however many turns the wait's wakes end.
	limitLooks map[SessionRef]time.Time
	// sendsOut: by agent (machine, session), the sends of more for its accepted task from a conversation that may ask
	// for it (noteAgentSend: agent_send, agent_send with interrupt, the owner's message on a task's card), while each
	// still counts, and a turn of the agent held for them (closedTurnHeld). A task its supervisor accepted opens again
	// only for those (closedTurnReopens, #6726, #7539). Kept in the database too (sendsOutKey, tasks_sends_out.go): a
	// manager that restarts with one out takes it as a send whose answer is unknown. sendsSaving orders reading and
	// writing them, the latest state last, and guards the three flags: sendsLoaded, what the manager before kept was
	// read; sendsDirty, the latest write failed, so what is kept is not what is in memory; sendsRetrying,
	// retrySendsOut is writing them again. sendsRetryAfter: retrySendsOut's first wait (sendsRetryEvery as the
	// service was made: a retry still running from an earlier service never reads what a test sets).
	sendsOut                               map[[2]string]*sendsOut
	sendsSaving                            sync.Mutex
	sendsLoaded, sendsDirty, sendsRetrying bool
	sendsRetryAfter                        time.Duration
	// sendsAcceptedUnread: by task, the latest acceptance made before the sends kept before were read (sendsAccepted),
	// applied to them as they are read (loadSendsOut); under mu.
	sendsAcceptedUnread map[string]time.Time
	launches            supervision.Launches
	// outcomes: the completions whose outcome was recorded (todo_outcome.go, outcomeKey).
	outcomes map[string]time.Time
	// outcomeRuns are the outcome recordings still going (goRecordTaskOutcome; the tests wait on them).
	outcomeRuns sync.WaitGroup
	hubRuns     sync.Map // to-do id → when its review is held until: the hub's checks of it are running (hubClaim)
	// planEdits: a plan's lock, by its id, while one of its started tasks changes (patchPlanTask; kept only while held or
	// waited on, as a card's). The tasks are one blob that movePlan writes whole, so two tasks changing at once (their
	// starts failing together) would each write back the other's old fields.
	planEdits cardLocks
	reviews   cardLocks
	// turns: the turns completion handling took up, kept in the database (task_turns.go).
	turns turnsState
	// quiet: the verdicts on task Agents' turns with no output, and the agents Persona's Stop interrupted (silent_turns.go).
	quiet       quietTurns
	planHistory tasks.HistoryCache[PlanTask]
}

func newTasksState() tasksState {
	return tasksState{recoverBefore: time.Now(), plans: tasks.MemoryPlans[PlanTask]{}, feed: map[string][]FeedItem{},
		working: map[string]time.Time{}, receipted: map[string]time.Time{},
		outcomes: map[string]time.Time{}, sendsOut: map[[2]string]*sendsOut{},
		sendsRetryAfter: sendsRetryEvery,
		turns: turnsState{again: map[string]bool{}, looked: map[turnRecoveryKey]turnLook{}, recovering: map[string]bool{}, tries: map[string]int{},
			retry:   map[turnRecoveryKey]turnRetry{},
			judging: map[string]int{}, closed: map[SessionRef]turnLook{}}}
}

// ---- plans and the feed: storage ----

func (s *Service) invalidatePlanHistory() {
	s.tasks.planHistory.Invalidate()
}

func (s *Service) savePlan(ctx context.Context, p *TaskPlan) error {
	return s.savePlanWithTodos(ctx, p, managerstore.TaskPlanTree{})
}

func (s *Service) savePlanWithTodos(ctx context.Context, p *TaskPlan, tree managerstore.TaskPlanTree) error {
	st := s.store()
	if st == nil {
		s.tasks.mu.Lock()
		s.tasks.plans.Save(p)
		s.tasks.mu.Unlock()
		return nil
	}
	raw, _ := json.Marshal(p.Tasks)
	err := s.taskWorkflow.SavePlan(ctx, managerstore.TaskPlanRow{ID: p.ID, Conversation: p.Conversation, Tasks: raw, State: p.State,
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}, tree)
	if err == nil {
		s.invalidatePlanHistory()
	}
	return err
}

func (s *Service) hookPlan(ctx context.Context, machine string, p *TaskPlan) error {
	texts := make([]hookengine.TaskText, len(p.Tasks))
	for i, t := range p.Tasks {
		texts[i] = hookengine.TaskText{Title: t.Title, Prompt: t.Prompt}
	}
	info := hookwire.SessionContext{MachineID: machine, SessionID: p.Conversation, Role: "assistant"}
	texts, err := s.hooks(ctx).Plan(ctx, info, p, texts)
	for i, text := range texts {
		p.Tasks[i].Title, p.Tasks[i].Prompt = text.Title, text.Prompt
	}
	return err
}

var errPlanNotFound = tasks.ErrPlanNotFound

func (s *Service) loadPlan(ctx context.Context, id string) (*TaskPlan, error) {
	st := s.store()
	if st == nil {
		s.tasks.mu.Lock()
		defer s.tasks.mu.Unlock()
		return s.tasks.plans.Load(id)
	}
	row, err := s.taskWorkflow.LoadPlan(ctx, id)
	if err != nil {
		return nil, err
	}
	return planFromRow(*row), nil
}

// conversationPlans reads persisted plans, or snapshots the storeless plans, without relying on list order.
func (s *Service) conversationPlans(ctx context.Context, conversation string) ([]*TaskPlan, error) {
	var plans []*TaskPlan
	if st := s.store(); st != nil {
		rows, err := s.taskWorkflow.ConversationPlans(ctx, conversation)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			plans = append(plans, planFromRow(row))
		}
	} else {
		s.tasks.mu.Lock()
		defer s.tasks.mu.Unlock()
		plans = s.tasks.plans.InConversation(conversation)
	}
	return plans, nil
}

func planFromRow(row managerstore.TaskPlanRow) *TaskPlan {
	return tasks.PlanFromRow[PlanTask](row)
}

func (s *Service) planWithSpace(ctx context.Context, p *TaskPlan) *TaskPlan {
	if p == nil {
		return nil
	}
	cp := *p
	if slices.ContainsFunc(p.Tasks, func(t PlanTask) bool { return t.DeferredParentTitle != "" }) {
		cp.Tasks = slices.Clone(p.Tasks)
		for i := range cp.Tasks {
			cp.Tasks[i].DeferredParentTitle = ""
		}
	}
	if space, known := s.conversationSpace(ctx, p.Conversation); known {
		cp.Space = space
	}
	return &cp
}

// movePlan moves p from state from to its State with its Tasks; false when someone else moved it first.
func (s *Service) movePlan(ctx context.Context, p *TaskPlan, from string) (bool, error) {
	p.UpdatedAt = time.Now().UTC()
	st := s.store()
	if st == nil {
		s.tasks.mu.Lock()
		defer s.tasks.mu.Unlock()
		return s.tasks.plans.Move(p, from), nil
	}
	raw, _ := json.Marshal(p.Tasks)
	ok, err := s.taskWorkflow.MovePlan(ctx, managerstore.TaskPlanRow{ID: p.ID, State: p.State, Tasks: raw, UpdatedAt: p.UpdatedAt}, from)
	if ok && err == nil {
		s.invalidatePlanHistory()
	}
	return ok, err
}

// patchPlanTask changes task i of started plan planID with change, writes the plan back and tells the apps. The plan
// stays locked from reading it until the apps are told, so what its other tasks record meanwhile stays, and the apps get
// the plan in the order it was written (they keep the last one they got). Telling them is a one-way broadcast, so the
// lock never waits on an answer; change must not call the hub or a node. A plan with no task i, or not started (any
// more), is left as it is.
func (s *Service) patchPlanTask(ctx context.Context, planID string, i int, change func(*PlanTask)) error {
	s.tasks.planEdits.acquire(planID)
	defer s.tasks.planEdits.release(planID)
	row, edited, err := s.taskWorkflow.EditPlanTask(ctx, planID, i, func(data json.RawMessage) (json.RawMessage, error) {
		var task PlanTask
		if err := json.Unmarshal(data, &task); err != nil {
			return nil, err
		}
		change(&task)
		return json.Marshal(task)
	})
	if edited {
		if err == nil && row != nil {
			s.invalidatePlanHistory()
			s.event(ctx, map[string]any{"type": "task_plan", "plan": s.planWithSpace(ctx, planFromRow(*row))})
		}
		return err
	}
	p, err := s.loadPlan(ctx, planID)
	if err != nil {
		return err
	}
	if !p.PatchStartedTask(i, change) {
		return nil
	}
	if ok, err := s.movePlan(ctx, p, planStarted); err != nil || !ok {
		return err
	}
	s.event(ctx, map[string]any{"type": "task_plan", "plan": s.planWithSpace(ctx, p)})
	return nil
}

// appendFeed adds an item to a conversation's feed and tells the clients.
func (s *Service) appendFeed(ctx context.Context, conversation, kind, ref string, body any) (FeedItem, error) {
	return s.appendFeedAt(ctx, conversation, kind, ref, body, time.Now())
}

// appendFeedAt is appendFeed for an item that belongs at another time (the "Today" card: the start of the day).
func (s *Service) appendFeedAt(ctx context.Context, conversation, kind, ref string, body any, at time.Time) (FeedItem, error) {
	it, _, err := s.appendFeedItem(ctx, "feed_"+randomHex(8), false, conversation, kind, ref, body, at)
	return it, err
}

// appendFeedOnce is appendFeed for an item that has one id whoever writes it and however often (a turn's receipt,
// receiptID): fresh is false when the feed has it already, and nothing is written or told then.
func (s *Service) appendFeedOnce(ctx context.Context, id, conversation, kind, ref string, body any) (fresh bool, err error) {
	_, fresh, err = s.appendFeedItem(ctx, id, true, conversation, kind, ref, body, time.Now())
	return fresh, err
}

// appendFeedItem appends the item under id; once: unless the feed has that id already (fresh false).
func (s *Service) appendFeedItem(ctx context.Context, id string, once bool, conversation, kind, ref string, body any, at time.Time) (it FeedItem, fresh bool, err error) {
	if s.isLeaderRef(conversation) { // a task leader's agent is no conversation: nobody reads a feed there (task_leader.go)
		return FeedItem{}, true, nil
	}
	it = FeedItem{ID: id, Conversation: conversation, At: at.UTC(), Kind: kind, Ref: ref}
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return FeedItem{}, false, err
		}
		it.Body = raw
	}
	if st := s.store(); st == nil {
		s.tasks.mu.Lock()
		if once && slices.ContainsFunc(s.tasks.feed[conversation], func(have FeedItem) bool { return have.ID == id }) {
			s.tasks.mu.Unlock()
			return FeedItem{}, false, nil
		}
		s.tasks.feed[conversation] = append(s.tasks.feed[conversation], it)
		s.tasks.mu.Unlock()
	} else {
		if once {
			if have, err := st.FeedItem(ctx, id); err != nil {
				return FeedItem{}, false, err
			} else if have != nil {
				return FeedItem{}, false, nil
			}
		}
		if cfg := s.settings(ctx); kind != "today" && conversation == cfg.Main {
			it.AfterSeq = s.feedTailSeq(ctx, cfg.mainRouteMachine(), conversation)
		}
		row := managerstore.FeedRow{ID: it.ID, Conversation: conversation, At: it.At, Kind: kind, Ref: ref, Body: it.Body, AfterSeq: it.AfterSeq}
		if err := st.AppendFeed(ctx, row); err != nil {
			if have, lookErr := st.FeedItem(ctx, id); once && lookErr == nil && have != nil {
				return FeedItem{}, false, nil // written meanwhile by another look at the same turn
			}
			return FeedItem{}, false, err
		}
	}
	s.event(ctx, map[string]any{"type": "assistant_feed", "conversation": conversation, "item": it})
	if kind == feedReceipt {
		s.interruptsSoon() // a task went on after being cut off (interruptions.go)
	}
	return it, true, nil
}

const feedPage = 500

// feedItems is a conversation's items after since, oldest first, without the plans they name: for readers that look
// only at the items.
func (s *Service) feedItems(ctx context.Context, conversation string, since time.Time) ([]FeedItem, error) {
	items, err := s.rawFeed(ctx, conversation, since)
	if err != nil {
		return nil, err
	}
	return s.resolveInterruptions(ctx, conversation, items), nil
}

// feedItem is one feed item by its id; nil when there is none.
func (s *Service) feedItem(ctx context.Context, id string) (*FeedItem, error) {
	st := s.store()
	if st == nil {
		s.tasks.mu.Lock()
		defer s.tasks.mu.Unlock()
		for _, list := range s.tasks.feed {
			for _, it := range list {
				if it.ID == id {
					return &it, nil
				}
			}
		}
		return nil, nil
	}
	r, err := st.FeedItem(ctx, id)
	if err != nil || r == nil {
		return nil, err
	}
	return &FeedItem{ID: r.ID, Conversation: r.Conversation, At: r.At, Kind: r.Kind, Ref: r.Ref, Body: r.Body, AfterSeq: r.AfterSeq}, nil
}

// rawFeed is feedItems as stored, with nothing worked out on reading.
func (s *Service) rawFeed(ctx context.Context, conversation string, since time.Time) ([]FeedItem, error) {
	var items []FeedItem
	if st := s.store(); st == nil {
		s.tasks.mu.Lock()
		for _, it := range s.tasks.feed[conversation] {
			if it.At.After(since) {
				items = append(items, it)
			}
		}
		s.tasks.mu.Unlock()
	} else {
		rows, err := st.Feed(ctx, conversation, since, feedPage)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			items = append(items, FeedItem{ID: r.ID, Conversation: r.Conversation, At: r.At, Kind: r.Kind, Ref: r.Ref, Body: r.Body, AfterSeq: r.AfterSeq})
		}
	}
	return items, nil
}

// feed is feedItems and the plans they name.
func (s *Service) feed(ctx context.Context, conversation string, since time.Time) ([]FeedItem, map[string]*TaskPlan, error) {
	items, err := s.feedItems(ctx, conversation, since)
	if err != nil {
		return nil, nil, err
	}
	return items, s.feedPlans(ctx, items), nil
}

// feedPlans are the plans items' plan cards name, by id. A plan that is gone is left out, and so is every plan when
// reading them fails: the cards still show. The database reads them all in one query, not one per card.
func (s *Service) feedPlans(ctx context.Context, items []FeedItem) map[string]*TaskPlan {
	var ids []string
	seen := map[string]bool{}
	for _, it := range items {
		if it.Kind == feedPlan && !seen[it.Ref] {
			seen[it.Ref] = true
			ids = append(ids, it.Ref)
		}
	}
	plans := make(tasks.MemoryPlans[PlanTask], len(ids))
	st := s.store()
	if st == nil {
		for _, id := range ids {
			if p, err := s.loadPlan(ctx, id); err == nil {
				plans[id] = p
			}
		}
		return plans
	}
	if len(ids) == 0 {
		return plans
	}
	rows, err := st.TaskPlansByID(ctx, ids)
	if err != nil {
		s.logf("feed: read %d plans: %v", len(ids), err)
		return plans
	}
	for _, row := range rows {
		plans[row.ID] = planFromRow(row)
	}
	return plans
}

const repoLookup = tasks.RepositoryLookupTimeout

// resolveTaskRepo asks t's computer about its folder. The start goes by the same answer (homeSeat).
func (s *Service) resolveTaskRepo(ctx context.Context, t *PlanTask) {
	t.directory = s.taskWorkflow.ResolveRepository(ctx, t.Machine, t.Cwd, "")
	t.Repo = t.directory.Repository
}

// ---- HTTP ----

// planInvalid is a retry or start input error (e.g. a model without a launcher or an invalid model id): 400.
type planInvalid struct{ error }

func planErr(w http.ResponseWriter, err error) {
	var invalid planInvalid
	switch {
	case errors.As(err, &invalid):
		apierr.Write(w, http.StatusBadRequest, invalid.error)
	case errors.Is(err, errPlanNotFound):
		apierr.Write(w, http.StatusNotFound, err)
	default:
		apierr.Write(w, http.StatusServiceUnavailable, err)
	}
}

func (s *Service) taskRoutes() {
	s.doneCheckRoute()
	s.handle("POST /api/v1/todos/{id}/retry", func(w http.ResponseWriter, r *http.Request) {
		if !fullRole(r) {
			apierr.Write(w, http.StatusForbidden, errors.New("read-only role cannot start tasks"))
			return
		}
		// An optional body names another launcher of the same computer (and its model) to start with (#10365, hello
		// feature task_retry_launcher); none, or an empty one, retries as the plan has it.
		var in struct {
			Launcher string `json:"launcher"`
			Model    string `json:"model"`
		}
		if r.ContentLength != 0 {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
				apierr.Write(w, http.StatusBadRequest, err)
				return
			}
		}
		t, err := s.retryTaskWith(r.Context(), r.PathValue("id"), retryWith{launcher: in.Launcher, model: in.Model, by: "user"})
		var refused retryRefused
		switch {
		case err == nil:
			apierr.WriteJSON(w, map[string]any{"todo": t})
		case errors.Is(err, managerstore.ErrTodoNotFound):
			apierr.Write(w, http.StatusNotFound, err)
		case errors.Is(err, errTaskNotRetryable), errors.Is(err, errTaskNotInPlan), errors.Is(err, errMachineOffline), errors.As(err, &refused):
			apierr.Write(w, http.StatusConflict, err)
		default:
			planErr(w, err)
		}
	})
	s.handle("POST /api/v1/todos/{id}/start/answer", s.postTaskStartAnswer) // the startup question its start stopped on (start_answer.go)
	s.handle("GET /api/v1/assistant/conversations/{id}/feed", func(w http.ResponseWriter, r *http.Request) {
		var since time.Time
		if s := r.URL.Query().Get("since"); s != "" {
			t, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				apierr.Write(w, http.StatusBadRequest, fmt.Errorf("since: %v", err))
				return
			}
			since = t
		}
		query := r.URL.Query()
		slim := query.Get("slim") == "1"
		todoID, planID, agent := strings.TrimSpace(query.Get("todo_id")), strings.TrimSpace(query.Get("plan_id")), strings.TrimSpace(query.Get("agent"))
		dispatchLookup := todoID != "" || planID != "" || agent != ""
		order := strings.TrimSpace(query.Get("order"))
		if order != "" && order != "asc" && order != "desc" {
			apierr.Write(w, http.StatusBadRequest, errors.New("order must be asc or desc"))
			return
		}
		desc := order == "desc"
		var kinds []string
		if rawKinds := strings.TrimSpace(query.Get("kinds")); rawKinds != "" {
			for _, part := range strings.Split(rawKinds, ",") {
				k := strings.TrimSpace(part)
				if k == "" || slices.Contains(kinds, k) {
					continue
				}
				if len(kinds) >= maxFeedKinds {
					apierr.Write(w, http.StatusBadRequest, errors.New("too many feed kinds"))
					return
				}
				kinds = append(kinds, k)
			}
		}
		var limit int
		if rawLimit := strings.TrimSpace(query.Get("limit")); rawLimit != "" {
			n, err := strconv.Atoi(rawLimit)
			if err != nil || n <= 0 {
				apierr.Write(w, http.StatusBadRequest, errors.New("limit must be a positive integer"))
				return
			}
			limit = min(n, feedPage)
		}
		paginated := !dispatchLookup && (query.Get("paginate") == "1" || query.Has("cursor") || desc || len(kinds) > 0 || limit > 0)
		if dispatchLookup && (query.Has("cursor") || query.Has("since") || query.Has("order") || query.Has("kinds") || query.Has("limit")) {
			apierr.Write(w, http.StatusBadRequest, errFeedCursor)
			return
		}
		if query.Has("cursor") && (query.Get("cursor") == "" || query.Has("since") || query.Has("order") || query.Has("kinds") || query.Has("limit")) {
			apierr.Write(w, http.StatusBadRequest, errFeedCursor)
			return
		}
		ext := r.Header.Get(RoleHeader) == roleExtension
		if ext && s.feedHiddenFromExtension(r.Context(), r.PathValue("id")) { // feed_scope.go
			apierr.Write(w, http.StatusNotFound, errNoSuchConversation)
			return
		}
		var items []FeedItem
		var nextCursor string
		var resultDesc bool
		var err error
		switch {
		case dispatchLookup:
			items, err = s.dispatchFeedItems(r.Context(), r.PathValue("id"), todoID, planID, agent)
		case paginated:
			items, nextCursor, resultDesc, err = s.pagedFeedWith(r.Context(), r.PathValue("id"), feedPageQuery{
				Since:  since,
				Cursor: query.Get("cursor"),
				Desc:   desc,
				Kinds:  kinds,
				Limit:  limit,
			})
		default:
			items, err = s.feedItems(r.Context(), r.PathValue("id"), since)
		}
		if err != nil {
			status := http.StatusServiceUnavailable
			if errors.Is(err, errFeedCursor) {
				status = http.StatusBadRequest
			}
			apierr.Write(w, status, err)
			return
		}
		plans := s.feedPlans(r.Context(), items)
		cfg := s.settings(r.Context())
		if !ext && !dispatchLookup && r.PathValue("id") == cfg.Main && fullRole(r) && query.Get("cursor") == "" {
			go s.reconcileInlineMain(context.Background(), SessionRef{MachineID: cfg.mainRouteMachine(), SessionID: cfg.Main})
		}

		var shown func(TaskCard) bool
		if ext {
			items, plans, shown = s.extensionFeed(r.Context(), items, plans)
		}
		for id, p := range plans {
			plans[id] = s.planWithSpace(r.Context(), p)
		}
		if items == nil {
			items = []FeedItem{}
		}
		actions, err := s.conversationViewActions(r.Context(), r.PathValue("id"))
		if err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		blocks, err := s.conversationViewBlockKeys(r.Context(), r.PathValue("id"))
		if err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		out := map[string]any{"items": items, "plans": plans, "view_actions": actions, "view_blocks": blocks}
		if !slim {
			views, err := s.viewMemo.ConversationViews(r.Context(), r.PathValue("id"))
			if err != nil {
				apierr.Write(w, http.StatusServiceUnavailable, err)
				return
			}
			cards, cardErr := s.taskCards(r.Context(), items, plans)
			if cardErr != nil {
				s.logf("feed: task card projection: %v", cardErr)
			}
			if shown != nil && cards != nil {
				cards = slices.DeleteFunc(cards, func(c TaskCard) bool { return !shown(c) })
			}
			out["task_cards"] = cards
			out["views"] = views
		}
		if paginated {
			out["next_cursor"] = nextCursor
		}
		if resultDesc {
			out["order"] = "desc"
		}
		s.writeConversationJSON(r.Context(), w, r.PathValue("id"), out)
	})
	s.handle("POST /api/v1/assistant/conversations/{id}/route", func(w http.ResponseWriter, r *http.Request) {
		if !fullRole(r) {
			writeTypedNothing(w, http.StatusForbidden, "", errors.New("read-only role cannot send"))
			return
		}
		var in struct {
			TodoID  string `json:"todo_id"`
			Text    string `json:"text"`
			AskedAt string `json:"asked_at"`
			// SessionID names the member of a to-do with several the words are for (optional).
			SessionID string `json:"session_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			writeTypedNothing(w, http.StatusBadRequest, "", err)
			return
		}
		if strings.TrimSpace(in.Text) == "" || in.TodoID == "" {
			writeTypedNothing(w, http.StatusBadRequest, "", errors.New("todo_id and text are required"))
			return
		}
		if in.AskedAt != "" {
			writeTypedNothing(w, http.StatusConflict, "", i18n.Err("assistant-reports.already_handled"))
			return
		}
		it, err := s.routeToTask(withMember(r.Context(), in.SessionID), r.PathValue("id"), in.TodoID, in.Text)
		if err != nil {
			writeRouteError(w, err, routeInDoubtKeys)
			return
		}
		apierr.WriteJSON(w, map[string]any{"item": it})
	})
}
