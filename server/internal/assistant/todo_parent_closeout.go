package assistant

import (
	"context"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/parentcloseout"
	"github.com/shannon0321/jarvis/server/internal/deeplink"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// Parent to-do closeout (#13100). When every part_of piece of an open parent to-do is finished, the hub either closes
// it itself (a request container: no criteria or Agent of its own, every piece a dispatched task; roll-up result, no
// model turn) or raises a durable parent_closeout wake to the owning conversation, raised again while nobody answers.
// The rules, the settle window and the wake markers live in assistant/parentcloseout; this file reads the to-dos for
// them and acts on the verdict.

func isOutsideDecisionTodo(id string) bool {
	return strings.HasPrefix(id, "todo_od_")
}

// closeoutNow is the time the closeout rules read. Tests set todoRuntime.closeoutNow.
func (s *Service) closeoutNow() time.Time {
	if f := s.todos.closeoutNow; f != nil {
		return f()
	}
	return time.Now()
}

// closeoutVerdict reads parent id's wake mark and says what to do with it now. A non-nil error is a transient failure
// to read the mark.
func (s *Service) closeoutVerdict(ctx context.Context, parent Todo, pieces []parentcloseout.Piece) (parentcloseout.Verdict, error) {
	told, err := s.wakeBooks()[sigParentCloseout].Of(ctx, parent.ID)
	var marker *parentcloseout.Marker
	if told != nil {
		marker = &parentcloseout.Marker{Key: told.Key, At: told.At, Count: told.Count}
	}
	return parentcloseout.Evaluate(s.closeoutNow(), closeoutParentOf(parent), pieces, marker), err
}

func closeoutPieceOf(t Todo) parentcloseout.Piece {
	at := max(t.CreatedAt.UnixNano(), t.UpdatedAt.UnixNano())
	if t.DoneAt != nil {
		at = max(at, t.DoneAt.UnixNano())
	}
	return parentcloseout.Piece{ID: t.ID, Title: t.Title, Done: t.DoneAt != nil, Cancelled: t.Cancelled(),
		CancelReason: strings.TrimSpace(t.CancelledReason + " " + t.DoneReason), StartFailed: t.StartError != "",
		Dispatched: t.Origin != "" || t.Supervision != nil, Changed: time.Unix(0, at),
		Held: t.DoneAt != nil && !t.Cancelled() && t.Delivery.Held()}
}

func closeoutParentOf(t Todo) parentcloseout.Parent {
	own := t // a supervisor Agent attached to the request is no work of its own: the container still closes itself
	own.Agents = slices.DeleteFunc(slices.Clone(t.Agents), func(a TodoAgent) bool { return a.Source == sourceLeader })
	p := parentcloseout.Parent{Open: t.DoneAt == nil && !t.Cancelled() && t.StartError == "",
		NeverWake: isAskTodo(t.ID) || isOutsideDecisionTodo(t.ID), NeverAutoClose: t.IsConcern(), HasAgent: todoHasActiveAgent(own),
		OwnAgent: todoHasAgents(own), Updated: t.UpdatedAt}
	if t.ReopenedAt != nil {
		p.Reopened = *t.ReopenedAt
	}
	if v := t.Supervision; v != nil {
		p.HasLedger = len(v.DoneWhen) > 0 || len(v.Reviews) > 0 || v.Escalation != nil
		p.Parked = v.State == reviewParked
		if v.UpdatedAt.After(p.Updated) {
			p.Updated = v.UpdatedAt
		}
	}
	for _, at := range []*time.Time{t.RemindAt, t.DueAt} {
		if at != nil && at.After(p.HoldUntil) {
			p.HoldUntil = *at
		}
	}
	if day, err := time.Parse("2006-01-02", t.DueDate); err == nil && day.Add(24*time.Hour).After(p.HoldUntil) {
		p.HoldUntil = day.Add(24 * time.Hour)
	}
	return p
}

// closeoutPieces are the real part_of pieces of parent id, oldest first, with their closeout values.
func (s *Service) closeoutPieces(id string) ([]Todo, []parentcloseout.Piece) {
	todoRead := s.todos.Read()
	var children []Todo
	for _, t := range todoRead.Entries() {
		if t.PartOf == id && t.ID != id && !isAskTodo(t.ID) && !isOutsideDecisionTodo(t.ID) {
			children = append(children, copyTodoLocked(t))
		}
	}
	todoRead.Close()
	sort.Slice(children, func(i, j int) bool {
		if !children[i].CreatedAt.Equal(children[j].CreatedAt) {
			return children[i].CreatedAt.Before(children[j].CreatedAt)
		}
		return children[i].ID < children[j].ID
	})
	pieces := make([]parentcloseout.Piece, len(children))
	for i, c := range children {
		pieces[i] = closeoutPieceOf(c)
	}
	return children, pieces
}

// closeoutStates is the closeout state (parentcloseout.StateClosing, StateAwaiting) of each open parent in list whose
// pieces are all finished, for the to-do view.
func (s *Service) closeoutStates(ctx context.Context, list []listedTodo) map[string]string {
	pieces := map[string][]parentcloseout.Piece{}
	for _, t := range list {
		if t.PartOf != "" && t.PartOf != t.ID && !isAskTodo(t.ID) && !isOutsideDecisionTodo(t.ID) {
			pieces[t.PartOf] = append(pieces[t.PartOf], closeoutPieceOf(t.Todo))
		}
	}
	out := map[string]string{}
	for _, nested := range []bool{true, false} {
		for _, t := range list {
			parts := pieces[t.ID]
			if (t.PartOf != "") != nested || len(parts) == 0 {
				continue
			}
			for i := range parts {
				if out[parts[i].ID] == parentcloseout.StateHolding {
					parts[i].Done, parts[i].Held = true, true
				}
			}
			if v, _ := s.closeoutVerdict(ctx, t.Todo, parts); v.State != "" {
				out[t.ID] = v.State
			}
		}
	}
	return out
}

// heldLabel is how far a finished piece's work went out when that is short of live, for its parent's wake ("" when it
// is live or ships nothing).
func heldLabel(t Todo) string {
	if !t.Delivery.Held() {
		return ""
	}
	return deliveryLabels[t.Delivery.State]
}

// childDeliveryPRs returns the deduplicated merged/delivery PR URLs for a completed child to-do.
func (s *Service) childDeliveryPRs(ctx context.Context, child Todo) ([]string, error) {
	return s.todoDeliveryPRs(ctx, child)
}

// closeoutPrepare reads parent's pieces and says what to do with it.
func (s *Service) closeoutPrepare(ctx context.Context, parent Todo) ([]Todo, []parentcloseout.Piece, parentcloseout.Verdict, error) {
	children, pieces := s.closeoutPieces(parent.ID)
	v, err := s.closeoutVerdict(ctx, parent, pieces)
	return children, pieces, v, err
}

// parentCloseoutSupervisor resolves the owning conversation (the main chat or a side conversation)
// for parent's closeout wake. A parent owned by a task leader agent returns "" so leaderRoute delivers to that agent.
func (s *Service) parentCloseoutSupervisor(ctx context.Context, cfg Settings, parent Todo, children []Todo) string {
	isLiveConversation := func(id string) bool { return id != cfg.Main && s.liveAssistantConversation(ctx, id) }

	if sup := supervisorOf(parent); sup != "" {
		if s.isLeaderRef(sup) {
			return ""
		}
		if isLiveConversation(sup) {
			return sup
		}
		if sup == cfg.Main {
			return cfg.Main
		}
	}
	if orig := parent.Origin; orig != "" {
		if isLiveConversation(orig) {
			return orig
		}
		if orig == cfg.Main {
			return cfg.Main
		}
	}
	return cfg.Main
}

// maybeEmitParentCloseout evaluates parent: a container whose pieces have stayed settled is closed with a roll-up; any
// other finished parent gets one sigParentCloseout signal for its owning conversation (again after the back-off while
// nobody answers).
func (s *Service) maybeEmitParentCloseout(ctx context.Context, parent Todo) {
	children, pieces, v, err := s.closeoutPrepare(ctx, parent)
	if err != nil {
		s.logf("parent_closeout: check wake marker for %s: %v", parent.ID, err)
		return
	}
	switch v.Action {
	case parentcloseout.ActionClose:
		s.closeContainer(ctx, parent, children, pieces)
	case parentcloseout.ActionWake:
		s.signal(superviseSignal{Todo: parent.ID, Kind: sigParentCloseout, Key: v.Key,
			To: s.parentCloseoutSupervisor(ctx, s.settings(ctx), parent, children)})
	}
}

// closeContainer closes request container parent with the roll-up of its pieces as its result (done by the hub, no model
// turn) and puts the closed to-do in the owning conversation's feed.
func (s *Service) closeContainer(ctx context.Context, parent Todo, children []Todo, pieces []parentcloseout.Piece) {
	if asked, err := s.decisions.OpenFor(ctx, parent.ID); asked || err != nil || s.outsideBackingPending(parent.ID) {
		return // the owner's open question about it would be withdrawn unanswered
	}
	decided := append([]parentcloseout.Piece(nil), pieces...)
	var last time.Time
	for i, c := range children {
		if pieces[i].Changed.After(last) {
			last = pieces[i].Changed
		}
		if !pieces[i].Accepted() {
			continue
		}
		prs, err := s.childDeliveryPRs(ctx, c)
		if err != nil {
			s.logf("parent_closeout: delivery PRs of %s: %v", c.ID, err)
			return
		}
		pieces[i].PRs = prs
		for _, k := range s.briefCriteriaNow(c) {
			if k.State != criterionDropped {
				pieces[i].Criteria++
			}
			if k.State == criterionMet {
				pieces[i].Met++
			}
		}
	}
	text := parentcloseout.RollUp(s.lang(ctx), pieces)
	card := s.requestRoot(parent) && !s.piecesCarded(children)
	same := func() bool {
		_, now := s.closeoutPieces(parent.ID)
		return !parentcloseout.Holds(now) && parentcloseout.Unchanged(decided, now)
	}
	if done, err := s.autoDoneTodo(ctx, parent.ID, text, last, same); err != nil || !done {
		if err != nil {
			s.logf("parent_closeout: close %s: %v", parent.ID, err)
		}
		return
	}
	if to := s.parentCloseoutSupervisor(ctx, s.settings(ctx), parent, children); to != "" {
		if _, err := s.appendFeed(ctx, to, feedReceipt, parent.ID, receiptBody{Title: parent.Title, State: "done", Summary: text}); err != nil {
			s.logf("parent_closeout: feed for %s: %v", parent.ID, err)
		}
	}
	s.completionUplink(ctx, parent.ID, card, nil)
}

// evaluateParentCloseoutForChild checks the part_of parent of childID, whose state or place just changed.
func (s *Service) evaluateParentCloseoutForChild(ctx context.Context, childID string) {
	childID = strings.TrimSpace(childID)
	if childID == "" || isAskTodo(childID) || isOutsideDecisionTodo(childID) {
		return
	}
	if child, ok := s.todoNow(childID); ok && child.PartOf != child.ID {
		s.evaluateParentCloseout(ctx, child.PartOf)
	}
}

// evaluateParentCloseout checks parent id (a no-op for "" or a missing to-do).
func (s *Service) evaluateParentCloseout(ctx context.Context, id string) {
	if parent, ok := s.todoNow(id); ok && id != "" {
		s.maybeEmitParentCloseout(ctx, parent)
	}
}

// sweepParentCloseout reconciles open parent to-dos on startup and every supervision sweep: it closes containers once
// their pieces have settled, recovers wakes lost before delivery and raises unanswered ones again. A delivered wake
// stays suppressed by its persisted marker until the back-off ends.
func (s *Service) sweepParentCloseout(ctx context.Context) {
	if s.ensureTodosLoaded(ctx) != nil {
		return
	}
	todoRead := s.todos.Read()
	parentIDs := map[string]bool{}
	for _, t := range todoRead.Entries() {
		if t.PartOf != "" && t.PartOf != t.ID && !isAskTodo(t.ID) && !isOutsideDecisionTodo(t.ID) {
			parentIDs[t.PartOf] = true
		}
	}
	var parents []Todo
	for id := range parentIDs {
		if p := todoRead.Item(id); p != nil && p.DoneAt == nil {
			parents = append(parents, copyTodoLocked(p))
		}
	}
	todoRead.Close()
	sort.Slice(parents, func(i, j int) bool {
		a, b := parents[i], parents[j]
		if (a.PartOf != "") != (b.PartOf != "") {
			return a.PartOf != ""
		}
		return a.ID < b.ID
	})
	for _, p := range parents {
		s.maybeEmitParentCloseout(ctx, p)
	}
}

// parentCloseoutDigestEntry builds and revalidates a sigParentCloseout supervision entry at delivery time.
func (s *Service) parentCloseoutDigestEntry(ctx context.Context, g superviseSignal) (prompts.SuperviseEntry, bool, bool) {
	t, ok := s.todoNow(g.Todo)
	if !ok || t.DoneAt != nil {
		return prompts.SuperviseEntry{}, false, false
	}
	children, pieces, v, err := s.closeoutPrepare(ctx, t)
	if err != nil {
		return prompts.SuperviseEntry{}, false, true
	}
	if v.Container || !parentcloseout.SameSet(v.Key, g.Key) {
		return prompts.SuperviseEntry{}, false, false
	}
	var promptChildren []prompts.ParentCloseoutChild
	for i, c := range children {
		if !pieces[i].Accepted() {
			continue
		}
		prs, err := s.childDeliveryPRs(ctx, c)
		if err != nil {
			return prompts.SuperviseEntry{}, false, true
		}
		promptChildren = append(promptChildren, prompts.ParentCloseoutChild{ID: c.ID, Title: c.Title, PRs: prs, Held: heldLabel(c)})
	}
	var doneWhen []string
	if t.Supervision != nil {
		doneWhen = t.Supervision.DoneWhen
	}
	lang := s.replyLang(ctx, string(s.botLang(ctx)))
	if g.To == "" && t.Supervision != nil && s.isLeaderRef(t.Supervision.Supervisor) {
		lang = "English"
	}
	wakeText := prompts.RenderParentCloseoutWake(prompts.ParentCloseoutWake{
		Language: lang,
		Children: promptChildren,
		Notes:    clip(strings.TrimSpace(t.Notes), 1000),
		Concern:  t.IsConcern(),
	})
	return prompts.SuperviseEntry{
		ID:             t.ID,
		Title:          t.Title,
		Kind:           sigParentCloseout,
		DoneWhen:       doneWhen,
		Link:           deeplink.Todo(t.ID),
		Quiet:          t.Quiet,
		ParentCloseout: wakeText,
	}, true, false
}
