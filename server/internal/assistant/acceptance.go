package assistant

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// "Please verify" (#2768): once a task's work is deployed, the hub keeps an ask for the user to try it —
// three lines: what changed, where to look (a link straight to the page), how to check. With the bot on (and its task reports
// on) the ask goes out as a Feishu card with "Pass" on it; without, it is kept all the same (NoCard) and the briefing, the
// board and the web app show it. "Pass" (the button, a reply saying so, or the web Accept button) marks the task verified; any other reply to the card is written into the todo's
// decisions and sent to the agent that did the work. One still not accepted is asked again the next morning.

const (
	acceptanceKey       = "assistant.acceptance"
	outsideDecisionsKey = "assistant.outside_decisions"
)

// decisionAgentReply is preserved when reading historical supervision cards.
type decisionAgentReply struct {
	MachineID string    `json:"machine_id"`
	SessionID string    `json:"session_id"`
	At        time.Time `json:"at"`
	ToldAt    time.Time `json:"told_at,omitzero"`
	Text      string    `json:"text,omitempty"`
	Handled   bool      `json:"handled,omitempty"`
	Closeout  string    `json:"closeout,omitempty"`
}

type acceptAsk struct {
	// prepared is the complete conclusion behind an in-flight claim. Saves keep it instead of the empty claim,
	// while this process still excludes the claim from retries and duplicate initial posts.
	prepared  *acceptAsk
	MessageID string   `json:"message_id"`         // the first card ("" while none went out, see NoCard)
	Messages  []string `json:"messages,omitempty"` // every card asking it (the first and the reminders)
	// Earlier are the cards of the task's rounds before this one (#4853): dead, so a press or a reply on one is answered
	// "already handled" and never accepts this round or reaches the chat.
	Earlier    []string  `json:"earlier,omitempty"`
	MachineID  string    `json:"machine_id"`
	SessionID  string    `json:"session_id"`
	Changed    string    `json:"changed"`
	Link       string    `json:"link,omitempty"`
	How        string    `json:"how"`
	AskedAt    time.Time `json:"asked_at"`
	RemindedAt time.Time `json:"reminded_at,omitzero"`
	AcceptedAt time.Time `json:"accepted_at,omitzero"`
	// BySupervisor: passed by the task's supervisor, whose task_review accepted it having checked the evidence, not by
	// the owner (supervisorVerified, #3240).
	BySupervisor bool `json:"by_supervisor,omitempty"`
	// NoCard: no card is due (the bot is off or not paired, or task reports are off, when the ask was made or when its
	// card was tried again), or its card could not be posted within acceptPostWindow, so MessageID stays empty for good;
	// the owner is asked by the briefing, the board and the web app instead. An empty MessageID without it (and with
	// AskedAt) is a card that did not go out yet: retryAcceptance posts it, also once its supervisor passed it
	// (acceptCardDue).
	NoCard bool `json:"no_card,omitempty"`
	// Conclusion: the ask is a supervised task's conclusion (#1226, conclusion.go), told once its review gives a result: its
	// card says the verdict, one sentence of why and one link instead of the three lines. Outcome is the verdict
	// (outcomeDone, outcomeCannot, outcomeDecide; "" reads as done: a deployed task's ask says that on top of its three
	// lines), Reason the sentence, Recommend the option a decision recommends, which "OK" takes.
	Conclusion bool   `json:"conclusion,omitempty"`
	Outcome    string `json:"outcome,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Recommend  string `json:"recommend,omitempty"`
	// Deadline: a decision's deadline (#3127, decision_deadline.go); zero: none. Past it unanswered, a Reversible one
	// takes Recommend by default (ByDefault), one that is not is reminded once and keeps waiting; DueAt is when the
	// deadline was handled either way.
	Deadline   time.Time `json:"deadline,omitzero"`
	Reversible bool      `json:"reversible,omitempty"`
	DueAt      time.Time `json:"due_at,omitzero"`
	ByDefault  bool      `json:"by_default,omitempty"`
	// AgentReply pauses the default while the supervisor checks an owner message in the task's Agent chat.
	// A handled reply takes the ask out of the owner's queue and leaves verification to the supervisor.
	AgentReply *decisionAgentReply `json:"agent_reply,omitempty"`
	// ByAssistant: a deployed task the supervising assistant accepted itself, not a big feature (ownerVerifies, #3205).
	ByAssistant bool `json:"by_assistant,omitempty"`
	// A decision's own (#3804, decision.go). WhyOwner: why only the owner can decide; Options: what they choose from, the
	// recommended first, each with what it leads to; CostOfWaiting: what waiting costs. From and Stands are the hub's:
	// where the task came from and where it stood when the decision was asked. RecheckAt: when it went back to its
	// supervisor for having waited long; RaisedAt: when one never taken by default was last raised to the owner again;
	// Response: the fixed answer the owner gave instead of an option (ownerResponses).
	WhyOwner      string           `json:"why_owner,omitempty"`
	Options       []DecisionOption `json:"options,omitempty"`
	CostOfWaiting string           `json:"cost_of_waiting,omitempty"`
	From          *askFrom         `json:"from,omitempty"`
	Stands        string           `json:"stands,omitempty"`
	RecheckAt     time.Time        `json:"recheck_at,omitzero"`
	RaisedAt      time.Time        `json:"raised_at,omitzero"`
	Response      string           `json:"response,omitempty"`
	// ResumeTerminal: the Agent whose resume the hub refused before this decision was raised, because only the owner's
	// Resume on its terminal page may restart it (manualResumeTarget, #13087). The decision's row links its terminal.
	ResumeTerminal *SessionRef `json:"resume_terminal,omitempty"`
	// Chosen: the option the owner chose when it was not the recommended one, or their own words (answerDecisionText).
	// A recurring check's decision answered where its Agent works keeps even the recommended one (decisionTold): its
	// card then does not say the Agent was not told.
	Chosen string `json:"chosen,omitempty"`
	// TextDelivery is whom an older record's written answer went to ("agent" or "recorded_for_supervisor"); nothing sets it now.
	TextDelivery string `json:"text_delivery,omitempty"`
	// OptionTaken distinguishes an explicit option from older Chosen text that may only spell the same label.
	OptionTaken  bool `json:"option_taken,omitempty"`
	OwnerHandoff bool `json:"owner_handoff,omitempty"` // the answer and its supervisor wake were committed together
	// ForSupervisor: the supervisor Agent (its ref) that raised this decision itself (supervisorDecision): the owner's
	// answer, and what the hub says of its age, go to that Agent, not to the conversation above.
	ForSupervisor string `json:"for_supervisor,omitempty"`
	// Check: the recurring schedule whose progress check raised this decision (schedule_todo.go, #11587). The option
	// the owner takes is about the supervisor's approach, so it goes to the task's supervisor, not its Agent
	// (checkDecided).
	Check string `json:"check,omitempty"`
	// ForBriefing: a decision that can wait (#4930, decision_wait.go), raised without a push and without a card, while
	// it waits for a briefing to bring it to the owner; cleared once one did, or once it was pushed after all, at
	// PushedAt: its card is due from then (retryAcceptance).
	ForBriefing bool      `json:"for_briefing,omitempty"`
	PushedAt    time.Time `json:"pushed_at,omitzero"`
	// RaisedBy: while a decision is held for a briefing, the conversation that raised it when the main conversation is
	// to hear of it once it is pushed after all: the conversation or Supervisor Agent that raised it (heldEscalates).
	RaisedBy string `json:"raised_by,omitempty"`
	// OutsideID identifies a script or extension's decision. Its durable caller
	// record lives beside this book (outside_decisions.go), so replacing this
	// card cannot erase an answer the caller has not polled yet.
	OutsideID         string         `json:"outside_id,omitempty"`
	OutsideSource     string         `json:"outside_source,omitempty"`
	OutsideKind       string         `json:"outside_kind,omitempty"`
	OutsideBackground string         `json:"outside_background,omitempty"`
	OutsideAnswer     *outsideAnswer `json:"outside_answer,omitempty"`
	DefaultAllowed    bool           `json:"default_allowed,omitempty"`
	WithdrawnAt       time.Time      `json:"withdrawn_at,omitzero"`
	// Superseded marks an owner ask withdrawn by supervision (a legacy verification or a decision after new
	// external information resolved it), with SupersededReason explaining why in natural language (#13112).
	Superseded       bool   `json:"superseded,omitempty"`
	SupersededReason string `json:"superseded_reason,omitempty"`
}

// acceptCardDue says a's card is still to be posted: asked (not a claim in flight), no card and none meant to be, and
// passed by nobody or only by the task's supervisor. The supervisor's pass (BySupervisor: a done or cannot conclusion it
// checked is passed as it is asked, before its card goes out; a "Please verify" it passed while its card waited)
// settles the work, not the telling: the card is how the owner hears of it, so it still goes out, saying the supervisor
// checked it (#9253). The owner's own pass, or a decision settled, leaves nothing to tell.
func acceptCardDue(a *acceptAsk) bool {
	return a != nil && !retiredDecision(a) && !a.AskedAt.IsZero() && a.MessageID == "" && !a.NoCard &&
		(a.AcceptedAt.IsZero() || a.BySupervisor)
}

type acceptBook struct {
	mu      sync.Mutex
	writing sync.Mutex // serializes outside raises and their caller refs
	loaded  bool
	asks    map[string]*acceptAsk       // by todo id
	outside map[string]*outsideDecision // by outside decision id
}

// loadAcceptLocked reads the asks once and reports whether they are in memory; s.accept.mu is held. A failed read
// leaves them unloaded (the next look tries again): writing the book after it would put an empty or partial map over
// the stored cards, whose replies, reminders and briefing lines would then be lost.
func (s *Service) loadAcceptLocked(ctx context.Context) bool {
	b := &s.accept
	if b.loaded {
		return true
	}
	asks := map[string]*acceptAsk{}
	outside := map[string]*outsideDecision{}
	if st := s.store(); st != nil {
		if _, err := st.Setting(ctx, acceptanceKey, &asks); err != nil {
			s.logf("acceptance: load: %v", err)
			return false
		}
		if _, err := st.Setting(ctx, outsideDecisionsKey, &outside); err != nil {
			s.logf("acceptance: load outside decisions: %v", err)
			return false
		}
		if asks == nil {
			asks = map[string]*acceptAsk{}
		}
		if outside == nil {
			outside = map[string]*outsideDecision{}
		}
	}
	// What is read was written before this process asked anything. An entry with no time is a claim whose card was
	// going out when another save wrote the book: nothing will finish it, and left in place it would keep its task from
	// ever being asked again (a claim is never stale). A null entry is nothing.
	for id, a := range asks {
		if a == nil || a.AskedAt.IsZero() {
			s.logf("acceptance: load: task %s: dropped a claim left in flight", id)
			delete(asks, id)
		}
	}
	b.asks, b.outside, b.loaded = asks, outside, true
	return true
}

// errAcceptStore: the asks could not be read, or an acceptance could not be saved. Nothing was accepted and the ask still
// waits; the owner is told the service is unavailable (try again), never "already handled" or "verified".
var errAcceptStore = errors.New("acceptance: the asks could not be read or saved")

// saveAcceptLocked writes the asks, once they were read (see loadAcceptLocked); a failed write is logged.
func (s *Service) saveAcceptLocked(ctx context.Context) {
	if err := s.saveAcceptErrLocked(ctx); err != nil {
		s.logf("acceptance: save: %v", err)
	}
}

// saveAcceptErrLocked is saveAcceptLocked returning the failed write instead of logging it.
func (s *Service) saveAcceptErrLocked(ctx context.Context) error {
	if !s.accept.loaded {
		return nil
	}
	asks := s.acceptSnapshotLocked()
	st := s.store()
	if len(s.accept.outside) == 0 {
		if st != nil {
			return st.PutSetting(ctx, acceptanceKey, asks)
		}
		return nil
	}
	// The caller's history and the owner-facing card move together. Work on a
	// copy: a failed transaction must not publish an answer only in memory.
	outside := cloneOutsideDecisions(s.accept.outside)
	for id, rec := range outside {
		if a := asks[rec.AskTodoID]; a != nil && a.OutsideID == id && a.AskedAt.Equal(rec.Ask.AskedAt) {
			rec.Ask = copyAcceptAsk(a)
		}
	}
	if st == nil {
		s.accept.outside = outside
		return nil
	}
	batch, ok := st.(interface {
		PutSettings(context.Context, map[string]any) error
	})
	if !ok {
		return errors.New("outside decisions need atomic settings storage")
	}
	if err := batch.PutSettings(ctx, map[string]any{acceptanceKey: asks, outsideDecisionsKey: outside}); err != nil {
		return err
	}
	s.accept.outside = outside
	return nil
}

// acceptSnapshotLocked preserves prepared cards while another answer is committed.
func (s *Service) acceptSnapshotLocked() map[string]*acceptAsk {
	asks := make(map[string]*acceptAsk, len(s.accept.asks))
	for id, a := range s.accept.asks {
		if a != nil && a.prepared != nil {
			prepared := *a.prepared
			prepared.Earlier = a.Earlier // an earlier round's in-flight retry may have added its card meanwhile
			asks[id] = &prepared
		} else {
			asks[id] = a
		}
	}
	return asks
}

var urlRe = lazyre.New(`https?://[^\s<>()\[\]"'，。；、）]+`)

// acceptEarlierMost is how many cards of earlier rounds a task's ask remembers.
const acceptEarlierMost = 20

// lastOf is list's last n.
func lastOf(list []string, n int) []string {
	if len(list) > n {
		return list[len(list)-n:]
	}
	return list
}

// acceptAskLocked returns todo id's stored ask (nil: none), or errAcceptStore when the asks cannot be read; callers only
// read its immutable AskedAt.
func (s *Service) acceptAskLocked(id string) (*acceptAsk, error) {
	b := &s.accept
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.loadAcceptLocked(context.Background()) { // after a restart nothing may have read them yet (a button of an old briefing)
		return nil, errAcceptStore
	}
	return b.asks[id], nil
}

// acceptAskEnded says the todo a "Please verify" card waits on has ended without the hub's auto-judge: the owner closed it in
// the todos themselves (DoneBy "") or a review did (DoneByReview). Such a card can never be passed, so it is neither
// reminded nor counted. An auto-closed task (DoneByAuto) is the normal state: the judge finished it, but the owner
// still has to pass the card, and so is a supervised task its review accepted (#1226: the review's conclusion is that
// card, with the verdict on top). A conclusion is told after its review closed the task, so that does not end it; a
// decision ends once the task is closed or no longer waits for the user (the supervisor reviewed it again). An ask its
// supervisor passed ends once that acceptance no longer stands (the task was cancelled or reopened since): its card,
// still to go out (acceptCardDue), would tell a result that is not one any more (#9253).
func acceptAskEnded(a *acceptAsk, t Todo) bool {
	if a.OutsideID != "" {
		// An outside request has no supervisor whose review state could end it.
		// Its own answer or withdrawal marks AcceptedAt; closing its backing row
		// ends it too.
		return t.DoneAt != nil
	}
	if a.BySupervisor && t.ReviewState() != reviewAccepted {
		return true
	}
	if a.Conclusion {
		return retiredDecision(a)
	}
	return t.DoneAt != nil && t.DoneBy != db.DoneByAuto && !(t.DoneBy == db.DoneByReview && t.ReviewState() == reviewAccepted)
}

func outsideDecisionOpen(a *acceptAsk, t Todo) bool {
	return a.OutsideID != "" && !a.AskedAt.IsZero() && a.AcceptedAt.IsZero() && t.DoneAt == nil && !acceptAskStale(a, t)
}

// acceptAskStale says an ask belongs to an earlier round: the todo was reopened (PATCH done:false, change feedback
// on its card, or a failed start's retry) after the ask, so the old card is dead and the next deploy asks fresh.
// A legacy owner-priority park also superseded its old decision: moving that park to needs_user cannot revive the
// old card. A fresh needs_user review replaces that marker. Non-decision verification asks are unaffected.
// A ReopenedAt the auto-judge's second close leaves is harmless (the new ask is younger); zero AskedAt is a claim.
func acceptAskStale(a *acceptAsk, t Todo) bool {
	// A saved rework review supersedes verification even if its work-round write failed.
	if !a.AskedAt.IsZero() && !decideAsk(a) && !a.Conclusion {
		if r := t.Supervision.LastReview(); r != nil && r.Verdict != reviewAccepted && r.At.After(a.AskedAt) {
			return true
		}
	}
	return !a.AskedAt.IsZero() && (t.ReopenedAt != nil && a.AskedAt.Before(*t.ReopenedAt) ||
		decideAsk(a) && t.Supervision.LegacyOwnerPriorityReview() != nil)
}
