package prompts

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type AssistantSelectedFile struct{ Name, Path string }

func RenderAssistantSelectedFiles(files []AssistantSelectedFile, language string) string {
	quoted := make([]AssistantSelectedFile, len(files))
	for i, file := range files {
		quoted[i] = AssistantSelectedFile{Name: quoteSelectedFileValue(file.Name), Path: quoteSelectedFileValue(file.Path)}
	}
	return render("assistant/selected_files", struct {
		Files    []AssistantSelectedFile
		Language string
	}{Files: quoted, Language: language})
}

func quoteSelectedFileValue(value string) string {
	var encoded strings.Builder
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value) // Encoding a string into a strings.Builder cannot fail.
	// A literal '<' could open or close a prompt tag. Keep it JSON-escaped inside the value.
	return strings.ReplaceAll(strings.TrimSuffix(encoded.String(), "\n"), "<", `\u003c`)
}

type AssistantSelectedSkill struct {
	Name, Path, Ref string
}

func RenderAssistantSelectedSkills(skills []AssistantSelectedSkill) string {
	return render("assistant/selected_skills", skills)
}

// AssistantRules renders the standing AGENTS.md shared by the assistant's runtimes.
type AssistantRules struct {
	Name     string // the assistant's own name; "" while it has none
	Owner    string // "" is "user"
	Notes    string // About me (persona_settings assistant.notes), trimmed
	StateDir string
	// LarkCLI: hub.json configures lark-cli, on the assistant's PATH.
	LarkCLI bool
	// Language is the language the user reads, by its own name ("English"); "" is Chinese, as before i18n.
	Language string
	// Fixed: Language is the owner's reply-language setting, not the interface's.
	Fixed bool
	// SupervisorsCanPlan: the supervisor role can dispatch subtasks in its own tree.
	SupervisorsCanPlan bool
}

func RenderAssistantRules(d AssistantRules) string { return render("assistant/rules", d) }

func RenderAssistantNotesHeading() string { return render("assistant/user_notes_heading", nil) }

// PlanOffer is a planned task whose subject somebody already knows: the free Agents that do, and the open work it looks
// like.
type PlanOffer struct {
	Title  string
	Agents []PlanOfferAgent
	Open   []PlanDuplicateHint
}

// PlanOfferAgent is a free Agent offered for a planned task: the finished to-do that shows it knows the subject (Did,
// Todo), the things both name, and its last task when that was another.
type PlanOfferAgent struct {
	Agent, Machine, Runs, Since, Did, Todo, Last string
	Both                                         []string
}

// PlanDuplicateHint is work going on that looks like a planned task's: an open to-do (Todo, its id) or an Agent at work
// (Machine, Session), by its Title (already clipped), and why: the issue or PR number both mention (Shared), else a nearly
// equal title.
type PlanDuplicateHint struct {
	Todo, Machine, Session, Title, Shared string
}

// RenderPlanOffers is task_plan's answer when it started nothing because somebody already knows a task's subject.
func RenderPlanOffers(list []PlanOffer) string { return render("assistant/plan_offers", list) }

// PlanParent is an open to-do (ID, Title) that a plan's new standalone to-do Task may belong to, with its number of open
// subtasks.
type PlanParent struct {
	Task, ID, Title string
	Open            int
}

// RenderPlanParents is the hint task_plan adds after its answer when its standalone to-dos may belong to open parents.
func RenderPlanParents(list []PlanParent) string { return render("assistant/plan_parents", list) }

// RenderPersonaScreenAllow tells the user how to allow Persona Screen to record a Mac's screen.
func RenderPersonaScreenAllow() string { return render("assistant/persona_screen_allow", nil) }

// AssistantGuestRules is a guest conversation's standing rules, its AGENTS.md (docs/assistant/assistant.md ("Guest
// conversations")).
type AssistantGuestRules struct {
	Owner    string // An empty name uses the generic user label.
	Language string
}

func RenderAssistantGuestRules(d AssistantGuestRules) string {
	return render("assistant/guest_rules", d)
}

type AssistantViewRepair struct {
	Errors []string
}

func RenderAssistantViewRepair(d AssistantViewRepair) string {
	return render("assistant/view_repair", d)
}

// SnapshotWorkflow is a Claude Code workflow run still running in an agent's background (#2935): the agent's turn
// ended to wait for its result, which wakes it.
type SnapshotWorkflow struct {
	Name, Phase        string
	PhaseIndex, Phases int    // Phase's 1-based place among the script's phases; 0 when not known
	Done, Started      int    // its agents that returned, and started so far
	For                string // how long it has run ("12 minutes"), "" under a minute
}

