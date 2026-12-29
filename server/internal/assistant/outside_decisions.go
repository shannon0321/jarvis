package assistant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistant/conditions"
	"github.com/shannon0321/jarvis/server/internal/assistant/decisions"
	"github.com/shannon0321/jarvis/server/internal/assistant/history"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomagent"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// Outside decisions (#8235): an authorized script or extension raises the same
// rich owner decision as a supervisor, without holding a model turn or an Agent
// session open. Every request gets a backing to-do row because the existing web
// and native cards answer a to-do ask. Naming todo_id makes that row a piece of
// the named request; it never replaces an ask already on the request itself.
//
// The acceptance book holds the open card. outsideDecision holds the caller's
// durable view beside it, atomically saved by saveAcceptErrLocked. Answers are
// returned to this caller, never relayed to an Agent or answered by the
// assistant. In particular decide_yourself is a fixed answer for the caller to
// act on, not permission for Persona to choose on the owner's behalf.

type outsideAnswer = assistantwire.OutsideDecisionAnswer

type outsideDecision struct {
	ID          string    `json:"id"`
	Caller      string    `json:"caller"`
	Ref         string    `json:"ref,omitempty"`
	Fingerprint string    `json:"fingerprint"`
	TodoID      string    `json:"todo_id,omitempty"`
	AskTodoID   string    `json:"ask_todo_id"`
	SourceKind  string    `json:"source_kind"`
	SourceName  string    `json:"source_name"`
	Ask         acceptAsk `json:"ask"`
}

type outsideCaller struct {
	key, kind, name string
}

type outsideFailure struct {
	status int
	code   string
	err    error
}

func (e *outsideFailure) Error() string { return e.err.Error() }
func (e *outsideFailure) Unwrap() error { return e.err }

func outsideErr(status int, code string, err error) error {
	return &outsideFailure{status: status, code: code, err: err}
}

var errOutsideNotFound = errors.New("decision not found")
var errOutsideClosed = errors.New("the decision is already answered")
var errOutsideStore = errors.New("the decision could not be saved")
var errOutsideDecisionPending = errors.New("answer or withdraw the pending outside decision first")

func copyAcceptAsk(a *acceptAsk) acceptAsk {
	if a == nil {
		return acceptAsk{}
	}
	cp := *a
	cp.Messages = append([]string(nil), a.Messages...)
	cp.Earlier = append([]string(nil), a.Earlier...)
	cp.Options = append([]DecisionOption(nil), a.Options...)
	if a.From != nil {
		from := *a.From
		cp.From = &from
	}
	if a.OutsideAnswer != nil {
		answer := *a.OutsideAnswer
		cp.OutsideAnswer = &answer
	}
	return cp
}

func outsideView(rec *outsideDecision) assistantwire.OutsideDecision {
	a := &rec.Ask
	out := assistantwire.OutsideDecision{
		ID: rec.ID, TodoID: rec.TodoID, AskTodoID: rec.AskTodoID, State: assistantwire.OutsideDecisionPending,
		Source: assistantwire.OutsideDecisionSource{Kind: rec.SourceKind, Name: rec.SourceName},
		Title:  a.Reason, Background: a.OutsideBackground, WhyOwner: a.WhyOwner, Recommend: a.Recommend,
		CostOfWaiting: a.CostOfWaiting, Reversible: a.Reversible, Default: defaultNever, CreatedAt: a.AskedAt,
	}
	for _, o := range a.Options {
		out.Options = append(out.Options, assistantwire.OutsideDecisionOption{Label: o.Label, LeadsTo: o.LeadsTo})
	}
	if a.DefaultAllowed && a.Reversible && !neverDefault(a.WhyOwner) && !a.Deadline.IsZero() && (a.DueAt.IsZero() || a.ByDefault) {
		out.Default = defaultTaken
		deadline := a.Deadline
		out.Deadline = &deadline
	}
	if !a.WithdrawnAt.IsZero() {
		out.State = assistantwire.OutsideDecisionWithdrawn
		at := a.WithdrawnAt
		out.WithdrawnAt = &at
	} else if !a.AcceptedAt.IsZero() {
		out.State = assistantwire.OutsideDecisionAnswered
	}
	if a.OutsideAnswer != nil {
		answer := *a.OutsideAnswer
		out.Answer = &answer
	}
	return out
}

