package prompts

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// RenderAgentSearchPartial tells the model how to refine a bounded history search.
func RenderAgentSearchPartial() string { return render("agents/search_partial", nil) }

// RenderPlanMode tells an Agent whose tools cannot change anything to answer with a plan.
func RenderPlanMode() string { return render("agents/plan_mode", nil) }

// RenderReadonlyTaskPlanExit keeps a read-only task from requesting writable implementation approval.
func RenderReadonlyTaskPlanExit() string { return render("agents/readonly_plan_exit", nil) }

// RenderPlanFirstTaskConstraint carries a task's self-planning requirement in its first prompt, for launches whose
// thinking-effort setting the underlying model does not act on: the prompt is the only lever there.
func RenderPlanFirstTaskConstraint() string { return render("agents/plan_first_task", nil) }

// AgentWake is what the hub sends an agent whose wait should be over (agents/wake).
type AgentWake struct {
	Language  string // Native language name; empty preserves the legacy Chinese text.
	Attempt   int
	Wait      string
	Then      string
	Agent     string // the agent it waited for, when it is that one stopping that wakes it
	AgentLine string // what that agent said last
	Approved  string // the risky step the user already said yes to, once the wait is over ("" when none)
}

func RenderAgentWake(w AgentWake) string {
	// JSON escapes tags and newlines in the wait, keeping the marker on one line.
	marker, err := json.Marshal(wakeMetadata{Title: w.Wait})
	if err != nil {
		panic(err)
	}
	return render("agents/wake", struct {
		AgentWake
		Marker string
	}{w, string(marker)})
}

// RenderAgentLimitContinue renders the historical quota continuation for transcript compatibility tests.
func RenderAgentLimitContinue(language string) string {
	return render("agents/limit_continue", struct{ Language string }{language})
}

// AgentAnswer is the user's answers to the hub's decision card, sent on to the agent (agents/answer).
type AgentAnswer struct {
	Language string // Owner language; empty preserves legacy Chinese bytes.
	Items    []AgentAnswerItem
	// ByAssistant: the assistant answered for the user, Reason says why.
	ByAssistant bool
	Reason      string
}

type AgentAnswerItem struct {
	Question, Answer string
}

func RenderAgentAnswer(a AgentAnswer) string {
	return personaSystemInput(cardActionKind, "ask_answered", render("agents/answer", a))
}

// AgentAuthRelayed tells an agent an extension authorized the link it stopped at with the user's account
// (agents/auth_relayed).
type AgentAuthRelayed struct {
	Language string // Owner language; empty preserves legacy Chinese bytes.
	App      string // the app, as the authorization page names it; "" when it was not read
}

func RenderAgentAuthRelayed(a AgentAuthRelayed) string { return render("agents/auth_relayed", a) }

// RenderReportDecisions is what a report to the supervisor says of the decisions its Agent made on its to-do
// (agents/report_decisions).
func RenderReportDecisions(decisions []string) string {
	return render("agents/report_decisions", decisions)
}

// A2AMessage is a message from one Agent session to a peer as the peer reads it (agents/a2a_message): in an a2a
// envelope that names the sender and says how to answer it.
type A2AMessage struct {
	ID                      string // the delivery id, which the envelope carries
	Title, Machine, Session string // the sending session
	Text                    string
	Scope, Deliverable      string
	// Terminal: the recipient answers from a terminal through its node's program, Executable, encoded as a JSON string,
	// never shell code (as TaskHandoff's, #13893): `personad` is not always on such an Agent's PATH, and stands in only
	// when the node names no program. Otherwise it has the a2a_send tool.
	Terminal   bool
	Executable string
}

// RenderA2AMessage is m as its recipient receives it: one short peer note and the sender's text. Callers that
// relay the message wrap it in a single message_source context block rather than a second envelope.
func RenderA2AMessage(m A2AMessage) string {
	return render("agents/a2a_message", m)
}