// RenderSnapshotWorkflow is one running workflow, in a line ("'parity-audit' stage Verify (2/2), 169/185 agents done, running 14 minutes").
func RenderSnapshotWorkflow(w SnapshotWorkflow) string {
	return render("assistant/snapshot_workflow", w)
}

// TaskRun is the message a scheduled task's run starts with (assistant/task_run).
type TaskRun struct {
	Label          string
	TodoID         string
	Once, Interval bool   // neither: daily
	Every          string // interval: "30 minutes"
	Late           string // "" when on time; else how late ("25 minutes")
	Due            time.Time
	Prompt         string
	// Continued: it goes into the task's own conversation, which got the background on the first run.
	Continued bool
	// InboxEvery: the task's inbox setting (#6430): the manager puts a row in the Inbox after every run.
	InboxEvery bool
	// Facts: the run's facts Persona worked out (RenderBriefFacts), above the task's prompt; "" for a task without them.
	Facts string
	State string // formatted scheduled-task state and update instructions
}

func RenderTaskRun(t TaskRun) string {
	state := "daily"
	if t.Once {
		state = "once"
	} else if t.Interval {
		state = "interval"
	}
	return FormatPersonaEnvelope(proto.PersonaEnvelope{
		Channel: proto.EnvelopeChannelSchedule, Kind: "task_run", Title: t.Label, State: state, TodoIds: envelopeTodo(t.TodoID),
	}, render("assistant/task_run", t))
}

// AgentTaskRun is the message a scheduled task sends directly to a coding Agent (assistant/agent_task_run).
type AgentTaskRun struct {
	Label          string
	Once, Interval bool
	Every          string
	Late           string
	Due            time.Time
	Prompt         string
	Continued      bool
}

func RenderAgentTaskRun(t AgentTaskRun) string { return render("assistant/agent_task_run", t) }

// BriefFacts are the facts of a morning or evening routine's run, as the model is given them (assistant/routine_facts):
// the lines are ready to read; the totals count more than the lines when the lists were cut.
type BriefFacts struct {
	// NorthStar: the lines the report opens with (the interruptions and the availability today, their change against
	// yesterday until the same time, and where they come from), ready to read.
	NorthStar                                                        []string
	ConfirmationSummary                                              string
	Confirmations                                                    []string
	Hours                                                            int // how far back "done" and "not through" look
	WaitingTotal, DoneTotal, FailedTotal, AcceptTotal, ProgressTotal int
	WaitingUnknown                                                   bool // the cards waiting were not read yet: say nothing of whether any waits
	Card                                                             bool // a Lark card lists them for the user: the model need not
	LaterTotal                                                       int  // questions Agents left for a briefing: the model says how many, never lists them
	Waiting                                                          []string
	Done                                                             []string
	Failed                                                           []BriefFailed
	Accept                                                           []BriefAccept
	Progress                                                         []BriefProgress
	// Directions are the deterministic per-direction wait lists, main included. Every direction keeps all owner-wait
	// rows and folds only its non-owner tail; More says how many rows the direction link holds beyond it.
	Directions       []BriefDirection
	DisabledRoutines []BriefDisabledRoutine
	// Briefs: the open pieces of work that need the owner or changed since the last briefing, in their own words;
	// BriefsDone: those that ended since, once, with each criterion's result (#3822).
	Briefs, BriefsDone []BriefTask
	// Unshipped are the titles of the finished tasks the card asks the user to ship or leave; UnshippedTotal counts all.
	Unshipped      []string
	UnshippedTotal int
}

// BriefTask is one piece of work in the briefing, told from its brief: Date and Words are when the owner asked and
// what they wrote (Words "" when they did not ask: then By says who started it, and Goal what for); Now is where it
// stands in a line, Need what is wanted from the owner, Scope the scope changes since the last briefing, Result each
// criterion's outcome for one that ended.
type BriefTask struct {
	Date, Words, By, Goal string
	Now, Need             string
	// Decide marks a wait for the owner's decision without an explicit ask.
	Decide, Overdue bool
	Cancelled       bool
	// Parked: it is parked waiting for the owner's priority call, and this is the reason in one sentence ("" otherwise).
	Parked          string
	Scope, AlsoDone []string
	Result          []BriefCriterion
}

// BriefCriterion is one criterion's result in the briefing: met, not_met, unchecked, or dropped by scope change Change.
type BriefCriterion struct{ Criterion, State, Change string }

// BriefDirection is one direction's open-work count and deterministic wait rows. Main and leader directions alike keep
// every owner-wait row; only the non-owner tail is folded into More. Line is ready to read in the owner's language.
type BriefDirection struct {
	ID, Name, Link             string
	Owner                      bool
	Open, Active, Undispatched int
	Waits                      []BriefWait
	More                       int
}

