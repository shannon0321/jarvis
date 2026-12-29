package assistant

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// A native question raised outside the owner's turn, or released while another input waits, keeps its card open; one
// the main conversation raises is the owner's and waits whoever started the turn. The durable record lets the manager
// deliver the answer or expiry to the asking conversation after a restart. A chat message from the owner keeps an
// unanswered card from becoming a to-do, as it may have answered the question.
const (
	askLaterKey = "assistant.ask_later"
	// askLaterMax is how many questions asked without waiting may be out at once; one more is refused.
	askLaterMax = 20
)

// askLaterKeep is how long after its card's time is up a question whose end could not be told is still tried; past
// it the record is dropped. A variable for the tests.
var askLaterKeep = 24 * time.Hour

// askLater is the record of a question asked without waiting, until its conversation was told how it ended.
type askLater struct {
	Interaction proto.Interaction `json:"interaction"`
	// Message is what the conversation is told, set once the card ended; EndedAt is when.
	Message string    `json:"message,omitempty"`
	EndedAt time.Time `json:"ended_at,omitzero"`
	// SpokeAt is when the owner first wrote in the asking conversation while the card was up (askLaterSpoke).
	SpokeAt time.Time `json:"spoke_at,omitzero"`
	opening bool      // reserved until publication or turn release succeeds
	telling bool
}

type askLaterBook struct {
	mu     sync.Mutex
	loaded bool
	list   []askLater
}

// askLaterStart puts ix up without waiting for its answer: its record first (a card whose answer could reach nobody
// after a restart is not raised), then the card. It returns what the tool says.
func (s *Service) askLaterStart(ctx context.Context, ix proto.Interaction) (string, error) {
	ix = ix.WithoutWaiting()
	ix = s.ownCard(ctx, ix)
	if err := s.keepAskLater(ctx, ix); err != nil {
		return "", fmt.Errorf("the question could not be kept (%v), so it was not asked; ask again", err)
	}
	_, err := s.logicalPublishInteraction(ctx, ix)
	s.finishOpeningAskLater(ctx, ix.ID, err == nil)
	if err != nil {
		return "", err
	}
	s.publish(context.WithoutCancel(ctx))
	s.logf("question %s: asked without waiting (%s)", ix.ID, short(ix.SessionID))
	return prompts.RenderQuestionAskedLater(prompts.QuestionAskedLater{ID: ix.ID,
		Until: ix.ExpiresAt.In(s.location(ctx)).Format("01-02 15:04")}), nil
}

func (s *Service) nativeQuestion(ctx context.Context, ix proto.Interaction) (proto.Resolution, error) {
	if len(ix.Questions) == 0 {
		return proto.Resolution{}, errors.New("questions are required")
	}
	ix.AssistantQuestion = proto.QuestionWaiting
	if ix.ExpiresAt.IsZero() {
		ix.ExpiresAt = time.Now().Add(s.notifyTimings().hookTimeout()).UTC()
	}
	if kept, ok := s.detachedQuestion(ix.ID); ok {
		return s.releasedQuestion(kept), nil
	}
	if kept, ok := s.pendingIx(ix.ID); ok {
		if kept.AskedWithoutWaiting() {
			return s.releasedQuestion(kept), nil
		}
		return s.waitInteraction(ctx, ix)
	}
	if st, ok := s.store().(interactionRecorder); ok && ix.Resumable {
		record, err := st.InteractionRecord(ctx, ix.ID)
		if err != nil {
			return proto.Resolution{}, err
		}
		if record != nil {
			if record.Interaction.AskedWithoutWaiting() {
				return s.releasedQuestion(record.Interaction), nil
			}
			return s.waitInteraction(ctx, ix)
		}
	}
	if s.isMain(ctx, ix.SessionID) && (s.supervising(ix.SessionID) || s.supervise.runs.Supervising(s.sessionKey(ix.MachineID, ix.SessionID))) {
		return proto.Resolution{}, errors.New("ask the owner via decision_request with the relevant todo_id")
	}
	s.promoteSupervision(ix.SessionID)
	if ix.ToolName == proto.CodexAsyncQuestion ||
		!s.isMain(ctx, ix.SessionID) && !s.ownerTurn(withToolCaller(ctx, ix.MachineID, ix.SessionID), ix.SessionID) {
		message, err := s.askLaterStart(ctx, ix)
		return proto.Resolution{Dismiss: true, Pending: true, Message: message}, err
	}
	return s.waitInteraction(ctx, ix)
}

func (s *Service) releasedQuestion(ix proto.Interaction) proto.Resolution {
	return proto.Resolution{Dismiss: true, Pending: true, Message: prompts.RenderQuestionReleased(prompts.QuestionAskedLater{
		ID: ix.ID, Until: ix.ExpiresAt.In(s.location(context.Background())).Format("01-02 15:04"),
	})}
}