// PeerMessageWords is the sender's words of a peer Agent's message (RenderA2AMessage): what follows the peer note
// (and, in older transcripts, its a2a envelope). ok is false for any other text or owner-authored quote.
func PeerMessageWords(text string) (words string, ok bool) {
	if UserAuthoredContext(text) {
		return "", false
	}
	body := injectedBody(text)
	if meta, inner, hasEnv := ParsePersonaEnvelope(body); hasEnv {
		if meta.Channel != proto.EnvelopeChannelA2a || !strings.HasPrefix(inner, "(Persona: ") {
			return "", false
		}
		body = inner
	} else if !strings.HasPrefix(body, "(Persona: peer message from ") {
		return "", false
	}
	note, words, ok := strings.Cut(body, "\n\n")
	if !ok || strings.Contains(note, "\n") || !strings.HasSuffix(note, ")") {
		return "", false
	}
	if words = strings.TrimSpace(words); words == "" {
		return "", false
	}
	return words, true
}

// A2AUndelivered is Persona's notice to the sender of an A2A message that will not be delivered
// (agents/a2a_undelivered): to whom, why, and how the message began. Start: it was the first message of an Agent
// a2a_create started.
type A2AUndelivered struct {
	Title, Machine, Session string
	Why, Text               string
	Start, Pending          bool
}

func RenderA2AUndelivered(n A2AUndelivered) string {
	n.Why = strings.TrimRight(strings.TrimSpace(n.Why), ".")
	return render("agents/a2a_undelivered", n)
}

// TaskSuccessor points a replacement Agent to the durable record of the task it is taking over.
type TaskSuccessor struct {
	Todo, Title, Notes, Brief                       string
	Previous, PreviousID, LastReply, Worktree, Text string
	Earlier                                         string // not the same task: the record is of this to-do, whose Agent cannot do the new one
	Follows, FollowsTitle, FollowsAgent             string // an earlier to-do on the same subject, and the session of its Agent
	Criteria                                        []string
	Lead                                            bool // it supervises the task: it reads the record with todo_get, a worker has a2a_read
}

func RenderTaskSuccessor(t TaskSuccessor) string { return render("agents/task_successor", t) }

// RenderTaskContinuation adds the current notes to a new assignment on an existing to-do.
func RenderTaskContinuation(prompt, notes string) string {
	return render("agents/task_continuation", struct{ Prompt, Notes string }{prompt, notes})
}

// TaskNext starts new task Todo in an Agent that finished Last at Since. Cwd is where it works when not where it runs.
type TaskNext struct{ Todo, Last, Since, Cwd string }

func RenderTaskNext(t TaskNext) string { return render("agents/task_next", t) }

// TaskLeader is the model-only role for a supervisor Agent.
type TaskLeader struct {
	Language string
	CanPlan  bool
}

func RenderTaskLeader(d TaskLeader) string { return render("agents/task_leader", d) }

// TaskReviewCloseout is what a supervisor Agent hears of its acceptance of to-do ID: Closed by it, else verified for Main
// to close and why (none: the to-do is the Agent's own, or stands alone). Again: it was verified before.
type TaskReviewCloseout struct {
	ID            string
	Closed, Again bool
	Owner         bool
}

// RenderTaskReviewCloseout is the supervisor Agent's receipt after an acceptance (agents/task_review_closeout).
func RenderTaskReviewCloseout(c TaskReviewCloseout) string {
	return render("agents/task_review_closeout", c)
}

// TaskSupervisorAttached is the note of a supervisor Agent the hub attached to a request already under way.
type TaskSupervisorAttached struct {
	Todos          []SupervisedTodo // the to-dos it supervises now
	CanPlan        bool
	HasMachineExec bool
}

// SupervisedTodo is one to-do whose supervision changes hands, and where it stands (shared/standing): what the
// supervisor before was told and did not rule on is not told again.
type SupervisedTodo struct {
	ID, Title, Machine string
	Criteria           []string
	State              string // one of the Stands constants, "" for a to-do its Agent works on
	Since, Check, On   string // since when, the next check, and what the state is about: a report, an error, what it waits for
	Round, Asks        int    // how often it was sent back, and how many questions of its Agent's are unanswered
	Asked              string // what its supervisor asked the main conversation and got no answer to
}

// Where a to-do whose supervision changes hands can stand.
const (
	StandsNotStarted = "not_started"
	StandsPlanned    = "planned"
	StandsDelivered  = "delivered"
	StandsReported   = "reported"
	StandsStopped    = "stopped"
	StandsRework     = "rework"
	StandsParked     = "parked"
	StandsVerified   = "verified"
)

// TaskMember is the brief of an Agent that joins a to-do others work on: the to-do's goal and the member's own part.
type TaskMember struct {
	ID, Title, Goal, Part string
	Expect                int // minutes; 0: the to-do's
	Criteria              []MemberCriterion
}