// BriefWait is one stopped task or unanswered card. Kind is needs_user, review, question, permission, private,
// parked, capacity, orphaned, overdue or stalled. Since/Until are zero when the ledger did not record them.
type BriefWait struct {
	TodoID, InteractionID string
	Title, Kind           string
	Since                 time.Time
	Until                 time.Time
	WaitingOn, Reason     string
	Link, Line            string
}

// BriefDisabledRoutine is a disabled daily report or patrol. DisabledAt is nil for routines saved before the hub
// recorded the transition; Line says "disable time not recorded" rather than substituting LastRun.
type BriefDisabledRoutine struct {
	ID, Title, Direction, Kind string
	DisabledAt                 *time.Time
	Link, Line                 string
}

// BriefFailed is one thing that did not go through: a task whose agent did not start, a scheduled run that failed
// (Run) or was skipped (Skipped).
type BriefFailed struct {
	Title, Why   string
	Run, Skipped bool
}

// BriefAccept is a task waiting to be verified, with what it changed in the words of its "Please verify" card.
type BriefAccept struct{ Line, Changed string }

// BriefProgress is a task being worked on and its stage ("plan", "develop", "review", "merge", "deploy", "verify"; "" not known).
type BriefProgress struct{ Title, Stage string }

func RenderBriefFacts(b BriefFacts) string { return render("assistant/routine_facts", b) }

// RenderNorthStarFacts is what a leader or main conversation's daily task opens with when it has no facts of its own
// (assistant/north_star_facts): the north star's lines, ready to read.
func RenderNorthStarFacts(lines []string) string { return render("assistant/north_star_facts", lines) }

// RenderMorningRoutine and RenderEveningRoutine are the default daily tasks' prompts.
func RenderMorningRoutine() string { return render("assistant/routine_morning", nil) }
func RenderEveningRoutine() string { return render("assistant/routine_evening", nil) }

// Interject is the note on a message the user sent while the conversation was still answering
// (node/assistant_interject.go). Background: its foreground work was moved to the background for it.
type Interject struct {
	Background bool
}

// RenderInterject goes with such a message: say in one sentence, before the next tool call, what is going on, then
// answer it (#4883: six minutes of tool calls with no word to the owner). A <persona-context> block only.
func RenderInterject(v Interject) string { return render("assistant/interject", v) }

// RenderModelRetry resumes the same request after a bounded transient model failure. It adds no user bubble and never
// rewrites the original request (node/assistant_recovery.go).
func RenderModelRetry() string { return render("assistant/model_retry", nil) }

// TaskNotice tells the main conversation (or a reporting one) about one of its quiet tasks (#1731): it was done, waits for the user, was
// cut off by the model service or did not start. The assistant decides what to tell the user.
type TaskNotice struct {
	TodoID         string
	Title, Machine string
	State          string   // done | needs | interrupted | failed
	Earlier        []string // what else it went through since the last notice ("waiting on the user", "done"), oldest first
	Ask            string   // needs: what it asks
	Text           string   // what its agent said last, or why it did not start
	// Files: the files it handed over, with where each is on the conversation's computer (task_files.go, #10511); the
	// agent named them in its reply, and the manager copied them here. They are kept out of Text's clip.
	Files []TaskFile
	// RetryWith is the other launcher offered on the task card after a launcher failure.
	RetryWith string
	// Reporting: the notice goes into the conversation that opened the task (one started with report_tasks, such as
	// a Feishu /agent's, #3192), not the main conversation.
	Reporting bool
}

func RenderTaskNotice(n TaskNotice) string {
	state := n.State
	if _, ok := noticeLines[state]; !ok {
		state = "done"
	}
	text := FormatPersonaEnvelope(proto.PersonaEnvelope{
		Channel: proto.EnvelopeChannelSchedule, Kind: "task_notice", Title: n.Title, Machine: n.Machine, State: state, TodoIds: envelopeTodo(n.TodoID),
	}, render("assistant/task_notice", n))
	if n.TodoID != "" {
		return PersonaAuthoredText(text)
	}
	return text
}

// TaskFile is one file a task handed over (task_files.go, #10511), as the task notice and a supervision message list
// it: Path is where the conversation finds it (its copy, else the original). Error says why it did not come; Path is
// then where it stayed, on the Agent's computer.
type TaskFile struct {
	Name, Path, Error string
}

// TaskEnded tells a conversation that is not the main one that a task it handed out with task_plan, supervised by the
// main conversation, ended (#4669): accepted or cancelled, with the task's link (or its id without one).
type TaskEnded struct {
	ID, Title, Link string
	Verdict         string // accepted | cancelled
	Note            string
}

func RenderTaskEnded(n TaskEnded) string { return render("assistant/task_ended", n) }

