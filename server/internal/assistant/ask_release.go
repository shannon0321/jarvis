package assistant

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A waiting native question releases its turn once another input is waiting
// and the card has been open for this long. Its answer is then relayed in chat.
var askReleaseAfter = 2 * time.Minute

// resumableMarker is a store that marks a pending card as outliving a restart (db.DB); one without it keeps no cards.
type resumableMarker interface {
	MarkInteractionResumable(ctx context.Context, id string) (bool, error)
}

func (g guardedStore) MarkInteractionResumable(ctx context.Context, id string) (ok bool, err error) {
	defer guard(&err)
	m, has := g.st.(resumableMarker)
	if !has {
		return false, errNoTable
	}
	return m.MarkInteractionResumable(ctx, id)
}

func (s *Service) releaseHeldAsks(session string) {
	s.releaseAsksForInput(session, false)
}

func (s *Service) releaseAsksForInput(session string, admitted bool) {
	if session == "" || !admitted && s.queuedFor(session) == 0 {
		return
	}
	now := time.Now()
	var due []*pending
	s.fleet.mu.Lock()
	for _, q := range s.fleet.interactions {
		if q.ix.SessionID != session || !q.holdsTurn() {
			continue
		}
		if wait := q.ix.CreatedAt.Add(askReleaseAfter).Sub(now); wait > 0 {
			if admitted && q.releaseCheck != nil {
				q.releaseCheck.Stop()
				q.releaseCheck = nil
			}
			if q.releaseCheck == nil {
				q.releaseCheck = time.AfterFunc(wait, func() { s.releaseAsksForInput(session, admitted) })
			}
			continue
		}
		due = append(due, q)
	}
	s.fleet.mu.Unlock()
	for _, q := range due {
		s.releaseAsk(context.Background(), q)
	}
}

// holdsTurn reports whether a native caller is still waiting. The fleet lock
// protects both turn release and answer claims.
func (p *pending) holdsTurn() bool {
	return p.release != nil && p.ix.AssistantQuestion == proto.QuestionWaiting && !p.claimed && !p.releasing
}

func (s *Service) releaseAsk(ctx context.Context, p *pending) {
	s.fleet.mu.Lock()
	id := p.ix.ID
	if s.fleet.interactions[id] != p || !p.holdsTurn() {
		s.fleet.mu.Unlock()
		return
	}
	p.releasing = true
	ix := p.ix.WithoutWaiting()
	s.fleet.mu.Unlock()
	defer func() {
		s.fleet.mu.Lock()
		p.releasing = false
		s.fleet.mu.Unlock()
	}()
	if err := s.keepAskLater(ctx, ix); err != nil {
		s.logf("question %s: keep the turn: %v", id, err)
		return
	}
	var released proto.Interaction
	defer func() {
		if released.ID == "" {
			s.finishOpeningAskLater(ctx, id, false)
			return
		}
		s.show(released)
		s.publish(context.WithoutCancel(ctx))
	}()
	if st, has := s.fleetStore().(resumableMarker); has {
		ok, err := st.MarkInteractionResumable(ctx, id)
		switch {
		case errors.Is(err, errNoTable): // this store does not keep interaction history
		case err != nil:
			s.logf("question %s: keep the turn: mark resumable: %v", id, err)
			return
		case !ok:
			s.logf("question %s: keep the turn: its card is no longer pending", id)
			return
		}
	}
	// Match detachedQuestion's lock order. The native caller can read or
	// answer the card as soon as release closes, before show or publish.
	b := &s.askLaters
	b.mu.Lock()
	s.fleet.mu.Lock()
	if s.fleet.interactions[id] == p && !p.claimed {
		p.ix = p.ix.WithoutWaiting()
		released = p.ix
		b.publishLocked(id)
		close(p.release)
	}
	s.fleet.mu.Unlock()
	b.mu.Unlock()
}

// withdrawAskUser dismisses blocking native questions when the owner writes in the same conversation.
func (s *Service) withdrawAskUser(ref SessionRef) {
	if ref.SessionID == "" {
		return
	}
	supervisor := s.isLeaderSession(ref.MachineID, ref.SessionID)
	s.fleet.mu.Lock()
	var ids []string
	for id, p := range s.fleet.interactions {
		ix := p.ix
		if s.sameMachine(ix.MachineID, ref.MachineID) && ix.SessionID == ref.SessionID &&
			(ix.AssistantQuestion == proto.QuestionWaiting || supervisor && ix.Kind == proto.IxQuestion) {
			ids = append(ids, id)
		}
	}
	s.fleet.mu.Unlock()
	for _, id := range ids {
		_ = s.resolve(id, proto.Resolution{Dismiss: true, Reason: proto.DismissedInChat, Message: prompts.RenderQuestionUserSpoke()})
	}
}

// keepAskLater adds ix's record to those of the questions asked without waiting (ask_later.go), before publishing the card.
func (s *Service) keepAskLater(ctx context.Context, ix proto.Interaction) error {
	b := &s.askLaters
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.loadAskLaterLocked(ctx) {
		return errors.New("the questions asked without waiting can't be read")
	}
	if slices.ContainsFunc(b.list, func(a askLater) bool { return a.Interaction.ID == ix.ID }) {
		return nil
	}
	if len(b.list) >= askLaterMax {
		return errors.New("too many questions are out without waiting")
	}
	b.list = append(b.list, askLater{Interaction: ix, opening: true})
	if err := s.saveAskLaterLocked(ctx); err != nil {
		b.list = slices.DeleteFunc(b.list, func(a askLater) bool { return a.Interaction.ID == ix.ID })
		return err
	}
	return nil
}

func (b *askLaterBook) publishLocked(id string) {
	for i := range b.list {
		if b.list[i].Interaction.ID == id {
			b.list[i].opening = false
			return
		}
	}
}

// finishOpeningAskLater makes a reserved record visible or removes it if its card could not go out.
func (s *Service) finishOpeningAskLater(ctx context.Context, id string, published bool) {
	b := &s.askLaters
	b.mu.Lock()
	defer b.mu.Unlock()
	if published {
		b.publishLocked(id)
		return
	}
	i := slices.IndexFunc(b.list, func(a askLater) bool { return a.Interaction.ID == id && a.opening })
	if i < 0 {
		return
	}
	b.list = slices.Delete(b.list, i, i+1)
	if err := s.saveAskLaterLocked(context.WithoutCancel(ctx)); err != nil {
		s.logf("question %s: forget its record: %v", id, err)
	}
}

func (s *Service) trackNativeQuestion(p *pending, ix proto.Interaction) <-chan struct{} {
	if ix.AssistantQuestion != proto.QuestionWaiting {
		return nil
	}
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	if p.release == nil && p.ix.AssistantQuestion == proto.QuestionWaiting && s.fleet.interactions[ix.ID] == p && !p.claimed {
		p.release = make(chan struct{})
		go s.releaseHeldAsks(ix.SessionID)
	}
	return p.release
}

func (s *Service) awaitQuestion(ctx context.Context, p *pending, ix proto.Interaction) (proto.Resolution, error) {
	return s.awaitRelease(ctx, p, s.trackNativeQuestion(p, ix))
}