func outsideReply(rec *outsideDecision, inserted bool) assistantwire.OutsideDecisionReply {
	view := outsideView(rec)
	return assistantwire.OutsideDecisionReply{Decision: &view, Inserted: inserted}
}

func outsideErrorReply(err error) assistantwire.OutsideDecisionReply {
	var failure *outsideFailure
	if errors.As(err, &failure) {
		return assistantwire.OutsideDecisionReply{Code: failure.code, Error: failure.err.Error()}
	}
	return assistantwire.OutsideDecisionReply{Code: "store_unavailable", Error: err.Error()}
}

// normalizeOutsideDecision applies the supervisor's complete-decision rules,
// including moving the recommended option first. The caller's background and
// reversibility are additional required facts; allow_default only controls the
// automatic deadline, never whether a reversible answer is one tap.
func normalizeOutsideDecision(in assistantwire.OutsideDecisionRequest) (reviewDecision, string, bool, string, error) {
	if in.Reversible == nil {
		return reviewDecision{}, "", false, "", outsideErr(http.StatusBadRequest, "invalid_decision", errors.New("reversible is required"))
	}
	reversible := *in.Reversible
	in.Title = textfmt.StripTerminalEscapes(in.Title)
	in.Background = textfmt.StripTerminalEscapes(in.Background)
	in.WhyOwner = textfmt.StripTerminalEscapes(in.WhyOwner)
	in.Recommend = textfmt.StripTerminalEscapes(in.Recommend)
	in.CostOfWaiting = textfmt.StripTerminalEscapes(in.CostOfWaiting)
	for i := range in.Options {
		in.Options[i].Label = textfmt.StripTerminalEscapes(in.Options[i].Label)
		in.Options[i].LeadsTo = textfmt.StripTerminalEscapes(in.Options[i].LeadsTo)
	}
	options := make([]DecisionOption, 0, len(in.Options))
	for _, o := range in.Options {
		options = append(options, DecisionOption{Label: o.Label, LeadsTo: o.LeadsTo})
	}
	d, err := readDecision(in.WhyOwner, in.Title, in.Recommend, in.CostOfWaiting, options)
	if err != nil {
		return reviewDecision{}, "", false, "", outsideErr(http.StatusBadRequest, "invalid_decision", err)
	}
	seen := make(map[string]bool, len(d.Options))
	for _, option := range d.Options {
		// Owner replies and polling identify an option by label. Use the same
		// whitespace/punctuation-insensitive comparison as exactDecisionOption.
		key := strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) || unicode.IsPunct(r) {
				return -1
			}
			return r
		}, option.Label)
		if seen[key] {
			return reviewDecision{}, "", false, "", outsideErr(http.StatusBadRequest, "invalid_decision",
				errors.New("option labels must be distinct ignoring whitespace and punctuation"))
		}
		seen[key] = true
	}
	background := clip(oneLine(in.Background), 500)
	if background == "" {
		return reviewDecision{}, "", false, "", outsideErr(http.StatusBadRequest, "invalid_decision", errors.New("background is required"))
	}
	if strings.Contains(in.Ref, "#") || utf8.RuneCountInString(in.Ref) > decisionRefMax {
		return reviewDecision{}, "", false, "", outsideErr(http.StatusBadRequest, "invalid_decision",
			fmt.Errorf("ref must be at most %d characters without '#'", decisionRefMax))
	}
	allowDefault := in.AllowDefault == nil || *in.AllowDefault
	in.TodoID = strings.TrimSpace(in.TodoID)
	in.Ref = strings.TrimSpace(in.Ref)
	in.Title, in.Background, in.WhyOwner = d.Reason, background, d.WhyOwner
	in.Recommend, in.CostOfWaiting, in.Options = d.Recommend, d.CostOfWaiting, nil
	for _, o := range d.Options {
		in.Options = append(in.Options, assistantwire.OutsideDecisionOption{Label: o.Label, LeadsTo: o.LeadsTo})
	}
	in.AllowDefault = &allowDefault
	in.Reversible = &reversible
	raw, _ := json.Marshal(in)
	sum := sha256.Sum256(raw)
	return d, background, allowDefault, hex.EncodeToString(sum[:]), nil
}