// RelayRefused tells a conversation that the message it sent another with agent_send or conversation_new (Tool)
// was refused for good by that conversation (Title, ID) with a refusal Code, and is not tried again (#11393). Excerpt
// is how the message began. Language is the owner's (answerLanguage: "" Chinese, "English").
type RelayRefused struct {
	Language                       string
	Tool, ID, Title, Code, Excerpt string
}

func RenderRelayRefused(d RelayRefused) string { return render("assistant/relay_refused", d) }

// ChatReply tells a conversation that wrote into a Lark chat as the user that others wrote there since (#10777): the
// chat's name (Group: a group, else a direct chat with that person), when the conversation last wrote there (local
// "01-02 15:04"), how many new messages and who wrote the newest, whether Context also repeats messages it was told
// before (Earlier), and the messages' text, which goes in a context block as someone else's words.
type ChatReply struct {
	Language                     string // answerLanguage: "" Chinese, "English"
	Title, Sender, Sent, Context string
	Group, Earlier               bool
	Count                        int
}

func RenderChatReply(d ChatReply) string { return render("assistant/chat_reply", d) }

// AskTodoAnswer is the message to the conversation whose native question became a to-do (#1617): the user's call on it
// (Thread: said in the to-do's Lark topic), or that the to-do was closed without one (Dropped). The questions and choices
// are escaped by the caller.
type AskTodoAnswer struct {
	When      string // when it was asked, MM-DD HH:MM in the user's zone
	TodoID    string
	Questions []string
	Choices   []AskTodoChoice
	Thread    bool
	Dropped   bool
	Several   bool // more than one question was asked
	// Defaulted: nobody decided by the question's deadline (Deadline, MM-DD HH:MM) and it could be undone, so its
	// recommended options were taken by default (#3127).
	Defaulted bool
	Deadline  string
}

// AskTodoChoice is one call of the user's: the question as they wrote it ("" for a reply in the topic), the choice, why.
type AskTodoChoice struct {
	Question string
	Choice   string
	Reason   string
}

func RenderAskTodoAnswer(a AskTodoAnswer) string {
	state := "ask_answered"
	if a.Defaulted {
		state = "ask_expired"
	}
	return personaSystemInput(cardActionKind, state, render("assistant/ask_answer", a))
}

// AskLater tells a conversation how its detached question ended:
// the user's answers (Answers; Missing: some of the questions got none), that it expired (Expired: what became of
// it), that its time ran out after the user wrote in the conversation
// (Spoke: no to-do, no default), or, with none of them, that the card ended unanswered. The questions and answers
// are escaped by the caller.
type AskLater struct {
	When      string // when it was asked, MM-DD HH:MM in the user's zone
	Questions []string
	Answers   []AskTodoChoice
	Missing   bool
	Expired   string
	Spoke     bool
}

func RenderAskLater(a AskLater) string {
	meta := proto.PersonaEnvelope{Channel: proto.EnvelopeChannelSystem, Kind: "ask_later", State: "ask_closed"}
	switch {
	case len(a.Answers) != 0:
		answers := make([]string, 0, len(a.Answers))
		for _, answer := range a.Answers {
			answers = append(answers, strings.Join(strings.Fields(answer.Choice), " "))
		}
		meta.State, meta.Title = "ask_answered", clipRunes(strings.Join(answers, " · "), askAnswerCap)
	case a.Expired != "" || a.Spoke:
		meta.State = "ask_expired"
	}
	return PersonaAuthoredText(FormatPersonaEnvelope(meta, render("assistant/ask_later", a)))
}

// Supervise is a supervise message: the tasks the main conversation handed out that need it now (#3124), what waits on a
// decision first.
type Supervise struct {
	Level   string
	Entries []SuperviseEntry
	// Blocks are the entries as the message prints them, one per to-do (SuperviseBlocks); nil makes them from Entries.
	Blocks []SuperviseBlock
	// Overdue: an entry is a task past its brief's clock (#3822).
	Overdue bool
	// ParkedDue: an entry is a parked task whose time came (#3804).
	ParkedDue bool
	// ParkDecided: an entry is a task whose parking a decision of the owner's ended (#8044).
	ParkDecided bool
	// Asked: an entry is an agent's cards that came to this conversation before the user (ask); AskMinutes how long
	// they wait here before going up a rung.
	Asked      bool
	AskMinutes int
	// PushGrading: the owner's push grading switch is on: a card is never handed to the user on a timeout, and ask_escalate
	// pushes only what is urgent or cannot be undone.
	PushGrading bool
	// Inbox: an entry is new Inbox messages from other people about the task (#4293).
	Inbox bool
	// OmitRuleKinds lists signal kinds whose handling rules were already shown in the target session.
	OmitRuleKinds map[string]bool
	// Rules is set by RenderSupervise, never by a caller: the handling rule of each signal the entries carry, once, in
	// the order they first carry it (assistant/supervise_signal).
	Rules []string
	// Channels is set by RenderSupervise, never by a caller: each model channel two or more of its tasks failed on
	// with one code, so one outage reads as one line before the tasks.
	Channels []SuperviseChannel
}

