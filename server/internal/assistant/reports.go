package assistant

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/todo"
	"github.com/shannon0321/jarvis/server/internal/pgjson"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Task reports in Feishu (#2768): the user reads the bot's chat, not the app, so how the
// main conversation's tasks go — done, waiting for the user, cut off, did not start, closed by the judge — is told
// there by the bot itself (no lark-cli, nothing to approve per message). Changes within reportDelay are one card:
// what needs the user's decision on top (each with its own answerable card below it), then each task with its stage
// (plan → develop → review → merge → deploy → verified), a line of what happened and links to its page, its PR and its agent.
// That is the card with report_steps on; off (the default) only goal-level changes go out (#3218, below).
// The bot's reports switch turns it off (on by default). With only_conclusions on (#1226) the card carries only how tasks
// ended (closed, did not start): a finished turn, waiting and interrupted stay in the task list and the briefing, and a
// decision waiting still gets its own answerable card. A supervised task's review sends its conclusion card instead (conclusion.go).

// Goal-level reports (#3218): by default the card is not a log of the work. A finished turn, an interruption, a closing
// by the judge and the stage moving on are execution steps and are not pushed; what is pushed is a change of the task's
// goal: reached (the conclusion card, conclusion.go, or the "Please verify" card of deployed work), waiting on the owner
// (the decision's own answerable card) and stuck (it did not start, or its turns were cut off reportStuckAfter times in a
// row). A stuck task's card says the goal, where it is now and one line of evidence with a link: no agent's words, no
// stage bar. The bot's report_steps switch brings back the card as it was.

// reportStuckAfter is how many interrupted turns in a row, with no finished one between, make a task stuck.
const reportStuckAfter = 3

// reportDelay is how long a change waits for others before the card goes out (reportBook.delay overrides it).
const reportDelay = time.Minute

// reportRetryDelay is how long a batch Feishu could not take waits before it is sent again (reportBook.retry
// overrides it). reportMaxRetries caps the retries after the first attempt: then the batch is given up and logged,
// so a dead transport cannot pin the queue (and terminal reports) forever.
const (
	// reportCardMaxBytes/Elements bound one card; each item's real marshaled JSON is measured against them.
	reportFallbackMax = 1500 // runes of a card's rich-text fallback (PostMarkdown clips neither)
)

// Report states, in the order a card lists them after the decisions.
const (
	reportNeeds       = "needs"
	reportFailed      = "failed"
	reportInterrupted = "interrupted"
	reportDone        = "done"
	reportClosed      = "closed"
)

var stageIndex = todo.StageIndex

// reportedWork is what an Agent's report states of its work beyond its words (report_to_supervisor): how far its change
// shipped (Delivery: one of deliveryStates, or "" when it did not say), the pull or merge request it delivered (PR) and
// the absolute paths of the files it hands over (Files).
type reportedWork struct {
	Delivery string
	PR       string
	Files    []string
}

// reportedPR: pr is the URL of one pull or merge request, as a report's pr names it.
func reportedPR(pr string) bool { return pr != "" && prLink.FindString(pr) == pr }

// advanceReported moves task t's stage, PR and delivery as its Agent's report states them, and reports whether the
// work is out (deployed). A report that states neither leaves them as they are: no reply's words are read.
func (s *Service) advanceReported(ctx context.Context, t Todo, w reportedWork) bool {
	if w.Delivery == "" && w.PR == "" {
		return false
	}
	stage := deliveryStage(w.Delivery)
	if w.PR != "" && stageIndex(stage) < stageIndex("review") {
		stage = "review"
	}
	if w.Delivery == deliveryPR || w.Delivery == deliveryMerged {
		s.restage(ctx, t.ID, func(st *todoStage) { st.Change = true }) // a held delivery is evidence of code work
	}
	if w.Delivery != "" {
		s.setTaskDelivery(ctx, t.ID, TodoDelivery{State: w.Delivery, At: time.Now().UTC()})
	}
	if stage != "" || w.PR != "" {
		s.setTaskStage(ctx, t.ID, stage, w.PR)
	}
	return stageIndex(stage) >= stageIndex("deploy")
}

type reportItem struct {
	todo    string
	state   string
	machine string // a name
	session [2]string
	text    string
	ix      *proto.Interaction
	at      time.Time
	tries   int  // sends already attempted for this change (0: the first send is pending)
	cuts    int  // interrupted turns in a row so far, this one included (interrupted only)
	cutOff  bool // these cuts make the task stuck: the one reaching reportStuckAfter, or a later one replacing it unsent
}

type reportBook struct {
	stageWriting sync.Mutex // serialize stage/delivery storage through todo publication
	mu           sync.Mutex
	sending      sync.Mutex             // serializes sendReports: a later timer must not take a batch while a post is still in flight
	pending      map[string]*reportItem // by todo id: the latest change of each
	timer        *time.Timer
	stages       map[string]todoStage // only when the service has no store
	delay        time.Duration        // 0: reportDelay (the tests' is shorter)
	retry        time.Duration        // 0: reportRetryDelay (the tests' is shorter)
	cuts         map[string]int       // by todo id: interrupted turns in a row (a finished or closed one resets it)
}

type todoStage struct {
	Stage string `json:"stage"`
	Kind  string `json:"stage_kind,omitempty"`
	// Change records evidence of code delivery when a PR URL is unavailable.
	Change   bool          `json:"change,omitempty"`
	PR       string        `json:"pr,omitempty"`
	PRs      []string      `json:"prs,omitempty"`       // the PRs named before PR, newest last, at most stagePRsKept (#6507)
	Delivery *TodoDelivery `json:"delivery,omitempty"`  // delivery.go
	Verified bool          `json:"verified,omitempty"`  // explicit acceptance outranks the reported delivery
	Check    *TodoCheck    `json:"check,omitempty"`     // task_check.go
	PRStatus *TodoPRStatus `json:"pr_status,omitempty"` // Observed forge facts, not a task state.
	// EarlierPRStatus: the same facts for the PRs in PRs, by URL (#7935): work that spans several PRs waits for merge
	// while any of them is open, not only the last one named.
	EarlierPRStatus map[string]TodoPRStatus `json:"prs_status,omitempty"`
}

type TodoPRStatus = todo.TodoPRStatus

func (st todoStage) otherPRFacts() []TodoPRStatus {
	var out []TodoPRStatus
	for i := len(st.PRs) - 1; i >= 0; i-- {
		if f, ok := st.EarlierPRStatus[st.PRs[i]]; ok && st.PRs[i] != st.PR {
			out = append(out, f)
		}
	}
	return out
}

const reportStagesKey = "assistant.todo_stages"

// empty: st keeps nothing (its row can go).
func keptPRs(prs []string, pr string) []string {
	out := append(slices.DeleteFunc(slices.Clone(prs), func(p string) bool { return p == pr }), pr)
	return out[max(0, len(out)-stagePRsKept):]
}

func (st todoStage) empty() bool {
	return st.Stage == "" && st.Kind == "" && !st.Change && st.PR == "" && len(st.PRs) == 0 && st.Delivery == nil &&
		!st.Verified && st.Check == nil && st.PRStatus == nil && len(st.EarlierPRStatus) == 0
}

// stagePRsKept bounds a task's earlier PRs (todoStage.PRs).
const stagePRsKept = 20

// taskReport notes a change of task t for the next card. ix: what it asks (needs).
func (s *Service) taskReport(t Todo, state, machine string, session [2]string, text string, ix *proto.Interaction) {
	if t.Origin == "" || s.isLeaderRef(t.Origin) { // a task leader's worker is no task of the owner's chat (task_leader.go)
		return
	}
	b := &s.reports
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pending == nil {
		b.pending = map[string]*reportItem{}
	}
	it := &reportItem{todo: t.ID, state: state, machine: machine, session: session, text: text, ix: ix, at: time.Now()}
	switch state {
	case reportInterrupted:
		if b.cuts == nil {
			b.cuts = map[string]int{}
		}
		b.cuts[t.ID]++
		it.cuts = b.cuts[t.ID]
		prev := b.pending[t.ID]
		it.cutOff = it.cuts == reportStuckAfter || prev != nil && prev.cutOff // a stuck card still unsent is not lost
	case reportDone, reportClosed:
		delete(b.cuts, t.ID)
	}
	b.pending[t.ID] = it
	if b.timer == nil {
		d := b.delay
		if d <= 0 {
			d = reportDelay
		}
		b.timer = time.AfterFunc(d, s.sendReports)
	}
}

// setTaskStage moves task id to stage (never back) with its PR, kept in the store and on the todo.
func (s *Service) setTaskStage(ctx context.Context, id, stage, pr string) {
	s.setTaskStageKind(ctx, id, stage, pr, "", false)
}

func (s *Service) setTaskStageKind(ctx context.Context, id, stage, pr, kind string, verified bool) {
	if pr != "" {
		if err := s.importReportedLinks(ctx, id, []string{pr}, "", nil); err != nil {
			s.logf("task %s: repository link not saved: %v", id, err)
		}
	}
	s.setTaskStageOn(ctx, id, stage, pr, kind, verified, "")
}

// setTaskStageOn is setTaskStageKind, and when onPR is set it does nothing unless, under the stage lock, the open to-do
// and its stage still name that PR: an observation of a PR that was replaced meanwhile moves no stage (#7614 review).
func (s *Service) setTaskStageOn(ctx context.Context, id, stage, pr, kind string, verified bool, onPR string) {
	b := &s.reports
	b.stageWriting.Lock()
	defer b.stageWriting.Unlock()
	if onPR != "" {
		// The to-do's PR changes only under stageWriting (below), so it is read before b.mu, in the usual lock order.
		if t, ok := s.todoNow(id); !ok || t.DoneAt != nil || t.PRURL != onPR {
			return
		}
	}
	cur, err := s.readTodoStage(ctx, id)
	if err != nil {
		s.logf("task %s: read stage: %v", id, err)
		return
	}
	if onPR != "" && cur.PR != onPR {
		return
	}
	changed := false
	if verified && !cur.Verified {
		cur.Verified, changed = true, true
	}
	if stage == "unverified" {
		// A later review requests another check: an older acceptance is not a pass.
		if cur.Verified {
			cur.Verified, changed = false, true
		}
		stage = ""
		if cur.Stage == "verify" {
			cur.Stage, changed = "deploy", true
			if cur.Delivery != nil && deliveryStage(cur.Delivery.State) != "" {
				cur.Stage = deliveryStage(cur.Delivery.State)
			}
		}
	}
	if cur.Verified {
		stage = "verify"
	}
	if pr != "" || cur.PR != "" {
		kind = "code"
	}
	if kind != "" && kind != cur.Kind {
		cur.Kind, changed = kind, true
	}
	if stageIndex(stage) > stageIndex(cur.Stage) {
		cur.Stage, changed = stage, true
	}
	if pr != "" && pr != cur.PR {
		if cur.PR != "" {
			cur.PRs = keptPRs(cur.PRs, cur.PR)
		}
		// The facts follow their PR: the one named before keeps its own, the one named now takes any it had (#7935).
		facts := map[string]TodoPRStatus{}
		for u, f := range cur.EarlierPRStatus {
			facts[u] = f
		}
		if cur.PRStatus != nil && cur.PRStatus.URL == cur.PR && cur.PR != "" {
			facts[cur.PR] = *cur.PRStatus
		}
		cur.PRStatus = nil
		if f, ok := facts[pr]; ok {
			cur.PRStatus = &f
		}
		cur.EarlierPRStatus = nil
		for _, u := range cur.PRs {
			if f, ok := facts[u]; ok && u != pr {
				if cur.EarlierPRStatus == nil {
					cur.EarlierPRStatus = map[string]TodoPRStatus{}
				}
				cur.EarlierPRStatus[u] = f
			}
		}
		cur.PR, changed = pr, true
	}
	if !changed {
		return
	}
	if err := s.putTodoStage(ctx, id, cur); err != nil {
		s.logf("task %s: stage: %v", id, err)
		return
	}
	todoEdit := s.todos.Edit()
	if t := todoEdit.Item(id); t != nil {
		t.Stage, t.PRURL, t.PRs, t.StageKind, t.StageVerified = cur.Stage, cur.PR, cur.PRs, cur.Kind, cur.Verified
		t.PRStatus, t.OtherPRs = cur.PRStatus, cur.otherPRFacts()
	}
	todoEdit.Close()
	s.todosChanged(ctx)
}

type todoStageStore interface {
	TodoStage(context.Context, string) (json.RawMessage, error)
	InventoryTodoStages(context.Context) (map[string]json.RawMessage, error)
	PutTodoStage(context.Context, string, json.RawMessage) error
}

// Stage mutations and their publication are serialized by stageWriting.
func (s *Service) readTodoStage(ctx context.Context, id string) (todoStage, error) {
	if st := s.store(); st != nil {
		var stage todoStage
		raw, err := st.TodoStage(ctx, id)
		if err == nil && raw != nil {
			err = json.Unmarshal(raw, &stage)
		}
		return stage, err
	}
	b := &s.reports
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stages[id], nil
}

func (s *Service) putTodoStage(ctx context.Context, id string, stage todoStage) error {
	if st := s.store(); st != nil {
		if stage.empty() {
			return st.PutTodoStage(ctx, id, nil)
		}
		raw, err := pgjson.Marshal(stage)
		if err != nil {
			return err
		}
		return st.PutTodoStage(ctx, id, raw)
	}
	b := &s.reports
	b.mu.Lock()
	defer b.mu.Unlock()
	if stage.empty() {
		delete(b.stages, id)
		return nil
	}
	if b.stages == nil {
		b.stages = map[string]todoStage{}
	}
	b.stages[id] = stage
	return nil
}

// todoStages is the stage projection of the restored inventory, including closed
// todos whose stage is displayed in history.
func (s *Service) todoStages(ctx context.Context) map[string]todoStage {
	if st := s.store(); st != nil {
		rows, err := st.InventoryTodoStages(ctx)
		if err != nil {
			s.logf("todo stages: %v", err)
			return nil
		}
		stages := make(map[string]todoStage, len(rows))
		for id, raw := range rows {
			var stage todoStage
			if err := json.Unmarshal(raw, &stage); err != nil {
				s.logf("task %s: read stage: %v", id, err)
				continue
			}
			stages[id] = stage
		}
		return stages
	}
	b := &s.reports
	b.mu.Lock()
	defer b.mu.Unlock()
	return maps.Clone(b.stages)
}

// sendReports drains pending report items when the batch timer fires (built-in chat report cards are retired).
func (s *Service) sendReports() {
	b := &s.reports
	b.sending.Lock()
	defer b.sending.Unlock()
	b.mu.Lock()
	b.pending, b.timer = nil, nil
	b.mu.Unlock()
}

// dropTaskReport forgets task id's change still waiting for the next batch.
func (s *Service) dropTaskReport(id string) {
	b := &s.reports
	b.mu.Lock()
	delete(b.pending, id)
	b.mu.Unlock()
}

// taskAsks notes a card of a task's agent (not a quiet one: InteractionRaised notes those) for the next report.
func (s *Service) taskAsks(ix proto.Interaction) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	t, ok := s.taskOf(ctx, ix.MachineID, ix.SessionID)
	if !ok || t.Quiet {
		return
	}
	name := ix.MachineID
	if m, ok := s.device(ctx, ix.MachineID); ok {
		name = m.Name
	}
	s.taskReport(t, reportNeeds, name, [2]string{ix.MachineID, ix.SessionID}, noticeAsk(ix), &ix)
}

// taskClosedReport: the judge closed task t (reason: why). Its done report still waiting becomes this one, keeping
// what the agent said; else the reason is the line.
func (s *Service) taskClosedReport(t Todo, reason string) {
	b := &s.reports
	b.mu.Lock()
	if cur, ok := b.pending[t.ID]; ok && cur.state == reportDone {
		cur.state = reportClosed
		b.mu.Unlock()
		return
	}
	b.mu.Unlock()
	s.taskReport(t, reportClosed, "", [2]string{}, reason, nil)
}