// MemberCriterion is one criterion of the to-do a member answers for, with its number among the to-do's.
type MemberCriterion struct {
	Number int
	Text   string
}

// RenderTaskMember is what a joining member is told first, before its prompt (agents/task_member).
func RenderTaskMember(m TaskMember) string { return render("agents/task_member", m) }

// RenderTaskSupervisorAttached is the first message of a supervisor Agent the hub attached (agents/task_supervisor_attached).
func RenderTaskSupervisorAttached(d TaskSupervisorAttached) string {
	return render("agents/task_supervisor_attached", d)
}

// RenderTaskWorker is the model-only role for an Agent working on a to-do. It names no language to reply in: the
// task's words and the Agent's own settings decide that.
func RenderTaskWorker() string { return render("agents/task_worker", nil) }

// WithConversationRole prepends model-only rules without changing the text of the assignment.
func WithConversationRole(prompt, rules string) string {
	if rules == "" {
		return prompt
	}
	return render("agents/conversation_role", struct{ Rules string }{rules}) + "\n\n" + prompt
}

// TaskHandoff describes the scoped entries the assignment's actual launcher can use.
type TaskHandoff struct {
	MCP        bool   // the selected launcher has the existing scoped Persona MCP tools
	Executable string // a verified node executable, encoded as a JSON string, never shell code
}

// Terminal: the entry rendered is the terminal one (`personad tool` through the verified Executable), not the MCP
// tools, which win when both are known (agents/task_handoff).
func (h TaskHandoff) Terminal() bool { return !h.MCP && h.Executable != "" }

func RenderTaskHandoff(h TaskHandoff) string { return render("agents/task_handoff", h) }

// RenderWorkerSupervise is the supervision message a to-do's supervisor Agent (a task leader) gets about its workers and
// its own to-do (agents/worker_supervise, assistant/task_leader.go): what each of its tasks needs, from the same entries
// a conversation's message lists, with each signal's handling rule once.
func RenderWorkerSupervise(entries []SuperviseEntry) string {
	return RenderWorkerSuperviseIn(entries, "")
}

// RenderWorkerSuperviseIn renders RenderWorkerSupervise with the owner's reply language anchor.
func RenderWorkerSuperviseIn(entries []SuperviseEntry, language string) string {
	return RenderWorkerSuperviseBlocksIn(SuperviseBlocks(entries, SuperviseForLeader), language)
}

// RenderWorkerSuperviseBlocksIn is that message from blocks (assistant/digestfmt), with the owner's reply language
// anchor.
func RenderWorkerSuperviseBlocksIn(blocks []SuperviseBlock, language string) string {
	var rules []string
	for _, b := range blocks {
		for _, g := range b.Signals {
			if g.OmitRule {
				continue
			}
			rule := strings.TrimSpace(render("agents/worker_supervise_signal", g))
			if rule != "" && !slices.Contains(rules, rule) {
				rules = append(rules, rule)
			}
		}
	}
	body := render("agents/worker_supervise", struct {
		Blocks   []SuperviseBlock
		Rules    []string // each signal's handling rule, once (agents/worker_supervise_signal), as superviseRules does
		Language string
	}{blocks, rules, language})
	return PersonaAuthoredText(renderSupervisionEnvelope("worker_supervise", "triage", blocks, body))
}

// InputReceiptNote renders the sender's interpretation of a native receipt.
func InputReceiptNote(receipt proto.InputReceipt) string {
	return render("agents/input_receipt", receipt)
}

// RenderReadScope supplies the range and evidence rules for tasks without a criteria block.
func RenderReadScope() string { return render("shared/read_scope", nil) }

// RenderTaskReviewCancelled describes cancellation of work in a reusable session.
func RenderTaskReviewCancelled(id, title string) string {
	return render("agents/task_review_cancelled", struct{ ID, Title string }{id, title})
}

// RenderTaskReviewReuse says how what follows accepted to-do id goes to the Agent that did it.
func RenderTaskReviewReuse(id string) string { return " " + render("agents/task_review_reuse", id) }

func RenderFreeAgentsHeading() string { return render("agents/free_agents_heading", nil) }

// RenderReplyCorrection addresses simulated input left in the native model history.
func RenderReplyCorrection() string { return render("agents/reply_correction", nil) }