// SuperviseChannelFault is a model channel and the code its turns failed with (403_quota, 400_restricted, …).
type SuperviseChannelFault struct {
	Launcher, Model, Code string
}

// SuperviseChannel is one channel fault and the tasks it hit, in the order the message lists them.
type SuperviseChannel struct {
	SuperviseChannelFault
	Todos []string
}

// superviseChannels groups the blocks' channel faults; a channel only one task failed on is left to its block.
func superviseChannels(blocks []SuperviseBlock) []SuperviseChannel {
	var out []SuperviseChannel
	for _, b := range blocks {
		for _, g := range b.Signals {
			if g.Channel == nil {
				continue
			}
			i := slices.IndexFunc(out, func(c SuperviseChannel) bool { return c.SuperviseChannelFault == *g.Channel })
			if i < 0 {
				out, i = append(out, SuperviseChannel{SuperviseChannelFault: *g.Channel}), len(out)
			}
			if !slices.Contains(out[i].Todos, b.ID) {
				out[i].Todos = append(out[i].Todos, b.ID)
			}
		}
	}
	return slices.DeleteFunc(out, func(c SuperviseChannel) bool { return len(c.Todos) < 2 })
}

// SuperviseEntry is one task in it, with what happened (Kind: review, idle, needs_you, stalled, interrupted, failed,
// started, escalated, ask, inbox…).
type SuperviseEntry struct {
	Facts           *ReviewFacts
	OmitRule        bool
	FaultKind       string
	ID, Title, Kind string
	SpecChange      *SpecChange
	SpecFromTodo    bool
	Detail          string               // why: the judge's reason, the step it is stuck on, the model service's error, why it did not start
	Repeats         int                  // check_due: how many acknowledged check_due notices just before it had the same note and facts (digestfmt); main reads one line
	Minutes         int                  // how long it has waited (needs_you), not moved (stalled) or not progressed (no_progress)
	Calls, Waits    int                  // no_progress: the tool calls the hub saw since the last progress, and how many were waits or repeats
	Ask             string               // needs_you: what it asks
	Recommend       string               // escalated: the option the leader recommends
	LeaderGone      bool                 // decide: its task leader agent cannot be reached, so the supervisor takes the task over
	DoneWhen        []string             // what done means (Criteria is the same with the ledger's readings; this one is used when it is empty)
	Criteria        []SuperviseCriterion // done_when with each one's state, evidence and who recorded it
	Round           int                  // reworks so far
	Machine         string               // where its agent runs (a name)
	Session         string               // its agent's session id (short)
	Last            string               // what its agent said last
	LastWhole       bool                 // Last is all of it, not the first words a session list shows
	LastLink        string               // the page of that reply ("" when it could not be read)
	Link            string               // the task's page
	Quiet           bool                 // the user was not pushed about it
	Orphan          string               // orphaned: why nobody works on it (error, closed, offline)
	Review          *SuperviseReviewed   // review: what the independent reviewer found (#2173), nil when none ran
	// report: what its agent reported (progress, question, blocked, done), its words and evidence.
	Report   string
	Said     string
	Evidence []string
	// Files: the files its agent handed over, with where each is on this conversation's computer (task_files.go,
	// #10511). The manager copied them here when the agent's turn ended; they are kept out of Last's clip.
	Files []TaskFile
	// RetryWith lists launchers the owner can select on the task card after a launcher failure.
	RetryWith []string
	// Channel: the model channel a worker_fault's turn failed on with a channel-wide code (supervision.StampChannel).
	Channel *SuperviseChannelFault
	// ask: the cards waiting, and the task's decisions in effect (prompts/todo/decisions.md, rendered), which
	// parked_due and park_decided carry too; escalated: the cards a leader gave the user.
	Asks      []SuperviseAsk
	Decisions string
	// parked_due: what the task was parked for; park_decided: what it was parked for again before the message went.
	Parked *SuperviseParked
	// From the task's brief (#3822): Asked is the owner's message that led to the work (clipped) and AskedAt its day;
	// Started says who started it when it was not the owner.
	// (assistant, leader, routine, hub) and StartedWhy the reason given.
	Asked, AskedAt, Started, StartedWhy string
	// inbox: the Inbox item the new messages came in, the newest when several did.
	Inbox *SuperviseInbox
	// TodoReady: an open, unstarted dependent to-do whose after prerequisites are all satisfied, or one of which was
	// cancelled or deleted (#12606).
	TodoReady *SuperviseTodoReady
	// ParentCloseout: localized closeout guidance when all part_of children of an open parent to-do are done (#13100).
	ParentCloseout string
	// Own: in a supervisor Agent's message (agents/worker_supervise), the entry is about its own to-do, not a worker's.
	Own bool
	// Terminals: the interactive commands (`personad tty-exec`) its Agents run that wait for the user, with the link to
	// each one's terminal. Only what the command and the node say of it; nothing typed into it.
	Terminals []SuperviseTerminal
	// Look: check_due: what moved on the task since its supervisor's last look; nil when none is recorded.
	Look *SuperviseLook
	// Fresh: a closeout's fresh_required criteria and what Main's acceptance must send for each.
	Fresh []SuperviseFresh
	// Standings: where each to-do stands that its lost supervisor Agent gives back.
	Standings []SupervisedTodo
}

