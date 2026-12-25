package assistant

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/assistant/inboxingest"
	"github.com/shannon0321/jarvis/server/internal/assistant/inboxview"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (s *Service) inboxRoutes() {
	s.newInboxIngestDomain().RegisterRoutes(s.handle)
	s.inboxView().RegisterRoutes(s.handle)
}

// inboxView is the owner's Inbox view (assistant/inboxview), with its triage records; it keeps no state of its own.
func (s *Service) inboxView() *inboxview.Domain {
	return inboxview.New(inboxview.Dependencies{Book: s.inbox, Store: storeOf[inboxview.Store](s)})
}

func (s *Service) newInboxIngestDomain() *inboxingest.Domain {
	a := inboxIngestAdapter{s: s}
	return inboxingest.New(inboxingest.Dependencies{
		Store:     storeOf[inboxingest.Store](s),
		Book:      s.inbox,
		Deliverer: a,
		Language:  func(ctx context.Context) string { return answerLanguage(s.hello(ctx).Locale) },
		Logf:      s.logf,
	})
}

type inboxIngestAdapter struct{ s *Service }

// InboxItemsJSON is the read adapter for the owner's Inbox view.
func (s *Service) InboxItemsJSON(ctx context.Context) ([]json.RawMessage, error) {
	return s.inbox.InboxItemsJSON(ctx)
}

// SetInboxItemDone is the owner's filing adapter.
func (s *Service) SetInboxItemDone(ctx context.Context, id string, done bool) error {
	return s.inbox.SetInboxItemDone(ctx, id, done)
}

func (s *Service) InboxItemJSON(ctx context.Context, id string) (json.RawMessage, bool) {
	return s.inbox.InboxItemJSON(ctx, id)
}

func (s *Service) InboxForget(ctx context.Context, source string) (int, error) {
	return s.inbox.InboxForget(ctx, source)
}

func (s *Service) InboxRepoMutes(ctx context.Context, params assistantwire.InboxRepoMutes) ([]string, error) {
	return s.inbox.InboxRepoMutes(ctx, params)
}

func (a inboxIngestAdapter) DeliverMain(ctx context.Context, msg inboxingest.MainMessage) (inboxingest.MainTarget, string, error) {
	cfg := a.s.settings(ctx)
	machine := cfg.mainRouteMachine()
	if cfg.Main == "" || machine == "" {
		return inboxingest.MainTarget{}, inboxingest.CodeNoMainConversation, errors.New("no main conversation is configured")
	}
	if a.s.isWorkMachine(machine) {
		return inboxingest.MainTarget{}, inboxingest.CodeWorkAssistant, errWorkAssistant
	}
	if err := a.s.conversationAvailable(ctx, machine, cfg.Main); err != nil {
		return inboxingest.MainTarget{}, inboxingest.CodeMainUnavailable, err
	}
	params, err := a.s.sendParams(ctx, SendParams{MachineID: machine, SessionID: cfg.Main, VerbatimText: true, Params: map[string]any{
		"session_id": cfg.Main, "text": msg.Text, "once_id": msg.OnceID, "resume_only": true,
		"message_source": &proto.MessageSource{Kind: proto.SourceInbox, Title: clip(oneLine(msg.Source+": "+msg.Title), 80), TurnID: msg.OnceID},
	}})
	if err != nil {
		return inboxingest.MainTarget{}, "", err
	}
	if err := a.s.call(ctx, machine, DeviceAssistantSend, params, nil); err != nil {
		return inboxingest.MainTarget{}, "", err
	}
	return inboxingest.MainTarget{MachineID: machine, SessionID: cfg.Main}, "", nil
}