func (s *Service) detachedQuestion(id string) (proto.Interaction, bool) {
	b := &s.askLaters
	b.mu.Lock()
	defer b.mu.Unlock()
	if s.loadAskLaterLocked(context.Background()) {
		for _, a := range b.list {
			if a.Interaction.ID == id && !a.opening {
				s.fleet.mu.Lock()
				ready := s.fleet.interactions[id].canRestoreDetachedQuestion()
				s.fleet.mu.Unlock()
				if ready {
					return a.Interaction, true
				}
				break
			}
		}
	}
	return proto.Interaction{}, false
}

// During release, the durable record can exist while the original caller
// still owns the turn. After restart, the record claims the orphaned card.
func (p *pending) canRestoreDetachedQuestion() bool {
	return p == nil || p.ix.AskedWithoutWaiting() || p.orphaned != nil
}

// loadAskLaterLocked reads the records once; s.askLaters.mu is held. A failed read leaves them unloaded.
func (s *Service) loadAskLaterLocked(ctx context.Context) bool {
	b := &s.askLaters
	if b.loaded {
		return true
	}
	var list []askLater
	if st := s.store(); st != nil {
		if _, err := st.Setting(ctx, askLaterKey, &list); err != nil {
			s.logf("detached question: load: %v", err)
			return false
		}
	}
	b.list, b.loaded = list, true
	return true
}

// saveAskLaterLocked writes the records; s.askLaters.mu is held.
func (s *Service) saveAskLaterLocked(ctx context.Context) error {
	st := s.store()
	if st == nil {
		return nil
	}
	list := s.askLaters.list
	if list == nil {
		list = []askLater{}
	}
	return st.PutSetting(ctx, askLaterKey, list)
}

// askLaterSpoke notes that the owner wrote in session while its questions asked without waiting were up (UserSpoke).
// The cards stay up and can still be answered; one that runs out unanswered after this is told as such
// (renderAskLater), since what the owner wrote may have been the answer.
func (s *Service) askLaterSpoke(ctx context.Context, session string) {
	if session == "" {
		return
	}
	b := &s.askLaters
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.loadAskLaterLocked(ctx) {
		return
	}
	marked := false
	for i := range b.list {
		if a := &b.list[i]; a.Interaction.SessionID == session && a.SpokeAt.IsZero() && a.Message == "" {
			a.SpokeAt, marked = time.Now().UTC(), true
		}
	}
	if !marked {
		return
	}
	if err := s.saveAskLaterLocked(context.WithoutCancel(ctx)); err != nil {
		s.logf("detached question: keep that the user wrote in %s: %v", short(session), err) // kept in memory
	}
}

// askLaterSpokeOf: the owner wrote in the asking conversation while the question asked without waiting on card id
// was up.
func (s *Service) askLaterSpokeOf(id string) bool {
	b := &s.askLaters
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.ContainsFunc(b.list, func(a askLater) bool { return a.Interaction.ID == id && !a.SpokeAt.IsZero() })
}

// askLaterEnded relays the final outcome once. A failed delivery leaves the
// stored message pending so the same outcome can be retried after a restart.
func (s *Service) askLaterEnded(ctx context.Context, ix proto.Interaction, r proto.Resolution) error {
	b := &s.askLaters
	b.mu.Lock()
	i := slices.IndexFunc(b.list, func(a askLater) bool { return a.Interaction.ID == ix.ID })
	if i < 0 || b.list[i].telling {
		b.mu.Unlock()
		return nil
	}
	b.list[i].telling = true
	b.mu.Unlock()
	told := false
	defer func() {
		b.mu.Lock()
		i := slices.IndexFunc(b.list, func(a askLater) bool { return a.Interaction.ID == ix.ID })
		if told {
			b.list = slices.Delete(b.list, i, i+1)
			if err := s.saveAskLaterLocked(ctx); err != nil {
				s.logf("question %s: forget detached record: %v", ix.ID, err)
			}
		} else {
			b.list[i].telling = false
		}
		b.mu.Unlock()
		if told {
			s.publish(ctx)
		}
	}()
	ctx = context.WithoutCancel(ctx)
	if ix.AssistantQuestion == proto.QuestionLater {
		if st, ok := s.store().(interface {
			MarkInteractionQuestionLater(context.Context, string) error
		}); ok {
			writeCtx, cancel := context.WithTimeout(ctx, historyTimeout)
			err := st.MarkInteractionQuestionLater(writeCtx, ix.ID)
			cancel()
			if err != nil {
				return err
			}
		}
	}
	text, ok := s.askLaterMessage(ctx, ix, r)
	if !ok {
		return errors.New("the question's record can't be read or written")
	}
	a := askTodo{TodoID: ix.ID, MachineID: ix.MachineID, SessionID: ix.SessionID}
	title := "提问「" + clip(oneLine(questionLine(ix)), 40) + "」" // i18n-ignore: a label of the relay queue, as a task notice's
	// The owner's answer goes in though they are talking in the conversation (relayMsg.Owner); a card that closed or
	// ran out is the system's to tell and waits for them as any late answer does (relay_presence.go).
	answered := !r.Cancel && !r.Dismiss && len(r.Answers) > 0
	if err := s.relayToAsker(ctx, a, title, text, answered); err != nil {
		if time.Since(ix.ExpiresAt) < askLaterKeep {
			return err
		}
		s.logf("question %s: how it ended goes nowhere (%v) and its card's time is long up: dropped", ix.ID, err)
	}
	told = true
	return nil
}