// SuperviseLook is what moved on a task since its supervisor last looked at it.
type SuperviseLook struct {
	Since             string // how long ago that look was
	Entries           int    // verified new worker transcript entries
	EntriesIncomplete bool   // one or more workers had no verifiable count
	Tokens            int    // output tokens they wrote meanwhile
	Active            string // how long ago a worker last moved ("": not known)
	Moved             []int  // the criteria (1-based) whose reading was recorded since
}

// SuperviseFresh is fresh_required criterion number N of a closeout: for Minutes more minutes Main's accept takes the
// supervisor's probe over; at 0 the acceptance must carry a new probe for it.
type SuperviseFresh struct {
	N, Minutes int
}

// SuperviseTerminal is one interactive command waiting for the user in its own terminal.
type SuperviseTerminal struct {
	Title, Hint, Machine, Session string
	Waiting                       bool   // a prompt is on its screen now
	URL                           string // its terminal on the web app (the full address when the hub has a public_url)
}

// SpecChange points a supervisor to the latest specification after a natural wake.
type SpecChange struct {
	TodoID        string
	Seen, Current int
}

func RenderSpecReviewRetry(todoID string) string {
	return strings.TrimSpace(render("assistant/spec_review_retry", struct{ TodoID string }{todoID}))
}

// SuperviseTodoReady describes an open, unstarted to-do whose prerequisites are satisfied, or ended without a result.
type SuperviseTodoReady struct {
	PartOf    string                  // parent request to-do id (when set)
	Notes     string                  // saved notes / launch instructions on the ready to-do
	Satisfied []SupervisePrerequisite // satisfied prerequisites
	Ended     []SupervisePrerequisite // prerequisites that ended without their result: it cannot start on its own
}

// SupervisePrerequisite is one after prerequisite carried on a todo_ready wake.
type SupervisePrerequisite struct {
	ID    string
	Title string
	State string // how an ended one ended: "cancelled" or "deleted"
}

// SuperviseInbox is the Inbox item an inbox entry names (#4293): its id, title (the chat's name or the mail's subject),
// who wrote the newest message, a one-line preview, and how many messages from other people came in about the task
// since its supervisor last heard (the newest item's, and any other item's linked to the same task meanwhile).
type SuperviseInbox struct {
	Item, Title, Sender, Preview string
	Count                        int
	// URL is a GitHub PR's or issue's address; ToAgent is "sent" once the item reached the task's agent (#7346),
	// "unhandled" when its bounded retry failed, "" when only the supervisor is told.
	URL, ToAgent    string
	AfterAcceptance bool // new feedback on a still-open PR of an accepted task
}

// SuperviseParked is what a task was parked for (task_review parked), as its parked_due entry repeats it: the reason,
// what kind of thing it waits on, until when (local), how many times in a row it was parked with no agent turn in
// between, and how many more times it can be.
type SuperviseParked struct {
	Reason, WaitingOn, Until string
	Count, Left              int
}

// SuperviseAsk is one card of a task's agent on its way to the user: its interaction id, kind (question, permission,
// plan), the agent's machine (a name) and short session id, what it asks, and whether the rung below did not handle it in time.
type SuperviseAsk struct {
	ID, Kind, Machine, Session, Text string
	Raised                           bool
	// Reminded: low-distraction mode kept the card from the user when its time ran out, and gives it to its supervisor once more.
	Reminded bool
}

// RenderSupervise is the message to a conversation.
func RenderSupervise(s Supervise) string {
	if s.Blocks == nil {
		s.Blocks = SuperviseBlocks(s.Entries, SuperviseForMain)
	}
	s.Rules, s.Channels = superviseRules(s.Blocks, s.OmitRuleKinds), superviseChannels(s.Blocks)
	body := render("assistant/supervise", s)
	if len(s.Rules) == 0 {
		body = strings.TrimRight(body, "\n")
	}
	return renderSupervisionEnvelope("supervise", s.Level, s.Blocks, body)
}

