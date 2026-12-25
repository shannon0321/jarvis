package assistant

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/turnpush"
	"github.com/shannon0321/jarvis/server/internal/assistant/usagelimit"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/sessionorigin"
	"github.com/shannon0321/jarvis/server/internal/transcript"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// When a "finished" push is worth sending, and the pushes of the cards. Borrowed from Ovis
// (github.com/devswha/ovis, server/push.ts, MIT): a push is for someone away from the computer, so
//   - wait a while after the turn ends; if the agent resumes, or the user looks at it (herdr idle, or opened in the
//     app), nothing is sent;
//   - only turns that took a while are worth it ("long"); a quick answer is read where it was asked;
//   - background tasks and subagents still running mean the work is not done: hold, and push once when the turn that
//     follows their reports ends.
// The manager decides; the hub delivers (notify.request): each device picks what it wants (its NotifyPrefs), the
// timings are hub.json "notify" (hello's notify).

// fleetTimings are hello's notify timings with their defaults.
type fleetTimings assistantwire.NotifyTimings

func (s *Service) notifyTimings() fleetTimings {
	return fleetTimings(s.hello(context.Background()).Notify)
}

func msOr(ms int64, def time.Duration) time.Duration {
	if ms > 0 {
		return time.Duration(ms) * time.Millisecond
	}
	return def
}

func (t fleetTimings) doneDelay() time.Duration { return msOr(t.DoneDelayMS, 60*time.Second) }
func (t fleetTimings) longTurn() time.Duration  { return msOr(t.LongTurnMS, 60*time.Second) }
func (t fleetTimings) backgroundHold() time.Duration {
	return msOr(t.BackgroundHoldMS, 120*time.Minute)
}
func (t fleetTimings) hookTimeout() time.Duration { return msOr(t.HookTimeoutMS, 30*time.Minute) }

// noteStop keeps what a hook event says about completions for stopDuplicate: a Stop's reply signature, and that a
// prompt starts something new.
func (s *Service) noteStop(machine, sid string, p map[string]any) {
	event, _ := p["event"].(string)
	k := [2]string{machine, sid}
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	switch event {
	case "UserPromptSubmit":
		delete(s.fleet.pushedSig, k)
		delete(s.fleet.stopSig, k)
	case "Stop":
		sig, _ := p["stop_sig"].(string)
		if sig == "" {
			delete(s.fleet.stopSig, k)
			return
		}
		if s.fleet.stopSig == nil {
			s.fleet.stopSig = map[[2]string]string{}
		}
		s.fleet.stopSig[k] = sig
	}
}

// notifyFinished decides, after the delay, whether this end of a turn is worth a push and to which devices. The delay
// is a timer: a goroutine asleep through it would hold a stack per pending turn end (#2472).
func (s *Service) notifyFinished(machine, id string, gen int) {
	t := s.notifyTimings()
	s.afterTurnCompletion(t.doneDelay(), func() { s.notifyFinishedNow(machine, id, gen, t) })
}

// afterTurnCompletion owns a delayed completion so a fixture can stop one still pending and drain one already running
// before its log and store close. fleet.mu closes the Add/Wait teardown window, as it does for screen upgrades.
func (s *Service) afterTurnCompletion(delay time.Duration, run func()) {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	if s.fleet.completionStopped {
		return
	}
	s.fleet.completionRuns.Add(1)
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		s.fleet.mu.Lock()
		delete(s.fleet.completionTimers, timer)
		s.fleet.mu.Unlock()
		defer s.fleet.completionRuns.Done()
		run()
	})
	if s.fleet.completionTimers == nil {
		s.fleet.completionTimers = map[*time.Timer]struct{}{}
	}
	s.fleet.completionTimers[timer] = struct{}{}
}