func (s *Service) outsideByRefLocked(caller *outsideCaller, ref, fingerprint string) (*outsideDecision, error) {
	if ref == "" {
		return nil, nil
	}
	for _, rec := range s.accept.outside {
		if rec != nil && rec.Caller == caller.key && rec.Ref == ref {
			if rec.Fingerprint != fingerprint {
				return nil, outsideErr(http.StatusConflict, "decision_ref_conflict", errors.New("ref already names a different decision"))
			}
			cp := *rec
			cp.Ask = copyAcceptAsk(&rec.Ask)
			return &cp, nil
		}
	}
	return nil, nil
}

// raiseOutsideDecision persists the complete owner-facing ask before sending
// its push. The HTTP request or local CLI returns after that work, never after
// an owner answer. A caller ref makes a lost create response safe to retry.
func (s *Service) raiseOutsideDecision(ctx context.Context, caller *outsideCaller, in assistantwire.OutsideDecisionRequest) (*outsideDecision, bool, error) {
	d, background, allowDefault, fingerprint, err := normalizeOutsideDecision(in)
	if err != nil {
		return nil, false, err
	}
	callerCopy := *caller
	callerCopy.name = clip(oneLine(textfmt.StripTerminalEscapes(callerCopy.name)), 80)
	if callerCopy.name == "" {
		callerCopy.name = "Outside caller"
	}
	caller = &callerCopy
	b := &s.accept
	b.writing.Lock()
	defer b.writing.Unlock()
	b.mu.Lock()
	if !s.loadAcceptLocked(ctx) {
		b.mu.Unlock()
		return nil, false, outsideErr(http.StatusServiceUnavailable, "store_unavailable", errAcceptStore)
	}
	// A durable replay does not depend on the parent's later state: the caller
	// must be able to recover its id even if that to-do was closed or deleted
	// after the first response was lost. A different payload still conflicts.
	if rec, err := s.outsideByRefLocked(caller, strings.TrimSpace(in.Ref), fingerprint); err != nil || rec != nil {
		b.mu.Unlock()
		return rec, false, err
	}
	b.mu.Unlock()

	if err := s.ensureTodosLoaded(ctx); err != nil {
		return nil, false, outsideErr(http.StatusServiceUnavailable, "store_unavailable", err)
	}
	todoID := strings.TrimSpace(in.TodoID)
	origin := ""
	if todoID != "" {
		parent, ok := s.todoNow(todoID)
		switch {
		case !ok:
			return nil, false, outsideErr(http.StatusNotFound, "todo_not_found", db.ErrTodoNotFound)
		case parent.DoneAt != nil:
			return nil, false, outsideErr(http.StatusConflict, "todo_closed", errors.New("the to-do is closed"))
		default:
			origin = parent.Origin
		}
	}

	now := time.Now().UTC()
	id := "odc_" + randomHex(8)
	askTodoID := "todo_od_" + randomHex(8)
	// This row is the decision's one owner-facing home, not a quiet background
	// round: it must be in Needs-you lists and badges. NoCard below only keeps
	// the Lark retry from adding another card; the explicit decide push follows.
	row := db.TodoRow{ID: askTodoID, Title: d.Reason, Notes: background, CreatedAt: now, UpdatedAt: now,
		Origin: origin, PartOf: todoID}
	if _, err := s.insertTodo(ctx, row); err != nil {
		var piece *pieceError
		if errors.As(err, &piece) || errors.Is(err, db.ErrTodoNotFound) {
			return nil, false, outsideErr(http.StatusBadRequest, "invalid_todo", err)
		}
		return nil, false, outsideErr(http.StatusServiceUnavailable, "store_unavailable", err)
	}
	a := acceptAsk{Conclusion: true, Outcome: outcomeDecide, Reason: d.Reason, Recommend: d.Recommend,
		AskedAt: now, NoCard: true, WhyOwner: d.WhyOwner, Options: d.Options, CostOfWaiting: d.CostOfWaiting,
		Reversible: *in.Reversible, OutsideID: id, OutsideSource: caller.name, OutsideKind: caller.kind,
		OutsideBackground: background, DefaultAllowed: allowDefault, From: &askFrom{At: now, ByAssistant: true}}
	if allowDefault && a.Reversible && !neverDefault(a.WhyOwner) {
		a.Deadline = now.Add(decisionDefaultAfter)
	}
	rec := &outsideDecision{ID: id, Caller: caller.key, Ref: strings.TrimSpace(in.Ref), Fingerprint: fingerprint,
		TodoID: todoID, AskTodoID: askTodoID, SourceKind: caller.kind, SourceName: caller.name, Ask: copyAcceptAsk(&a)}

	b.mu.Lock()
	b.outside[id] = rec
	if err := s.saveAcceptErrLocked(ctx, askTodoID, &a); err != nil {
		delete(b.outside, id)
		b.mu.Unlock()
		if cleanupErr := s.removeTodo(ctx, askTodoID); cleanupErr != nil {
			s.logf("outside decision %s: clean up an unsaved backing to-do: %v", id, cleanupErr)
		}
		return nil, false, outsideErr(http.StatusServiceUnavailable, "store_unavailable", errors.Join(errOutsideStore, err))
	}
	stored := *b.outside[id]
	stored.Ask = copyAcceptAsk(&b.outside[id].Ask)
	b.mu.Unlock()
	s.askChanged(ctx)
	if _, err := s.pushOutsideDecision(ctx, askTodoID); err != nil {
		// The durable card is already raised. A push transport failure must not
		// turn a successful create into a retry that asks the owner twice.
		s.logf("outside decision %s: initial push: %v", id, err)
	}
	return &stored, true, nil
}

