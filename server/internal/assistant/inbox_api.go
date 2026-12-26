package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inboxconsumers"
	"github.com/shannon0321/jarvis/server/internal/assistant/inboxingest"
	"github.com/shannon0321/jarvis/server/internal/assistant/inboxview"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (s *Service) inboxRoutes() {
	// A change of the stored rules applies to the next item, not at the consumers' next look.
	s.hookRules.OnChange(func() { s.lifecycleHooks.Refresh() })
	s.newInboxIngestDomain().RegisterRoutes(s.handle)
	s.inboxView().RegisterRoutes(s.handle)
	s.consumers.RegisterRoutes(s.handle)
}

// newInboxConsumers is what handles the Inbox's new items (assistant/inboxconsumers).
func (s *Service) newInboxConsumers() *inboxconsumers.Domain {
	return inboxconsumers.New(inboxconsumers.Dependencies{Store: storeOf[inboxconsumers.Store](s), Book: inboxReader{s},
		Agents: inboxAgents{s}, Rules: inboxRules{s}, Clock: inboxClock{}, Logf: s.logf})
}

// inboxRules are the manager's lifecycle hooks, the one evaluator, as the Inbox's consumers read them. The hooks are
// wired after the consumers and again with the extensions, so each call reads them as they are.
type inboxRules struct{ s *Service }

func (a inboxRules) Gate(in hookwire.Invocation) (hookwire.Decision, string) {
	return a.s.lifecycleHooks.InboxGate(in)
}

func (a inboxRules) Refresh() { a.s.lifecycleHooks.Refresh() }

// inboxReader reads the Inbox, which is built after its consumers.
type inboxReader struct{ s *Service }

func (a inboxReader) RecentArrivals(ctx context.Context, since time.Time) (map[string]string, error) {
	return a.s.inbox.RecentArrivals(ctx, since)
}

func (a inboxReader) Event(ctx context.Context, id string) (assistantwire.InboxEvent, bool, error) {
	return a.s.inbox.Event(ctx, id)
}

// inboxAgents sends Inbox items to conversations for their consumers.
type inboxAgents struct{ s *Service }

// Deliver sends an item the owner asked the main conversation to take, by "Send to Main" or a retry: fenced as outside
// content, once under the run's id, the way a push's own delivery goes.
func (a inboxAgents) Deliver(ctx context.Context, _ inboxconsumers.AgentTarget, req inboxconsumers.AgentDeliveryRequest) (string, bool, error) {
	ev := req.Event
	text := prompts.RenderOwnerSentInboxMessage(prompts.ExternalInboxMessage{Language: answerLanguage(a.s.hello(ctx).Locale),
		ID: req.RunID, ItemID: ev.ItemID, Source: ev.Source, Sender: ev.Sender, Title: ev.Title,
		Timestamp: ev.ArrivedAt.UTC().Format(time.RFC3339), Content: ev.Text})
	target, code, err := inboxIngestAdapter{a.s}.DeliverMain(ctx, inboxingest.MainMessage{ItemID: ev.ItemID, OnceID: req.RunID,
		Source: ev.Source, Title: ev.Title, Text: text})
	var lost inboxingest.UnknownDelivery
	switch {
	case err == nil:
		a.s.inbox.RecordMainForward(ctx, ev.ItemID, target.MachineID, target.SessionID)
		return "session:" + target.MachineID + "/" + target.SessionID, false, nil
	case code == inboxingest.CodeNoMainConversation:
		return "", false, inboxconsumers.Refused{Err: errors.New(i18n.T(a.s.lang(ctx), "assistant-inboxview.err_no_main"))}
	case code == inboxingest.CodeWorkAssistant:
		return "", false, inboxconsumers.Refused{Err: errors.New(i18n.Localize(err, a.s.lang(ctx)))}
	}
	return "", errors.As(err, &lost), err
}

// inboxView is the owner's Inbox view (assistant/inboxview), with its triage records; it keeps no state of its own.
func (s *Service) inboxView() *inboxview.Domain {
	return inboxview.New(inboxview.Dependencies{Book: s.inbox, Store: storeOf[inboxview.Store](s), Flow: s.consumers})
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
		if scheduledUnknown(err) { // the Inbox's runner sends again by itself what did not go
			err = inboxingest.UnknownDelivery{Err: err}
		}
		return inboxingest.MainTarget{}, "", err
	}
	return inboxingest.MainTarget{MachineID: machine, SessionID: cfg.Main}, "", nil
}
