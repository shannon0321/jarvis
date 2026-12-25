package assistant

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistant/commandinput"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (s *Service) commandInputs() *commandinput.Tracker {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	if s.fleet.commandInputs == nil {
		s.fleet.commandInputs = commandinput.New(commandinput.Dependencies{
			Store: func() commandinput.OutcomeStore {
				if st := s.fleetStore(); st != nil {
					return st
				}
				return nil
			},
		})
	}
	return s.fleet.commandInputs
}

func (s *Service) commandInputPending(machine string, ix proto.Interaction) *pending {
	p := s.codexPending(machine, ix)
	p.ix.ToolTitle = ix.ToolTitle
	answer := p.local
	p.local = func(ctx context.Context, r proto.Resolution) error {
		err := commandinput.Error(answer(ctx, r))
		if err == nil || r.Dismiss || commandinput.IsPromptChanged(err) {
			s.commandInputs().MarkEnded(ix.ID)
		}
		return err
	}
	return p
}

func (s *Service) skipListedCodexCard(machine string, ix proto.Interaction) bool {
	var sess *proto.Session
	if proto.IsCommandInputCard(ix) {
		if row, ok := s.nodeSession(machine, ix.SessionID); ok {
			sess = &row
		}
	}
	return s.commandInputs().ShouldSkipListed(context.Background(), ix, sess)
}

func (s *Service) reconcileCommandInputs(machine string) {
	if s.devs == nil {
		return
	}
	sessions, ok := s.devs.Sessions(machine)
	if !ok {
		return
	}
	s.fleet.mu.Lock()
	var cards []proto.Interaction
	for _, p := range s.fleet.interactions {
		if p.ix.MachineID == machine && proto.IsCommandInputCard(p.ix) {
			cards = append(cards, p.ix)
		}
	}
	s.fleet.mu.Unlock()
	if len(cards) == 0 {
		return
	}
	tracker := s.commandInputs()
	for _, ended := range tracker.EndedPending(cards, sessions) {
		tracker.MarkEnded(ended.ID)
		s.recordEnd(ended.ID, ended.Status, nil)
		s.finishInteraction(ended.ID)
	}
}

func (s *Service) commandInputLang(cards []proto.Interaction) i18n.Lang {
	return commandinput.Lang(cards, s.lang)
}