// askLaterMessage is the message for r, the end of ix's card: the one kept when the card ended before, else made now
// and kept (an expiry makes its to-do here). false when the record can't be read or written.
func (s *Service) askLaterMessage(ctx context.Context, ix proto.Interaction, r proto.Resolution) (string, bool) {
	b := &s.askLaters
	find := func() int {
		return slices.IndexFunc(b.list, func(a askLater) bool { return a.Interaction.ID == ix.ID })
	}
	b.mu.Lock()
	if !s.loadAskLaterLocked(ctx) {
		b.mu.Unlock()
		return "", false
	}
	if i := find(); i >= 0 && b.list[i].Message != "" {
		defer b.mu.Unlock()
		return b.list[i].Message, true
	}
	b.mu.Unlock()
	text := s.renderAskLater(ctx, ix, r)
	b.mu.Lock()
	defer b.mu.Unlock()
	i := find()
	if i < 0 { // a manager without its record (no store): told from memory
		return text, true
	}
	b.list[i].Message, b.list[i].EndedAt = text, time.Now().UTC()
	if err := s.saveAskLaterLocked(ctx); err != nil {
		s.logf("question %s: keep how it ended: %v", ix.ID, err)
		b.list[i].Message, b.list[i].EndedAt = "", time.Time{}
		return "", false
	}
	return text, true
}

// renderAskLater writes the message for r, the end of ix's card.
func (s *Service) renderAskLater(ctx context.Context, ix proto.Interaction, r proto.Resolution) string {
	m := prompts.AskLater{When: ix.CreatedAt.In(s.location(ctx)).Format("01-02 15:04")}
	for _, q := range ix.Questions {
		m.Questions = append(m.Questions, contextText(q.Question))
	}
	switch {
	case r.Cancel:
	case !r.Dismiss && len(r.Answers) > 0:
		if ix.ToolName == proto.CodexAsyncQuestion {
			return transcript.CodexQuestionReply(ix.ToolUseID, ix.Questions, r.Answers)
		}
		for _, q := range ix.Questions {
			if ans, ok := r.Answers[q.Question]; ok {
				m.Answers = append(m.Answers, prompts.AskTodoChoice{Question: contextText(q.Question), Choice: contextText(ans)})
			}
		}
		m.Missing = len(m.Answers) < len(ix.Questions)
	case s.askLaterExpired(ix, r) && s.askLaterSpokeOf(ix.ID):
		// The owner wrote in the conversation while the card was up, which may have been their answer (a waiting
		// question is taken back at that point): no to-do, and no default taken at a deadline.
		m.Spoke = true
		s.logf("question %s: ran out unanswered after the user wrote in the conversation: no to-do", ix.ID)
	case s.askLaterExpired(ix, r):
		t, err := s.askExpired(ctx, ix)
		if err != nil {
			s.logf("question %s: expired, and no to-do could be made: %v", ix.ID, err)
			break // told as closed unanswered
		}
		d, _ := askDeadlineOf(ix)
		m.Expired = strings.TrimSpace(s.askExpiredResult(ctx, t, d))
	}
	return prompts.RenderAskLater(m)
}

// askLaterExpired: r, the end of ix (asked without waiting), is its card expiring unanswered. As a waiting question's
// (askExpiredResolution), and a bare dismiss once its time is up: a card whose time ran out while no manager was
// there to expire it is cancelled by the next one (db ExpireStaleInteractions), which is an expiry all the same.
func (s *Service) askLaterExpired(ix proto.Interaction, r proto.Resolution) bool {
	if s.askExpiredResolution(ix, r) {
		return true
	}
	return r.Dismiss && r.Reason == "" && r.AnsweredBy == "" && len(r.Answers) == 0 && !time.Now().Before(ix.ExpiresAt)
}