// notifyFinishedNow is notifyFinished once its delay is over, with the timings it was read with.
func (s *Service) notifyFinishedNow(machine, id string, gen int, t fleetTimings) {
	sess, ok := s.decoratedSession(machine, id)
	if ok && s.completionChildrenRunning(machine, sess) {
		// Only the completion decision uses this copy; session state and reports stay intact.
		sess.Background = append([]proto.BackgroundTask{{ID: "completion-children", Kind: "agent"}}, sess.Background...)
	}
	if ok && usagelimit.TakenUp(sess, time.Now()) {
		// A usage limit stopped it until the reset, and its CLI or the manager goes on with it then (usage_limit.go): the
		// work did not finish, and nothing is the user's to do. The turn stays followed, so the end after the reset is
		// the one pushed, timed from this start. One nothing takes up is pushed below, as a usage limit (doneAlert).
		return
	}
	if ok && sess.Work != nil && sess.Work.Phase == proto.WorkBlocked && (sess.Work.WakeAt != nil || sess.Work.InteractionID != "") {
		return // the Agents business goes on with it ("Continue", a wake), or its card already rang
	}
	if w := sess.Wait; ok && !sess.Assistant && w != nil && (w.Kind == assistantwire.TodoWaitKindTimer || w.Kind == assistantwire.TodoWaitKindCommand) {
		return // an Agent that wakes itself is not done: the end after that is the one told. A conversation has answered
	}
	// Bot turns are answered in the bot. Quiet tasks report in the main conversation (taskTurnEnded, #1731).
	// The turn is over all the same: its start and its report mark are not the next turn's (#4133).
	if !ok || s.channelAnsweredPush(id) || s.quietSession(machine, id) || sess.IsSupervisor() {
		// Background work still running: the turn its reports start is this one's end (as settle holds it).
		if !ok || sess.Status != proto.StatusWorking && !backgroundRunning(sess) {
			if start, dropped := s.turnsBook().Drop(machine+"/"+id, gen); dropped {
				s.reportTurn(id, start) // used up, as by a turn settle drops
			}
		}
		return
	}
	s.fleet.mu.Lock()
	pushed := time.Since(s.fleet.coveredFinishes[id]) < 3*time.Minute
	s.fleet.mu.Unlock()
	seen := agentState(sess, s.sessionReads.SeenAt(machine, id)) == proto.StateIdle
	start := s.turnsBook().StartOf(machine + "/" + id)
	verdict, took := s.turnsBook().Settle(machine+"/"+id, gen, sess, seen, s.muted(machine, id), pushed, time.Now(), t.backgroundHold())
	if verdict == turnpush.Stale || verdict == turnpush.Hold {
		return // the turn goes on: its mark waits for how it ends
	}
	// A supervision turn about a failed start ended: what it left of the start ends too (start_remedy.go, #2570).
	go s.remedyTurnEnded(context.Background(), id)
	// "Only long-running turns" is for turns the user started: a quick answer is read where it was asked. A morning briefing or a task notice
	// has nobody waiting for it; a quick one was never pushed and the user had to go and look (#3438). The mark is
	// used up by this turn whether it is pushed or dropped (an earlier failure notice, seen, muted): left over, the user's own next
	// turn took it.
	report := s.reportTurn(id, start)
	if verdict != turnpush.Push {
		if completionChild(sess) {
			s.logf("assistant: completion suppressed for child %s/%s (parent=%s root=%s)", machine, id, sess.ParentSessionID, sess.RootSessionID)
		}
		return
	}
	long := t.longTurn()
	if report || sess.Assistant && strings.TrimSpace(sess.TurnError) != "" {
		long = 0 // a failed assistant turn is pushed however quick it was, as other failures are (#4669)
	}
	if s.schedAgent != nil && s.schedAgent.OwnsFinishedTurn(machine, id, start) {
		return
	}
	// A session a Lark chat bridge hosts, finished normally (#8592): the bridge posted its answer in the topic it was
	// asked in, so a push and a Lark card would say it a second time, as for a turn asked through the bot
	// (channelAnsweredPush). An error, a cut-off, a stuck turn or a usage limit is pushed as ever. The to-do's own topic
	// still gets its line.
	if chatBridgeFinish(sess) {
		return
	}
	// A normal follow-up turn is quiet. Pending questions and user-facing reviews have their own delivery.
	if s.supervising(id) && turnmodel.SupervisedFinish(sess, true) {
		return
	}
	if s.quietBackgroundReply(machine, sess) {
		return
	}
	if s.finishedDuplicate(machine, sess) {
		return
	}
	// The supervisor handles a supervised Agent's completion or interruption (#8270). The to-do's topic still
	// receives the Agent's turn update.
	if s.supervisedTurn(machine, id, start) {
		return
	}
	place := s.pushPlace(machine, sess)
	// Decided once on the words the push would carry (exitPolicy), for the push and its Feishu card alike.
	bg, l, space := context.Background(), s.lang(context.Background()), spaceOf(sess)
	head, text := doneAlertIn(l, sess, false)
	if report && strings.HasPrefix(head, "⚠️") && s.brief.ForSession(id) != nil && !s.trackPolicy(bg, space).Redact {
		return // the scheduled-run watcher sends the one fixed-facts fallback, not this model error
	}
	redact := s.exitPolicy(bg, head+"\n"+text, id, space).Redact
	if redact {
		head, text = s.redactedNotice(bg, l, space)
	}
	if report && strings.HasPrefix(head, "⚠️") && s.brief.ForSession(id) != nil {
		return // the scheduled-run watcher sends the one fixed-facts fallback, not this model error
	}
	// A routine with facts says the counts it worked out (briefing.go) when it ended normally and asks nothing: a question
	// is what the owner acts on, and a conversation of a space that redacts says only that there is news.
	if !strings.HasPrefix(head, "⚠️") && !strings.HasPrefix(head, "⏳") && !sess.AwaitsReply && !redact {
		if counts := s.briefPush(id, s.lang(context.Background()), report); counts != "" {
			text = counts
		}
	}
	s.deliver(Notification{Kind: assistantwire.NotifyDone, DeviceID: machine, Subtitle: place, SessionID: id, Title: head,
		Body: text, TookMS: took.Milliseconds(), LongMS: long.Milliseconds(), Attention: assistantwire.AttentionFYI})
}