func (s *Service) outsideForCaller(ctx context.Context, caller *outsideCaller, id string) (*outsideDecision, error) {
	b := &s.accept
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.loadAcceptLocked(ctx) {
		return nil, outsideErr(http.StatusServiceUnavailable, "store_unavailable", errAcceptStore)
	}
	rec := b.outside[id]
	if rec == nil || rec.Caller != caller.key {
		return nil, outsideErr(http.StatusNotFound, "decision_not_found", errOutsideNotFound)
	}
	cp := *rec
	cp.Ask = copyAcceptAsk(&rec.Ask)
	return &cp, nil
}

// withdrawOutsideDecision fences the owner answer with the backing row's action
// lock. Repeating a withdrawal is idempotent; withdrawing an answered decision
// is a conflict, so a lost response cannot erase the answer the caller polls.
func (s *Service) withdrawOutsideDecision(ctx context.Context, caller *outsideCaller, id string) (*outsideDecision, error) {
	b := &s.accept
	b.writing.Lock()
	defer b.writing.Unlock()
	rec, err := s.outsideForCaller(ctx, caller, id)
	if err != nil {
		return nil, err
	}
	s.taskActions.acquire(rec.AskTodoID)
	defer s.taskActions.release(rec.AskTodoID)
	b.mu.Lock()
	if !s.loadAcceptLocked(ctx) {
		b.mu.Unlock()
		return nil, outsideErr(http.StatusServiceUnavailable, "store_unavailable", errAcceptStore)
	}
	cur := b.outside[id]
	if cur == nil || cur.Caller != caller.key {
		b.mu.Unlock()
		return nil, outsideErr(http.StatusNotFound, "decision_not_found", errOutsideNotFound)
	}
	if !cur.Ask.WithdrawnAt.IsZero() {
		cp := *cur
		cp.Ask = copyAcceptAsk(&cur.Ask)
		b.mu.Unlock()
		return &cp, nil
	}
	if !cur.Ask.AcceptedAt.IsZero() {
		b.mu.Unlock()
		return nil, outsideErr(http.StatusConflict, "decision_closed", errOutsideClosed)
	}
	now := time.Now().UTC()
	a, err := s.readAcceptLocked(ctx, cur.AskTodoID)
	if err != nil {
		b.mu.Unlock()
		return nil, outsideErr(http.StatusServiceUnavailable, "store_unavailable", errors.Join(errOutsideStore, err))
	}
	if a != nil && a.OutsideID == id && a.AskedAt.Equal(cur.Ask.AskedAt) {
		previous := copyAcceptAsk(a)
		a.AcceptedAt, a.WithdrawnAt = now, now
		if err := s.saveAcceptErrLocked(ctx, cur.AskTodoID, a); err != nil {
			*a = previous
			b.mu.Unlock()
			return nil, outsideErr(http.StatusServiceUnavailable, "store_unavailable", errors.Join(errOutsideStore, err))
		}
	} else {
		previous := copyAcceptAsk(&cur.Ask)
		cur.Ask.AcceptedAt, cur.Ask.WithdrawnAt = now, now
		if st := s.store(); st != nil {
			if err := st.PutSetting(ctx, outsideDecisionsKey, b.outside); err != nil {
				cur.Ask = previous
				b.mu.Unlock()
				return nil, outsideErr(http.StatusServiceUnavailable, "store_unavailable", errors.Join(errOutsideStore, err))
			}
		}
	}
	out := *b.outside[id]
	out.Ask = copyAcceptAsk(&b.outside[id].Ask)
	b.mu.Unlock()
	s.askChanged(ctx)
	s.closeAskTodo(ctx, cur.AskTodoID)
	return &out, nil
}