// superviseRules are the handling rules of the blocks' signals, each once (two signals that share a rule give it
// once), in the order the blocks first carry them; a signal without a rule or listed in omit gives none. The rule for
// replies goes where the link to one does.
func superviseRules(blocks []SuperviseBlock, omit map[string]bool) []string {
	var out []string
	linked := slices.ContainsFunc(blocks, func(b SuperviseBlock) bool { return b.LinksReply })
	for _, b := range blocks {
		for _, g := range b.Signals {
			if g.OmitRule || omit[g.Kind] {
				continue
			}
			if rule := SuperviseRule(g.Kind); rule != "" && !slices.Contains(out, rule) {
				out = append(out, rule)
			}
		}
	}
	if linked {
		out = append(out, SuperviseRule("reply_link"))
	}
	return out
}

// SuperviseRule is the handling rule a supervision message carries for signal kind, as one "- `kind`: …" line; ""
// for a signal whose entry says all there is to do.
func SuperviseRule(kind string) string {
	return strings.TrimSpace(render("assistant/supervise_signal", struct{ Kind string }{kind}))
}

// AgyUnlinked is the supervisor's word on a task whose agy Agents run in terminal panes not linked to their agy
// conversations, so their replies could not be read (#13456): each pane, and the agy conversations on its computer
// that may hold its reply, newest first.
type AgyUnlinked struct {
	Language string
	Panes    []AgyUnlinkedPane
}

// AgyUnlinkedPane is one such pane (its machine's name and session id) and the candidate conversations.
type AgyUnlinkedPane struct {
	Machine, Session string
	Candidates       []AgyUnlinkedCandidate
}

// AgyUnlinkedCandidate is a conversation that may hold a pane's reply: its machine's name, session id and title.
type AgyUnlinkedCandidate struct {
	Machine, Session, Title string
}

func RenderAgyUnlinked(p AgyUnlinked) string { return render("assistant/agy_unlinked", p) }

// SuperviseReviewed is the independent review of a task waiting for review: State clean (nothing blocking), blocking
// (blocking findings left once the rework rounds ran out) or failed (Error says why), its counts and report.
type SuperviseReviewed struct {
	State           string
	Count, Blocking int
	Findings, Error string
}

// RenderOrphanedLeaderWorkersAccepted describes completed workers in the supervision signal.
func RenderOrphanedLeaderWorkersAccepted(count int) string {
	return render("assistant/orphaned_leader_workers_accepted", count)
}

// SuperviseRework is what a task's agent is sent when its supervisor sends the work back.
type SuperviseRework struct {
	Round  int
	Checks []SuperviseCheck
	Note   string
}

type SuperviseCheck struct {
	Criterion, Evidence string
	Met                 bool
}

func RenderSuperviseRework(r SuperviseRework) string { return render("assistant/supervise_rework", r) }

type ReworkQuestion struct {
	Task, Gaps, Earlier, Question string
	Round, More                   int
}

func RenderReworkQuestion(q ReworkQuestion) string { return render("assistant/rework_question", q) }

func RenderReworkHint(names []string) string { return " " + render("assistant/rework_hint", names) }

// RenderTaskScopeChanged is the message an Agent gets when its supervisor changes what done means: the whole list as
// it is now, as RenderTaskDoneWhen words it (agents/scope_changed).
func RenderTaskScopeChanged(criteria []string) string {
	return render("agents/scope_changed", struct{ Criteria string }{RenderTaskDoneWhen(criteria)})
}

// RenderTaskDoneWhen is what follows a supervised task's prompt: what done means, and that the agent shows it.
func RenderTaskDoneWhen(criteria []string) string {
	return render("assistant/task_done_when", struct{ Criteria []string }{criteria})
}

// RenderTaskGoal recognizes objectives written by earlier Persona task starts.
func RenderTaskGoal(criteria []string) string {
	return strings.TrimSpace(render("assistant/task_goal", struct{ Criteria []string }{criteria}))
}

// Relay is a message one assistant conversation sends another (agent_send / conversation_new): what was
// written, behind a note saying where it comes from and how many hops it is from the user's own message.
type Relay struct {
	FromID, FromTitle string
	Tool              string // agent_send | conversation_new
	Hop, MaxHops      int
	Text              string
	// Quote: the owner's own message the sender carried, as the hub verified it (#3822); nil sends none.
	Quote *RelayQuote
}