func (s *Service) quietBackgroundReply(machine string, sess proto.Session) bool {
	if !sess.Assistant || !turnmodel.SupervisedFinish(sess, true) || sess.AwaitsReply {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var page struct {
		Items []proto.Item `json:"items"`
	}
	if err := s.call(ctx, machine, DeviceSessionItems, map[string]any{
		"session_id": sess.SessionID, "turns": 1, "lazy_images": true,
	}, &page); err != nil {
		return false
	}
	page.Items = transcript.WithTurnStamps(page.Items, s.turns.Stamps(sess.SessionID)) // the turn's stamp is read first
	if transcript.BackgroundReplyMissing(page.Items) {
		return true
	}
	return s.mainBackgroundFolded(ctx) && s.isMain(ctx, sess.SessionID) && transcript.RoutineConversationReply(page.Items)
}

// reportSlack is how long before its turn started a scheduled run or notice may have been sent (the node starts the
// turn after the send is answered, a resumed conversation a little later).
const reportSlack = 2 * time.Minute

// noteReportTurn: a scheduled run or a task notice was just sent into conversation session; the turn it starts is
// pushed whatever its length (the device's "Finished" push off still means no push).
func (s *Service) noteReportTurn(session string) { s.noteReportTurnAt(session, time.Now()) }

// noteReportTurnAt is noteReportTurn for one sent at at: a run the manager before this one sent.
func (s *Service) noteReportTurnAt(session string, at time.Time) {
	if session == "" {
		return
	}
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	if s.fleet.reportSent == nil {
		s.fleet.reportSent = map[string]time.Time{}
	}
	now := time.Now()
	for k, sent := range s.fleet.reportSent {
		if now.Sub(sent) > time.Hour {
			delete(s.fleet.reportSent, k)
		}
	}
	s.fleet.reportSent[session] = at
}

// reportLead is how long after the turn started its send may still be noted (a new conversation is working before
// startConversation returns).
const reportLead = 30 * time.Second

// reportTurn: the turn of session that started at start is one noteReportTurn marked; the mark is used up. A mark
// made after the turn started is for the next turn (the message waits behind this one, a turn of the user's) and is
// kept; a later turn the user starts goes by the device's setting again.
func (s *Service) reportTurn(session string, start time.Time) bool {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	at, ok := s.fleet.reportSent[session]
	switch {
	case !ok || start.IsZero():
		return false
	case at.After(start.Add(reportLead)):
		return false // sent during this turn: it starts the next one
	case at.Before(start.Add(-reportSlack)):
		delete(s.fleet.reportSent, session) // its turn went by unseen
		return false
	}
	delete(s.fleet.reportSent, session)
	return true
}

// pushPlace is a push's subtitle for sess on machine: "机器 · 空间 › 标签" without the parts it lacks (a tab named by
// its number is left out).
func (s *Service) pushPlace(machine string, sess proto.Session) string {
	place := s.machineName(machine)
	if sess.SpaceName != "" {
		place += " · " + sess.SpaceName
		if sess.SlotName != "" && sess.SlotName != fmt.Sprint(sess.SlotIndex) {
			place += " › " + sess.SlotName
		}
	}
	return place
}

// pushTitle is how a push names sess: its title, else its directory's name.
func pushTitle(sess proto.Session) string {
	title := transcript.Title(sess.Title)
	if title == "" || title == "Claude Code" {
		title = path.Base(sess.Cwd)
	}
	return title
}

// doneAlertIn is doneAlert with whether sess's space redacts (redact) decided by the caller.
func doneAlertIn(l i18n.Lang, sess proto.Session, redact bool) (head, text string) {
	if redact { // the lock screen hears there is news, not what it is, nor the conversation's title
		return i18n.T(l, "push.space_title"), i18n.T(l, "push.space_body")
	}
	title := pushTitle(sess)
	head, text = title, sess.LastText // no mark: a finished turn is the usual news
	if ask := replyAsk(sess); sess.AwaitsReply && ask != "" {
		text = ask // what it asks, not the reply's first lines: the question is what the user acts on (#5096)
	}
	if text == "" {
		text = i18n.T(l, "hub-machine.done")
	}
	if w := sess.Work; w != nil && w.Line != "" {
		switch w.Phase {
		case proto.WorkDone:
			text = w.Line
		case proto.WorkBlocked:
			head, text = "⏳ "+title, w.Line
		}
	}
	// The model service cut the turn off: marked ⚠️, not told as done (#1516). A Codex turn's error is no words of its
	// answer: the session says it (#2185).
	if e := strings.TrimSpace(sess.TurnError); e != "" && sess.TurnErrorKind == proto.TurnErrorUsageLimit {
		// Not "the model service failed": the subscription's limit, which the user goes on from after it resets.
		head, text = "⚠️ "+title, i18n.T(l, "push.usage_limit", i18n.Args{"error": e})
	} else if e != "" && sess.TurnErrorKind == proto.TurnErrorStopped {
		head, text = title, e // the owner's own Stop (silent_turns.go): not news of a failure, nor of a finished turn
	} else if e != "" && sess.TurnErrorKind == proto.TurnErrorNoOutput {
		head, text = "⚠️ "+title, e // the hub's sentence for it, in l: it says the turn had no output (silent_turns.go)
	} else if e != "" {
		head, text = "⚠️ "+title, interruptedSummary+"："+e
	} else if turnmodel.LegacyTurnCutOff(text) {
		head, text = "⚠️ "+title, interruptedSummary+"："+strings.TrimSpace(text)
	}
	return head, text
}

// linkRangWait is how long a card's push waits, all told, for Persona Link to confirm it (liveLoop looks within 100 ms,
// a summary goes out and its notification is handed over in milliseconds): past it the phone is pushed as ever.
const linkRangWait = 2 * time.Second

// notifyInteraction pushes a new card to the devices that take "needs you" pushes. covered: Persona Link's summary is
// to ring for it (linkCovers); then the push waits until one of the manager's Persona Link desktops confirmed it
// handed the card's notification to Notification Center (LinkRang), and says so (LinkCovered) only if one did: a
// summary merged with newer cards may list it in More, a notification may be dropped before it is handed over, a link
// may go.
func (s *Service) notifyInteraction(ix proto.Interaction, machine string, covered bool) {
	s.notifyInteractionAt(ix, machine, covered, "", "")
}

// notifyInteractionAt is notifyInteraction with a push level and related key for the hub's low-distraction mode ("": derived).
func (s *Service) notifyInteractionAt(ix proto.Interaction, machine string, covered bool, level, key string) {
	n := Notification{Kind: assistantwire.NotifyInput, Attention: assistantwire.AttentionDecide, DeviceID: ix.MachineID, Subtitle: machine, SessionID: ix.SessionID,
		Interaction: &ix, Level: level, RelatedKey: key}
	if !covered || s.devs == nil {
		s.deliver(n)
		return
	}
	go func() {
		n.LinkCovered = s.devs.LinkRang(s.runCtx(), ix.ID, linkRangWait)
		s.deliver(n)
	}()
}

// deliver has the hub deliver a push the manager decided on (notify.request), off the caller's way.
func (s *Service) deliver(n Notification) {
	if n.ID == "" {
		n.ID = "ntf_" + randomHex(8)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s.capTrackPush(ctx, &n) // a track's push_cap (track_attention.go); never a card's
		if _, err := s.notifyOwner(ctx, n); err != nil {
			s.logf("assistant: push: %v", err)
		}
	}()
}

// coverFinishedPush suppresses the normal completion after a scheduled run
// has already been reported as a failure or delivered by the briefing fallback.
func (s *Service) coverFinishedPush(session string) {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	if s.fleet.coveredFinishes == nil {
		s.fleet.coveredFinishes = map[string]time.Time{}
	}
	s.fleet.coveredFinishes[session] = time.Now()
}

// supervisedTurn: the turn agent machine/session started at start was work on a supervised task (#8270): the agent
// works on an open to-do with a supervisor (its ledger: handed out by the main conversation, a leader, a task leader or
// another conversation that supervises what it hands out, or taken in with
// agent_send with a task; supervise.go), or on one that was closed since the turn started (accepted, cancelled or judged
// while the push waited for its delay). An agent that works on an open to-do nobody supervises is not, whatever it
// worked on before.
func (s *Service) supervisedTurn(machine, session string, start time.Time) bool {
	if s.ensureTodosLoaded(context.Background()) != nil {
		return false // the to-dos cannot be read: pushed as ever
	}
	key := [2]string{s.canonical(machine), session}
	supervised := func(t *Todo) bool { return t.Supervision != nil && t.Supervision.Supervisor != "" }
	todoRead := s.todos.Read()
	defer todoRead.Close()
	if t := todoRead.AssignedItem(key); t != nil && t.DoneAt == nil {
		return supervised(t)
	}
	for _, t := range todoRead.Entries() {
		if t.DoneAt == nil || start.IsZero() || t.DoneAt.Before(start) || !supervised(t) {
			continue
		}
		for _, a := range t.Agents {
			if a.MachineID == key[0] && a.SessionID == key[1] && a.ReleasedAt == nil && a.DismissedAt == nil {
				return true
			}
		}
	}
	return false
}

// chatBridgeFinish: sess runs in a Lark chat bridge (sessionorigin.ChatBridge: its own pane, the Agents rows' "Lark
// group", or a pane of the herdr session it runs its agents in, #8845), which answers in the topic the turn was asked
// in, and its turn ended normally (turnmodel.NormalFinish, the host reporting no failure of its own). Only on
// Claude Code and Codex, which tell a failed turn on the session (task_complete's error is TurnError); another
// agent's is pushed as ever.
func chatBridgeFinish(sess proto.Session) bool {
	if !sessionorigin.ChatBridge(sess) || strings.TrimSpace(sess.FailureReason) != "" {
		return false
	}
	switch sess.Agent {
	case "", "claude", "codex":
		return turnmodel.NormalFinish(sess)
	}
	return false
}