// answerOutside records one owner/default answer without any Agent or
// supervisor delivery. Its caller holds the backing row's action lock.
func (s *Service) answerOutside(ctx context.Context, id, asked string, answer outsideAnswer, byDefault bool) (acceptResult, error) {
	a, err := s.outsideAskRound(id, asked)
	if err != nil || a == nil {
		return acceptResult{}, err
	}
	if byDefault && !(a.DefaultAllowed && a.Reversible && !neverDefault(a.WhyOwner) && !a.Deadline.IsZero() && a.DueAt.IsZero() && !time.Now().Before(a.Deadline)) {
		return acceptResult{}, nil
	}
	now := time.Now().UTC()
	answer.AnsweredAt = now
	answer.AnsweredBy = assistantwire.OutsideAnswerOwner
	if byDefault {
		answer.AnsweredBy = assistantwire.OutsideAnswerDefault
	}
	b := &s.accept
	b.mu.Lock()
	cur, err := s.readAcceptLocked(ctx, id)
	if err != nil {
		b.mu.Unlock()
		return acceptResult{}, fmt.Errorf("%w: %w", errAcceptStore, err)
	}
	if cur == nil || cur.OutsideID != a.OutsideID || !cur.AskedAt.Equal(a.AskedAt) || !cur.AcceptedAt.IsZero() {
		b.mu.Unlock()
		return acceptResult{}, nil
	}
	previous := copyAcceptAsk(cur)
	cur.OutsideAnswer = &answer
	stays := answer.Response == respondExplainFirst
	if stays {
		cur.Response = answer.Response
		if !cur.Deadline.IsZero() && cur.DueAt.IsZero() {
			cur.DueAt = now // an explanation was asked for: no default meanwhile
		}
	} else {
		cur.AcceptedAt = now
		cur.Response, cur.Chosen = answer.Response, ""
		if answer.Option != "" && answer.Option != cur.Recommend {
			cur.Chosen = answer.Option
		}
		if byDefault {
			cur.ByDefault, cur.DueAt = true, now
		}
	}
	if err := s.saveAcceptErrLocked(ctx, id, cur); err != nil {
		*cur = previous
		b.mu.Unlock()
		return acceptResult{}, fmt.Errorf("%w: %w", errAcceptStore, err)
	}
	cp := copyAcceptAsk(cur)
	b.mu.Unlock()
	s.askChanged(ctx)
	if !stays {
		s.recordOutsideDecision(ctx, id, &cp)
		s.closeAskTodo(ctx, id)
	}
	return acceptSucceeded(), nil
}

// recordOutsideDecision keeps the ordinary to-do decision history too. The
// caller's polling answer is already durable; a failure here is logged rather
// than rolling the owner's answered card back.
func (s *Service) recordOutsideDecision(ctx context.Context, id string, a *acceptAsk) {
	if a.OutsideAnswer == nil || a.OutsideAnswer.Response != "" {
		return
	}
	choice := a.OutsideAnswer.Option
	if a.OutsideAnswer.Text != "" {
		choice = a.OutsideAnswer.Text
	}
	if choice == "" {
		return
	}
	st := s.todoDB()
	if st == nil {
		return
	}
	at := decisionNow()
	row := db.TodoDecisionRow{ID: "dec_" + randomHex(8), TodoID: id, Question: a.Reason,
		Choice: decisionText(choice), Source: db.DecisionManual, CreatedAt: at}
	if a.ByDefault {
		row.Source, row.Reason = db.DecisionAgent, defaultReason(s.botLang(ctx), s.location(ctx), a.Deadline)
	}
	if ok, err := s.insertDecision(ctx, st, row); err != nil {
		s.logf("outside decision %s: record answer: %v", a.OutsideID, err)
	} else if ok {
		s.decisionsChanged(ctx, id, at)
	}
}

