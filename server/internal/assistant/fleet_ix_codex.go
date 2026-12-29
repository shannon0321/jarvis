package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/commandinput"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

// ---- Codex cards ----

// A node lists the Codex questions and approvals open on its machine whenever the list changes (codex.interactions,
// node/codexask.go); the manager keeps a card for each — a new one is announced, one no longer listed (answered at
// the computer, the turn interrupted, the agent gone) ends. An answer goes back to the node (codex.answer), which
// types it into the TUI and says whether Codex took it: that error reaches whoever answered.

// codexAnswerTimeout: the node checks the screen, types, and waits for Codex to take the answer (its codexConfirm).
var codexAnswerTimeout = time.Minute

// codexAnnouncedFor: which cards were announced (pushed) lately is remembered this long: a node that reconnects
// lists them again, and the phone should not ring twice for one question.
const codexAnnouncedFor = 24 * time.Hour

// codexAskedAgain: a card the node stopped listing and lists again after this long is Codex asking again (the same
// approval in a later turn has the same id), not a reconnect or a screen read that failed once: it rings the phone
// again (#3766).
var codexAskedAgain = time.Minute

func (s *Service) syncCodexInteractions(machine string, params json.RawMessage) {
	var p struct {
		Interactions []proto.Interaction `json:"interactions"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	listed := map[string]proto.Interaction{}
	lang := s.commandInputLang(p.Interactions)
	for _, ix := range p.Interactions {
		// A command-input card comes only from this list, in its own shape (fleet_ix_command.go).
		input := proto.IsCommandInputCard(ix)
		if reservedCard(ix) && !input {
			s.logf("[%s] codex card %s: %v", machine, ix.ID, errReservedCard)
			continue
		}
		ix.MachineID, ix.AssistantQuestion = machine, ""
		if s.closedWorkerInteraction(ix) || s.skipListedCodexCard(machine, ix) {
			continue
		}
		if grant, ok := s.bypassAutoAllow(context.Background(), ix); ok {
			err := s.answerCodex(context.Background(), ix, grant)
			// Retry only a proven non-delivery. The node checks the same dialog ID again.
			if errors.Is(err, rpc.ErrNotSent) || nodeDelivered(err) == "none" {
				err = s.answerCodex(context.Background(), ix, grant)
			}
			if err != nil {
				s.logf("codex: answer %s: %v", ix.ID, err)
				s.workEvent(machine, ix.SessionID, "permission_delivery_failed", map[string]any{"card": ix.ID, "tool": ix.ToolName})
			}
			continue
		}
		ix = cleanTitle(ix)
		if input {
			ix = commandinput.Card(lang, ix)
		} else {
			// A listed dialog can only select a native option. It supplies no storage keys.
			ix.AlwaysKeys = nil
			if ix.Kind == proto.IxPermission && ix.AlwaysLabel == "" {
				ix.AlwaysScope = proto.AlwaysNone
			}
			ix = s.projectNodeCard(context.Background(), ix, false)
		}
		listed[ix.ID] = ix
	}
	s.fleet.mu.Lock()
	m := s.ixMapLocked()
	var gone []string
	var screens []*pending
	for id, pd := range m {
		if !pd.codex || pd.ix.MachineID != machine {
			continue
		}
		if _, ok := listed[id]; ok {
			delete(listed, id) // already a card
		} else {
			gone = append(gone, id)
		}
	}
	var added []proto.Interaction
	for _, ix := range listed {
		if m[ix.ID] != nil || s.fleet.localQuestionAnswers[ix.ID] != nil {
			continue
		}
		var pd *pending
		if proto.IsCommandInputCard(ix) {
			pd = s.commandInputPending(ix)
		} else {
			pd = s.codexPending(ix)
		}
		// A screen card for the same session read the terminal without knowing Codex: an approval or an overlay
		// question card is that dialog read properly. An async question is not on the terminal's keyboard at all.
		for id, old := range m {
			if coversScreen(pd) && old.ix.Kind == proto.IxScreen && old.ix.MachineID == ix.MachineID && old.ix.SessionID == ix.SessionID {
				delete(m, id)
				screens = append(screens, old)
			}
		}
		m[ix.ID] = pd
		added = append(added, ix)
	}
	now := time.Now()
	quiet := map[string]bool{}
	if s.fleet.codexAnnounced == nil {
		s.fleet.codexAnnounced = map[string]time.Time{}
	}
	if s.fleet.codexEnded == nil {
		s.fleet.codexEnded = map[string]time.Time{}
	}
	for id, at := range s.fleet.codexAnnounced {
		if now.Sub(at) > codexAnnouncedFor {
			delete(s.fleet.codexAnnounced, id)
		}
	}
	for id, at := range s.fleet.codexEnded { // on its own: an id no longer announced (handed back) is kept here too
		if now.Sub(at) > codexAnnouncedFor {
			delete(s.fleet.codexEnded, id)
		}
	}
	for _, id := range gone {
		s.fleet.codexEnded[id] = now
	}
	for _, ix := range added {
		_, announced := s.fleet.codexAnnounced[ix.ID]
		ended, wasEnded := s.fleet.codexEnded[ix.ID]
		delete(s.fleet.codexEnded, ix.ID)
		if announced && !(wasEnded && now.Sub(ended) >= codexAskedAgain) {
			quiet[ix.ID] = true
		}
		s.fleet.codexAnnounced[ix.ID] = now
	}
	s.fleet.mu.Unlock()
	for _, old := range screens {
		s.recordEnd(old.ix.ID, "cancelled", nil)
		s.finished(old)
	}
	for _, id := range gone {
		s.recordEnd(id, "cancelled", nil)
		s.finishInteraction(id)
	}
	for _, ix := range added {
		s.record(ix)
		if quiet[ix.ID] {
			if !s.routeAsk(context.Background(), ix) {
				s.show(ix)
			}
		} else {
			s.announce(ix)
		}
	}
}

func (s *Service) answerCodex(ctx context.Context, ix proto.Interaction, r proto.Resolution) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), codexAnswerTimeout)
	defer cancel()
	return s.nodeCall(ctx, ix.MachineID, "codex.answer", map[string]any{"session_id": ix.SessionID, "id": ix.ID, "resolution": r}, nil)
}

// codexPending is the manager's side of a Codex card: answering it asks the node. When the node could not type the
// answer (a draft in the box, the TUI elsewhere) the card comes back, still open on the computer; when the node says
// Codex no longer asks it (prompt_changed), the node's next list has what is there now.
func (s *Service) codexPending(ix proto.Interaction) *pending {
	p := &pending{ix: ix, codex: true, agentAsks: true}
	p.local = func(answerCtx context.Context, r proto.Resolution) error {
		if r.Dismiss { // handed back to the computer: the same question asked again later is announced (#3766)
			s.fleet.mu.Lock()
			delete(s.fleet.codexAnnounced, ix.ID)
			delete(s.fleet.codexEnded, ix.ID)
			s.fleet.mu.Unlock()
		}
		err := s.answerCodex(answerCtx, ix, r)
		var re *rpc.Error
		changed := errors.As(err, &re) && re.Code == screen.PromptChanged
		if (err == nil || changed) && !r.Dismiss {
			// Answered from the phone, or Codex no longer asks it (prompt_changed): either way the card is over and no
			// longer pending, so the node's next list does not count it as gone. It ended now: listed again after
			// codexAskedAgain, it is Codex asking again and rings (#4105).
			ended := time.Now()
			if err == nil && ix.Kind == proto.IxPermission {
				// An approval answered: the node saw its dialog leave the screen before it said done, and lists the
				// same approval only once a screen read shows it again, so that listing is Codex asking again and rings
				// at once (#4585), with no quiet minute.
				ended = ended.Add(-codexAskedAgain)
			}
			s.fleet.mu.Lock()
			if s.fleet.codexEnded == nil {
				s.fleet.codexEnded = map[string]time.Time{}
			}
			s.fleet.codexEnded[ix.ID] = ended
			s.fleet.mu.Unlock()
		}
		if err != nil && !r.Dismiss && !changed {
			s.fleet.mu.Lock()
			if m := s.ixMapLocked(); m[ix.ID] == nil {
				m[ix.ID] = p
			}
			s.fleet.mu.Unlock()
			s.show(p.ix)
		}
		return err
	}
	return p
}
