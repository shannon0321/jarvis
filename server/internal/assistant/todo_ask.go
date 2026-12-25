package assistant

import (
	"context"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/projection"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The to-do list carries open verification asks, conclusions, external decision requests and expired native
// questions. The first three share the acceptance ledger with the briefing.

// todoAsk is a to-do's open ask, as GET /api/v1/todos carries it: the verdict line in the words of its Lark card; outcome a
// conclusion's verdict (done, cannot or decide; none for a deployed task's "Please verify"); recommend a decision's
// recommended option, which OK takes; asked_at the round, which the accept route takes; risk how risky answering it is
// (askRisk), which the view's decision reads.
//
// A decision also carries what makes it answerable where it is listed (#3804, decision.go): question, what is to be
// decided; why_owner, why only the owner can decide; options, the recommended first, each with what it leads to;
// cost_of_waiting; from and stands, where the task came from and where it stands, as the hub knows them, and background,
// both in one line in the request's language; deadline, and default: "taken" when the recommendation is taken at the
// deadline, "never" when it never is; responses, the fixed answers the accept route takes besides an option. A
// decision from before #3804 has none of them.
type todoAsk struct {
	Outcome   string    `json:"outcome,omitempty"`
	Verdict   string    `json:"verdict"`
	Recommend string    `json:"recommend,omitempty"`
	AskedAt   time.Time `json:"asked_at"`
	Risk      string    `json:"risk,omitempty"`

	Question      string           `json:"question,omitempty"`
	WhyOwner      string           `json:"why_owner,omitempty"`
	Options       []DecisionOption `json:"options,omitempty"`
	CostOfWaiting string           `json:"cost_of_waiting,omitempty"`
	From          *askFrom         `json:"from,omitempty"`
	Stands        string           `json:"stands,omitempty"`
	Background    string           `json:"background,omitempty"`
	Deadline      *time.Time       `json:"deadline,omitempty"`
	Default       string           `json:"default,omitempty"`
	Responses     []string         `json:"responses,omitempty"`
	// Response: the fixed answer the owner already gave it while it still waits (explain_first).
	Response string `json:"response,omitempty"`
	// Questions retains an expired native question's original form, including multiple questions or selections.
	Questions []proto.Question `json:"questions,omitempty"`
}

// How a decision's default reads on its to-do (todoAsk.Default).
const (
	defaultTaken = "taken"
	defaultNever = "never"
)

// listedTodo is a to-do as GET /api/v1/todos lists it: with its ask while one waits (none: no `ask`, which a client that
// does not know it never reads), and, while it is open and nobody works on it, why (`orphaned`, tasks_orphan.go); on
// the routes, its view (todo_view_routes.go).
type listedTodo struct {
	Todo
	assistantwire.TodoLaunchProjection
	AnswerStatus string                     `json:"answer_status,omitempty"`
	Ask          *todoAsk                   `json:"ask,omitempty"`
	Orphaned     *TodoOrphan                `json:"orphaned,omitempty"`
	Stalled      *supervision.Stall         `json:"stalled,omitempty"` // nothing moves it (stallWatch)
	View         *assistantwire.TodoSummary `json:"view,omitempty"`
}

// todoAsks are the open asks by to-do id, in the request's language: the ones the briefing lists (not passed, not ended,
// not from before the to-do's latest reopen).
func (s *Service) todoAsks(ctx context.Context) map[string]todoAsk {
	l, loc := s.botLang(ctx), s.location(ctx)
	out := map[string]todoAsk{}
	for _, w := range s.awaitingAcceptance(ctx) {
		a := todoAsk{Outcome: w.ask.Outcome, Verdict: verdictText(l, &w.ask), AskedAt: w.ask.AskedAt, Risk: askRisk(&w.ask)}
		if decideAsk(&w.ask) {
			a.Recommend = w.ask.Recommend
			a.Question, a.Responses, a.Response = w.ask.Reason, ownerResponses, w.ask.Response

			a.WhyOwner, a.Options, a.CostOfWaiting = w.ask.WhyOwner, w.ask.Options, w.ask.CostOfWaiting
			a.From, a.Stands, a.Background = w.ask.From, w.ask.Stands, backgroundText(l, loc, &w.ask)

			switch {
			case w.ask.DefaultAllowed && !w.ask.Deadline.IsZero() && w.ask.Reversible && w.ask.DueAt.IsZero() && a.Recommend != "":
				d := w.ask.Deadline
				a.Deadline, a.Default = &d, defaultTaken
			case w.ask.WhyOwner != "" || !w.ask.Deadline.IsZero():
				// Never taken: it cannot be undone, others will see it, the owner asked for the background first, or its
				// default did not reach the agent.
				a.Default = defaultNever
				if d := w.ask.Deadline; !d.IsZero() && w.ask.DueAt.IsZero() {
					a.Deadline = &d
				}
			}
		}
		out[w.todo] = a
	}
	s.addExpiredQuestionAsks(ctx, out)
	return out
}

// askRisk is how risky answering ask a is (assistantwire.OwnerAskRisk): open when it cannot be undone or other people
// will see it (cannotUndo, from its raw deadline, which the list stops showing once the deadline was handled), else
// safe. The list's ask carries it and the view's decision reads it from there (todo/projection), so whatever answers a
// decision, a row or a push about it, can keep this one rule.
func askRisk(a *acceptAsk) string {
	if a.OutsideID != "" && !a.Reversible || cannotUndo(a.WhyOwner, a.Deadline, a.Reversible) {
		return assistantwire.OwnerAskRiskOpen
	}
	return assistantwire.OwnerAskRiskSafe
}

// askChanged: a to-do's ask came up, was taken or ended: the apps read the to-dos again ({"type":"todos"}) and the board
// follows.
func (s *Service) askChanged(context.Context) {
	s.todosPushSoon() // with the rest of the write that changed it
}

// pushOutsideDecision delivers an external request's owner notification.
func (s *Service) pushOutsideDecision(ctx context.Context, id string) (bool, error) {
	a, ok := s.askCopy(id)
	t, found := s.todoNow(id)
	if !ok || !found || !outsideDecisionOpen(&a, t) || a.Recommend == "" {
		return false, nil
	}
	here := s.settings(ctx).MachineID
	sessionID := t.Origin
	if sessionID == "" {
		sessionID = s.settings(ctx).Main // a standalone decision opens the main chat's Needs you
	}
	if s.muted(here, sessionID) || s.selfPolicy(ctx, sessionID).Redact {
		return false, nil
	}
	l := s.lang(ctx)
	n := Notification{ID: "ntf_" + randomHex(8), Kind: assistantwire.NotifyDecide, Attention: assistantwire.AttentionDecide, Subtitle: "Persona", DeviceID: here, SessionID: sessionID,
		Title: i18n.T(l, "assistant-reports.verdict_title", i18n.Args{"task": clip(oneLine(t.Title), 30)}),
		Body:  verdictText(l, &a) + "\n" + recommendText(l, &a),
		// A decision the owner must take now: P0 interrupts even with the hub's push tiering on, every time it is
		// pushed (its reminders too); the hub keys it by to-do and round.
		Level: assistantwire.LevelP0,
		// The ask and how its push may answer it: the view's (projection), so a notification never offers what the
		// to-do's row would not answer in place.
		Todo: &assistantwire.NotifyTodo{ID: id, AskedAt: a.AskedAt, Recommend: a.Recommend, Responses: ownerResponses,
			Ask: projection.DecisionAskID(a.AskedAt), Lockscreen: projection.Lockscreen(askRisk(&a))}}
	for _, o := range a.Options {
		n.Todo.Options = append(n.Todo.Options, o.Label)
	}
	if d := deadlineText(l, s.location(ctx), a.Deadline, a.Reversible, time.Now()); d != "" {
		n.Body += "\n" + d
	}
	// Self-contained (#3804): where it came from and stands, what each option leads to, what waiting costs.
	if lines := decisionLines(l, s.location(ctx), &a); len(lines) > 0 {
		n.Body += "\n" + strings.Join(lines, "\n")
	}
	// A decision whose words say something sensitive is still pushed (it is due), but the lock screen hears only that
	// there is news, and a tap opens it, with no answer to give from there (exitPolicy; a track that redacts is not
	// pushed, above). The recommended label stays in the payload for the app, which the lock screen does not show.
	space, _ := s.selfSpace(ctx, sessionID)
	if s.exitPolicy(ctx, n.Title+"\n"+n.Body+"\n"+strings.Join(n.Todo.Options, "\n"), sessionID, space).Redact {
		n.Title, n.Body = s.redactedNotice(ctx, l, space)
		n.Todo.Options, n.Todo.Lockscreen = nil, assistantwire.OwnerAskLockscreenOpenOnly
	}
	if _, err := s.notifyOwner(ctx, n); err != nil {
		s.logf("task %s: decision push: %v", id, err)
		return false, err
	}
	return true, nil
}