// outsideBackingPending keeps an ordinary to-do close/delete from making the
// owner card unanswerable while its caller still sees a pending decision. The
// answer and withdrawal paths close the backing row only after recording state.
func (s *Service) outsideBackingPending(id string) bool {
	a, ok := s.askCopy(id)
	return ok && a.OutsideID != "" && a.AcceptedAt.IsZero() && a.WithdrawnAt.IsZero()
}

// newDecisionsDomain wires the decisions a source raises over HTTP (assistant/decisions) and registers their routes.
func (s *Service) newDecisionsDomain() *decisions.Domain {
	d := decisions.New(decisions.Dependencies{Store: storeOf[decisions.Store](s), Words: roomWords{s},
		Host: decisionsHost{s}, Logf: s.logf, Changed: func(context.Context) {
			s.todosPushSoon()          // shown in the to-do trays: their push
			s.roomAgent.WaitsChanged() // a shared chat's assistant waits for the owner, or no longer
		}})
	d.RegisterRoutes(s.handle)
	return d
}

// decisionTool runs a tool of the owner's queue. A question about a to-do that the owner has not seen is what the run
// that asked it came to, as one passed on with ask_escalate is (toolAskEscalate).
func (s *Service) decisionTool(ctx context.Context, call toolreg.CallContext, name string, args json.RawMessage) (proto.ToolResult, error) {
	if room, ok := s.roomAgent.RoomOf(call.SessionID); ok {
		ctx = decisions.ForRoom(ctx, room)
	}
	res, err := s.decisions.Tool(ctx, name, args)
	var put decisions.UpsertResult
	if name == "decision_request" && err == nil && !res.IsError && len(res.Content) > 0 && json.Unmarshal([]byte(res.Content[0].Text), &put) == nil &&
		put.Changed && put.Decision.State == decisions.StatePending { // a refusal reads as none
		s.supervise.runs.NoteEffect(call.SessionID, put.Decision.TodoID,
			supervision.RunSummary{Action: supervision.EffectQuestion, Detail: put.Decision.Card.Title}, time.Now())
	}
	return res, err
}

type decisionsHost struct{ s *Service }

// RoomSession is the conversation of the shared chat room, while it is there.
func (h decisionsHost) RoomSession(ctx context.Context, room string) (decisions.Session, bool) {
	list, err := h.s.rooms.List(ctx)
	if err != nil {
		h.s.logf("rooms: %v", err)
		return decisions.Session{}, false
	}
	for _, r := range list {
		if r.ID != room || r.Session == "" {
			continue
		}
		if seen := (roomConversations{h.s}).Look(ctx, r.Session); seen.Gone {
			break
		}
		return decisions.Session{Machine: h.s.conversationMachine(ctx, r.Session, ""), ID: r.Session, Conversation: true}, true
	}
	return decisions.Session{}, false
}

// decidedTurn: the owner's answer to a decision is in session's turn, so a line said now reads decided.
func (s *Service) decidedTurn(session string) bool {
	t, ok := s.turnCtx.Current(session)
	return ok && t.Decided
}

// roomCards are the owner's cards for words a shared chat's conversation holds back.
type roomCards struct{ s *Service }

func (c roomCards) Ask(ctx context.Context, h roomagent.Held) error {
	_, err := c.s.decisions.AskRelease(ctx, releaseCard(h))
	return err
}

func (c roomCards) Held(ctx context.Context) ([]roomagent.Held, error) {
	held, err := c.s.decisions.Held(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]roomagent.Held, len(held))
	for i, r := range held {
		out[i] = roomagent.Held{Room: r.Room, Line: r.Line, Text: r.Text, Slot: r.Slot}
	}
	return out, nil
}

func (c roomCards) Withdraw(ctx context.Context, h roomagent.Held) error {
	return c.s.decisions.WithdrawRelease(ctx, releaseCard(h).Release)
}

func releaseCard(h roomagent.Held) decisions.ReleaseCard {
	return decisions.ReleaseCard{Release: decisions.Release{Room: h.Room, Line: h.Line, Text: h.Text, Slot: h.Slot},
		Title: h.Title, Send: h.Send, Keep: h.Keep, Readers: h.Readers}
}

// roomWords release and drop the held words the owner decided about.
type roomWords struct{ s *Service }

func (w roomWords) Card(ctx context.Context, held decisions.Release) (decisions.ReleaseCard, bool, error) {
	h, there, err := w.s.roomAgent.Card(ctx, roomagent.Held{Room: held.Room, Line: held.Line, Text: held.Text, Slot: held.Slot})
	return releaseCard(h), there, err
}

