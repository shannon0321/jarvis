package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/ai"
	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// What the inbox asks of the hub: its settings, the sources' (a mail's text, a reply, a connector's group tools…),
// the knowledge base's. Model calls use the assistant's configured purposes (models.go).

// purposeDraft is the model configuration's on-demand purpose the inbox uses: "AI draft reply".
const purposeDraft = "inbox.draft"

// modelPaused: the model's connection is held; quota: its quota is used up (rather than busy).
func modelPaused(err error) (paused, quota bool) {
	var p *ai.PausedError
	if !errors.As(err, &p) {
		return false, false
	}
	return true, p.Reason == ai.ReasonQuota
}

// The hub's inbox methods (the sources'), by their wire names.
const (
	inboxReplyMethod   = assistantwire.InboxReply
	inboxSettle        = assistantwire.InboxSettle
	inboxGroupTool     = assistantwire.InboxGroupTool
	inboxGroupFallback = assistantwire.InboxGroupFallback
	inboxGroupAppend   = assistantwire.InboxGroupAppend
)

// connectorReply sends a reply (or a document's status moves) through connector source at the hub, once per sendID
// ("": no such guard; inboxSent).
func (s *Service) connectorReply(ctx context.Context, source string, r connector.InboxReply, sendID string) error {
	var sent assistantwire.InboxSent
	err := s.appCall(ctx, AppInbox, inboxReplyMethod, map[string]any{"source": source, "reply": r, "send_id": sendID}, &sent)
	s.inboxSent(sent, sendID)
	return err
}

// inboxSent notes a reply the hub had sent before under the same send id (a retry after the answer was lost): it is
// taken as sent.
func (s *Service) inboxSent(sent assistantwire.InboxSent, sendID string) {
	if sent.Already {
		s.logf("inbox: reply %s had gone out before: not sent again", sendID)
	}
}

type inboxDomainHost struct{ s *Service }

type inboxClock struct{}

func (inboxClock) Now() time.Time                            { return time.Now() }
func (inboxClock) After(wait time.Duration) <-chan time.Time { return time.After(wait) }

func (s *Service) newInboxDomain(clock inbox.Clock) *inbox.Domain {
	host := inboxDomainHost{s}
	return inbox.New(inbox.Dependencies{
		Forwarding: host, TaskLinks: host, ForwardStore: host, GroupSource: host, Drafts: host, Model: host, Clock: clock, Logf: s.logf,
		Store: storeOf[inbox.Store](s), Settings: storeOf[inbox.RuleSettings](s),
		Sources: host, Publisher: inboxPublisher{s.hub},
		Language:      func() i18n.Lang { return s.lang(context.Background()) },
		ObserveSource: s.tellChatWriters,
	})
}

func (a inboxDomainHost) Fallback(ctx context.Context, source string, in connector.GroupFallback) (connector.GroupFallbackResult, error) {
	var result connector.GroupFallbackResult
	err := a.s.appCall(ctx, AppInbox, inboxGroupFallback, map[string]any{"source": source, "fallback": in}, &result)
	return result, err
}

func (a inboxDomainHost) Append(ctx context.Context, source string, appendTo connector.GroupAppend) (connector.InboxThing, error) {
	raw, _ := json.Marshal(appendTo)
	id := inbox.ClientID("append\n" + source + "\n" + string(raw))
	var result struct {
		Thing connector.InboxThing `json:"thing"`
	}
	err := a.s.appCall(ctx, AppInbox, inboxGroupAppend, map[string]any{"source": source, "append": appendTo, "append_id": id}, &result)
	return result.Thing, err
}

func (a inboxDomainHost) DraftProfile(ctx context.Context) (owner, language string) {
	hello := a.s.hello(ctx)
	return hello.Owner, answerLanguage(hello.Locale)
}

func (a inboxDomainHost) DraftNotes(ctx context.Context) string { return a.s.notes(ctx) }

func (a inboxDomainHost) CompleteDraft(ctx context.Context, system, input string, maxTokens int) (string, error) {
	return a.s.purposeModel(purposeDraft).Complete(ctx, system, input, maxTokens)
}

func (a inboxDomainHost) GroupHistory(ctx context.Context, source string, call connector.GroupToolCall) (string, error) {
	var result struct {
		Result string `json:"result"`
	}
	err := a.s.appCall(ctx, AppInbox, inboxGroupTool, map[string]any{"source": source, "call": call}, &result)
	if inbox.Unsupported(err) {
		return "", nil
	}
	return result.Result, err
}

func (a inboxDomainHost) Config(ctx context.Context) (assistantwire.InboxConfig, error) {
	var cfg assistantwire.InboxConfig
	err := a.s.appCall(ctx, AppInbox, assistantwire.InboxConfigMethod, map[string]any{}, &cfg)
	return cfg, err
}

func (a inboxDomainHost) SettledThreads(ctx context.Context, source string, threads []string) (map[string]string, error) {
	var result struct {
		Over map[string]string `json:"over"`
	}
	err := a.s.appCall(ctx, AppInbox, inboxSettle, map[string]any{"source": source, "threads": threads}, &result)
	return result.Over, err
}

func (a inboxDomainHost) ReplyToSource(ctx context.Context, source string, reply connector.InboxReply, sendID string) error {
	return a.s.connectorReply(ctx, source, reply, sendID)
}

type inboxPublisher struct{ hub Hub }

func (p inboxPublisher) InboxChanged(ctx context.Context, event assistantwire.InboxChanged) {
	p.hub.InboxChanged(ctx, event)
}

func (p inboxPublisher) InboxNeedsYou(count int) {
	_ = p.hub.Tell(assistantwire.EventInboxNeedsYou, assistantwire.InboxNeedsYou{Count: count})
}
