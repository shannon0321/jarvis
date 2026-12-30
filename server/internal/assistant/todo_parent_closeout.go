package assistant

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/parentcloseout"
	"github.com/shannon0321/jarvis/server/internal/deeplink"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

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
	return parentcloseout.Piece{ID: t.ID, Title: t.Title, Reopened: t.ReopenedAt, Done: t.DoneAt != nil, Cancelled: t.Cancelled(),
		StartFailed: t.StartError != "", Held: t.DoneAt != nil && !t.Cancelled() && t.Delivery.Held()}
}

func closeoutParentOf(t Todo) parentcloseout.Parent {
	p := parentcloseout.Parent{
		Open:    t.InPlay() && !t.AwaitingMain() && !isAskTodo(t.ID) && !isOutsideDecisionTodo(t.ID),
		Updated: t.UpdatedAt,
		Parked:  t.Holds.Outside,
	}
	if t.ReopenedAt != nil {
		p.Reopened = *t.ReopenedAt
	}
	if v := t.Supervision; v != nil {
		p.Parked = p.Parked || v.State == reviewParked
		if v.UpdatedAt.After(p.Updated) {
			p.Updated = v.UpdatedAt
		}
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

// closeoutStates projects the same review and delivery states the stall watch sees.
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

// maybeEmitParentCloseout asks the current supervisor or Main to decide what follows. Its verdict also
// tells the stall watch whether the parent is still waiting for review or delivery.
func (s *Service) maybeEmitParentCloseout(ctx context.Context, parent Todo) bool {
	_, _, v, err := s.closeoutPrepare(ctx, parent)
	if err != nil {
		s.logf("parent_closeout: check wake marker for %s: %v", parent.ID, err)
		return false
	}
	if v.Wake {
		s.signal(superviseSignal{Todo: parent.ID, Kind: sigParentCloseout, Key: v.Key})
	}
	return v.State != ""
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

// sweepParentCloseout recovers missed wakes and returns the parents still awaiting review or delivery.
func (s *Service) sweepParentCloseout(ctx context.Context) map[string]bool {
	if s.ensureTodosLoaded(ctx) != nil {
		return nil
	}
	todoRead := s.todos.Read()
	parentIDs := map[string]bool{}
	for _, t := range todoRead.Entries() {
		if t.PartOf != "" && t.PartOf != t.ID && !isAskTodo(t.ID) && !isOutsideDecisionTodo(t.ID) {
			parentIDs[t.PartOf] = true
		}
	}
	var parents []*Todo
	for id := range parentIDs {
		if p := todoRead.Item(id); p != nil && p.DoneAt == nil {
			parent := copyTodoLocked(p)
			parents = append(parents, &parent)
		}
	}
	todoRead.Close()
	closing := make(map[string]bool, len(parents))
	s.fillHolds(parents...)
	for _, p := range parents {
		closing[p.ID] = s.maybeEmitParentCloseout(ctx, *p)
	}
	return closing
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
	if !parentcloseout.SameSet(v.Key, g.Key) {
		return prompts.SuperviseEntry{}, false, false
	}
	var promptChildren []prompts.ParentCloseoutChild
	for i, c := range children {
		if pieces[i].Cancelled {
			promptChildren = append(promptChildren, prompts.ParentCloseoutChild{ID: c.ID, Title: c.Title, Cancelled: true})
			continue
		}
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
	wakeText := prompts.RenderParentCloseoutWake(prompts.ParentCloseoutWake{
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