func (w roomWords) Release(ctx context.Context, line string) error {
	return w.s.roomAgent.Release(ctx, line)
}

func (w roomWords) Drop(ctx context.Context, line string) error { return w.s.roomAgent.Drop(ctx, line) }

// NoteTodo adds line to to-do id's notes, as an edit of the to-do (which refuses a to-do that is not there).
func (h decisionsHost) NoteTodo(ctx context.Context, id, line string) error {
	t, _ := h.s.todoNow(id)
	notes := strings.TrimSpace(t.Notes + "\n\n" + line)
	_, err := h.s.editTodo(ctx, id, db.TodoEdit{Notes: &notes})
	return err
}

// RecordDecision keeps the owner's answer to a question of the queue as theirs on to-do id: it ends the open question
// of its supervisor and a park that waits on them. The queue's id and the question make a retry find the first.
func (h decisionsHost) RecordDecision(ctx context.Context, id string, answer decisions.QuestionAnswer) error {
	st := h.s.todoDB()
	if st == nil {
		return errors.New("the to-dos are not stored")
	}
	row := db.TodoDecisionRow{ID: "dec_" + randomHex(8), TodoID: id, Question: decisionText(answer.Question), Choice: decisionText(answer.Text),
		Source: db.DecisionManual, SourceMessage: answer.ID, CreatedAt: decisionNow()}
	ok, err := h.s.insertDecision(ctx, st, row)
	if err != nil {
		return err
	}
	if ok {
		h.s.decisionsChanged(ctx, id, row.CreatedAt)
	}
	t, found := h.s.todoNow(id)
	e, _ := openTodoEscalation(t)
	if !found || !e.OwnerReworkQuestion() || answer.Key != todorecord.QuestionKey(id, e.At) {
		return nil
	}
	_, _, err = h.s.updateSupervisionGuarded(ctx, id, func(current Todo) bool {
		q, _ := openTodoEscalation(current)
		return q.OwnerReworkQuestion() && q.At.Equal(e.At)
	}, func(v *Supervision) bool {
		if answer.Recommended && !supervision.GrantRework(v.Round, &v.Control.ReworkLimit, v.Escalation) {
			return false
		}
		v.Escalation = nil
		return true
	})
	return err
}

// TodoRoute is where the work of to-do id goes on: whether it is open and waits, and its live supervisor and worker.
func (h decisionsHost) TodoRoute(ctx context.Context, id string) (decisions.TodoRoute, error) {
	t, ok, err := h.s.todo(ctx, id)
	if err != nil || !ok {
		return decisions.TodoRoute{}, err
	}
	live := func(a TodoAgent, ok bool) *decisions.Session {
		if !ok || !conditionHost(h).Alive(ctx, conditions.Ref{Machine: a.MachineID, Session: a.SessionID}) {
			return nil
		}
		return &decisions.Session{Machine: a.MachineID, ID: a.SessionID}
	}
	lead, hasLead := todoSupervisorAgent(t)
	if !hasLead {
		if active, _, ok := h.s.leaderSupervisor(t); ok {
			lead, hasLead = active, true
		} else if t.Supervision != nil {
			if machine, sid, ok := parseLeaderRef(t.Supervision.Supervisor); ok {
				lead, hasLead = TodoAgent{MachineID: h.s.canonical(machine), SessionID: sid}, true
			}
		}
	}
	out := decisions.TodoRoute{Found: true, Open: taskOpen(t), Supervisor: live(lead, hasLead), Worker: live(workerAgent(t)),
		Waiting: t.Supervision != nil && supervision.Quiescent(t.Supervision.ControlPhaseFor(t))}
	if row, ok := h.s.reviewedWorker(t); ok && taskAgentSettled(row) {
		out.Last = row.LastText
	} else if t.Supervision != nil && len(t.Supervision.Control.Inputs) == 1 {
		for _, a := range t.Agents {
			if a.Active() && !isTodoSupervisorRow(t, a) {
				if _, asked := t.Supervision.Control.Inputs[h.s.sessionKey(a.MachineID, a.SessionID)]; asked {
					if row, listed := h.s.rawNodeSession(h.s.canonical(a.MachineID), a.SessionID); listed && taskAgentSettled(row) {
						out.Last = row.LastText
					}
					break
				}
			}
		}
	}
	return out, nil
}