// RelayQuote is the owner's message a relay carries: its id, when and in which conversation they wrote it, the
// conversations that passed it on after that one (oldest first), and the text verbatim.
type RelayQuote struct {
	Part                 bool // the text is an excerpt from the source message
	ID, At, Conversation string
	Via                  []string
	Text                 string
}

// RenderRelay is the message the other conversation gets (assistant/relay).
func RenderRelay(r Relay) string { return render("assistant/relay", r) }

// RenderRefused is passed into a running Codex turn when a tool call was refused (assistant/refused).
func RenderRefused(reason string) string { return render("assistant/refused", reason) }

// RuntimeGate maps a gated CLI command to an installed Persona tool.
type RuntimeGate struct {
	Command, Tool string
}

func RenderRuntimeInstructions(gates []RuntimeGate) string {
	if len(gates) == 0 {
		return ""
	}
	return render("assistant/runtime_instructions", gates)
}

// RenderCodexInstructions points Codex at its shared memory and native question tool.
func RenderCodexInstructions(memoryDir string) string {
	return render("assistant/codex_instructions", memoryDir)
}

// TaskAttachments ends a message to an agent with the files and pictures the user gave the assistant for it (#2437):
// where they are on the agent's computer (Copied: copied there from the assistant's), and those that could not come.
// Pictures go last, in the <attached_images> block a picture sent straight to an agent ends with (node/send.go), so
// the apps draw them as they do those.
type TaskAttachments struct {
	Files, Missing, Pictures []string
	Copied                   bool
}

func RenderTaskAttachments(a TaskAttachments) string {
	return strings.TrimRight(render("assistant/task_attachments", a), "\n")
}

// RenderSideConversation marks a separate request for an Agent assigned to a task.
func RenderSideConversation(text string) string {
	return render("assistant/side_conversation", text)
}

// MainHandoff is the first message of a new main conversation: what the old one left (its last compaction summary,
// the messages after it), behind a note, then what the user wrote.
type MainHandoff struct {
	FromID  string
	Until   string // when the old one was archived, in the user's words
	Summary string
	Recent  []HandoffTurn
	Text    string
}

// HandoffTurn is one message of the old conversation: Role user or assistant.
type HandoffTurn struct {
	Role string
	Text string
}

// RenderMainHandoff is assistant/main_handoff.
func RenderMainHandoff(h MainHandoff) string { return render("assistant/main_handoff", h) }

// RenderSessionHandoff renders background for a fresh side conversation or Agent.
func RenderSessionHandoff(summary string, recent []HandoffTurn) string {
	return render("assistant/session_handoff", struct {
		Summary string
		Recent  []HandoffTurn
	}{summary, recent})
}

// WorkspaceMention is what the assistant gets for a workspace the user @-mentioned (assistant/workspace_mention,
// #5594): where it is and the agents that worked there lately. It replaces the
// client's <persona-context kind="workspace"> block in the message.
type WorkspaceMention struct {
	Title, Machine, MachineName, Cwd, Branch string
	Online                                   bool
	Sessions                                 []WorkspaceSession
}

// WorkspaceSession is an agent that worked in the workspace's directory: Cwd only when it is a folder under it.
type WorkspaceSession struct {
	Title, Agent, Status, When, ID, Cwd string
}

func RenderWorkspaceMention(w WorkspaceMention) string {
	return render("assistant/workspace_mention", w)
}

// SegmentHandoff continues the same logical conversation on a new engine.
type SegmentHandoff struct {
	Language string
	Summary  string
	Recent   []HandoffTurn
	Text     string
	Partial  bool
}

func RenderSegmentHandoff(h SegmentHandoff) string { return render("assistant/segment_handoff", h) }

// RenderSegmentSummary accepts the established language display names as well as BCP 47 codes.
// Empty and Chinese retain the original default bytes; English is the other supported branch.
func RenderSegmentSummary(language string) string {
	return render("assistant/segment_summary", struct{ Language string }{Language: language})
}

type OwnerInputFence struct {
	Text           string
	Owner, Blocked bool
}

func RenderOwnerInputFence(d OwnerInputFence) string { return render("assistant/owner_input_fence", d) }
func RenderInteractionAlreadyAnswered(d OwnerInputFence) string {
	return render("assistant/interaction_already_answered", d)
}

func RenderWorkerQuestionAuthority(waitingOnOwner, forwardedToMain bool) string {
	return render("assistant/worker_question_authority", struct{ Owner, ForwardedToMain bool }{waitingOnOwner, forwardedToMain})
}

// RenderNameSetting says what a name's persona_settings key is: the owner's (assistant.owner_name), else the
// assistant's own (assistant.name).
func RenderNameSetting(owner bool) string {
	return render("assistant/setting_name", struct{ Owner bool }{owner})
}