// RefTodos are the open to-dos whose pull request is ref.
func (h decisionsHost) RefTodos(ctx context.Context, ref string) (out []string) {
	if h.s.ensureTodosLoaded(ctx) != nil {
		return nil
	}
	todoReadhs := h.s.todos.Read()
	defer todoReadhs.Close()
	for _, t := range todoReadhs.Entries() {
		if taskOpen(*t) && (t.PRURL == ref || slices.Contains(t.PRs, ref)) {
			out = append(out, t.ID)
		}
	}
	return out
}

// KeepAnswers records in the main conversation what the owner answered in one go. It is of no one to-do (ref): each keeps
// its own answer (RecordDecision).
func (h decisionsHost) KeepAnswers(ctx context.Context, answers []proto.ResumedDecision) {
	h.s.keepAnswers(ctx, answers, "")
}

// keepAnswers is KeepAnswers, with who hears them where that is not who asked (answeredBody.Went).
func (s *Service) keepAnswers(ctx context.Context, answers []proto.ResumedDecision, went string) {
	main := s.settings(ctx).Main
	if main == "" || len(answers) == 0 {
		return
	}
	body, said := answeredBody{Question: clip(oneLine(answers[0].Question), answeredLineMax), Went: went}, make([]string, 0, len(answers))
	for _, a := range answers {
		body.Items = append(body.Items, answeredItem{ID: a.ID, Question: a.Question, ActionID: a.ActionID, Answer: a.Answer, Note: a.Note, TodoID: a.TodoID})
		said = append(said, a.Answer)
	}
	body.Items, body.Answer = fitAnswered(body.Items), clip(oneLine(strings.Join(said, answeredT(s.lang(ctx), "answer_sep"))), answeredLineMax)
	s.keepAnswered(ctx, main, "", body)
}

// SendResume freezes the display copy before admission. The model receives
// the same compact, idempotent delivery as before.
func (h decisionsHost) SendResume(ctx context.Context, agent *decisions.Session, text, id string, owner bool, details []proto.ResumedDecision) error {
	cfg := h.s.settings(ctx)
	machine, session := cfg.mainRouteMachine(), cfg.Main
	if agent != nil {
		machine, session = agent.Machine, agent.ID
	}
	st, ok := h.s.store().(history.ReceiptStore)
	if !ok || session == "" {
		return errOutsideStore
	}
	key := prompts.DecisionReceiptID(text)
	if key == "" {
		return errOutsideStore
	}
	if err := st.PutTranscriptReceipt(ctx, machine, session, key, proto.TranscriptReceipt{Decisions: details}); err != nil {
		return err
	}
	if agent != nil && agent.Conversation {
		ctx = withTurnInput(ctx, turnctx.Input{ID: id, Origin: turnctx.System, Kind: turnctx.KindDecision})
	} else if agent != nil {
		return h.SendAgent(ctx, *agent, text, id)
	}
	return h.sendMain(ctx, machine, session, text, id, owner)
}

// SendAgent types text into an agent once; the node holds it behind a turn under way.
func (h decisionsHost) SendAgent(ctx context.Context, a decisions.Session, text, onceID string) error {
	return h.s.sendOnce(ctx, a.Machine, sendParamsWithInputID(a.ID, text, onceID))
}

func (h decisionsHost) SendMain(ctx context.Context, text, onceID string, owner bool) error {
	cfg := h.s.settings(ctx)
	return h.sendMain(ctx, cfg.mainRouteMachine(), cfg.Main, text, onceID, owner)
}

func (h decisionsHost) sendMain(ctx context.Context, machine, main, text, onceID string, owner bool) error {
	msg := relayMsg{OnceID: onceID, From: onceID, FromTitle: "Persona", Tool: taskEndTool, Text: text, At: time.Now().UTC(), Owner: owner}
	c, ok := h.s.readinessMain(ctx, machine, main)
	busy := h.s.relayBusy(machine, c) || h.s.relayWaits(main, msg)
	if owner { // the owner's answer goes in as what they type does: into the turn under way, or starting one
		busy = c.Starting || c.Status == proto.StatusBlocked || h.s.blockingInteraction(machine, main)
		msg.Interject = h.s.ownerPreempts(main)
	}
	if !ok || busy {
		return errors.New("main conversation is unavailable or busy")
	}
	return h.s.deliverRelay(ctx, machine, main, msg)
}
